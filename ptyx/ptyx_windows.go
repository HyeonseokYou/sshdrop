// Package ptyx starts a process in a pseudo terminal.
package ptyx

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

type PTY struct {
	Backend         string
	in, out         *os.File
	hpc             uintptr
	proc            windows.Handle
	resize, closePC *windows.Proc
	mu              sync.Mutex
	closed          bool
}

// loadConPTY uses Microsoft's redistributable conpty.dll next to the program.
// The ConPTY built into Windows 10 drops kitty keys, mouse and paste markers.
func loadConPTY() (*windows.DLL, string, error) {
	if os.Getenv("SSHDROP_CONPTY") == "inbox" {
		d, err := windows.LoadDLL("kernel32.dll")
		return d, "inbox", err
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, "", err
	}
	dir := filepath.Dir(exe)
	if _, err := os.Stat(filepath.Join(dir, "OpenConsole.exe")); err != nil {
		return nil, "", fmt.Errorf("OpenConsole.exe must be next to the program: %w", err)
	}
	d, err := windows.LoadDLL(filepath.Join(dir, "conpty.dll")) // absolute path only
	return d, "bundled", err
}

func coord(w, h int) uintptr { return uintptr(uint32(uint16(w)) | uint32(uint16(h))<<16) }

func Start(argv []string, w, h int) (_ *PTY, err error) {
	dll, backend, err := loadConPTY()
	if err != nil {
		return nil, err
	}
	create, e1 := dll.FindProc("CreatePseudoConsole")
	resize, e2 := dll.FindProc("ResizePseudoConsole")
	closePC, e3 := dll.FindProc("ClosePseudoConsole")
	if err := errors.Join(e1, e2, e3); err != nil {
		return nil, err
	}
	childIn, ourIn, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer childIn.Close()
	ourOut, childOut, err := os.Pipe()
	if err != nil {
		ourIn.Close()
		return nil, err
	}
	defer childOut.Close()
	p := &PTY{Backend: backend, in: ourIn, out: ourOut, resize: resize, closePC: closePC}
	defer func() {
		if err != nil {
			p.Close()
		}
	}()
	if r, _, _ := create.Call(coord(w, h), childIn.Fd(), childOut.Fd(), 0, uintptr(unsafe.Pointer(&p.hpc))); r != 0 {
		return nil, fmt.Errorf("CreatePseudoConsole: 0x%x", r)
	}
	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return nil, err
	}
	defer attrs.Delete()
	// The attribute value is the HPCON itself, not a pointer to it.
	if err = attrs.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, *(*unsafe.Pointer)(unsafe.Pointer(&p.hpc)), unsafe.Sizeof(p.hpc)); err != nil {
		return nil, err
	}
	cmdline, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(argv))
	if err != nil {
		return nil, err
	}
	si := &windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	si.Cb = uint32(unsafe.Sizeof(*si))
	si.Flags = windows.STARTF_USESTDHANDLES // do not inherit our redirected handles
	var pi windows.ProcessInformation
	if err = windows.CreateProcess(nil, cmdline, nil, nil, false, windows.EXTENDED_STARTUPINFO_PRESENT, nil, nil, &si.StartupInfo, &pi); err != nil {
		return nil, err
	}
	windows.CloseHandle(pi.Thread)
	p.proc = pi.Process
	return p, nil
}

func (p *PTY) Read(b []byte) (int, error)  { return p.out.Read(b) }
func (p *PTY) Write(b []byte) (int, error) { return p.in.Write(b) }

func (p *PTY) Resize(w, h int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.closed {
		p.resize.Call(p.hpc, coord(w, h))
	}
}

func (p *PTY) Wait() (int, error) {
	if _, err := windows.WaitForSingleObject(p.proc, windows.INFINITE); err != nil {
		return 1, err
	}
	var code uint32
	err := windows.GetExitCodeProcess(p.proc, &code)
	return int(code), err
}

// Close is safe to call twice: freeing the console twice corrupts the heap.
// Keep reading until EOF while it runs, because it flushes pending output.
func (p *PTY) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	p.closed = true
	if p.hpc != 0 {
		p.closePC.Call(p.hpc)
	}
	p.in.Close()
}

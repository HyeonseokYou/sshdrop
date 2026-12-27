package main

import (
	"context"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"testing"
	"unsafe"

	"golang.design/x/clipboard"
	"golang.org/x/sys/windows"
)

var user32 = windows.NewLazySystemDLL("user32.dll")

// isolate moves this process to its own window station, which has its own
// clipboard, and skips the test unless that is proven. Never set the clipboard
// from a child process here: children land on the real desktop and overwrite
// the clipboard of the logged-in user.
func isolate(t *testing.T) {
	ws, _, err := user32.NewProc("CreateWindowStationW").Call(0, 0, 0x37f, 0)
	if ws == 0 {
		t.Skip("no window station:", err)
	}
	user32.NewProc("SetProcessWindowStation").Call(ws)
	name, _ := windows.UTF16PtrFromString("d")
	user32.NewProc("CreateDesktopW").Call(uintptr(unsafe.Pointer(name)), 0, 0, 0, 0x1ff, 0)
	cur, _, _ := user32.NewProc("GetProcessWindowStation").Call()
	var buf [256]uint16
	r, _, _ := user32.NewProc("GetUserObjectInformationW").Call(cur, 2, uintptr(unsafe.Pointer(&buf[0])), unsafe.Sizeof(buf), 0)
	if got := windows.UTF16ToString(buf[:]); r == 0 || got == "" || got == "WinSta0" {
		t.Skipf("not isolated (station %q)", got)
	}
}

// setDIB stores a bitmap the way screenshot tools do.
func setDIB(t *testing.T, w, h int32) {
	dib := make([]byte, 40+w*h*4)
	binary.LittleEndian.PutUint32(dib, 40)
	binary.LittleEndian.PutUint32(dib[4:], uint32(w))
	binary.LittleEndian.PutUint32(dib[8:], uint32(h))
	binary.LittleEndian.PutUint16(dib[12:], 1)
	binary.LittleEndian.PutUint16(dib[14:], 32)
	k := windows.NewLazySystemDLL("kernel32.dll")
	m, _, _ := k.NewProc("GlobalAlloc").Call(0x42, uintptr(len(dib)))
	p, _, _ := k.NewProc("GlobalLock").Call(m)
	windows.WriteProcessMemory(windows.CurrentProcess(), p, &dib[0], uintptr(len(dib)), nil)
	k.NewProc("GlobalUnlock").Call(m)
	if r, _, err := user32.NewProc("OpenClipboard").Call(0); r == 0 {
		t.Fatal(err)
	}
	user32.NewProc("EmptyClipboard").Call()
	r, _, err := user32.NewProc("SetClipboardData").Call(8, m)
	user32.NewProc("CloseClipboard").Call()
	if r == 0 {
		t.Fatal(err)
	}
}

func TestClipboard(t *testing.T) {
	isolate(t)
	if src, err := readClipboard(); err == nil {
		t.Fatalf("expected an empty private clipboard, got %d items", len(src))
	}
	dir := t.TempDir()
	a, b := filepath.Join(dir, "한글 문서.pdf"), filepath.Join(dir, "b.txt")
	os.WriteFile(a, []byte("pdf"), 0o600)
	os.WriteFile(b, []byte("text"), 0o600)
	if _, err := clipboard.WriteFiles(context.Background(), []string{a, b}); err != nil {
		t.Fatal(err)
	}
	src, err := readClipboard()
	if err != nil || len(src) != 2 || src[0].name != "001-한글_문서.pdf" || src[1].name != "002-b.txt" || src[0].size != 3 {
		t.Fatalf("files: %+v %v", src, err)
	}
	clipboard.WriteFiles(context.Background(), []string{dir})
	if _, err := readClipboard(); err == nil {
		t.Fatal("a folder must be refused")
	}
	setDIB(t, 40, 20)
	src, err = readClipboard()
	if err != nil || len(src) != 1 || src[0].name != "001.png" {
		t.Fatalf("image: %+v %v", src, err)
	}
	r, _ := src[0].open()
	png, _ := io.ReadAll(r)
	if len(png) < 24 || string(png[1:4]) != "PNG" || binary.BigEndian.Uint32(png[16:]) != 40 || binary.BigEndian.Uint32(png[20:]) != 20 {
		t.Fatalf("not a 40x20 PNG: %d bytes", len(png))
	}
	clipboard.Write(context.Background(), clipboard.FmtText, []byte("hello"))
	if _, err := readClipboard(); err == nil {
		t.Fatal("text only must be refused")
	}
}

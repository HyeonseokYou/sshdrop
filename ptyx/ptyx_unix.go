//go:build !windows

// Package ptyx starts a process in a pseudo terminal.
package ptyx

import (
	"os"
	"os/exec"
	"sync"

	"github.com/creack/pty"
)

type PTY struct {
	Backend string
	f       *os.File
	cmd     *exec.Cmd
	once    sync.Once
}

func size(w, h int) *pty.Winsize { return &pty.Winsize{Cols: uint16(w), Rows: uint16(h)} }

func Start(argv []string, w, h int) (*PTY, error) {
	cmd := exec.Command(argv[0], argv[1:]...)
	f, err := pty.StartWithSize(cmd, size(w, h))
	if err != nil {
		return nil, err
	}
	return &PTY{Backend: "unix", f: f, cmd: cmd}, nil
}

func (p *PTY) Read(b []byte) (int, error)  { return p.f.Read(b) }
func (p *PTY) Write(b []byte) (int, error) { return p.f.Write(b) }
func (p *PTY) Resize(w, h int)             { pty.Setsize(p.f, size(w, h)) }
func (p *PTY) Close()                      { p.once.Do(func() { p.f.Close() }) }

func (p *PTY) Wait() (int, error) {
	err := p.cmd.Wait()
	if p.cmd.ProcessState == nil {
		return 1, err
	}
	return p.cmd.ProcessState.ExitCode(), nil
}

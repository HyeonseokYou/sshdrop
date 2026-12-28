package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf16"

	"golang.org/x/sys/windows"
	"golang.org/x/term"
)

func sshPath() (string, error) {
	// Fixed path: Git and Conda ship their own ssh.exe.
	p := filepath.Join(os.Getenv("SystemRoot"), "System32", "OpenSSH", "ssh.exe")
	_, err := os.Stat(p)
	return p, err
}

func setupConsole() (restore func(), err error) {
	in, err := term.MakeRaw(int(os.Stdin.Fd()))
	if err != nil {
		return nil, err
	}
	h := windows.Handle(os.Stdout.Fd())
	var mode uint32
	if err := windows.GetConsoleMode(h, &mode); err != nil {
		term.Restore(int(os.Stdin.Fd()), in)
		return nil, err
	}
	windows.SetConsoleMode(h, mode|windows.ENABLE_PROCESSED_OUTPUT|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING|windows.DISABLE_NEWLINE_AUTO_RETURN)
	return func() {
		windows.SetConsoleMode(h, mode)
		term.Restore(int(os.Stdin.Fd()), in)
	}, nil
}

var hiSurrogate uint16

// readInput calls ReadConsoleW directly: os.Stdin.Read treats Ctrl+Z as EOF.
func readInput(b []byte) (int, error) {
	var w [1024]uint16
	k := 0
	if hiSurrogate != 0 {
		w[0], hiSurrogate, k = hiSurrogate, 0, 1
	}
	var n uint32
	if err := windows.ReadConsole(windows.Handle(os.Stdin.Fd()), &w[k], uint32(len(w)-k), &n, nil); err != nil {
		return 0, err
	}
	u := w[:k+int(n)]
	if l := len(u); l > 0 && u[l-1] >= 0xd800 && u[l-1] < 0xdc00 {
		hiSurrogate, u = u[l-1], u[:l-1]
	}
	return copy(b, string(utf16.Decode(u))), nil
}

// detach gives the transfer ssh its own hidden console, so it cannot change
// the modes of ours.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
}

// shareConnection: OpenSSH for Windows cannot share a connection.
func shareConnection(string, []string) ([]string, func()) { return nil, func() {} }

// onHangup: nothing is cleaned up when the window is closed on Windows.
func onHangup(func()) {}

func systemKorean() bool {
	l, err := windows.GetUserPreferredUILanguages(windows.MUI_LANGUAGE_NAME)
	return err == nil && len(l) > 0 && strings.HasPrefix(l[0], "ko")
}

var downloadDir = func() (string, error) { return windows.KnownFolderPath(windows.FOLDERID_Downloads, 0) }

// popup shows a message without holding up the terminal. The tab title alone is
// easy to miss when many tabs are open.
var popup = func(msg string) {
	text, err1 := windows.UTF16PtrFromString(strings.Map(func(r rune) rune {
		if r == 0 {
			return -1
		}
		return r
	}, msg))
	title, err2 := windows.UTF16PtrFromString("sshdrop")
	if err1 == nil && err2 == nil {
		go windows.MessageBox(0, text, title, windows.MB_ICONWARNING|windows.MB_SETFOREGROUND)
	}
}

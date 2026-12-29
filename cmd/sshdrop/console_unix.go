//go:build !windows

package main

import (
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"

	"golang.org/x/term"
)

func sshPath() (string, error) { return exec.LookPath("ssh") }

func setupConsole() (func(), error) {
	st, err := term.MakeRaw(int(os.Stdin.Fd()))
	if err != nil {
		return nil, err
	}
	return func() { term.Restore(int(os.Stdin.Fd()), st) }, nil
}

func readInput(b []byte) (int, error) { return os.Stdin.Read(b) }

func detach(*exec.Cmd) {}

func systemKorean() bool { return false } // the environment decides

// shareConnection lets transfers use the connection of the terminal session, so
// passwords and MFA are asked only once. It keeps out of the way if the user has
// set up sharing in ~/.ssh/config.
func shareConnection(ssh string, args []string) ([]string, func()) {
	none := func() {}
	opts, dest := splitArgs(args)
	if dest == "" {
		return nil, none
	}
	conf, err := exec.Command(ssh, append(append([]string{"-G"}, opts...), dest)...).Output()
	if err != nil {
		return nil, none
	}
	for _, l := range strings.Split(string(conf), "\n") {
		if v, ok := strings.CutPrefix(l, "controlpath "); ok && v != "none" {
			return nil, none
		}
	}
	dir, err := os.MkdirTemp("/tmp", "sshdrop-") // socket paths must be short; mode 0700
	if err != nil {
		return nil, none
	}
	// Closing the terminal window kills us before deferred calls run. Exiting
	// closes the pty, which hangs up ssh.
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGHUP, syscall.SIGTERM)
	go func() {
		s := <-sig
		os.RemoveAll(dir)
		os.Exit(128 + int(s.(syscall.Signal)))
	}()
	return []string{"-o", "ControlMaster=auto", "-o", "ControlPersist=no", "-o", "ControlPath=" + dir + "/s"}, func() { os.RemoveAll(dir) }
}

var downloadDir = func() (string, error) {
	home, err := os.UserHomeDir()
	if out, xerr := exec.Command("xdg-user-dir", "DOWNLOAD").Output(); xerr == nil { // its name depends on the language
		if d := strings.TrimSpace(string(out)); d != "" && d != home {
			return d, nil
		}
	}
	return home + "/Downloads", err
}

// The title has to do.
var popup = func(string) {}
var popupAsk = func(string, func(bool)) {}

var openSetup = func([]string) {}

//go:build !windows

package main

import (
	"os"
	"os/exec"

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

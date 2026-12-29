//go:build !windows

package main

import "os/exec"

func windowsShell(*host, string) *exec.Cmd { panic("needs Windows") }

func windowsServerTests(string, string, string, string, string, func(string, bool, any)) {}

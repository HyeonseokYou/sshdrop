package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// TestMain also plays the program that openSetup starts, and notes what it got.
func TestMain(m *testing.M) {
	if out := os.Getenv("SSHDROP_TEST_SETUP_WINDOW"); out != "" && len(os.Args) > 1 && os.Args[1] == "setup" {
		var in, console uint32
		e1 := windows.GetConsoleMode(windows.Handle(os.Stdin.Fd()), &in)
		e2 := windows.GetConsoleMode(windows.Handle(os.Stdout.Fd()), &console)
		s := fmt.Sprintf("in=%v out=%v wait=%s args=%q", e1 == nil, e2 == nil, os.Getenv("SSHDROP_WAIT"), os.Args[2:])
		os.WriteFile(out+".tmp", []byte(s), 0o600)
		os.Rename(out+".tmp", out)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// The new window must be a real console, or nobody can read or type in it.
func TestSetupWindow(t *testing.T) {
	isolate(t) // keeps the window off the desktop
	out := filepath.Join(t.TempDir(), "out")
	t.Setenv("SSHDROP_TEST_SETUP_WINDOW", out)
	openSetup([]string{"-p", "22", "-o", `ProxyCommand=a "b c" & d`, "u@h"})
	for range 100 {
		time.Sleep(50 * time.Millisecond)
		if b, err := os.ReadFile(out); err == nil {
			if want := `in=true out=true wait=1 args=["-p" "22" "-o" "ProxyCommand=a \"b c\" & d" "u@h"]`; strings.TrimSpace(string(b)) != want {
				t.Errorf("got  %s\nwant %s", b, want)
			}
			return
		}
	}
	t.Error("the window did not start")
}

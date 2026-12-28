//go:build !windows

package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Closing the terminal window must not leave the control socket folder behind.
func TestHangupRemovesControlDir(t *testing.T) {
	if os.Getenv("SSHDROP_TEST_HANGUP") == "1" { // the process to be signalled
		ssh, err := sshPath()
		if err != nil {
			t.Fatal(err)
		}
		conn, unshare := shareConnection(ssh, []string{"-F", "none", "user@127.0.0.1"})
		if len(conn) == 0 {
			t.Fatal("connection is not shared")
		}
		onHangup(unshare)
		fmt.Println(path.Dir(strings.TrimPrefix(conn[len(conn)-1], "ControlPath=")))
		time.Sleep(time.Minute)
		return
	}
	for _, sig := range []syscall.Signal{syscall.SIGHUP, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestHangupRemovesControlDir$")
			cmd.Env = append(os.Environ(), "SSHDROP_TEST_HANGUP=1")
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer cmd.Process.Kill()
			line, err := bufio.NewReader(out).ReadString('\n')
			dir := strings.TrimSuffix(line, "\n")
			if err != nil || !strings.HasPrefix(dir, "/tmp/sshdrop-") {
				t.Fatalf("no control folder: %q %v", line, err)
			}
			defer os.RemoveAll(dir)
			if _, err := os.Stat(dir); err != nil {
				t.Fatal(err)
			}
			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			select {
			case err = <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("still running")
			}
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 128+int(sig) {
				t.Errorf("exit: %v, want code %d", err, 128+int(sig))
			}
			if _, err := os.Stat(dir); !os.IsNotExist(err) {
				t.Errorf("%s was left behind (%v)", dir, err)
			}
		})
	}
}

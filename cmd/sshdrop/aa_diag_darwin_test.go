package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.design/x/clipboard"
)

// Temporary diagnosis. Fails on purpose so that the log is shown.
func TestAADiag(t *testing.T) {
	ctx := context.Background()
	read := func() string {
		p, err := clipboard.ReadFiles(ctx)
		return fmt.Sprintf("files=%d err=%v", len(p), err)
	}
	if os.Getenv("DIAG_CHILD") == "1" {
		fmt.Println("CHILD", read())
		return
	}
	child := func() string {
		c := exec.Command(os.Args[0], "-test.run=^TestAADiag$")
		c.Env = append(os.Environ(), "DIAG_CHILD=1")
		out, _ := c.CombinedOutput()
		return strings.SplitN(string(out), "\n", 2)[0]
	}
	info := func() string {
		out, err := exec.Command("osascript", "-e", "clipboard info").CombinedOutput()
		return strings.TrimSpace(string(out)) + fmt.Sprint(" ", err)
	}
	v, _ := exec.Command("sw_vers", "-productVersion").Output()
	t.Logf("macOS %s", v)
	dir := t.TempDir()
	set := func(f string) { osascript(t, "set the clipboard to POSIX file %q", f) }
	inProc, fresh := 0, 0
	for i := range 40 {
		f := filepath.Join(dir, fmt.Sprintf("f%d.txt", i))
		os.WriteFile(f, []byte("x"), 0o600)
		set(f)
		if i%2 == 1 { // a new process does the first read
			if c := child(); !strings.Contains(c, "files=1") {
				fresh++
				t.Logf("%d fresh process: %s | here: %s | info: %s", i, c, read(), info())
			}
			continue
		}
		if r := read(); !strings.Contains(r, "files=1") {
			inProc++
			t.Logf("%d here: %s | info: %s | fresh: %s", i, r, info(), child())
			time.Sleep(time.Second)
			t.Logf("   after 1s here: %s | fresh: %s | formats: %v", read(), child(), func() (o []string) { fs, _ := clipboard.Formats(ctx); for _, f := range fs { o = append(o, f.MIME()) }; return }())
			set(f)
			t.Logf("   set again: here %s | fresh %s", read(), child())
		}
	}
	t.Errorf("failed reads: same process %d/20, fresh process %d/20", inProc, fresh)
}

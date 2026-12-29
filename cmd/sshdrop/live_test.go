package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestLive sends one tiny file to a real server and gets it back by a relative
// path: SSHDROP_LIVE="-p 22 user@host".
func TestLive(t *testing.T) {
	target := os.Getenv("SSHDROP_LIVE")
	if target == "" {
		t.Skip("set SSHDROP_LIVE to run")
	}
	ssh, err := sshPath()
	if err != nil {
		t.Fatal(err)
	}
	const text = "sshdrop 전송 시험\n"
	srv := &server{ssh: ssh, args: strings.Fields(target)}
	var paths []string
	err = srv.try(context.Background(), func() (err error) {
		paths, err = srv.upload(context.Background(), &batch{roots: []string{"001-sshdrop_시험.txt"}, files: []source{{name: "001-sshdrop_시험.txt", size: int64(len(text)), mode: 0o600,
			open: func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(text)), nil }}}}, 7, func(int) {})
		return
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Log(paths[0])
	dir := t.TempDir()
	old := downloadDir
	downloadDir = func() (string, error) { return dir, nil }
	defer func() { downloadDir = old }()
	rel := paths[0]
	if !srv.windows { // looked up from the working folders
		rel = rel[strings.Index(rel, "inbox/"):]
	}
	want, err := remotePaths("저장: " + rel + "에 저장했습니다")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	saved, _, err := srv.receive(context.Background(), want, func(int64) {})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "sshdrop", saved[0]))
	if string(got) != text {
		t.Fatalf("got %q", got)
	}
	t.Logf("found %s and got it back in %.1fs", rel, time.Since(start).Seconds())
}

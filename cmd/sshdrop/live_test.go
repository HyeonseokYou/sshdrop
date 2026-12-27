package main

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"
)

// TestLive sends one tiny file to a real server: SSHDROP_LIVE="-p 22 user@host".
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
	paths, err := upload(context.Background(), ssh, nil, strings.Fields(target), &batch{roots: []string{"001-sshdrop_시험.txt"}, files: []source{{name: "001-sshdrop_시험.txt", size: int64(len(text)), mode: 0o600,
		open: func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(text)), nil }}}}, func(int) {})
	if err != nil {
		t.Fatal(err)
	}
	t.Log(paths[0])
}

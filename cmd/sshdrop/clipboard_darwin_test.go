package main

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/text/unicode/norm"
)

func osascript(t *testing.T, format string, a ...any) {
	t.Helper()
	if out, err := exec.Command("osascript", "-e", fmt.Sprintf(format, a...)).CombinedOutput(); err != nil {
		t.Fatalf("osascript: %v: %s", err, out)
	}
}

func readFirst(t *testing.T, root string) []byte {
	t.Helper()
	b, err := readClipboard(context.Background())
	// osascript can return a moment before other programs see the new clipboard.
	for i := 0; i < 30 && (err != nil || len(b.roots) != 1 || b.roots[0] != root); i++ {
		time.Sleep(100 * time.Millisecond)
		b, err = readClipboard(context.Background())
	}
	if err != nil || len(b.files) != 1 || len(b.roots) != 1 || b.roots[0] != root || b.files[0].name != root {
		t.Fatalf("want %q: %+v %v", root, b, err)
	}
	r, err := b.files[0].open()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	data, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// It OVERWRITES the clipboard of the logged-in user, so it runs only when asked
// to. The clipboard is set by another program, as in real use.
func TestClipboardDarwin(t *testing.T) {
	if os.Getenv("SSHDROP_TEST_CLIPBOARD") != "1" {
		t.Skip("set SSHDROP_TEST_CLIPBOARD=1 to run; it overwrites the clipboard")
	}
	dir := t.TempDir()
	txt := filepath.Join(dir, norm.NFD.String("한글 문서.txt"))
	if err := os.WriteFile(txt, []byte("text"), 0o600); err != nil {
		t.Fatal(err)
	}
	osascript(t, "set the clipboard to POSIX file %q", txt)
	if got := readFirst(t, norm.NFC.String("001-한글_문서.txt")); string(got) != "text" {
		t.Fatalf("file: %q", got)
	}

	img := filepath.Join(dir, "a.png")
	f, err := os.Create(img)
	if err != nil {
		t.Fatal(err)
	}
	err = png.Encode(f, image.NewRGBA(image.Rect(0, 0, 40, 20)))
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	osascript(t, "set the clipboard to (read (POSIX file %q) as «class PNGf»)", img)
	got := readFirst(t, "001.png")
	if c, err := png.DecodeConfig(bytes.NewReader(got)); err != nil || c.Width != 40 || c.Height != 20 {
		t.Fatalf("not a 40x20 PNG: %d bytes, %v", len(got), err)
	}

	osascript(t, `set the clipboard to "hello"`)
	b, err := readClipboard(context.Background())
	for i := 0; i < 30 && err == nil; i++ {
		time.Sleep(100 * time.Millisecond)
		b, err = readClipboard(context.Background())
	}
	if err == nil {
		t.Fatalf("text only must be refused: %+v", b)
	}
}

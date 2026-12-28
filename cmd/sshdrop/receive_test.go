package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRemotePaths(t *testing.T) {
	for in, want := range map[string]string{
		"/home/u/report.pdf":        "/home/u/report.pdf",
		"  `/home/u/report.pdf`.\n": "/home/u/report.pdf",
		"● 보고서를 만들었습니다: /home/u/보고서 최종.pdf": "/home/u/보고서 최종.pdf",
		"\"~/out/a b.txt\"":                            "~/out/a b.txt",
		"/srv/app/main.go:12":                          "/srv/app/main.go",
		"- /a/one.txt\r\n- /a/two.txt\r\n":             "/a/one.txt|/a/two.txt",
		"/home/u/project/very/long/na\n  me/report.md": "/home/u/project/very/long/name/report.md",
		"/data/out/":                                   "/data/out/",
		"docs/report.md":                               "docs/report.md",
		"  - `navy-server/docs/status.md`,":            "navy-server/docs/status.md",
		"@./docs/a.md:12":                              "docs/a.md",
		"report.pdf":                                   "report.pdf",
		"docs/a.md\ndocs/b.md":                         "docs/a.md|docs/b.md",
		"docs/very/long-na\n  me/report.md":            "docs/very/long-name/report.md",
		"ssh -p 2222 user@10.0.0.1\r\n":                "",
		"https://example.com/a.pdf":                    "",
		"Ctrl+Alt+D":                                   "",
		"":                                             "",
		"/":                                            "",
		"/a/x.txt\n/b/x.txt":                           "",
		`C:\Users\u\a.txt`:                             "",
	} {
		got, err := remotePaths(in)
		if strings.Join(got, "|") != want || (err == nil) != (want != "") {
			t.Errorf("%q: %q %v, want %q", in, got, err, want)
		}
	}
}

// A hostile server must not be able to write outside the download folder.
func TestUnpackHostile(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "in")
	os.Mkdir(dir, 0o700)
	var b bytes.Buffer
	b.WriteString("Welcome!\nSSHDROP-BEGIN\n")
	w := tar.NewWriter(&b)
	names := []string{"../evil1", "/evil2", "a/../../evil3", `..\evil4`, `C:\evil5`, "ok.txt:stream", "CON", "nul.txt", "dots...", "./good/한글.txt"}
	for _, n := range names {
		w.WriteHeader(&tar.Header{Name: n, Size: 1, Mode: 0o644, Typeflag: tar.TypeReg})
		w.Write([]byte("x"))
	}
	w.WriteHeader(&tar.Header{Name: "link", Linkname: base, Typeflag: tar.TypeSymlink})
	w.WriteHeader(&tar.Header{Name: "link/evil6", Size: 1, Mode: 0o644, Typeflag: tar.TypeReg})
	w.Write([]byte("x"))
	w.WriteHeader(&tar.Header{Name: "hard", Linkname: "../x", Typeflag: tar.TypeLink})
	w.Close()
	skipped, err := unpack(bufio.NewReader(&b), dir, func(int64) {})
	if err != nil || skipped != 2 {
		t.Fatal("skipped", skipped, err)
	}
	outside, _ := os.ReadDir(base)
	if len(outside) != 1 {
		t.Fatalf("written outside the folder: %v", outside)
	}
	files := 0
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if d.Type().IsRegular() {
			files++
		} else if !d.IsDir() {
			t.Error("not a plain file:", p)
		}
		return nil
	})
	if files != len(names)+1 {
		t.Errorf("%d files, want %d", files, len(names)+1)
	}
	if _, err := os.Stat(filepath.Join(dir, "good", "한글.txt")); err != nil {
		t.Error(err)
	}
}

func TestUnusedName(t *testing.T) {
	dir := t.TempDir()
	for _, want := range []string{"a.txt", "a (2).txt", "a (3).txt"} {
		got := unusedName(dir, "a.txt")
		if got != want {
			t.Errorf("got %q want %q", got, want)
		}
		os.WriteFile(filepath.Join(dir, got), nil, 0o600)
	}
}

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
		`C:\Users\u\a b.txt`:                           "C:/Users/u/a b.txt",
		`docs\a.md`:                                    "docs/a.md",
		`\\nas\share\a.txt`:                            "",
	} {
		rs, err := remotePaths(in)
		var got []string
		for _, r := range rs {
			got = append(got, r[0])
		}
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

// What people really select on a screen. The clean path must be among the
// alternatives, and the text as copied must come first.
func TestRemotePathsWithWordsAround(t *testing.T) {
	for in, want := range map[string]string{
		"docs/status.md에":                      "docs/status.md",
		"docs/status.md에 저장했습니다":               "docs/status.md",
		"docs/status.md 파일":                    "docs/status.md",
		"docs/status.md(새 파일)":                 "docs/status.md",
		"docs/status.md (12KB)":                "docs/status.md",
		"Write(docs/status.md)":                "docs/status.md",
		"● Update(docs/status.md)":             "docs/status.md",
		"docs/status.md:12-20":                 "docs/status.md",
		"docs/status.md#L12":                   "docs/status.md",
		"**docs/status.md**":                   "docs/status.md",
		"[status](docs/status.md)":             "docs/status.md",
		"파일: docs/status.md":                   "docs/status.md",
		"└ docs/status.md":                     "docs/status.md",
		"│ docs/status.md │":                   "docs/status.md",
		"docs/회의록.md입니다":                       "docs/회의록.md",
		"docs/회의록 최종.md를":                      "docs/회의록 최종.md",
		"/home/u/p/docs/status.md에":            "/home/u/p/docs/status.md",
		"/home/u/p/docs/status.md 에 있습니다":      "/home/u/p/docs/status.md",
		"저장: ~/p/docs/status.md 입니다":           "~/p/docs/status.md",
		"docs/a.tar.gz에":                       "docs/a.tar.gz",
		"my.dir/v1.2/x.md에":                    "my.dir/v1.2/x.md",
		"navy-server/docs\n  /status.md":       "navy-server/docs/status.md",
		"navy-server/docs/status.m\n  d":       "navy-server/docs/status.md",
		"docs/status.md\n에 저장했습니다":             "docs/status.md",
		"결과: docs/out 폴더":                      "docs/out",
		"● 저장: C:\\Users\\u\\보고서.pdf에 저장했습니다":  "C:/Users/u/보고서.pdf",
		"Write(D:\\work\\a.md)":                "D:/work/a.md",
		"status.md에":                           "status.md",
		"docs/status.md, docs/plan.md":         "docs/status.md|docs/plan.md",
		"docs/status.md와 docs/plan.md를 만들었습니다": "docs/status.md|docs/plan.md",
	} {
		rs, err := remotePaths(in)
		var got []string
		for _, r := range rs {
			found := r[len(r)-1]
			for _, w := range strings.Split(want, "|") {
				for _, a := range r {
					if a == w {
						found = a
					}
				}
			}
			got = append(got, found)
		}
		if err != nil || strings.Join(got, "|") != want {
			t.Errorf("%q: %q %v, want %q", in, rs, err, want)
		}
	}
	// A shorter name must never replace a path whose folder is known.
	for _, in := range []string{"docs/회의록 최종.md", "app/[id]/page (1).tsx"} {
		rs, _ := remotePaths(in)
		if len(rs) != 1 || rs[0][0] != in {
			t.Errorf("%q: %q", in, rs)
			continue
		}
		for _, a := range rs[0] {
			if !strings.Contains(a, "/") {
				t.Errorf("%q could fetch another file: %q", in, a)
			}
		}
	}
	rs, _ := remotePaths("비밀/계약서 원본.pdf에 저장")
	if s := shape(rs); s != "relative,extra-text,spaces" {
		t.Errorf("shape %q", s)
	}
}

func TestPowershellFitsCmd(t *testing.T) {
	for name, script := range map[string]string{"upload": winUpload, "send": winSend, "add key": winAddKey} {
		if n := len(powershell(script)); n > 7900 {
			t.Errorf("%s: %d characters, cmd allows 8191", name, n)
		}
	}
	for name, script := range map[string]string{"upload": script, "send": sendScript} {
		if strings.Contains(script, "'") {
			t.Errorf("%s: a single quote ends the sh command", name)
		}
	}
}

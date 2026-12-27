package main

import (
	"bytes"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestFilter(t *testing.T) {
	for _, c := range []struct{ name, in, out, hits string }{
		{"legacy", "a\x1b\x16b", "ab", "legacy"},
		{"kitty", "\x1b[118;7u", "", "kitty"},
		{"kitty numlock+release", "\x1b[118;135:1u\x1b[118;135:3u", "", "kitty"},
		{"kitty hangul key", "\x1b[12621;7u", "", "kitty"},
		{"kitty hangul with base key", "\x1b[12621::118;7u", "", "kitty"},
		{"win32 down+up", "\x1b[86;47;22;1;10;1_\x1b[86;47;22;0;10;1_", "", "win32"},
		{"win32 behind IME", "\x1b[229;47;0;1;10;1_", "", "win32"},
		{"ctrl+shift+alt+v kept", "\x1b[118;8u", "\x1b[118;8u", ""},
		{"ctrl+v kept", "\x16\x1b[118;5u", "\x16\x1b[118;5u", ""},
		{"alt+v kept", "\x1bv", "\x1bv", ""},
		{"i and x kept when unused", "\x1b\x09\x1b[120;7u\x1b[120;7:3u", "\x1b\x09\x1b[120;7u\x1b[120;7:3u", ""},
		{"arrows, ctrl+z, hangul kept", "\x1b[A\x1a한글까뀌값닭", "\x1b[A\x1a한글까뀌값닭", ""},
		{"paste never triggers", "\x1b[200~x\x1b\x16\x1b[118;7uy\x1b[201~\x1b\x16", "\x1b[200~x\x1b\x16\x1b[118;7uy\x1b[201~", "legacy"},
		{"double esc", "\x1b\x1b[A", "\x1b\x1b[A", ""},
	} {
		// Every split point must behave the same as one read.
		for cut := 0; cut <= len(c.in); cut++ {
			var hits []string
			f := Filter{On: func(k byte, enc string) ([]byte, bool) {
				if k == 'v' {
					hits = append(hits, enc)
				}
				return nil, k == 'v'
			}}
			out := string(f.Feed([]byte(c.in[:cut]))) + string(f.Feed([]byte(c.in[cut:]))) + string(f.Flush())
			if out != c.out || strings.Join(hits, ",") != c.hits {
				t.Errorf("%s cut=%d: out=%q hits=%q", c.name, cut, out, hits)
			}
		}
	}
}

func TestTyped(t *testing.T) {
	for in, want := range map[string]bool{
		"a": true, "한": true, "\x1b[A": true, "\x1b[97;1u": true, "\x1b[65;30;97;1;0;1_": true, "\x1b[200~x\x1b[201~": true,
		"\x1b[I\x1b[O": false, "\x1b[<0;1;1M": false, "\x1b[118;7:3u": false, "\x1b[57442;5u": false,
		"\x1b[17;29;0;1;8;1_": false, "\x1b[65;30;97;0;0;1_": false, "\x1b[?61;4c": false,
	} {
		f := Filter{On: func(byte, string) ([]byte, bool) { return nil, false }}
		f.Feed([]byte(in))
		if f.Typed != want {
			t.Errorf("%q: typed=%v", in, f.Typed)
		}
	}
}

func TestScreen(t *testing.T) {
	stream := "가나\x1b[31m빨강\x1b]8;;http://x\x1b\\link\x1b]0;title\x07\x1b[?1049;2004h끝"
	for cut := 0; cut <= len(stream); cut++ { // our title must never split anything
		var b bytes.Buffer
		s := &screen{w: &b}
		s.Write([]byte(stream[:cut]))
		s.inject("<T>")
		s.Write([]byte(stream[cut:]))
		got := b.String()
		at := strings.Index(got, "<T>")
		if at < 0 || strings.Replace(got, "<T>", "", 1) != stream || !s.paste || s.lastTitle("x") != "title" {
			t.Fatalf("cut %d: %q paste=%v", cut, got, s.paste)
		}
		for _, whole := range []string{"가", "빨", "\x1b[31m", "\x1b]8;;http://x\x1b\\", "\x1b]0;title\x07", "\x1b[?1049;2004h"} {
			if !strings.Contains(got, whole) {
				t.Fatalf("cut %d split %q: %q", cut, whole, got)
			}
		}
	}
}

func TestSplitArgs(t *testing.T) {
	for in, want := range map[string]string{
		"myhost":                          "|myhost",
		"-p 2222 u@h":                     "-p 2222|u@h",
		"-p2222 u@h":                      "-p 2222|u@h",
		"-4tp 2222 -i key u@h ls -la":     "-4 -p 2222 -i key|u@h",
		"-L 1:h:1 -D9 -N -J jump u@h":     "-J jump|u@h",
		"u@h -p 22 tmux attach -t x":      "-p 22|u@h",
		"-o ProxyCommand=none -- u@h cmd": "-o ProxyCommand=none|u@h",
	} {
		o, d := splitArgs(strings.Fields(in))
		if got := strings.Join(o, " ") + "|" + d; got != want {
			t.Errorf("%s: got %q want %q", in, got, want)
		}
	}
}

func TestSafeName(t *testing.T) {
	for in, want := range map[string]string{
		"보고서 최종 (1).pdf": "보고서_최종__1_.pdf", "a'b\"$(x)`;\n.txt": "a_b___x____.txt", "-rf": "-rf",
		"\u1112\u1161\u11ab\u1100\u1173\u11af.pdf": "한글.pdf", // as macOS stores it
	} {
		if got := safeName(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
	if n := safeName(strings.Repeat("긴", 200) + ".pdf"); len(n) > 150 || !strings.HasSuffix(n, "긴.pdf") {
		t.Errorf("long name: %d %q", len(n), n)
	}
}

func TestLogHidesFileNames(t *testing.T) {
	dir := t.TempDir()
	_, missing := fileSources([]string{filepath.Join(dir, "secret.pdf")})
	_, folder := fileSources([]string{dir})
	server := explain("tar: 001-secret.pdf: something odd", errors.New("exit status 1"))
	for _, err := range []error{missing, folder, server} {
		if err == nil {
			t.Fatal("expected an error")
		}
		if l := logText(err); strings.Contains(l, "secret") || strings.Contains(l, filepath.Base(dir)) {
			t.Errorf("log would contain a file name: %q", l)
		}
	}
	if !strings.Contains(missing.Error(), "secret.pdf") {
		t.Error("the user should see which file failed")
	}
}

func TestSizeText(t *testing.T) {
	for n, want := range map[int64]string{0: "0B", 999: "999B", 1000: "1.0KB", 1536: "1.5KB", 30 << 20: "30.0MB", 1023 << 20: "1.0GB", 250 << 20: "250MB", 5 << 30: "5.0GB"} {
		if got := sizeText(n); got != want {
			t.Errorf("%d: got %s want %s", n, got, want)
		}
	}
}

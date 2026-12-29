package main

import (
	"bytes"
	"context"
	"errors"
	"os"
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
	_, missing := collect(context.Background(), []string{filepath.Join(t.TempDir(), "secret.pdf")})
	server := explain("tar: 001-secret.pdf: something odd", errors.New("exit status 1"))
	for _, err := range []error{missing, server} {
		if err == nil {
			t.Fatal("expected an error")
		}
		if l := logText(err); strings.Contains(l, "secret") {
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

func TestPasteHold(t *testing.T) {
	file := `C:\x\a.txt`
	if !onWindows {
		file = "/x/a.txt"
	}
	for _, c := range []struct{ in, out, drops string }{
		{"\x1b[200~" + file + "\x1b[201~", "", file},
		{"a\x1b[200~" + file + "\x1b[201~b", "ab", file},
		{"\x1b[200~hello 안녕\r\x1b[201~", "\x1b[200~hello 안녕\r\x1b[201~", ""},
		{"\x1b[200~" + file + ".no\x1b[201~", "\x1b[200~" + file + ".no\x1b[201~", ""},
		{"\x1b[200~ab\x1b[201~\x1b[200~\x1b[201~", "\x1b[200~ab\x1b[201~\x1b[200~\x1b[201~", ""},
	} {
		for cut := 0; cut <= len(c.in); cut++ {
			drops := ""
			f := Filter{On: func(byte, string) ([]byte, bool) { return nil, false }, OnPaste: func(s string, marked bool) bool {
				if !marked {
					t.Errorf("%q cut=%d: not marked", c.in, cut)
				}
				if s == file {
					drops += s
				}
				return s == file
			}}
			out := string(f.Feed([]byte(c.in[:cut]))) + string(f.Feed([]byte(c.in[cut:]))) + string(f.Flush())
			if out != c.out || drops != c.drops {
				t.Errorf("%q cut=%d: out=%q drops=%q", c.in, cut, out, drops)
			}
		}
	}
	// without bracketed paste
	hit := ""
	f := Filter{On: func(byte, string) ([]byte, bool) { return nil, false }, OnPaste: func(s string, marked bool) bool { hit = s; return s == file && !marked }}
	if out := string(f.Feed([]byte(file))) + string(f.Flush()); out != "" || hit != file || f.Typed {
		t.Errorf("raw drop: out=%q hit=%q typed=%v", out, hit, f.Typed)
	}
	if out := string(f.Feed([]byte(file+"x"))) + string(f.Flush()); out != file+"x" || !f.Typed {
		t.Errorf("raw paste: out=%q", out)
	}
	for next, sent := range map[string]bool{"\r": false, "\x1b[13;28;13;1;0;1_": false, "\x1b[13u": false, "x": false, "\x1b[I": true, "\x1b[<0;1;1m": true} {
		hit = ""
		out := string(f.Feed([]byte(file))) + string(f.Feed([]byte(next))) + string(f.Flush())
		if sent && out != next || !sent && out != file+next {
			t.Errorf("path followed by %q: out=%q", next, out)
		}
	}
	big := "\x1b[200~" + file + strings.Repeat("y", 100_000) + "\x1b[201~"
	if out := string(f.Feed([]byte(big))); out != big {
		t.Error("a huge paste must pass unchanged")
	}
}

func TestSplitPaths(t *testing.T) {
	for _, c := range []struct {
		in, want string
		win      bool
	}{
		{`"C:\a b\c.txt" D:\x.pdf`, `C:\a b\c.txt|D:\x.pdf`, true},
		{`/a\ b/c\(1\).txt '/x y/z'\''s' "/q w" `, `/a b/c(1).txt|/x y/z's|/q w`, false},
		{`file:///home/u/%ED%95%9C%20a.txt`, "/home/u/한 a.txt", false},
	} {
		got, ok := splitPaths(c.in, c.win)
		if !ok || strings.Join(got, "|") != c.want {
			t.Errorf("%s: %q %v", c.in, got, ok)
		}
	}
	if _, ok := splitPaths(`"C:\a`, true); ok {
		t.Error("unclosed quote accepted")
	}
}

func TestCollectFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "내 폴더")
	os.MkdirAll(filepath.Join(dir, "src", "[id] x"), 0o700)
	os.WriteFile(filepath.Join(dir, "src", "[id] x", "p (1).tsx"), []byte("abc"), 0o600)
	b, err := collect(context.Background(), []string{dir})
	if err != nil || b.count() != 1 || b.size() != 3 || b.roots[0] != "001-내_폴더" {
		t.Fatalf("%+v %v", b, err)
	}
	if last := b.files[len(b.files)-1].name; last != "001-내_폴더/src/[id] x/p (1).tsx" {
		t.Error("names inside a folder must not change:", last)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := collect(ctx, []string{dir}); err == nil {
		t.Error("cancel ignored")
	}
}

func TestConfig(t *testing.T) {
	p := filepath.Join(t.TempDir(), "new", "config")
	old := configPath
	configPath = func() (string, error) { return p, nil }
	defer func() { configPath = old }()
	if c := loadConfig(); c != defaults {
		t.Errorf("without a file: %+v", c)
	}
	if configCommand([]string{"ask-above", "5GB"}) != 0 || configCommand([]string{"keep-days", "30"}) != 0 {
		t.Fatal("cannot change settings")
	}
	if c := loadConfig(); c != (config{5 << 30, 30, true}) {
		t.Errorf("after changing: %+v", c)
	}
	if configCommand([]string{"offer-setup", "no"}) != 0 || loadConfig().offerSetup || configCommand([]string{"offer-setup", "yes"}) != 0 {
		t.Error("offer-setup cannot be changed")
	}
	if remember("u@h:22", "no"); known("u@h:22") != "no" || known("u@h:2222") != "" {
		t.Error("answer not remembered")
	}
	if remember("u@h:22", "key"); known("u@h:22") != "key" {
		t.Error("a later setup must count")
	}
	for _, bad := range [][]string{{"offer-setup", "maybe"}, {"ask-above", "lots"}, {"ask-above", "-1GB"}, {"ask-above", "9999999999TB"}, {"keep-days", "-1"}, {"keep-days", "7; rm"}, {"colour", "red"}, {"ask-above"}} {
		if configCommand(bad) == 0 {
			t.Errorf("%q accepted", bad)
		}
	}
	if c := loadConfig(); c != (config{5 << 30, 30, true}) {
		t.Errorf("a refused value changed something: %+v", c)
	}
	os.WriteFile(p, []byte("ask-above=nonsense\r\nkeep-days = 0\r\n"), 0o600)
	if c := loadConfig(); c != (config{defaults.askAbove, 0, true}) {
		t.Errorf("edited by hand: %+v", c)
	}
	for in, want := range map[string]int64{"0": 0, "500MB": 500 << 20, "1.5gb": 3 << 29, "2 G": 2 << 30, "2147483648B": 2 << 30} {
		if got, err := parseSize(in); err != nil || got != want {
			t.Errorf("%s: %d %v", in, got, err)
		}
	}
}

func TestReceiveKeys(t *testing.T) {
	for in, want := range map[string]byte{"\x1b\x07": 'g', "\x1b[103;7u": 'g', "\x1b[12622;7u": 'g', "\x1b[71;34;7;1;10;1_": 'g', "\x1b\x04": 'd', "\x1b[100;7u": 'd'} {
		var got byte
		f := Filter{On: func(k byte, _ string) ([]byte, bool) { got = k; return nil, true }}
		if out := f.Feed([]byte(in)); got != want || len(out) != 0 {
			t.Errorf("%q: %c %q", in, got, out)
		}
	}
}

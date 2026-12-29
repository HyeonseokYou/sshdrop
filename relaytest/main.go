// Starts a loopback SSH server and compares what it receives through plain ssh
// with what it receives through sshdrop. Usage: relaytest <ssh> <sshdrop>
package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/HyeonseokYou/sshdrop/ptyx"
)

type rec struct {
	mu   sync.Mutex
	in   bytes.Buffer
	size string
	ch   ssh.Channel
	up   chan struct{}
}

func serve(l net.Listener, r *rec) {
	_, key, _ := ed25519.GenerateKey(nil)
	signer, _ := ssh.NewSignerFromKey(key)
	cfg := &ssh.ServerConfig{NoClientAuth: true}
	cfg.AddHostKey(signer)
	c, err := l.Accept()
	if err != nil {
		return
	}
	_, chans, reqs, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		fmt.Println("handshake:", err)
		return
	}
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		ch, rq, _ := nc.Accept()
		go func() {
			for q := range rq {
				p := q.Payload
				if q.Type == "pty-req" {
					p = p[4+binary.BigEndian.Uint32(p):]
				}
				if q.Type == "pty-req" || q.Type == "window-change" {
					r.mu.Lock()
					r.size = fmt.Sprintf("%dx%d", binary.BigEndian.Uint32(p), binary.BigEndian.Uint32(p[4:]))
					r.mu.Unlock()
				}
				if q.WantReply {
					q.Reply(true, nil)
				}
				if q.Type == "shell" {
					r.ch = ch
					close(r.up)
				}
			}
		}()
		go func() {
			b := make([]byte, 4096)
			for {
				n, e := ch.Read(b)
				r.mu.Lock()
				r.in.Write(b[:n])
				r.mu.Unlock()
				if e != nil {
					return
				}
			}
		}()
	}
}

var modes = []struct{ name, seq string }{
	{"bracketed paste on", "\x1b[?2004h"}, {"kitty keyboard on", "\x1b[>1u"}, {"mouse on", "\x1b[?1000h"}, {"SGR mouse on", "\x1b[?1006h"},
	{"focus events on", "\x1b[?1004h"}, {"sync output", "\x1b[?2026h"}, {"OSC 52 clipboard", "\x1b]52;c;aGk=\x07"}, {"OSC 8 link", "\x1b]8;;http://x.test"},
	{"truecolor", "38;2;1;2;3"}, {"hangul text", "한글 까뀌 값닭"},
}
var keys = []struct{ name, seq string }{
	{"hangul", "한글 까뀌 값닭"}, {"arrow up", "\x1b[A"}, {"ctrl+c", "\x03"}, {"ctrl+z", "\x1a"}, {"ctrl+d", "\x04"}, {"lone esc", "\x1b"}, {"tab", "\t"}, {"shift+tab", "\x1b[Z"}, {"backspace", "\x7f"}, {"enter", "\r"}, {"alt+v", "\x1bv"}, {"emoji", "😀"},
	{"kitty shift+enter", "\x1b[13;2u"}, {"SGR mouse click", "\x1b[<0;10;5M"}, {"focus in", "\x1b[I"}, {"paste block", "\x1b[200~가나 다\x1b[201~"}, {"long paste", strings.Repeat("긴 붙여넣기 text ", 400)},
	{"HOTKEY legacy", "\x1b\x16"}, {"HOTKEY kitty", "\x1b[118;7u"},
}

func session(label string, argv []string) map[string]string {
	res := map[string]string{}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	defer l.Close()
	r := &rec{up: make(chan struct{})}
	go serve(l, r)
	null := os.DevNull
	argv = append(argv, "-F", "none", "-p", fmt.Sprint(l.Addr().(*net.TCPAddr).Port), "-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile="+null, "-o", "GlobalKnownHostsFile="+null, "-o", "LogLevel=ERROR", "-o", "EscapeChar=none", "tester@127.0.0.1")
	p, err := ptyx.Start(argv, 100, 30)
	if err != nil {
		panic(err)
	}
	var mu sync.Mutex
	var out bytes.Buffer
	go func() {
		b := make([]byte, 8192)
		for {
			n, e := p.Read(b)
			mu.Lock()
			out.Write(b[:n])
			mu.Unlock()
			if bytes.Contains(b[:n], []byte("\x1b[c")) { // act like a terminal
				p.Write([]byte("\x1b[?61;4;6;7;14;21;22;23;24;28;32;42c"))
			}
			if e != nil {
				return
			}
		}
	}()
	select {
	case <-r.up:
	case <-time.After(15 * time.Second):
		mu.Lock()
		fmt.Printf("%s: no shell; output %q\n", label, out.String())
		os.Exit(1)
	}
	size := func() string { r.mu.Lock(); defer r.mu.Unlock(); return r.size }
	res["initial size"] = size()
	time.Sleep(300 * time.Millisecond)
	take := func(want int) string { // until enough bytes, then a short settle
		for i := 0; i < 60; i++ {
			r.mu.Lock()
			n := r.in.Len()
			r.mu.Unlock()
			if n >= want {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		time.Sleep(60 * time.Millisecond)
		r.mu.Lock()
		defer r.mu.Unlock()
		s := r.in.String()
		r.in.Reset()
		return s
	}
	take(0)
	for _, k := range keys {
		p.Write([]byte(k.seq))
		got := take(len(k.seq))
		if got == k.seq {
			got = "same"
		} else if len(got) > 60 {
			got = fmt.Sprintf("DIFF len %d of %d", len(got), len(k.seq))
		} else {
			got = fmt.Sprintf("%q", got)
		}
		res["in  "+k.name] = got
	}
	mu.Lock()
	out.Reset()
	mu.Unlock()
	for _, m := range modes {
		s := m.seq
		if m.name == "OSC 8 link" {
			s += "\x1b\\link\x1b]8;;\x1b\\"
		}
		if m.name == "truecolor" {
			s = "\x1b[38;2;1;2;3mC\x1b[0m"
		}
		r.ch.Write([]byte(s + "\r\n"))
	}
	time.Sleep(700 * time.Millisecond)
	mu.Lock()
	o := out.String()
	mu.Unlock()
	for _, m := range modes {
		if strings.Contains(o, m.seq) {
			res["out "+m.name] = "same"
		} else {
			res["out "+m.name] = "LOST"
		}
	}
	take(0)
	for _, k := range kittyKeys { // the remote app has now turned kitty mode on
		p.Write([]byte(k.seq))
		res["k   "+k.name] = fmt.Sprintf("%q", take(1))
	}
	for _, d := range [][2]int{{140, 45}, {90, 25}, {120, 40}} {
		want := fmt.Sprintf("%dx%d", d[0], d[1])
		t0 := time.Now()
		p.Resize(d[0], d[1])
		for size() != want && time.Since(t0) < 4*time.Second {
			time.Sleep(10 * time.Millisecond)
		}
		res["resize"] += "ok "
		if size() != want {
			res["resize"] += "(LOST) "
		}
		latMu.Lock()
		lat[label] = append(lat[label], time.Since(t0).Milliseconds())
		latMu.Unlock()
	}
	r.ch.SendRequest("exit-status", false, ssh.Marshal(struct{ S uint32 }{7}))
	r.ch.Close()
	done := make(chan int, 1)
	go func() { c, _ := p.Wait(); done <- c }()
	select {
	case c := <-done:
		res["exit code 7"] = fmt.Sprint(c)
	case <-time.After(6 * time.Second):
		res["exit code 7"] = "HANG"
	}
	return res
}

// What Windows Terminal sends (win32-input-mode) after ConPTY asks for it.
var kittyKeys = []struct{ name, seq string }{
	{"a", "\x1b[65;30;97;1;0;1_\x1b[65;30;97;0;0;1_"},
	{"hangul", "\x1b[0;0;44620;1;0;1_\x1b[0;0;44620;0;0;1_"},
	{"shift+enter", "\x1b[13;28;13;1;16;1_\x1b[13;28;13;0;16;1_"},
	{"ctrl+c", "\x1b[67;46;3;1;8;1_\x1b[67;46;3;0;8;1_"},
	{"mouse click", "\x1b[<0;10;5M"},
	{"paste block", "\x1b[200~가나 다\x1b[201~"},
	{"HOTKEY", "\x1b[86;47;22;1;10;1_\x1b[86;47;22;0;10;1_"},
}

var latMu sync.Mutex
var lat = map[string][]int64{}

func main() {
	if len(os.Args) == 4 && os.Args[1] == "attach" { // relaytest attach <sshdrop built with -tags testclip> <empty dir>
		if !attachTests(os.Args[2], os.Args[3]) {
			os.Exit(1)
		}
		return
	}
	sshBin, sshdrop := os.Args[1], os.Args[2]
	// Settings of our own: the server here takes one connection only, and the
	// user's list of servers must stay as it is.
	conf, err := os.MkdirTemp("", "relaytest-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(conf)
	os.MkdirAll(filepath.Join(conf, "sshdrop"), 0o700)
	os.WriteFile(filepath.Join(conf, "sshdrop", "config"), []byte("offer-setup=no\n"), 0o600)
	os.Setenv("APPDATA", conf)
	names := []string{"plain ssh", "sshdrop bundled", "sshdrop inbox"}
	argvs := [][]string{{sshBin}, {sshdrop}, {sshdrop, "--inbox"}}
	got := make([]map[string]string, 3)
	var wg sync.WaitGroup
	for i := range names {
		wg.Add(1)
		go func() { defer wg.Done(); got[i] = session(names[i], argvs[i]) }()
	}
	wg.Wait()
	fmt.Println("resize latency ms:", lat)
	order := []string{"initial size", "resize", "exit code 7"}
	for _, k := range keys {
		order = append(order, "in  "+k.name)
	}
	for _, m := range modes {
		order = append(order, "out "+m.name)
	}
	for _, k := range kittyKeys {
		order = append(order, "k   "+k.name)
	}
	fmt.Printf("%-24s %-32s %-32s %s\n", "", names[0], names[1], names[2])
	for _, k := range order {
		mark := ""
		if got[0][k] != got[1][k] {
			mark = "  <-- bundled differs"
		}
		fmt.Printf("%-24s %-32s %-32s %s%s\n", k, got[0][k], got[1][k], got[2][k], mark)
	}
}

package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/HyeonseokYou/sshdrop/ptyx"
)

// host is a loopback SSH server that runs transfer commands with a real sh.
type host struct {
	l        net.Listener
	home     string
	deny     bool          // refuse every login after the first
	cutAt    int64         // drop the connection after this many uploaded bytes
	delay    time.Duration // per read, to make a transfer slow
	cutOut   int64         // drop the connection after sending this many bytes
	slowOut  time.Duration // per write, to make receiving slow
	path     string        // searched before the real tools
	windows  string        // "cmd" or "powershell": a Windows server with this shell
	panes    map[string]*pane
	password string // if set, log in with this or a key in authorized_keys
	mu       sync.Mutex
	n        int
}

type pane struct {
	p    *ptyx.PTY
	h    *host
	mu   sync.Mutex
	in   bytes.Buffer // what the remote app received
	out  bytes.Buffer // what the terminal received
	ch   ssh.Channel
	up   chan struct{}
	once sync.Once
}

func newHost(root, name string) *host {
	h := &host{home: filepath.Join(root, name), panes: map[string]*pane{}}
	os.MkdirAll(h.home, 0o700)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	h.l = l
	go h.serve()
	return h
}

func (h *host) serve() {
	_, key, _ := ed25519.GenerateKey(nil)
	signer, _ := ssh.NewSignerFromKey(key)
	for {
		c, err := h.l.Accept()
		if err != nil {
			return
		}
		h.mu.Lock()
		h.n++
		first := h.n == 1
		h.mu.Unlock()
		cfg := &ssh.ServerConfig{NoClientAuth: first || !h.deny, PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) {
			return nil, errors.New("no")
		}}
		if h.password != "" {
			cfg.NoClientAuth = false
			cfg.PasswordCallback = func(_ ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
				if string(pw) != h.password {
					return nil, errors.New("wrong password")
				}
				return nil, nil
			}
			cfg.PublicKeyCallback = func(_ ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
				b, _ := os.ReadFile(filepath.Join(h.home, ".ssh", "authorized_keys"))
				if !bytes.Contains(b, bytes.TrimSpace(ssh.MarshalAuthorizedKey(k))) {
					return nil, errors.New("unknown key")
				}
				return nil, nil
			}
		}
		cfg.AddHostKey(signer)
		go func() {
			conn, chans, reqs, err := ssh.NewServerConn(c, cfg)
			if err != nil {
				return
			}
			h.mu.Lock()
			pn := h.panes[conn.User()]
			h.mu.Unlock()
			go ssh.DiscardRequests(reqs)
			for nc := range chans {
				ch, rq, _ := nc.Accept()
				go func() {
					for q := range rq {
						if q.WantReply {
							q.Reply(true, nil)
						}
						switch q.Type {
						case "shell":
							pn.ch = ch
							pn.once.Do(func() { close(pn.up) })
							go io.Copy(writer(func(b []byte) { pn.mu.Lock(); pn.in.Write(b); pn.mu.Unlock() }), ch)
						case "exec":
							go h.exec(conn, ch, string(q.Payload[4:]))
						}
					}
				}()
			}
		}()
	}
}

type writer func([]byte)

func (w writer) Write(b []byte) (int, error) { w(b); return len(b), nil }

type limited struct {
	r    io.Reader
	h    *host
	n    int64
	kill func()
}

func (l *limited) Read(b []byte) (int, error) {
	time.Sleep(l.h.delay)
	n, err := l.r.Read(b)
	l.n += int64(n)
	if l.h.cutAt > 0 && l.n > l.h.cutAt {
		l.kill()
		return 0, io.EOF
	}
	return n, err
}

type outgoing struct {
	w    io.Writer
	h    *host
	n    int64
	kill func()
}

func (o *outgoing) Write(b []byte) (int, error) {
	time.Sleep(o.h.slowOut)
	o.n += int64(len(b))
	if o.h.cutOut > 0 && o.n > o.h.cutOut {
		o.kill()
		return 0, io.ErrClosedPipe
	}
	return o.w.Write(b)
}

func (h *host) exec(conn ssh.Conn, ch ssh.Channel, line string) {
	if h.windows != "" {
		h.run(conn, ch, windowsShell(h, line))
		return
	}
	sh := "/bin/sh"
	if runtime.GOOS == "windows" {
		sh = `C:\Program Files\Git\usr\bin\sh.exe`
	}
	cmd := exec.Command(sh, "-c", line)
	home := filepath.ToSlash(h.home)
	if runtime.GOOS == "windows" {
		home = "/" + strings.ToLower(home[:1]) + home[2:]
	}
	cmd.Env = append(os.Environ(), "HOME="+home, "PATH="+h.path+filepath.Dir(sh)+string(os.PathListSeparator)+os.Getenv("PATH"))
	h.run(conn, ch, cmd)
}

func (h *host) run(conn ssh.Conn, ch ssh.Channel, cmd *exec.Cmd) {
	stdin, _ := cmd.StdinPipe() // like sshd, do not wait for the client to finish sending
	go func() {
		io.Copy(stdin, &limited{r: ch, h: h, kill: func() { conn.Close() }})
		stdin.Close()
	}()
	cmd.Stdout, cmd.Stderr = &outgoing{w: ch, h: h, kill: func() { conn.Close() }}, ch.Stderr()
	code := uint32(0)
	if err := cmd.Run(); err != nil {
		code = 1
	}
	ch.SendRequest("exit-status", false, ssh.Marshal(struct{ S uint32 }{code}))
	ch.Close()
}

func open(h *host, sshdrop string, files []string, env ...string) *pane {
	pn := &pane{h: h, up: make(chan struct{})}
	h.mu.Lock()
	user := fmt.Sprintf("pane%d", len(h.panes))
	h.panes[user] = pn
	h.mu.Unlock()
	argv := []string{sshdrop, "-F", "none", "-p", fmt.Sprint(h.l.Addr().(*net.TCPAddr).Port), "-o", "StrictHostKeyChecking=no",
		"-o", "UserKnownHostsFile=" + os.DevNull, "-o", "GlobalKnownHostsFile=" + os.DevNull, "-o", "LogLevel=ERROR", user + "@127.0.0.1"}
	envMu.Lock()
	os.Setenv("SSHDROP_TEST_FILES", strings.Join(files, "|"))
	os.Setenv("SSHDROP_LANG", "ko")
	os.Setenv("SSHDROP_TEST_TEXT", "")
	os.Setenv("SSHDROP_TEST_DUMP", "")
	os.Setenv("SSHDROP_TEST_CONFIG", "")
	for _, e := range env {
		k, v, _ := strings.Cut(e, "=")
		os.Setenv(k, v)
	}
	p, err := ptyx.Start(argv, 100, 30)
	envMu.Unlock()
	if err != nil {
		panic(err)
	}
	pn.p = p
	go pn.read()
	select {
	case <-pn.up:
	case <-time.After(20 * time.Second):
		panic("no shell: " + pn.screen())
	}
	time.Sleep(300 * time.Millisecond)
	return pn
}

var envMu sync.Mutex

func (p *pane) read() {
	b := make([]byte, 8192)
	for {
		n, e := p.p.Read(b)
		p.mu.Lock()
		p.out.Write(b[:n])
		p.mu.Unlock()
		if bytes.Contains(b[:n], []byte("\x1b[c")) {
			p.p.Write([]byte("\x1b[?61;4;6;7;14;21;22;23;24;28;32;42c"))
		}
		if e != nil {
			return
		}
	}
}

func (p *pane) screen() string { p.mu.Lock(); defer p.mu.Unlock(); return p.out.String() }
func (p *pane) typed() string  { p.mu.Lock(); defer p.mu.Unlock(); return p.in.String() }
func (p *pane) wait(get func() string, want string) bool {
	for i := 0; i < 400; i++ {
		if strings.Contains(get(), want) {
			return true
		}
		time.Sleep(25 * time.Millisecond)
	}
	return false
}
func (p *pane) app(s string) { p.ch.Write([]byte(s)); time.Sleep(200 * time.Millisecond) }
func (p *pane) close()       { p.ch.Close(); p.p.Wait(); p.p.Close() }

const hotV, hotI, hotX, hotD = "\x1b[118;7u", "\x1b\x09", "\x1b\x18", "\x1b\x07"

// list returns the transfer folders whose name starts with prefix.
func (h *host) list(prefix string) []string {
	m, _ := filepath.Glob(filepath.Join(h.home, ".sshdrop", "inbox", prefix+"*"))
	return m
}

func sum(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return err.Error()
	}
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

// attachTests runs everything, or one part: ONLY=setup, receive or big. The
// last one needs 5 GB of disk space and is not part of a normal run.
func attachTests(sshdrop, root string) bool {
	only := os.Getenv("ONLY")
	mk := func(name string, size int) string {
		b := make([]byte, size)
		rand.Read(b)
		p := filepath.Join(root, name)
		if err := os.WriteFile(p, b, 0o600); err != nil {
			panic(err)
		}
		return p
	}
	pdf, big, empty := mk("보고서 최종 (1).pdf", 300_001), mk("영상.mp4", 30_000_000), mk("empty.txt", 0)
	var mu sync.Mutex
	ok := true
	check := func(name string, pass bool, detail any) {
		mu.Lock()
		defer mu.Unlock()
		if pass {
			fmt.Println("PASS", name)
		} else {
			ok = false
			fmt.Printf("FAIL %s: %.600v\n", name, detail)
		}
	}
	cases := []func(){
		func() { // three files, one key, pasted as one block, no Enter
			h := newHost(root, "ok")
			p := open(h, sshdrop, []string{pdf, big, empty})
			defer p.close()
			p.app("\x1b[?2004h")
			t0 := time.Now()
			p.p.Write([]byte(hotV))
			got := p.wait(p.typed, "\x1b[201~")
			in := p.typed()
			check(fmt.Sprintf("3 files, 30MB, path typed once (%.1fs)", time.Since(t0).Seconds()), got && regexp.MustCompile(
				`^\x1b\[200~(/\S+/r-\S+)/001-보고서_최종__1_\.pdf (/\S+)/002-영상\.mp4 (/\S+)/003-empty\.txt \x1b\[201~$`).MatchString(in), fmt.Sprintf("%q", in))
			d := h.list("r-")
			same := len(d) == 1 && sum(pdf) == sum(d[0]+"/001-보고서_최종__1_.pdf") && sum(big) == sum(d[0]+"/002-영상.mp4") && sum(empty) == sum(d[0]+"/003-empty.txt")
			check("contents identical on server", same, d)
			check("no temporary folder left", len(h.list(".tmp-")) == 0, h.list(".tmp-"))
			check("status shown in title", strings.Contains(p.screen(), "3개 28.9MB 전송 완료"), "no title")
			old := filepath.Join(h.home, ".sshdrop", "inbox", "r-old")
			keep := filepath.Join(h.home, ".sshdrop", "inbox", "mine")
			os.Mkdir(old, 0o700)
			os.Mkdir(keep, 0o700)
			past := time.Now().Add(-9 * 24 * time.Hour)
			os.Chtimes(old, past, past)
			os.Chtimes(keep, past, past)
			p.p.Write([]byte(hotV))
			for i := 0; i < 400 && len(h.list("r-2")) < 2; i++ {
				time.Sleep(25 * time.Millisecond)
			}
			_, e1 := os.Stat(old)
			_, e2 := os.Stat(keep)
			check("expired transfer removed, other folders kept", os.IsNotExist(e1) && e2 == nil, fmt.Sprint(e1, e2))
			p.app("\x1b]0;my app\x07")
			// sshdrop repeats its status title every 500ms for 5s; only ours staying last for longer proves it stopped.
			held := 0
			for i := 0; i < 1200 && held < 60; i++ {
				time.Sleep(25 * time.Millisecond)
				o := p.screen()
				if strings.LastIndex(o, "]0;my app") > strings.LastIndex(o, "]0;[sshdrop]") {
					held++
				} else {
					held = 0
				}
			}
			check("tab title restored afterwards", held == 60, "title stays")
		},
		func() { // typing during the transfer holds the path back until Ctrl+Alt+I
			h := newHost(root, "typing")
			h.delay = 3 * time.Millisecond
			p := open(h, sshdrop, []string{pdf, big})
			defer p.close()
			p.p.Write([]byte(hotV))
			time.Sleep(400 * time.Millisecond)
			p.p.Write([]byte("작업 중"))
			done := p.wait(p.screen, "Ctrl+Alt+I")
			time.Sleep(300 * time.Millisecond)
			check("typing during transfer: path held back", done && p.typed() == "작업 중", fmt.Sprintf("%q", p.typed()))
			p.p.Write([]byte(hotI))
			got := p.wait(p.typed, "002-영상.mp4 ")
			p.p.Write([]byte("끝"))
			p.wait(p.typed, "끝")
			check("Ctrl+Alt+I types it", got && regexp.MustCompile(`^작업 중/\S+/001-\S+ /\S+/002-영상\.mp4 끝$`).MatchString(p.typed()), fmt.Sprintf("%q", p.typed()))
		},
		func() {
			h := newHost(root, "cancel")
			h.delay = 20 * time.Millisecond
			p := open(h, sshdrop, []string{big})
			defer p.close()
			p.p.Write([]byte(hotV))
			p.wait(p.screen, "전송 중")
			p.p.Write([]byte(hotX))
			got := p.wait(p.screen, "취소했습니다")
			time.Sleep(1500 * time.Millisecond)
			p.p.Write([]byte("ok"))
			p.wait(p.typed, "ok")
			check("cancel: nothing typed, nothing left", got && p.typed() == "ok" && len(h.list("r-"))+len(h.list(".tmp-")) == 0, fmt.Sprintf("%v %q %v", got, p.typed(), h.list("*")))
		},
		func() {
			h := newHost(root, "deny")
			h.deny = true
			p := open(h, sshdrop, []string{pdf})
			defer p.close()
			p.p.Write([]byte(hotV))
			want := "SSH 키가 등록되어 있지 않습니다"
			if runtime.GOOS != "windows" { // the session's own connection is used, so no second login
				want = "전송 완료"
			}
			got := p.wait(p.screen, want)
			if runtime.GOOS != "windows" {
				check("second login refused: sent over the session's connection", got && p.wait(p.typed, "001-") && len(h.list("r-")) == 1, p.screen())
				return
			}
			p.p.Write([]byte("ok"))
			p.wait(p.typed, "ok")
			check("login refused: clear message, shell still works", got && p.typed() == "ok", fmt.Sprintf("%q", p.typed()))
		},
		func() {
			h := newHost(root, "cut")
			h.cutAt = 5_000_000
			p := open(h, sshdrop, []string{pdf, big})
			defer p.close()
			p.p.Write([]byte(hotV))
			got := p.wait(p.screen, "전송 안 됨") || runtime.GOOS != "windows" // there the session ends too
			time.Sleep(time.Second)
			check("connection lost: no path, no partial result", got && p.typed() == "" && len(h.list("r-")) == 0, fmt.Sprintf("%v %q %v", got, p.typed(), h.list("*")))
		},
		func() { // files dropped on the window arrive as text
			h := newHost(root, "drop")
			dump := filepath.Join(root, "dump.txt")
			p := open(h, sshdrop, nil, "SSHDROP_TEST_DUMP="+dump)
			defer p.close()
			p.p.Write([]byte(quote(pdf) + " " + quote(empty))) // remote app without bracketed paste
			got := p.wait(p.typed, "002-empty.txt ")
			raw := p.typed()
			check("drop without bracketed paste", got && regexp.MustCompile(`^/\S+/001-보고서_최종__1_\.pdf /\S+/002-empty\.txt $`).MatchString(raw), fmt.Sprintf("%q", raw))
			p.app("\x1b[?2004h")
			p.p.Write([]byte("\x1b[200~" + quote(big) + "\x1b[201~"))
			got = p.wait(p.typed, "001-영상.mp4 \x1b[201~")
			in := strings.TrimPrefix(p.typed(), raw)
			check("drop with bracketed paste", got && strings.HasPrefix(in, "\x1b[200~/") && !strings.Contains(in, filepath.Base(root)+string(os.PathSeparator)+"영상") || got && runtime.GOOS != "windows", fmt.Sprintf("%q", in))
			d := h.list("r-")
			check("dropped files identical on server", len(d) == 2 && (sum(d[0]+"/001-영상.mp4") == sum(big) || sum(d[1]+"/001-영상.mp4") == sum(big)), d)
			before := p.typed()
			p.p.Write([]byte("\x1b[200~" + quote(big) + "x\x1b[201~ok"))
			p.wait(p.typed, "ok")
			check("path of a missing file is typed as text", strings.TrimPrefix(p.typed(), before) == "\x1b[200~"+quote(big)+"x\x1b[201~ok", fmt.Sprintf("%q", strings.TrimPrefix(p.typed(), before)))
		},
		func() { // the same text, but it is what the clipboard holds
			h := newHost(root, "pastetext")
			p := open(h, sshdrop, nil, "SSHDROP_TEST_TEXT="+quote(pdf))
			defer p.close()
			p.app("\x1b[?2004h")
			p.p.Write([]byte("\x1b[200~" + quote(pdf) + "\x1b[201~"))
			p.wait(p.typed, "\x1b[201~")
			time.Sleep(time.Second)
			check("pasting a path as text sends nothing", p.typed() == "\x1b[200~"+quote(pdf)+"\x1b[201~" && len(h.list("r-")) == 0, fmt.Sprintf("%q", p.typed()))
		},
		func() { // lists of paths and commands must reach the remote app as text
			h := newHost(root, "text")
			p := open(h, sshdrop, nil, "SSHDROP_TEST_TEXT="+pdf+"\n"+empty, "SSHDROP_TEST_DUMP="+filepath.Join(root, "text-dump.txt"))
			defer p.close()
			raw := empty + "\r" // a tool types a command and Enter
			p.p.Write([]byte(raw))
			p.wait(p.typed, "\r")
			p.app("\x1b[?2004h")
			list := "\x1b[200~" + pdf + "\r" + empty + "\x1b[201~" // the terminal turned LF into CR
			p.p.Write([]byte(list))
			p.wait(p.typed, "\x1b[201~")
			want := raw + list
			if runtime.GOOS == "windows" { // no Enter, but the app asked for marks and there are none
				p.p.Write([]byte(empty))
				want += empty
			}
			time.Sleep(1500 * time.Millisecond)
			check("pasted list and typed command: nothing sent", p.typed() == want && len(h.list("r-")) == 0, fmt.Sprintf("%q %v", p.typed(), h.list("r-")))
		},
		func() { // Ctrl+C on files, Ctrl+V in the terminal: it types the first path only
			h := newHost(root, "pastefiles")
			p := open(h, sshdrop, []string{pdf, empty})
			defer p.close()
			p.p.Write([]byte("\x1b[200~" + pdf + "\x1b[201~"))
			got := p.wait(p.typed, "002-empty.txt ")
			check("copied files pasted with Ctrl+V: all are sent", got && strings.Contains(p.typed(), "001-보고서"), fmt.Sprintf("%q", p.typed()))
		},
		func() {
			h := newHost(root, "folder")
			dir := filepath.Join(root, "내 프로젝트")
			for _, d := range []string{"src/[id] x", "빈 폴더"} {
				os.MkdirAll(filepath.Join(dir, filepath.FromSlash(d)), 0o700)
			}
			var want []string
			for i := range 300 {
				n := fmt.Sprintf("src/[id] x/파일 %03d (a).txt", i)
				os.WriteFile(filepath.Join(dir, filepath.FromSlash(n)), []byte(strings.Repeat(n, i%7)), 0o600)
				want = append(want, n)
			}
			nothing := filepath.Join(root, "nothing")
			os.Mkdir(nothing, 0o700)
			p := open(h, sshdrop, []string{dir})
			defer p.close()
			p.p.Write([]byte(hotV))
			got := p.wait(p.typed, "001-내_프로젝트 ")
			d := h.list("r-")
			bad := []string{}
			if len(d) == 1 {
				for _, n := range want {
					if sum(filepath.Join(dir, filepath.FromSlash(n))) != sum(filepath.Join(d[0], "001-내_프로젝트", filepath.FromSlash(n))) {
						bad = append(bad, n)
					}
				}
			}
			st, err := os.Stat(filepath.Join(strings.Join(d, ""), "001-내_프로젝트", "빈 폴더"))
			check("folder with 300 files: identical, names kept", got && len(d) == 1 && len(bad) == 0 && err == nil && st.IsDir() && strings.Contains(p.screen(), "300개"), fmt.Sprintf("%v %q %v %v", d, p.typed(), len(bad), err))
			p.p.Write([]byte(quote(nothing)))
			check("empty folder", p.wait(p.typed, "001-nothing "), p.typed())
		},
		func() { setupTest(root, sshdrop, check) },
		func() { offerTest(root, sshdrop, big, check) },
		func() { receiveTests(root, sshdrop, big, check) },
		func() { // large transfers need a yes; settings apply to open windows
			h := newHost(root, "ask")
			conf := filepath.Join(root, "ask.conf")
			os.WriteFile(conf, []byte("ask-above=1MB\nkeep-days=30\n"), 0o600)
			p := open(h, sshdrop, []string{big}, "SSHDROP_TEST_CONFIG="+conf)
			defer p.close()
			p.p.Write([]byte(hotV))
			asked := p.wait(p.screen, "보낼까요?")
			time.Sleep(700 * time.Millisecond)
			none := len(h.list("r-"))+len(h.list(".tmp-")) == 0
			p.p.Write([]byte(hotX))
			no := p.wait(p.screen, "취소했습니다")
			check("large transfer: asked, nothing sent before or after no", asked && none && no && p.typed() == "" && len(h.list("r-")) == 0, fmt.Sprint(asked, none, no, h.list("*")))
			mark := len(p.screen())
			p.p.Write([]byte(hotV))
			p.wait(func() string { return p.screen()[mark:] }, "보낼까요?")
			p.p.Write([]byte(hotV))
			got := p.wait(p.typed, "001-영상.mp4 ")
			d := h.list("r-")
			check("large transfer: sent after yes, kept for 30 days", got && len(d) == 1 && strings.HasSuffix(d[0], "-k30") && sum(d[0]+"/001-영상.mp4") == sum(big), d)
			for name, days := range map[string]int{"r-a-k30": 20, "r-b-k30": 31, "r-c-k3": 5, "r-d-k0": 900, "r-e": 9, "r-f": 3} {
				f := filepath.Join(h.home, ".sshdrop", "inbox", name)
				os.Mkdir(f, 0o700)
				at := time.Now().Add(-time.Duration(days)*24*time.Hour - time.Hour)
				os.Chtimes(f, at, at)
			}
			os.WriteFile(conf, []byte("ask-above=0\n"), 0o600)
			before := p.typed()
			p.p.Write([]byte(hotV)) // no question now
			p.wait(func() string { return p.typed()[len(before):] }, "001-영상.mp4 ")
			var left []string
			for _, f := range h.list("r-") {
				if n := filepath.Base(f); !strings.HasPrefix(n, "r-2") {
					left = append(left, n)
				}
			}
			check("each folder is deleted after its own time", strings.Join(left, " ") == "r-a-k30 r-d-k0 r-f" && len(h.list("r-2")) == 2, h.list("r-"))
		},
		func() {
			h := newHost(root, "space")
			tools := filepath.Join(root, "spacetools")
			os.MkdirAll(tools, 0o700)
			os.WriteFile(filepath.Join(tools, "df"), []byte("#!/bin/sh\necho Filesystem 1024-blocks Used Available Capacity Mounted\necho /dev/x 9000 8000 1000 90% /\n"), 0o700)
			h.path = tools + string(os.PathListSeparator)
			p := open(h, sshdrop, []string{big})
			defer p.close()
			t0 := time.Now()
			p.p.Write([]byte(hotV))
			got := p.wait(p.screen, "서버 공간이 부족합니다. 필요 28.6MB, 남은 공간 1.0MB")
			check("not enough space: told before sending", got && time.Since(t0) < 5*time.Second && p.typed() == "" && len(h.list("r-"))+len(h.list(".tmp-")) == 0, h.list("*"))
		},
		func() {
			h := newHost(root, "full")
			h.path = filepath.Join(root, "fulltools") + string(os.PathListSeparator)
			os.MkdirAll(filepath.Join(root, "fulltools"), 0o700)
			os.WriteFile(filepath.Join(root, "fulltools", "tar"), []byte("#!/bin/sh\necho 'tar: x: Cannot write: No space left on device' >&2\nexit 2\n"), 0o700)
			p := open(h, sshdrop, []string{big})
			defer p.close()
			p.p.Write([]byte(hotV))
			got := p.wait(p.screen, "디스크가 가득")
			check("server disk full: clear message, nothing left", got && p.typed() == "" && len(h.list("r-"))+len(h.list(".tmp-")) == 0, fmt.Sprintf("%v %q %v", got, p.typed(), h.list("*")))
		},
	}
	if only == "windows" {
		windowsServerTests(root, sshdrop, pdf, big, empty, check)
		return ok
	}
	if only == "big" {
		bigTest(root, sshdrop, check)
		return ok
	}
	if only == "receive" {
		receiveTests(root, sshdrop, big, check)
		return ok
	}
	if only == "setup" {
		setupTest(root, sshdrop, check)
		offerTest(root, sshdrop, big, check)
		return ok
	}
	var wg sync.WaitGroup
	for _, c := range cases {
		wg.Add(1)
		go func() { defer wg.Done(); c() }()
	}
	wg.Wait()
	windowsServerTests(root, sshdrop, pdf, big, empty, check)
	check(manyPanes(root, sshdrop, mk))
	return ok
}

// quote writes a path the way terminals do for a dropped file.
func quote(p string) string {
	if runtime.GOOS != "windows" {
		return "'" + p + "'"
	}
	if strings.Contains(p, " ") {
		return `"` + p + `"`
	}
	return p
}

// bigTest sends 1.5 GB and gets it back.
func bigTest(root, sshdrop string, check func(string, bool, any)) {
	const size = 1500 << 20
	h := newHost(root, "big")
	defer os.RemoveAll(h.home)
	src := filepath.Join(root, "big video.mp4")
	defer os.Remove(src)
	hash := func(p string) string {
		f, err := os.Open(p)
		if err != nil {
			return err.Error()
		}
		defer f.Close()
		d := sha256.New()
		io.Copy(d, f)
		return fmt.Sprintf("%x", d.Sum(nil))
	}
	f, _ := os.Create(src)
	if _, err := io.CopyN(f, rand.Reader, size); err != nil {
		panic(err)
	}
	f.Close()
	want := hash(src)
	dl := filepath.Join(root, "downloads-big")
	defer os.RemoveAll(dl)
	os.MkdirAll(dl, 0o700)
	p := open(h, sshdrop, []string{src}, "SSHDROP_TEST_TEXT=~/copy/big video.mp4", "SSHDROP_TEST_DOWNLOADS="+dl)
	defer p.close()
	long := func(want string) bool {
		for range 20 {
			if p.wait(p.screen, want) {
				return true
			}
		}
		return false
	}
	speed := func(t time.Time) string { return fmt.Sprintf("%.0f MB/s", size/1e6/time.Since(t).Seconds()) }

	t0 := time.Now()
	p.p.Write([]byte(hotV))
	p.wait(p.screen, "1.5GB 전송 중")
	time.Sleep(time.Second)
	var worst time.Duration
	for i := range 10 {
		t := time.Now()
		p.p.Write([]byte("k"))
		for len(p.typed()) <= i && time.Since(t) < 5*time.Second {
			time.Sleep(time.Millisecond)
		}
		worst = max(worst, time.Since(t))
	}
	got := long("전송 완료")
	check(fmt.Sprintf("send 1.5 GB (%s, a key takes up to %d ms meanwhile)", speed(t0), worst.Milliseconds()), got && worst < 500*time.Millisecond, p.typed())
	d := h.list("r-")
	if len(d) != 1 || hash(d[0]+"/001-big_video.mp4") != want {
		check("1.5 GB identical on server", false, d)
		return
	}
	check("1.5 GB identical on server", true, nil)
	os.MkdirAll(filepath.Join(h.home, "copy"), 0o700)
	os.Rename(d[0]+"/001-big_video.mp4", filepath.Join(h.home, "copy", "big video.mp4"))
	t0 = time.Now()
	p.p.Write([]byte(hotD))
	got = long("저장: big video.mp4")
	check(fmt.Sprintf("receive 1.5 GB, identical (%s)", speed(t0)), got && hash(filepath.Join(dl, "sshdrop", "big video.mp4")) == want, "")
}

// receiveTests copies a path on the server and presses Ctrl+Alt+D.
func receiveTests(root, sshdrop, big string, check func(string, bool, any)) {
	run := func(name, clip string, prepare func(h *host), then func(p *pane, h *host, dl string)) {
		h := newHost(root, "recv-"+name)
		dl := filepath.Join(root, "downloads-"+name)
		os.MkdirAll(dl, 0o700)
		prepare(h)
		p := open(h, sshdrop, nil, "SSHDROP_TEST_TEXT="+clip, "SSHDROP_TEST_DOWNLOADS="+dl)
		defer p.close()
		p.p.Write([]byte(hotD))
		then(p, h, filepath.Join(dl, "sshdrop"))
	}
	copyTo := func(h *host, name string) {
		b, _ := os.ReadFile(big)
		dst := filepath.Join(h.home, filepath.FromSlash(name))
		os.MkdirAll(filepath.Dir(dst), 0o700)
		os.WriteFile(dst, b, 0o600)
	}
	ls := func(dir string) string {
		var n []string
		es, _ := os.ReadDir(dir)
		for _, e := range es {
			n = append(n, e.Name())
		}
		return strings.Join(n, "|")
	}
	var wg sync.WaitGroup
	for _, f := range []func(){
		func() {
			run("one", "● 만들었습니다: `~/out/보고서 최종.pdf`.", func(h *host) { copyTo(h, "out/보고서 최종.pdf") }, func(p *pane, h *host, dl string) {
				got := p.wait(p.screen, "저장: 보고서 최종.pdf")
				p.p.Write([]byte(hotD))
				again := p.wait(p.screen, "보고서 최종 (2).pdf")
				p.p.Write([]byte("ok"))
				p.wait(p.typed, "ok")
				check("receive a file twice: both kept, nothing typed", got && again && ls(dl) == "보고서 최종 (2).pdf|보고서 최종.pdf" && sum(filepath.Join(dl, "보고서 최종.pdf")) == sum(big) && p.typed() == "ok", fmt.Sprintf("%v %v %q %q", got, again, ls(dl), p.typed()))
				check("receive: file on the server stays", sum(filepath.Join(h.home, "out", "보고서 최종.pdf")) == sum(big), "gone")
			})
		},
		func() {
			run("many", "~/a.bin\n~/proj", func(h *host) {
				copyTo(h, "a.bin")
				copyTo(h, "proj/src/[id] 한글.bin")
				os.MkdirAll(filepath.Join(h.home, "proj", "empty"), 0o700)
				for i := range 200 {
					os.WriteFile(filepath.Join(h.home, "proj", "src", fmt.Sprintf("f%03d.txt", i)), []byte(strings.Repeat("x", i)), 0o600)
				}
			}, func(p *pane, h *host, dl string) {
				got := p.wait(p.screen, "저장: a.bin, proj")
				same := sum(filepath.Join(dl, "a.bin")) == sum(big) && sum(filepath.Join(dl, "proj", "src", "[id] 한글.bin")) == sum(big)
				for i := range 200 {
					n := filepath.Join("proj", "src", fmt.Sprintf("f%03d.txt", i))
					same = same && sum(filepath.Join(dl, n)) == sum(filepath.Join(h.home, n))
				}
				st, err := os.Stat(filepath.Join(dl, "proj", "empty"))
				check("receive a file and a folder with 201 files", got && same && err == nil && st.IsDir() && ls(dl) == "a.bin|proj", fmt.Sprintf("%v %v %q", got, same, ls(dl)))
			})
		},
		func() {
			run("missing", "/no/such/file.txt", func(*host) {}, func(p *pane, h *host, dl string) {
				check("receive: missing file is named", p.wait(p.screen, "서버에 없는 파일입니다: /no/such/file.txt") && ls(dl) == "", ls(dl))
			})
		},
		func() {
			run("nopath", "ssh -p 2222 user@example", func(*host) {}, func(p *pane, h *host, dl string) {
				check("receive: no path on the clipboard is explained", p.wait(p.screen, "경로를 먼저 복사하세요") && ls(dl) == "", ls(dl))
			})
		},
		func() {
			run("cut", "~/big.bin", func(h *host) { copyTo(h, "big.bin"); h.cutOut = 5_000_000 }, func(p *pane, h *host, dl string) {
				// Elsewhere the session shares the connection and ends too.
				got := runtime.GOOS != "windows" || p.wait(p.screen, "받지 못함")
				time.Sleep(time.Second)
				check("receive: connection lost, no partial file", got && !strings.Contains(ls(dl), "big") && (runtime.GOOS != "windows" || ls(dl) == ""), fmt.Sprintf("%v %q", got, ls(dl)))
			})
		},
		func() {
			run("cancel", "~/big.bin", func(h *host) { copyTo(h, "big.bin"); h.slowOut = 20 * time.Millisecond }, func(p *pane, h *host, dl string) {
				p.wait(p.screen, "받는 중 (취소")
				p.p.Write([]byte(hotX))
				got := p.wait(p.screen, "취소했습니다")
				check("receive: cancel leaves nothing", got && ls(dl) == "", fmt.Sprintf("%v %q", got, ls(dl)))
			})
		},
	} {
		wg.Add(1)
		go func() { defer wg.Done(); f() }()
	}
	wg.Wait()
	if runtime.GOOS == "darwin" {
		return // looking up relative paths needs /proc
	}
	// A process working in a folder stands for Claude Code or a shell.
	for _, c := range []struct{ name, clip, work, files, want, msg string }{
		{"in the working folder", "navy/docs/st [1].md", "proj", "proj/navy/docs/st [1].md", "st [1].md", ""},
		{"above it", "top/docs/up.md", "w/top/sub", "w/top/docs/up.md", "up.md", ""},
		{"below it", "docs/deep.md", "x", "x/y/z/docs/deep.md", "deep.md", ""},
		{"with words around it", "● 저장: navy/docs/around.md에 저장했습니다 (12KB)", "ar", "ar/navy/docs/around.md", "around.md", ""},
		{"with spaces and brackets", "sp/[id] a/page (1).tsx", "br", "br/sp/[id] a/page (1).tsx|br/page.tsx", "page (1).tsx", ""},
		{"in several places", "docs/same.md", "m", "m/a/docs/same.md|m/b/docs/same.md", "", "여러 곳에 있습니다"},
		{"when the search is cut short", "docs/slow.md", "s", "s/a/docs/slow.md", "", "너무 오래 걸립니다"},
		{"nowhere", "docs/none-at-all.md", "n", "n/other.md", "", "서버에 없는 파일입니다"},
	} {
		func() {
			var busy *exec.Cmd
			id := strings.ReplaceAll(c.name, " ", "-")
			defer func() {
				if busy != nil {
					busy.Process.Kill()
					busy.Wait()
				}
			}()
			run(id, c.clip, func(h *host) {
				for _, f := range strings.Split(c.files, "|") {
					copyTo(h, f)
				}
				if strings.Contains(c.name, "cut short") { // finds one, then runs out of time
					tools := filepath.Join(root, "slowtools")
					os.MkdirAll(tools, 0o700)
					os.WriteFile(filepath.Join(tools, "timeout"), []byte("#!/bin/sh\nshift\n\"$@\"\nexit 124\n"), 0o700)
					h.path = tools + string(os.PathListSeparator)
				}
				work := filepath.Join(h.home, filepath.FromSlash(c.work))
				os.MkdirAll(work, 0o700)
				sleep := "sleep"
				if runtime.GOOS == "windows" {
					sleep = `C:\Program Files\Git\usr\bin\sleep.exe`
				}
				busy = exec.Command(sleep, "60")
				busy.Dir = work
				if err := busy.Start(); err != nil {
					panic(err)
				}
			}, func(p *pane, h *host, dl string) {
				if c.want == "" {
					check("receive: relative path "+c.name, p.wait(p.screen, c.msg) && ls(dl) == "", p.screen())
					return
				}
				got := p.wait(p.screen, "저장: "+c.want)
				check("receive: relative path "+c.name, got && sum(filepath.Join(dl, c.want)) == sum(big), ls(dl)+p.screen())
			})
		}()
	}
}

// setupTest registers a throwaway key on a server that first asks for a password.
func setupTest(root, sshdrop string, check func(string, bool, any)) {
	h := newHost(root, "setup")
	h.password = "not-a-real-password"
	dir, err := os.MkdirTemp(map[bool]string{false: "/tmp"}[runtime.GOOS == "windows"], "sshdrop-test-") // ssh insists on a private folder
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	key := filepath.Join(dir, "id_test")
	keygen := "ssh-keygen"
	if runtime.GOOS == "windows" {
		keygen = os.Getenv("SystemRoot") + `\System32\OpenSSH\ssh-keygen.exe`
	}
	if out, err := exec.Command(keygen, "-q", "-t", "ed25519", "-N", "", "-f", key).CombinedOutput(); err != nil {
		check("setup: make test key", false, string(out))
		return
	}
	auth := filepath.Join(h.home, ".ssh", "authorized_keys")
	os.MkdirAll(filepath.Dir(auth), 0o700)
	os.WriteFile(auth, []byte("ssh-ed25519 AAAAexisting someone"), 0o600) // no newline at the end
	run := func(answer string) string {
		argv := []string{sshdrop, "setup", "-F", "none", "-i", key, "-o", "IdentitiesOnly=yes", "-p", fmt.Sprint(h.l.Addr().(*net.TCPAddr).Port), "-o", "StrictHostKeyChecking=no",
			"-o", "UserKnownHostsFile=" + os.DevNull, "-o", "GlobalKnownHostsFile=" + os.DevNull, "-o", "LogLevel=ERROR", "tester@127.0.0.1"}
		envMu.Lock()
		os.Setenv("SSHDROP_LANG", "en")
		p, err := ptyx.Start(argv, 160, 30)
		envMu.Unlock()
		if err != nil {
			return err.Error()
		}
		pn := &pane{p: p, h: h}
		go pn.read()
		if answer != "" && pn.wait(pn.screen, "password:") {
			p.Write([]byte(answer + "\r"))
		}
		done := make(chan int, 1)
		go func() { c, _ := p.Wait(); done <- c }()
		code := -1
		select {
		case code = <-done:
		case <-time.After(20 * time.Second):
			return "HANG " + pn.screen()
		}
		time.Sleep(200 * time.Millisecond)
		p.Close()
		return fmt.Sprintf("%s\nexit %d", pn.screen(), code)
	}
	first := run(h.password)
	pub, _ := os.ReadFile(key + ".pub")
	b, _ := os.ReadFile(auth)
	check("setup: key added after one password, existing keys kept", strings.Contains(first, "Done.") && strings.Contains(first, "exit 0") &&
		string(b) == "ssh-ed25519 AAAAexisting someone\n"+strings.TrimSpace(string(pub))+"\n", fmt.Sprintf("%q file %q", first, b))
	second := run("")
	b2, _ := os.ReadFile(auth)
	check("setup: second run asks nothing and changes nothing", strings.Contains(second, "already set up") && string(b2) == string(b), second)
}

// offerTest connects from Windows to servers that do not have the key yet.
func offerTest(root, sshdrop, big string, check func(string, bool, any)) {
	if runtime.GOOS != "windows" {
		return
	}
	keys, err := os.MkdirTemp("", "sshdrop-test-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(keys)
	key := filepath.Join(keys, "id_test")
	exec.Command(os.Getenv("SystemRoot")+`\System32\OpenSSH\ssh-keygen.exe`, "-q", "-t", "ed25519", "-N", "", "-f", key).Run()
	connect := func(h *host, conf, hosts string, strict string) *pane {
		pn := &pane{h: h, up: make(chan struct{})}
		h.mu.Lock()
		h.panes["tester"] = pn
		h.mu.Unlock()
		argv := []string{sshdrop, "-F", "none", "-i", key, "-o", "IdentitiesOnly=yes", "-p", fmt.Sprint(h.l.Addr().(*net.TCPAddr).Port), "-o", "StrictHostKeyChecking=" + strict,
			"-o", "UserKnownHostsFile=" + hosts, "-o", "GlobalKnownHostsFile=" + os.DevNull, "tester@127.0.0.1"}
		envMu.Lock()
		os.Setenv("SSHDROP_LANG", "ko")
		os.Setenv("SSHDROP_TEST_OFFER", "1")
		os.Setenv("SSHDROP_TEST_CONFIG", conf)
		os.Setenv("SSHDROP_TEST_FILES", big)
		os.Setenv("SSHDROP_TEST_TEXT", "")
		p, err := ptyx.Start(argv, 160, 30)
		os.Setenv("SSHDROP_TEST_OFFER", "")
		envMu.Unlock()
		if err != nil {
			panic(err)
		}
		pn.p = p
		go pn.read()
		return pn
	}
	shell := func(p *pane) bool {
		select {
		case <-p.up:
			time.Sleep(300 * time.Millisecond)
			return true
		case <-time.After(15 * time.Second):
			return false
		}
	}
	conf := func(n string) string {
		d := filepath.Join(root, "offer-"+n)
		os.MkdirAll(d, 0o700)
		return filepath.Join(d, "config")
	}

	h := newHost(root, "offer-yes")
	h.password = "not-a-real-password"
	hosts := filepath.Join(keys, "known_hosts")
	p := connect(h, conf("yes"), hosts, "ask") // a server never seen before
	finger := p.wait(p.screen, "continue connecting")
	p.p.Write([]byte("yes\r"))
	asked := p.wait(p.screen, "[Y/n]")
	p.p.Write([]byte("\r"))
	p.wait(p.screen, "password:")
	p.p.Write([]byte(h.password + "\r"))
	up := shell(p)
	once := strings.Count(p.screen(), "password:") == 1
	p.p.Write([]byte(hotV))
	sent := p.wait(p.typed, "001-영상.mp4 ")
	check("first connection: fingerprint, question, one password, then files can be sent", finger && asked && up && once && sent, fmt.Sprint(finger, asked, up, once, sent, " ", p.screen()))
	p.close()
	q := connect(h, conf("yes"), hosts, "ask")
	check("next connection: no question, no password", shell(q) && !strings.Contains(q.screen(), "[Y/n]") && !strings.Contains(q.screen(), "password:"), q.screen())
	q.close()

	h = newHost(root, "offer-no")
	h.password = "not-a-real-password"
	for i, want := range []bool{true, false} {
		p := connect(h, conf("no"), os.DevNull, "no")
		if want {
			p.wait(p.screen, "[Y/n]")
			p.p.Write([]byte("n\r"))
		}
		p.wait(p.screen, "password:")
		p.p.Write([]byte(h.password + "\r"))
		up := shell(p)
		check(fmt.Sprintf("answer no, connection %d: connected, asked=%v", i+1, want), up && strings.Contains(p.screen(), "[Y/n]") == want, p.screen())
		if want {
			p.p.Write([]byte(hotV))
			check("sending without a key says why", p.wait(p.screen, "SSH 키가 등록되어 있지 않습니다"), p.screen())
		}
		p.close()
	}
}

// manyPanes: 3 servers with 10 panes each, 4 transfers per pane. Every path must
// reach the pane that asked for it, with that pane's own file behind it.
func manyPanes(root, sshdrop string, mk func(string, int) string) (string, bool, any) {
	const hosts, perHost, rounds = 3, 10, 4
	hs := make([]*host, hosts)
	for i := range hs {
		hs[i] = newHost(root, fmt.Sprintf("server%d", i))
	}
	t0 := time.Now()
	panes := make([]*pane, hosts*perHost)
	files := make([]string, len(panes))
	slots := make(chan struct{}, 6) // open and transfer a few at a time
	each := func(f func(i int)) {
		var wg sync.WaitGroup
		for i := range panes {
			wg.Add(1)
			go func() { defer wg.Done(); slots <- struct{}{}; defer func() { <-slots }(); f(i) }()
		}
		wg.Wait()
	}
	each(func(i int) {
		files[i] = mk(fmt.Sprintf("p%02d.bin", i), 100_000+i)
		panes[i] = open(hs[i%hosts], sshdrop, []string{files[i]})
	})
	opened := time.Since(t0)
	for round := 1; round <= rounds; round++ { // all 30 panes stay open throughout
		each(func(i int) {
			panes[i].p.Write([]byte(hotV))
			for k := 0; k < 800 && strings.Count(panes[i].typed(), " ") < round; k++ {
				time.Sleep(25 * time.Millisecond)
			}
		})
	}
	var bad []string
	seen := map[string]bool{}
	for i, p := range panes {
		got := strings.Fields(p.typed())
		if len(got) != rounds {
			bad = append(bad, fmt.Sprintf("pane %d got %d paths", i, len(got)))
		}
		if strings.ContainsAny(p.typed(), "\r\n") {
			bad = append(bad, "ENTER WAS SENT")
		}
		for _, g := range got {
			_, rel, _ := strings.Cut(g, fmt.Sprintf("/server%d/", i%hosts))
			local := filepath.Join(hs[i%hosts].home, filepath.FromSlash(rel))
			if rel == "" || seen[g] || !strings.HasSuffix(g, fmt.Sprintf("/001-p%02d.bin", i)) || sum(local) != sum(files[i]) {
				bad = append(bad, fmt.Sprintf("WRONG in pane %d: %s", i, g))
			}
			seen[g] = true
		}
	}
	each(func(i int) { panes[i].close() })
	return fmt.Sprintf("3 servers, 30 panes open, %d transfers: no misdelivery (open %.0fs, total %.0fs)", len(seen), opened.Seconds(), time.Since(t0).Seconds()), len(bad) == 0 && len(seen) == hosts*perHost*rounds, bad
}

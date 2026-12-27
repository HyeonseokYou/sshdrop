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
	l     net.Listener
	home  string
	deny  bool          // refuse every login after the first
	cutAt int64         // drop the connection after this many uploaded bytes
	delay time.Duration // per read, to make a transfer slow
	mu    sync.Mutex
	n     int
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
	h := &host{home: filepath.Join(root, name)}
	os.MkdirAll(h.home, 0o700)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	h.l = l
	return h
}

func (h *host) serve(pn *pane) {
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
		cfg.AddHostKey(signer)
		go func() {
			conn, chans, reqs, err := ssh.NewServerConn(c, cfg)
			if err != nil {
				return
			}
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

func (h *host) exec(conn ssh.Conn, ch ssh.Channel, line string) {
	sh := "/bin/sh"
	if runtime.GOOS == "windows" {
		sh = `C:\Program Files\Git\usr\bin\sh.exe`
	}
	cmd := exec.Command(sh, "-c", line)
	home := filepath.ToSlash(h.home)
	if runtime.GOOS == "windows" {
		home = "/" + strings.ToLower(home[:1]) + home[2:]
	}
	cmd.Env = append(os.Environ(), "HOME="+home, "PATH="+filepath.Dir(sh)+string(os.PathListSeparator)+os.Getenv("PATH"))
	cmd.Stdin = &limited{r: ch, h: h, kill: func() { conn.Close() }}
	cmd.Stdout, cmd.Stderr = ch, ch.Stderr()
	code := uint32(0)
	if err := cmd.Run(); err != nil {
		code = 1
	}
	ch.SendRequest("exit-status", false, ssh.Marshal(struct{ S uint32 }{code}))
	ch.Close()
}

func open(h *host, sshdrop string, files []string) *pane {
	pn := &pane{h: h, up: make(chan struct{})}
	go h.serve(pn)
	argv := []string{sshdrop, "-F", "none", "-p", fmt.Sprint(h.l.Addr().(*net.TCPAddr).Port), "-o", "StrictHostKeyChecking=no",
		"-o", "UserKnownHostsFile=" + os.DevNull, "-o", "GlobalKnownHostsFile=" + os.DevNull, "-o", "LogLevel=ERROR", "tester@127.0.0.1"}
	envMu.Lock()
	os.Setenv("SSHDROP_TEST_FILES", strings.Join(files, "|"))
	p, err := ptyx.Start(argv, 100, 30)
	envMu.Unlock()
	if err != nil {
		panic(err)
	}
	pn.p = p
	go func() {
		b := make([]byte, 8192)
		for {
			n, e := p.Read(b)
			pn.mu.Lock()
			pn.out.Write(b[:n])
			pn.mu.Unlock()
			if bytes.Contains(b[:n], []byte("\x1b[c")) {
				p.Write([]byte("\x1b[?61;4;6;7;14;21;22;23;24;28;32;42c"))
			}
			if e != nil {
				return
			}
		}
	}()
	select {
	case <-pn.up:
	case <-time.After(20 * time.Second):
		panic("no shell: " + pn.screen())
	}
	time.Sleep(300 * time.Millisecond)
	return pn
}

var envMu sync.Mutex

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
func (p *pane) close()       { p.ch.Close(); p.p.Wait(); p.p.Close(); p.h.l.Close() }

const hotV, hotI, hotX = "\x1b[118;7u", "\x1b\x09", "\x1b\x18"

// finished lists completed transfer folders, partial the unfinished ones.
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

func attachTests(sshdrop, root string) bool {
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
			check("status shown in title", strings.Contains(p.screen(), "3개 전송 완료"), "no title")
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
			got := p.wait(p.screen, "SSH 키를 등록하세요")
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
			got := p.wait(p.screen, "전송 안 됨")
			time.Sleep(time.Second)
			check("connection lost: no path, no partial result", got && p.typed() == "" && len(h.list("r-")) == 0, fmt.Sprintf("%v %q %v", got, p.typed(), h.list("*")))
		},
		func() { // panes transferring at once must each get their own path
			const n = 8
			var wg sync.WaitGroup
			bad := make([]string, n)
			for i := range n {
				wg.Add(1)
				go func() {
					defer wg.Done()
					f := mk(fmt.Sprintf("pane%d.bin", i), 200_000+i)
					h := newHost(root, fmt.Sprintf("host%d", i))
					p := open(h, sshdrop, []string{f})
					defer p.close()
					for round := 1; round <= 5; round++ {
						p.p.Write([]byte(hotV))
						for k := 0; k < 600 && strings.Count(p.typed(), " ") < round; k++ {
							time.Sleep(25 * time.Millisecond)
						}
						time.Sleep(50 * time.Millisecond)
					}
					got := strings.Fields(p.typed())
					if len(got) != 5 || len(h.list("r-")) != 5 {
						bad[i] = fmt.Sprintf("pane %d: %d paths %d folders", i, len(got), len(h.list("r-")))
					}
					for _, g := range got {
						if !strings.Contains(g, fmt.Sprintf("/host%d/", i)) || !strings.HasSuffix(g, fmt.Sprintf("/001-pane%d.bin", i)) {
							bad[i] = "WRONG PANE " + g
						}
					}
					for _, d := range h.list("r-") {
						if sum(f) != sum(filepath.Join(d, fmt.Sprintf("001-pane%d.bin", i))) {
							bad[i] = "WRONG CONTENT " + d
						}
					}
				}()
			}
			wg.Wait()
			check("8 panes x 5 transfers at once: no misdelivery", strings.Join(bad, "") == "", bad)
		},
	}
	var wg sync.WaitGroup
	for _, c := range cases {
		wg.Add(1)
		go func() { defer wg.Done(); c() }()
	}
	wg.Wait()
	return ok
}

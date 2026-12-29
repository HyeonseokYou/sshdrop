// sshdrop runs ssh in a pseudo terminal and adds one thing: files dropped
// on the window, or on the clipboard when Ctrl+Alt+V is pressed, are sent to the
// same server and their path is typed. Ctrl+Alt+G
// gets the file on the server whose path is on the clipboard.
package main

import (
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"golang.org/x/term"

	"github.com/HyeonseokYou/sshdrop/ptyx"
)

var rawInput = readInput // replaced in test builds to record input

func main() { os.Exit(run()) }

func fail(a ...any) int { fmt.Fprintln(os.Stderr, append([]any{"sshdrop:"}, a...)...); return 1 }

func run() int {
	if len(os.Args) > 1 && os.Args[1] == "--inbox" { // tests: force the old ConPTY
		os.Setenv("SSHDROP_CONPTY", "inbox")
		os.Args = append(os.Args[:1], os.Args[2:]...)
	}
	if len(os.Args) < 2 {
		return fail("usage: sshdrop [ssh options] user@host        connect, like ssh\n       sshdrop setup [ssh options] user@host  put your SSH key on the server\n       sshdrop config                         show or change settings")
	}
	ssh, err := sshPath()
	if err != nil {
		return fail("OpenSSH client not found:", err)
	}
	if os.Args[1] == "config" {
		return configCommand(os.Args[2:])
	}
	if len(os.Args) > 2 && os.Args[1] == "setup" {
		return setup(ssh, os.Args[2:])
	}
	if onWindows { // elsewhere transfers share the connection and need no key
		offerSetup(ssh, os.Args[1:])
	}
	conn, cleanup := shareConnection(ssh, os.Args[1:])
	defer cleanup()
	argv := append([]string{ssh}, conn...)
	argv = append(argv, os.Args[1:]...)
	_, name := splitArgs(os.Args[1:])

	// The log records events only, never typed text, output or file names.
	logPath := filepath.Join(os.TempDir(), "sshdrop.log")
	if st, err := os.Stat(logPath); err == nil && st.Size() > 1<<20 {
		os.Truncate(logPath, 0) // other windows append, so they keep working
	}
	if f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		defer f.Close()
		log.SetOutput(f)
	} else {
		log.SetOutput(io.Discard)
	}
	log.SetPrefix(fmt.Sprintf("[%d %s] ", os.Getpid(), name))

	outFd := int(os.Stdout.Fd())
	w, h, err := term.GetSize(outFd)
	if err != nil {
		return fail("run this in an interactive terminal:", err)
	}
	restore, err := setupConsole()
	if err != nil {
		return fail("cannot set raw mode:", err)
	}
	defer restore()
	p, err := ptyx.Start(argv, w, h)
	if err != nil {
		restore()
		return fail("cannot start ssh:", err)
	}
	log.Printf("start %s/%s pty=%s size=%dx%d", runtime.GOOS, runtime.GOARCH, p.Backend, w, h)

	scr := &screen{w: os.Stdout}
	outDone := make(chan struct{})
	go func() {
		defer close(outDone)
		io.CopyBuffer(scr, struct{ io.Reader }{p}, make([]byte, 32*1024))
	}()

	input := make(chan []byte)
	go func() {
		b := make([]byte, 8*1024)
		for {
			n, err := rawInput(b)
			if err != nil {
				log.Print("input: ", err)
				return
			}
			input <- append([]byte(nil), b[:n]...)
		}
	}()
	go func() { // the only writer to the pty
		f := &Filter{}
		a := &attach{srv: &server{ssh: ssh, args: os.Args[1:], shared: conn}, name: name, scr: scr, keys: f,
			results: make(chan result), progress: make(chan progress, 1), asks: make(chan string)}
		f.On, f.OnPaste = a.onKey, a.onPaste
		tick := time.Tick(500 * time.Millisecond)
		for {
			var timeout <-chan time.Time
			if d := f.Wait(); d > 0 {
				timeout = time.After(d)
			}
			select {
			case in := <-input:
				p.Write(f.Feed(in))
			case <-timeout:
				p.Write(f.Flush())
			case pr := <-a.progress:
				a.onProgress(pr)
			case q := <-a.asks:
				a.ask(q)
			case r := <-a.results:
				p.Write(a.finish(r))
			case <-tick:
				a.tick()
			}
		}
	}()
	go func() { // polling works the same way on every OS
		for range time.Tick(200 * time.Millisecond) {
			if nw, nh, err := term.GetSize(outFd); err == nil && (nw != w || nh != h) {
				w, h = nw, nh
				p.Resize(w, h)
				log.Printf("resize %dx%d", w, h)
			}
		}
	}()

	code, err := p.Wait()
	time.Sleep(100 * time.Millisecond) // let the last output arrive before closing
	go p.Close()
	select {
	case <-outDone:
	case <-time.After(2 * time.Second):
	}
	log.Print("exit code=", code, " err=", err)
	return code
}

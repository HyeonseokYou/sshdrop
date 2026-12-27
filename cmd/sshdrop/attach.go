package main

import (
	"context"
	"fmt"
	"log"
	"runtime"
	"strings"
	"time"
	"unicode"
)

type result struct {
	paths []string
	size  int64
	err   error
}

// attach owns the transfer state of this pane. Every method runs on the input
// goroutine, so a path can only ever reach the pane that asked for it.
type attach struct {
	ssh  string
	args []string
	name string
	scr  *screen
	keys *Filter

	results  chan result
	progress chan string
	cancel   context.CancelFunc // non-nil while a transfer runs
	pending  string             // uploaded path waiting for Ctrl+Alt+I

	title string
	until time.Time // keep showing title until then; apps overwrite it
}

func (a *attach) onKey(key byte, enc string) ([]byte, bool) {
	log.Printf("hotkey %c encoding=%s", key, enc)
	switch key {
	case 'v':
		if a.cancel == nil {
			a.start()
		}
		return nil, true
	case 'x':
		if a.cancel == nil {
			return nil, false
		}
		a.cancel()
		return nil, true
	default: // 'i'
		if a.pending == "" {
			return nil, false
		}
		text := a.pending
		a.pending = ""
		a.show("경로를 넣었습니다", 3*time.Second, 0, 0)
		return a.scr.pasted(text), true
	}
}

func (a *attach) start() {
	ctx, cancel := context.WithCancel(context.Background())
	a.cancel = cancel
	a.keys.Typed = false
	a.show("클립보드 확인 중", time.Hour, 3, 0)
	go func() {
		files, err := readClipboard()
		if err != nil {
			a.results <- result{err: err}
			return
		}
		size := totalSize(files)
		paths, err := upload(ctx, a.ssh, a.args, files, func(pct int) {
			select { // drop updates rather than slow the transfer down
			case a.progress <- fmt.Sprintf("%d %d %d", len(files), size, pct):
			default:
			}
		})
		a.results <- result{paths, size, err}
	}()
}

func (a *attach) onProgress(p string) {
	var n, pct int
	var size int64
	fmt.Sscan(p, &n, &size, &pct)
	if a.cancel != nil {
		a.show(fmt.Sprintf("%d개 %s 전송 중 %d%% (취소 Ctrl+Alt+X)", n, sizeText(size), pct), time.Hour, 1, pct)
	}
}

// finish returns bytes to type into the pane. It never contains Enter.
func (a *attach) finish(r result) []byte {
	a.cancel()
	a.cancel = nil
	if r.err != nil {
		log.Print("transfer failed: ", logText(r.err))
		a.show("전송 안 됨: "+r.err.Error(), 10*time.Second, 2, 100)
		return nil
	}
	log.Printf("transfer ok files=%d auto-insert=%v", len(r.paths), !a.keys.Typed)
	text := strings.Join(r.paths, " ") + " "
	if a.keys.Typed {
		a.pending = text
		a.show(fmt.Sprintf("%d개 %s 전송 완료 - Ctrl+Alt+I 로 경로 넣기", len(r.paths), sizeText(r.size)), 15*time.Second, 0, 0)
		return nil
	}
	a.show(fmt.Sprintf("%d개 %s 전송 완료", len(r.paths), sizeText(r.size)), 5*time.Second, 0, 0)
	return a.scr.pasted(text)
}

// show puts a status in the tab title, plus the tab progress ring on Windows
// (state: 0 none, 1 percent, 2 error, 3 busy).
func (a *attach) show(msg string, d time.Duration, state, pct int) {
	msg = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, msg)
	a.title = fmt.Sprintf("\x1b]0;[sshdrop] %s: %s\x07", a.name, msg)
	if runtime.GOOS == "windows" { // elsewhere OSC 9 can pop up a notification
		a.title += fmt.Sprintf("\x1b]9;4;%d;%d\x07", state, pct)
	}
	a.until = time.Now().Add(d)
	a.scr.inject(a.title)
}

// tick repeats the status, then puts the title back and clears the progress ring.
func (a *attach) tick() {
	if a.title == "" {
		return
	}
	if time.Now().Before(a.until) {
		a.scr.inject(a.title)
		return
	}
	a.title = ""
	seq := "\x1b]0;" + a.scr.lastTitle(a.name) + "\x07"
	if runtime.GOOS == "windows" {
		seq += "\x1b]9;4;0;0\x07"
	}
	a.scr.inject(seq)
}

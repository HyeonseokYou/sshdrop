package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"runtime"
	"strings"
	"time"
	"unicode"
)

type result struct {
	paths []string
	what  string // "3 files, 28.9MB"
	err   error
}

// attach owns the transfer state of this pane. Every method runs on the input
// goroutine, so a path can only ever reach the pane that asked for it.
type attach struct {
	ssh  string
	args []string
	conn []string // options that share the session's connection
	name string
	scr  *screen
	keys *Filter

	results  chan result
	progress chan progress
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
			a.start(readClipboard)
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
		a.show(tr("경로를 넣었습니다", "path inserted"), 3*time.Second, 0, 0)
		return a.scr.pasted(text), true
	}
}

// onPaste takes over text that is really a file dropped on the window.
func (a *attach) onPaste(text string, marked bool) bool {
	// Windows Terminal marks drops like pastes when the remote app asks for it.
	// Unmarked text then comes from a tool that types for the user.
	if onWindows && !marked && a.scr.wantsMarks() {
		return false
	}
	read := findDrop(text)
	if read == nil {
		return false
	}
	log.Print("drop")
	if a.cancel == nil {
		a.start(read)
	} // else: a local path is useless on the server, and the title shows the running transfer
	return true
}

func (a *attach) start(read reader) {
	ctx, cancel := context.WithCancel(context.Background())
	a.cancel = cancel
	a.keys.Typed = false
	a.show(tr("파일 확인 중", "reading files"), time.Hour, 3, 0)
	go func() {
		b, err := read(ctx)
		if ctx.Err() != nil {
			err = errors.New(tr("취소했습니다", "cancelled"))
		}
		if err != nil {
			a.results <- result{err: err}
			return
		}
		what := fmt.Sprintf(tr("%d개 %s", "%d files, %s"), b.count(), sizeText(b.size()))
		paths, err := upload(ctx, a.ssh, a.conn, a.args, b, func(pct int) {
			select { // drop updates rather than slow the transfer down
			case a.progress <- progress{what, pct}:
			default:
			}
		})
		if b.skipped > 0 {
			what += fmt.Sprintf(tr(" (링크 등 %d개 제외)", " (%d links or special files skipped)"), b.skipped)
		}
		a.results <- result{paths, what, err}
	}()
}

type progress struct {
	what string
	pct  int
}

func (a *attach) onProgress(p progress) {
	if a.cancel != nil {
		a.show(fmt.Sprintf(tr("%s 전송 중 %d%% (취소 Ctrl+Alt+X)", "sending %s, %d%% (cancel: Ctrl+Alt+X)"), p.what, p.pct), time.Hour, 1, p.pct)
	}
}

// finish returns bytes to type into the pane. It never contains Enter.
func (a *attach) finish(r result) []byte {
	a.cancel()
	a.cancel = nil
	if r.err != nil {
		log.Print("transfer failed: ", logText(r.err))
		a.show(tr("전송 안 됨: ", "not sent: ")+r.err.Error(), 10*time.Second, 2, 100)
		return nil
	}
	log.Printf("transfer ok files=%d auto-insert=%v", len(r.paths), !a.keys.Typed)
	text := strings.Join(r.paths, " ") + " "
	if a.keys.Typed {
		a.pending = text
		a.show(fmt.Sprintf(tr("%s 전송 완료 - Ctrl+Alt+I 로 경로 넣기", "sent %s - press Ctrl+Alt+I to insert the path"), r.what), 15*time.Second, 0, 0)
		return nil
	}
	a.show(fmt.Sprintf(tr("%s 전송 완료", "sent %s"), r.what), 5*time.Second, 0, 0)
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

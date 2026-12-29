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
	recv  bool   // came from the server: nothing to type
	err   error
}

// attach owns the transfer state of this pane. Every method runs on the input
// goroutine, so a path can only ever reach the pane that asked for it.
type attach struct {
	srv  *server // used by one transfer at a time
	name string
	scr  *screen
	keys *Filter

	results  chan result
	progress chan progress
	asks     chan string
	answer   chan bool // where the running transfer waits for a yes
	asking   bool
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
		} else if a.asking {
			a.asking = false
			a.keys.Typed = false
			a.reply(a.answer, true)
		}
		return nil, true
	case 'g', 'd': // Ubuntu keeps Ctrl+Alt+D for itself
		if a.cancel == nil {
			a.fetch()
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

// ask shows a question about the running transfer: yes is Ctrl+Alt+V again, or
// the button of a message box on Windows.
func (a *attach) ask(question string) {
	if a.cancel == nil {
		return
	}
	a.asking = true
	a.show(question+tr(" 보내기 Ctrl+Alt+V, 취소 Ctrl+Alt+X", " yes: Ctrl+Alt+V, no: Ctrl+Alt+X"), time.Hour, 3, 0)
	answer := a.answer
	popupAsk(question, func(yes bool) { a.reply(answer, yes) })
}

// reply never blocks: the first answer counts, and a box may be closed late.
func (a *attach) reply(answer chan bool, yes bool) {
	select {
	case answer <- yes:
	default:
	}
}

func (a *attach) start(read reader) {
	ctx, cancel := context.WithCancel(context.Background())
	a.cancel = cancel
	a.asking = false
	answer := make(chan bool, 1)
	a.answer = answer
	conf := loadConfig()
	a.keys.Typed = false
	a.show(tr("파일 확인 중", "reading files"), time.Hour, 3, 0)
	go func() {
		b, err := read(ctx)
		if ctx.Err() != nil {
			err = errCancelled
		}
		if err != nil {
			a.results <- result{err: err}
			return
		}
		what := fmt.Sprintf(tr("%d개 %s", "%d files, %s"), b.count(), sizeText(b.size()))
		if conf.askAbove > 0 && b.size() > conf.askAbove {
			yes := false
			select {
			case a.asks <- fmt.Sprintf(tr("%s에 %s을(를) 보낼까요?", "Send to %s: %s?"), a.name, what):
				select {
				case yes = <-answer:
				case <-ctx.Done():
				}
			case <-ctx.Done():
			}
			if !yes {
				a.results <- result{err: errCancelled}
				return
			}
		}
		var paths []string
		send := func(pct int) {
			select { // drop updates rather than slow the transfer down
			case a.progress <- progress{what, pct}:
			default:
			}
		}
		err = a.srv.try(ctx, func() (err error) {
			paths, err = a.srv.upload(ctx, b, conf.keepDays, send)
			return
		})
		if b.skipped > 0 {
			what += fmt.Sprintf(tr(" (링크 등 %d개 제외)", " (%d links or special files skipped)"), b.skipped)
		}
		a.results <- result{paths: paths, what: what, err: err}
	}()
}

// fetch gets the files whose path on the server the user has copied.
func (a *attach) fetch() {
	ctx, cancel := context.WithCancel(context.Background())
	a.cancel = cancel
	a.show(tr("서버에서 찾는 중 (취소 Ctrl+Alt+X)", "looking on the server (cancel: Ctrl+Alt+X)"), time.Hour, 3, 0)
	go func() {
		cctx, done := context.WithTimeout(ctx, 5*time.Second)
		text, err := clipboardText(cctx)
		done()
		var paths []request
		if err == nil {
			paths, err = remotePaths(text)
		}
		log.Print("receive: ", shape(paths))
		if err != nil {
			a.results <- result{err: err, recv: true}
			return
		}
		var saved []string
		skipped := 0
		got := func(n int64) {
			select {
			case a.progress <- progress{sizeText(n), -1}:
			default:
			}
		}
		err = a.srv.try(ctx, func() (err error) {
			saved, skipped, err = a.srv.receive(ctx, paths, got)
			return
		})
		what := strings.Join(saved, ", ")
		if len(saved) > 3 {
			what = fmt.Sprintf(tr("%d개", "%d items"), len(saved))
		}
		if skipped > 0 {
			what += fmt.Sprintf(tr(" (링크 등 %d개 제외)", " (%d links or special files skipped)"), skipped)
		}
		a.results <- result{paths: saved, what: what, err: err, recv: true}
	}()
}

type progress struct {
	what string
	pct  int // -1 while receiving: the total is not known
}

func (a *attach) onProgress(p progress) {
	a.asking = false
	if a.cancel != nil && p.pct < 0 {
		a.show(fmt.Sprintf(tr("%s 받는 중 (취소 Ctrl+Alt+X)", "receiving, %s so far (cancel: Ctrl+Alt+X)"), p.what), time.Hour, 3, 0)
	} else if a.cancel != nil {
		a.show(fmt.Sprintf(tr("%s 전송 중 %d%% (취소 Ctrl+Alt+X)", "sending %s, %d%% (cancel: Ctrl+Alt+X)"), p.what, p.pct), time.Hour, 1, p.pct)
	}
}

// finish returns bytes to type into the pane. It never contains Enter.
func (a *attach) finish(r result) []byte {
	a.cancel()
	a.cancel, a.asking = nil, false
	if r.err != nil {
		log.Print("transfer failed: ", logText(r.err))
		msg := tr("전송 안 됨: ", "not sent: ")
		if r.recv {
			msg = tr("받지 못함: ", "not received: ")
		}
		if errors.Is(r.err, errNoKey) {
			a.askSetup()
		} else if !errors.Is(r.err, errCancelled) {
			popup(msg + r.err.Error())
		}
		a.show(msg+r.err.Error(), 10*time.Second, 2, 100)
		return nil
	}
	if r.recv {
		log.Printf("receive ok items=%d", len(r.paths))
		a.show(fmt.Sprintf(tr("다운로드 폴더의 sshdrop에 저장: %s", "saved in Downloads/sshdrop: %s"), r.what), 10*time.Second, 0, 0)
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

// askSetup offers to add the missing key. The session keeps running meanwhile.
func (a *attach) askSetup() {
	args := a.srv.args
	popupAsk(tr("이 서버에 SSH 키가 등록되어 있지 않아 파일을 주고받을 수 없습니다.\n\n지금 등록할까요? 새 창에서 비밀번호를 한 번만 입력하면 됩니다.\n끝나면 이 창에서 다시 시도하세요.",
		"This server does not have your SSH key, so files cannot be sent or received.\n\nAdd it now? You enter your password once, in a new window.\nThen try again here."), func(yes bool) {
		if yes {
			log.Print("setup window")
			openSetup(args)
		}
	})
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

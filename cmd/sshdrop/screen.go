package main

import (
	"io"
	"strings"
	"sync"
)

// screen forwards ssh output and inserts our own title updates only between
// escape sequences and characters, so they never corrupt a full-screen app.
type screen struct {
	mu     sync.Mutex
	w      io.Writer
	st     byte // 0 text, 'e' after ESC, '[' in CSI, ']' in a string, '\\' ESC in a string
	need   int  // continuation bytes missing from the current UTF-8 character
	csi    []byte
	osc    []byte
	title  string // last title the remote app set
	paste  bool   // remote app enabled bracketed paste
	queued string
}

func (s *screen) Write(b []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, err := s.w.Write(b)
	for _, c := range b {
		s.track(c)
	}
	if s.queued != "" && s.st == 0 && s.need == 0 {
		io.WriteString(s.w, s.queued)
		s.queued = ""
	}
	return n, err
}

func (s *screen) track(c byte) {
	if c == 0x18 || c == 0x1a { // CAN and SUB abort any sequence
		s.st = 0
		return
	}
	switch s.st {
	case 0:
		switch {
		case c == 0x1b:
			s.st, s.need = 'e', 0
		case c >= 0xf0:
			s.need = 3
		case c >= 0xe0:
			s.need = 2
		case c >= 0xc0:
			s.need = 1
		case c >= 0x80 && s.need > 0:
			s.need--
		default:
			s.need = 0
		}
	case 'e':
		switch {
		case c == '[':
			s.st, s.csi = '[', s.csi[:0]
		case strings.IndexByte("]PX^_", c) >= 0:
			s.st, s.osc = ']', append(s.osc[:0], c)
		case c >= 0x20 && c < 0x30 || c == 0x1b: // intermediate byte, or restart
		default:
			s.st = 0
		}
	case '[':
		if c == 0x1b {
			s.st = 'e'
		} else if c >= 0x40 && c <= 0x7e {
			s.st = 0
			if p := string(s.csi); (c == 'h' || c == 'l') && strings.HasPrefix(p, "?") {
				for _, m := range strings.Split(p[1:], ";") {
					if m == "2004" {
						s.paste = c == 'h'
					}
				}
			}
		} else if len(s.csi) < maxSeq {
			s.csi = append(s.csi, c)
		}
	case ']':
		if c == 0x07 {
			s.endString()
		} else if c == 0x1b {
			s.st = '\\'
		} else if len(s.osc) < 1024 {
			s.osc = append(s.osc, c)
		}
	case '\\':
		s.st = ']'
		if c == '\\' {
			s.endString()
		}
	}
}

func (s *screen) endString() {
	s.st = 0
	if t := string(s.osc); strings.HasPrefix(t, "]0;") || strings.HasPrefix(t, "]2;") {
		s.title = t[3:]
	}
}

// lastTitle returns the title to put back after our status, or def.
func (s *screen) lastTitle(def string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.title != "" {
		return s.title
	}
	return def
}

// inject writes seq now, or right after the sequence in progress ends.
func (s *screen) inject(seq string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.st == 0 && s.need == 0 {
		io.WriteString(s.w, seq)
	} else {
		s.queued = seq
	}
}

// wantsMarks reports whether the remote app enabled bracketed paste.
func (s *screen) wantsMarks() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.paste
}

// pasted wraps text the way the terminal would for the remote app right now.
func (s *screen) pasted(text string) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.paste {
		text = "\x1b[200~" + text + "\x1b[201~"
	}
	return []byte(text)
}

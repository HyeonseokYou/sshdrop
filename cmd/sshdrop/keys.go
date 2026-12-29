package main

import (
	"bytes"
	"strconv"
	"strings"
	"time"
)

// Filter picks the Ctrl+Alt hotkeys (v, i, x, g, d) out of the input stream and
// passes everything else through unchanged. The same key arrives in one of
// three encodings, depending on the keyboard mode the remote app asked for.
type Filter struct {
	// On handles a hotkey press. If it consumes the key, out is sent instead.
	On func(key byte, enc string) (out []byte, consumed bool)
	// Typed is set when the user presses any other key. The owner resets it.
	Typed bool

	// OnPaste sees pasted text that looks like a file path. True swallows it.
	// marked says whether the terminal marked it as a paste.
	OnPaste func(text string, marked bool) bool

	grab  int    // 0 no, 1 inside a bracketed paste, 2 a paste without brackets
	held  []byte // the paste so far
	pend  []byte // incomplete escape sequence, held until the next Feed or Flush
	paste bool   // inside a bracketed paste: never treat content as a hotkey
	eaten [256]bool
}

const maxSeq = 64

const maxHeld = 32 * 1024

// Wait is how long to wait for more input before calling Flush; 0 is forever.
func (f *Filter) Wait() time.Duration {
	switch {
	case f.grab == 1:
		return 500 * time.Millisecond
	case f.grab == 2: // long enough to see an Enter that belongs to the text
		return 100 * time.Millisecond
	case len(f.pend) > 0:
		return 30 * time.Millisecond
	}
	return 0
}

func (f *Filter) Feed(in []byte) (out []byte) {
	// Without bracketed paste, a drop is a burst of text no one can type.
	if f.OnPaste != nil && !f.paste && len(f.pend) == 0 && !bytes.ContainsRune(in, 0x1b) &&
		(f.grab == 2 || f.grab == 0 && len(in) >= 4 && pathLike(string(in))) {
		f.grab = 2
		if f.held = append(f.held, in...); len(f.held) > maxHeld {
			out = f.release()
		}
		return
	}
	if f.grab == 2 {
		// A key right behind the text means a tool is typing. Focus and mouse
		// reports, on the other hand, are normal after a drop.
		held, typed := f.held, f.Typed
		f.grab, f.held, f.Typed = 0, nil, false
		rest := f.Feed(in)
		if !f.Typed {
			f.Typed = typed
			if f.OnPaste(string(held), false) {
				return rest
			}
			f.Typed = true
		}
		return append(held, rest...)
	}
	b := append(f.pend, in...)
	f.pend = nil
	put := func(p ...byte) {
		if f.grab == 0 {
			out = append(out, p...)
			return
		}
		f.held = append(f.held, p...)
		if len(f.held) >= 4 && !pathLike(string(f.held)) || len(f.held) > maxHeld {
			out = append(out, f.release()...)
		}
	}
	for i := 0; i < len(b); {
		if b[i] != 0x1b {
			f.Typed = f.Typed || f.grab == 0
			put(b[i])
			i++
			continue
		}
		rest := b[i:]
		if len(rest) == 1 {
			f.pend = bytes.Clone(rest)
			return
		}
		if key := map[byte]byte{0x16: 'v', 0x09: 'i', 0x18: 'x', 0x07: 'g', 0x04: 'd'}[rest[1]]; key != 0 && !f.paste {
			if ins, ok := f.On(key, "legacy"); ok {
				put(ins...)
				i += 2
				continue
			}
		}
		if rest[1] != '[' {
			f.Typed = f.Typed || f.grab == 0
			put(b[i])
			i++
			continue
		}
		n := 2
		for n < len(rest) && (rest[n] < 0x40 || rest[n] > 0x7e) {
			n++
		}
		if n == len(rest) {
			if n < maxSeq {
				f.pend = bytes.Clone(rest)
				return
			}
			put(rest...)
			return
		}
		seq := string(rest[2 : n+1])
		i += n + 1
		if seq == "200~" {
			f.paste = true
			if f.OnPaste != nil {
				f.grab, f.held = 1, nil
				continue
			}
		} else if seq == "201~" {
			f.paste = false
			if f.grab == 1 {
				if f.OnPaste(string(f.held), true) {
					f.grab, f.held = 0, nil
					continue
				}
				out = append(out, f.release()...)
			}
		} else if key, enc, press := hotkey(seq); key != 0 && !f.paste {
			if press {
				var ins []byte
				ins, f.eaten[key] = f.On(key, enc)
				put(ins...)
			}
			if f.eaten[key] {
				continue // the release of a consumed key is consumed too
			}
		}
		f.Typed = f.Typed || f.grab == 0 && isTyping(seq)
		put(rest[:n+1]...)
	}
	return
}

// release gives up on a held paste and returns it as it came.
func (f *Filter) release() (out []byte) {
	if f.grab == 1 {
		out = []byte("\x1b[200~")
	}
	out = append(out, f.held...)
	f.grab, f.held, f.Typed = 0, nil, true
	return
}

func (f *Filter) endRaw() []byte {
	if f.OnPaste(string(f.held), false) {
		f.grab, f.held = 0, nil
		return nil
	}
	return f.release()
}

// Flush gives up waiting: for the rest of a sequence (a lone Esc key press),
// or for the end of a paste.
func (f *Filter) Flush() (out []byte) {
	switch f.grab {
	case 1:
		out = f.release()
	case 2:
		out = f.endRaw()
	}
	f.Typed = f.Typed || len(f.pend) > 0
	out = append(out, f.pend...)
	f.pend = nil
	return
}

func num(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		return -1
	}
	return n
}

// Key codes: the Latin letter, and the jamo on the same key of a Korean layout.
var kittyKeys = map[int]byte{'v': 'v', 'ㅍ': 'v', 'i': 'i', 'ㅑ': 'i', 'x': 'x', 'ㅌ': 'x', 'g': 'g', 'ㅎ': 'g', 'd': 'd', 'ㅇ': 'd'}
var vkKeys = map[int]byte{'V': 'v', 'I': 'i', 'X': 'x', 'G': 'g', 'D': 'd'}
var scanKeys = map[int]byte{47: 'v', 23: 'i', 45: 'x', 34: 'g', 32: 'd'} // when an IME hides the key

func hotkey(seq string) (key byte, enc string, press bool) {
	body, final := seq[:len(seq)-1], seq[len(seq)-1]
	p := strings.Split(body, ";")
	switch {
	case final == 'u' && len(p) >= 2: // kitty: code[:shifted[:base]];mods[:event]
		for _, c := range strings.Split(p[0], ":") {
			if k := kittyKeys[num(c)]; k != 0 {
				key = k
			}
		}
		m := strings.Split(p[1], ":")
		const locks = 64 | 128 // caps lock, num lock
		if key != 0 && num(m[0]) > 0 && (num(m[0])-1)&^locks == 2|4 {
			return key, "kitty", len(m) < 2 || m[1] == "1"
		}
	case final == '_' && len(p) == 6: // win32-input-mode: Vk;Sc;Uc;Kd;Cs;Rc
		key = vkKeys[num(p[0])]
		if num(p[0]) == 229 {
			key = scanKeys[num(p[1])]
		}
		cs := num(p[4])
		if key != 0 && cs >= 0 && cs&0x3 != 0 && cs&0xc != 0 && cs&0x10 == 0 {
			return key, "win32", p[3] == "1"
		}
	}
	return 0, "", false
}

// isTyping separates real key presses from focus, mouse, key release, modifier
// and terminal-reply sequences.
func isTyping(seq string) bool {
	body, final := seq[:len(seq)-1], seq[len(seq)-1]
	p := strings.Split(body, ";")
	switch final {
	case 'I', 'O', 'M', 'm', 'c', 'n', 'R', 'y', 't':
		return false
	case 'u':
		if strings.HasPrefix(body, "?") || len(p) > 1 && strings.HasSuffix(p[1], ":3") {
			return false
		}
		code := num(strings.Split(p[0], ":")[0])
		return code < 57358 || code > 57363 && (code < 57441 || code > 57454)
	case '_':
		vk := num(p[0])
		return !(len(p) == 6 && p[3] == "0") && !(vk >= 16 && vk <= 18) && vk != 91 && vk != 92
	}
	return true
}

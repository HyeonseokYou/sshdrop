package main

import (
	"bytes"
	"strconv"
	"strings"
)

// Filter picks the Ctrl+Alt hotkeys (v, i, x) out of the input stream and
// passes everything else through unchanged. The same key arrives in one of
// three encodings, depending on the keyboard mode the remote app asked for.
type Filter struct {
	// On handles a hotkey press. If it consumes the key, out is sent instead.
	On func(key byte, enc string) (out []byte, consumed bool)
	// Typed is set when the user presses any other key. The owner resets it.
	Typed bool

	pend  []byte // incomplete escape sequence, held until the next Feed or Flush
	paste bool   // inside a bracketed paste: never treat content as a hotkey
	eaten [256]bool
}

const maxSeq = 64

func (f *Filter) Feed(in []byte) (out []byte) {
	b := append(f.pend, in...)
	f.pend = nil
	for i := 0; i < len(b); {
		if b[i] != 0x1b {
			f.Typed = true
			out = append(out, b[i])
			i++
			continue
		}
		rest := b[i:]
		if len(rest) == 1 {
			f.pend = bytes.Clone(rest)
			return
		}
		if key := map[byte]byte{0x16: 'v', 0x09: 'i', 0x18: 'x'}[rest[1]]; key != 0 && !f.paste {
			if ins, ok := f.On(key, "legacy"); ok {
				out = append(out, ins...)
				i += 2
				continue
			}
		}
		if rest[1] != '[' {
			f.Typed = true
			out = append(out, b[i])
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
			return append(out, rest...)
		}
		seq := string(rest[2 : n+1])
		i += n + 1
		if seq == "200~" || seq == "201~" {
			f.paste = seq == "200~"
		} else if key, enc, press := hotkey(seq); key != 0 && !f.paste {
			if press {
				var ins []byte
				ins, f.eaten[key] = f.On(key, enc)
				out = append(out, ins...)
			}
			if f.eaten[key] {
				continue // the release of a consumed key is consumed too
			}
		}
		f.Typed = f.Typed || isTyping(seq)
		out = append(out, rest[:n+1]...)
	}
	return
}

// Flush gives up waiting for the rest of a sequence (a lone Esc key press).
func (f *Filter) Flush() []byte {
	p := f.pend
	f.pend = nil
	f.Typed = f.Typed || len(p) > 0
	return p
}

func num(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		return -1
	}
	return n
}

// Key codes: the Latin letter, and the jamo on the same key of a Korean layout.
var kittyKeys = map[int]byte{'v': 'v', 'ㅍ': 'v', 'i': 'i', 'ㅑ': 'i', 'x': 'x', 'ㅌ': 'x'}
var vkKeys = map[int]byte{'V': 'v', 'I': 'i', 'X': 'x'}
var scanKeys = map[int]byte{47: 'v', 23: 'i', 45: 'x'} // when an IME hides the key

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

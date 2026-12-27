package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"golang.design/x/clipboard"
)

const onWindows = runtime.GOOS == "windows"

// A terminal types the path of a file dropped on it, exactly like a paste.
// pathLike says whether text starts like such a path. It needs 4 characters.
func pathLike(s string) bool {
	if len(s) > 0 && (s[0] == '"' || s[0] == '\'') {
		s = s[1:]
	}
	if onWindows {
		return len(s) >= 3 && (s[0]|0x20) >= 'a' && (s[0]|0x20) <= 'z' && s[1:3] == `:\` || strings.HasPrefix(s, `\\`)
	}
	return strings.HasPrefix(s, "/") || strings.HasPrefix(s, "file:/") || strings.HasPrefix("file:/", s) && len(s) >= 3
}

// splitPaths undoes the quoting terminals add: double quotes on Windows, shell
// quoting elsewhere. ok is false if the text is not a well-formed list.
func splitPaths(text string, windows bool) (out []string, ok bool) {
	var cur strings.Builder
	quote, inWord := rune(0), false
	esc := false
	for _, r := range text {
		switch {
		case esc:
			cur.WriteRune(r)
			esc = false
		case !windows && r == '\\' && quote != '\'':
			esc, inWord = true, true
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '"' || !windows && r == '\'':
			quote, inWord = r, true
		case r == ' ':
			if inWord {
				out = append(out, cur.String())
				cur.Reset()
				inWord = false
			}
		default:
			cur.WriteRune(r)
			inWord = true
		}
	}
	if inWord {
		out = append(out, cur.String())
	}
	for i, p := range out {
		if u, err := url.Parse(p); err == nil && u.Scheme == "file" && !windows {
			out[i] = u.Path
		}
	}
	return out, quote == 0 && !esc && len(out) > 0
}

// Variables so the end-to-end test can replace the clipboard.
var clipboardFiles = func(ctx context.Context) ([]string, error) {
	if err := clipboard.Init(); err != nil {
		return nil, fmt.Errorf("%s: %w", tr("클립보드를 열 수 없습니다", "cannot open the clipboard"), err)
	}
	raw, err := clipboard.Read(ctx, clipboard.FmtFiles)
	if errors.Is(err, clipboard.ErrNoData) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	listed := 0
	for _, line := range strings.Split(string(raw), "\n") {
		if line = strings.TrimSpace(line); line != "" && line[0] != '#' {
			listed++
		}
	}
	if listed == 0 {
		return nil, nil
	}
	paths, err := clipboard.ReadFiles(ctx)
	if err != nil {
		return nil, err
	}
	// ReadFiles silently skips network paths. Never send only some of them.
	if len(paths) != listed {
		return nil, errNetwork()
	}
	return paths, nil
}

var clipboardText = func(ctx context.Context) (string, error) {
	if err := clipboard.Init(); err != nil {
		return "", err
	}
	b, err := clipboard.Read(ctx, clipboard.FmtText)
	if errors.Is(err, clipboard.ErrNoData) {
		return "", nil
	}
	return string(b), err
}

// primaryText is what a middle click pastes on Linux; empty elsewhere.
var primaryText = func(ctx context.Context) (string, error) {
	b, err := clipboard.Read(ctx, clipboard.FmtText, clipboard.FromPrimary())
	if errors.Is(err, clipboard.ErrNoData) || errors.Is(err, clipboard.ErrUnsupported) {
		return "", nil
	}
	return string(b), err
}

func errNetwork() error {
	return errors.New(tr("네트워크 폴더의 파일은 보낼 수 없습니다. 먼저 내 PC로 복사하세요", "files on network shares cannot be sent; copy them to this PC first"))
}

type reader func(context.Context) (*batch, error)

// findDrop decides whether pasted text is really a file dropped on the window.
// Text alone must never start a transfer: if the clipboard holds this very
// text, the user pasted it and gets it typed as usual. Terminals put spaces
// between dropped paths, so text with a line break is a pasted list or a command.
func findDrop(text string) reader {
	if strings.ContainsAny(text, "\r\n") {
		return nil
	}
	text = strings.TrimSpace(text)
	if !pathLike(text) {
		return nil
	}
	found := make(chan reader, 1)
	go func() { found <- checkDrop(text) }()
	select {
	case r := <-found:
		return r
	case <-time.After(1500 * time.Millisecond): // a dead network drive must not freeze typing
		return nil
	}
}

// sameText ignores spacing, because terminals change line breaks and tabs in
// what they paste.
func sameText(a, b string) bool {
	return strings.Join(strings.Fields(a), " ") == strings.Join(strings.Fields(b), " ")
}

func checkDrop(text string) reader {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	for _, get := range []func(context.Context) (string, error){clipboardText, primaryText} {
		pasted, err := get(ctx)
		if err != nil || sameText(pasted, text) {
			return nil
		}
	}
	// Files copied in a file manager and pasted: Windows Terminal types only
	// the first path, without quotes. Send all of them.
	if files, err := clipboardFiles(ctx); err == nil && len(files) > 0 && files[0] == text {
		return readClipboard
	}
	paths, ok := splitPaths(text, onWindows)
	if !ok {
		return nil
	}
	for _, p := range paths {
		if onWindows && strings.HasPrefix(p, `\\`) { // do not touch it: that would log in to the share
			return func(context.Context) (*batch, error) { return nil, errNetwork() }
		}
		if !filepath.IsAbs(p) {
			return nil
		}
		if _, err := os.Stat(p); err != nil {
			return nil
		}
	}
	return func(ctx context.Context) (*batch, error) { return collect(ctx, paths) }
}

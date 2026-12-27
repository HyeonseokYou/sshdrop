package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"testing"
)

// Only a real drop may start a transfer. Everything else that puts paths of
// existing files into the terminal must be typed as text.
func TestOnlyDropsAreSent(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.txt"), filepath.Join(dir, "b.txt")
	os.WriteFile(a, nil, 0o600)
	os.WriteFile(b, nil, 0o600)
	oldText, oldPrimary, oldFiles := clipboardText, primaryText, clipboardFiles
	defer func() { clipboardText, primaryText, clipboardFiles = oldText, oldPrimary, oldFiles }()
	clipboardFiles = func(context.Context) ([]string, error) { return nil, nil }

	for _, c := range []struct {
		name, input, clip, primary string
		sent                       bool
	}{
		{"drop one", a, "other", "", true},
		{"drop two", a + " " + b, "", "", true},
		{"drop with trailing space", a + " ", "", "", true},
		{"paste one", a, a, "", false},
		{"paste list, LF copied", a + "\r" + b, a + "\n" + b, "", false},
		{"paste list, CRLF copied", a + "\r" + b, a + "\r\n" + b + "\r\n", "", false},
		{"paste list, spacing changed by the terminal", a + " " + b, a + "\t" + b, "", false},
		{"typed by a tool, with Enter", a + "\r", "other", "", false},
		{"typed by a tool, several lines", a + "\n" + b + "\n", "other", "", false},
		{"middle-click paste on Linux", a, "other", a, false},
	} {
		clipboardText = func(context.Context) (string, error) { return c.clip, nil }
		primaryText = func(context.Context) (string, error) { return c.primary, nil }
		if got := findDrop(c.input) != nil; got != c.sent {
			t.Errorf("%s: sent=%v, want %v", c.name, got, c.sent)
		}
	}
	clipboardText = func(context.Context) (string, error) { return "", errors.New("locked by another program") }
	if findDrop(a) != nil {
		t.Error("clipboard unreadable: cannot tell a paste from a drop, so nothing may be sent")
	}

}

//go:build testclip

package main

import (
	"context"
	"os"
	"strconv"
	"strings"
)

// Only in end-to-end test builds: take the clipboard from the environment.
func init() {
	clipboardFiles = func(context.Context) ([]string, error) {
		if v := os.Getenv("SSHDROP_TEST_FILES"); v != "" {
			return strings.Split(v, "|"), nil
		}
		return nil, nil
	}
	clipboardText = func(context.Context) (string, error) { return os.Getenv("SSHDROP_TEST_TEXT"), nil }
	primaryText = func(context.Context) (string, error) { return "", nil }
	configPath = func() (string, error) { return os.Getenv("SSHDROP_TEST_CONFIG"), nil }
	real := offerSetup
	offerSetup = func(ssh string, args []string) {
		if os.Getenv("SSHDROP_TEST_OFFER") != "" {
			real(ssh, args)
		}
	}
	popupAsk = func(string, func(bool)) {}
	popup = func(string) {} // never on the desktop of whoever runs the tests
	downloadDir = func() (string, error) { return os.Getenv("SSHDROP_TEST_DOWNLOADS"), nil }
	if p := os.Getenv("SSHDROP_TEST_DUMP"); p != "" {
		f, _ := os.Create(p)
		readReal := readInput
		rawInput = func(b []byte) (int, error) {
			n, err := readReal(b)
			f.WriteString(strconv.Quote(string(b[:n])) + "\n")
			return n, err
		}
	}
}

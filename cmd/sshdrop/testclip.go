//go:build testclip

package main

import (
	"os"
	"strings"
)

// Only in end-to-end test builds: take files from the environment.
func init() {
	readClipboard = func() ([]source, error) { return fileSources(strings.Split(os.Getenv("SSHDROP_TEST_FILES"), "|")) }
}

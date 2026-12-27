package main

import (
	"os"
	"strings"
)

var korean = func() bool {
	for _, k := range []string{"SSHDROP_LANG", "LC_ALL", "LC_MESSAGES", "LANG"} {
		if v := os.Getenv(k); v != "" {
			return strings.HasPrefix(v, "ko")
		}
	}
	return systemKorean()
}()

// tr picks the message for the user's language.
func tr(ko, en string) string {
	if korean {
		return ko
	}
	return en
}

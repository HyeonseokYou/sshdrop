package main

import "testing"

func TestAALoop(t *testing.T) { // temporary
	for range 20 {
		t.Run("round", TestClipboardDarwin)
	}
}

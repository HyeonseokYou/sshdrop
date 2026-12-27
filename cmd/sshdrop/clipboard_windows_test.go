package main

import (
	"context"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"
	"unsafe"

	"golang.design/x/clipboard"
	"golang.org/x/sys/windows"
)

var user32 = windows.NewLazySystemDLL("user32.dll")

// isolate moves this process to its own window station, which has its own
// clipboard, and skips the test unless that is proven. Never set the clipboard
// from a child process here: children land on the real desktop and overwrite
// the clipboard of the logged-in user.
func isolate(t *testing.T) {
	korean = true
	ws, _, err := user32.NewProc("CreateWindowStationW").Call(0, 0, 0x37f, 0)
	if ws == 0 {
		t.Skip("no window station:", err)
	}
	user32.NewProc("SetProcessWindowStation").Call(ws)
	name, _ := windows.UTF16PtrFromString("d")
	user32.NewProc("CreateDesktopW").Call(uintptr(unsafe.Pointer(name)), 0, 0, 0, 0x1ff, 0)
	cur, _, _ := user32.NewProc("GetProcessWindowStation").Call()
	var buf [256]uint16
	r, _, _ := user32.NewProc("GetUserObjectInformationW").Call(cur, 2, uintptr(unsafe.Pointer(&buf[0])), unsafe.Sizeof(buf), 0)
	if got := windows.UTF16ToString(buf[:]); r == 0 || got == "" || got == "WinSta0" {
		t.Skipf("not isolated (station %q)", got)
	}
}

// setDIB stores a bitmap the way screenshot tools do.
func setDIB(t *testing.T, w, h int32) {
	dib := make([]byte, 40+w*h*4)
	binary.LittleEndian.PutUint32(dib, 40)
	binary.LittleEndian.PutUint32(dib[4:], uint32(w))
	binary.LittleEndian.PutUint32(dib[8:], uint32(h))
	binary.LittleEndian.PutUint16(dib[12:], 1)
	binary.LittleEndian.PutUint16(dib[14:], 32)
	setRaw(t, 8, dib) // CF_DIB
}

// setFiles stores a file list exactly as Explorer does. The clipboard library
// would drop network paths while writing.
func setFiles(t *testing.T, paths ...string) {
	b := make([]byte, 20) // DROPFILES
	b[0], b[16] = 20, 1   // offset of the list, wide characters
	for _, p := range append(paths, "") {
		for _, c := range append(utf16.Encode([]rune(p)), 0) {
			b = binary.LittleEndian.AppendUint16(b, c)
		}
	}
	setRaw(t, 15, b) // CF_HDROP
}

func setRaw(t *testing.T, format uintptr, data []byte) {
	t.Helper()
	k := windows.NewLazySystemDLL("kernel32.dll")
	m, _, _ := k.NewProc("GlobalAlloc").Call(0x42, uintptr(len(data)))
	p, _, _ := k.NewProc("GlobalLock").Call(m)
	windows.WriteProcessMemory(windows.CurrentProcess(), p, &data[0], uintptr(len(data)), nil)
	k.NewProc("GlobalUnlock").Call(m)
	if r, _, err := user32.NewProc("OpenClipboard").Call(0); r == 0 {
		t.Fatal(err)
	}
	user32.NewProc("EmptyClipboard").Call()
	r, _, err := user32.NewProc("SetClipboardData").Call(format, m)
	user32.NewProc("CloseClipboard").Call()
	if r == 0 {
		t.Fatal(err)
	}
}

func readBatch() (*batch, error) {
	b, err := readClipboard(context.Background())
	if b == nil {
		b = &batch{}
	}
	return b, err
}

// A dropped file arrives as text. The same text from the clipboard is a paste.
func TestDropOrPaste(t *testing.T) {
	isolate(t)
	ctx := context.Background()
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a b.txt"), filepath.Join(dir, "c.txt")
	os.WriteFile(a, []byte("1"), 0o600)
	os.WriteFile(b, []byte("22"), 0o600)
	count := func(text string) int {
		r := findDrop(text)
		if r == nil {
			return 0
		}
		got, err := r(ctx)
		if err != nil {
			return -1
		}
		return got.count()
	}
	both := `"` + a + `" ` + b
	clipboard.Write(ctx, clipboard.FmtText, []byte("something else"))
	for text, want := range map[string]int{both: 2, b: 1, dir: 2, b + ".missing": 0, "see " + b: 0, b + " please": 0, `\\nas\x\y.pdf`: -1, "C:": 0} {
		if got := count(text); got != want {
			t.Errorf("drop %q: %d files, want %d", text, got, want)
		}
	}
	clipboard.Write(ctx, clipboard.FmtText, []byte(both+"\r\n"))
	if count(both) != 0 {
		t.Error("pasted text must not start a transfer")
	}
	setFiles(t, a, b) // Explorer copy, then Ctrl+V: the terminal types the first path only
	if got := count(a); got != 2 {
		t.Errorf("copied files pasted: %d files, want both", got)
	}
}

func TestClipboard(t *testing.T) {
	isolate(t)
	if src, err := readBatch(); err == nil {
		t.Fatalf("expected an empty private clipboard, got %d items", len(src.files))
	}
	dir := t.TempDir()
	a, b := filepath.Join(dir, "한글 문서.pdf"), filepath.Join(dir, "b.txt")
	os.WriteFile(a, []byte("pdf"), 0o600)
	os.WriteFile(b, []byte("text"), 0o600)
	if _, err := clipboard.WriteFiles(context.Background(), []string{a, b}); err != nil {
		t.Fatal(err)
	}
	src, err := readBatch()
	if err != nil || len(src.files) != 2 || src.files[0].name != "001-한글_문서.pdf" || src.files[1].name != "002-b.txt" || src.files[0].size != 3 {
		t.Fatalf("files: %+v %v", src, err)
	}
	setFiles(t, dir)
	if src, err := readBatch(); err != nil || src.count() != 2 || len(src.roots) != 1 {
		t.Fatalf("folder: %+v %v", src, err)
	}
	setFiles(t, a, b)
	if src, err := readBatch(); err != nil || len(src.files) != 2 {
		t.Fatalf("Explorer format: %+v %v", src, err)
	}
	for _, list := range [][]string{{a, `\\nas\share\b.pdf`}, {`\\nas\share\b.pdf`}} {
		setFiles(t, list...)
		if src, err := readBatch(); err == nil || !strings.Contains(err.Error(), "네트워크") {
			t.Fatalf("%q must be refused as a network file: %d files, %v", list, len(src.files), err)
		}
	}
	setDIB(t, 40, 20)
	src, err = readBatch()
	if err != nil || len(src.files) != 1 || src.files[0].name != "001.png" {
		t.Fatalf("image: %+v %v", src, err)
	}
	r, _ := src.files[0].open()
	png, _ := io.ReadAll(r)
	if len(png) < 24 || string(png[1:4]) != "PNG" || binary.BigEndian.Uint32(png[16:]) != 40 || binary.BigEndian.Uint32(png[20:]) != 20 {
		t.Fatalf("not a 40x20 PNG: %d bytes", len(png))
	}
	clipboard.Write(context.Background(), clipboard.FmtText, []byte("hello"))
	if _, err := readBatch(); err == nil {
		t.Fatal("text only must be refused")
	}
}

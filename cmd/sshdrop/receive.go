package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
)

var pathStart = regexp.MustCompile("(?:^|[\\s\"'`(\\[:])(~?/)")

var (
	hasExt = regexp.MustCompile(`\.[A-Za-z][A-Za-z0-9]{0,7}$`)
	// A path up to its extension, and then text that cannot belong to it.
	upToExt    = regexp.MustCompile(`^(.*?\.[A-Za-z][A-Za-z0-9]{0,7})(?:[^A-Za-z0-9./_-].*)?$`)
	winPath    = regexp.MustCompile(`^[A-Za-z]:[\\/]`)
	winStart   = regexp.MustCompile("(?:^|[^A-Za-z0-9])([A-Za-z]:/)")
	lineNumber = regexp.MustCompile(`(:\d+){1,2}$`) // file.go:12
)

const (
	quotes = " \t\"'`"
	frame  = "│┃|└├╰╭─⎿●•"
)

// request is one thing to receive: the path as copied, then what is left of it
// without the words around it. The server takes the first that exists, so names
// with spaces or brackets still work.
type request []string

func newRequest(line string) request {
	if winPath.MatchString(line) { // the colon after the drive is not punctuation
		r := newRequest(line[2:])
		for i := range r {
			r[i] = line[:2] + r[i]
		}
		return r
	}
	r := request{line}
	add := func(p string) {
		if p = strings.Trim(p, quotes+frame); p != "" && p != r[len(r)-1] {
			r = append(r, p)
		}
	}
	rest := line
	if m := upToExt.FindStringSubmatch(line); m != nil {
		rest = m[1]
		add(rest) // "docs/a.md에 저장", "docs/a.md (12KB)"
	}
	for _, w := range strings.FieldsFunc(rest, func(r rune) bool { return strings.ContainsRune(quotes+frame+"(:=<>", r) }) {
		// "Write(docs/a.md", "File: docs/a.md". Without the folder it would be another file.
		if strings.Contains(w, "/") && (hasExt.MatchString(w) || !hasExt.MatchString(rest)) || !strings.Contains(line, "/") && hasExt.MatchString(w) {
			add(strings.TrimPrefix(w, "./"))
		}
	}
	return r
}

// remotePaths finds server paths in copied text. Tools often print paths relative
// to their working folder; the server looks those up. A line after an unfinished
// path continues it, as in a long path that was wrapped.
func remotePaths(text string) ([]request, error) {
	nothing := errors.New(tr("서버 파일의 경로를 먼저 복사하세요 (마우스로 선택한 뒤 Ctrl+Shift+C)", "copy the path of a file on the server first"))
	isPath := func(s string) bool { return strings.Contains(s, "/") || upToExt.MatchString(s) }
	isFull := func(s string) bool {
		return strings.HasPrefix(s, "/") || strings.HasPrefix(s, "~/") || winPath.MatchString(s)
	}
	var lines []string
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r", "\n"), "\n") {
		line = strings.ReplaceAll(line, `\`, "/") // a Windows server takes both
		line = strings.TrimLeft(line, quotes+frame+"([-*@")
		line = strings.TrimRight(line, quotes+frame+".,;:)]*")
		line = lineNumber.ReplaceAllString(line, "")
		if line == "" {
			continue
		}
		if n := len(lines); n > 0 && (!isPath(line) || !upToExt.MatchString(lines[n-1]) && !(isFull(lines[n-1]) && isFull(line))) {
			lines[n-1] += line
			continue
		}
		if m := winStart.FindStringSubmatchIndex(line); m != nil && !isFull(line) && !strings.Contains(line, "://") {
			line = line[m[2]:]
		}
		if m := pathStart.FindStringSubmatchIndex(line); !isFull(line) && m != nil && !strings.Contains(line, "://") { // "Saved to: /a/b"
			line = strings.TrimRight(line[m[2]:], quotes)
		}
		if !isPath(line) || strings.Contains(line, "://") || strings.HasPrefix(line, "//") {
			return nil, nothing
		}
		lines = append(lines, strings.TrimPrefix(line, "./"))
	}
	var out []request
	for _, line := range lines {
		// Several paths on one line: "docs/a.md, docs/b.md". Never take only the first.
		var many []request
		for _, w := range strings.FieldsFunc(line, func(r rune) bool { return unicode.IsSpace(r) || r == ',' || r == ';' }) {
			r := newRequest(strings.Trim(w, quotes))
			if last := r[len(r)-1]; strings.Contains(last, "/") && hasExt.MatchString(last) {
				many = append(many, r)
			}
		}
		if len(many) < 2 {
			many = []request{newRequest(line)}
		}
		out = append(out, many...)
	}
	if len(out) == 0 {
		return nil, nothing
	}
	names := map[string]bool{}
	for _, r := range out {
		base := path.Base(r[len(r)-1])
		if base == "/" || base == "." || base == "~" || base == ".." || strings.ContainsFunc(r[0], unicode.IsControl) {
			return nil, errors.New(tr("받을 파일이나 폴더를 정확히 복사하세요", "copy the path of one file or folder"))
		}
		if names[strings.ToLower(base)] {
			return nil, errors.New(tr("이름이 같은 파일은 하나씩 받으세요", "files with the same name must be received one at a time"))
		}
		names[strings.ToLower(base)] = true
	}
	return out, nil
}

// shape describes what was copied for the log, without any of the text.
func shape(rs []request) string {
	var out []string
	for _, r := range rs {
		s := "relative"
		if strings.HasPrefix(r[0], "/") || strings.HasPrefix(r[0], "~/") || winPath.MatchString(r[0]) {
			s = "full"
		}
		if !hasExt.MatchString(r[len(r)-1]) {
			s += ",no-extension"
		}
		if len(r) > 1 {
			s += ",extra-text"
		}
		if strings.Contains(r[len(r)-1], " ") {
			s += ",spaces"
		}
		out = append(out, s)
	}
	return strings.Join(out, " ")
}

// The requests arrive on stdin, one per line with tabs between the alternatives,
// so no quoting can go wrong. Links are followed only when plain files were asked
// for. No single quotes. The sh of macOS (bash 3.2) needs balanced parentheses in
// a case inside $( ).
//
// resolve prints the file that is meant, or every candidate. Relative paths are
// looked up from the working folders of the user's own processes, such as Claude
// Code or a shell: in them, above them, and below them. Then comes the home, and
// last a working folder like /data, which can hold millions of files.
const sendScript = `set -e; set --; follow=-h; unset CDPATH
nl="
"
tab=$(printf "\t")
real() { while IFS= read -r f; do readlink -f "$f"; done | sort -u; }
below() {
names=$1; IFS=$nl; set -f; top=
for d in $2; do
sub=; for k in $top; do case "$d" in ("$k"/*) sub=1;; esac; done
if test -z "$sub"; then top="$top$nl$d"; fi
done
set -- $top; unset IFS
if test $# = 0; then return 0; fi
{ st=0; timeout 20 find "$@" \( -name node_modules -o -name .git -o -name .cache \) -prune -o -print 2>/dev/null || st=$?; if test $st = 124; then echo SSHDROP-SLOW >&2; fi; } | LC_ALL=C grep -F -- "$names" || :
}
resolve() {
IFS=$tab; set -f; set -- $1; unset IFS; set +f
for a in "$@"; do
case "$a" in ("~/"*) a="$HOME/${a#??}";; esac
case "$a" in (/*) if test -e "$a"; then echo "$a"; return 0; fi;; esac
done
dirs=$({ ls -l /proc/[0-9]*/cwd 2>/dev/null | sed -n "s/.* -> //p"; echo "$HOME"; } | sort -u | grep -vx / || :)
for a in "$@"; do
case "$a" in (/*|"~/"*) continue;; esac
hits=$(echo "$dirs" | while IFS= read -r d; do if test -e "$d/$a"; then echo "$d/$a"; fi; done | real)
if test -n "$hits"; then echo "$hits"; return 0; fi
done
for a in "$@"; do
case "$a" in (/*|"~/"*) continue;; esac
hits=$(echo "$dirs" | while IFS= read -r d; do while test -n "$d"; do d=${d%/*}; if test -n "$d" && test -e "$d/$a"; then echo "$d/$a"; fi; done; done | real)
if test -n "$hits"; then echo "$hits"; return 0; fi
done
names=$(for a in "$@"; do case "$a" in (/*|"~/"*) ;; (*) echo "/$a";; esac; done)
if test -z "$names"; then return 0; fi
other=$(echo "$dirs" | while IFS= read -r d; do case "$HOME/" in ("$d"/*) ;; (*) echo "$d";; esac; done)
work=$(echo "$other" | grep "^/.*/" || :)
for where in "$work" "$HOME" "$other"; do
list=$(below "$names" "$where")
for a in "$@"; do
hits=$(echo "$list" | while IFS= read -r f; do case "$f" in (*/"$a") echo "$f";; esac; done | real)
if test -n "$hits"; then echo "$hits"; return 0; fi
done
done
}
while IFS= read -r line; do
found=$(resolve "$line"); p=${line%%"$tab"*}
case "$found" in "") echo "SSHDROP-MISSING $p" >&2; exit 3;; *"$nl"*) echo "SSHDROP-MANY $(echo "$found" | head -n 3 | tr "\n" " ")" >&2; exit 3;; esac
p=$found
if ! test -r "$p"; then echo "SSHDROP-DENIED $p" >&2; exit 3; fi
if test -d "$p"; then follow=; fi
set -- "$@" -C "$(cd "$(dirname "$p")" && pwd)" "./$(basename "$p")"
done
echo SSHDROP-BEGIN; exec tar -cf - $follow "$@"`

// receive copies files from the server into the download folder and returns
// what arrived. Nothing appears there until everything is complete.
func (s *server) receive(ctx context.Context, want []request, progress func(int64)) (saved []string, skipped int, err error) {
	root, err := downloadDir()
	if err == nil {
		root = filepath.Join(root, "sshdrop")
		err = os.MkdirAll(root, 0o700)
	}
	if err != nil {
		return nil, 0, fmt.Errorf("%s: %w", tr("저장할 폴더를 만들 수 없습니다", "cannot create the download folder"), err)
	}
	part, err := os.MkdirTemp(root, ".part-")
	if err != nil {
		return nil, 0, err
	}
	defer os.RemoveAll(part)

	line := posix(sendScript)
	if s.windows {
		line = powershell(winSend)
	}
	cmd := s.command(ctx, line)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	var in strings.Builder
	for _, r := range want {
		in.WriteString(strings.Join(r, "\t") + "\n")
	}
	cmd.Stdin = strings.NewReader(in.String())
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, 0, err
	}
	if err := cmd.Start(); err != nil {
		return nil, 0, err
	}
	skipped, readErr := unpack(bufio.NewReaderSize(out, 256*1024), part, progress)
	if readErr != nil && ctx.Err() == nil {
		cmd.Process.Kill() // a full disk here must not leave ssh waiting; harmless if it has ended
	}
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return nil, 0, errors.New(tr("취소했습니다", "cancelled"))
	}
	for _, l := range strings.Split(stderr.String(), "\n") {
		// An unfinished search may have missed another file of that name.
		if strings.TrimSpace(l) == "SSHDROP-SLOW" {
			return nil, 0, errors.New(tr("찾는 데 너무 오래 걸립니다. 전체 경로를 복사하세요", "searching took too long; copy the full path"))
		}
		if p, ok := strings.CutPrefix(l, "SSHDROP-MISSING "); ok && s.windows && !strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "~/") && !winPath.MatchString(p) {
			return nil, 0, &fileError{tr("Windows 서버에서는 C:\\로 시작하는 전체 경로를 복사하세요", "on a Windows server, copy the full path, starting with C:\\"), strings.TrimSpace(p)}
		} else if ok {
			return nil, 0, &fileError{tr("서버에 없는 파일입니다", "not found on the server"), strings.TrimSpace(p)}
		}
		if p, ok := strings.CutPrefix(l, "SSHDROP-MANY "); ok {
			return nil, 0, &fileError{tr("같은 경로의 파일이 여러 곳에 있습니다. 전체 경로를 복사하세요", "found in several places; copy the full path"), strings.TrimSpace(p)}
		}
		if p, ok := strings.CutPrefix(l, "SSHDROP-DENIED "); ok {
			return nil, 0, &fileError{tr("서버에서 읽을 권한이 없습니다", "no permission to read"), strings.TrimSpace(p)}
		}
	}
	var pe *os.PathError
	if errors.As(readErr, &pe) { // our side: disk full, name not allowed
		return nil, 0, fmt.Errorf("%s: %w", tr("내 PC에 저장하지 못했습니다", "cannot save on this PC"), pe.Err)
	}
	if waitErr != nil || readErr != nil {
		return nil, 0, explain(stderr.String(), errors.Join(waitErr, readErr))
	}
	items, err := os.ReadDir(part)
	if err != nil {
		return nil, 0, err
	}
	for _, it := range items {
		name := unusedName(root, it.Name())
		if err := os.Rename(filepath.Join(part, it.Name()), filepath.Join(root, name)); err != nil {
			return saved, skipped, err
		}
		saved = append(saved, name)
	}
	if len(saved) == 0 {
		return nil, 0, errors.New(tr("받은 파일이 없습니다", "nothing was received"))
	}
	return saved, skipped, nil
}

// unusedName never lets a download replace an existing file.
func unusedName(dir, name string) string {
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	if base == "" {
		base, ext = name, ""
	}
	for i := 2; ; i++ {
		if _, err := os.Lstat(filepath.Join(dir, name)); os.IsNotExist(err) {
			return name
		}
		name = fmt.Sprintf("%s (%d)%s", base, i, ext)
	}
}

// unpack writes a tar stream below dir. The server is not trusted: names cannot
// lead out of dir, and links and devices are left out.
func unpack(r *bufio.Reader, dir string, progress func(int64)) (skipped int, err error) {
	for n := 0; ; { // skip what login scripts print
		line, err := r.ReadSlice('\n')
		if err != nil {
			return 0, errors.New("no data from the server")
		}
		if strings.TrimRight(string(line), "\r\n") == "SSHDROP-BEGIN" {
			break
		}
		if n += len(line); n > 64*1024 {
			return 0, errors.New("unexpected data from the server")
		}
	}
	tr := tar.NewReader(r)
	var total int64
	last := time.Now()
	for {
		h, err := tr.Next()
		if err == io.EOF {
			_, err = io.Copy(io.Discard, r) // padding, so that tar does not fail on a closed pipe
			return skipped, err
		}
		if err != nil {
			return skipped, err
		}
		name := localName(h.Name)
		if name == "" {
			continue
		}
		dst := filepath.Join(dir, name)
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(dst, 0o755); err != nil {
				return skipped, err
			}
			continue
		case tar.TypeReg:
		default:
			skipped++
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return skipped, err
		}
		mode := os.FileMode(0o644)
		if h.Mode&0o100 != 0 {
			mode = 0o755
		}
		f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
		if os.IsExist(err) { // two names that this system cannot tell apart
			skipped++
			continue
		}
		if err != nil {
			return skipped, err
		}
		_, err = io.Copy(f, io.TeeReader(tr, counter(func(n int) {
			total += int64(n)
			if time.Since(last) > 300*time.Millisecond {
				last = time.Now()
				progress(total)
			}
		})))
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return skipped, err
		}
		os.Chtimes(dst, h.ModTime, h.ModTime)
	}
}

type counter func(int)

func (c counter) Write(b []byte) (int, error) { c(len(b)); return len(b), nil }

var reserved = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[0-9¹²³]|lpt[0-9¹²³])(\..*)?$`)

// localName turns a name from the server into a relative path that is valid here.
func localName(name string) string {
	var parts []string
	for _, p := range strings.Split(path.Clean("/"+name), "/") {
		p = strings.Map(func(r rune) rune {
			if unicode.IsControl(r) || r == '\\' || onWindows && strings.ContainsRune(`<>:"|?*`, r) {
				return '_'
			}
			return r
		}, p)
		if onWindows {
			if t := strings.TrimRight(p, ". "); t != p {
				p = t + "_"
			}
			if reserved.MatchString(p) {
				p = "_" + p
			}
		}
		if p != "" {
			parts = append(parts, p)
		}
	}
	rel := filepath.Join(parts...)
	if rel == "" || !filepath.IsLocal(rel) {
		return ""
	}
	return rel
}

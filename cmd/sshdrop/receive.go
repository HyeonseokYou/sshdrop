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

// remotePaths finds server paths in copied text: one per line, with the quotes
// and punctuation that come along when text is selected on a screen. A line
// that does not start a new path continues the one before, as in a long path
// that was wrapped.
func remotePaths(text string) ([]string, error) {
	var out []string
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if m := pathStart.FindStringSubmatchIndex(line); m != nil && (len(out) == 0 || strings.Trim(line[:m[2]], " \t\"'`([-*•●⎿") == "") {
			out = append(out, line[m[2]:])
		} else if len(out) > 0 {
			out[len(out)-1] += line
		} else {
			return nil, errors.New(tr("서버 파일의 전체 경로(/로 시작)를 복사한 뒤 누르세요", "copy the full path of a file on the server (starting with /) first"))
		}
	}
	if len(out) == 0 {
		return nil, errors.New(tr("서버 파일의 전체 경로(/로 시작)를 복사한 뒤 누르세요", "copy the full path of a file on the server (starting with /) first"))
	}
	names := map[string]bool{}
	for i, p := range out {
		p = strings.TrimRight(p, " \t\"'`.,;:)]")
		p = regexp.MustCompile(`(:\d+){1,2}$`).ReplaceAllString(p, "") // file.go:12
		base := path.Base(p)
		if base == "/" || base == "." || base == "~" || base == ".." || strings.ContainsFunc(p, unicode.IsControl) {
			return nil, errors.New(tr("받을 파일이나 폴더를 정확히 복사하세요", "copy the path of one file or folder"))
		}
		if names[strings.ToLower(base)] {
			return nil, errors.New(tr("이름이 같은 파일은 하나씩 받으세요", "files with the same name must be received one at a time"))
		}
		names[strings.ToLower(base)] = true
		out[i] = p
	}
	return out, nil
}

// The paths arrive on stdin, so no quoting can go wrong. Links are followed only
// when plain files were asked for. No single quotes.
const sendScript = `set -e; set --; follow=-h; unset CDPATH
while IFS= read -r p; do
case "$p" in "~/"*) p="$HOME/${p#??}";; esac
if ! test -e "$p"; then echo "SSHDROP-MISSING $p" >&2; exit 3; fi
if ! test -r "$p"; then echo "SSHDROP-DENIED $p" >&2; exit 3; fi
if test -d "$p"; then follow=; fi
set -- "$@" -C "$(cd "$(dirname "$p")" && pwd)" "./$(basename "$p")"
done
echo SSHDROP-BEGIN; exec tar -cf - $follow "$@"`

// receive copies files from the server into the download folder and returns
// what arrived. Nothing appears there until everything is complete.
func receive(ctx context.Context, ssh string, shared, args, paths []string, progress func(int64)) (saved []string, skipped int, err error) {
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

	cmd := remoteCommand(ctx, ssh, shared, args, sendScript)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.Stdin = strings.NewReader(strings.Join(paths, "\n") + "\n")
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
		if p, ok := strings.CutPrefix(l, "SSHDROP-MISSING "); ok {
			return nil, 0, &fileError{tr("서버에 없는 파일입니다", "not found on the server"), strings.TrimSpace(p)}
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

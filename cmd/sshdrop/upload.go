package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"golang.design/x/clipboard"
	"golang.org/x/text/unicode/norm"
)

// batch is one transfer: files, and folders with everything in them.
type batch struct {
	roots   []string // what the user picked, as named on the server
	files   []source
	skipped int // links to folders, sockets and the like inside a folder
}

type source struct {
	name string // path on the server, below the transfer folder
	size int64
	mode int64
	dir  bool
	open func() (io.ReadCloser, error)
}

const maxFiles = 10000 // someone dropped a whole drive

func readClipboard(ctx context.Context) (*batch, error) {
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	paths, err := clipboardFiles(cctx)
	if err != nil {
		return nil, err
	}
	if len(paths) > 0 {
		return collect(ctx, paths)
	}
	img, err := clipboard.Read(cctx, clipboard.FmtImage)
	if errors.Is(err, clipboard.ErrNoData) || err == nil && len(img) == 0 {
		return nil, errors.New(tr("클립보드에 파일이나 이미지가 없습니다", "no files or image on the clipboard"))
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", tr("이미지를 읽지 못했습니다", "cannot read the image"), err)
	}
	return &batch{roots: []string{"001.png"}, files: []source{{name: "001.png", size: int64(len(img)), mode: 0o600,
		open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(img)), nil }}}}, nil
}

// collect lists files and the contents of folders. Names inside a folder are
// kept as they are, because the files may refer to each other.
func collect(ctx context.Context, paths []string) (*batch, error) {
	b := &batch{}
	add := func(p, name string, st os.FileInfo) error {
		if len(b.files) >= maxFiles {
			return fmt.Errorf(tr("파일이 %d개를 넘습니다. ZIP으로 묶어서 보내세요", "more than %d files; send a ZIP instead"), maxFiles)
		}
		if strings.ContainsFunc(name, unicode.IsControl) || strings.Contains(name, `\`) {
			return &fileError{tr("이름에 쓸 수 없는 문자가 있습니다", "unsupported character in name"), filepath.Base(p)}
		}
		mode := int64(0o600)
		if st.IsDir() || !onWindows && st.Mode()&0o100 != 0 {
			mode = 0o700
		}
		src := source{name: name, mode: mode, dir: st.IsDir(), open: func() (io.ReadCloser, error) { return os.Open(p) }}
		if !src.dir {
			src.size = st.Size()
		}
		b.files = append(b.files, src)
		return nil
	}
	for i, p := range paths {
		unreadable := &fileError{tr("파일을 읽을 수 없습니다", "cannot read"), filepath.Base(p)}
		st, err := os.Stat(p)
		if err != nil {
			return nil, unreadable
		}
		root := fmt.Sprintf("%03d-%s", i+1, safeName(filepath.Base(p)))
		b.roots = append(b.roots, root)
		if st.Mode().IsRegular() {
			if err := add(p, root, st); err != nil {
				return nil, err
			}
			continue
		}
		if !st.IsDir() {
			return nil, unreadable
		}
		if l, err := os.Lstat(p); err == nil && l.Mode()&os.ModeSymlink != 0 {
			if p, err = filepath.EvalSymlinks(p); err != nil {
				return nil, unreadable
			}
		}
		err = filepath.WalkDir(p, func(f string, d os.DirEntry, err error) error {
			if err == nil {
				err = ctx.Err()
			}
			if err != nil {
				return err
			}
			st, err := os.Stat(f) // follows links to files
			if err != nil || !st.Mode().IsRegular() && !d.IsDir() {
				b.skipped++
				return nil
			}
			rel, err := filepath.Rel(p, f)
			if err != nil {
				return err
			}
			return add(f, path.Join(root, norm.NFC.String(filepath.ToSlash(rel))), st)
		})
		var pe *os.PathError
		if errors.As(err, &pe) {
			return nil, &fileError{unreadable.msg, filepath.Base(pe.Path)}
		}
		if err != nil {
			return nil, err
		}
	}
	return b, nil
}

func (b *batch) count() (n int) {
	for _, f := range b.files {
		if !f.dir {
			n++
		}
	}
	return
}

func (b *batch) size() (n int64) {
	for _, f := range b.files {
		n += f.size
	}
	return
}

// safeName keeps letters of any language and digits, so the path needs no
// quoting in a prompt or a shell. It also joins decomposed Hangul from macOS
// (NFD) into whole syllables.
func safeName(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) || strings.ContainsRune("._-", r) {
			return r
		}
		return '_'
	}, norm.NFC.String(s))
	ext := path.Ext(s)
	if len(ext) > 20 {
		ext = ""
	}
	base := strings.TrimSuffix(s, ext)
	for len(base)+len(ext) > 150 { // file systems allow 255 bytes
		r := []rune(base)
		base = string(r[:len(r)-1])
	}
	return base + ext
}

// splitArgs reads ssh arguments and returns the options the transfer
// connection needs, and the destination. Forwardings and tty flags are dropped.
func splitArgs(args []string) (opts []string, dest string) {
	const withValue = "BbcDEeFIiJLlmOoPpQRSWw"
	const drop = "DEeLOQRWw" + "tTNfnMGgvVsy"
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			if dest == "" && i+1 < len(args) {
				dest = args[i+1]
			}
			break
		}
		if len(a) < 2 || a[0] != '-' {
			if dest != "" {
				break // the remote command starts here
			}
			dest = a
			continue
		}
		for k := 1; k < len(a); k++ {
			keep := strings.IndexByte(drop, a[k]) < 0
			if strings.IndexByte(withValue, a[k]) < 0 {
				if keep {
					opts = append(opts, "-"+a[k:k+1])
				}
				continue
			}
			val := a[k+1:]
			if val == "" && i+1 < len(args) {
				i++
				val = args[i]
			}
			if keep {
				opts = append(opts, "-"+a[k:k+1], val)
			}
			break
		}
	}
	return
}

// The server unpacks into a hidden folder, verifies every checksum, and only
// then renames it. A cut connection leaves nothing behind. No single quotes.
// Folders are deleted after 7 days, or after N if the name ends in -kN, so that
// PCs with other settings do not delete them early.
const script = `umask 077; set -e; b="${HOME:?}/.sshdrop/inbox"; mkdir -p "$b"
find "$b" -mindepth 1 -maxdepth 1 -type d \( -name "r-*" ! -name "r-*-k*" -o -name ".tmp-*" \) -mtime +6 -exec rm -rf {} + || :
for f in "$b"/r-*-k*; do n=${f##*-k}; case "$n" in ""|0|*[!0-9]*) continue;; esac
find "$f" -maxdepth 0 -type d -mtime +$((n - 1)) -exec rm -rf {} + 2>/dev/null || :; done
free=$(df -Pk "$b" 2>/dev/null | tail -n 1 | { read -r a b c d e; echo "$d"; })
case "$free" in ""|*[!0-9]*) ;; *) if test "$free" -lt NEED; then echo "SSHDROP-FULL $free" >&2; exit 4; fi;; esac
t=$(mktemp -d "$b/.tmp-XXXXXX"); trap "rm -rf \"$t\"" EXIT; trap "exit 1" HUP INT TERM
cd "$t"; tar -xf -
test -f SHA256SUMS
if ! test -s SHA256SUMS; then :; elif command -v sha256sum >/dev/null; then sha256sum -c --quiet SHA256SUMS >&2; else shasum -a 256 -c SHA256SUMS >&2; fi
rm -f SHA256SUMS; cd "$b"
mv "$t" "$b/ID"; trap - EXIT; echo "SSHDROP-OK $b/ID"`

// remoteCommand prepares a separate, non-interactive ssh connection that runs a
// shell script on the server of this session. The script has no single quotes.
func remoteCommand(ctx context.Context, ssh string, shared, args []string, script string) *exec.Cmd {
	opts, dest := splitArgs(args)
	argv := append(shared[:len(shared):len(shared)], "-T", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10", "-o", "ServerAliveInterval=15",
		"-o", "ClearAllForwardings=yes", "-o", "RemoteCommand=none", "-o", "PermitLocalCommand=no")
	argv = append(append(argv, opts...), dest, "exec sh -c '"+script+"'")
	cmd := exec.CommandContext(ctx, ssh, argv...)
	cmd.WaitDelay = 3 * time.Second
	detach(cmd)
	return cmd
}

// upload streams a batch over a separate, non-interactive ssh connection and
// returns the absolute paths on the server. shared holds extra ssh options that
// reuse the connection of the terminal session, where that is possible.
func upload(ctx context.Context, ssh string, shared, args []string, b *batch, keepDays int, progress func(pct int)) ([]string, error) {
	var rnd [4]byte
	rand.Read(rnd[:])
	id := fmt.Sprintf("r-%s-%x", time.Now().Format("20060102-150405"), rnd)
	if keepDays != defaults.keepDays {
		id += fmt.Sprintf("-k%d", keepDays)
	}
	need := b.size()/1024 + int64(len(b.files))*4 // blocks are rounded up
	cmd := remoteCommand(ctx, ssh, shared, args, strings.NewReplacer("ID", id, "NEED", fmt.Sprint(need)).Replace(script))
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	w := bufio.NewWriterSize(in, 256*1024)
	sendErr := send(w, b, progress)
	if sendErr == nil {
		sendErr = w.Flush()
	}
	in.Close()
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return nil, errors.New(tr("취소했습니다", "cancelled"))
	}
	var local *fileError
	if errors.As(sendErr, &local) {
		return nil, local
	}
	if _, l, ok := strings.Cut(stderr.String(), "SSHDROP-FULL "); ok {
		var free int64
		fmt.Sscan(l, &free)
		return nil, fmt.Errorf(tr("서버 공간이 부족합니다. 필요 %s, 남은 공간 %s", "not enough space on the server: %s needed, %s free"), sizeText(b.size()), sizeText(free*1024))
	}
	if waitErr != nil || sendErr != nil {
		return nil, explain(stderr.String(), errors.Join(waitErr, sendErr))
	}
	for _, line := range strings.Split(stdout.String(), "\n") {
		dir, ok := strings.CutPrefix(strings.TrimRight(line, "\r"), "SSHDROP-OK ")
		if !ok || !strings.HasPrefix(dir, "/") || strings.ContainsFunc(dir, unicode.IsControl) {
			continue
		}
		var out []string
		for _, name := range b.roots {
			out = append(out, dir+"/"+name)
		}
		return out, nil
	}
	return nil, errors.New(tr("서버가 완료를 확인해 주지 않았습니다", "the server did not confirm the transfer"))
}

// fileError and serverError carry text that may name a file. The user sees it;
// the log must not, so it goes through logText.
type fileError struct{ msg, name string }

func (e *fileError) Error() string { return e.msg + ": " + e.name }

type serverError struct{ msg string }

func (e *serverError) Error() string { return e.msg }

func logText(err error) string {
	var f *fileError
	var s *serverError
	switch {
	case errors.As(err, &f):
		return f.msg
	case errors.As(err, &s):
		return "unexpected message from the server"
	}
	return err.Error()
}

func sizeText(n int64) string {
	units := []string{"B", "KB", "MB", "GB", "TB"}
	v, u := float64(n), 0
	for v >= 999.5 && u < len(units)-1 {
		v /= 1024
		u++
	}
	if u == 0 || v >= 99.95 {
		return fmt.Sprintf("%.0f%s", v, units[u])
	}
	return fmt.Sprintf("%.1f%s", v, units[u])
}

func send(w io.Writer, b *batch, progress func(int)) error {
	total, done := b.size(), int64(0)
	tw := tar.NewWriter(w)
	var sums strings.Builder
	last := -1
	for _, f := range b.files {
		hdr := &tar.Header{Name: f.name, Size: f.size, Mode: f.mode, ModTime: time.Now()}
		if f.dir {
			hdr.Name, hdr.Typeflag = f.name+"/", tar.TypeDir
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if f.dir {
			continue
		}
		r, err := f.open()
		if err != nil {
			return &fileError{tr("파일을 열 수 없습니다", "cannot open"), f.name}
		}
		h := sha256.New()
		buf := make([]byte, 256*1024)
		for left := f.size; left > 0; {
			n, err := r.Read(buf[:min(int64(len(buf)), left)])
			if n > 0 {
				h.Write(buf[:n])
				if _, werr := tw.Write(buf[:n]); werr != nil {
					r.Close()
					return werr
				}
				left -= int64(n)
				done += int64(n)
				if pct := int(done * 100 / total); pct != last {
					last = pct
					progress(pct)
				}
			}
			if err != nil && left > 0 {
				r.Close()
				return &fileError{tr("전송 중에 파일이 바뀌었습니다", "file changed during the transfer"), f.name}
			}
		}
		r.Close()
		fmt.Fprintf(&sums, "%x  %s\n", h.Sum(nil), f.name)
	}
	if err := tw.WriteHeader(&tar.Header{Name: "SHA256SUMS", Size: int64(sums.Len()), Mode: 0o600}); err != nil {
		return err
	}
	if _, err := io.WriteString(tw, sums.String()); err != nil {
		return err
	}
	return tw.Close()
}

func explain(stderr string, err error) error {
	switch {
	case strings.Contains(stderr, "Permission denied ("):
		return errors.New(tr("SSH 키를 등록하세요: sshdrop setup 계정@주소", "no SSH key on this server; run: sshdrop setup user@host"))
	case strings.Contains(stderr, "Host key verification failed"):
		return errors.New(tr("서버 지문을 확인할 수 없습니다", "the server's host key could not be verified"))
	case strings.Contains(stderr, "No space left"):
		return errors.New(tr("서버 디스크가 가득 찼습니다", "the server's disk is full"))
	}
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	if l := strings.TrimSpace(lines[len(lines)-1]); l != "" {
		return &serverError{l}
	}
	return err
}

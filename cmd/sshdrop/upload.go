package main

import (
	"archive/tar"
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

type source struct {
	name string // safe name used on the server
	size int64
	open func() (io.ReadCloser, error)
}

// readClipboard is a variable so the end-to-end test can replace it.
var readClipboard = func() ([]source, error) {
	if err := clipboard.Init(); err != nil {
		return nil, fmt.Errorf("클립보드를 열 수 없습니다: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	raw, err := clipboard.Read(ctx, clipboard.FmtFiles)
	if err != nil && !errors.Is(err, clipboard.ErrNoData) {
		return nil, fmt.Errorf("클립보드를 읽지 못했습니다: %w", err)
	}
	listed := 0
	for _, line := range strings.Split(string(raw), "\n") {
		if line = strings.TrimSpace(line); line != "" && line[0] != '#' {
			listed++
		}
	}
	if listed > 0 {
		paths, err := clipboard.ReadFiles(ctx)
		if err != nil {
			return nil, fmt.Errorf("클립보드를 읽지 못했습니다: %w", err)
		}
		// ReadFiles silently skips network paths. Never send only some of them.
		if len(paths) != listed {
			return nil, errors.New("네트워크 폴더의 파일은 보낼 수 없습니다. 먼저 내 PC로 복사하세요")
		}
		return fileSources(paths)
	}
	img, err := clipboard.Read(ctx, clipboard.FmtImage)
	if errors.Is(err, clipboard.ErrNoData) || err == nil && len(img) == 0 {
		return nil, errors.New("클립보드에 파일이나 이미지가 없습니다")
	}
	if err != nil {
		return nil, fmt.Errorf("이미지를 읽지 못했습니다: %w", err)
	}
	return []source{{"001.png", int64(len(img)), func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(img)), nil
	}}}, nil
}

func fileSources(paths []string) ([]source, error) {
	var out []source
	for i, p := range paths {
		st, err := os.Stat(p)
		if err != nil {
			return nil, &fileError{"파일을 읽을 수 없습니다", filepath.Base(p)}
		}
		if !st.Mode().IsRegular() {
			return nil, &fileError{"폴더는 보낼 수 없습니다", filepath.Base(p)}
		}
		out = append(out, source{fmt.Sprintf("%03d-%s", i+1, safeName(filepath.Base(p))), st.Size(),
			func() (io.ReadCloser, error) { return os.Open(p) }})
	}
	return out, nil
}

// safeName joins decomposed Hangul from macOS (NFD) into whole syllables. It keeps letters of any language and digits, so the path needs no
// quoting in a prompt or a shell.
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
const script = `umask 077; set -e; b="${HOME:?}/.sshdrop/inbox"; mkdir -p "$b"
find "$b" -mindepth 1 -maxdepth 1 -type d \( -name "r-*" -o -name ".tmp-*" \) -mtime +6 -exec rm -rf {} + || :
t=$(mktemp -d "$b/.tmp-XXXXXX"); trap "rm -rf \"$t\"" EXIT; trap "exit 1" HUP INT TERM
cd "$t"; tar -xf -
if command -v sha256sum >/dev/null; then sha256sum -c --quiet SHA256SUMS >&2; else shasum -a 256 -c SHA256SUMS >&2; fi
rm -f SHA256SUMS; cd "$b"
mv "$t" "$b/ID"; trap - EXIT; echo "SSHDROP-OK $b/ID"`

// upload streams files over a separate, non-interactive ssh connection and
// returns their absolute paths on the server.
func upload(ctx context.Context, ssh string, args []string, files []source, progress func(pct int)) ([]string, error) {
	var rnd [4]byte
	rand.Read(rnd[:])
	id := fmt.Sprintf("r-%s-%x", time.Now().Format("20060102-150405"), rnd)
	opts, dest := splitArgs(args)
	argv := []string{"-T", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10", "-o", "ServerAliveInterval=15",
		"-o", "ClearAllForwardings=yes", "-o", "RemoteCommand=none", "-o", "PermitLocalCommand=no"}
	argv = append(append(argv, opts...), dest, "exec sh -c '"+strings.ReplaceAll(script, "ID", id)+"'")
	cmd := exec.CommandContext(ctx, ssh, argv...)
	cmd.WaitDelay = 3 * time.Second
	detach(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	sendErr := send(in, files, progress)
	in.Close()
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return nil, errors.New("취소했습니다")
	}
	var local *fileError
	if errors.As(sendErr, &local) {
		return nil, local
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
		for _, f := range files {
			out = append(out, dir+"/"+f.name)
		}
		return out, nil
	}
	return nil, errors.New("서버가 완료를 확인해 주지 않았습니다")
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

func totalSize(files []source) (n int64) {
	for _, f := range files {
		n += f.size
	}
	return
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

func send(w io.Writer, files []source, progress func(int)) error {
	total, done := totalSize(files), int64(0)
	tw := tar.NewWriter(w)
	var sums strings.Builder
	last := -1
	for _, f := range files {
		if err := tw.WriteHeader(&tar.Header{Name: f.name, Size: f.size, Mode: 0o600, ModTime: time.Now()}); err != nil {
			return err
		}
		r, err := f.open()
		if err != nil {
			return &fileError{"파일을 열 수 없습니다", f.name}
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
				return &fileError{"전송 중에 파일이 바뀌었습니다", f.name}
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
		return errors.New("비밀번호 없이 접속할 수 없습니다. SSH 키를 등록하세요")
	case strings.Contains(stderr, "Host key verification failed"):
		return errors.New("서버 지문을 확인할 수 없습니다")
	case strings.Contains(stderr, "No space left"):
		return errors.New("서버 디스크가 가득 찼습니다")
	}
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	if l := strings.TrimSpace(lines[len(lines)-1]); l != "" {
		return &serverError{l}
	}
	return err
}

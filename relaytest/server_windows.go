package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// windowsShell runs a command the way OpenSSH for Windows does.
func windowsShell(h *host, line string) *exec.Cmd {
	var cmd *exec.Cmd
	if h.windows == "cmd" {
		cmd = exec.Command("cmd.exe")
		cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd.exe /c "` + line + `"`}
	} else {
		cmd = exec.Command("powershell.exe")
		cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `powershell.exe -c "` + strings.ReplaceAll(line, `"`, `\"`) + `"`}
	}
	cmd.Env = append(os.Environ(), "USERPROFILE="+h.home, "ProgramData="+filepath.Join(h.home, "ProgramData"))
	return cmd
}

func windowsServerTests(root, sshdrop, pdf, big, empty string, check func(string, bool, any)) {
	for _, shell := range []string{"cmd", "powershell"} {
		name := "Windows server with " + shell + ": "
		h := newHost(root, "win "+shell) // a home with a space
		h.windows = shell
		dir := filepath.Join(root, "win-src-"+shell)
		os.MkdirAll(filepath.Join(dir, "빈 폴더"), 0o700)
		os.WriteFile(filepath.Join(dir, "[id] 메모.txt"), []byte("내용"), 0o600)
		dl := filepath.Join(root, "win-dl-"+shell)
		os.MkdirAll(dl, 0o700)
		inbox := filepath.Join(h.home, ".sshdrop", "inbox")
		for n, days := range map[string]int{"r-old": 9, "r-a-k30": 20, "r-b-k3": 5, "mine": 90} {
			os.MkdirAll(filepath.Join(inbox, n, "x"), 0o700)
			at := time.Now().Add(-time.Duration(days)*24*time.Hour - time.Hour)
			os.Chtimes(filepath.Join(inbox, n), at, at)
		}
		// what the server's Claude Code prints
		os.WriteFile(filepath.Join(h.home, "보고서 최종.pdf"), mustRead(big), 0o600)
		clip := "저장: " + h.home + `\보고서 최종.pdf에 저장했습니다`
		p := open(h, sshdrop, []string{pdf, big, empty, dir}, "SSHDROP_TEST_TEXT="+clip, "SSHDROP_TEST_DOWNLOADS="+dl)
		t0 := time.Now()
		p.p.Write([]byte(hotV))
		root4 := "004-win-src-" + shell
		got := p.wait(p.typed, root4) || p.wait(p.typed, root4)
		took := time.Since(t0).Seconds()
		d := h.list("r-2")
		ok := got && len(d) == 1 && sum(filepath.Join(d[0], "001-보고서_최종__1_.pdf")) == sum(pdf) && sum(filepath.Join(d[0], "002-영상.mp4")) == sum(big) &&
			sum(filepath.Join(d[0], "003-empty.txt")) == sum(empty) && sum(filepath.Join(d[0], root4, "[id] 메모.txt")) == sum(filepath.Join(dir, "[id] 메모.txt"))
		if ok {
			st, err := os.Stat(filepath.Join(d[0], root4, "빈 폴더"))
			ok = err == nil && st.IsDir() && strings.HasPrefix(p.typed(), `"`+d[0]+`\001-`)
		}
		check(fmt.Sprintf("%sfiles and a folder arrive (%.1fs)", name, took), ok, fmt.Sprintf("%q %v %s", p.typed(), d, tail(p.screen())))
		var left []string
		for _, f := range h.list("") {
			if n := filepath.Base(f); !strings.HasPrefix(n, "r-2") {
				left = append(left, n)
			}
		}
		check(name+"old uploads deleted in time", strings.Join(left, " ") == "mine r-a-k30", left)
		p.p.Write([]byte(hotD))
		saved := p.wait(p.screen, "저장: 보고서 최종.pdf")
		check(name+"receive a file", saved && sum(filepath.Join(dl, "sshdrop", "보고서 최종.pdf")) == sum(big), tail(p.screen()))
		p.close()

		for _, c := range []struct{ what, clip, want string }{
			{"missing file is named", `C:\no such\a.txt`, "서버에 없는 파일입니다: C:/no such/a.txt"},
			{"short path is explained", `docs\a.md`, "C:\\로 시작하는 전체 경로"},
			{"folder", strings.ReplaceAll(inbox, `\`, "/") + "/r-a-k30", "저장: r-a-k30"},
		} {
			q := open(h, sshdrop, nil, "SSHDROP_TEST_TEXT="+c.clip, "SSHDROP_TEST_DOWNLOADS="+dl)
			q.p.Write([]byte(hotD))
			check(name+c.what, q.wait(q.screen, c.want), tail(q.screen()))
			q.close()
		}

		h.cutAt = 5_000_000
		q := open(h, sshdrop, []string{big})
		q.p.Write([]byte(hotV))
		failed := q.wait(q.screen, "전송 안 됨")
		time.Sleep(2 * time.Second)
		check(name+"connection lost, no path and no result", failed && q.typed() == "" && len(h.list("r-2")) == 1, fmt.Sprintf("%q %v", q.typed(), h.list("")))
		q.close()
	}
}

func mustRead(p string) []byte {
	b, err := os.ReadFile(p)
	if err != nil {
		panic(err)
	}
	return b
}

func tail(s string) string {
	if len(s) > 300 {
		s = s[len(s)-300:]
	}
	return fmt.Sprintf("%q", s)
}

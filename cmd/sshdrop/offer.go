package main

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Transfers from Windows need a key on the server, and that is easy to forget. So
// sshdrop asks before it connects, once per server, and remembers the answer.

type keyState int

const (
	keyUnknown keyState = iota // cannot tell: no connection, or no key login there
	keyWorks
	keyMissing
	hostUnknown // never connected before
)

func checkKey(ssh string, args []string) keyState {
	opts, dest := splitArgs(args)
	a := append([]string{"-T", "-o", "BatchMode=yes", "-o", "ConnectTimeout=5", "-o", "ClearAllForwardings=yes", "-o", "RemoteCommand=none", "-o", "ControlPath=none"}, opts...)
	cmd := exec.Command(ssh, append(a, dest, "echo SSHDROP-OK")...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, _ := cmd.Output()
	if strings.Contains(string(out), "SSHDROP-OK") {
		return keyWorks
	}
	_, methods, denied := strings.Cut(stderr.String(), "Permission denied (")
	switch {
	case denied && strings.Contains(methods, "publickey"):
		return keyMissing
	case strings.Contains(stderr.String(), "Host key verification failed") && !strings.Contains(stderr.String(), "IDENTIFICATION HAS CHANGED"):
		return hostUnknown
	}
	return keyUnknown
}

// serverID names a server the same way whatever alias or option was typed.
func serverID(ssh string, args []string) string {
	opts, dest := splitArgs(args)
	out, err := exec.Command(ssh, append(append([]string{"-G"}, opts...), dest)...).Output()
	if err != nil {
		return ""
	}
	v := map[string]string{}
	for _, l := range strings.Split(string(out), "\n") {
		if k, x, ok := strings.Cut(strings.TrimSpace(l), " "); ok && v[k] == "" {
			v[k] = x
		}
	}
	return v["user"] + "@" + v["hostname"] + ":" + v["port"]
}

func serversFile() string {
	p, err := configPath()
	if err != nil || p == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(p), "servers")
}

// known returns what was remembered about a server: "key", "no" or nothing.
func known(id string) string {
	b, _ := os.ReadFile(serversFile())
	state := ""
	for _, l := range strings.Split(string(b), "\n") {
		if s, x, ok := strings.Cut(strings.TrimSpace(l), " "); ok && x == id {
			state = s // the last line counts
		}
	}
	return state
}

func remember(id, state string) {
	p := serversFile()
	if p == "" || id == "" || known(id) == state {
		return
	}
	os.MkdirAll(filepath.Dir(p), 0o700)
	if f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		fmt.Fprintf(f, "%s %s\n", state, id)
		f.Close()
	}
}

// offerSetup runs before the terminal session. Whatever goes wrong here, the
// connection is still made as ssh would.
var offerSetup = func(ssh string, args []string) {
	if _, dest := splitArgs(args); dest == "" || !loadConfig().offerSetup {
		return
	}
	id := serverID(ssh, args)
	if id == "" || known(id) != "" {
		return
	}
	state := checkKey(ssh, args)
	if state == hostUnknown {
		// Let ssh show the fingerprint and ask, without logging in.
		opts, dest := splitArgs(args)
		c := exec.Command(ssh, append(append([]string{"-T", "-o", "PreferredAuthentications=none", "-o", "ClearAllForwardings=yes", "-o", "RemoteCommand=none"}, opts...), dest, "exit")...)
		c.Stdin = os.Stdin
		c.Run()
		state = checkKey(ssh, args)
	}
	switch state {
	case keyWorks:
		remember(id, "key")
	case keyMissing:
		fmt.Print(tr("이 서버에는 SSH 키가 없어서 파일을 보내거나 받을 수 없습니다.\n지금 등록할까요? 비밀번호를 한 번만 입력하면 됩니다. [Y/n] ",
			"This server does not have your SSH key, so files cannot be sent or received.\nAdd it now? You enter your password once. [Y/n] "))
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(line)); err != nil || a != "" && a != "y" && a != "yes" && a != "ㅛ" { // y on a Korean layout
			fmt.Println()
			if err == nil {
				remember(id, "no")
				fmt.Println(tr("등록하지 않고 접속합니다. 이 서버에는 다시 묻지 않습니다. 나중에 등록하려면: sshdrop setup ", "Connecting without it. You will not be asked again. To add it later: sshdrop setup ") + strings.Join(args, " "))
			}
			return
		}
		setup(ssh, args)
		fmt.Println()
	}
}

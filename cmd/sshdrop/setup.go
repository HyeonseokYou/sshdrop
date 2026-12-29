package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// setup puts the user's public key on a server, so that transfers can log in
// without a password. ssh itself asks for the password; we never see it.
func setup(ssh string, args []string) int {
	opts, dest := splitArgs(args)
	if dest == "" {
		return fail("usage: sshdrop setup [ssh options] user@host")
	}
	if os.Getenv("SSHDROP_WAIT") != "" { // in a window of its own, which would close at once
		defer func() {
			fmt.Print(tr("\nEnter를 누르면 창이 닫힙니다.", "\nPress Enter to close this window."))
			fmt.Scanln()
		}()
	}
	tool := func(name string) string { return filepath.Join(filepath.Dir(ssh), name+filepath.Ext(ssh)) }
	run := func(stdin, name string, a ...string) error { // interactive
		c := exec.Command(name, a...)
		c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
		if stdin != "" {
			c.Stdin = strings.NewReader(stdin)
		}
		return c.Run()
	}
	works := func() bool {
		if checkKey(ssh, args) != keyWorks {
			return false
		}
		remember(serverID(ssh, args), "key")
		return true
	}
	say := func(ko, en string, a ...any) { fmt.Printf(tr(ko, en)+"\n", a...) }

	if works() {
		say("%s: 이미 등록되어 있습니다. 바로 쓸 수 있습니다.", "%s: already set up, ready to use.", dest)
		return 0
	}
	key, pub, locked := findKey(ssh, tool, opts, dest)
	if pub == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return fail(err)
		}
		key = filepath.Join(home, ".ssh", "id_ed25519")
		if _, err := os.Stat(key); err == nil {
			return fail(key, tr("에 짝이 되는 .pub 파일이 없습니다", "has no matching .pub file"))
		}
		say("SSH 키가 없어 새로 만듭니다. 암호를 정하면 더 안전하고, 그냥 Enter를 누르면 암호 없이 만듭니다.",
			"You have no SSH key yet; creating one. A passphrase is safer; press Enter for none.")
		os.MkdirAll(filepath.Dir(key), 0o700)
		if err := run("", tool("ssh-keygen"), "-t", "ed25519", "-f", key); err != nil {
			return fail("ssh-keygen:", err)
		}
		b, err := os.ReadFile(key + ".pub")
		if err != nil {
			return fail(err)
		}
		pub = strings.TrimSpace(string(b))
		locked = exec.Command(tool("ssh-keygen"), "-y", "-P", "", "-f", key).Run() != nil
	}
	say("공개키를 %s에 등록합니다. 비밀번호를 물으면 입력하세요.", "Adding your public key to %s. Enter your password if asked.", dest)
	// No single quotes. The key arrives on stdin and is added only once.
	const add = `umask 077; mkdir -p "$HOME/.ssh" && read -r k && f="$HOME/.ssh/authorized_keys" && { grep -qxF "$k" "$f" 2>/dev/null || { echo; echo "$k"; } >> "$f"; }`
	line := posix(add)
	// The server names its system before anyone logs in.
	probe := append([]string{"-v", "-T", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10", "-o", "ControlPath=none"}, opts...)
	if out, _ := exec.Command(ssh, append(probe, dest, "exit")...).CombinedOutput(); strings.Contains(string(out), "remote software version OpenSSH_for_Windows") {
		line = powershell(winAddKey)
	}
	a := append([]string{"-T", "-o", "ClearAllForwardings=yes", "-o", "RemoteCommand=none"}, opts...)
	if err := run(pub+"\n", ssh, append(a, dest, line)...); err != nil {
		return fail(tr("등록하지 못했습니다:", "could not add the key:"), err)
	}
	if locked {
		say("키에 암호가 있어 ssh-agent에 올립니다. 키 암호를 입력하세요.", "Your key has a passphrase. Enter it to load the key into ssh-agent.")
		if err := run("", tool("ssh-add"), key); err != nil {
			say("ssh-agent가 꺼져 있는 것 같습니다. 켠 뒤에 실행하세요: ssh-add \"%s\"", "ssh-agent does not seem to be running. Start it, then run: ssh-add \"%s\"", key)
			return 1
		}
	}
	if !works() {
		return fail(tr("키를 등록했지만 비밀번호 없이 접속되지 않습니다. 서버가 키 로그인을 막고 있을 수 있습니다.", "the key was added, but logging in without a password still fails; the server may not allow keys"))
	}
	say("완료했습니다. 이제 파일을 보내고 받을 수 있습니다: sshdrop %s", "Done. You can send and receive files: sshdrop %s", strings.Join(args, " "))
	return 0
}

// findKey picks the public key to register: one that works without a prompt if
// there is one, else the first that exists (locked: it needs ssh-add).
func findKey(ssh string, tool func(string) string, opts []string, dest string) (key, pub string, locked bool) {
	agent, _ := exec.Command(tool("ssh-add"), "-L").Output()
	conf, _ := exec.Command(ssh, append(append([]string{"-G"}, opts...), dest)...).Output()
	blob := func(line string) string { // the key without its comment
		if p := strings.Fields(line); len(p) >= 2 {
			return p[0] + " " + p[1]
		}
		return ""
	}
	home, _ := os.UserHomeDir()
	for _, l := range strings.Split(string(conf), "\n") {
		f, ok := strings.CutPrefix(strings.TrimSpace(l), "identityfile ")
		if !ok {
			continue
		}
		if rest, ok := strings.CutPrefix(f, "~"); ok {
			f = filepath.Join(home, rest)
		}
		b, err := os.ReadFile(f + ".pub")
		line := strings.TrimSpace(string(b))
		if err != nil || blob(line) == "" || strings.ContainsAny(line, "\r\n") {
			continue
		}
		if strings.Contains(string(agent), blob(line)) || exec.Command(tool("ssh-keygen"), "-y", "-P", "", "-f", f).Run() == nil {
			return f, line, false
		}
		if pub == "" {
			key, pub, locked = f, line, true
		}
	}
	return
}

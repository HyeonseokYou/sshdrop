package main

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"os/exec"
	"strings"
	"time"
	"unicode/utf16"
)

// server is where this window is connected to.
type server struct {
	ssh     string
	shared  []string // options that reuse the connection of the terminal session
	args    []string // ssh arguments as the user typed them
	windows bool     // found out when the first transfer fails
}

// command prepares a separate, non-interactive ssh connection.
func (s *server) command(ctx context.Context, line string) *exec.Cmd {
	opts, dest := splitArgs(s.args)
	argv := append(s.shared[:len(s.shared):len(s.shared)], "-T", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10", "-o", "ServerAliveInterval=15",
		"-o", "ClearAllForwardings=yes", "-o", "RemoteCommand=none", "-o", "PermitLocalCommand=no")
	argv = append(append(argv, opts...), dest, line)
	cmd := exec.CommandContext(ctx, s.ssh, argv...)
	cmd.WaitDelay = 3 * time.Second
	detach(cmd)
	return cmd
}

// try runs a transfer. Servers are taken for Unix first, which costs nothing
// there. If a Windows server does not understand the command, it runs again.
func (s *server) try(ctx context.Context, f func() error) error {
	err := f()
	var unknown *serverError
	if err == nil || s.windows || ctx.Err() != nil || !errors.As(err, &unknown) {
		return err
	}
	// cmd fills in the first variable, PowerShell the second, sh neither.
	out, _ := s.command(ctx, "echo SSHDROP-OS %OS% $env:OS").Output()
	if !strings.Contains(string(out), "Windows_NT") {
		return err
	}
	s.windows = true
	return f()
}

// posix wraps a script for sh. The script must not contain single quotes.
func posix(script string) string { return "exec sh -c '" + script + "'" }

// powershell wraps a script for Windows. Encoding it is the only form that both
// cmd and PowerShell pass on unchanged. cmd allows 8191 characters.
func powershell(script string) string {
	var b []byte
	for _, c := range utf16.Encode([]rune(winCommon + script)) {
		b = binary.LittleEndian.AppendUint16(b, c)
	}
	return "powershell -NoProfile -NonInteractive -InputFormat None -OutputFormat Text -EncodedCommand " + base64.StdEncoding.EncodeToString(b)
}

// W writes a line as UTF-8. T runs the tar of Windows on our own stdin and stdout;
// a PowerShell pipe would damage the data.
const winCommon = `$ErrorActionPreference='Stop';$ProgressPreference='SilentlyContinue';$u="$env:USERPROFILE"
function W($s,$e){$o=if($e){[Console]::OpenStandardError()}else{[Console]::OpenStandardOutput()};$x=[Text.Encoding]::UTF8.GetBytes($s+"` + "`n" + `");$o.Write($x,0,$x.Length);$o.Flush()}
function T($a){$p=New-Object Diagnostics.ProcessStartInfo "$env:SystemRoot\System32\tar.exe",$a;$p.UseShellExecute=$false;$q=[Diagnostics.Process]::Start($p);$q.WaitForExit();$q.ExitCode}
`

// winUpload does the same as script does on Unix.
const winUpload = `$b="$u\.sshdrop\inbox";$t="$b\.tmp-ID"
try{
[void][IO.Directory]::CreateDirectory($b)
foreach($d in (New-Object IO.DirectoryInfo $b).GetDirectories()){
if($d.Name -match '^r-.*-k(\d+)$'){$k=[int]$Matches[1]}elseif($d.Name -match '^(r-|\.tmp-)'){$k=7}else{continue}
if($k -gt 0 -and $d.LastWriteTime -lt (Get-Date).AddDays(-$k)){try{$d.Delete($true)}catch{}}}
try{$f=[int64]((New-Object IO.DriveInfo $b.Substring(0,1)).AvailableFreeSpace/1KB)}catch{$f=[int64]::MaxValue}
if($f -lt NEED){W "SSHDROP-FULL $f" 1;exit 4}
[void][IO.Directory]::CreateDirectory($t)
if((T "-xf - -C ""$t""") -ne 0){throw 'tar failed'}
$h=[Security.Cryptography.SHA256]::Create()
foreach($l in [IO.File]::ReadAllLines("$t\SHA256SUMS")){
$i=[IO.File]::OpenRead("$t\"+$l.Substring(66));try{$g=[BitConverter]::ToString($h.ComputeHash($i)).Replace('-','')}finally{$i.Close()}
if($g -ne $l.Substring(0,64)){throw 'checksum differs'}}
[IO.File]::Delete("$t\SHA256SUMS");[IO.Directory]::Move($t,"$b\ID");W "SSHDROP-OK $b\ID"
}catch{W $_.Exception.Message 1;try{[IO.Directory]::Delete($t,$true)}catch{};exit 1}`

// winSend: the working folders of other processes cannot be read on Windows, so
// relative paths are only looked up from the home folder.
const winSend = `try{
$r=New-Object IO.StreamReader ([Console]::OpenStandardInput()),([Text.Encoding]::UTF8)
$a='--format pax -cf -'
while(($l=$r.ReadLine()) -ne $null){
$c=$l.Split([char]9);$p=$null
foreach($x in $c){
if($x.StartsWith('~/')){$x=$u+$x.Substring(1)}elseif($x -notmatch '^([A-Za-z]:)?/'){$x="$u/$x"}
if(Test-Path -LiteralPath $x){$p=(Get-Item -LiteralPath $x -Force).FullName.TrimEnd('\');break}}
if(!$p){W "SSHDROP-MISSING $($c[0])" 1;exit 3}
$d=[IO.Path]::GetDirectoryName($p)
if(!$d){W "SSHDROP-DENIED $p" 1;exit 3}
$a+=" -C ""$($d.Replace('\','/'))"" ""./$([IO.Path]::GetFileName($p))"""}
W 'SSHDROP-BEGIN';exit (T $a)
}catch{W $_.Exception.Message 1;exit 1}`

// winAddKey follows the default sshd_config of Windows, where the keys of
// administrators are kept in one common file.
const winAddKey = `$k=(New-Object IO.StreamReader ([Console]::OpenStandardInput())).ReadLine().Trim()
$c="$env:ProgramData\ssh\sshd_config";$f="$u\.ssh\authorized_keys"
$g=([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
if($g -and (Test-Path $c) -and (Select-String -Quiet '^\s*Match\s+Group\s+administrators' $c)){$f="$env:ProgramData\ssh\administrators_authorized_keys";W 'Note: this server keeps one key list for all administrator accounts.'}else{$g=$false}
[void][IO.Directory]::CreateDirectory([IO.Path]::GetDirectoryName($f))
$n=!(Test-Path -LiteralPath $f);$o=if($n){''}else{[IO.File]::ReadAllText($f)}
if(($o -split '\r?\n') -cnotcontains $k){if($o -and !$o.EndsWith([string][char]10)){$k=[Environment]::NewLine+$k};[IO.File]::AppendAllText($f,$k+[Environment]::NewLine)}
if($n -and $g){& icacls.exe $f /inheritance:r /grant '*S-1-5-32-544:F' '*S-1-5-18:F'|Out-Null}
exit 0`

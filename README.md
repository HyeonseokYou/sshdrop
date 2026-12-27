# sshdrop

[한국어](README.ko.md)

Connect the way you do with `ssh`, then press `Ctrl+Alt+V` to send a screenshot or files from your clipboard to that server. When the upload finishes, the file's path on the server is typed at your prompt, ready for Claude Code, Codex or any other tool running there.

```
sshdrop -p 2222 user@host
```

| Key | Action |
|---|---|
| `Ctrl+Alt+V` | Send the files or image on the clipboard and type their path |
| `Ctrl+Alt+I` | Type the path later, if you were typing while the upload ran |
| `Ctrl+Alt+X` | Cancel the upload |

It takes the same options as `ssh` and runs your system's OpenSSH, so your keys and `~/.ssh/config` keep working. Each window sends only to the server it is connected to. Progress and errors appear in the tab title. It never presses Enter for you.

## Status

Early version. Windows 10 x64 with Windows Terminal is used against real servers. Linux (under WSL) and macOS pass the automated transfer tests, but have seen little everyday use. Status messages are in Korean for now.

## Install

Download the archive for your system from [Releases](https://github.com/HyeonseokYou/sshdrop/releases) and unpack it. The programs are not code-signed, so your system may show a warning. `SHA256SUMS` lists the checksums.

Windows (x64), then open a new terminal:

```
powershell -ExecutionPolicy Bypass -File install.ps1
```

Linux and macOS:

```
./install.sh
```

To also start it with a shorter name of your choice, such as `rssh`, add `-Alias rssh` on Windows or `--alias rssh` on Linux and macOS.

On macOS, Option must send Esc for the shortcuts to work:

| Terminal | Setting |
|---|---|
| Terminal | Settings > Profiles > Keyboard > "Use Option as Meta key" |
| iTerm2 | Settings > Profiles > Keys > Left Option key: **Esc+** (not "Meta") |
| Ghostty | `macos-option-as-alt = true` |
| kitty | `macos_option_as_alt yes` |

## Set up an SSH key, once per server

Logging in with a password works, but **sending files needs a key**. Uploads use a second connection in the background, which has nowhere to ask for a password.

Create a key if you have none: `ssh-keygen -t ed25519`

Windows (cmd):

```
type %USERPROFILE%\.ssh\id_ed25519.pub | ssh user@host "umask 077; mkdir -p ~/.ssh; (echo; cat) >> ~/.ssh/authorized_keys"
```

Linux and macOS: `ssh-copy-id user@host`

Check it: `ssh -o BatchMode=yes user@host "echo OK"` must print `OK` without asking anything. If your key has a passphrase, load it into ssh-agent with `ssh-add`.

## Where files go

Each upload gets its own folder on the server: `~/.sshdrop/inbox/r-<date>-<time>-<random>/`. Only your account can read it.

- Uploads older than 7 days are deleted the next time you send something. Copy anything you want to keep.
- See the space used: `du -sh ~/.sshdrop/inbox`
- Empty it: `rm -rf ~/.sshdrop/inbox/r-*`
- Folders and files on network shares cannot be sent; copy those to your PC first. Spaces and special characters in file names become `_`.
- If you `ssh` onward from the server, files still go to the **first** server.

The server needs `sh`, `tar`, `find` and `sha256sum` or `shasum`. An upload is checked against its SHA-256 before its path is typed, and a cut connection leaves no partial result.

A small log, `sshdrop.log`, is kept in your temp folder. It records the server you connected to, key events and errors. It does not record what you type or see, or file names, and is cleared when it passes 1 MB.

## Development

```
go test ./cmd/sshdrop
bash scripts/package.sh   # archives for every OS, in out/
```

On Windows, `conpty.dll` and `OpenConsole.exe` must sit next to `sshdrop.exe` (`sh scripts/conpty.sh <folder>`). The ConPTY built into Windows 10 drops some keys and mouse input.

- Compare with plain ssh: `relaytest <ssh> <sshdrop>`
- Test whole transfers: build with `go build -tags testclip`, then `relaytest attach <sshdrop> <empty folder>`

## License

[MIT](LICENSE). Release archives include the licenses of bundled software in `THIRD-PARTY-NOTICES.txt`.

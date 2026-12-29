# sshdrop

[한국어](README.ko.md)

Connect the way you do with `ssh`, then drop files on the window, or press `Ctrl+Alt+V` to send a screenshot or files from your clipboard. They go to that server. When the upload finishes, the path on the server is typed at your prompt, ready for Claude Code, Codex or any other tool running there.

```
sshdrop -p 2222 user@host
```

| Do this | Result |
|---|---|
| Drop files or folders on the window | Send them and type their path |
| `Ctrl+Alt+V` | Send the files, folders or image on the clipboard and type their path |
| Copy a path on the server, then `Ctrl+Alt+G` | Get that file or folder |
| `Ctrl+Alt+I` | Type the path later, if you were typing while the upload ran |
| `Ctrl+Alt+X` | Cancel a transfer |

It takes the same options as `ssh` and runs your system's OpenSSH, so your keys and `~/.ssh/config` keep working. Each window sends only to the server it is connected to. Progress and errors appear in the tab title. It never presses Enter for you.

A terminal types the path of a dropped file, and sshdrop acts on that. Paths you paste as text, one or many, are typed as text and nothing is sent. A tool that types text for you, such as a snippet manager, can look like a drop if it enters nothing but the path of an existing file; `Ctrl+Alt+X` cancels.

## Status

Early version. Windows 10 x64 with Windows Terminal is used against real servers. Linux (under WSL) and macOS pass the automated transfer tests, but have seen little everyday use. Drag and drop is tested with what Windows Terminal sends; other terminals should work the same way. Messages are in English or Korean, following your system; set `SSHDROP_LANG=en` or `ko` to choose.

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
| VS Code | `"terminal.integrated.macOptionIsMeta": true` |

## Set up an SSH key, once per server

On Windows, sshdrop asks when you connect to a server that does not have your key yet:

```
This server does not have your SSH key, so files cannot be sent or received.
Add it now? You enter your password once. [Y/n]
```

Press Enter and type your password, and you are connected with everything working. After `n` you are not asked again for that server. You can also do it yourself at any time:

```
sshdrop setup -p 2222 user@host
```

This puts your public key on the server, asking for your password once. On a Windows server, an administrator's key goes into the list that all administrator accounts share, because that is where OpenSSH for Windows looks. It creates a key if you have none, and changes nothing if the server already accepts your key.

**On Windows, sending files needs this.** Logging in with a password works, but uploads use a second connection in the background, which has nowhere to ask. On Linux and macOS uploads share the connection you already opened, so passwords and MFA work without a key.

## Get files from the server

When a tool on the server tells you where it saved something, select that path on the screen, copy it, and press `Ctrl+Alt+G` (get):

```
Saved the report to /home/user/project/report.pdf
```

The file lands in `Downloads/sshdrop` on your computer. Nothing is opened, and a file with the same name is never replaced: you get `report (2).pdf`. Folders work too, and so do several paths, one per line. The original stays on the server.

Short paths such as `docs/report.pdf` work on Linux servers: sshdrop looks in the folders where your own programs on that server are working, then above and below them, and last in your whole home folder. Words selected along with the path, as in `Write(docs/report.pdf)`, are ignored. If the same path exists in several projects, nothing is copied and you are asked for the full path. On other servers, Windows included, copy the full path, such as `C:\Users\me\report.pdf`.

On Windows a message box tells you why a file could not be received; elsewhere look at the tab title.

`Ctrl+Alt+D` does the same, except on Ubuntu, which uses it to hide all windows.

## Where files you send go

Each upload gets its own folder on the server: `~/.sshdrop/inbox/r-<date>-<time>-<random>/`. Only your account can read it.

- Uploads older than 7 days are deleted the next time you send something. Copy anything you want to keep, or change the time (see Settings).
- See the space used: `du -sh ~/.sshdrop/inbox`
- Empty it: `rm -rf ~/.sshdrop/inbox/r-*`
- Folders are sent whole, up to 10,000 files, including hidden files such as `.env` and `.git`. Links to other folders are left out, and the title says how many.
- Files on network shares cannot be sent; copy them to your PC first.
- Spaces and special characters in the names of what you send become `_`. Names inside a folder stay as they are.
- If you `ssh` onward from the server, files still go to the **first** server.

Nothing has to be installed on the server. Linux and macOS servers need `sh`, `tar`, `find` and `sha256sum` or `shasum`. Windows servers need OpenSSH Server, PowerShell and `tar`, which come with Windows 10 and later; there the folder is `%USERPROFILE%\.sshdrop\inbox`. An upload is checked against its SHA-256 before its path is typed, and a cut connection leaves no partial result.

A small log, `sshdrop.log`, is kept in your temp folder. It records the server you connected to, key events and errors. To avoid asking twice, the servers that have your key are listed in a file `servers` next to the settings. The log does not record what you type or see, or file names, and is cleared when it passes 1 MB.

## Size limits and settings

There is no size limit in either direction. One transfer can hold up to 10,000 files and folders; send a ZIP for more. Free space on the server is checked before sending.

```
sshdrop config                    show the settings
sshdrop config ask-above 5GB      ask before sending more than this (default 2GB, 0 never asks)
sshdrop config keep-days 30       how long sent files stay on the server (default 7, 0 for good)
sshdrop config offer-setup no     do not ask to add a key when connecting
```

Changes also apply to windows that are already open. The time is recorded with each upload, so another computer with another setting does not delete it early (from v0.5.0; older versions delete everything after 7 days).

## Development

```
go test ./cmd/sshdrop
bash scripts/package.sh   # archives for every OS, in out/
```

`SSHDROP_TEST_CLIPBOARD=1` also runs the macOS clipboard test, which overwrites your clipboard.

On Windows, `conpty.dll` and `OpenConsole.exe` must sit next to `sshdrop.exe` (`sh scripts/conpty.sh <folder>`). The ConPTY built into Windows 10 drops some keys and mouse input.

- Compare with plain ssh: `relaytest <ssh> <sshdrop>`
- Test whole transfers: build with `go build -tags testclip`, then `relaytest attach <sshdrop> <empty folder>`; with `ONLY=big` it sends and receives 1.5 GB instead

## License

[MIT](LICENSE). Release archives include the licenses of bundled software in `THIRD-PARTY-NOTICES.txt`.

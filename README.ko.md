# sshdrop

[English](README.md)

`ssh`처럼 접속하고, 파일을 창에 끌어다 놓거나 `Ctrl+Alt+V`를 눌러 화면 캡처와 파일을 그 서버에 보내는 도구입니다. 전송이 끝나면 서버의 파일 경로가 입력창에 들어가므로, 서버에서 실행 중인 Claude Code나 Codex에 바로 파일을 보여줄 수 있습니다.

```
sshdrop -p 2222 user@host
```

| 방법 | 동작 |
|---|---|
| 파일·폴더를 창에 끌어다 놓기 | 전송하고 경로 입력 |
| `Ctrl+Alt+V` | 클립보드의 파일·폴더·이미지를 전송하고 경로 입력 |
| 서버 파일의 경로를 복사하고 `Ctrl+Alt+G` | 그 파일이나 폴더를 내 PC로 받기 |
| `Ctrl+Alt+I` | 전송 중에 다른 글자를 입력했을 때, 보류된 경로 넣기 |
| `Ctrl+Alt+X` | 전송 취소 |

옵션은 `ssh`와 같습니다. 진행 상황과 실패 이유는 탭 제목에 나오고, Enter는 자동으로 누르지 않습니다. 경로를 글자로 복사해 붙여넣으면 한 줄이든 여러 줄이든 전송하지 않고 글자 그대로 입력합니다. 다만 상용구 도구처럼 글자를 대신 입력하는 프로그램이 실제 파일의 경로만 입력하면 끌어다 놓은 것으로 볼 수 있습니다. 이때는 `Ctrl+Alt+X`로 취소하세요.

## 상태

초기 버전입니다. Windows 10 x64와 Windows Terminal에서 실제 서버로 사용 중입니다. Linux(WSL)와 macOS는 자동 전송 시험을 통과했지만 실사용 기록은 적습니다. 끌어다 놓기는 Windows Terminal이 보내는 형식으로 시험했습니다. 안내 문구는 시스템 언어에 따라 한국어나 영어로 나오며 `SSHDROP_LANG=ko` 또는 `en`으로 고를 수 있습니다.

## 설치

[Releases](https://github.com/HyeonseokYou/sshdrop/releases)에서 OS에 맞는 파일을 받아 압축을 풉니다. 서명되지 않은 프로그램이라 경고가 나올 수 있습니다.

**Windows (x64)**: 압축을 푼 폴더에서 실행한 뒤 새 터미널을 엽니다. 관리자 권한은 필요 없습니다.

```
powershell -ExecutionPolicy Bypass -File install.ps1
```

**Ubuntu / macOS**: 압축을 푼 폴더에서 실행합니다.

```
./install.sh
```

`rssh`처럼 원하는 짧은 이름으로도 실행하려면 이름을 붙여 설치합니다. `sshdrop`도 그대로 쓸 수 있습니다.

```
powershell -ExecutionPolicy Bypass -File install.ps1 -Alias rssh   # Windows
./install.sh --alias rssh                                          # Ubuntu / macOS
```

macOS에서는 Option 키가 Esc를 보내도록 설정해야 단축키가 인식됩니다.

| 터미널 | 설정 |
|---|---|
| 터미널 | 설정 > 프로파일 > 키보드 > "Option 키를 Meta 키로 사용" |
| iTerm2 | Settings > Profiles > Keys > Left Option key: **Esc+** ("Meta"가 아님) |
| Ghostty | `macos-option-as-alt = true` |
| kitty | `macos_option_as_alt yes` |
| VS Code | `"terminal.integrated.macOptionIsMeta": true` |

## SSH 키 등록 (서버마다 한 번)

Windows에서는 키가 없는 서버에 접속할 때 먼저 물어봅니다.

```
이 서버에는 SSH 키가 없어서 파일을 보내거나 받을 수 없습니다.
지금 등록할까요? 비밀번호를 한 번만 입력하면 됩니다. [Y/n]
```

Enter를 누르고 비밀번호를 입력하면 등록과 접속이 한 번에 끝납니다. `n`을 누르면 그 서버에는 다시 묻지 않습니다. 직접 등록할 수도 있습니다.

```
sshdrop setup -p 2222 user@host
```

비밀번호를 한 번 입력하면 공개키를 서버에 등록합니다. 키가 없으면 새로 만들고, 이미 등록되어 있으면 아무것도 바꾸지 않습니다.

Windows 서버에서 관리자 계정을 쓰면 키가 **모든 관리자 계정이 함께 쓰는 목록**에 등록됩니다. Windows용 OpenSSH가 그 목록을 보기 때문입니다.

**Windows에서 파일을 보내려면 꼭 필요합니다.** 접속은 비밀번호로도 되지만, 전송은 뒤에서 별도 연결을 여는데 그때는 비밀번호를 입력할 곳이 없기 때문입니다. Linux와 macOS는 이미 열린 연결을 함께 쓰므로 키가 없어도 비밀번호나 MFA로 접속한 상태에서 전송됩니다.

## 서버의 파일 받기

서버의 Claude나 Codex가 파일을 만들고 위치를 알려주면, 화면에서 그 경로를 선택해 복사한 뒤 `Ctrl+Alt+G`(Get, 가져오기)를 누릅니다.

```
보고서를 저장했습니다: /home/user/project/report.pdf
```

내 PC의 `다운로드\sshdrop` 폴더에 저장됩니다. 자동으로 열지 않고, 같은 이름의 파일이 있으면 덮어쓰지 않고 `report (2).pdf`로 저장합니다. 폴더도 되고, 경로를 한 줄에 하나씩 여러 개 복사해도 됩니다. 서버의 원본은 그대로 남습니다.

`docs/report.pdf`처럼 **짧은 경로도 됩니다**(Linux 서버). 그 서버에서 내 계정으로 실행 중인 프로그램들의 작업 폴더를 먼저 보고, 그 위와 아래 폴더, 마지막으로 홈 폴더 전체에서 찾습니다. `docs/report.pdf에 저장`처럼 앞뒤 글자가 함께 복사되어도 경로만 골라냅니다. 같은 경로가 여러 프로젝트에 있으면 받지 않고 전체 경로를 복사하라고 안내합니다. Windows 등 Linux가 아닌 서버에서는 `C:\Users\me\report.pdf`처럼 전체 경로를 복사하세요.

받지 못하면 Windows에서는 이유가 팝업으로 나옵니다. 다른 OS에서는 탭 제목을 보세요.

`Ctrl+Alt+D`도 같은 동작을 합니다. 단, Ubuntu에서는 이 키가 "모든 창 숨기기"로 쓰여서 동작하지 않습니다.

## 보낸 파일이 저장되는 곳

접속한 서버의 `~/.sshdrop/inbox/r-<날짜>-<시각>-<임의값>/`에 저장됩니다.

- 7일이 지난 것은 **다음 전송 때** 자동으로 지워집니다. 오래 쓸 파일은 다른 폴더로 복사하거나 보관 기간을 바꾸세요(아래 설정).
- 사용량 확인: `du -sh ~/.sshdrop/inbox`
- 직접 비우기: `rm -rf ~/.sshdrop/inbox/r-*`
- 폴더는 통째로 전송됩니다(최대 1만 개). `.env`나 `.git` 같은 **숨김 파일도 함께** 갑니다. 다른 폴더를 가리키는 링크는 빠지며, 몇 개가 빠졌는지 탭 제목에 나옵니다.
- 네트워크 공유(`\\서버\공유`)의 파일은 보낼 수 없습니다. 먼저 내 PC로 복사하세요.
- 보낸 파일·폴더 이름의 공백과 특수문자는 `_`로 바뀝니다. 폴더 안의 이름은 그대로입니다.
- 서버에 따로 설치할 것은 없습니다. Windows 서버도 되며(Windows 10 이상, OpenSSH 서버), 이때는 `%USERPROFILE%\.sshdrop\inbox`에 저장됩니다.
- 같은 서버 계정을 여러 명이 쓰면 서로의 파일을 볼 수 있습니다.
- 접속한 뒤 다시 다른 서버로 `ssh`한 경우에도 파일은 **처음 접속한 서버**로 갑니다.

문제 확인용 기록은 임시 폴더의 `sshdrop.log`에 남습니다. 접속 대상은 들어가지만 입력 내용, 화면, 파일 이름은 남기지 않습니다. 1MB를 넘으면 비웁니다. 같은 질문을 되풀이하지 않도록, 키가 등록된 서버 목록을 설정 파일 옆의 `servers` 파일에 저장합니다.

## 용량 제한과 설정

보내기와 받기 모두 크기 제한이 없습니다. 한 번에 보낼 수 있는 파일과 폴더는 1만 개까지이며, 더 많으면 ZIP으로 묶으세요. 보내기 전에 서버의 남은 공간을 확인합니다.

```
sshdrop config                    현재 설정 보기
sshdrop config ask-above 5GB      이보다 크면 보내기 전에 확인 (기본 2GB, 0은 묻지 않음)
sshdrop config keep-days 30       보낸 파일을 서버에 보관하는 기간 (기본 7일, 0은 지우지 않음)
sshdrop config offer-setup no     접속할 때 키 등록을 묻지 않음
```

이미 열려 있는 창에도 적용됩니다. 보관 기간은 보낼 때 함께 기록되므로, 설정이 다른 PC가 먼저 지우지 않습니다(v0.5.0부터. 이전 버전은 7일이 지나면 모두 지웁니다).

## 개발

```
go test ./cmd/sshdrop        # 단위 시험
bash scripts/package.sh   # 모든 OS용 배포 파일을 out/에 생성
```

`SSHDROP_TEST_CLIPBOARD=1`을 설정하면 macOS 클립보드 시험도 실행하며, 클립보드 내용을 덮어씁니다.

Windows에서는 `sshdrop.exe` 옆에 `conpty.dll`과 `OpenConsole.exe`가 있어야 합니다(`sh scripts/conpty.sh <폴더>`). Windows 10에 내장된 ConPTY는 일부 키와 마우스 신호를 버리기 때문입니다.

- 기본 ssh와 비교: `relaytest <ssh> <sshdrop>`
- 전송 전체 시험: `go build -tags testclip`으로 만든 sshdrop로 `relaytest attach <sshdrop> <빈 폴더>` (`ONLY=big`을 주면 1.5GB를 보내고 받는 시험)
- 새 버전 배포: `package.sh` 실행 후 `gh release create v0.1.1 out/*.zip out/*.tar.gz out/SHA256SUMS`

## 라이선스

[MIT](LICENSE). 포함된 외부 구성요소의 라이선스는 배포 파일의 `THIRD-PARTY-NOTICES.txt`에 있습니다.

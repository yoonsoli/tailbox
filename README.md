<p align="center">
  <img src="web/public/icon-512.png" width="112" alt="TailBox 아이콘">
</p>

<h1 align="center">TailBox</h1>

<p align="center">
  서버와 다른 컴퓨터의 폴더를 Finder나 파일 탐색기 안의 평범한 폴더로.<br>
  Tailscale 위에서 양방향으로 동기화하는 macOS, Windows 앱입니다.
</p>

<p align="center">
  <img src="https://img.shields.io/badge/macOS-13%2B-black?logo=apple" alt="macOS 13 이상">
  <img src="https://img.shields.io/badge/Windows-10%20%7C%2011-0078D4?logo=windows" alt="Windows 10, 11">
  <img src="https://img.shields.io/badge/Universal-Intel%20%2B%20Apple%20Silicon-555" alt="Universal 앱">
  <img src="https://img.shields.io/badge/Go-1.27-00ADD8?logo=go&logoColor=white" alt="Go 1.27">
  <img src="https://img.shields.io/badge/Tailscale-serve%20%2B%20Funnel-242424?logo=tailscale" alt="Tailscale">
</p>

<p align="center">
  <img src="docs/images/drives.png" width="820" alt="드라이브 화면">
</p>

## TailBox가 하는 일

TailBox는 연구실 서버나 다른 컴퓨터의 폴더를 이 컴퓨터의 폴더로 가져옵니다. Mac에서는 `~/TailBox/<이름>`, Windows에서는 `%UserProfile%\TailBox\<이름>`입니다. Finder나 파일 탐색기에서 파일을 넣고 빼면 바뀐 내용을 뒤에서 양방향으로 맞춥니다. 구글 드라이브의 "미러링" 모드와 같은 방식입니다.

- **서버에 아무것도 설치하지 않습니다.** SSH로 연결할 때 작은 도우미를 복사해 실행하고, 연결이 끝나면 도우미도 종료됩니다.
- **내 컴퓨터끼리는 SSH 없이 연결합니다.** Tailscale 로그인이 곧 권한입니다.
- **iPhone에서는 Safari로 엽니다.** 공유 폴더를 보고, 받고, 올립니다.
- **Tailscale이 없는 컴퓨터에서도 받습니다.** 비밀번호를 묻는 공개 링크를 켜면 어느 브라우저에서나 파일을 내려받습니다.
- **지운 파일은 사라지지 않습니다.** 동기화가 지운 파일은 휴지통 폴더에 날짜별로 남고, 양쪽에서 고친 파일은 충돌 사본으로 둘 다 남습니다.
- **터미널 버전이 있습니다.** `tailbox` 실행 파일 하나로 Linux 서버에서도 같은 일을 합니다.

| 이 Mac 공유하기 | 공개 링크 로그인 | 내려받기 전용 화면 |
| :---: | :---: | :---: |
| <img src="docs/images/share.png" width="460" alt="공유 설정 화면"> | <img src="docs/images/login.png" width="170" alt="비밀번호 입력 화면"> | <img src="docs/images/files.png" width="170" alt="파일 목록 화면"> |

화면의 기기 이름과 주소는 예시 데이터입니다.

## 구조

```mermaid
flowchart LR
  subgraph mac["이 컴퓨터"]
    app["TailBox 앱<br>Mac: Swift 셸, Windows: 알림 영역 아이콘<br>+ 웹 UI"] --> engine["엔진<br>Go 실행 파일 하나"]
    engine <--> folder["TailBox/이름<br>Finder, 파일 탐색기 폴더"]
  end
  engine <-- "SSH + 도우미" --> server["연구실 서버"]
  engine <-- "tailscale serve :10443" --> peers["내 다른 컴퓨터, iPhone"]
  engine -- "Funnel /tailbox, 비밀번호" --> anyone["Tailscale 없는 기기"]
```

Go 실행 파일 하나가 드라이브 서버, 동기화 엔진, 터미널 명령, 앱 엔진을 모두 맡습니다. 왜 이렇게 만들었는지와 속도 측정은 [검토 보고서](docs/REVIEW.md)에, 내부 구조와 프로토콜은 [설계 문서](docs/DESIGN.md)에 있습니다.

## Mac에 설치하기

1. [빌드하기](#빌드하기)의 명령으로 `dist/TailBox.dmg`를 만듭니다. 이 저장소는 빌드된 앱을 배포하지 않습니다.
2. `dist/TailBox.dmg`를 열고 **TailBox**를 **응용 프로그램** 폴더로 끌어 놓습니다.
3. TailBox를 처음 열 때 macOS가 "확인되지 않은 개발자" 경고를 띄웁니다. 앱이 Apple 개발자 인증서 없이 서명되었기 때문입니다. **시스템 설정 > 개인정보 보호 및 보안**에서 **그래도 열기**를 누릅니다.
4. 메뉴 막대에 TailBox 아이콘이 생깁니다. 창을 닫아도 메뉴 막대에서 계속 동기화합니다. 메뉴에서 **로그인 시 자동 실행**을 켤 수 있습니다.

Tailscale 앱이 설치되어 있고 로그인되어 있어야 합니다.

## Windows에 설치하기

Windows 10 또는 11에서 씁니다. 설치 프로그램은 없습니다.

1. Mac에서 [빌드하기](#빌드하기)의 명령을 실행하면 `dist/TailBox-windows-amd64.zip`과 `dist/TailBox-windows-arm64.zip`도 만들어집니다. 보통 PC는 `amd64`, ARM PC는 `arm64`를 씁니다.
2. zip 파일을 원하는 폴더에 풉니다. 안에는 앱인 `TailBox.exe`, 터미널 명령인 `tailbox-cli.exe`, SSH 서버에 보낼 도우미가 든 `remote` 폴더가 있습니다. `remote` 폴더는 `TailBox.exe` 옆에 그대로 두어야 합니다.
3. `TailBox.exe`를 실행합니다. 서명되지 않은 실행 파일이라 Windows SmartScreen이 경고를 띄웁니다. **추가 정보**를 누르고 **실행**을 누릅니다.
4. 알림 영역에 TailBox 아이콘이 생기고, 창은 Microsoft Edge 앱 창으로 열립니다. 창을 닫아도 알림 영역에서 계속 동기화합니다. 아이콘 메뉴에서 **로그인 시 자동 실행**을 켤 수 있습니다.

Windows용 Tailscale이 설치되어 있고 로그인되어 있어야 합니다. SSH 서버에 연결할 때는 Windows에 들어 있는 OpenSSH 클라이언트를 씁니다.

드라이브는 `%UserProfile%\TailBox\<이름>`, 설정은 `%AppData%\TailBox`, 기록은 `%LocalAppData%\TailBox\engine.log`에 있습니다.

Mac과 다른 점은 다음과 같습니다.

- Linux 서버의 파일 중 Windows가 저장할 수 없는 이름은 PC로 받지 않고 건너뜁니다. 콜론(`:`)이 들어간 이름, 점이나 공백으로 끝나는 이름, `CON` 같은 이름입니다. 건너뛴 파일은 드라이브의 **동기화하지 않는 항목**에 나오고, 서버의 파일은 그대로 둡니다.
- 다른 프로그램이 열어 둔 파일은 그 자리에서 맞추지 못하고, 다음 동기화 때 맞춥니다.
- PC 폴더의 변경을 지켜보지 않고 다시 훑어서 찾습니다. 그래서 PC에서 바꾼 내용은 10초쯤 안에 반영됩니다.
- 아이콘 모양을 고르는 **모양** 화면은 Mac 앱에만 있습니다.

## 연구실 서버(mltk) 연결하기

1. TailBox 창에서 **드라이브 추가**를 누릅니다.
2. **연구실 서버 (SSH)**를 고릅니다. `~/.ssh/config`에 있는 서버가 Tailscale 기기 이름과 함께 목록에 나옵니다. 목록에 없으면 **직접 입력**에 주소, 포트, 사용자를 적습니다.
3. **연결 확인** 단계에서 Tailscale, 서버 도달, SSH 로그인, 도우미 실행, 응답을 차례로 확인합니다. 실패하면 그 단계 아래에 해결 방법이 나옵니다.
4. SSH 키가 없으면 **비밀번호로 한 번만 로그인해 키 설치**를 누릅니다. 비밀번호는 저장하지 않습니다.
5. 동기화할 서버 폴더를 고릅니다. 서버 전체가 아니라 공유용 폴더 하나를 고르세요. 폴더 크기와 첫 동기화 예상 시간이 나옵니다.
6. **Finder에서 열기**를 누르고, 열린 폴더(`~/TailBox/<이름>`)를 Finder 사이드바로 끌어 두면 편합니다. Windows에서는 **파일 탐색기에서 열기**를 누르고 폴더를 탐색 창으로 끌어 둡니다.

동기화가 지운 파일은 사라지지 않습니다. 이 컴퓨터 쪽은 드라이브 폴더 안의 숨은 `.tailbox/trash`(드라이브 메뉴의 **휴지통 열기**), 서버 쪽은 서버 폴더의 `.tailbox/trash`에 날짜별로 남습니다. 양쪽에서 같은 파일을 고치면 `이름 (conflict <기기> <날짜>).확장자` 사본이 생기고 둘 다 남습니다. 한 번에 많은 파일이 지워지면 TailBox가 실행 전에 확인을 받습니다.

## 이 컴퓨터를 드라이브로 쓰기

1. TailBox 창에서 **이 Mac 공유하기**(Windows는 **이 PC 공유하기**)를 켜고 공유할 폴더를 고릅니다.
2. 다른 컴퓨터에서는 TailBox의 **드라이브 추가 > 내 다른 컴퓨터**에 이 컴퓨터가 나타납니다.
3. iPhone에서는 화면의 QR 코드를 카메라로 비추면 Safari로 열립니다. 공유 버튼의 **홈 화면에 추가**를 누르면 앱처럼 쓸 수 있습니다. iPhone에 Tailscale 앱이 켜져 있어야 합니다.

공유하려면 tailnet 관리 화면(**DNS** 탭)에서 MagicDNS와 **HTTPS Certificates**가 켜져 있어야 합니다. 공유 주소는 `https://<이 컴퓨터의 tailnet 이름>:10443/`이고 tailnet 안에서만 열립니다. 기본으로는 이 컴퓨터 소유자의 Tailscale 계정만 들어올 수 있습니다. 이미 쓰고 있는 다른 `tailscale serve` 설정은 건드리지 않습니다.

iPhone **파일** 앱 안에서 바로 열고 싶다면 Tailscale의 Taildrive를 함께 쓸 수 있습니다. [검토 보고서](docs/REVIEW.md)의 Taildrive 절을 보세요.

## Tailscale 없는 컴퓨터에서 내려받기

급할 때는 Tailscale이 없는 컴퓨터나 휴대폰에서도 공유 폴더의 파일을 내려받을 수 있습니다. TailBox가 Tailscale Funnel로 인터넷에 링크를 열고, 들어오는 사람에게 비밀번호를 묻습니다.

1. **이 Mac 공유하기**(Windows는 **이 PC 공유하기**)에서 공유를 켭니다.
2. **Tailscale 없는 기기에서도 열기**를 켜고 8자 이상의 비밀번호를 정합니다.
3. 화면에 나온 공개 링크 주소를 적어 둡니다. `https://<이 컴퓨터의 tailnet 이름>:8443/tailbox/` 같은 모양입니다.
4. 다른 컴퓨터의 브라우저에서 그 주소를 열고 비밀번호를 넣습니다.

이 링크로는 폴더를 둘러보고 파일을 내려받을 수만 있습니다. 올리기, 새 폴더, 이름 바꾸기, 삭제는 막혀 있습니다.

- 링크와 비밀번호를 아는 사람은 누구나 들어올 수 있습니다. 비밀번호를 바꾸면 들어와 있던 사람도 모두 다시 로그인해야 합니다.
- 이 컴퓨터에서 TailBox 앱이 켜져 있을 때만 열립니다.
- 로그인은 브라우저를 닫으면 풀리고, 닫지 않아도 12시간이 지나면 풀립니다.
- 한 주소에서 1분 안에 비밀번호를 5번 틀리면 1분 동안 더 시도할 수 없습니다.

tailnet 관리 화면의 **Access controls**에서 이 기기에 `funnel` 노드 속성이 허용되어 있어야 합니다. 허용되어 있지 않으면 화면에 그렇게 나오고, Tailscale 안의 공유는 그대로 동작합니다. Funnel은 443, 8443, 10000 포트만 쓸 수 있어서, TailBox는 그중 한 포트의 `/tailbox` 경로에 링크를 붙입니다. 그 포트의 다른 서비스와 Funnel 설정은 건드리지 않습니다.

브라우저가 없는 터미널에서는 `curl`로 받습니다.

```bash
L='https://<이 컴퓨터의 tailnet 이름>:8443/tailbox/'
curl -s -c jar -H 'Content-Type: application/json' -d '{"password":"비밀번호"}' "${L}api/login"
curl -s -b jar -G --data-urlencode 'path=보고서' "${L}api/v1/list"
curl -b jar -G --data-urlencode 'path=보고서/결과.bin' -o 결과.bin "${L}api/v1/file"
```

## 터미널에서 쓰기

Mac에서는 앱 안의 명령을 `~/.local/bin/tailbox`로 연결합니다.

```bash
scripts/install-cli.sh
```

Windows에서는 zip 안의 `tailbox-cli.exe`가 같은 명령입니다. PowerShell이나 명령 프롬프트에서 아래 예의 `tailbox`를 `tailbox-cli.exe`로 바꿔 씁니다.

Linux 서버나 워크스테이션에는 실행 파일 하나만 복사하면 됩니다. 설치나 root 권한은 필요 없습니다.

```bash
scp /Applications/TailBox.app/Contents/Resources/remote/tailbox-linux-amd64 server:~/tailbox
```

자주 쓰는 명령입니다. `REMOTE`는 `mltk:/root/drive`처럼 scp와 같은 형식이거나, 공유된 컴퓨터의 `https://...:10443` 주소입니다.

```bash
tailbox sync ~/TailBox/mltk mltk:/root/drive     # 양방향 동기화, Ctrl-C로 멈춤 (--once는 한 번만)
tailbox ls mltk:/root/drive                      # 서버 폴더 보기
tailbox get mltk:/root/drive/results.csv .       # 받기
tailbox put report.pdf mltk:/root/drive/         # 올리기
tailbox speedtest mltk:/root/drive               # 회선 속도와 병목 설명
tailbox share ~/Shared                           # 이 컴퓨터의 폴더를 tailnet에 공유
TAILBOX_PUBLIC_PASSWORD=... tailbox share --public ~/Shared   # 비밀번호를 묻는 인터넷 링크도 열기 (내려받기 전용)
```

## 빌드하기

필요한 것은 Command Line Tools(`xcode-select --install`), Go 1.27 이상(`core/go.mod`), Node 22 이상입니다. Xcode와 개발자 인증서는 필요 없습니다.

```bash
scripts/build.sh            # dist/TailBox.app, dist/TailBox.dmg, dist/TailBox-windows-amd64.zip, dist/TailBox-windows-arm64.zip
SKIP_WEB=1 scripts/build.sh # 웹 UI를 다시 빌드하지 않음
```

## 검증하기

```bash
cd core && go test ./...    # 서버, 전송, 동기화(25개 시나리오), 엔진
scripts/e2e-mltk.sh         # 패키징된 엔진으로 실제 서버와 양방향 동기화 (HOST=mltk)
scripts/e2e-public.sh       # 공개 링크를 실제 Funnel 경로로 확인 (VIA=tailnet 밖의 ssh 호스트)
macos/dev/verify.sh         # 앱 셸의 수명주기, 메뉴 막대, FSEvents
cd web && npm run dev:mock  # 엔진 없이 UI 확인
```

## 알려진 한계

- 처음 동기화할 때는 폴더 전체를 받습니다. mltk 회선이 약 100 Mbps라서 100 GB면 2시간 반쯤 걸립니다. iCloud처럼 필요한 파일만 받는 방식(File Provider)은 [검토 보고서](docs/REVIEW.md)에 남은 확인 절차가 있습니다.
- 드라이브 하나에 30만 개가 넘는 파일은 권장하지 않습니다.
- Apple Silicon용 실행 파일은 만들어지지만, 이 프로젝트를 만든 Mac이 Intel이라 Apple Silicon에서 실행해 보지는 못했습니다. 실행 확인은 macOS 15.7에서만 했습니다.
- 비밀번호로 키를 설치하는 흐름은 화면(목업)과 코드만 있고, 실제 서버로는 시험하지 못했습니다. mltk가 키 로그인만 받기 때문입니다.
- 로컬에서 이름을 바꾸거나 지운 내용은 Mac 앱에서 FSEvents로 바로 감지합니다. Windows 앱은 10초 주기 재검사로, 앱 없이 `tailbox sync`만 돌리면 3초 주기 재검사로 감지합니다.
- Windows용은 CI에서만 확인했습니다. 실제 Windows PC에서는 아직 실행해 보지 못했습니다.

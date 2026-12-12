# TailBox design contract

TailBox puts a folder from a server or another computer into Finder or File Explorer as a normal local folder that syncs both ways in the background, over Tailscale. It is "Google Drive mirror mode" for machines you own.

This document is the contract between the three parts. Change it before changing the code that depends on it.

## Why it is shaped this way

- **Local first is the only way to feel like Google Drive.** Finder touches only the local APFS folder. Listing, opening, saving and Quick Look never wait on the network. Uploads and downloads run in the background. A network mount (SMB, SSHFS, WebDAV) makes every Finder action a round trip, which is why the professor's trial felt slow.
- **The mltk server is a Docker container whose only door is SSH on port 2222.** No new port is reachable, and the container cannot reach the tailnet. So the Mac always dials the server over SSH. One `ssh` process both starts a helper on the server and forwards a local TCP port to the helper's Unix socket. Nothing is installed on the server. When the connection ends, the helper exits.
- **A computer sharing a folder uses `tailscale serve`.** Peers reach it over HTTPS with a valid certificate, and Tailscale tells the server who is calling (`Tailscale-User-Login`). No SSH, no passwords, no keys. iPhone uses the same URL in Safari.
- **The public link is a second door to the same folder, through Tailscale Funnel.** It is for an emergency download from a computer without Tailscale. Funnel accepts only ports 443, 8443 and 10000, and on the main iMac other services already hold all three, so TailBox mounts the link at `/tailbox` on a port that is already public instead of owning a port. Funnel requests carry no Tailscale identity, so this door asks for a password and is read-only. It runs its own server and loopback listener, so it never trusts identity headers.
- **One Go binary does everything** (drive server, sync engine, CLI, app engine). The protocol is implemented once. It cross-compiles to macOS universal, Linux amd64/arm64 and Windows amd64/arm64.
- **The server link is about 100 Mbit/s (measured 11.0 to 11.6 MB/s in every direction and path).** Software cannot beat that for incompressible bytes. TailBox makes everything except raw transfer instant, compresses what compresses, and never re-uploads a renamed file.

## Components and process model

```
TailBox.app/Contents/
  MacOS/TailBox                 Swift shell (universal). Window = WKWebView, menu bar item.
  Resources/tailbox             Go binary (universal). Started by the shell as `tailbox app`.
  Resources/remote/tailbox-linux-amd64, tailbox-linux-arm64, tailbox-darwin-universal
                                helpers uploaded to SSH hosts on first connect
  Resources/AppIcon.icns
```

1. The shell runs `Resources/tailbox app --listen 127.0.0.1:0`.
2. The engine prints exactly one line to stdout when ready: `TAILBOX_READY http://127.0.0.1:<port>/?t=<token>`.
3. The shell loads that URL in the WKWebView. The engine answers `GET /?t=<token>` by setting cookie `tb=<token>; HttpOnly; SameSite=Strict; Path=/` and redirecting to `/`.
4. The engine exits when its stdin reaches EOF (the shell died or quit). This is the only lifecycle signal.

The same engine binary on the command line is the terminal version (see CLI).

## Windows shell

Windows has no separate shell process. `TailBox.exe` is the Go engine built for `GOOS=windows` with a small tray shell, also pure Go, so the engine runs in the same process. The stdout handshake and the stdin lifecycle above do not apply.

- The notification-area icon uses `Shell_NotifyIcon`. A left click opens the console. The menu shows a status line, then TailBox 열기, 탐색기에서 열기 for each drive, 모두 일시정지 or 모두 재개, 로그인 시 자동 실행 and TailBox 종료.
- The console opens in a chromeless Microsoft Edge app window instead of an embedded web view, so the build needs no WebView2 and no cgo. The console reads the platform from the user agent (`web/src/lib/platform.ts`) and names things the Windows way. The Appearance page stays Mac-only.
- There is no file watcher. The engine's own 10 s rescan picks up local edits.
- The release is a zip with `TailBox.exe`, `tailbox-cli.exe` (the terminal version) and `remote/` (the Linux and macOS SSH helpers, which must stay next to the exe). Drives default to `%UserProfile%\TailBox\<name>`, the config to `%AppData%\TailBox`, the log to `%LocalAppData%\TailBox\engine.log` (rotated at 5 MB to `engine.log.1`). The Edge profile for the window lives in `%LocalAppData%\TailBox\edge`.

OS-specific code lives in per-OS files next to the code that needs it, selected by build constraints, not by runtime branches. The seam is:

- file identity, which rename detection keys on (`tree`);
- rename onto a path that must not exist yet (`syncer`);
- the drive server's lock and atomic commit (`server`);
- desktop integration: open a folder in the file manager, pick a folder, start at login (`engine`);
- names Windows cannot store (a colon, a trailing dot or space, reserved names such as `CON`). The Windows side skips them, lists them in the drive's `skipped`, and never deletes them on the server.

The Windows build is verified in CI only, not yet on Windows hardware.

## Core data shapes (Go, package `core/internal/tree`)

`core/internal/tree/tree.go` is the source of truth. In short:

```go
type Kind byte // 'f' file, 'd' dir

// Entry is one path's state on one side. Paths are relative to the sync root,
// '/' separated, Unicode NFC, never empty, never starting with '/', no '.' or '..' segments.
type Entry struct {
    Path  string `json:"p"`
    Kind  Kind   `json:"t"`           // "f" or "d"
    Size  int64  `json:"s,omitempty"` // files only
    Mtime int64  `json:"m,omitempty"` // files only, unix nanoseconds
    Ino   uint64 `json:"i,omitempty"` // pairs moves only, never part of Same
}

func Same(a, b Entry) bool   // dirs: same kind; files: same size and mtime at microsecond precision
func Scan(root string) (*Snapshot, error) // used by both the server and the syncer

type Snapshot struct {
    Entries Tree
    Disk    map[string]string // NFC key -> on-disk name where they differ
    Opaque  []string          // unreadable dirs, symlinks, special files, NFC collisions
    RootIno uint64
}
```

`Opaque` paths are never touched. Sync emits no op at or under an opaque path on either side and keeps its base entries. This is how a read error, a symlink, or two names that collide after normalization stay safe: they can never look like a delete.

The sync base keeps **two** entries per path, the local one and the remote one, as each side last reported them after a successful op:

```go
type BaseEntry struct { L, R tree.Entry }
type Base struct {
    RemoteID string               `json:"remoteId"` // server /ping rootId
    LocalID  string               `json:"localId"`  // <local>/.tailbox/id content + ":" + root inode
    Entries  map[string]BaseEntry `json:"entries"`
}
```

Local is compared with `base.L`, remote with `base.R`. After an upload the base records the local entry as stat'ed and the remote entry as the server returned it, so filesystems with coarser mtimes (ext3, NFS, HFS+, exFAT) never cause re-upload loops. The engine still sets the local mtime to the remote mtime after a download and the server still sets the remote mtime to the client's on upload, so `Same(L, R)` is meaningful when there is no base.

### Ignored names

Never synced, never listed: `.DS_Store`, `._*`, `Icon\r`, `.Trash`, `.Trashes`, `.Spotlight-V100`, `.fseventsd`, `.TemporaryItems`, `.tailbox` (dir, on both sides), `*.tbpart` (in-flight temp files), `~$*`, `.~lock.*#`. Defined once in `tree.Ignored(name string) bool`.

### Unicode and case

macOS often produces NFD names (Korean Hangul is decomposed). Linux keeps bytes as given. TailBox always sends NFC. Both scanners key entries by `NFC(path)` and keep the on-disk name in `Snapshot.Disk`. The server resolves every incoming path component through the same map, so a file copied to the server with an NFD name is read and written under that name, never duplicated. When two on-disk names in one folder normalize to the same key, neither is synced (both become opaque) and the status lists them. Verified on mltk's overlayfs.

APFS is usually case-insensitive and the server is not. The syncer checks whether the local volume is case-insensitive (create `.tailbox/CaseProbe`, stat `.tailbox/caseprobe`). If it is, `tree.FoldCollisions` on the remote tree finds paths such as `A.txt` and `a.txt`. All of them become opaque with a warning. A case-only rename is done locally through a temporary name.

## Drive server wire protocol (`tailbox serve`)

Base path `/api/v1`. All paths in query strings are URL-encoded relative NFC paths. Errors are JSON `{"error": "...", "code": "..."}` with a meaningful status.

Auth, checked in one middleware:
- `Authorization: Bearer <token>` matching the server token, or
- share mode only (`--tailscale-identity`): request from loopback carrying `Tailscale-User-Login` in the allowed list (`--allow-user`, repeatable; default: the Mac owner's login from `tailscale status --json`). `*` allows any tailnet user.
- public link only (`server.Config.Password`): a valid `tailbox_session` cookie. Mutating requests with a session also need a same-origin `Origin`. This server ignores `Tailscale-User-Login`.
- Otherwise 401.

The public link's server also answers these without a session:

| Method and path | Purpose |
| --- | --- |
| `GET /api/whoami` | `{"mode":"login","name"}` without a valid session. |
| `POST /api/login` | Body `{"password"}`. Right password: 200, and a `tailbox_session` cookie (32 random bytes in hex, `HttpOnly`, `Secure`, `SameSite=Lax`, `Path=/tailbox/`, no `Max-Age`, so the browser drops it when it closes). Wrong password: 401 `wrong_password`. Sessions live in memory for 12 hours, at most 1,000 at once. Before it checks the password, the server counts the attempt under the client address from `X-Forwarded-For` (5 failures per minute) and under one global key (60 failures per minute). Over either limit: 429 `too_many_attempts` with a Korean message that says to wait. Cross-origin: 403. |
| `POST /api/logout` | Deletes the session and clears the cookie. Cross-origin: 403. |

The password is stored as `pbkdf2-sha256$600000$<salt>$<key>` (PBKDF2-HMAC-SHA256, 16-byte random salt, base64 without padding) and compared in constant time.

The server stores nothing outside `<root>/.tailbox/` except in-flight upload files, which sit next to their target as `.<name>.<random>.tbpart` so the final rename never crosses filesystems. `.tailbox/` holds `trash/<YYYY-MM-DD>/<path>` for deletes and replaced versions, `lock` for `flock`, and `id`.

Root identity: `id` is created only by `GET /ping?init=1`, which the add-drive wizard calls once, with `O_EXCL` so two helpers starting together agree. `rootId` is `<id>:<inode of the root folder>`. If `id` is missing, every endpoint except `/ping?init=1` returns 409 `{"code":"not_initialized"}`, and the syncer reports the drive as `needs_attention` instead of starting a first sync. An unmounted NFS root or a deleted `.tailbox` therefore can never cause a silent re-upload into the wrong place, and a folder restored from a backup (new inode) is detected.

Every check-and-change (upload commit, mkdir, delete, move) holds `flock(<root>/.tailbox/lock)`, so two helper processes (two Macs syncing the same folder) cannot both pass a precondition. Before an upload replaces an existing file, the old file is hard-linked into `.tailbox/trash/`. An upload whose target must be absent commits with `link(tmp, target)` then `unlink(tmp)`, so an existing file is never clobbered (EEXIST is a 409). All file operations go through `os.OpenRoot(root)` so a symlink inside the root can never redirect a write outside it.

| Method and path | Purpose |
| --- | --- |
| `GET /ping` | `{"app":"tailbox","version","rootId","name","os","arch","user"}`. `name` is a display name (hostname). `user` is the caller's Tailscale login in share mode. |
| `GET /tree` | Full recursive listing `{"etag","entries":[Entry...],"opaque":[path...]}`. Gzip when the client accepts it. `ETag` header set; `If-None-Match` gives 304. One request replaces thousands of stats. |
| `GET /wait?etag=E&timeout=25` | Long poll. 200 `{"etag"}` as soon as the tree etag differs from `E`, 204 on timeout. One rescanner is shared by all waiters and runs no more often than max(1 s, 10 times the last walk's duration), so a slow NFS root is not walked nonstop. |
| `GET /list?path=D` | One directory level for the web UI and the remote folder picker: `{"path","entries":[{"name","t","s","m"}]}`, dirs first, then by name. |
| `GET /file?path=P` | File bytes. Supports `Range`. Headers `X-Mtime`, `Content-Length`. If the request has no `Range`, accepts gzip, and the first 64 KiB compress to under 90% (zlib level 1), the response is `Content-Encoding: gzip`. `&dl=1` adds `Content-Disposition: attachment`. |
| `PUT /file?path=P&mtime=NS&size=N[&if=COND]` | Upload. Body may be `Content-Encoding: gzip`. Streamed to the `.tbpart` next to the target. If the decoded byte count differs from `size`, 400 and nothing is committed. The mtime is set on the `.tbpart`, the file and then its folder are fsynced, the precondition is checked under the lock, and the file is renamed into place. Parent dirs are created. Returns the new `Entry` as stat'ed after the rename. |
| `GET /hash?path=P` | `{"sha256"}` of the file. Used only to settle first-sync pairs of equal size. |
| `POST /mkdir?path=P` | Idempotent. |
| `POST /delete?path=P[&if=COND]` | Moves to `.tailbox/trash/<date>/P` (suffix ` (2)` on collision). Already absent: 200. A folder is deleted only if it is empty apart from ignored names (which are removed with it); otherwise 409 `{"code":"not_empty"}`. |
| `POST /move?from=A&to=B[&if=COND]` | Rename. `B` exists: 409. Parents of `B` are created. |
| `GET /speedtest?bytes=N` / `PUT /speedtest` | Sends N random (incompressible) bytes, max 256 MiB / reads and discards the body, returns `{"bytes","ms"}`. |

`COND` is the client's belief about the current remote state of the target path: `absent`, `dir`, `emptydir`, or `f:<size>:<mtime>`. If the belief is wrong, 409 `{"code":"precondition","current":Entry|null}`. This stops a sync from overwriting or deleting a remote edit it has not seen.

`GET /` and any non-API path serve the embedded web UI (`core/webdist`, built from `web/`). `index.html` carries `<base href="<prefix>/">`, where the prefix is the path the server is mounted under on its public URL (`/tailbox` for the public link, empty otherwise). The UI requests every API path relative to that base, so it works under `/tailbox/` with or without the trailing slash.

`GET /api/whoami` (no v1 prefix, on both the drive server and the engine) returns `{"mode":"files","name","user","readOnly","canLogout"}` from a drive server and `{"mode":"console"}` from the engine. The public link returns `{"mode":"login","name"}` until the visitor logs in, then `{"mode":"files","name","user":"","readOnly":true,"canLogout":true}`. The web UI decides which screen to render from it and hides upload, new folder, rename, move and delete when `readOnly` is true.

## Sync algorithm (package `core/internal/syncer`)

A drive runs one cycle at a time. Triggers only set a dirty flag. A cycle is idempotent and derived only from current state:

1. Read state.
   - `L = tree.Scan(local)`. A missing local root is an error, never "everything deleted".
   - `R = remote.Tree()`, including the server's opaque list.
   - `B = loadBase()`.
   - Identity checks. Only a drive with no state file yet (just created by the wizard or a first `tailbox sync`) calls `Remote.Init`; an existing drive never does. If `<local>/.tailbox/id` plus the root inode differs from `B.LocalID`, or `R.rootId` differs from `B.RemoteID`, the drive goes to `needs_attention` with a plain message ("로컬 폴더가 바뀌었습니다", "서버 폴더가 바뀌었습니다") and does nothing until the user picks **새로 합치기** (discard the base, run a first sync) or **연결 해제**. A new drive with an empty base writes its ids on the first cycle.
   - Settling. A file whose mtime is less than 2 s old by the scanning machine's own clock is treated as opaque for this cycle (Finder copies in progress, logs being appended).
   - Opaque set = local opaque ∪ remote opaque ∪ settling files ∪ case-fold collisions ∪ paths in failure backoff. Nothing at or under an opaque path gets an op.
2. Plan with a pure function `Plan(L, R tree.Tree, B Base, opaque) []Op`. For every non-opaque path in L ∪ R ∪ B:

| L vs base.L | R vs base.R | Action |
| --- | --- | --- |
| same | same | none |
| changed | same | push L to R (upload, mkdir, or delete remote) |
| same | changed | pull R to L (download, mkdir, or delete local) |
| changed | changed | if `Same(L, R)` (including both absent): record in base only. Else conflict. |

   "changed" includes appeared (absent in base) and disappeared (present in base, absent now). With no base entry, a path present on one side is "changed" on that side only, so a first sync is a union with no deletes.

   No base entry, both sides have a file, same size, different mtime: compare `sha256` (local hash and `GET /hash`). Equal: set the local mtime to the remote one and record the base. Different: conflict. This avoids turning an existing hand-made copy into thousands of conflict copies.

   Conflict, file vs file: the local file is renamed to `name (conflict <hostname> <YYYY-MM-DD HHMM>).ext` and uploaded as a new path, then the remote version is downloaded to the original name. Edit against delete: the edit wins (re-upload or re-download). File against dir: the dir wins at that path and the file is kept under a conflict name.

3. Move detection, inside `Plan`. A path deleted on one side (in base, absent now, other side unchanged) and a path created on the same side (absent in base and on the other side) with the same kind, **the same inode**, and for files the same size and mtime are a move. A matched file emits `RemoteMove` / `LocalMove` with a precondition. A matched dir emits one dir move, and its children are then compared under the new prefix, so renaming a folder of 50,000 files is one request. Without an inode match it is a delete plus a create. Inodes are never used anywhere else.

4. Order: moves, conflict renames, dir creates (parents first), transfers (up to 4 at once), file deletes, dir deletes (deepest first). Moves go first because creating `e/sub` before `move d -> e` would make the move fail and re-send the whole folder. A dir delete uses `if=emptydir` remotely and the same rule locally. A dir that is no longer empty (something new arrived in it during the cycle) is left alone, and the next cycle sees the new file.

5. Execute each op with its precondition.
   - Downloads stream into `<local dir>/.<name>.<random>.tbpart` next to the target. The mtime is set on the `.tbpart`, the file and its folder are fsynced. Before committing, the target is re-checked against the plan. Commit: target should be absent, use `renamex_np(RENAME_EXCL)`. Target should be replaced, use `renamex_np(RENAME_SWAP)`, then check the swapped-out file: if it is what the plan expected, move it to the local trash; if not (an editor saved in between), keep it as a conflict copy. On Linux (CLI) use `renameat2` with the same flags. `golang.org/x/sys/unix` is allowed for this.
   - Uploads check the local file's size and mtime before and after streaming. A file that changed while it was sent is not committed (the server never sees the full declared size) and is retried next cycle.
   - Local deletes move to `<local>/.tailbox/trash/<date>/<path>` (same volume, no Finder permissions needed). The console has a **휴지통 열기** action for it.
   - After each successful op, the in-memory base gets both sides' entries as they now are on disk. The base is persisted with temp-then-rename and `File.Sync` (F_FULLFSYNC on macOS) at the end of each cycle, and during long cycles at most every 30 s, only when it changed.
   - A 409, a vanished file, or an I/O error skips the op. A path that fails 3 times in a row enters exponential backoff (1 min doubling to 1 h), is opaque meanwhile, and is listed in status with the error. The next cycle re-plans from fresh state.

6. Mass-delete guard. The syncer counts deletes it is about to carry out on each side over a rolling 10-minute window, against that side's file count in the base. If the window would exceed 50 files and also 30% of that side, or 1,000 files, or 1 GiB, the deletes are held. The drive goes to `needs_attention` with the count, everything else still runs, and the held list (with its hash) is saved in the state file so a restart asks again rather than forgetting. `confirm-deletes {accept:true}` re-plans from fresh state and applies only deletes that were in the held list. `accept:false` drops those paths' base entries, so the next cycle sees them as new on the surviving side and copies them back. The CLI asks on the terminal, or takes `--yes`.

Triggers: FSEvents kicks from the Swift shell (debounced 300 ms, ignoring `.tailbox/` and `*.tbpart`), the engine's own local rescan every 10 s (CLI: 3 s), remote `/wait`, and a full cycle every 60 s.

Crash safety: a crash anywhere leaves at most orphaned `.tbpart` files (ignored, removed after 24 h) and a base that is behind the disk. Because the mtime is on the file before the rename and the file is fsynced before the base records it, a base that is behind only produces "changed on both sides and Same" rows, which update the base without moving bytes.

Ceiling: the full-tree-per-cycle design is fine up to about 300,000 files per drive (a 100k-file tree is about 1.5 MB gzipped and a sub-second walk on local disks). The wizard warns above that, using `/api/remote/size`.

## Where the code departs from the plan above

These came out of implementation and testing. The code is the source of truth.

- `tailbox serve --read-only` needs no root id and refuses writes. The folder picker, the size estimate, and `tailbox ls`/`get` use it on folders that are not drives.
- An explicit share (app toggle or `tailbox share`) initializes its folder; a restart does not.
- The server hides files modified in the last 2 s from `/tree` (`server.Config.Settle`, on for `serve` and `share`, off in tests), so a file a lab job is still writing is never downloaded half-written. The local side has the same rule, and the syncer wakes again when the youngest settling file settles, so a saved file reaches the server about 2.2 s later.
- `POST /delete?recursive=1` moves a whole folder to the server trash. Only the web UI sends it; sync never does.
- Web UI uploads send no `size`; the server uses `Content-Length` as the declared size and refuses a body with neither.
- A helper whose root was replaced or unmounted answers 503 `root_changed`, which the client treats as a disconnect; the reconnect then sees the new `rootId`.
- Every server response carries `X-TailBox`; downloads carry `X-Size`, which the client checks.
- ssh runs with `StrictHostKeyChecking=accept-new`: a new host is trusted on first use, a changed key still fails.
- The helper on the server is `~/.cache/tailbox/bin/tailbox-<version>-<hash>`, so a rebuilt binary is never reused stale. Old helpers are not pruned.
- The mass-delete hold stores the held path list itself, not a hash. Accepted deletes do not count toward the 10-minute window.
- A case-only rename on a case-insensitive volume is a plain rename (the target can only be the same file).
- `online` for a peer is Tailscale's flag or a WireGuard handshake in the last 3 minutes; Tailscale reported `lab-server` offline while data flowed to it.

## Transports (package `core/internal/remote`)

```go
type Remote interface {
    Ping(ctx) (Info, error)
    Init(ctx) (Info, error)
    Tree(ctx, etag string) (TreeResult, error) // ETag, Entries, Opaque, NotModified
    Hash(ctx, path string) (string, error)
    Wait(ctx, etag string) (changed bool, err error)
    List(ctx, dir string) ([]ListEntry, error)
    Download(ctx, path string, w io.Writer, progress func(n int64)) (tree.Entry, error)
    Upload(ctx, path string, mtime int64, r io.Reader, size int64, cond string, progress func(n int64)) (tree.Entry, error)
    Mkdir(ctx, path string) error
    Delete(ctx, path, cond string) error
    Move(ctx, from, to, cond string) error
    Close() error
}
```

One HTTP implementation. Constructors differ only in how they get a base URL and auth:

- `remote.Dir(path)`: for tests, starts an in-process drive server on a temp loopback port.
- `remote.Tailscale(url)`: `https://<peer>.<tailnet>.ts.net:10443`, no token.
- `remote.SSH(spec)`: `spec` is an `~/.ssh/config` alias or `user@host[:port]`, plus optional identity file and remote root path.
  1. `ssh -o BatchMode=yes HOST 'uname -sm; echo $HOME; test -x ~/.cache/tailbox/bin/tailbox-<version> && echo present'`.
  2. If absent, stream the matching helper (`Resources/remote/tailbox-linux-<arch>` or darwin) with `cat > tmp && chmod +x && mv` (atomic).
  3. Start the long-lived process: `ssh -o BatchMode=yes -o ExitOnForwardFailure=yes -o ServerAliveInterval=15 -o ServerAliveCountMax=3 -L 127.0.0.1:<free local port>:<sock> HOST 'exec ~/.cache/tailbox/bin/tailbox-<version> serve --unix <sock> --token-stdin <root>'` where `<sock>` is `/tmp/tailbox-<uid>-<random>.sock`. The engine writes the token and a newline to ssh's stdin.
  4. Poll `GET /ping` through the tunnel until it answers (10 s timeout).
  5. If the ssh process exits, `Remote` calls fail with `ErrDisconnected`, and the drive reconnects with backoff (1 s, 2 s, 5 s, 10 s, 30 s cap).

Large uploads and downloads stream with `io.Copy`. No whole-file buffering.

## Engine control API (`tailbox app`, for the console UI)

Auth: the `tb` cookie (above) or `Authorization: Bearer <token>` (used by the Swift shell for its menu bar polling). Cookie-authenticated mutating requests also require `Origin` to equal the engine's own origin. All JSON.

The Swift shell watches every drive's local root with one FSEvents stream and calls `POST /api/drives/{id}/sync` (debounced 300 ms) on changes. The engine also rescans each local root every 10 s on its own, so the CLI and a shell without FSEvents still converge.

| Method and path | Purpose |
| --- | --- |
| `GET /api/whoami` | `{"mode":"console","version"}` |
| `GET /api/status` | `Status` (below). The UI polls it once per second. |
| `GET /api/discover` | `{"tailscale":TailscaleInfo,"sshHosts":[SSHHost],"peers":[Peer]}`. SSH hosts come from `~/.ssh/config` (Host aliases without wildcards, with HostName, Port, User, IdentityFile). Each is matched to a tailnet peer by IP when possible. Peers come from `tailscale status --json`. Each online peer is probed at `https://<dnsName>:10443/api/v1/ping` (1.5 s timeout) and gets `"tailbox": true` if it answers. |
| `POST /api/test` | Body `{"remote":RemoteSpec}`. Runs the connection steps and returns `{"ok","steps":[{"id","label","ok","ms","detail"}],"home","suggestedPath","hint"}`. Step ids: `tailscale`, `reach`, `ssh`, `helper`, `ping` (ssh) or `tailscale`, `reach`, `ping` (tailscale). `hint` is a plain-language fix for the first failed step. |
| `POST /api/remote/list` | Body `{"remote":RemoteSpec,"path"}` returns one level of remote dirs for the folder picker. |
| `POST /api/remote/size` | Body `{"remote":RemoteSpec,"path"}` returns `{"files","bytes"}` so the wizard can warn before a huge first sync. |
| `POST /api/drives` | Body `{"name","remote":RemoteSpec,"local"}`. `local` defaults to `~/TailBox/<name>`. Creates the folder and starts syncing. Returns the drive. |
| `PATCH /api/drives/{id}` | `{"paused":bool}` or `{"name"}`. |
| `DELETE /api/drives/{id}` | Stops syncing and forgets the base. Never deletes files on either side. |
| `POST /api/drives/{id}/sync` | Runs a cycle now. |
| `POST /api/drives/{id}/reset` | "새로 합치기" after `local_changed` / `remote_changed` / `not_initialized`: discard the base (calling `Init` for `not_initialized`) and run a first sync, which never deletes. |
| `POST /api/drives/{id}/open-trash` | Opens `<local>/.tailbox/trash` in Finder or File Explorer. |
| `POST /api/drives/{id}/confirm-deletes` | `{"accept":bool}`. `false` restores: the deleted side gets the files back from the other side. |
| `POST /api/drives/{id}/speedtest` | Measures RTT (10 pings), download and upload throughput (16 MiB incompressible each way via `/api/v1/speedtest?bytes=` and a PUT to the same path, discarded), and whether the Tailscale path is direct or relayed (`tailscale ping` on the peer IP). Returns `{"rttMs","downMBps","upMBps","path","viaIP","verdict"}`. `verdict` is plain Korean explaining the limiter. |
| `GET /api/share` | `{"enabled","folder","port","allowUsers","public":{"enabled","hasPassword"}}`. The password hash never leaves the engine. |
| `POST /api/share` | `{"enabled","folder","port","allowUsers","public":{"enabled","password"}}`. An empty `password` keeps the stored hash. A new password shorter than 8 characters is a 400. Turning the public link on with no stored hash and no password is a 400. The public link is part of the share, so `enabled:false` turns both off. Returns the same body as `GET`. See "Share doors" below. |
| `POST /api/open` | `{"path"}` opens a folder in Finder (`open`) or File Explorer. Only paths under a drive's local root or the share folder. |
| `POST /api/pick-folder` | Shows the native "choose folder" dialog (`osascript`), returns `{"path"}` or `{"cancelled":true}`. |
| `POST /api/ssh/install-key` | `{"host","port","user","password"}`. Creates `~/.ssh/tailbox_ed25519` if missing, appends its public key to the server's `authorized_keys` using the password once (through `SSH_ASKPASS` pointing at `tailbox askpass`, `SSH_ASKPASS_REQUIRE=force`), and returns the `RemoteSpec` to use from then on. The password is never stored. |
| `GET /api/log?after=N` | Recent activity `{"lines":[{"n","ts","drive","level","msg"}]}`. |

`RemoteSpec`: `{"kind":"ssh","host","port"?,"user"?,"identityFile"?,"path"}` or `{"kind":"tailscale","url","path"}`. `path` is the remote root ("/root/drive" or "/" for a share).

`Status`:

```json
{
  "version": "0.1.0",
  "tailscale": {"running": true, "self": {"name","dnsName","ip","user"}, "error": null},
  "drives": [{
    "id", "name", "local", "remote": RemoteSpec,
    "state": "connecting|syncing|idle|paused|error|needs_attention",
    "message": "plain Korean, one line",
    "lastSync": "RFC3339 or null",
    "files": 0, "bytes": 0,
    "queue": 0,
    "rate": {"up": 0, "down": 0},
    "transfers": [{"path","dir":"up|down","done","total"}],
    "pendingDeletes": {"side":"local|remote","count":0} | null,
    "conflicts": ["relative paths created as conflict copies in the last 24 h"],
    "attention": {"kind":"deletes|local_changed|remote_changed|not_initialized","message"} | null,
    "failures": [{"path","error","retryAt"}],
    "skipped": ["paths not synced: name collisions, symlinks (first 20)"]
  }],
  "share": {"enabled","folder","port","url","allowUsers","error","publicUrl","publicError"}
}
```

`publicUrl` is empty when the public link is off or failed. `publicError` is the reason it failed, or null. A failed public link never stops the tailnet share.

### Share doors

A share is one folder with one or two doors. Each door is a `tailscale.Endpoint{Port, Mount, Funnel}` with its own `server.Server` and its own listener on `127.0.0.1:<random>`.

| Door | Endpoint | Server | URL |
| --- | --- | --- | --- |
| Tailnet | `{Port: share.port (10443), Mount: "/", Funnel: false}` | `Identity: true`, `Allow: allowUsers` | `https://<self dnsName>:<port>/` |
| Public, when on | `{Port: PickFunnel(...), Mount: "/tailbox", Funnel: true}` | `Password: hash`, `ReadOnly: true`, `Prefix: "/tailbox"` | `https://<self dnsName>[:port]/tailbox/`, with no port for 443 |

Both servers serve the same root. The public one refuses every write before it touches the disk, so it never takes `.tailbox/lock` or writes `.tailbox/`.

TailBox adds and removes only its own mount and never changes another handler or a port's Funnel flag that it did not set:

- Every command passes `--set-path`, including `--set-path=/`, because `tailscale serve|funnel --https=<port> off` without it removes every mount on the port.
- A funnel endpoint always goes through `tailscale funnel --bg --https=<port> --set-path=/tailbox <target>`, because `tailscale serve` on a port clears that port's Funnel flag. For the same reason the tailnet door refuses a port with Funnel on.
- The tailnet door refuses a port that holds anything except TailBox's own mounts.
- `PickFunnel` chooses the public port from the node's `funnel-ports` capability (443, 8443 and 10000 when the capability is absent). It prefers a port whose `/tailbox` mount is already TailBox's (left over from a crash), then a port nothing uses, then the lowest port that already has Funnel on and nothing at `/tailbox`. It never picks a port where Funnel is off and another service has a handler, because turning Funnel on there would publish that service.
- The public door needs the node's `funnel` capability. Without it, the door fails with a message that tells the user to allow Funnel for this device in the tailnet's access controls.

`share-serve.json` next to the config maps `<port><mount>` (for example `10443/` or `8443/tailbox`) to the last target TailBox pointed there. A mount whose target is recorded there, or whose target answers with `X-TailBox`, is TailBox's own. A record written before mounts existed is keyed by port alone and means the `/` mount.

The stored config is `share.public: {"enabled", "passwordHash"}`. Changing the password restarts the share, which ends every session.

Config lives in `~/Library/Application Support/TailBox/config.json` on macOS, `~/.config/tailbox/config.json` on Linux and `%AppData%\TailBox\config.json` on Windows. Bases live next to it in `state/<driveId>.json`. Writes are temp-then-rename.

## CLI (the terminal version)

```
tailbox serve [--port N | --unix PATH] [--token-stdin] [--tailscale-identity --allow-user U] ROOT
tailbox share ROOT [--port 10443]        serve ROOT on the tailnet via tailscale serve (Mac or Linux with tailscale)
             [--public]                  also open the public door; the password comes from TAILBOX_PUBLIC_PASSWORD
tailbox sync LOCAL REMOTE [--once] [--yes]
tailbox ls   REMOTE[:PATH]
tailbox get  REMOTE:PATH [LOCAL]
tailbox put  LOCAL REMOTE:PATH
tailbox speedtest REMOTE
tailbox app  --listen ADDR               engine for the Mac app
tailbox version
```

`REMOTE` is `ssh://[user@]host[:port]/abs/path` (or `host:/abs/path` for an ssh alias, like scp) or `https://peer.tailnet.ts.net:10443[/path]`. An `http://127.0.0.1:N` REMOTE (a local `tailbox serve`) sends the token from `TAILBOX_TOKEN`, the variable `tailbox serve` reads. Progress goes to stderr. `sync` keeps running and prints one line per op until Ctrl-C, unless `--once`.

## Build and packaging

`scripts/build.sh` builds, in order: `web/` (Vite, output copied to `core/webdist`), the Go binary for darwin amd64 and arm64 (merged with `lipo`) and for linux amd64 and arm64, the Swift shell for both macOS arches (merged with `lipo`), assembles `dist/TailBox.app`, signs it ad hoc (`codesign -s -`), and writes `dist/TailBox.dmg`. It also writes `dist/TailBox-windows-amd64.zip` and `dist/TailBox-windows-arm64.zip`. Deployment target macOS 13. `CGO_ENABLED=0` everywhere.

## Acceptance predicates

1. `lipo -archs` reports `x86_64 arm64` for `TailBox.app/Contents/MacOS/TailBox` and `Resources/tailbox`. `file` reports ELF x86-64 and ELF aarch64 for the Linux helpers.
2. `cd core && go test ./...` passes, including two-way sync scenarios on temp dirs: create, edit, delete, folder rename (no bytes re-sent), conflict copy, NFD Korean names, mass-delete guard, crash between download and base save.
3. Against the real mltk: a test folder `/root/tailbox-test` syncs both ways through `remote.SSH("mltk")`. Incompressible throughput is at least 80% of the measured 11.6 MB/s link.
4. Share mode on this iMac: `tailscale serve status` shows the new port and leaves the existing 443 and 8443 entries untouched. The web UI lists files with Tailscale identity.
5. Public link on this iMac: `tailscale serve status` shows `/tailbox` added on one Funnel port, and every other handler and Funnel flag is unchanged. From a computer without Tailscale, the link asks for the password, then lists and downloads files and offers no upload or delete. Turning the link off removes only `/tailbox`.
6. The app launches, shows the Astryx console, and the add-drive wizard reaches mltk.
7. The web UI renders and works at iPhone viewport size.

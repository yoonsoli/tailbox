# TailBox web UI

One bundle, two screens. `GET /api/whoami` decides: `console` (the Mac app's WKWebView or the Windows app's Edge window, engine control API) or `files` (a sharing computer's drive server, mostly iPhone Safari). The contract is `docs/DESIGN.md`; its wire types live in `src/api/types.ts`.

The console names things the way the engine's own OS does (Finder or 파일 탐색기, 이 Mac or 이 PC). `src/lib/platform.ts` reads the platform once from the user agent and holds every such term in one table. Add a term there rather than branching in a component. The files screen never knows the host's OS, so it says 컴퓨터.

Built with Astryx (`@astryxdesign/core`, Neutral theme). Run `npx astryx --help` before adding UI.

```sh
export PATH=~/.local/node-v24.18.0-darwin-x64/bin:$PATH
npm install
npm run dev:mock      # both servers faked from mock/plugin.ts, no backend needed
npm run build         # type-check, then build to dist/ (base './', hash routing)
npm test              # pure helpers in src/lib
```

Mock page flags: `?mode=files` (files mode), `?empty=1` (no drives), `?tsoff=1` (Tailscale off). `TAILBOX_MOCK_MODE=files npm run dev:mock` makes files mode the default.

`scripts/screenshots.js` is the screenshot tour. Start a fresh `npm run dev:mock -- --port 5199`, then run it with the Playwright MCP tool `browser_run_code_unsafe` (`filename: web/scripts/screenshots.js`). It writes `web/screenshots/` and returns its behavior checks. `scripts/make-icons.mjs` regenerates the PWA icons.

The tour uploads from `/tmp/tailbox-upload`: `mkdir -p /tmp/tailbox-upload && cd /tmp/tailbox-upload && head -c 40000000 /dev/urandom > 실험데이터_원본.bin && head -c 3000000 /dev/urandom > 회의_녹음.m4a && echo 메모입니다 > 메모.txt`.

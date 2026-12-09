// Page query flags (read from the Referer, so any screen can pick them):
//   ?mode=files   whoami answers files mode (default: TAILBOX_MOCK_MODE or console)
//   ?mode=public  the public link: a login screen, then read-only files.
//                 Password "wrong" is refused, "many" hits the attempt limit.
//   ?funneloff=1  the public link fails because this node may not use Funnel
//   ?empty=1      hide the seeded drives (first-run empty state)
//   ?tsoff=1      Tailscale reported as not running

import type {IncomingMessage, ServerResponse} from 'node:http';
import type {Plugin} from 'vite';
import type {
  DiscoverResponse,
  Drive,
  DriveState,
  ListEntry,
  LogLine,
  RemoteSpec,
  ShareConfig,
  ShareUpdate,
  SpeedtestResult,
  Status,
  TestResult,
  TestStep,
  TestStepId,
} from '../src/api/types.ts';

const MB = 1000 * 1000;
const GB = 1000 * MB;
const NS = 1_000_000n;
const now = () => Date.now();
const iso = (msAgo: number) => new Date(now() - msAgo).toISOString();
const sleep = (ms: number) => new Promise(r => setTimeout(r, ms));


const SELF = {
  name: 'my-macbook',
  dnsName: 'my-macbook.tail3f9a2.ts.net',
  ip: '100.88.12.4',
  user: 'me@github',
};

const MLTK: RemoteSpec = {kind: 'ssh', host: 'mltk', path: '/root/drive'};
const IMAC = 'https://my-imac.tail3f9a2.ts.net:10443';

interface MockDrive extends Drive {
  seeded: boolean;
  createdAt: number;
  busyUntil: number;
}

const startedAt = now();

function seedDrive(d: Partial<MockDrive> & Pick<Drive, 'id' | 'name' | 'remote' | 'state'>): MockDrive {
  return {
    local: `~/TailBox/${d.name}`,
    message: '',
    lastSync: iso(4 * 60_000),
    files: 0,
    bytes: 0,
    queue: 0,
    rate: {up: 0, down: 0},
    transfers: [],
    pendingDeletes: null,
    conflicts: [],
    attention: null,
    failures: [],
    skipped: [],
    seeded: true,
    createdAt: startedAt,
    busyUntil: 0,
    ...d,
  };
}

const drives: MockDrive[] = [
  seedDrive({
    id: 'd1',
    name: '연구실 서버',
    remote: MLTK,
    state: 'syncing',
    files: 3812,
    bytes: 2.41 * GB,
    lastSync: iso(40 * 60_000),
    failures: [
      {path: '실험결과/run-039/events.out.tfevents.1730', error: '서버에서 읽기 권한이 없어요 (permission denied)', retryAt: new Date(startedAt + 5 * 60_000).toISOString()},
      {path: '스크립트/.nfs000000012a', error: '다른 프로그램이 쓰는 중이에요', retryAt: new Date(startedAt + 60_000).toISOString()},
    ],
  }),
  seedDrive({
    id: 'd2',
    name: '논문 자료',
    remote: {kind: 'tailscale', url: IMAC, path: '/'},
    state: 'idle',
    files: 1204,
    bytes: 860 * MB,
    lastSync: iso(3 * 60_000),
    conflicts: ['실험결과/결과표 (conflict my-imac 2026-11-08 1412).xlsx', '메모 (conflict my-macbook 2026-11-08 0931).txt'],
    skipped: ['참고/Readme.md', '데이터 → 외장디스크'],
  }),
  seedDrive({
    id: 'd3',
    name: '데이터셋',
    remote: {kind: 'ssh', host: 'mltk', path: '/root/datasets/coco-ko'},
    state: 'needs_attention',
    message: '이 Mac에서 파일 132개가 한꺼번에 사라졌어요. 서버에서도 지울지 확인해 주세요.',
    files: 412,
    bytes: 18.2 * GB,
    pendingDeletes: {side: 'local', count: 132},
    attention: {kind: 'deletes', message: '이 Mac에서 파일 132개가 한꺼번에 사라졌어요.'},
    lastSync: iso(2 * 3600_000),
  }),
  seedDrive({
    id: 'd6',
    name: '공동 연구',
    remote: {kind: 'ssh', host: 'mltk', path: '/root/projects/diffusion-ko'},
    state: 'needs_attention',
    message: '서버 폴더가 바뀌었어요',
    attention: {
      kind: 'remote_changed',
      message: '서버의 폴더가 다른 폴더로 바뀐 것 같아요(지우고 다시 만들었거나 다른 디스크로 옮김). 그대로 맞추면 이 Mac 파일이 지워질 수 있어서 멈췄어요.',
    },
    files: 640,
    bytes: 3.2 * GB,
    lastSync: iso(3 * 86400_000),
  }),
  seedDrive({
    id: 'd4',
    name: '옛 GPU 서버',
    remote: {kind: 'ssh', host: 'gpu-old', user: 'me', path: '/home/me/work'},
    state: 'error',
    message: '서버에 연결할 수 없어요. 서버가 켜져 있는지, Tailscale이 연결돼 있는지 확인해 주세요.',
    files: 220,
    bytes: 1.1 * GB,
    lastSync: iso(26 * 3600_000),
  }),
  seedDrive({
    id: 'd5',
    name: '발표 자료',
    remote: {kind: 'tailscale', url: IMAC, path: '/발표'},
    state: 'paused',
    message: '일시정지됨',
    files: 58,
    bytes: 1.9 * GB,
    lastSync: iso(5 * 86400_000),
  }),
];

const SYNC_FILES = [
  {path: '실험결과/run-042/metrics.csv', dir: 'down' as const, total: 14 * MB},
  {path: '논문/2026_봄학기_중간보고.pdf', dir: 'up' as const, total: 6.2 * MB},
  {path: '실험결과/run-042/checkpoint_epoch12.pt', dir: 'down' as const, total: 420 * MB},
];

function liveDrive(d: MockDrive): Drive {
  const t = (now() - d.createdAt) / 1000;
  let state: DriveState = d.state;
  if (!d.seeded) {
    state = d.state === 'paused' ? 'paused' : t < 2.5 ? 'connecting' : t < 20 ? 'syncing' : 'idle';
  }
  if (state === 'idle' && d.busyUntil > now()) state = 'syncing';
  const base: Drive = {...d, state};
  if (state === 'syncing') {
    const transfers = SYNC_FILES.map((f, i) => {
      const speed = f.dir === 'down' ? 9.6 * MB : 1.4 * MB;
      const done = Math.min(f.total, ((t * speed + i * 3.3 * MB) % (f.total * 1.15)) | 0);
      return {...f, done};
    });
    base.transfers = transfers;
    base.rate = {down: 9.6 * MB + Math.sin(t) * 0.8 * MB, up: 1.4 * MB + Math.cos(t) * 0.2 * MB};
    base.queue = 37 - (Math.floor(t / 3) % 30);
    base.message = `${base.queue}개 남음`;
  } else if (state === 'connecting') {
    base.message = `${remoteHost(d.remote)}에 연결하는 중…`;
  } else if (state === 'idle') {
    base.message = '최신 상태';
    base.lastSync = d.seeded ? d.lastSync : iso(Math.max(0, (t - 20) * 1000));
  }
  if (state === 'idle' && !d.seeded && t > 20) {
    base.files = 3812;
    base.bytes = 2.41 * GB;
  }
  const {seeded: _s, createdAt: _c, busyUntil: _b, ...wire} = base as MockDrive;
  return wire;
}

const remoteHost = (r: RemoteSpec) => (r.kind === 'ssh' ? r.host : new URL(r.url).hostname.split('.')[0]);

let share: ShareConfig & {url: string} = {
  enabled: false,
  folder: '/Users/me/Documents/공유',
  port: 10443,
  allowUsers: ['me@github'],
  public: {enabled: false, hasPassword: false},
  url: '',
};
let publicLoggedIn = false;

const log: LogLine[] = [];
let logN = 0;
function addLog(drive: string, level: LogLine['level'], msg: string, msAgo = 0) {
  log.push({n: ++logN, ts: iso(msAgo), drive, level, msg});
  if (log.length > 2000) log.shift();
}
[
  ['', 'info', 'TailBox 0.1.0 시작', 600_000],
  ['', 'info', 'Tailscale 연결됨: my-macbook (100.88.12.4)', 598_000],
  ['d1', 'info', 'mltk에 SSH로 연결했어요 (도우미 tailbox-0.1.0, linux/amd64)', 590_000],
  ['d2', 'info', 'my-imac에 연결했어요', 588_000],
  ['d2', 'info', '↓ 실험결과/결과표.xlsx (184 KB)', 400_000],
  ['d2', 'warn', '충돌: 실험결과/결과표.xlsx 양쪽에서 바뀌어 사본을 만들었어요', 399_000],
  ['d3', 'warn', '이 Mac에서 132개 파일이 사라져 삭제를 멈췄어요. 확인이 필요해요', 7_200_000],
  ['d4', 'error', 'gpu-old에 연결하지 못했어요: ssh: connect to host 203.0.113.20 port 22: Operation timed out', 120_000],
  ['d4', 'info', '30초 뒤 다시 연결해요', 119_000],
  ['d1', 'info', '↑ 논문/2026_봄학기_중간보고.pdf (6.2 MB)', 30_000],
].forEach(([d, l, m, ago]) => addLog(d as string, l as LogLine['level'], m as string, ago as number));

let lastTick = now();
function tickLog() {
  if (now() - lastTick < 2500) return;
  lastTick = now();
  const f = SYNC_FILES[logN % SYNC_FILES.length];
  addLog('d1', 'info', `${f.dir === 'down' ? '↓' : '↑'} ${f.path} (${(f.total / MB).toFixed(1)} MB)`);
}

const discover: DiscoverResponse = {
  tailscale: {running: true, self: SELF, error: null},
  sshHosts: [
    {
      alias: 'mltk',
      hostName: '100.64.0.10',
      port: 2222,
      user: 'root',
      identityFile: '~/.ssh/id_ed25519',
      peer: {name: 'lab-server', online: true},
    },
    {alias: 'gpu-old', hostName: '203.0.113.20', port: 22, user: 'me', peer: null},
  ],
  peers: [
    {name: 'my-imac', dnsName: 'my-imac.tail3f9a2.ts.net', ip: '100.101.7.22', os: 'macOS', online: true, tailbox: true},
    {name: 'lab-server', dnsName: 'lab-server.tail3f9a2.ts.net', ip: '100.64.0.10', os: 'linux', online: true, tailbox: false},
    {name: 'lab-macmini', dnsName: 'lab-macmini.tail3f9a2.ts.net', ip: '100.92.40.8', os: 'macOS', online: false, tailbox: true},
    {name: 'my-iphone', dnsName: 'my-iphone.tail3f9a2.ts.net', ip: '100.70.3.19', os: 'iOS', online: true, tailbox: false},
  ],
};

const keyInstalled = new Set<string>();

const STEP_LABELS: Record<TestStepId, string> = {
  tailscale: 'Tailscale',
  reach: '서버 도달',
  ssh: 'SSH 로그인',
  helper: '도우미 실행',
  ping: '응답',
};

function runTest(remote: RemoteSpec): TestResult {
  const ids: TestStepId[] = remote.kind === 'ssh' ? ['tailscale', 'reach', 'ssh', 'helper', 'ping'] : ['tailscale', 'reach', 'ping'];
  const host = remote.kind === 'ssh' ? remote.host : remoteHost(remote);
  let failAt: TestStepId | null = null;
  let hint = '';
  let failDetail = '';
  if (/offline|lab-macmini|10\.0\./.test(host)) {
    failAt = 'reach';
    failDetail = '3초 동안 응답이 없어요';
    hint = '서버가 꺼져 있거나 Tailscale에 로그인돼 있지 않아요. 서버 쪽 Tailscale이 켜져 있는지 확인해 주세요.';
  } else if (remote.kind === 'ssh' && host !== 'mltk' && host !== '100.64.0.10' && !keyInstalled.has(host)) {
    failAt = 'ssh';
    failDetail = 'Permission denied (publickey,password)';
    hint = '서버가 이 Mac의 SSH 키를 아직 몰라요. 비밀번호로 한 번만 로그인하면 TailBox가 키를 대신 설치해 드려요.';
  }
  const steps: TestStep[] = [];
  for (const id of ids) {
    const ok = id !== failAt;
    const ms = {tailscale: 3, reach: 18, ssh: 412, helper: 236, ping: 9}[id];
    steps.push({
      id,
      label: STEP_LABELS[id],
      ok,
      ms: ok ? ms : 3000,
      detail: ok
        ? {
            tailscale: '켜져 있어요 (my-macbook)',
            reach: remote.kind === 'ssh' && host === 'mltk' ? 'lab-server · 직접 연결' : '직접 연결',
            ssh: `${remote.kind === 'ssh' ? remote.user ?? 'root' : ''}@${host} 로그인 성공`,
            helper: 'tailbox-0.1.0 (linux/amd64) 업로드 후 실행',
            ping: 'tailbox 0.1.0 응답',
          }[id]
        : failDetail,
    });
    if (!ok) break;
  }
  const user = remote.kind === 'ssh' ? remote.user ?? (host === 'mltk' ? 'root' : 'me') : '';
  const home = remote.kind === 'tailscale' ? '/' : user === 'root' ? '/root' : `/home/${user}`;
  return {
    ok: failAt === null,
    steps,
    home,
    suggestedPath: remote.kind === 'tailscale' ? '/' : host === 'mltk' ? '/root/drive' : `${home}/drive`,
    hint,
  };
}

const REMOTE_DIRS: Record<string, string[]> = {
  '/': ['root', 'home', 'data', 'opt'],
  '/root': ['drive', 'datasets', 'projects', 'miniconda3', '.cache'],
  '/root/drive': ['논문', '실험결과', '발표자료', '스크립트'],
  '/root/drive/실험결과': ['run-040', 'run-041', 'run-042'],
  '/root/datasets': ['coco-ko', 'imagenet-subset', 'aihub-음성'],
  '/root/projects': ['tailbox-test', 'diffusion-ko', 'llm-eval'],
  '/home/me': ['drive', 'work', 'notebooks'],
};
const SHARE_DIRS: Record<string, string[]> = {
  '/': ['논문', '발표', '사진', '연구노트'],
  '/논문': ['2026 봄', '2025 가을'],
};
const SIZES: Record<string, [number, number]> = {
  '/root/drive': [3812, 2.41 * GB],
  '/root': [412_903, 241 * GB],
  '/root/datasets': [1_204_331, 182 * GB],
  '/root/projects': [18_220, 12.7 * GB],
  '/': [1204, 860 * MB],
};

function remoteList(remote: RemoteSpec, path: string): {path: string; entries: ListEntry[]} {
  const table = remote.kind === 'tailscale' ? SHARE_DIRS : REMOTE_DIRS;
  const names = table[path] ?? [];
  return {path, entries: names.map(name => ({name, t: 'd' as const, m: Number(BigInt(now() - 86400_000) * NS)}))};
}

function remoteSize(path: string): {files: number; bytes: number} {
  const known = SIZES[path];
  if (known) return {files: known[0], bytes: known[1]};
  const h = [...path].reduce((a, c) => (a * 31 + c.charCodeAt(0)) >>> 0, 7);
  return {files: 40 + (h % 3000), bytes: (h % 9000) * MB + 120 * MB};
}

function speedtest(d: MockDrive): SpeedtestResult {
  if (d.remote.kind === 'ssh')
    return {
      rttMs: 6.2,
      downMBps: 11.3,
      upMBps: 11.1,
      path: 'direct',
      viaIP: '100.64.0.10:41641',
      verdict: '직접 연결이고 지연도 낮아요. 서버 쪽 네트워크(약 100 Mbit/s)가 상한이라 이보다 빨라지기는 어려워요.',
    };
  return {
    rttMs: 48.5,
    downMBps: 3.1,
    upMBps: 2.8,
    path: 'relay',
    viaIP: 'DERP(tok)',
    verdict: 'Tailscale이 릴레이 서버(DERP)를 거치고 있어 느려요. 두 Mac이 같은 네트워크에 있거나 방화벽이 UDP를 막지 않으면 직접 연결로 바뀌어 빨라져요.',
  };
}


interface Node {
  t: 'f' | 'd';
  s: number;
  m: number;
}
const tree = new Map<string, Node>();
const day = 86400_000;
const seedFiles: Array<[string, number, number]> = [
  ['논문', -1, 2 * day],
  ['논문/2026_봄학기_중간보고.pdf', 2.3 * MB, 2 * day],
  ['논문/참고문헌.bib', 48_000, 9 * day],
  ['논문/초록_최종_진짜최종.docx', 182_000, 1 * day],
  ['사진', -1, 4 * day],
  ['사진/연구실_회식.jpg', 3.4 * MB, 4 * day],
  ['사진/포스터_초안.png', 1.2 * MB, 6 * day],
  ['사진/학회_발표_현장.jpg', 4.1 * MB, 30 * day],
  ['실험결과', -1, 3600_000],
  ['실험결과/run-041', -1, 3 * day],
  ['실험결과/run-041/metrics.csv', 14 * MB, 3 * day],
  ['실험결과/결과표.xlsx', 184_000, 3600_000],
  ['발표자료.key', 48 * MB, 12 * day],
  ['연구노트.md', 9_400, 600_000],
  ['회의록_11월.txt', 3_100, 2 * 3600_000],
];
for (const [p, s, ago] of seedFiles) tree.set(p, {t: s < 0 ? 'd' : 'f', s: Math.max(0, s), m: now() - ago});

const children = (dir: string) =>
  [...tree.entries()]
    .filter(([p]) => (dir ? p.startsWith(dir + '/') && !p.slice(dir.length + 1).includes('/') : !p.includes('/')))
    .map(([p, n]) => ({name: p.split('/').pop()!, t: n.t, s: n.t === 'f' ? n.s : undefined, m: Number(BigInt(Math.round(n.m)) * NS)}))
    .sort((a, b) => (a.t === b.t ? a.name.localeCompare(b.name, 'ko') : a.t === 'd' ? -1 : 1));

function imageSVG(name: string) {
  const hue = [...name].reduce((a, c) => a + c.charCodeAt(0), 0) % 360;
  return `<svg xmlns="http://www.w3.org/2000/svg" width="1200" height="800" viewBox="0 0 1200 800"><defs><linearGradient id="g" x1="0" y1="0" x2="1" y2="1"><stop offset="0" stop-color="hsl(${hue},55%,62%)"/><stop offset="1" stop-color="hsl(${(hue + 60) % 360},50%,38%)"/></linearGradient></defs><rect width="1200" height="800" fill="url(#g)"/><circle cx="880" cy="250" r="110" fill="rgba(255,255,255,.35)"/><path d="M0 640 L320 380 L560 600 L760 450 L1200 720 L1200 800 L0 800Z" fill="rgba(0,0,0,.25)"/><text x="60" y="740" font-family="-apple-system, sans-serif" font-size="56" fill="white">${name}</text></svg>`;
}


function json(res: ServerResponse, status: number, body: unknown) {
  res.statusCode = status;
  res.setHeader('Content-Type', 'application/json; charset=utf-8');
  res.end(JSON.stringify(body));
}
const fail = (res: ServerResponse, status: number, error: string, code = 'error') => json(res, status, {error, code});

async function readJSON(req: IncomingMessage): Promise<any> {
  const chunks: Buffer[] = [];
  for await (const c of req) chunks.push(c as Buffer);
  const text = Buffer.concat(chunks).toString('utf8');
  return text ? JSON.parse(text) : {};
}

function pageFlags(req: IncomingMessage) {
  const ref = req.headers.referer ?? '';
  const q = ref.includes('?') ? new URLSearchParams(ref.slice(ref.indexOf('?') + 1).split('#')[0]) : new URLSearchParams();
  return {
    mode: q.get('mode') ?? process.env.TAILBOX_MOCK_MODE ?? 'console',
    empty: q.get('empty') === '1',
    tsoff: q.get('tsoff') === '1',
    funneloff: q.get('funneloff') === '1',
  };
}

async function engineRoute(req: IncomingMessage, res: ServerResponse, url: URL) {
  const flags = pageFlags(req);
  const path = url.pathname;
  const method = req.method ?? 'GET';
  const driveMatch = path.match(/^\/api\/drives\/([^/]+)(?:\/(sync|reset|open-trash|confirm-deletes|speedtest))?$/);

  if (path === '/api/status') {
    tickLog();
    const status: Status = {
      version: '0.1.0',
      tailscale: flags.tsoff
        ? {running: false, self: null, error: 'Tailscale이 실행 중이 아니에요'}
        : {running: true, self: SELF, error: null},
      drives: drives.filter(d => !(flags.empty && d.seeded)).map(liveDrive),
      share: {
        enabled: share.enabled,
        folder: share.folder,
        port: share.port,
        allowUsers: share.allowUsers,
        url: share.enabled ? share.url : '',
        error: null,
        publicUrl: share.public.enabled && !flags.funneloff ? `https://${SELF.dnsName}:8443/tailbox/` : '',
        publicError:
          share.public.enabled && flags.funneloff
            ? '이 Mac은 Funnel을 쓸 수 없어요. Tailscale 관리 화면의 Access controls에서 이 기기에 funnel 속성을 허용해 주세요'
            : null,
      },
    };
    return json(res, 200, status);
  }
  if (path === '/api/discover') {
    await sleep(700);
    return json(res, 200, flags.tsoff ? {...discover, tailscale: {running: false, self: null, error: 'Tailscale이 실행 중이 아니에요'}, peers: []} : discover);
  }
  if (path === '/api/test' && method === 'POST') {
    const {remote} = await readJSON(req);
    await sleep(1400);
    return json(res, 200, runTest(remote));
  }
  if (path === '/api/ssh/install-key' && method === 'POST') {
    const body = await readJSON(req);
    await sleep(1600);
    if (body.password === 'wrong') return fail(res, 401, '비밀번호가 맞지 않아요. 다시 입력해 주세요.', 'auth');
    keyInstalled.add(body.host);
    addLog('', 'info', `${body.user ?? ''}@${body.host}에 TailBox 키를 설치했어요`);
    return json(res, 200, {kind: 'ssh', host: body.host, port: body.port, user: body.user, identityFile: '~/.ssh/tailbox_ed25519', path: ''});
  }
  if (path === '/api/remote/list' && method === 'POST') {
    const {remote, path: p} = await readJSON(req);
    await sleep(250);
    return json(res, 200, remoteList(remote, p));
  }
  if (path === '/api/remote/size' && method === 'POST') {
    const {path: p} = await readJSON(req);
    await sleep(900);
    return json(res, 200, remoteSize(p));
  }
  if (path === '/api/drives' && method === 'POST') {
    const body = await readJSON(req);
    const d: MockDrive = {
      ...seedDrive({id: `n${now()}`, name: body.name, remote: body.remote, state: 'connecting'}),
      local: body.local || `~/TailBox/${body.name}`,
      lastSync: null,
      seeded: false,
      createdAt: now(),
    };
    drives.unshift(d);
    addLog(d.id, 'info', `드라이브를 추가했어요: ${d.name} → ${d.local}`);
    return json(res, 200, liveDrive(d));
  }
  if (driveMatch) {
    const d = drives.find(x => x.id === decodeURIComponent(driveMatch[1]));
    if (!d) return fail(res, 404, '드라이브를 찾을 수 없어요', 'not_found');
    const action = driveMatch[2];
    if (!action && method === 'PATCH') {
      const body = await readJSON(req);
      if (typeof body.paused === 'boolean') {
        d.state = body.paused ? 'paused' : 'idle';
        d.message = body.paused ? '일시정지됨' : '최신 상태';
        if (!body.paused) d.busyUntil = now() + 4000;
        addLog(d.id, 'info', body.paused ? '동기화를 일시정지했어요' : '동기화를 다시 시작했어요');
      }
      if (typeof body.name === 'string') d.name = body.name;
      return json(res, 200, liveDrive(d));
    }
    if (!action && method === 'DELETE') {
      drives.splice(drives.indexOf(d), 1);
      addLog('', 'info', `연결을 해제했어요: ${d.name} (파일은 그대로 남아 있어요)`);
      return json(res, 200, {});
    }
    if (action === 'sync') {
      if (d.state === 'error') {
        d.state = 'connecting';
        setTimeout(() => {
          d.state = 'error';
        }, 2500);
      } else d.busyUntil = now() + 4000;
      addLog(d.id, 'info', '지금 동기화 요청');
      return json(res, 200, {});
    }
    if (action === 'reset') {
      d.attention = null;
      d.state = 'idle';
      d.message = '최신 상태';
      d.lastSync = iso(0);
      d.busyUntil = now() + 5000;
      addLog(d.id, 'info', '기준점을 버리고 양쪽을 새로 합쳐요 (아무것도 지우지 않아요)');
      return json(res, 200, {});
    }
    if (action === 'open-trash') {
      addLog(d.id, 'info', `Finder에서 열기: ${d.local}/.tailbox/trash`);
      return json(res, 200, {});
    }
    if (action === 'confirm-deletes') {
      const {accept} = await readJSON(req);
      addLog(d.id, 'info', accept ? `서버에서도 ${d.pendingDeletes?.count}개 파일을 지웠어요 (서버 휴지통)` : `${d.pendingDeletes?.count}개 파일을 서버에서 되살려요`);
      d.pendingDeletes = null;
      d.attention = null;
      d.state = 'idle';
      d.message = '최신 상태';
      d.lastSync = iso(0);
      d.busyUntil = now() + 3000;
      return json(res, 200, {});
    }
    if (action === 'speedtest') {
      await sleep(2600);
      return json(res, 200, speedtest(d));
    }
  }
  if (path === '/api/share') {
    const reply = () => {
      const {url: _url, ...config} = share;
      return config;
    };
    if (method === 'GET') return json(res, 200, reply());
    const body = (await readJSON(req)) as ShareUpdate;
    const pw = body.public.password;
    if (pw && [...pw].length < 8) return fail(res, 400, '비밀번호는 8자 이상이어야 해요', 'bad_request');
    const hasPassword = share.public.hasPassword || !!pw;
    const publicOn = body.enabled && body.public.enabled;
    if (publicOn && !hasPassword) return fail(res, 400, '공개 링크에 쓸 비밀번호를 정해 주세요', 'bad_request');
    await sleep(900);
    share = {...body, public: {enabled: publicOn, hasPassword}, url: body.enabled ? `https://${SELF.dnsName}:${body.port}/` : ''};
    addLog('', 'info', body.enabled ? `공유를 켰어요: ${body.folder} → ${share.url}` : '공유를 껐어요');
    return json(res, 200, reply());
  }
  if (path === '/api/open') {
    const {path: p} = await readJSON(req);
    addLog('', 'info', `Finder에서 열기: ${p}`);
    return json(res, 200, {});
  }
  if (path === '/api/pick-folder') {
    await sleep(500);
    return json(res, 200, {path: '/Users/me/Documents/연구'});
  }
  if (path === '/api/log') {
    const after = Number(url.searchParams.get('after') ?? 0);
    return json(res, 200, {lines: log.filter(l => l.n > after)});
  }
  return fail(res, 404, '없는 API예요', 'not_found');
}

async function filesRoute(req: IncomingMessage, res: ServerResponse, url: URL) {
  const op = url.pathname.slice('/api/v1/'.length);
  const p = url.searchParams.get('path') ?? '';
  const method = req.method ?? 'GET';

  if (op === 'ping')
    return json(res, 200, {app: 'tailbox', version: '0.1.0', rootId: 'mock-root', name: 'my-imac', os: 'darwin', arch: 'arm64', user: 'me@github'});
  if (op === 'list') {
    await sleep(180);
    if (p && tree.get(p)?.t !== 'd') return fail(res, 404, '폴더를 찾을 수 없어요', 'not_found');
    return json(res, 200, {path: p, entries: children(p)});
  }
  if (op === 'file' && method === 'GET') {
    const n = tree.get(p);
    if (!n || n.t !== 'f') return fail(res, 404, '파일을 찾을 수 없어요', 'not_found');
    const name = p.split('/').pop()!;
    if (url.searchParams.get('dl') === '1')
      res.setHeader('Content-Disposition', `attachment; filename*=UTF-8''${encodeURIComponent(name)}`);
    res.setHeader('X-Mtime', String(BigInt(Math.round(n.m)) * NS));
    if (/\.(jpe?g|png|gif|webp)$/i.test(name)) {
      res.setHeader('Content-Type', 'image/svg+xml');
      return res.end(imageSVG(name));
    }
    res.setHeader('Content-Type', 'text/plain; charset=utf-8');
    return res.end(`TailBox 목업 파일: ${p}\n`);
  }
  if (op === 'file' && method === 'PUT') {
    if (url.searchParams.get('if') === 'absent' && tree.has(p)) {
      const n = tree.get(p)!;
      return json(res, 409, {error: '같은 이름의 파일이 이미 있어요', code: 'precondition', current: {p, t: n.t, s: n.s}});
    }
    const mtimeNs = BigInt(url.searchParams.get('mtime') ?? '0');
    let size = 0;
    // Read at ~6 MB/s so upload progress is visible on loopback.
    await new Promise<void>((resolve, reject) => {
      req.on('data', (chunk: Buffer) => {
        size += chunk.length;
        req.pause();
        setTimeout(() => req.resume(), Math.max(4, (chunk.length / (6 * MB)) * 1000));
      });
      req.on('end', () => resolve());
      req.on('error', reject);
    });
    const parts = p.split('/');
    for (let i = 1; i < parts.length; i++) {
      const dir = parts.slice(0, i).join('/');
      if (!tree.has(dir)) tree.set(dir, {t: 'd', s: 0, m: now()});
    }
    const m = Number(mtimeNs / NS) || now();
    tree.set(p, {t: 'f', s: size, m});
    return json(res, 200, {p, t: 'f', s: size, m: Number(mtimeNs)});
  }
  if (op === 'mkdir' && method === 'POST') {
    if (tree.get(p)?.t === 'f') return fail(res, 409, '같은 이름의 파일이 있어요', 'exists');
    tree.set(p, {t: 'd', s: 0, m: now()});
    return json(res, 200, {});
  }
  if (op === 'delete' && method === 'POST') {
    for (const k of [...tree.keys()]) if (k === p || k.startsWith(p + '/')) tree.delete(k);
    return json(res, 200, {});
  }
  if (op === 'move' && method === 'POST') {
    const from = url.searchParams.get('from') ?? '';
    const to = url.searchParams.get('to') ?? '';
    if (tree.has(to)) return fail(res, 409, '같은 이름이 이미 있어요', 'exists');
    if (!tree.has(from)) return fail(res, 404, '원본을 찾을 수 없어요', 'not_found');
    for (const [k, v] of [...tree.entries()]) {
      if (k === from || k.startsWith(from + '/')) {
        tree.delete(k);
        tree.set(to + k.slice(from.length), v);
      }
    }
    return json(res, 200, {});
  }
  return fail(res, 404, '없는 API예요', 'not_found');
}

function whoami(mode: string) {
  const name = 'my-imac';
  if (mode === 'public')
    return publicLoggedIn ? {mode: 'files', name, user: '', readOnly: true, canLogout: true} : {mode: 'login', name};
  if (mode === 'files') return {mode: 'files', name, user: 'me@github', readOnly: false, canLogout: false};
  return {mode: 'console', version: '0.1.0'};
}

async function loginRoute(req: IncomingMessage, res: ServerResponse, url: URL) {
  if (url.pathname === '/api/logout') {
    publicLoggedIn = false;
    return json(res, 200, {ok: true});
  }
  const {password} = await readJSON(req);
  await sleep(400);
  if (password === 'many') return fail(res, 429, '비밀번호를 너무 여러 번 틀렸어요. 1분 뒤에 다시 해 주세요', 'too_many_attempts');
  if (password === 'wrong') return fail(res, 401, '비밀번호가 맞지 않아요', 'wrong_password');
  publicLoggedIn = true;
  return json(res, 200, {ok: true});
}

export function mockApi(): Plugin {
  return {
    name: 'tailbox-mock-api',
    configureServer(server) {
      server.middlewares.use((req, res, next) => {
        const url = new URL(req.url ?? '/', 'http://mock');
        if (!url.pathname.startsWith('/api/')) return next();
        const handle =
          url.pathname === '/api/whoami'
            ? async () => json(res, 200, whoami(pageFlags(req).mode))
            : url.pathname === '/api/login' || url.pathname === '/api/logout'
              ? () => loginRoute(req, res, url)
              : url.pathname.startsWith('/api/v1/')
                ? () => filesRoute(req, res, url)
                : () => engineRoute(req, res, url);
        handle().catch(e => fail(res, 500, String(e)));
      });
    },
  };
}

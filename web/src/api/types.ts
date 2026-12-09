
export type Whoami =
  | {mode: 'console'; version?: string}
  | {mode: 'login'; name: string}
  | {mode: 'files'; name: string; user: string; readOnly: boolean; canLogout: boolean};

export interface ApiError {
  error: string;
  code?: string;
}


export type Kind = 'f' | 'd';

export interface Entry {
  p: string;
  t: Kind;
  s?: number;
  /** unix nanoseconds */
  m?: number;
}

export interface ListEntry {
  name: string;
  t: Kind;
  s?: number;
  /** unix nanoseconds */
  m?: number;
}

export interface ListResponse {
  path: string;
  entries: ListEntry[];
}


export type RemoteSpec =
  | {
      kind: 'ssh';
      host: string;
      port?: number;
      user?: string;
      identityFile?: string;
      path: string;
    }
  | {kind: 'tailscale'; url: string; path: string};

export type DriveState =
  | 'connecting'
  | 'syncing'
  | 'idle'
  | 'paused'
  | 'error'
  | 'needs_attention';

export interface Transfer {
  path: string;
  dir: 'up' | 'down';
  done: number;
  total: number;
}

export interface PendingDeletes {
  side: 'local' | 'remote';
  count: number;
}

export type AttentionKind = 'deletes' | 'local_changed' | 'remote_changed' | 'not_initialized';

export interface Attention {
  kind: AttentionKind;
  message: string;
}

export interface SyncFailure {
  path: string;
  error: string;
  /** RFC3339 */
  retryAt: string;
}

export interface Drive {
  id: string;
  name: string;
  local: string;
  remote: RemoteSpec;
  state: DriveState;
  message: string;
  lastSync: string | null;
  files: number;
  bytes: number;
  queue: number;
  /** bytes per second */
  rate: {up: number; down: number};
  transfers: Transfer[];
  pendingDeletes: PendingDeletes | null;
  conflicts: string[];
  attention: Attention | null;
  failures: SyncFailure[];
  /** paths not synced: name collisions, symlinks (first 20) */
  skipped: string[];
}

export interface TailscaleSelf {
  name: string;
  dnsName: string;
  ip: string;
  user: string;
}

export interface TailscaleInfo {
  running: boolean;
  self: TailscaleSelf | null;
  error: string | null;
}

export interface ShareStatus {
  enabled: boolean;
  folder: string;
  port: number;
  url: string;
  allowUsers: string[];
  error: string | null;
  /** public link through Funnel; empty when it is off or failed */
  publicUrl: string;
  publicError: string | null;
}

export interface Status {
  version: string;
  tailscale: TailscaleInfo;
  drives: Drive[];
  share: ShareStatus;
}

export interface SSHHost {
  alias: string;
  hostName: string;
  port: number;
  user: string;
  identityFile?: string;
  /** tailnet peer whose IP matches hostName, when one does */
  peer: {name: string; online: boolean} | null;
}

export interface Peer {
  name: string;
  dnsName: string;
  ip: string;
  os: string;
  online: boolean;
  /** answered https://<dnsName>:10443/api/v1/ping */
  tailbox: boolean;
}

export interface DiscoverResponse {
  tailscale: TailscaleInfo;
  sshHosts: SSHHost[];
  peers: Peer[];
}

export type TestStepId = 'tailscale' | 'reach' | 'ssh' | 'helper' | 'ping';

export interface TestStep {
  id: TestStepId;
  label: string;
  ok: boolean;
  ms: number;
  detail: string;
}

export interface TestResult {
  ok: boolean;
  steps: TestStep[];
  home: string;
  suggestedPath: string;
  hint: string;
}

export interface RemoteSize {
  files: number;
  bytes: number;
}

export interface SpeedtestResult {
  rttMs: number;
  downMBps: number;
  upMBps: number;
  path: 'direct' | 'relay';
  viaIP: string;
  verdict: string;
}

export interface ShareConfig {
  enabled: boolean;
  folder: string;
  port: number;
  allowUsers: string[];
  public: {enabled: boolean; hasPassword: boolean};
}

/** POST /api/share. An empty password keeps the one already set. */
export type ShareUpdate = Omit<ShareConfig, 'public'> & {public: {enabled: boolean; password: string}};

export interface LogLine {
  n: number;
  ts: string;
  /** drive id, or empty for engine-wide lines */
  drive: string;
  level: 'info' | 'warn' | 'error';
  msg: string;
}

export interface InstallKeyRequest {
  host: string;
  port?: number;
  user?: string;
  password: string;
}

export type PickFolderResponse = {path: string} | {cancelled: true};

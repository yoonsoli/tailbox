import type {
  DiscoverResponse,
  Drive,
  Entry,
  InstallKeyRequest,
  ListResponse,
  LogLine,
  PickFolderResponse,
  RemoteSize,
  RemoteSpec,
  ShareConfig,
  ShareUpdate,
  SpeedtestResult,
  Status,
  TestResult,
  Whoami,
} from './types';

export class ApiRequestError extends Error {
  readonly status: number;
  readonly code: string | undefined;
  constructor(message: string, status: number, code?: string) {
    super(message);
    this.status = status;
    this.code = code;
  }
}

async function request<T>(method: string, url: string, body?: unknown): Promise<T> {
  let res: Response;
  try {
    res = await fetch(url, {
      method,
      credentials: 'same-origin',
      headers: body === undefined ? undefined : {'Content-Type': 'application/json'},
      body: body === undefined ? undefined : JSON.stringify(body),
    });
  } catch {
    throw new ApiRequestError('연결할 수 없어요. 네트워크를 확인해 주세요.', 0);
  }
  const text = await res.text();
  const data: unknown = text ? safeJSON(text) : null;
  if (!res.ok) {
    const err = data as {error?: string; code?: string} | null;
    throw new ApiRequestError(err?.error || `요청이 실패했어요 (${res.status})`, res.status, err?.code);
  }
  return data as T;
}

function safeJSON(text: string): unknown {
  try {
    return JSON.parse(text);
  } catch {
    return null;
  }
}

const get = <T>(url: string) => request<T>('GET', url);
const post = <T>(url: string, body: unknown = {}) => request<T>('POST', url, body);

export const errorMessage = (e: unknown) =>
  e instanceof Error ? e.message : '알 수 없는 오류가 났어요.';

export const whoami = () => get<Whoami>('api/whoami');
export const login = (password: string) => post<unknown>('api/login', {password});
export const logout = () => post<unknown>('api/logout');

export const engine = {
  status: () => get<Status>('api/status'),
  discover: () => get<DiscoverResponse>('api/discover'),
  test: (remote: RemoteSpec) => post<TestResult>('api/test', {remote}),
  remoteList: (remote: RemoteSpec, path: string) =>
    post<ListResponse>('api/remote/list', {remote, path}),
  remoteSize: (remote: RemoteSpec, path: string) =>
    post<RemoteSize>('api/remote/size', {remote, path}),
  createDrive: (body: {name: string; remote: RemoteSpec; local?: string}) =>
    post<Drive>('api/drives', body),
  patchDrive: (id: string, body: {paused: boolean} | {name: string}) =>
    request<Drive>('PATCH', `api/drives/${encodeURIComponent(id)}`, body),
  deleteDrive: (id: string) => request<unknown>('DELETE', `api/drives/${encodeURIComponent(id)}`),
  sync: (id: string) => post<unknown>(`api/drives/${encodeURIComponent(id)}/sync`),
  reset: (id: string) => post<unknown>(`api/drives/${encodeURIComponent(id)}/reset`),
  openTrash: (id: string) => post<unknown>(`api/drives/${encodeURIComponent(id)}/open-trash`),
  confirmDeletes: (id: string, accept: boolean) =>
    post<unknown>(`api/drives/${encodeURIComponent(id)}/confirm-deletes`, {accept}),
  speedtest: (id: string) => post<SpeedtestResult>(`api/drives/${encodeURIComponent(id)}/speedtest`),
  getShare: () => get<ShareConfig>('api/share'),
  setShare: (body: ShareUpdate) => post<ShareConfig>('api/share', body),
  open: (path: string) => post<unknown>('api/open', {path}),
  pickFolder: () => post<PickFolderResponse>('api/pick-folder'),
  installKey: (body: InstallKeyRequest) => post<RemoteSpec>('api/ssh/install-key', body),
  log: (after: number) => get<{lines: LogLine[]}>(`api/log?after=${after}`),
};

const q = (path: string) => encodeURIComponent(path);

export const files = {
  list: (path: string) => get<ListResponse>(`api/v1/list?path=${q(path)}`),
  fileURL: (path: string, download = false) =>
    `api/v1/file?path=${q(path)}${download ? '&dl=1' : ''}`,
  mkdir: (path: string) => post<unknown>(`api/v1/mkdir?path=${q(path)}`),
  // recursive=1: a folder deleted in the web UI goes to the server trash whole.
  remove: (path: string) => post<unknown>(`api/v1/delete?path=${q(path)}&recursive=1`),
  move: (from: string, to: string) => post<unknown>(`api/v1/move?from=${q(from)}&to=${q(to)}`),

  /** XHR rather than fetch because fetch has no upload progress. */
  upload(path: string, file: File, onProgress: (sent: number) => void) {
    const xhr = new XMLHttpRequest();
    const mtimeNs = BigInt(file.lastModified) * 1_000_000n;
    const done = new Promise<Entry>((resolve, reject) => {
      xhr.upload.onprogress = e => onProgress(e.loaded);
      xhr.onload = () => {
        const data = safeJSON(xhr.responseText) as (Entry & {error?: string; code?: string}) | null;
        if (xhr.status >= 200 && xhr.status < 300 && data) resolve(data);
        else
          reject(
            new ApiRequestError(data?.error || `올리지 못했어요 (${xhr.status})`, xhr.status, data?.code),
          );
      };
      xhr.onerror = () => reject(new ApiRequestError('연결이 끊겨 올리지 못했어요.', 0));
      xhr.onabort = () => reject(new ApiRequestError('취소했어요.', 0, 'aborted'));
    });
    // if=absent: never overwrite a file someone else put there meanwhile.
    xhr.open('PUT', `api/v1/file?path=${q(path)}&mtime=${mtimeNs}&if=absent`);
    xhr.withCredentials = true;
    xhr.send(file);
    return {done, abort: () => xhr.abort()};
  },
};

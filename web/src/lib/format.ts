import type {RemoteSpec} from '../api/types';
import {terms} from './platform.ts';

const UNITS = ['B', 'KB', 'MB', 'GB', 'TB'];

export function formatBytes(n: number): string {
  let v = n;
  let i = 0;
  while (v >= 1000 && i < UNITS.length - 1) {
    v /= 1000;
    i++;
  }
  const digits = i === 0 || v >= 100 ? 0 : 1;
  return `${v.toFixed(digits)} ${UNITS[i]}`;
}

export const formatRate = (bytesPerSec: number) => `${formatBytes(bytesPerSec)}/s`;

export const formatCount = (n: number) => n.toLocaleString('ko-KR');

export function formatDuration(seconds: number): string {
  if (seconds < 60) return '1분 이내';
  const minutes = Math.round(seconds / 60);
  if (minutes < 60) return `약 ${minutes}분`;
  const hours = Math.floor(minutes / 60);
  const rest = minutes % 60;
  if (hours >= 24) return `약 ${Math.round(hours / 24)}일`;
  return rest === 0 ? `약 ${hours}시간` : `약 ${hours}시간 ${rest}분`;
}

export const LINK_BYTES_PER_SEC = 11 * 1000 * 1000;

export function peerNameFromURL(url: string): string {
  try {
    return new URL(url).hostname.split('.')[0];
  } catch {
    return url;
  }
}

export function remoteLabel(r: RemoteSpec): string {
  if (r.kind === 'tailscale') return `${peerNameFromURL(r.url)}:${r.path}`;
  return `${r.host}:${r.path}`;
}

export function sshAddress(user: string | undefined, host: string, port: number | undefined): string {
  return `${user ? `${user}@` : ''}${host}${port && port !== 22 ? `:${port}` : ''}`;
}

export function joinPath(dir: string, name: string): string {
  return dir ? `${dir}/${name}` : name;
}

export function parentPath(path: string): string {
  const i = path.lastIndexOf('/');
  return i <= 0 ? (path.startsWith('/') ? '/' : '') : path.slice(0, i);
}

export function baseName(path: string): string {
  const parts = path.split('/').filter(Boolean);
  return parts[parts.length - 1] ?? path;
}

export function defaultLocal(name: string): string {
  return `${terms.driveRoot}${name || '새 드라이브'}`;
}

const IMAGE_EXT = /\.(png|jpe?g|gif|webp|heic|avif|svg)$/i;
export const isImage = (name: string) => IMAGE_EXT.test(name);

export function uniqueName(name: string, taken: ReadonlySet<string>): string {
  if (!taken.has(name)) return name;
  const dot = name.lastIndexOf('.');
  const [stem, ext] = dot > 0 ? [name.slice(0, dot), name.slice(dot)] : [name, ''];
  for (let i = 2; ; i++) {
    const candidate = `${stem} (${i})${ext}`;
    if (!taken.has(candidate)) return candidate;
  }
}

export function nameProblem(name: string, taken: ReadonlySet<string>): string | null {
  const n = name.trim();
  if (!n) return '이름을 적어 주세요.';
  if (n.includes('/')) return '이름에 /는 쓸 수 없어요.';
  if (n === '.' || n === '..' || n === '.tailbox') return '쓸 수 없는 이름이에요.';
  if (taken.has(n)) return '같은 이름이 이미 있어요.';
  return null;
}

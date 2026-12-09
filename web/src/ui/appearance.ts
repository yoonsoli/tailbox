import {useSyncExternalStore} from 'react';
import palettes from './icon-palettes.json';

export type MenuBarColor = 'system' | 'palette';
export type Appearance = {variant: string; menubar: MenuBarColor};

declare global {
  interface Window {
    // Injected by the Mac app (macos/Sources/Appearance.swift) before the page loads; absent in a plain browser.
    tailboxAppearance?: Appearance;
    webkit?: {messageHandlers?: {appearance?: {postMessage(message: Appearance): void}}};
  }
}

export {palettes};

let current: Appearance | null = window.tailboxAppearance ?? null;
const listeners = new Set<() => void>();

const subscribe = (cb: () => void) => {
  listeners.add(cb);
  return () => listeners.delete(cb);
};

/** The Mac app's icon settings, or null outside the app, where every logo keeps its stock look. */
export function useAppearance(): Appearance | null {
  return useSyncExternalStore(subscribe, () => current);
}

export function setAppearance(next: Appearance) {
  current = next;
  window.webkit?.messageHandlers?.appearance?.postMessage(next);
  listeners.forEach(cb => cb());
}

export const iconSrc = (variant: string) => `./icons/${variant}/icon-192.png`;

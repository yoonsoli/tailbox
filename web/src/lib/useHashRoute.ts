import {useSyncExternalStore} from 'react';

const subscribe = (cb: () => void) => {
  window.addEventListener('hashchange', cb);
  return () => window.removeEventListener('hashchange', cb);
};

const read = () => decodeURIComponent(window.location.hash.replace(/^#\/?/, ''));

export function useHashRoute(): string {
  return useSyncExternalStore(subscribe, read);
}

export function navigate(route: string) {
  window.location.hash = `#/${route.split('/').map(encodeURIComponent).join('/')}`;
}

export const hrefFor = (route: string) => `#/${route.split('/').map(encodeURIComponent).join('/')}`;

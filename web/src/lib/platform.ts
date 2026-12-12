/** The computer that runs the engine. The console is always opened on it, so the browser can tell. */
export type Platform = 'mac' | 'windows' | 'other';

export interface Terms {
  /** follows 이 or 다른: 이 Mac, 이 PC */
  computer: string;
  /** Korean picks a particle by the last sound, so the two forms the UI needs are spelled out */
  computerTopic: string;
  toThisComputer: string;
  fileManager: string;
  /** where the Tailscale icon sits */
  trayArea: string;
  sidebar: string;
  /** where to drag a folder to pin it in the file manager */
  pinTarget: string;
  /** shown before the engine picks the real path */
  driveRoot: string;
}

export const TERMS: Record<Platform, Terms> = {
  mac: {
    computer: 'Mac',
    computerTopic: 'Mac은',
    toThisComputer: '이 Mac으로',
    fileManager: 'Finder',
    trayArea: '메뉴 막대',
    sidebar: '사이드바',
    pinTarget: '왼쪽 사이드바의 ‘즐겨찾기’',
    driveRoot: '~/TailBox/',
  },
  windows: {
    computer: 'PC',
    computerTopic: 'PC는',
    toThisComputer: '이 PC로',
    fileManager: '파일 탐색기',
    trayArea: '알림 영역',
    sidebar: '왼쪽 창',
    pinTarget: '왼쪽 창 맨 위',
    driveRoot: '%UserProfile%\\TailBox\\',
  },
  other: {
    computer: '컴퓨터',
    computerTopic: '컴퓨터는',
    toThisComputer: '이 컴퓨터로',
    fileManager: '파일 관리자',
    trayArea: '시스템 트레이',
    sidebar: '사이드바',
    pinTarget: '왼쪽 사이드바',
    driveRoot: '~/TailBox/',
  },
};

export function platformOf(userAgent: string): Platform {
  if (userAgent.includes('Windows')) return 'windows';
  if (userAgent.includes('Macintosh')) return 'mac';
  return 'other';
}

export const terms = TERMS[platformOf(navigator.userAgent)];

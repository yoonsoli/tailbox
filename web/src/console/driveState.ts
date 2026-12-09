import type {StatusDotVariant} from '@astryxdesign/core/StatusDot';
import type {DriveState} from '../api/types';

export const DRIVE_STATE: Record<DriveState, {label: string; dot: StatusDotVariant; isPulsing: boolean}> = {
  syncing: {label: '동기화 중', dot: 'accent', isPulsing: true},
  idle: {label: '최신 상태', dot: 'success', isPulsing: false},
  connecting: {label: '연결 중', dot: 'neutral', isPulsing: true},
  paused: {label: '일시정지됨', dot: 'neutral', isPulsing: false},
  error: {label: '연결 문제', dot: 'error', isPulsing: false},
  needs_attention: {label: '확인 필요', dot: 'warning', isPulsing: false},
};

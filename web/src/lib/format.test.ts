import {test} from 'node:test';
import assert from 'node:assert/strict';
import {formatBytes, formatDuration, nameProblem, parentPath, remoteLabel, uniqueName} from './format.ts';

test('sizes and durations read the way the UI prints them', () => {
  assert.equal(formatBytes(0), '0 B');
  assert.equal(formatBytes(2_410_000_000), '2.4 GB');
  assert.equal(formatBytes(420_000_000), '420 MB');
  assert.equal(formatDuration(30), '1분 이내');
  assert.equal(formatDuration(240), '약 4분');
  assert.equal(formatDuration(182e9 / 11e6), '약 4시간 36분');
});

test('uploads never reuse a taken name', () => {
  const taken = new Set(['보고서.pdf', '보고서 (2).pdf', 'README']);
  assert.equal(uniqueName('보고서.pdf', taken), '보고서 (3).pdf');
  assert.equal(uniqueName('README', taken), 'README (2)');
  assert.equal(uniqueName('.bashrc', new Set(['.bashrc'])), '.bashrc (2)');
  assert.equal(uniqueName('새 파일.txt', taken), '새 파일.txt');
});

test('names and paths', () => {
  assert.equal(nameProblem('  ', new Set()), '이름을 적어 주세요.');
  assert.equal(nameProblem('a/b', new Set()), '이름에 /는 쓸 수 없어요.');
  assert.equal(nameProblem('사진', new Set(['사진'])), '같은 이름이 이미 있어요.');
  assert.equal(nameProblem('사진 2', new Set(['사진'])), null);
  assert.equal(parentPath('/root/drive'), '/root');
  assert.equal(parentPath('/root'), '/');
  assert.equal(parentPath('사진/a.jpg'), '사진');
  assert.equal(parentPath('a.jpg'), '');
  assert.equal(remoteLabel({kind: 'ssh', host: 'mltk', path: '/root/drive'}), 'mltk:/root/drive');
  assert.equal(remoteLabel({kind: 'tailscale', url: 'https://my-imac.tail3f9a2.ts.net:10443', path: '/'}), 'my-imac:/');
});

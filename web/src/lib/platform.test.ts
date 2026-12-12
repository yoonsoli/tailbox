import {test} from 'node:test';
import assert from 'node:assert/strict';
import {TERMS, platformOf} from './platform.ts';

test('the console knows which computer it runs on', () => {
  assert.equal(platformOf('Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) TailBoxApp'), 'mac');
  assert.equal(platformOf('Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 Edg/131.0.0.0'), 'windows');
  assert.equal(platformOf('Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0'), 'other');
});

test('a PC or a Linux browser never reads Mac words', () => {
  for (const platform of ['windows', 'other'] as const)
    for (const word of Object.values(TERMS[platform])) assert.doesNotMatch(word, /Mac|Finder|메뉴 막대|맥/, `${platform}: ${word}`);
});

test('particle forms name the same computer', () => {
  for (const t of Object.values(TERMS)) {
    assert.ok(t.computerTopic.startsWith(t.computer));
    assert.ok(t.toThisComputer.startsWith(`이 ${t.computer}`));
  }
});

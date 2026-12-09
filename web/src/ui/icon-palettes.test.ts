import {test} from 'node:test';
import assert from 'node:assert/strict';
import {readdirSync, readFileSync} from 'node:fs';

type Tint = {accent: string; warning: string};
type Palette = {id: string; label: string; onLight: Tint; onDark: Tint};

const brand = new URL('../../../brand/', import.meta.url);
const palettes: Palette[] = JSON.parse(readFileSync(new URL('./icon-palettes.json', import.meta.url), 'utf8'));
// The variants scripts/build.sh packages: every brand/v5/icon-<variant>.svg.
const variants = readdirSync(new URL('v5/', brand))
  .flatMap(f => /^icon-(.+)\.svg$/.exec(f)?.[1] ?? [])
  .sort();
const svgFor = (id: string) => readFileSync(new URL(`v5/icon-${id}.svg`, brand), 'utf8').toUpperCase();

// Reference menu bar fills: the lightest dark bar and the darkest light bar seen over ordinary wallpapers.
const LIGHT_BAR = '#F0F0F0';
const DARK_BAR = '#2D2D2D';

const luminance = (hex: string) => {
  const [r, g, b] = [1, 3, 5].map(i => {
    const v = parseInt(hex.slice(i, i + 2), 16) / 255;
    return v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
};
const contrast = (a: string, b: string) => {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x);
  return (hi + 0.05) / (lo + 0.05);
};

test('the palette list matches the icon variants the build packages', () => {
  assert.deepEqual(
    palettes.map(p => p.id),
    variants,
  );
});

test('every accent is a colour drawn in that variant’s icon', () => {
  for (const p of palettes) {
    const svg = svgFor(p.id);
    for (const accent of [p.onLight.accent, p.onDark.accent]) assert.ok(svg.includes(accent), `${p.id}: ${accent}`);
  }
});

test('menu bar glyph and warning dot stay visible on light and dark bars', () => {
  for (const p of palettes) {
    for (const [bar, tint] of [
      [LIGHT_BAR, p.onLight],
      [DARK_BAR, p.onDark],
    ] as const) {
      for (const color of [tint.accent, tint.warning]) {
        assert.ok(contrast(color, bar) >= 3, `${p.id}: ${color} on ${bar} is ${contrast(color, bar).toFixed(2)}:1`);
      }
    }
  }
});

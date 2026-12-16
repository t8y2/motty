import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';

const __dirname = dirname(fileURLToPath(import.meta.url));
const themes = JSON.parse(readFileSync(join(__dirname, '..', 'data', 'themes.json'), 'utf8'));

const CODE_PATTERN = /^[a-z0-9][a-z0-9-]{0,63}$/;
const HEX_PATTERN = /^#[0-9A-Fa-f]{6}$/;
const REQUIRED_KEYS = [
  'shell',
  'workspace',
  'surface',
  'text',
  'muted',
  'accent',
  'border',
  'hover',
  'pressed',
  'tab',
  'tabHover',
  'tabActive',
];

function parseHex(hex) {
  const value = parseInt(hex.slice(1), 16);
  return [(value >> 16) & 255, (value >> 8) & 255, value & 255];
}

function relativeLuminance([r, g, b]) {
  const linear = [r, g, b].map((channel) => {
    const srgb = channel / 255;
    return srgb <= 0.03928 ? srgb / 12.92 : ((srgb + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * linear[0] + 0.7152 * linear[1] + 0.0722 * linear[2];
}

function contrastRatio(a, b) {
  const l1 = relativeLuminance(parseHex(a));
  const l2 = relativeLuminance(parseHex(b));
  const [bright, dark] = l1 >= l2 ? [l1, l2] : [l2, l1];
  return (bright + 0.05) / (dark + 0.05);
}

test('theme catalog has valid unique codes and localized metadata', () => {
  assert.ok(Array.isArray(themes) && themes.length >= 6, 'expected at least 6 theme templates');
  const seen = new Set();
  for (const theme of themes) {
    assert.equal(theme.schemaVersion, 1, `${theme.code}: schemaVersion must be 1`);
    assert.match(theme.code, CODE_PATTERN, `${theme.code}: invalid theme code`);
    assert.ok(!seen.has(theme.code), `duplicate theme code: ${theme.code}`);
    seen.add(theme.code);
    assert.ok(theme.name?.en?.trim(), `${theme.code}: missing en name`);
    assert.ok(theme.name?.zh?.trim(), `${theme.code}: missing zh name`);
    assert.ok(theme.description?.en?.trim(), `${theme.code}: missing en description`);
    assert.ok(theme.description?.zh?.trim(), `${theme.code}: missing zh description`);
    assert.ok(Array.isArray(theme.tags) && theme.tags.length > 0, `${theme.code}: missing tags`);
  }
});

test('every theme template has valid dark & light palettes with readable contrast', () => {
  for (const theme of themes) {
    for (const mode of ['dark', 'light']) {
      const variant = theme[mode];
      assert.ok(variant && variant.colors, `${theme.code}.${mode}: missing colors`);
      for (const key of REQUIRED_KEYS) {
        const value = variant.colors[key];
        assert.equal(typeof value, 'string', `${theme.code}.${mode}.${key}: missing`);
        assert.match(value, HEX_PATTERN, `${theme.code}.${mode}.${key}: invalid hex ${value}`);
      }
      const wsLum = relativeLuminance(parseHex(variant.colors.workspace));
      if (mode === 'dark') {
        assert.ok(wsLum < 0.25, `${theme.code}.dark workspace should be dark (lum=${wsLum.toFixed(3)})`);
      } else {
        assert.ok(wsLum > 0.55, `${theme.code}.light workspace should be light (lum=${wsLum.toFixed(3)})`);
      }
      const textContrast = contrastRatio(variant.colors.text, variant.colors.workspace);
      assert.ok(
        textContrast >= 4.5,
        `${theme.code}.${mode}: text/workspace contrast ${textContrast.toFixed(2)} is below 4.5`,
      );
    }
  }
});

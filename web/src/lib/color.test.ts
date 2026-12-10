import { describe, expect, it } from 'vitest'
import {
  contrastRatio,
  ensureContrast,
  eventColors,
  isItemColor,
  MIN_SURFACE_CONTRAST,
  mix,
  parseHex,
  readableTextColor,
  toHex,
} from './color'

describe('color', () => {
  it('parses and formats hex', () => {
    expect(parseHex('#fff')).toEqual({ r: 255, g: 255, b: 255 })
    expect(parseHex('3b82f6')).toEqual({ r: 59, g: 130, b: 246 })
    expect(parseHex('red')).toBeNull()
    expect(toHex({ r: 300, g: -5, b: 16.4 })).toBe('#ff0010')
  })

  it('takes an item color only as # and six hex digits, in any case (FR-06)', () => {
    expect(isItemColor('#00ced1')).toBe(true)
    expect(isItemColor('#00CED1')).toBe(true)
    // Each counts as absent for an item, though `parseHex` reads `#abc`, hex without `#` and a padded value.
    for (const v of ['#abc', '00ced1', '#00ced180', 'teal', '', ' #00ced1']) {
      expect(isItemColor(v)).toBe(false)
    }
  })

  it('computes WCAG contrast', () => {
    expect(contrastRatio({ r: 0, g: 0, b: 0 }, { r: 255, g: 255, b: 255 })).toBeCloseTo(21, 0)
  })

  it('picks readable text on calendar colors (AA)', () => {
    for (const bg of ['#3b82f6', '#16a34a', '#facc15', '#e0692e', '#111111', '#ffffff', 'bogus']) {
      const fg = readableTextColor(bg)
      const ratio = contrastRatio(parseHex(bg) ?? parseHex('#4a45d6')!, parseHex(fg)!)
      expect(ratio).toBeGreaterThanOrEqual(3.5)
    }
    expect(readableTextColor('#facc15')).not.toBe('#ffffff')
    expect(readableTextColor('#1e3a8a')).toBe('#ffffff')
  })

  it('mixes colors', () => {
    expect(mix('#000000', '#ffffff', 0.5)).toBe('#808080')
    expect(mix('#000000', '#ffffff', 2)).toBe('#ffffff')
    expect(mix('nope', 'nope', 0)).toBe('#4a45d6')
  })

  it('ensures contrast against a background', () => {
    const fg = ensureContrast('#facc15', '#ffffff', 4.5)
    expect(contrastRatio(parseHex(fg)!, parseHex('#ffffff')!)).toBeGreaterThanOrEqual(4.5)
    const dark = ensureContrast('#1e3a8a', '#181d28', 4.5)
    expect(contrastRatio(parseHex(dark)!, parseHex('#181d28')!)).toBeGreaterThanOrEqual(4.5)
    expect(ensureContrast('#000000', '#ffffff')).toBe('#000000')
  })

  it('derives accessible event colors in light and dark themes', () => {
    for (const dark of [false, true]) {
      for (const c of ['#3b82f6', '#facc15', '#16a34a', 'nonsense']) {
        const t = eventColors(c, dark)
        expect(contrastRatio(parseHex(t.onTint)!, parseHex(t.tint)!)).toBeGreaterThanOrEqual(4.5)
        expect(contrastRatio(parseHex(t.onSolid)!, parseHex(t.solid)!)).toBeGreaterThanOrEqual(3.5)
      }
    }
  })

  it('raises a color that is faint on the surface just enough to stay visible (FR-06)', () => {
    // Light paper #ffffff: darkened to 1.5:1.
    expect(eventColors('#ffffff', false)).toMatchObject({ solid: '#cccccc', tint: '#f7f7f7' })
    expect(eventColors('#ffff00', false).solid).toBe('#d9d900')
    expect(eventColors('#00ffff', false).solid).toBe('#00e6e6')
    expect(eventColors('#fffff0', false).solid).toBe('#ccccc0')
    // Dark paper #181d28: lightened to 1.5:1.
    expect(eventColors('#000000', true).solid).toBe('#404040')
    expect(eventColors('#000080', true).solid).toBe('#333399')
    expect(eventColors('#191970', true).solid).toBe('#3c3c85')
    for (const [c, dark, surface] of [
      ['#ffffff', false, '#ffffff'],
      ['#ffff00', false, '#ffffff'],
      ['#000000', true, '#181d28'],
    ] as const) {
      const ratio = contrastRatio(parseHex(eventColors(c, dark).solid)!, parseHex(surface)!)
      expect(ratio).toBeGreaterThanOrEqual(MIN_SURFACE_CONTRAST)
    }
  })

  it('keeps a color that is visible already', () => {
    expect(eventColors('#ffa500', false).solid).toBe('#ffa500')
    // The default palette stays as it is in both themes.
    for (const c of ['#3b82f6', '#22c55e', '#f97316', '#a855f7', '#ef4444', '#14b8a6']) {
      expect(eventColors(c, false).solid).toBe(c)
      expect(eventColors(c, true).solid).toBe(c)
    }
  })

  it('raises only against the theme\'s own surface', () => {
    // Faint in one theme, plain in the other: white is lost on paper, black on the dark paper.
    expect(eventColors('#ffffff', true).solid).toBe('#ffffff')
    expect(eventColors('#000000', false).solid).toBe('#000000')
  })
})

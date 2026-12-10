import { useMemo } from 'react'
import { eventColors, FALLBACK_COLOR } from '@/lib/color'
import { useIsDark } from './useTheme'
import { useVisibleCalendars } from './queries'

export type EventColors = ReturnType<typeof eventColors>

export type ColorsOf = (calendarId: string, color?: string) => EventColors

// The one form the API sends an item color in (FR-06); `parseHex` would also take `#rgb`, which counts as absent.
const ITEM_COLOR = /^#[0-9a-f]{6}$/i

/** `eventColors` for item colors in one theme, remembered per color so a repeated color is the same object (FR-06). */
function itemColorsCache(dark: boolean): (color: string) => EventColors {
  const cache = new Map<string, EventColors>()
  return (color) => {
    let colors = cache.get(color)
    if (!colors) {
      colors = eventColors(color, dark)
      cache.set(color, colors)
    }
    return colors
  }
}

/**
 * Precomputed, contrast-checked colors per calendar ID. An item's own color (RFC 7986 COLOR, as `#rrggbb`) wins over
 * its calendar's; one that cannot be read counts as absent and falls back to the calendar's (FR-06).
 */
export function useCalendarColors(): ColorsOf {
  const dark = useIsDark()
  const { all } = useVisibleCalendars()
  return useMemo(() => {
    const map = new Map(all.map((c) => [c.id, eventColors(c.color, dark)]))
    const fallback = eventColors(FALLBACK_COLOR, dark)
    // Dropped with the theme or the calendars, like `map`.
    const ofItem = itemColorsCache(dark)
    return (id: string, color?: string) =>
      color && ITEM_COLOR.test(color) ? ofItem(color) : (map.get(id) ?? fallback)
  }, [all, dark])
}

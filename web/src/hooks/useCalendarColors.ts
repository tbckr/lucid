import { useMemo } from 'react'
import { eventColors, FALLBACK_COLOR, resolveCssColor } from '@/lib/color'
import { useIsDark } from './useTheme'
import { useVisibleCalendars } from './queries'

export type EventColors = ReturnType<typeof eventColors>

export type ColorsOf = (calendarId: string, overrideColor?: string) => EventColors

const overrideCacheLight = new Map<string, EventColors>()
const overrideCacheDark = new Map<string, EventColors>()

function cachedEventColors(color: string, dark: boolean): EventColors | null {
  const resolved = resolveCssColor(color)
  if (!resolved) return null
  const cache = dark ? overrideCacheDark : overrideCacheLight
  let cached = cache.get(resolved)
  if (!cached) {
    if (cache.size >= 256) cache.clear()
    cached = eventColors(resolved, dark)
    cache.set(resolved, cached)
  }
  return cached
}

/** Precomputed, contrast-checked colors per calendar ID, with optional per-event color override (RFC 7986). */
export function useCalendarColors(): ColorsOf {
  const dark = useIsDark()
  const { all } = useVisibleCalendars()
  return useMemo(() => {
    const map = new Map(all.map((c) => [c.id, eventColors(c.color, dark)]))
    const fallback = eventColors(FALLBACK_COLOR, dark)
    return (id: string, overrideColor?: string) => {
      if (overrideColor) {
        const resolved = cachedEventColors(overrideColor, dark)
        if (resolved) return resolved
      }
      return map.get(id) ?? fallback
    }
  }, [all, dark])
}

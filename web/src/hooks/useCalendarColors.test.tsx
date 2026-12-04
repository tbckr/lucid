import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { renderHook } from '@testing-library/react'
import { type ReactNode } from 'react'
import { afterEach, describe, expect, it } from 'vitest'
import { eventColors, FALLBACK_COLOR } from '@/lib/color'
import { defaultSettings, useSettings } from '@/stores/settings'
import { calendar } from '@/test/fixtures'
import { queryKeys } from './queries'
import { useCalendarColors } from './useCalendarColors'

afterEach(() => {
  useSettings.setState(defaultSettings)
})

function setup(calendars = [calendar({ id: 'cal-1', color: '#047857' })]) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  queryClient.setQueryData(queryKeys.calendars, calendars)
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
  )
  return { wrapper }
}

describe('useCalendarColors', () => {
  it('returns calendar colors by default and per-event override colors when provided', () => {
    useSettings.setState({ ...defaultSettings, theme: 'light' })
    const { wrapper } = setup()
    const { result } = renderHook(() => useCalendarColors(), { wrapper })

    expect(result.current('cal-1')).toEqual(eventColors('#047857', false))
    expect(result.current('cal-1', undefined)).toEqual(eventColors('#047857', false))
    expect(result.current('cal-1', '#00ced1')).toEqual(eventColors('#00ced1', false))
    // Reuses cached entry for repeated override color lookups.
    expect(result.current('cal-1', '#00ced1')).toBe(result.current('cal-1', '#00ced1'))
    // Unrecognized override falls back to the parent calendar's color rather than FALLBACK_COLOR.
    expect(result.current('cal-1', 'notacolor')).toEqual(eventColors('#047857', false))
    // Falls back cleanly for unknown calendars when no override is present.
    expect(result.current('unknown')).toEqual(eventColors(FALLBACK_COLOR, false))
    // Per-event override still applies even if the calendar ID is unknown.
    expect(result.current('unknown', '#00ced1')).toEqual(eventColors('#00ced1', false))
  })
})

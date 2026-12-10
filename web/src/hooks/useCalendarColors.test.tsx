import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, renderHook } from '@testing-library/react'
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
  it('returns the calendar colors, or the item color when it has one (FR-06)', () => {
    useSettings.setState({ ...defaultSettings, theme: 'light' })
    const { wrapper } = setup()
    const { result } = renderHook(() => useCalendarColors(), { wrapper })

    expect(result.current('cal-1')).toEqual(eventColors('#047857', false))
    expect(result.current('cal-1', undefined)).toEqual(eventColors('#047857', false))
    expect(result.current('cal-1', '#00ced1')).toEqual(eventColors('#00ced1', false))
    // The item color applies even if the calendar is unknown.
    expect(result.current('unknown', '#00ced1')).toEqual(eventColors('#00ced1', false))
    // An unknown calendar without an item color falls back.
    expect(result.current('unknown')).toEqual(eventColors(FALLBACK_COLOR, false))
  })

  it('falls back to the calendar colors for an item color it cannot read', () => {
    useSettings.setState({ ...defaultSettings, theme: 'light' })
    const { wrapper } = setup()
    const { result } = renderHook(() => useCalendarColors(), { wrapper })

    for (const unreadable of ['red', '#abc', 'notacolor', '']) {
      expect(result.current('cal-1', unreadable)).toEqual(eventColors('#047857', false))
    }
    expect(result.current('unknown', 'red')).toEqual(eventColors(FALLBACK_COLOR, false))
  })

  it('returns the same object for the same color', () => {
    useSettings.setState({ ...defaultSettings, theme: 'light' })
    const { wrapper } = setup()
    const { result } = renderHook(() => useCalendarColors(), { wrapper })

    expect(result.current('cal-1', '#00ced1')).toBe(result.current('cal-1', '#00ced1'))
    // Not tied to the calendar it is asked for.
    expect(result.current('cal-1', '#00ced1')).toBe(result.current('unknown', '#00ced1'))
    // Nor to the case it is written in.
    expect(result.current('cal-1', '#00CED1')).toBe(result.current('cal-1', '#00ced1'))
  })

  it('recomputes an item color when the theme changes', () => {
    useSettings.setState({ ...defaultSettings, theme: 'light' })
    const { wrapper } = setup()
    const { result } = renderHook(() => useCalendarColors(), { wrapper })
    expect(result.current('cal-1', '#000000').solid).toBe('#000000')

    act(() => {
      useSettings.setState({ ...defaultSettings, theme: 'dark' })
    })
    // Black is faint on the dark paper only (FR-06).
    expect(result.current('cal-1', '#000000').solid).toBe('#404040')

    act(() => {
      useSettings.setState({ ...defaultSettings, theme: 'light' })
    })
    expect(result.current('cal-1', '#000000').solid).toBe('#000000')
  })

  it('raises a faint calendar color', () => {
    useSettings.setState({ ...defaultSettings, theme: 'light' })
    const { wrapper } = setup([calendar({ id: 'white', color: '#ffffff' })])
    const { result } = renderHook(() => useCalendarColors(), { wrapper })

    expect(result.current('white').solid).toBe('#cccccc')
  })
})

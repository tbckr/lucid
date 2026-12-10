import { screen } from '@testing-library/react'
import { enUS } from 'date-fns/locale/en-US'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { type ColorsOf } from '@/hooks/useCalendarColors'
import { toCalTask } from '@/lib/calendarTasks'
import { eventColors } from '@/lib/color'
import { type CalItem } from '@/lib/events'
import { type FormatPrefs } from '@/lib/format'
import { calendar, todo } from '@/test/fixtures'
import { renderWithProviders } from '@/test/render'
import { AgendaView } from './AgendaView'

const prefs: FormatPrefs = { tag: 'en-US', locale: enUS, hourCycle: '12h', weekStartsOn: 0 }
const cal = calendar()

/** The agenda of Friday, 25 September 2026. */
function renderAgenda(events: CalItem[], colorsOf: ColorsOf) {
  return renderWithProviders(
    <AgendaView
      range={{ start: new Date(2026, 8, 25), end: new Date(2026, 8, 26) }}
      now={new Date(2026, 8, 25, 12)}
      events={events}
      corrupted={[]}
      prefs={prefs}
      colorsOf={colorsOf}
      calendarOf={() => cal}
    />,
  )
}

describe('AgendaView', () => {
  // jsdom has no layout, and the virtualizer renders no rows in a scroll element 0 px high.
  beforeEach(() => {
    vi.spyOn(HTMLElement.prototype, 'offsetWidth', 'get').mockReturnValue(800)
    vi.spyOn(HTMLElement.prototype, 'offsetHeight', 'get').mockReturnValue(600)
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  describe('colors (FR-06)', () => {
    // As the page looks them up: an item's own color, else its calendar's.
    const colorsOf: ColorsOf = (_id, color) => eventColors(color ?? '#3b82f6', false)

    it("draws a task in its own color, and one without in its calendar's", () => {
      const call = toCalTask(todo({ id: 't1', title: 'Call', due: '2026-09-25T08:00:00Z', color: '#ffa500' }))!
      const mail = toCalTask(todo({ id: 't2', title: 'Mail', due: '2026-09-25T10:00:00Z' }))!
      renderAgenda([call, mail], colorsOf)
      const ring = (title: string) =>
        screen.getByRole('checkbox', { name: `Completed: ${title}` }).querySelector<HTMLElement>('[aria-hidden]')!
      expect(ring('Call')).toHaveStyle({ borderColor: '#ffa500' })
      expect(ring('Mail')).toHaveStyle({ borderColor: '#3b82f6' })
    })
  })
})

import { screen } from '@testing-library/react'
import { enUS } from 'date-fns/locale/en-US'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { type ColorsOf } from '@/hooks/useCalendarColors'
import { toCalTask } from '@/lib/calendarTasks'
import { eventColors } from '@/lib/color'
import { toCalEvent, type CalItem } from '@/lib/events'
import { type FormatPrefs } from '@/lib/format'
import { apiEvent, calendar, todo } from '@/test/fixtures'
import { renderWithProviders } from '@/test/render'
import { AgendaView } from './AgendaView'

const prefs: FormatPrefs = { tag: 'en-US', locale: enUS, hourCycle: '12h', weekStartsOn: 0 }
const cal = calendar()

/** The agenda of Friday, 25 September 2026, or through the day before `end`. */
function renderAgenda(events: CalItem[], colorsOf: ColorsOf, end = new Date(2026, 8, 26)) {
  return renderWithProviders(
    <AgendaView
      range={{ start: new Date(2026, 8, 25), end }}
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
  // jsdom has no layout, and the virtualizer renders no rows in a scroll element 0 px high. It sizes that element by
  // clientWidth/clientHeight (virtual-core before 3.19 by offsetWidth/offsetHeight), which live on Element.prototype.
  beforeEach(() => {
    vi.spyOn(HTMLElement.prototype, 'offsetWidth', 'get').mockReturnValue(800)
    vi.spyOn(HTMLElement.prototype, 'offsetHeight', 'get').mockReturnValue(600)
    vi.spyOn(Element.prototype, 'clientWidth', 'get').mockReturnValue(800)
    vi.spyOn(Element.prototype, 'clientHeight', 'get').mockReturnValue(600)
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

  it('shows a same-minute event and task with a single time', () => {
    const colorsOf: ColorsOf = (_id, color) => eventColors(color ?? '#3b82f6', false)
    const event = toCalEvent(
      apiEvent({ key: 'e1', id: 'e1', title: 'Event', start: '2026-09-25T08:00:00Z', end: '2026-09-25T08:00:01Z' }),
    )
    const task = toCalTask(
      todo({ id: 't1', title: 'Task', start: '2026-09-25T07:00:00Z', due: '2026-09-25T07:00:01Z' }),
    )!
    renderAgenda([event, task], colorsOf)
    expect(screen.getByText('10 AM')).toBeInTheDocument()
    expect(screen.getByText('9 AM')).toBeInTheDocument()
    expect(screen.queryByText(/AM – /)).not.toBeInTheDocument()
  })

  // Tasks.org writes a due at midnight as 00:00:01 (#19).
  it('shows an item until midnight on its first day only', () => {
    const colorsOf: ColorsOf = (_id, color) => eventColors(color ?? '#3b82f6', false)
    const start = new Date(2026, 8, 25, 23).toISOString()
    const end = new Date(2026, 8, 26, 0, 0, 1).toISOString()
    const event = toCalEvent(apiEvent({ title: 'Late', start, end }))
    const task = toCalTask(todo({ title: 'Report', start, due: end }))!
    renderAgenda([event, task], colorsOf, new Date(2026, 8, 27))
    expect(screen.getAllByText('11 PM – 12 AM')).toHaveLength(2)
    expect(screen.queryByText(/^(until|from) /)).not.toBeInTheDocument()
    const headings = screen.getAllByRole('heading', { level: 2 })
    expect(headings).toHaveLength(1)
    expect(headings[0]).toHaveTextContent('Friday')
  })
})

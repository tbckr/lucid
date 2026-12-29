import { enUS } from 'date-fns/locale/en-US'
import { describe, expect, it } from 'vitest'
import i18n from '@/i18n'
import { type Todo } from '@/lib/api/schemas'
import { occurrence, todo } from '@/test/fixtures'
import {
  allRepeatsDates,
  anchorOf,
  canComplete,
  canDrag,
  currentRepeat,
  movedTodo,
  occurrenceTask,
  recurringLabel,
  repeatOf,
  shiftedTask,
  taskRuleStart,
  toCalTask,
  type TaskDates,
  type TaskRepeat,
} from './calendarTasks'
import { isSpanning } from './events'
import { type FormatPrefs } from './format'

// Vitest runs in Europe/Berlin (CEST until 25 Oct 2026, UTC+2).
const allDay = (iso: string) => `${iso}T00:00:00Z`

describe('toCalTask', () => {
  it('carries the todo\'s own color, none without one (FR-06)', () => {
    const due = { due: '2026-09-25T09:00:00Z' }
    expect(toCalTask(todo({ ...due, color: '#008080' }))?.color).toBe('#008080')
    expect(toCalTask(todo(due))?.color).toBeUndefined()
  })

  it('spans from start to due when both have a time', () => {
    const task = toCalTask(todo({ start: '2026-09-25T07:00:00Z', due: '2026-09-25T09:00:00Z' }))
    expect(task).toMatchObject({
      startsAt: new Date(2026, 8, 25, 9),
      endsAt: new Date(2026, 8, 25, 11),
      allDay: false,
      point: false,
      dates: 'span',
    })
  })

  it('spans all-day from the start day through the due day', () => {
    const task = toCalTask(
      todo({ start: allDay('2026-09-25'), startAllDay: true, due: allDay('2026-09-27'), dueAllDay: true }),
    )
    expect(task).toMatchObject({
      startsAt: new Date(2026, 8, 25),
      endsAt: new Date(2026, 8, 28),
      allDay: true,
      point: false,
      dates: 'span',
    })
  })

  it('keeps an all-day span on local midnights across the DST change', () => {
    const task = toCalTask(
      todo({ start: allDay('2026-10-24'), startAllDay: true, due: allDay('2026-10-26'), dueAllDay: true }),
    )
    expect(task).toMatchObject({ startsAt: new Date(2026, 9, 24), endsAt: new Date(2026, 9, 27) })
  })

  it('shows a due time alone as a 30-minute point', () => {
    const task = toCalTask(todo({ due: '2026-09-25T08:00:00Z' }))
    expect(task).toMatchObject({
      startsAt: new Date(2026, 8, 25, 10),
      endsAt: new Date(2026, 8, 25, 10, 30),
      allDay: false,
      point: true,
      dates: 'due',
    })
  })

  it('shows a start time alone as a point', () => {
    const task = toCalTask(todo({ start: '2026-09-25T08:00:00Z' }))
    expect(task).toMatchObject({
      startsAt: new Date(2026, 8, 25, 10),
      endsAt: new Date(2026, 8, 25, 10, 30),
      point: true,
      dates: 'start',
    })
  })

  it('ends a point late in the day at midnight', () => {
    const task = toCalTask(todo({ due: '2026-09-25T21:45:00Z' }))!
    expect(task).toMatchObject({ startsAt: new Date(2026, 8, 25, 23, 45), endsAt: new Date(2026, 8, 26), point: true })
    expect(isSpanning(task)).toBe(false)
  })

  it('shows a due date alone on that day', () => {
    const task = toCalTask(todo({ due: allDay('2026-09-25'), dueAllDay: true }))
    expect(task).toMatchObject({
      startsAt: new Date(2026, 8, 25),
      endsAt: new Date(2026, 8, 26),
      allDay: true,
      point: false,
      dates: 'due',
    })
  })

  it('shows a start date alone on that day', () => {
    const task = toCalTask(todo({ start: allDay('2026-09-25'), startAllDay: true }))
    expect(task).toMatchObject({ startsAt: new Date(2026, 8, 25), endsAt: new Date(2026, 8, 26), allDay: true, dates: 'start' })
  })

  it('shows a start and due in the same minute as a point at due', () => {
    const task = toCalTask(todo({ start: '2026-09-25T07:00:00Z', due: '2026-09-25T07:00:01Z' }))
    expect(task).toMatchObject({
      startsAt: new Date(2026, 8, 25, 9, 0, 1),
      endsAt: new Date(2026, 8, 25, 9, 30, 1),
      allDay: false,
      point: true,
      dates: 'due',
    })
  })

  it('keeps a span of less than a minute across two minutes a span', () => {
    const task = toCalTask(todo({ start: '2026-09-25T07:00:30Z', due: '2026-09-25T07:01:10Z' }))
    expect(task).toMatchObject({
      startsAt: new Date(2026, 8, 25, 9, 0, 30),
      endsAt: new Date(2026, 8, 25, 9, 1, 10),
      allDay: false,
      point: false,
      dates: 'span',
    })
  })

  it.each([
    ['start after due', { start: '2026-09-25T10:00:00Z', due: '2026-09-25T08:00:00Z' }],
    ['equal timed start and due', { start: '2026-09-25T08:00:00Z', due: '2026-09-25T08:00:00Z' }],
    ['start date with timed due', { start: allDay('2026-09-24'), startAllDay: true, due: '2026-09-25T08:00:00Z' }],
  ])('falls back to the due time for %s', (_name, dates) => {
    expect(toCalTask(todo(dates))).toMatchObject({ startsAt: new Date(2026, 8, 25, 10), point: true, dates: 'due' })
  })

  it('falls back to the due day for a timed start with an all-day due', () => {
    const task = toCalTask(todo({ start: '2026-09-24T08:00:00Z', due: allDay('2026-09-25'), dueAllDay: true }))
    expect(task).toMatchObject({ startsAt: new Date(2026, 8, 25), endsAt: new Date(2026, 8, 26), allDay: true, dates: 'due' })
  })

  it('has no calendar entry without dates', () => {
    expect(toCalTask(todo())).toBeNull()
  })

  it('carries the todo', () => {
    const t = todo({ id: 't1', calendarId: 'c9', title: 'Pay rent', due: allDay('2026-09-25'), dueAllDay: true })
    const task = toCalTask(t)
    expect(task).toMatchObject({ kind: 'task', key: 'task:t1', calendarId: 'c9', title: 'Pay rent' })
    expect(task?.todo).toBe(t)
  })
})

describe('movedTodo', () => {
  it('moves a timed span by days and minutes, keeping its length', () => {
    const t = todo({ title: 'Pay rent', start: '2026-09-25T07:00:00Z', due: '2026-09-25T09:00:00Z', priority: 1 })
    expect(movedTodo(t, 2, 30)).toEqual({
      title: 'Pay rent',
      description: '',
      checklist: [],
      start: '2026-09-27T07:30:00.000Z',
      startAllDay: false,
      due: '2026-09-27T09:30:00.000Z',
      dueAllDay: false,
      priority: 1,
      status: 'NEEDS-ACTION',
    })
  })

  it('moves an all-day span by whole dates', () => {
    const t = todo({ start: allDay('2026-09-25'), startAllDay: true, due: allDay('2026-09-27'), dueAllDay: true })
    expect(movedTodo(t, -1, 0)).toMatchObject({
      start: '2026-09-24T00:00:00.000Z',
      startAllDay: true,
      due: '2026-09-26T00:00:00.000Z',
      dueAllDay: true,
    })
  })

  it('moves only the date a task has', () => {
    expect(movedTodo(todo({ due: '2026-09-25T08:00:00Z' }), 1, -15)).toMatchObject({
      start: null,
      due: '2026-09-26T07:45:00.000Z',
    })
    expect(movedTodo(todo({ start: allDay('2026-09-25'), startAllDay: true }), 3, 0)).toMatchObject({
      start: '2026-09-28T00:00:00.000Z',
      due: null,
    })
  })

  it('keeps the wall-clock time across the DST change', () => {
    // 10:00 CEST on 24 Oct is 10:00 CET on 25 Oct.
    expect(movedTodo(todo({ due: '2026-10-24T08:00:00Z' }), 1, 0).due).toBe('2026-10-25T09:00:00.000Z')
  })

  it('keeps all-day dates on UTC midnight across the DST change', () => {
    const t = todo({ due: allDay('2026-10-24'), dueAllDay: true })
    expect(movedTodo(t, 2, 0).due).toBe('2026-10-26T00:00:00.000Z')
  })

  it('moves each date by its own kind', () => {
    // A mix from another client: the all-day start moves by days only.
    const t = todo({ start: allDay('2026-09-24'), startAllDay: true, due: '2026-09-25T08:00:00Z' })
    expect(movedTodo(t, 1, 45)).toMatchObject({ start: '2026-09-25T00:00:00.000Z', due: '2026-09-26T08:45:00.000Z' })
  })
})

describe('anchorOf', () => {
  it('prefers start over due', () => {
    expect(
      anchorOf({ start: allDay('2026-09-20'), startAllDay: true, due: allDay('2026-09-25'), dueAllDay: true }),
    ).toEqual(new Date(2026, 8, 20))
  })

  it('falls back to due', () => {
    expect(anchorOf({ start: null, startAllDay: false, due: '2026-09-25T08:00:00Z', dueAllDay: false })).toEqual(
      new Date(2026, 8, 25, 10),
    )
  })

  it('is null without dates', () => {
    expect(anchorOf({ start: null, startAllDay: false, due: null, dueAllDay: false })).toBeNull()
  })
})

describe('recurringLabel', () => {
  const t = i18n.getFixedT('en')
  const prefs: FormatPrefs = { tag: 'en-US', locale: enUS, hourCycle: '12h', weekStartsOn: 0 }
  const now = new Date(2026, 8, 25)

  it('anchors the rule on the series\' own dates', () => {
    const series = todo({ rrule: 'FREQ=WEEKLY;BYDAY=MO,TH', recurring: true, due: '2026-10-08T00:00:00Z', dueAllDay: true })
    expect(recurringLabel(t, series, null, prefs, now, 'Europe/Berlin')).toBe('Every week on Monday and Thursday')
  })

  it('falls back to the given date without one of its own', () => {
    const series = todo({ rrule: 'FREQ=DAILY', recurring: true, ruleUnsupported: true })
    expect(recurringLabel(t, series, new Date(2026, 9, 5), prefs, now, 'Europe/Berlin')).toBe('Every day')
  })

  it('puts a rule from another app into words', () => {
    const series = todo({ rrule: 'FREQ=MONTHLY;BYSETPOS=-1;BYDAY=MO', recurring: true, due: '2026-10-08T00:00:00Z', dueAllDay: true })
    expect(recurringLabel(t, series, null, prefs, now, 'Europe/Berlin')).toBe('Every month on the last Monday')
  })

  it('names a rule without any anchor at all as one from another app', () => {
    const series = todo({ rrule: 'FREQ=DAILY', recurring: true, ruleUnsupported: true })
    expect(recurringLabel(t, series, null, prefs, now, 'Europe/Berlin')).toBe('Repeats by a rule from another app')
  })

  it('says the days a series in another zone shows on', () => {
    const series = todo({ rrule: 'FREQ=WEEKLY;BYDAY=TU,TH', recurring: true, due: '2026-11-10T23:00:00Z', timezone: 'America/New_York' })
    expect(recurringLabel(t, series, null, prefs, now, 'Europe/Berlin')).toBe('Every week on Wednesday and Friday')
  })

  // A weekly series whose current repeat of Tuesday, 10 November, is moved to Monday, 9 November.
  it("says the series' days, not those its current repeat moved to", () => {
    const weekly = todo({
      rrule: 'FREQ=WEEKLY',
      recurring: true,
      due: '2026-11-09T09:00:00Z',
      timezone: 'Europe/Berlin',
      recurrenceId: '2026-11-10T09:00:00Z',
    })
    expect(recurringLabel(t, weekly, null, prefs, now, 'Europe/Berlin')).toBe('Every week on Tuesday')
    const monthly = todo({
      rrule: 'FREQ=MONTHLY',
      recurring: true,
      due: allDay('2026-11-09'),
      dueAllDay: true,
      recurrenceId: allDay('2026-11-10'),
    })
    expect(recurringLabel(t, monthly, null, prefs, now, 'Europe/Berlin')).toBe('Every month on day 10')
  })

  it('names a series of dates without a rule', () => {
    const series = todo({ rrule: '', recurring: true, due: '2026-10-08T00:00:00Z', dueAllDay: true })
    expect(recurringLabel(t, series, null, prefs, now, 'Europe/Berlin')).toBe('Repeats on set dates')
  })
})

// A repeat of Tuesday, 10 November, at 10:00 in Berlin, moved to Monday, 9 November.
describe('taskRuleStart', () => {
  const dates = (p: Partial<TaskDates>): TaskDates => ({ start: null, startAllDay: false, due: null, dueAllDay: false, ...p })
  const moved = { recurrenceId: '2026-11-10T09:00:00Z', shown: dates({ due: '2026-11-09T09:00:00Z' }) }

  it('places a repeat at its place in the rule, not where it moved', () => {
    expect(taskRuleStart(moved)).toEqual(new Date(2026, 10, 10, 10))
  })

  it('moves that place as far as its dates move, from its start, else its due', () => {
    expect(taskRuleStart(moved, dates({ due: '2026-11-10T10:00:00Z' }))).toEqual(new Date(2026, 10, 11, 11))
    expect(taskRuleStart(moved, dates({ due: allDay('2026-11-10'), dueAllDay: true }))).toEqual(new Date(2026, 10, 11))
  })

  it('reads an all-day repeat by its date', () => {
    const allDayRepeat = { recurrenceId: allDay('2026-11-10'), shown: dates({ start: allDay('2026-11-09'), startAllDay: true }) }
    expect(taskRuleStart(allDayRepeat)).toEqual(new Date(2026, 10, 10))
  })

  it('has none without dates', () => {
    expect(taskRuleStart(moved, dates({}))).toBeNull()
    expect(taskRuleStart({ ...moved, shown: dates({}) })).toBeNull()
  })

  // FR-18: a New York series at 18:00 on Tuesdays is at midnight on Wednesdays here; the editor reads it in New York.
  it('reads the place on the wall clock of the zone given', () => {
    const ny = { recurrenceId: '2026-11-10T23:00:00Z', shown: dates({ due: '2026-11-10T23:00:00Z' }) }
    expect(taskRuleStart(ny, ny.shown, 'America/New_York')).toEqual(new Date(2026, 10, 10, 18))
    expect(taskRuleStart(ny)).toEqual(new Date(2026, 10, 11, 0))
    // Moved by a week and an hour, from a repeat another app moved a day early.
    const early = { ...ny, shown: dates({ due: '2026-11-09T23:00:00Z' }) }
    expect(taskRuleStart(early, dates({ due: '2026-11-17T00:00:00Z' }), 'America/New_York')).toEqual(new Date(2026, 10, 17, 19))
    // A date is the same everywhere.
    const allDayRepeat = { recurrenceId: allDay('2026-11-10'), shown: dates({ due: allDay('2026-11-10'), dueAllDay: true }) }
    expect(taskRuleStart(allDayRepeat, allDayRepeat.shown, 'America/New_York')).toEqual(new Date(2026, 10, 10))
  })
})

describe('occurrenceTask', () => {
  it('carries the occurrence\'s color, which is its override\'s or else the series\' (FR-06)', () => {
    const series = todo({ color: '#008080' })
    expect(occurrenceTask(occurrence({ color: '#ffa500' }), series)?.color).toBe('#ffa500')
    expect(occurrenceTask(occurrence({ color: '#008080' }), series)?.color).toBe('#008080')
    expect(occurrenceTask(occurrence(), todo())?.color).toBeUndefined()
  })

  it('places an all-day occurrence on its day', () => {
    const t = todo({ id: 't1' })
    const occ = occurrence({ due: allDay('2026-09-25'), dueAllDay: true, state: 'upcoming' })
    const task = occurrenceTask(occ, t)
    expect(task).toMatchObject({
      startsAt: new Date(2026, 8, 25),
      allDay: true,
      key: occ.key,
      occurrence: { state: 'upcoming', recurrenceId: occ.recurrenceId },
    })
    expect(task?.todo.id).toBe('t1')
  })

  it('keeps the wire dates of an all-day occurrence, which place it only as local dates', () => {
    const occ = occurrence({
      start: allDay('2026-09-24'),
      startAllDay: true,
      due: allDay('2026-09-25'),
      dueAllDay: true,
      state: 'upcoming',
    })
    expect(occurrenceTask(occ, todo())?.occurrence).toEqual({
      state: 'upcoming',
      recurrenceId: occ.recurrenceId,
      offRule: false,
      start: allDay('2026-09-24'),
      startAllDay: true,
      due: allDay('2026-09-25'),
      dueAllDay: true,
    })
  })

  it('keeps the wire dates of a timed occurrence and each date\'s own value type', () => {
    const occ = occurrence({
      start: '2026-09-25T08:00:00Z',
      startAllDay: false,
      due: allDay('2026-09-26'),
      dueAllDay: true,
    })
    expect(occurrenceTask(occ, todo())?.occurrence).toMatchObject({
      start: '2026-09-25T08:00:00Z',
      startAllDay: false,
      due: allDay('2026-09-26'),
      dueAllDay: true,
    })
  })

  it('keeps a missing start or due as the wire has it', () => {
    const occ = occurrence({ start: null, due: '2026-09-25T08:00:00Z', dueAllDay: false })
    const kept = occurrenceTask(occ, todo())?.occurrence
    expect(kept?.start).toBeNull()
    expect(kept?.due).toBe('2026-09-25T08:00:00Z')
  })

  it('keeps whether the repeat is off the rule', () => {
    expect(occurrenceTask(occurrence({ offRule: true }), todo())?.occurrence?.offRule).toBe(true)
    expect(occurrenceTask(occurrence({ offRule: false }), todo())?.occurrence?.offRule).toBe(false)
  })

  it('places a timed point occurrence as a 30-minute point', () => {
    const occ = occurrence({ due: '2026-09-25T08:00:00Z', dueAllDay: false })
    const task = occurrenceTask(occ, todo())
    expect(task).toMatchObject({
      point: true,
      startsAt: new Date(2026, 8, 25, 10),
      endsAt: new Date(2026, 8, 25, 10, 30),
    })
  })

  it('is null without dates', () => {
    expect(occurrenceTask(occurrence({ start: null, due: null }), todo())).toBeNull()
  })
})

describe('repeatOf', () => {
  const series = todo({
    rrule: 'FREQ=WEEKLY;BYDAY=MO,TH',
    recurring: true,
    due: allDay('2026-09-24'),
    dueAllDay: true,
    recurrenceId: allDay('2026-09-24'),
    next: { due: allDay('2026-09-28'), dueAllDay: true },
  })

  it('names the current repeat by its recurrence ID, with the dates it is shown on', () => {
    const occ = occurrence({
      recurrenceId: allDay('2026-09-24'),
      title: 'Own',
      due: allDay('2026-09-25'),
      state: 'current',
    })
    expect(repeatOf(occurrenceTask(occ, series)!)).toEqual({
      todo: series,
      recurrenceId: allDay('2026-09-24'),
      at: 'current',
      last: false,
      offRule: false,
      title: 'Own',
      shown: { start: null, startAllDay: false, due: allDay('2026-09-25'), dueAllDay: true },
    })
  })

  it('carries the color of the entry, which an occurrence\'s override can have changed (FR-06)', () => {
    const colored = todo({ ...series, color: '#008080' })
    expect(repeatOf(occurrenceTask(occurrence({ state: 'current', color: '#ffa500' }), colored)!)?.color).toBe('#ffa500')
    expect(repeatOf(occurrenceTask(occurrence({ state: 'current' }), series)!)?.color).toBeUndefined()
  })

  it('names a later repeat, and whether it is off the rule', () => {
    const occ = occurrence({ recurrenceId: allDay('2026-10-01'), due: allDay('2026-10-01'), state: 'upcoming', offRule: true })
    expect(repeatOf(occurrenceTask(occ, series)!)).toMatchObject({ at: 'upcoming', last: false, offRule: true })
  })

  it('marks the current repeat of a series without a next one as the last', () => {
    const last = { ...series, next: null }
    expect(repeatOf(occurrenceTask(occurrence({ state: 'current' }), last)!)?.last).toBe(true)
  })

  it('has no repeat for a plain task or a done repeat', () => {
    expect(repeatOf(toCalTask(todo({ due: allDay('2026-09-25'), dueAllDay: true }))!)).toBeNull()
    expect(repeatOf(occurrenceTask(occurrence({ state: 'done' }), series)!)).toBeNull()
  })
})

describe('currentRepeat', () => {
  it('is the current repeat of a series, shown on the series\' own dates and title', () => {
    const series = todo({
      title: 'Stretch',
      rrule: 'FREQ=DAILY',
      recurring: true,
      start: '2026-09-25T07:00:00Z',
      due: '2026-09-25T08:00:00Z',
      recurrenceId: '2026-09-25T07:00:00Z',
      next: { start: '2026-09-26T07:00:00Z', due: '2026-09-26T08:00:00Z' },
    })
    expect(currentRepeat(series)).toEqual({
      todo: series,
      recurrenceId: '2026-09-25T07:00:00Z',
      at: 'current',
      last: false,
      offRule: false,
      title: 'Stretch',
      shown: { start: '2026-09-25T07:00:00Z', startAllDay: false, due: '2026-09-25T08:00:00Z', dueAllDay: false },
    })
  })

  it('carries the series\' color, which the task list shows a repeat in (FR-06)', () => {
    const series = todo({ rrule: 'FREQ=DAILY', recurring: true, recurrenceId: '2026-09-25T07:00:00Z', color: '#008080' })
    expect(currentRepeat(series)?.color).toBe('#008080')
    expect(currentRepeat({ ...series, color: undefined })?.color).toBeUndefined()
  })

  it('is the last repeat without a next one', () => {
    const series = todo({ rrule: 'FREQ=DAILY', recurring: true, due: allDay('2026-09-25'), dueAllDay: true })
    expect(currentRepeat({ ...series, recurrenceId: allDay('2026-09-25') })?.last).toBe(true)
  })

  it('is null for a todo without a current repeat', () => {
    expect(currentRepeat(todo({ due: allDay('2026-09-25'), dueAllDay: true }))).toBeNull()
  })
})

describe('allRepeatsDates', () => {
  // Due Mondays and Thursdays at 9:00 in Berlin; the current repeat is Monday, 5 October.
  const series = todo({
    rrule: 'FREQ=WEEKLY;BYDAY=MO,TH',
    recurring: true,
    due: '2026-10-05T07:00:00Z',
    recurrenceId: '2026-10-05T07:00:00Z',
    next: { due: '2026-10-08T07:00:00Z' },
  })
  const timed = (due: string, start: string | null = null): TaskDates => ({
    start,
    startAllDay: false,
    due,
    dueAllDay: false,
  })
  /** The repeat of `todo` on Thursday, 8 October, shown on `shown`. */
  const thursday = (t: Todo, shown: TaskDates): TaskRepeat => ({
    todo: t,
    recurrenceId: '2026-10-08T07:00:00Z',
    at: 'upcoming',
    last: false,
    offRule: false,
    title: t.title,
    shown,
  })

  it('moves the series as far as a later repeat moved, on the wall clock', () => {
    // Thursday 9:00 to Friday 10:00: the series a day and an hour later, from Monday.
    const repeat = thursday(series, timed('2026-10-08T07:00:00Z'))
    expect(allRepeatsDates(repeat, timed('2026-10-09T08:00:00Z'))).toEqual(timed('2026-10-06T08:00:00.000Z'))
  })

  it('keeps the series\' dates where the repeat\'s stay', () => {
    const repeat = thursday(series, timed('2026-10-08T07:00:00Z'))
    expect(allRepeatsDates(repeat, repeat.shown)).toEqual(timed('2026-10-05T07:00:00Z'))
  })

  // A later repeat another app gave dates of another shape: what the user leaves as it is stays the series' own.
  it('keeps an all-day series all-day where a later repeat shown at a time stays', () => {
    const days = todo({ ...series, due: allDay('2026-10-05'), dueAllDay: true, recurrenceId: allDay('2026-10-05') })
    const repeat = thursday(days, timed('2026-10-08T07:00:00Z'))
    expect(allRepeatsDates(repeat, repeat.shown)).toEqual({
      start: null,
      startAllDay: false,
      due: allDay('2026-10-05'),
      dueAllDay: true,
    })
  })

  it("keeps the series without a start where a later repeat's own start stays", () => {
    const repeat = thursday(series, timed('2026-10-08T07:00:00Z', '2026-10-08T06:00:00Z'))
    expect(allRepeatsDates(repeat, repeat.shown)).toEqual(timed('2026-10-05T07:00:00Z'))
    // Only the due date moves: the series' moves as far, and it still has no start.
    expect(allRepeatsDates(repeat, timed('2026-10-08T08:00:00Z', '2026-10-08T06:00:00Z'))).toEqual(
      timed('2026-10-05T08:00:00.000Z'),
    )
  })

  it('keeps the series\' start where a later repeat without one stays', () => {
    const span = todo({ ...series, start: '2026-10-05T06:00:00Z' })
    const repeat = thursday(span, timed('2026-10-08T07:00:00Z'))
    expect(allRepeatsDates(repeat, repeat.shown)).toEqual(timed('2026-10-05T07:00:00Z', '2026-10-05T06:00:00Z'))
  })

  it('keeps the wall-clock time where the series and the repeat lie across the DST change', () => {
    // The current repeat on Thursday, 22 October at 9:00 summer time; the later one on the 29th at 9:00 winter time,
    // moved to Friday the 30th: the series moves to Friday the 23rd at 9:00 summer time.
    const october = todo({ ...series, due: '2026-10-22T07:00:00Z', recurrenceId: '2026-10-22T07:00:00Z' })
    const repeat = { ...thursday(october, timed('2026-10-29T08:00:00Z')), recurrenceId: '2026-10-29T08:00:00Z' }
    expect(allRepeatsDates(repeat, timed('2026-10-30T08:00:00Z'))).toEqual(timed('2026-10-23T07:00:00.000Z'))
  })

  it('moves each date by its own change', () => {
    // A span from 9:00 to 10:00 whose end the user moves to 11:00 at the later repeat.
    const span = todo({ ...series, start: '2026-10-05T07:00:00Z', due: '2026-10-05T08:00:00Z' })
    const repeat = thursday(span, timed('2026-10-08T08:00:00Z', '2026-10-08T07:00:00Z'))
    expect(allRepeatsDates(repeat, timed('2026-10-08T09:00:00Z', '2026-10-08T07:00:00Z'))).toEqual(
      timed('2026-10-05T09:00:00.000Z', '2026-10-05T07:00:00Z'),
    )
  })

  it("moves the series by the seconds a later repeat's due moved, so its due stays at or after its start", () => {
    // A start with seconds, as another app writes it, and a due moved to it: the editor sends the start's instant.
    const withSeconds = todo({
      ...series,
      start: '2026-10-05T08:00:30Z',
      due: '2026-10-05T09:00:00Z',
      recurrenceId: '2026-10-05T08:00:30Z',
      timezone: 'Europe/Berlin',
      dueTimezone: 'Europe/Berlin',
    })
    const shown = timed('2026-10-08T09:00:00Z', '2026-10-08T08:00:30Z')
    const repeat = { ...thursday(withSeconds, shown), recurrenceId: '2026-10-08T08:00:30Z' }
    expect(allRepeatsDates(repeat, { ...shown, due: '2026-10-08T08:00:30.000Z' })).toEqual(
      timed('2026-10-05T08:00:30.000Z', '2026-10-05T08:00:30Z'),
    )
  })

  it("gives a date the repeat gains, or turns into a time, the repeat's new one, moved back to the series", () => {
    // All-day on Mondays; at Thursday's repeat the user adds a start on Wednesday and gives the due date a time.
    const days = todo({ ...series, due: allDay('2026-10-05'), dueAllDay: true, recurrenceId: allDay('2026-10-05') })
    const repeat = thursday(days, { start: null, startAllDay: false, due: allDay('2026-10-08'), dueAllDay: true })
    const to = { start: allDay('2026-10-07'), startAllDay: true, due: '2026-10-08T08:00:00Z', dueAllDay: false }
    expect(allRepeatsDates(repeat, to)).toEqual({
      start: '2026-10-04T00:00:00.000Z',
      startAllDay: true,
      due: '2026-10-05T08:00:00.000Z',
      dueAllDay: false,
    })
  })

  // A later repeat another app gave a time in an all-day series, or a date in a timed one: its new time is the
  // user's, on the series' day, not shifted by the hours between the two shapes.
  it('gives the series the time a later repeat of another shape gets, on its own day', () => {
    const days = todo({ ...series, due: allDay('2026-10-05'), dueAllDay: true, recurrenceId: allDay('2026-10-05') })
    // Thursday at 9:00, moved to 10:00: Monday at 10:00.
    const atNine = thursday(days, timed('2026-10-08T07:00:00Z'))
    expect(allRepeatsDates(atNine, timed('2026-10-08T08:00:00Z'))).toEqual(timed('2026-10-05T08:00:00.000Z'))
    // Thursday all-day in a series at 9:00, given 10:00: Monday at 10:00.
    const dated = thursday(series, { start: null, startAllDay: false, due: allDay('2026-10-08'), dueAllDay: true })
    expect(allRepeatsDates(dated, timed('2026-10-08T08:00:00Z'))).toEqual(timed('2026-10-05T08:00:00.000Z'))
  })

  it('removes a date the repeat loses', () => {
    const span = todo({ ...series, start: '2026-10-05T06:00:00Z' })
    const repeat = thursday(span, timed('2026-10-08T07:00:00Z', '2026-10-08T06:00:00Z'))
    expect(allRepeatsDates(repeat, timed('2026-10-08T07:00:00Z'))).toEqual(timed('2026-10-05T07:00:00Z'))
  })

  // FR-18: with the zones of its rows, as the editor gives them, the series moves as the server moves it, from the
  // repeat's wall clock in the zone it was shown in to the one entered in the new zone, the series' own dates rebuilt
  // from their wall clock in the old zone, read in the new one, whatever the zones' offsets do between the series'
  // repeat and the later one.
  describe('in the zones of its rows', () => {
    const ny = 'America/New_York'
    // Due Tuesdays at 18:00 in New York: on 27 October on summer time (22:00Z), on 3 November on winter time.
    const newYork = todo({
      rrule: 'FREQ=WEEKLY',
      recurring: true,
      due: '2026-10-27T22:00:00Z',
      recurrenceId: '2026-10-27T22:00:00Z',
      timezone: ny,
      dueTimezone: ny,
      next: { due: '2026-11-03T23:00:00Z' },
    })
    const nov3: TaskRepeat = {
      todo: newYork,
      recurrenceId: '2026-11-03T23:00:00Z',
      at: 'upcoming',
      last: false,
      offRule: false,
      title: newYork.title,
      shown: timed('2026-11-03T23:00:00Z'),
    }
    const into = (zone: string) => ({ start: { shown: ny, entered: zone }, due: { shown: ny, entered: zone } })

    it.each([
      ['Tokyo', 'Asia/Tokyo', '2026-11-03T09:00:00Z', '2026-10-27T09:00:00.000Z'],
      ["Berlin, the browser's, as the ✕ sets it", 'Europe/Berlin', '2026-11-03T17:00:00Z', '2026-10-27T17:00:00.000Z'],
      ["Chicago, on New York's summer time", 'America/Chicago', '2026-11-04T00:00:00Z', '2026-10-27T23:00:00.000Z'],
      // Panama keeps New York's winter offset all year: the repeat's instant stays, the series' moves.
      ["Panama, at New York's winter offset", 'America/Panama', '2026-11-03T23:00:00Z', '2026-10-27T23:00:00.000Z'],
    ])('keeps the clock of the series at 18:00 in %s', (_, zone, entered, own) => {
      expect(allRepeatsDates(nov3, timed(entered), into(zone))).toEqual(timed(own))
    })

    it('moves the series as far as the repeat moved, from its old wall clock to the new one', () => {
      // Wednesday, 4 November at 9:00 in Tokyo: the series on Wednesday, 28 October at 9:00 there.
      expect(allRepeatsDates(nov3, timed('2026-11-04T00:00:00Z'), into('Asia/Tokyo'))).toEqual(
        timed('2026-10-28T00:00:00.000Z'),
      )
    })

    it('gives a date the repeat gains its time in the new zone, on the series\' day', () => {
      // A start at 17:00 in Tokyo on 3 November, the due kept at 18:00 there: both on 27 October in Tokyo.
      expect(allRepeatsDates(nov3, timed('2026-11-03T09:00:00Z', '2026-11-03T08:00:00Z'), into('Asia/Tokyo'))).toEqual(
        timed('2026-10-27T09:00:00.000Z', '2026-10-27T08:00:00.000Z'),
      )
    })

    it('moves a series that keeps its zone on that wall clock, across a change only that zone makes', () => {
      // The repeat a week later, on 10 November at 18:00: the series on 3 November at 18:00, New York's winter time.
      expect(allRepeatsDates(nov3, timed('2026-11-10T23:00:00Z'), into(ny))).toEqual(timed('2026-11-03T23:00:00.000Z'))
      // 19:00 instead of 18:00.
      expect(allRepeatsDates(nov3, timed('2026-11-04T00:00:00Z'), into(ny))).toEqual(timed('2026-10-27T23:00:00.000Z'))
    })

    // 3 November at 18:00 in New York is 4 November in Berlin: counted on Berlin's dates, the series' own due
    // would go to 26 October, and the server would put the weekly rule on Mondays.
    it("moves a row that loses its time back by the days of the zone it was shown in", () => {
      const dated = { start: null, startAllDay: false, due: allDay('2026-11-03'), dueAllDay: true }
      expect(allRepeatsDates(nov3, dated, into(ny))).toEqual({ ...dated, due: '2026-10-27T00:00:00.000Z' })
      // Also where the series' own time is another than the repeat's: whole days, the time goes.
      const at17 = { ...nov3, todo: { ...newYork, due: '2026-10-27T21:00:00Z' } }
      expect(allRepeatsDates(at17, dated, into(ny))).toEqual({ ...dated, due: '2026-10-27T00:00:00.000Z' })
    })

    it("gives a series in the browser's zone the result it has without zones", () => {
      // As 'keeps the wall-clock time where the series and the repeat lie across the DST change' above.
      const october = todo({ ...series, due: '2026-10-22T07:00:00Z', recurrenceId: '2026-10-22T07:00:00Z' })
      const repeat = { ...thursday(october, timed('2026-10-29T08:00:00Z')), recurrenceId: '2026-10-29T08:00:00Z' }
      const berlin = { shown: 'Europe/Berlin', entered: 'Europe/Berlin' }
      for (const to of [timed('2026-10-30T08:00:00Z'), timed('2026-10-29T09:00:00Z', '2026-10-29T08:00:00Z')]) {
        expect(allRepeatsDates(repeat, to, { start: berlin, due: berlin })).toEqual(allRepeatsDates(repeat, to))
      }
    })
  })
})

describe('canComplete', () => {
  it.each([
    ['upcoming', false],
    ['done', false],
    ['current', true],
  ] as const)('an occurrence in state %s -> %s', (state, expected) => {
    const task = occurrenceTask(occurrence({ state }), todo())!
    expect(canComplete(task)).toBe(expected)
  })

  it('is true for a plain todo', () => {
    const task = toCalTask(todo({ due: allDay('2026-09-25'), dueAllDay: true }))!
    expect(canComplete(task)).toBe(true)
  })

  it('is false for a todo whose rule is unsupported', () => {
    const task = toCalTask(todo({ due: allDay('2026-09-25'), dueAllDay: true, ruleUnsupported: true }))!
    expect(canComplete(task)).toBe(false)
  })
})

describe('canDrag', () => {
  const interval = todo({ recurring: true, rrule: 'FREQ=DAILY', due: allDay('2026-09-25'), dueAllDay: true })

  it.each([
    ['current', true],
    ['upcoming', true],
    ['done', false],
  ] as const)('an occurrence of an interval series in state %s -> %s', (state, expected) => {
    expect(canDrag(occurrenceTask(occurrence({ state }), interval)!)).toBe(expected)
  })

  it.each([
    ['current', true],
    ['upcoming', true],
    ['done', false],
  ] as const)('an occurrence of a series on fixed days in state %s -> %s', (state, expected) => {
    const fixed = { ...interval, rrule: 'FREQ=WEEKLY;BYDAY=MO,TH', fixedDays: true }
    expect(canDrag(occurrenceTask(occurrence({ state }), fixed)!)).toBe(expected)
  })

  it('is false for an upcoming occurrence of a series whose rule is unsupported', () => {
    const unsupported = { ...interval, ruleUnsupported: true }
    expect(canDrag(occurrenceTask(occurrence({ state: 'upcoming' }), unsupported)!)).toBe(false)
  })

  it('stays true for a plain, done task (unlike an occurrence)', () => {
    const t = todo({ due: allDay('2026-09-25'), dueAllDay: true, status: 'COMPLETED' })
    expect(canDrag(toCalTask(t)!)).toBe(true)
  })

  it('is false for a todo whose rule is unsupported', () => {
    const t = todo({ due: allDay('2026-09-25'), dueAllDay: true, ruleUnsupported: true })
    expect(canDrag(toCalTask(t)!)).toBe(false)
  })
})

describe('shiftedTask', () => {
  it('moves a span by days and minutes', () => {
    const task = toCalTask(todo({ start: '2026-09-25T07:00:00Z', due: '2026-09-25T09:00:00Z' }))!
    expect(shiftedTask(task, 2, 30)).toMatchObject({
      startsAt: new Date(2026, 8, 27, 9, 30),
      endsAt: new Date(2026, 8, 27, 11, 30),
    })
  })

  it('gives a point its full length again once it leaves midnight behind', () => {
    // 23:45 local: a point cut short to 15 minutes at midnight.
    const task = toCalTask(todo({ due: '2026-09-25T21:45:00Z' }))!
    expect(shiftedTask(task, 0, -60)).toMatchObject({
      startsAt: new Date(2026, 8, 25, 22, 45),
      endsAt: new Date(2026, 8, 25, 23, 15),
    })
  })

  it('cuts a point short at midnight once it reaches it', () => {
    const task = toCalTask(todo({ due: '2026-09-25T20:00:00Z' }))! // 22:00 local
    expect(shiftedTask(task, 1, 105)).toMatchObject({
      startsAt: new Date(2026, 8, 26, 23, 45),
      endsAt: new Date(2026, 8, 27),
    })
  })
})

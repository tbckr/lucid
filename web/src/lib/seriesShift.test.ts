/// <reference types="node" />
import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'
import { type TaskDates, type TaskRepeat } from './calendarTasks'
import {
  eventRuleClock,
  eventRuleStart,
  inPhase,
  moveAllRefusal,
  ruleInZone,
  seriesShift,
  type ShiftReason,
  taskMoveRefusal,
  taskRuleClock,
  taskRuleRefusal,
  taskShiftRefusal,
} from './seriesShift'
import { wallDate } from './zones'
import { todo } from '@/test/fixtures'

/** One row of the shared case table (FR-17), also read by the Go test. */
interface SeriesShiftCase {
  name: string
  rule: string
  from: string
  to: string
  want: string | null
}

// Indirected through a variable: written inline, Vite's import-analysis
// plugin statically rewrites `new URL('...', import.meta.url)` into a dev-
// server asset URL (relative to `self.location`, not the file system),
// which breaks under jsdom (`self.location` is `http://...`, not `file://`).
const moduleUrl = import.meta.url
const casesUrl = new URL('../../../internal/caldav/testdata/series-shift.json', moduleUrl)
const cases = JSON.parse(readFileSync(casesUrl, 'utf-8')) as SeriesShiftCase[]

/**
 * One row of the shared case table of a task series' moves (FR-17), also read by the Go test: its later repeat moved
 * from `shown` to `to`, the series from `current`, each on the series' wall clock; `byDays` for a move between a date
 * and a time. Rows with `newRule` change the rule too, and, for a rule, give `start`, where the series starts over, and
 * `edited`, the repeat's first date as entered.
 */
interface RepeatMoveCase {
  name: string
  rule: string
  newRule?: string
  current: string
  shown: string
  to: string
  start?: string
  edited?: string
  byDays?: boolean
  want: ShiftReason | null
}

const repeatMoveCasesUrl = new URL('../../../internal/caldav/testdata/task-repeat-move.json', moduleUrl)
const repeatMoveCases = JSON.parse(readFileSync(repeatMoveCasesUrl, 'utf-8')) as RepeatMoveCase[]

describe('seriesShift', () => {
  it.each(cases)('$name', ({ rule, from, to, want }) => {
    expect(seriesShift(rule, from, to)).toBe(want)
  })

  // Not in the shared table: Go's rulePart normalizes part names but not
  // values, so a non-upper-case FREQ falls through weeklySimpleByDay to
  // case 3 (internal/caldav/seriesshift.go:110) — matched here exactly,
  // rather than fixed, so the browser and server agree.
  it('matches Go case-sensitively for a non-upper-case FREQ', () => {
    expect(seriesShift('freq=weekly;byday=mo', '2026-03-09T09:00', '2026-03-10T09:00')).toBe(null)
  })
})

describe('taskShiftRefusal', () => {
  it.each(repeatMoveCases.filter((c) => c.newRule === undefined))('$name', ({ rule, current, shown, to, byDays, want }) => {
    expect(taskShiftRefusal(rule, current, shown, to, byDays ?? false)).toBe(want)
  })
})

describe('taskRuleRefusal', () => {
  const rows = repeatMoveCases.filter((c) => c.newRule !== undefined)
  it.each(rows)('$name', ({ rule, newRule, current, shown, to, start, edited, byDays, want }) => {
    if (newRule) {
      expect(start).toBeDefined()
      expect(edited).toBeDefined()
    }
    expect(taskRuleRefusal(rule, newRule!, current, shown, to, start ?? '', edited ?? '', byDays ?? false)).toBe(want)
  })
})

// FR-17: whether a series from a start counts a rule's INTERVAL in the periods of a later date, the cases of the
// server's TestInPhase.
describe('inPhase', () => {
  const tuesday = '2026-10-06T10:00'
  it.each([
    ['FREQ=WEEKLY;INTERVAL=2', '2026-11-06T10:00', true],
    ['FREQ=WEEKLY;INTERVAL=2', '2026-11-13T10:00', false],
    ['FREQ=WEEKLY;INTERVAL=2', '2026-10-11T10:00', true],
    ['FREQ=WEEKLY;INTERVAL=2;WKST=SU', '2026-10-11T10:00', false],
    ['FREQ=MONTHLY;INTERVAL=3', '2027-01-13T10:00', true],
    ['FREQ=MONTHLY;INTERVAL=3', '2026-12-13T10:00', false],
    ['FREQ=YEARLY;INTERVAL=2', '2028-03-01T10:00', true],
    ['FREQ=YEARLY;INTERVAL=2', '2027-03-01T10:00', false],
    ['FREQ=DAILY;INTERVAL=3', '2026-10-09T10:00', true],
    ['FREQ=DAILY;INTERVAL=3', '2026-10-10T10:00', false],
    ['FREQ=HOURLY;INTERVAL=5', '2026-10-07T11:00', true],
    ['FREQ=HOURLY;INTERVAL=5', '2026-10-07T12:00', false],
    ['FREQ=MINUTELY;INTERVAL=15', '2026-10-06T10:45', true],
    ['FREQ=MINUTELY;INTERVAL=15', '2026-10-06T10:50', false],
    ['FREQ=SECONDLY;INTERVAL=7', '2026-10-06T10:07', true],
    ['FREQ=SECONDLY;INTERVAL=7', '2026-10-06T10:01', false],
    ['FREQ=WEEKLY', '2026-11-13T10:00', true],
    ['FREQ=WEEKLY;INTERVAL=x', '2026-11-13T10:00', true],
    ['FREQ=WEEKLY;INTERVAL=2;WKST=XX', '2026-11-13T10:00', true],
    ['FREQ=SOMETIMES;INTERVAL=2', '2026-11-13T10:00', true],
  ] as const)('%s at %s', (rule, edited, want) => {
    expect(inPhase(rule, tuesday, edited)).toBe(want)
  })

  it('counts back from a later start too', () => {
    expect(inPhase('FREQ=WEEKLY;INTERVAL=2', '2026-11-13T10:00', '2026-10-06T10:00')).toBe(false)
    expect(inPhase('FREQ=WEEKLY;INTERVAL=2', '2026-11-06T10:00', '2026-10-06T10:00')).toBe(true)
  })
})

// Whether the series can follow at all (`null`), judged on the right day and time.
describe('moveAllRefusal: the wall clock it judges', () => {
  it('follows a weekday move in Berlin', () => {
    const event = {
      rrule: 'FREQ=WEEKLY;BYDAY=MO',
      allDay: false,
      timezone: 'Europe/Berlin',
      start: '2026-03-09T08:00:00Z',
      startsAt: new Date('2026-03-09T09:00:00+01:00'), // Monday, CET
    }
    const newStart = new Date('2026-03-10T09:00:00+01:00') // Tuesday, CET
    expect(moveAllRefusal(event, newStart)).toBeNull()
  })

  it('rejects a day move but allows a time-only move for BYMONTHDAY', () => {
    const event = {
      rrule: 'FREQ=MONTHLY;BYMONTHDAY=15',
      allDay: false,
      timezone: 'Europe/Berlin',
      start: '2026-03-15T08:00:00Z',
      startsAt: new Date('2026-03-15T09:00:00+01:00'),
    }
    const nextDay = new Date('2026-03-16T09:00:00+01:00')
    expect(moveAllRefusal(event, nextDay)).toBe('fixedDays')

    const sameDayLater = new Date('2026-03-15T11:00:00+01:00')
    expect(moveAllRefusal(event, sameDayLater)).toBeNull()
  })

  it('judges the day in the event zone, not the browser zone', () => {
    const event = {
      rrule: 'FREQ=MONTHLY;BYMONTHDAY=9',
      allDay: false,
      timezone: 'America/New_York',
      start: '2026-03-09T21:00:00Z',
      startsAt: new Date('2026-03-09T21:00:00Z'), // 17:00 EDT, Monday
    }
    // 23:30Z is 00:30 Tuesday in Berlin, but 19:30 Monday in New York.
    const newStart = new Date('2026-03-09T23:30:00Z')
    expect(moveAllRefusal(event, newStart)).toBeNull()
  })

  // The server reads a time in UTC ("Z"), a floating one and one in a zone it can't resolve in UTC, and reports no
  // zone for them: the browser's zone must not decide what it allows.
  it.each(['Europe/Berlin', 'America/New_York', 'Asia/Tokyo'])(
    'counts the days of a series without a zone in UTC, with the browser in %s',
    (browserZone) => {
      const originalTz = process.env.TZ
      process.env.TZ = browserZone
      try {
        const at = (start: string) => ({
          rrule: 'FREQ=MONTHLY;BYMONTHDAY=9',
          allDay: false,
          timezone: '',
          start,
          startsAt: new Date(start),
        })
        // 23:30 UTC on Monday, 9 March: 00:30 UTC is Tuesday, wherever the browser is.
        expect(moveAllRefusal(at('2026-03-09T23:30:00Z'), new Date('2026-03-10T00:30:00Z'))).toBe('fixedDays')
        // 22:30 to 23:15 UTC stays on Monday, though in Berlin it crosses midnight.
        expect(moveAllRefusal(at('2026-03-09T22:30:00Z'), new Date('2026-03-09T23:15:00Z'))).toBeNull()
      } finally {
        process.env.TZ = originalTz
      }
    },
  )

  it('derives all-day wall clocks from the UTC calendar date', () => {
    const event = {
      rrule: 'FREQ=WEEKLY;BYDAY=MO',
      allDay: true,
      timezone: '',
      start: '2026-03-09T00:00:00Z', // Monday
      startsAt: new Date(2026, 2, 9),
    }
    const newStart = new Date('2026-03-10T00:00:00Z') // Tuesday
    expect(moveAllRefusal(event, newStart)).toBeNull()
  })

  // FR-17: all-day events are date-only on the wire (UTC midnight). Reading
  // their day through the environment's local getters, as the old
  // implementation did, shifts it west of UTC: an unchanged series looked
  // moved by a day in America/New_York even though nothing changed.
  it('judges an unchanged all-day series the same regardless of the local time zone', () => {
    const originalTz = process.env.TZ
    process.env.TZ = 'America/New_York'
    try {
      const event = {
        rrule: 'FREQ=MONTHLY;BYMONTHDAY=25',
        allDay: true,
        timezone: '',
        start: '2026-09-25T00:00:00Z',
        startsAt: new Date(2026, 8, 25),
      }
      expect(moveAllRefusal(event, new Date('2026-09-25T00:00:00Z'))).toBeNull()
      expect(moveAllRefusal(event, new Date('2026-09-26T00:00:00Z'))).toBe('fixedDays')
    } finally {
      process.env.TZ = originalTz
    }
  })
})

describe('moveAllRefusal', () => {
  /** A timed Berlin series whose shown occurrence starts at `startsAt`. */
  function series(rrule: string, startsAt: string) {
    return {
      rrule,
      allDay: false,
      timezone: 'Europe/Berlin',
      start: new Date(startsAt).toISOString(),
      startsAt: new Date(startsAt),
    }
  }

  it('allows a move the series can follow', () => {
    const event = series('FREQ=WEEKLY;BYDAY=MO', '2026-03-09T09:00:00+01:00') // Monday
    const tuesday = new Date('2026-03-10T09:00:00+01:00')
    expect(moveAllRefusal(event, tuesday)).toBeNull()
  })

  it('refuses another day of a monthly series on fixed days', () => {
    const event = series('FREQ=MONTHLY;BYMONTHDAY=15', '2026-03-15T09:00:00+01:00')
    const nextDay = new Date('2026-03-16T09:00:00+01:00')
    expect(moveAllRefusal(event, nextDay)).toBe('fixedDays')
  })

  it('refuses another time when the rule fixes the hour', () => {
    const event = series('FREQ=DAILY;BYHOUR=9', '2026-03-09T09:00:00+01:00')
    const later = new Date('2026-03-09T10:00:00+01:00')
    expect(moveAllRefusal(event, later)).toBe('fixedTimes')
  })

  it('refuses another day even when the rule fixes the hour', () => {
    // BYHOUR is another BY part: no rotation, so Monday -> Wednesday is refused.
    const event = series('FREQ=WEEKLY;BYDAY=MO;BYHOUR=9', '2026-03-09T09:00:00+01:00')
    const wednesday = new Date('2026-03-11T09:00:00+01:00')
    expect(moveAllRefusal(event, wednesday)).toBe('fixedDays')
  })

  it('blames the time when only the time keeps the series from following', () => {
    // Every day at 09:00: the day is not what the rule fixes, the hour is.
    const event = series('FREQ=DAILY;BYHOUR=9', '2026-03-09T09:00:00+01:00')
    const nextDayLater = new Date('2026-03-10T10:00:00+01:00')
    expect(moveAllRefusal(event, nextDayLater)).toBe('fixedTimes')
  })

  it('always blames the days for an all-day event', () => {
    const event = {
      rrule: 'FREQ=MONTHLY;BYMONTHDAY=15',
      allDay: true,
      timezone: '',
      start: '2026-03-15T00:00:00Z',
      startsAt: new Date(2026, 2, 15),
    }
    expect(moveAllRefusal(event, new Date('2026-03-16T00:00:00Z'))).toBe('fixedDays')
  })

  // The server moves the series by the distance the exception moves, from its place in the rule: an exception at
  // another time of day than its series crosses midnight where the series does not, or the other way round (#6).
  describe('of an exception at another time of day', () => {
    /** The April event of a series at 09:30 in Berlin on the 15th, moved to `startsAt`. */
    function exception(startsAt: string) {
      return { ...series('FREQ=MONTHLY;BYMONTHDAY=15', startsAt), recurrenceId: '2025-04-15T07:30:00Z' }
    }

    it('allows a move that keeps the series on its day', () => {
      // 23:30 to 00:30 the next day moves the series from 09:30 to 10:30 on the 15th.
      const event = exception('2025-04-15T23:30:00+02:00')
      expect(moveAllRefusal(event, new Date('2025-04-16T00:30:00+02:00'))).toBeNull()
    })

    it('refuses a move that takes the series to another day', () => {
      // 00:30 to 23:30 on the 16th moves the series by 23 hours, from 09:30 on the 15th to 08:30 on the 16th.
      const event = exception('2025-04-16T00:30:00+02:00')
      expect(moveAllRefusal(event, new Date('2025-04-16T23:30:00+02:00'))).toBe('fixedDays')
    })
  })
})

// FR-17: the shift check of a task series is the events' `seriesShift`, measured from a repeat's RECURRENCE-ID by
// the distance its shown dates move.
describe('taskMoveRefusal', () => {
  /**
   * A repeat of the series `rrule` (in `timezone`) named `rid`, shown on `shown`; the current repeat is named
   * `current` and shown on `currentShown`, else on `shown`.
   */
  function repeat(p: {
    rrule: string
    timezone?: string
    current: string
    currentShown?: TaskDates
    rid: string
    shown: TaskDates
    at?: TaskRepeat['at']
  }): TaskRepeat {
    return {
      todo: todo({
        rrule: p.rrule,
        recurring: true,
        timezone: p.timezone,
        recurrenceId: p.current,
        ...(p.currentShown ?? p.shown),
      }),
      recurrenceId: p.rid,
      at: p.at ?? 'current',
      last: false,
      offRule: false,
      title: 'Task',
      shown: p.shown,
    }
  }
  const timed = (due: string): TaskDates => ({ start: null, startAllDay: false, due, dueAllDay: false })
  const date = (day: string): TaskDates => ({ start: null, startAllDay: false, due: `${day}T00:00:00Z`, dueAllDay: true })

  it('lets an all-day weekly series follow from Monday to Tuesday', () => {
    const monday = repeat({
      rrule: 'FREQ=WEEKLY;BYDAY=MO,TH',
      current: '2026-03-09T00:00:00Z',
      rid: '2026-03-09T00:00:00Z',
      shown: date('2026-03-09'),
    })
    expect(taskMoveRefusal(monday, date('2026-03-10'), 'repeat')).toBeNull()
  })

  it('reads an all-day repeat by its UTC date west of UTC too', () => {
    const originalTz = process.env.TZ
    process.env.TZ = 'America/New_York'
    try {
      const fifteenth = repeat({
        rrule: 'FREQ=MONTHLY;BYMONTHDAY=15',
        current: '2026-03-15T00:00:00Z',
        rid: '2026-03-15T00:00:00Z',
        shown: date('2026-03-15'),
      })
      expect(taskMoveRefusal(fifteenth, date('2026-03-15'), 'repeat')).toBeNull()
      expect(taskMoveRefusal(fifteenth, date('2026-03-16'), 'repeat')).toBe('fixedDays')
    } finally {
      process.env.TZ = originalTz
    }
  })

  it('counts the days of a timed series in its own zone', () => {
    // 23:30 in Berlin on Monday, 9 March; an hour later is Tuesday there, but still Monday in New York.
    const late = {
      rrule: 'FREQ=MONTHLY;BYMONTHDAY=9',
      current: '2026-03-09T22:30:00Z',
      rid: '2026-03-09T22:30:00Z',
      shown: timed('2026-03-09T22:30:00Z'),
    }
    const hourLater = timed('2026-03-09T23:30:00Z')
    expect(taskMoveRefusal(repeat({ ...late, timezone: 'Europe/Berlin' }), hourLater, 'repeat')).toBe('fixedDays')
    expect(taskMoveRefusal(repeat({ ...late, timezone: 'America/New_York' }), hourLater, 'repeat')).toBeNull()
  })

  // The server reads a time in UTC ("Z"), a floating one and one in a zone it can't resolve in UTC, and reports no
  // zone for them: the browser's zone must not decide what it allows.
  it.each(['Europe/Berlin', 'America/New_York', 'Asia/Tokyo'])(
    'counts the days of a series without a zone in UTC, with the browser in %s',
    (browserZone) => {
      const originalTz = process.env.TZ
      process.env.TZ = browserZone
      try {
        // 23:30 UTC on Monday, 9 March: 00:30 UTC is Tuesday, wherever the browser is.
        const lateUtc = repeat({
          rrule: 'FREQ=MONTHLY;BYMONTHDAY=9',
          current: '2026-03-09T23:30:00Z',
          rid: '2026-03-09T23:30:00Z',
          shown: timed('2026-03-09T23:30:00Z'),
        })
        expect(taskMoveRefusal(lateUtc, timed('2026-03-10T00:30:00Z'), 'repeat')).toBe('fixedDays')
        // 22:30 to 23:15 UTC stays on Monday, though in Berlin it crosses midnight.
        const earlierUtc = repeat({
          rrule: 'FREQ=MONTHLY;BYMONTHDAY=9',
          current: '2026-03-09T22:30:00Z',
          rid: '2026-03-09T22:30:00Z',
          shown: timed('2026-03-09T22:30:00Z'),
        })
        expect(taskMoveRefusal(earlierUtc, timed('2026-03-09T23:15:00Z'), 'repeat')).toBeNull()
      } finally {
        process.env.TZ = originalTz
      }
    },
  )

  // FR-17: an all-day series given a time takes it on the wall clock of the zone the write names (its `timezone`),
  // where the server writes it (seriesForm) and reads the move: not in UTC, where east or west of it the time can lie
  // on another day. Run in the browser's zone too, which must not decide it either.
  it.each([
    // 08:00 on Thursday, 5 November in Tokyo is 23:00 UTC on the 4th.
    { zone: 'Asia/Tokyo', on: '2026-11-04T23:00:00Z', dayLater: '2026-11-05T23:00:00Z' },
    // 20:00 on the 5th in New York is 01:00 UTC on the 6th.
    { zone: 'America/New_York', on: '2026-11-06T01:00:00Z', dayLater: '2026-11-07T01:00:00Z' },
  ])('reads a time given to an all-day series in the zone of the write, in $zone', ({ zone, on, dayLater }) => {
    const originalTz = process.env.TZ
    process.env.TZ = zone
    try {
      const fifth = repeat({
        rrule: 'FREQ=MONTHLY;BYMONTHDAY=5',
        current: '2026-11-05T00:00:00Z',
        rid: '2026-11-05T00:00:00Z',
        shown: date('2026-11-05'),
      })
      expect(taskMoveRefusal(fifth, { ...timed(on), timezone: zone }, 'repeat')).toBeNull()
      expect(taskMoveRefusal(fifth, { ...timed(on), timezone: zone }, 'current')).toBeNull()
      expect(taskMoveRefusal(fifth, { ...timed(dayLater), timezone: zone }, 'repeat')).toBe('fixedDays')
      // A write without a zone gets its time in UTC, as the server reads it then: another day.
      expect(taskMoveRefusal(fifth, timed(on), 'repeat')).toBe('fixedDays')
    } finally {
      process.env.TZ = originalTz
    }
  })

  it("reads a timed series without a zone in UTC, whatever zone the write names", () => {
    // 23:30 UTC on Monday, 9 March, an hour later: 00:30 UTC is Tuesday, though 09:30 in Tokyo is still Tuesday's start.
    const lateUtc = repeat({
      rrule: 'FREQ=MONTHLY;BYMONTHDAY=9',
      current: '2026-03-09T23:30:00Z',
      rid: '2026-03-09T23:30:00Z',
      shown: timed('2026-03-09T23:30:00Z'),
    })
    expect(taskMoveRefusal(lateUtc, { ...timed('2026-03-10T00:30:00Z'), timezone: 'America/New_York' }, 'repeat')).toBe(
      'fixedDays',
    )
  })

  it('measures from the recurrence ID by the distance the shown dates move', () => {
    // A repeat at 23:30 on the 9th in Berlin, which another app shows at 10:00 instead: an hour later moves the rule
    // from 23:30 past midnight, off its day; a quarter of an hour later keeps it there.
    const elsewhere = repeat({
      rrule: 'FREQ=MONTHLY;BYMONTHDAY=9',
      timezone: 'Europe/Berlin',
      current: '2026-03-09T22:30:00Z',
      rid: '2026-03-09T22:30:00Z',
      shown: timed('2026-03-09T09:00:00Z'),
    })
    expect(taskMoveRefusal(elsewhere, timed('2026-03-09T10:00:00Z'), 'repeat')).toBe('fixedDays')
    expect(taskMoveRefusal(elsewhere, timed('2026-03-09T09:15:00Z'), 'repeat')).toBeNull()
  })

  it('measures "all" from a later repeat from the current repeat\'s recurrence ID', () => {
    // Daily at 02:30 in Berlin in March and April. On Sunday, 29 March, summer time begins and 02:30 does not exist,
    // so the current repeat is at 03:30 there (the server's RECURRENCE-ID 01:30Z); the next one is at 02:30 on
    // Monday. The same move of the later repeat can cross midnight from one of them and not from the other.
    const later = repeat({
      rrule: 'FREQ=DAILY;BYMONTH=3,4',
      timezone: 'Europe/Berlin',
      current: '2026-03-29T01:30:00Z',
      currentShown: timed('2026-03-29T01:30:00Z'),
      rid: '2026-03-30T00:30:00Z',
      shown: timed('2026-03-30T00:30:00Z'),
      at: 'upcoming',
    })
    // 21 hours later, to 23:30 on Monday: from the later repeat it stays on its day, from 03:30 on Sunday it does not.
    const lateMonday = timed('2026-03-30T21:30:00Z')
    expect(taskMoveRefusal(later, lateMonday, 'repeat')).toBeNull()
    expect(taskMoveRefusal(later, lateMonday, 'current')).toBe('fixedDays')
    // 3 hours earlier, to 23:30 on Sunday: from the later repeat it leaves its day, from 03:30 on Sunday it does not.
    const lateSunday = timed('2026-03-29T21:30:00Z')
    expect(taskMoveRefusal(later, lateSunday, 'repeat')).toBe('fixedDays')
    expect(taskMoveRefusal(later, lateSunday, 'current')).toBeNull()
  })

  it('blames the times when the rule fixes them and the clock moves', () => {
    const nine = repeat({
      rrule: 'FREQ=DAILY;BYHOUR=9',
      timezone: 'Europe/Berlin',
      current: '2026-03-09T08:00:00Z',
      rid: '2026-03-09T08:00:00Z',
      shown: timed('2026-03-09T08:00:00Z'),
    })
    expect(taskMoveRefusal(nine, timed('2026-03-09T09:00:00Z'), 'repeat')).toBe('fixedTimes')
    expect(taskMoveRefusal(nine, timed('2026-03-10T09:00:00Z'), 'repeat')).toBe('fixedTimes')
    // Another day at the same time: the rule fixes no days, but it lets no move change the day either.
    expect(taskMoveRefusal(nine, timed('2026-03-10T08:00:00Z'), 'repeat')).toBe('fixedDays')
  })

  it('anchors on the start, else the due', () => {
    const spanning = repeat({
      rrule: 'FREQ=MONTHLY;BYMONTHDAY=15',
      timezone: 'Europe/Berlin',
      current: '2026-03-15T08:00:00Z',
      rid: '2026-03-15T08:00:00Z',
      shown: { start: '2026-03-15T08:00:00Z', startAllDay: false, due: '2026-03-16T08:00:00Z', dueAllDay: false },
    })
    // Only the due moves: the start, which anchors it, stays on its day.
    const longer = { start: '2026-03-15T08:00:00Z', startAllDay: false, due: '2026-03-18T08:00:00Z', dueAllDay: false }
    expect(taskMoveRefusal(spanning, longer, 'repeat')).toBeNull()
    const startLater = { ...longer, start: '2026-03-16T08:00:00Z' }
    expect(taskMoveRefusal(spanning, startLater, 'repeat')).toBe('fixedDays')
  })

  it('moves a repeat between a time and a date by its change of date alone', () => {
    // A repeat of 09:00 on the 15th in Berlin, which another app moved to 10:00, made an all-day task on the same day:
    // no day moves, as on the server. Counting the hours, the rule would go back to 23:00 on the 14th.
    const moved = repeat({
      rrule: 'FREQ=MONTHLY;BYMONTHDAY=15',
      timezone: 'Europe/Berlin',
      current: '2026-03-15T08:00:00Z',
      rid: '2026-03-15T08:00:00Z',
      shown: timed('2026-03-15T09:00:00Z'),
    })
    expect(taskMoveRefusal(moved, date('2026-03-15'), 'repeat')).toBeNull()
    expect(taskMoveRefusal(moved, date('2026-03-16'), 'repeat')).toBe('fixedDays')
  })

  it('has nothing to refuse without dates to move to', () => {
    const fifteenth = repeat({
      rrule: 'FREQ=MONTHLY;BYMONTHDAY=15',
      current: '2026-03-15T00:00:00Z',
      rid: '2026-03-15T00:00:00Z',
      shown: date('2026-03-15'),
    })
    expect(
      taskMoveRefusal(fifteenth, { start: null, startAllDay: false, due: null, dueAllDay: false }, 'repeat'),
    ).toBeNull()
  })

  // FR-17: "all repeats" saved in the editor at a later repeat, which names it (`instanceStart`), moves the series by
  // the months and days that repeat moves, where every repeat can follow, as the server measures it.
  describe('of all repeats saved at a later repeat', () => {
    // Monthly at 9:00 in Berlin from Saturday, 31 January 2026, the current repeat; the next is on 31 March.
    const monthEnd = repeat({
      rrule: 'FREQ=MONTHLY',
      timezone: 'Europe/Berlin',
      current: '2026-01-31T08:00:00Z',
      currentShown: timed('2026-01-31T08:00:00Z'),
      rid: '2026-03-31T07:00:00Z',
      shown: timed('2026-03-31T07:00:00Z'),
      at: 'upcoming',
    })

    it('refuses a move to a day some months lack, which the check from the current repeat lets through', () => {
      // To 30 April: the current repeat would go to 30 February, which runs over into March.
      expect(taskMoveRefusal(monthEnd, timed('2026-04-30T07:00:00Z'), 'named')).toBe('offMonth')
      expect(taskMoveRefusal(monthEnd, timed('2026-04-30T07:00:00Z'), 'current')).toBeNull()
      // To 20 April: every month has the 20th.
      expect(taskMoveRefusal(monthEnd, timed('2026-04-20T07:00:00Z'), 'named')).toBeNull()
      // A change of time alone moves no day.
      expect(taskMoveRefusal(monthEnd, timed('2026-03-31T08:00:00Z'), 'named')).toBeNull()
    })

    it('refuses a change of date at a repeat another app shows on another day of the month', () => {
      const elsewhere = { ...monthEnd, shown: timed('2026-04-01T07:00:00Z') }
      expect(taskMoveRefusal(elsewhere, timed('2026-04-02T07:00:00Z'), 'named')).toBe('offDay')
      expect(taskMoveRefusal(elsewhere, timed('2026-04-01T08:00:00Z'), 'named')).toBeNull()
    })

    it('reads the date entered in the zone the write names', () => {
      // On the 15th at 9:00 in Berlin; the repeat of 15 March moved to 23:30 UTC on the 28th, which is 00:30 on the
      // 29th in Berlin, a day February 2026 lacks, but 19:30 on the 28th in New York, a day every month has.
      const fifteenth = repeat({
        rrule: 'FREQ=MONTHLY',
        timezone: 'Europe/Berlin',
        current: '2026-01-15T08:00:00Z',
        currentShown: timed('2026-01-15T08:00:00Z'),
        rid: '2026-03-15T08:00:00Z',
        shown: timed('2026-03-15T08:00:00Z'),
        at: 'upcoming',
      })
      expect(taskMoveRefusal(fifteenth, timed('2026-03-28T23:30:00Z'), 'named')).toBe('offMonth')
      expect(
        taskMoveRefusal(fifteenth, { ...timed('2026-03-28T23:30:00Z'), timezone: 'America/New_York' }, 'named'),
      ).toBeNull()
    })

    it('measures a move between a time and a date by its days alone', () => {
      expect(taskMoveRefusal(monthEnd, date('2026-04-30'), 'named')).toBe('offMonth')
      expect(taskMoveRefusal(monthEnd, date('2026-04-20'), 'named')).toBeNull()
    })

    // A series due on the 8th of each month at 9:00 in Berlin, without a start, whose repeat of 8 November another app
    // gave a start of its own the day before.
    const ownStart = repeat({
      rrule: 'FREQ=MONTHLY;BYMONTHDAY=8',
      timezone: 'Europe/Berlin',
      current: '2026-10-08T07:00:00Z',
      currentShown: timed('2026-10-08T07:00:00Z'),
      rid: '2026-11-08T08:00:00Z',
      shown: { start: '2026-11-07T08:00:00Z', startAllDay: false, due: '2026-11-08T08:00:00Z', dueAllDay: false },
      at: 'upcoming',
    })

    it('says the series would have no date left where its only one is removed', () => {
      const startAlone = { start: '2026-11-07T08:00:00Z', startAllDay: false, due: null, dueAllDay: false }
      expect(taskMoveRefusal(ownStart, startAlone, 'named')).toBe('noDate')
    })

    it("measures on the due where the start is the repeat's own, kept, moved or removed", () => {
      const kept = { ...ownStart.shown, start: '2026-11-06T08:00:00Z' }
      expect(taskMoveRefusal(ownStart, kept, 'named')).toBeNull()
      // The start the repeat measures from, the day before its due, moved: this and following can't follow.
      expect(taskMoveRefusal(ownStart, kept, 'repeat')).toBe('fixedDays')
      // Removed, the due stays on its day.
      expect(taskMoveRefusal(ownStart, timed('2026-11-08T08:00:00Z'), 'named')).toBeNull()
      expect(taskMoveRefusal(ownStart, timed('2026-11-09T08:00:00Z'), 'named')).toBe('fixedDays')
    })

    const spanning = (start: string, due: string): TaskDates => ({ start, startAllDay: false, due, dueAllDay: false })
    const startOnly = (start: string): TaskDates => ({ start, startAllDay: false, due: null, dueAllDay: false })
    /** Monthly at 9:00 in Berlin from `current`, due `due`, its repeat `rid` shown from `start` to `shownDue`. */
    const monthlyFrom = (current: string, due: string, rid: string, shownDue: string) =>
      repeat({
        rrule: 'FREQ=MONTHLY',
        timezone: 'Europe/Berlin',
        current,
        currentShown: spanning(current, due),
        rid,
        shown: spanning(rid, shownDue),
        at: 'upcoming',
      })

    it("says the series would have no date left where it keeps none of its own", () => {
      // A series with a start alone, whose repeat of 8 October another app gave a due of its own: removing the start
      // leaves the series nothing, as the due goes into that repeat alone.
      const ownDue = repeat({
        rrule: 'FREQ=WEEKLY;BYDAY=MO,TH',
        timezone: 'Europe/Berlin',
        current: '2026-10-05T07:00:00Z',
        currentShown: startOnly('2026-10-05T07:00:00Z'),
        rid: '2026-10-08T07:00:00Z',
        shown: spanning('2026-10-08T07:00:00Z', '2026-10-08T09:00:00Z'),
        at: 'upcoming',
      })
      expect(taskMoveRefusal(ownDue, timed('2026-10-08T09:00:00Z'), 'named')).toBe('noDate')
      expect(taskMoveRefusal(ownDue, startOnly('2026-10-08T08:00:00Z'), 'named')).toBeNull()
    })

    // From 30 January, due on the 31st: its dues are on the 31st, but on the 1st where a month lacks the 31st.
    it("measures a start removed on the due, from the series' due", () => {
      // The repeat of 30 April is due on 1 May, the series on the 31st: a day moved from there is not one the series'
      // due moves by. Measured from the start, as before, it would move two days and pass.
      const april = monthlyFrom('2026-01-30T08:00:00Z', '2026-01-31T08:00:00Z', '2026-04-30T07:00:00Z', '2026-05-01T07:00:00Z')
      expect(taskMoveRefusal(april, timed('2026-05-02T07:00:00Z'), 'named')).toBe('offDay')
      // Its start kept, the move is measured on the start, which is on the series' day.
      expect(taskMoveRefusal(april, spanning('2026-04-30T07:00:00Z', '2026-05-02T07:00:00Z'), 'named')).toBeNull()
    })

    it('refuses a move that has the series recur from another date some months lack', () => {
      // The start of 30 March removed, its due of the 31st kept: nothing moves, but the series would recur from its due
      // of 31 January, as a time and as a date.
      const march = monthlyFrom('2026-01-30T08:00:00Z', '2026-01-31T08:00:00Z', '2026-03-30T07:00:00Z', '2026-03-31T07:00:00Z')
      expect(taskMoveRefusal(march, timed('2026-03-31T07:00:00Z'), 'named')).toBe('offMonth')
      expect(taskMoveRefusal(march, date('2026-03-31'), 'named')).toBe('offMonth')
      // Due on the 1st without a start: a start the day before, added at the repeat of 1 March, has it recur from 31
      // January.
      const first = repeat({
        rrule: 'FREQ=MONTHLY',
        timezone: 'Europe/Berlin',
        current: '2026-02-01T08:00:00Z',
        currentShown: timed('2026-02-01T08:00:00Z'),
        rid: '2026-03-01T08:00:00Z',
        shown: timed('2026-03-01T08:00:00Z'),
        at: 'upcoming',
      })
      expect(taskMoveRefusal(first, spanning('2026-02-28T08:00:00Z', '2026-03-01T08:00:00Z'), 'named')).toBe('offMonth')
      // The same, both made dates: the due lands on the series' date, and the start a day before it.
      const datesBefore = { start: '2026-02-28T00:00:00Z', startAllDay: true, due: '2026-03-01T00:00:00Z', dueAllDay: true }
      expect(taskMoveRefusal(first, datesBefore, 'named')).toBe('offMonth')
      // An all-day series from 30 January, due a day later, whose start is removed at the repeat of 30 March.
      const allDay = (day: string, end: string): TaskDates => ({
        start: `${day}T00:00:00Z`,
        startAllDay: true,
        due: `${end}T00:00:00Z`,
        dueAllDay: true,
      })
      const dates = repeat({
        rrule: 'FREQ=MONTHLY',
        current: '2026-01-30T00:00:00Z',
        currentShown: allDay('2026-01-30', '2026-01-31'),
        rid: '2026-03-30T00:00:00Z',
        shown: allDay('2026-03-30', '2026-03-31'),
        at: 'upcoming',
      })
      expect(taskMoveRefusal(dates, date('2026-03-31'), 'named')).toBe('offMonth')
      // An all-day series due on the 1st, whose repeat of 1 March another app shows at 9:00: a start the day before,
      // added there, is a day before in the series' dates too.
      const shownAtNine = repeat({
        rrule: 'FREQ=MONTHLY',
        current: '2026-02-01T00:00:00Z',
        currentShown: date('2026-02-01'),
        rid: '2026-03-01T00:00:00Z',
        shown: timed('2026-03-01T08:00:00Z'),
        at: 'upcoming',
      })
      const startAdded = { ...spanning('2026-02-28T08:00:00Z', '2026-03-01T08:00:00Z'), timezone: 'Europe/Berlin' }
      expect(taskMoveRefusal(shownAtNine, startAdded, 'named')).toBe('offMonth')
      // Every month has the 14th, and the 12th.
      const fifteenth = { ...first, todo: { ...first.todo, due: '2026-02-15T08:00:00Z', recurrenceId: '2026-02-15T08:00:00Z' } }
      const march15 = { ...fifteenth, recurrenceId: '2026-03-15T08:00:00Z', shown: timed('2026-03-15T08:00:00Z') }
      expect(taskMoveRefusal(march15, spanning('2026-03-14T08:00:00Z', '2026-03-15T08:00:00Z'), 'named')).toBeNull()
      const tenth = monthlyFrom('2026-01-10T08:00:00Z', '2026-01-12T08:00:00Z', '2026-03-10T08:00:00Z', '2026-03-12T08:00:00Z')
      expect(taskMoveRefusal(tenth, timed('2026-03-12T08:00:00Z'), 'named')).toBeNull()
    })

    it('moves a series whose start is removed onto its due moved as measured', () => {
      // From 30 April, due on 1 May: the repeat of 30 June, due on 1 July, moved to 1 August moves the series' due a
      // month as measured, to 1 June, and the series recurs on the 1st, which every month has. Its start moved a month,
      // to 30 May, with the due a day after it, on 31 May, a day June lacks, was refused.
      const june = monthlyFrom('2026-04-30T07:00:00Z', '2026-05-01T07:00:00Z', '2026-06-30T07:00:00Z', '2026-07-01T07:00:00Z')
      expect(taskMoveRefusal(june, timed('2026-08-01T07:00:00Z'), 'named')).toBeNull()
    })

    it('refuses a move that takes the series past midnight onto a day some months lack', () => {
      // At 23:30 in Berlin from 30 January; another app shows the repeat of 30 March at 10:00. An hour later moves the
      // series to 00:30 on 31 January, a quarter of an hour later keeps it on the 30th.
      const late = repeat({
        rrule: 'FREQ=MONTHLY',
        timezone: 'Europe/Berlin',
        current: '2026-01-30T22:30:00Z',
        currentShown: startOnly('2026-01-30T22:30:00Z'),
        rid: '2026-03-30T21:30:00Z',
        shown: startOnly('2026-03-30T08:00:00Z'),
        at: 'upcoming',
      })
      expect(taskMoveRefusal(late, startOnly('2026-03-30T09:00:00Z'), 'named')).toBe('offMonth')
      expect(taskMoveRefusal(late, startOnly('2026-03-30T08:15:00Z'), 'named')).toBeNull()
    })

    // FR-17: a rule changed or removed there starts the series over at its current repeat, which moves as that
    // repeat moves, as the server's movedCurrent moves it.
    describe('with a new rule', () => {
      // On Monday and Thursday at 9:00 in Berlin; Monday, 5 October is the current repeat.
      const monThu = (rid: string) =>
        repeat({
          rrule: 'FREQ=WEEKLY;BYDAY=MO,TH',
          timezone: 'Europe/Berlin',
          current: '2026-10-05T07:00:00Z',
          currentShown: timed('2026-10-05T07:00:00Z'),
          rid,
          shown: timed(rid),
          at: 'upcoming',
        })

      it("refuses an interval counted from another week than the repeat's", () => {
        const monday = monThu('2026-10-12T07:00:00Z')
        expect(taskMoveRefusal(monday, timed('2026-10-12T07:00:00Z'), 'named', 'FREQ=WEEKLY;INTERVAL=2')).toBe('offPhase')
        expect(taskMoveRefusal(monday, timed('2026-10-12T07:00:00Z'), 'named', '')).toBeNull()
        expect(taskMoveRefusal(monday, timed('2026-10-12T07:00:00Z'), 'named')).toBeNull()
        const thursday = monThu('2026-10-08T07:00:00Z')
        expect(taskMoveRefusal(thursday, timed('2026-10-08T07:00:00Z'), 'named', 'FREQ=WEEKLY;INTERVAL=2')).toBeNull()
      })

      it('counts the interval from a start added there, where the series starts over', () => {
        // The repeat due on Thursday 22 October, two weeks after the current repeat's due, given a start on Tuesday the
        // 20th: the series starts over two days before that due, on Saturday 3 October, three weeks before the 20th.
        // A start an hour before the due keeps the current repeat's week.
        const thursday22 = monThu('2026-10-22T07:00:00Z')
        const startOn = (start: string): TaskDates => ({ start, startAllDay: false, due: '2026-10-22T07:00:00Z', dueAllDay: false })
        const everyOther = 'FREQ=WEEKLY;INTERVAL=2'
        expect(taskMoveRefusal(thursday22, timed('2026-10-22T07:00:00Z'), 'named', everyOther)).toBeNull()
        expect(taskMoveRefusal(thursday22, startOn('2026-10-20T07:00:00Z'), 'named', everyOther)).toBe('offPhase')
        expect(taskMoveRefusal(thursday22, startOn('2026-10-22T06:00:00Z'), 'named', everyOther)).toBeNull()
        expect(taskMoveRefusal(thursday22, startOn('2026-10-20T07:00:00Z'), 'named', 'FREQ=WEEKLY')).toBeNull()
      })

      it('moves no rule on fixed days, but the current repeat over a month end', () => {
        expect(taskMoveRefusal(ownStart, timed('2026-11-09T08:00:00Z'), 'named')).toBe('fixedDays')
        expect(taskMoveRefusal(ownStart, timed('2026-11-09T08:00:00Z'), 'named', 'FREQ=WEEKLY')).toBeNull()
        expect(taskMoveRefusal(monthEnd, timed('2026-04-30T07:00:00Z'), 'named', 'FREQ=MONTHLY;INTERVAL=2')).toBe('offMonth')
        expect(taskMoveRefusal(monthEnd, timed('2026-04-20T07:00:00Z'), 'named', 'FREQ=MONTHLY;INTERVAL=2')).toBeNull()
      })

      it('refuses to carry the current repeat of a rule on fixed days over a month end', () => {
        // On the 31st by its days: moved from 31 March to 30 April, the current repeat of 31 January would go to 30
        // February, which runs over into March, with a new rule and without one.
        const onThe31st = { ...monthEnd, todo: { ...monthEnd.todo, rrule: 'FREQ=MONTHLY;BYMONTHDAY=31' } }
        expect(taskMoveRefusal(onThe31st, timed('2026-04-30T07:00:00Z'), 'named', 'FREQ=MONTHLY')).toBe('offMonth')
        expect(taskMoveRefusal(onThe31st, timed('2026-04-30T07:00:00Z'), 'named', '')).toBe('offMonth')
        expect(taskMoveRefusal(onThe31st, timed('2026-04-20T07:00:00Z'), 'named', 'FREQ=MONTHLY')).toBeNull()
        // On the 1st and the 15th, the repeat of the 15th moved a day: the current repeat of the 1st moves a day too.
        const twoDays = repeat({
          rrule: 'FREQ=MONTHLY;BYMONTHDAY=1,15',
          timezone: 'Europe/Berlin',
          current: '2026-01-01T08:00:00Z',
          currentShown: timed('2026-01-01T08:00:00Z'),
          rid: '2026-01-15T08:00:00Z',
          shown: timed('2026-01-15T08:00:00Z'),
          at: 'upcoming',
        })
        expect(taskMoveRefusal(twoDays, timed('2026-01-16T08:00:00Z'), 'named', 'FREQ=MONTHLY')).toBeNull()
      })

      it('lets the days of a move carry the current repeat over a month end', () => {
        // On the 1st and the 15th: the repeat of 15 January moved to the 14th moves the current repeat of 1 January back
        // to 31 December; the repeat of 1 February moved to the 28th moves the current repeat of 15 January on to 11
        // February.
        const onTwoDays = (current: string, rid: string) =>
          repeat({
            rrule: 'FREQ=MONTHLY;BYMONTHDAY=1,15',
            timezone: 'Europe/Berlin',
            current,
            currentShown: timed(current),
            rid,
            shown: timed(rid),
            at: 'upcoming',
          })
        const fifteenth = onTwoDays('2026-01-01T08:00:00Z', '2026-01-15T08:00:00Z')
        expect(taskMoveRefusal(fifteenth, timed('2026-01-14T08:00:00Z'), 'named', 'FREQ=MONTHLY')).toBeNull()
        expect(taskMoveRefusal(fifteenth, timed('2026-01-14T08:00:00Z'), 'named', '')).toBeNull()
        const february = onTwoDays('2026-01-15T08:00:00Z', '2026-02-01T08:00:00Z')
        expect(taskMoveRefusal(february, timed('2026-02-28T08:00:00Z'), 'named', 'FREQ=MONTHLY')).toBeNull()
        // On the first Monday: the repeat of Monday 6 April moved to Friday the 3rd moves the current repeat of Monday
        // 2 February back to Friday 30 January.
        const firstMonday = repeat({
          rrule: 'FREQ=MONTHLY;BYDAY=1MO',
          timezone: 'Europe/Berlin',
          current: '2026-02-02T08:00:00Z',
          currentShown: timed('2026-02-02T08:00:00Z'),
          rid: '2026-04-06T07:00:00Z',
          shown: timed('2026-04-06T07:00:00Z'),
          at: 'upcoming',
        })
        expect(taskMoveRefusal(firstMonday, timed('2026-04-03T07:00:00Z'), 'named', 'FREQ=MONTHLY')).toBeNull()
        // On the 31st, the repeat of 31 March moved to 28 April: February lacks the 31st, but has the 28th the days
        // count to.
        const onThe31st = { ...monthEnd, todo: { ...monthEnd.todo, rrule: 'FREQ=MONTHLY;BYMONTHDAY=31' } }
        expect(taskMoveRefusal(onThe31st, timed('2026-04-28T07:00:00Z'), 'named', 'FREQ=MONTHLY')).toBeNull()
      })

      it('says first that the series would have no date left', () => {
        const startAlone = { start: '2026-11-07T08:00:00Z', startAllDay: false, due: null, dueAllDay: false }
        expect(taskMoveRefusal(ownStart, startAlone, 'named', 'FREQ=WEEKLY')).toBe('noDate')
      })

      it("counts from the current repeat's due where the start goes", () => {
        // Monthly from 31 January at 9:00 in Berlin, due the next day: every 2 months from its due of 1 February has
        // the repeat due on 1 April, every 2 months from its start of 31 January has not.
        const late = repeat({
          rrule: 'FREQ=MONTHLY',
          timezone: 'Europe/Berlin',
          current: '2026-01-31T08:00:00Z',
          currentShown: spanning('2026-01-31T08:00:00Z', '2026-02-01T08:00:00Z'),
          rid: '2026-03-31T07:00:00Z',
          shown: spanning('2026-03-31T07:00:00Z', '2026-04-01T07:00:00Z'),
          at: 'upcoming',
        })
        expect(taskMoveRefusal(late, timed('2026-04-01T07:00:00Z'), 'named', 'FREQ=MONTHLY;INTERVAL=2')).toBeNull()
        expect(taskMoveRefusal(late, timed('2026-04-01T07:00:00Z'), 'named', 'FREQ=MONTHLY;INTERVAL=3')).toBe('offPhase')
      })
    })

    it('refuses a series moved onto its due at another hour than its rule fixes', () => {
      // On Monday and Thursday at 8:00 in Berlin, due an hour later: without its start, it would recur at 9:00.
      const eight = repeat({
        rrule: 'FREQ=WEEKLY;BYDAY=MO,TH;BYHOUR=8',
        timezone: 'Europe/Berlin',
        current: '2026-03-09T07:00:00Z',
        currentShown: spanning('2026-03-09T07:00:00Z', '2026-03-09T08:00:00Z'),
        rid: '2026-03-12T07:00:00Z',
        shown: spanning('2026-03-12T07:00:00Z', '2026-03-12T08:00:00Z'),
        at: 'upcoming',
      })
      expect(taskMoveRefusal(eight, timed('2026-03-12T08:00:00Z'), 'named')).toBe('fixedTimes')
    })
  })
})

// A series in New York at 18:00 shows at midnight in Berlin, a day later (FR-17, FR-18).
describe('ruleInZone', () => {
  it('reads the clock of a series in another zone on the night the browser skips that hour', () => {
    // 01:30Z on 29 March 2026: 02:30 in London, 03:30 in Berlin (Vitest's zone, which skips 02:00 to 03:00).
    expect(ruleInZone('FREQ=DAILY;BYHOUR=2;BYMINUTE=30', new Date('2026-03-29T01:30:00Z'), 'Europe/London', 'Europe/Berlin')).toBeNull()
  })

  const tuesday = new Date('2026-11-10T23:00:00Z') // 18:00 EST, Wednesday 00:00 CET
  it.each([
    ['rotates plain weekdays to the dates shown', 'FREQ=WEEKLY;BYDAY=TU,TH', tuesday, 'America/New_York', 'Europe/Berlin', 'FREQ=WEEKLY;BYDAY=WE,FR'],
    [
      'rotates them back',
      'FREQ=WEEKLY;INTERVAL=2;BYDAY=WE,FR;WKST=MO',
      tuesday,
      'Europe/Berlin',
      'America/New_York',
      'FREQ=WEEKLY;INTERVAL=2;BYDAY=TU,TH;WKST=MO',
    ],
    ['keeps a rule without fixed days', 'FREQ=MONTHLY;COUNT=5', tuesday, 'America/New_York', 'Europe/Berlin', 'FREQ=MONTHLY;COUNT=5'],
    ['cannot read days of the month on another date', 'FREQ=MONTHLY;BYMONTHDAY=10', tuesday, 'America/New_York', 'Europe/Berlin', null],
    [
      'keeps days of the month on the same date',
      'FREQ=MONTHLY;BYMONTHDAY=10',
      new Date('2026-11-10T15:00:00Z'), // 10:00 EST, 16:00 CET
      'America/New_York',
      'Europe/Berlin',
      'FREQ=MONTHLY;BYMONTHDAY=10',
    ],
    [
      'cannot read hours on another clock',
      'FREQ=DAILY;BYHOUR=10',
      new Date('2026-11-10T15:00:00Z'),
      'America/New_York',
      'Europe/Berlin',
      null,
    ],
    [
      'goes by the date at its event: here New York is already on summer time',
      'FREQ=WEEKLY;BYDAY=TU,TH',
      new Date('2026-03-10T22:00:00Z'), // 18:00 EDT, 23:00 CET
      'America/New_York',
      'Europe/Berlin',
      'FREQ=WEEKLY;BYDAY=TU,TH',
    ],
    [
      'cannot read weekdays that leave the weeks every other week pairs up',
      'FREQ=WEEKLY;INTERVAL=2;BYDAY=TH,SU',
      tuesday,
      'America/New_York',
      'Europe/Berlin',
      null,
    ],
    ['reads a series without a zone in UTC', 'FREQ=WEEKLY;BYDAY=TU', tuesday, 'UTC', 'Asia/Tokyo', 'FREQ=WEEKLY;BYDAY=WE'],
    ['leaves the rule as written in its own zone', 'FREQ=WEEKLY;BYDAY=TU, TH', tuesday, 'Europe/Berlin', 'Europe/Berlin', 'FREQ=WEEKLY;BYDAY=TU, TH'],
  ])('%s', (_, rule, at, from, to, want) => {
    expect(ruleInZone(rule, at, from, to)).toBe(want)
  })
})

describe('eventRuleClock', () => {
  const at = new Date('2026-11-10T23:00:00Z')
  it('reads a timed series in its own zone, else in UTC, as the server does', () => {
    expect(eventRuleClock({ allDay: false, timezone: 'America/New_York', startsAt: at })).toEqual({ at, zone: 'America/New_York' })
    expect(eventRuleClock({ allDay: false, timezone: '', startsAt: at })).toEqual({ at, zone: 'UTC' })
  })

  it('has none for an all-day series, whose days are dates', () => {
    expect(eventRuleClock({ allDay: true, timezone: '', startsAt: at })).toBeNull()
  })

  // The server resolves zones the browser may not know yet (a newer IANA name in an older browser).
  it('has none in a zone the browser cannot read', () => {
    expect(eventRuleClock({ allDay: false, timezone: 'right/Europe/Berlin', startsAt: at })).toBeNull()
    expect(taskRuleClock(todo({ recurring: true, due: '2026-11-10T23:00:00Z', timezone: 'right/Europe/Berlin' }))).toBeNull()
  })

  // An exception moved to 10:00 in New York shows on Tuesday in Berlin too, though the rule's events show on Wednesday.
  it("reads an event at its place in the rule, not where an exception moved it", () => {
    const moved = { allDay: false, timezone: 'America/New_York', startsAt: new Date('2026-11-10T15:00:00Z'), recurrenceId: '2026-11-10T23:00:00Z' }
    expect(eventRuleClock(moved)).toEqual({ at, zone: 'America/New_York' })
  })
})

// A weekly series at 10:00 in Berlin whose event of Tuesday, 10 November, is moved to Monday, 9 November.
describe('eventRuleStart', () => {
  const moved = { allDay: false, startsAt: new Date(2026, 10, 9, 10), recurrenceId: '2026-11-10T09:00:00Z' }

  it('places an exception at its place in the rule, not where it moved', () => {
    expect(eventRuleStart(moved)).toEqual(new Date(2026, 10, 10, 10))
  })

  it('moves that place as far as a save moves the event from where it is shown', () => {
    expect(eventRuleStart(moved, new Date(2026, 10, 10, 11), false)).toEqual(new Date(2026, 10, 11, 11))
    // A save that makes it all-day moves it by dates.
    expect(eventRuleStart(moved, new Date(2026, 10, 10), true)).toEqual(new Date(2026, 10, 11))
  })

  it('reads an all-day event by its date', () => {
    const allDay = { allDay: true, startsAt: new Date(2026, 10, 9), recurrenceId: '2026-11-10T00:00:00Z' }
    expect(eventRuleStart(allDay)).toEqual(new Date(2026, 10, 10))
    expect(eventRuleStart(allDay, new Date(2026, 10, 9, 9, 30), false)).toEqual(new Date(2026, 10, 10, 9, 30))
  })

  it('is where a single event is saved', () => {
    expect(eventRuleStart({ allDay: false, startsAt: new Date(2026, 10, 9, 10) }, new Date(2026, 10, 12, 8), false)).toEqual(
      new Date(2026, 10, 12, 8),
    )
  })

  // FR-17, FR-18: the event of 10 November of a series at 18:00 in New York, read on New York's wall clock,
  // where it is on Tuesday, not on Berlin's, where it is on Wednesday.
  describe('in the zone given', () => {
    const NY = 'America/New_York'
    const ny = { allDay: false, startsAt: new Date('2026-11-10T23:00:00Z'), recurrenceId: '2026-11-10T23:00:00Z' }
    const fields = (d: Date) => [d.getFullYear(), d.getMonth() + 1, d.getDate(), d.getHours(), d.getMinutes()]

    it('places the event on the wall clock of that zone', () => {
      expect(fields(eventRuleStart(ny, wallDate(new Date('2026-11-17T23:00:00Z'), NY), false, NY))).toEqual([2026, 11, 17, 18, 0])
      expect(fields(eventRuleStart(ny, undefined, undefined, NY))).toEqual([2026, 11, 10, 18, 0])
      // A single event too.
      expect(fields(eventRuleStart({ allDay: false, startsAt: ny.startsAt }, undefined, undefined, NY))).toEqual([2026, 11, 10, 18, 0])
    })

    it('moves an exception by the dates of that zone', () => {
      // Moved to 10:00 on the same Tuesday in New York (16:00 in Berlin), and made all-day there: its
      // place in the rule is that Tuesday, a day before the Wednesday it is in Berlin.
      const moved = { ...ny, startsAt: new Date('2026-11-10T15:00:00Z') }
      expect(fields(eventRuleStart(moved, new Date(2026, 10, 10), true, NY))).toEqual([2026, 11, 10, 0, 0])
      expect(fields(eventRuleStart(moved, new Date(2026, 10, 10), true))).toEqual([2026, 11, 11, 0, 0])
    })
  })
})

describe('taskRuleClock', () => {
  const at = '2026-11-10T23:00:00Z'
  it('reads a timed series at its start, else its due, in its own zone, else in UTC', () => {
    expect(taskRuleClock(todo({ recurring: true, start: at, due: '2026-11-11T23:00:00Z', timezone: 'America/New_York' }))).toEqual({
      at: new Date(at),
      zone: 'America/New_York',
    })
    expect(taskRuleClock(todo({ recurring: true, due: at }))).toEqual({ at: new Date(at), zone: 'UTC' })
  })

  it('reads the current repeat at its place in the rule, not where an override moved it', () => {
    const moved = todo({ recurring: true, due: '2026-11-10T15:00:00Z', timezone: 'America/New_York', recurrenceId: at })
    expect(taskRuleClock(moved)).toEqual({ at: new Date(at), zone: 'America/New_York' })
  })

  it('keeps a single task in its own zone, where the server keeps a rule it is given', () => {
    expect(taskRuleClock(todo({ due: at, timezone: 'America/New_York' }))).toEqual({ at: new Date(at), zone: 'America/New_York' })
  })

  it('has none where a rule recurs in the zone the write names, or on dates', () => {
    expect(taskRuleClock(todo({ due: at }))).toBeNull()
    expect(taskRuleClock(todo({ recurring: true, due: '2026-11-10T00:00:00Z', dueAllDay: true }))).toBeNull()
    expect(taskRuleClock(todo({ recurring: true, rrule: 'FREQ=DAILY' }))).toBeNull()
  })
})

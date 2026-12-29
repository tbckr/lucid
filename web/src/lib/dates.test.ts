import { describe, expect, it } from 'vitest'
import {
  AGENDA_DAYS,
  atMinutes,
  dayAt,
  dayKey,
  eachDay,
  fetchRange,
  isFormDate,
  isFormTime,
  localDateToUtc,
  minutesOfDay,
  monthGrid,
  movedAs,
  parseDayKey,
  shiftInterval,
  skippedTime,
  snapMinutes,
  stepDate,
  utcDateToLocal,
  utcToZoned,
  visibleRange,
  weekDays,
  zonedToUtc,
  zonedToUtcAfter,
} from './dates'

// Tests run with TZ=Europe/Berlin (see vite.config.ts): DST starts 2026-03-29, ends 2026-10-25.

describe('visibleRange', () => {
  const fri = new Date(2026, 8, 25, 15, 30) // Friday 25 Sep 2026

  it('month view covers whole weeks for Monday start', () => {
    const r = visibleRange('month', fri, 1)
    expect(dayKey(r.start)).toBe('2026-08-31') // Monday
    expect(dayKey(r.end)).toBe('2026-10-05') // exclusive, a Monday
    expect(eachDay(r)).toHaveLength(35)
  })

  it('month view respects Sunday and Saturday week starts', () => {
    expect(dayKey(visibleRange('month', fri, 0).start)).toBe('2026-08-30')
    expect(dayKey(visibleRange('month', fri, 6).start)).toBe('2026-08-29')
  })

  it('week, day and agenda ranges', () => {
    const w = visibleRange('week', fri, 1)
    expect(dayKey(w.start)).toBe('2026-09-21')
    expect(dayKey(w.end)).toBe('2026-09-28')
    const d = visibleRange('day', fri, 1)
    expect(d.start).toEqual(new Date(2026, 8, 25))
    expect(dayKey(d.end)).toBe('2026-09-26')
    const a = visibleRange('agenda', fri, 1)
    expect(eachDay(a)).toHaveLength(AGENDA_DAYS)
  })

  it('fetchRange pads a day on both sides', () => {
    const r = fetchRange(visibleRange('day', fri, 1))
    expect(dayKey(r.start)).toBe('2026-09-24')
    expect(dayKey(r.end)).toBe('2026-09-27')
  })
})

describe('DST safety', () => {
  it('each day starts at local midnight across the spring-forward change', () => {
    const days = eachDay({ start: new Date(2026, 2, 28), end: new Date(2026, 2, 31) })
    expect(days.map(dayKey)).toEqual(['2026-03-28', '2026-03-29', '2026-03-30'])
    for (const d of days) expect(d.getHours()).toBe(0)
  })

  it('month grid for October 2026 (fall back) has 7 days per row and midnight days', () => {
    const weeks = monthGrid(new Date(2026, 9, 10), 1)
    expect(weeks.every((w) => w.length === 7)).toBe(true)
    expect(weeks.flat().every((d) => d.getHours() === 0 && d.getMinutes() === 0)).toBe(true)
    expect(weeks.flat().map(dayKey)).toContain('2026-10-25')
  })

  it('weekDays of the DST week contains 7 distinct days', () => {
    const days = weekDays(new Date(2026, 9, 25), 1)
    expect(new Set(days.map(dayKey)).size).toBe(7)
  })

  it('shiftInterval keeps wall-clock time across DST', () => {
    const start = new Date(2026, 2, 28, 9, 0)
    const end = new Date(2026, 2, 28, 10, 0)
    const moved = shiftInterval(start, end, 1, 0)
    expect(moved.start.getHours()).toBe(9)
    expect(moved.end.getTime() - moved.start.getTime()).toBe(3600_000)
  })

  it('zonedToUtc converts wall time in a zone to UTC', () => {
    expect(zonedToUtc('2026-01-15', '09:00', 'Europe/Berlin').toISOString()).toBe('2026-01-15T08:00:00.000Z')
    expect(zonedToUtc('2026-07-15', '09:00', 'Europe/Berlin').toISOString()).toBe('2026-07-15T07:00:00.000Z')
    expect(zonedToUtc('2026-07-15', '09:00', 'America/New_York').toISOString()).toBe('2026-07-15T13:00:00.000Z')
  })

  it('zonedToUtc reads a time a change to summer time skips with the offset before it, as RFC 5545 does', () => {
    expect(zonedToUtc('2026-03-29', '02:30', 'Europe/Berlin').toISOString()).toBe('2026-03-29T01:30:00.000Z')
    expect(zonedToUtc('2026-03-08', '02:30', 'America/New_York').toISOString()).toBe('2026-03-08T07:30:00.000Z')
    expect(zonedToUtc('2026-10-04', '02:15', 'Australia/Lord_Howe').toISOString()).toBe('2026-10-03T15:45:00.000Z')
    expect(zonedToUtc('2026-09-06', '00:30', 'America/Santiago').toISOString()).toBe('2026-09-06T04:30:00.000Z')
    expect(zonedToUtc('2026-03-29', '01:30', 'Europe/London').toISOString()).toBe('2026-03-29T01:30:00.000Z')
    // The times around it keep theirs.
    expect(zonedToUtc('2026-03-29', '01:59', 'Europe/Berlin').toISOString()).toBe('2026-03-29T00:59:00.000Z')
    expect(zonedToUtc('2026-03-29', '03:00', 'Europe/Berlin').toISOString()).toBe('2026-03-29T01:00:00.000Z')
  })

  it('zonedToUtc reads a time a change back repeats as the first of the two', () => {
    expect(zonedToUtc('2026-10-25', '02:30', 'Europe/Berlin').toISOString()).toBe('2026-10-25T00:30:00.000Z')
    expect(zonedToUtc('2026-10-25', '03:00', 'Europe/Berlin').toISOString()).toBe('2026-10-25T02:00:00.000Z')
    expect(zonedToUtc('2026-11-01', '01:30', 'America/New_York').toISOString()).toBe('2026-11-01T05:30:00.000Z')
    expect(zonedToUtc('2026-04-05', '01:45', 'Australia/Lord_Howe').toISOString()).toBe('2026-04-04T14:45:00.000Z')
  })

  it('zonedToUtcAfter takes the second of a repeated time where the first lies before the start', () => {
    const second = new Date('2026-10-25T01:00:00Z') // 02:00 CET, the second
    expect(zonedToUtcAfter('2026-10-25', '02:45', 'Europe/Berlin', second).toISOString()).toBe('2026-10-25T01:45:00.000Z')
    const first = new Date('2026-10-25T00:00:00Z') // 02:00 CEST, the first
    expect(zonedToUtcAfter('2026-10-25', '02:45', 'Europe/Berlin', first).toISOString()).toBe('2026-10-25T00:45:00.000Z')
    // A time that doesn't repeat is read as zonedToUtc reads it.
    expect(zonedToUtcAfter('2026-10-25', '01:45', 'Europe/Berlin', second).toISOString()).toBe('2026-10-24T23:45:00.000Z')
    expect(zonedToUtcAfter('2026-03-29', '02:30', 'Europe/Berlin', second).toISOString()).toBe('2026-03-29T01:30:00.000Z')
    expect(zonedToUtcAfter('2026-11-01', '01:45', 'America/New_York', new Date('2026-11-01T06:15:00Z')).toISOString()).toBe(
      '2026-11-01T06:45:00.000Z',
    )
  })

  it('skippedTime names the time a skipped time is saved as, and nothing for one that exists', () => {
    expect(skippedTime('2026-03-29', '02:30', 'Europe/Berlin')).toBe('03:30')
    expect(skippedTime('2026-03-08', '02:00', 'America/New_York')).toBe('03:00')
    expect(skippedTime('2026-10-04', '02:15', 'Australia/Lord_Howe')).toBe('02:45')
    expect(skippedTime('2026-09-06', '00:30', 'America/Santiago')).toBe('01:30')
    expect(skippedTime('2026-03-29', '01:30', 'Europe/London')).toBe('02:30')
    expect(skippedTime('2026-03-29', '03:00', 'Europe/Berlin')).toBeNull()
    expect(skippedTime('2026-10-25', '02:30', 'Europe/Berlin')).toBeNull()
    expect(skippedTime('2026-03-29', '', 'Europe/Berlin')).toBeNull()
    expect(skippedTime('', '02:30', 'Europe/Berlin')).toBeNull()
    // The forms' shape, but no day the calendar has: no time on it is skipped (FR-09).
    expect(skippedTime('2026-13-45', '02:30', 'Europe/Berlin')).toBeNull()
  })

  it("utcToZoned reads another zone's wall clock also where the browser's zone skips it", () => {
    // Vitest runs in Berlin, which skips 02:00 to 03:00 on 29 March 2026.
    expect(utcToZoned(new Date('2026-03-29T01:30:00Z'), 'Europe/London')).toEqual({ date: '2026-03-29', time: '02:30' })
    expect(utcToZoned(new Date('2026-03-29T06:30:00Z'), 'America/New_York')).toEqual({ date: '2026-03-29', time: '02:30' })
    expect(utcToZoned(new Date('2026-03-29T02:30:00Z'), 'UTC')).toEqual({ date: '2026-03-29', time: '02:30' })
  })

  it('utcToZoned is the inverse', () => {
    expect(utcToZoned(new Date('2026-10-25T00:30:00Z'), 'Europe/Berlin')).toEqual({ date: '2026-10-25', time: '02:30' })
    expect(utcToZoned(new Date('2026-10-25T01:30:00Z'), 'Europe/Berlin')).toEqual({ date: '2026-10-25', time: '02:30' })
  })
})

// The fields hold whole minutes, a start from another app can have seconds (FR-09). The last two rows are the
// first and the second 02:30 on the night Berlin leaves summer time (FR-18).
describe('zonedToUtcAfter and a start with seconds', () => {
  it.each([
    ['takes the start in its minute', '2026-09-25', '10:00', 'Europe/Berlin', '2026-09-25T08:00:30Z', '2026-09-25T08:00:30.000Z'],
    ['reads the next minute as typed', '2026-09-25', '10:01', 'Europe/Berlin', '2026-09-25T08:00:30Z', '2026-09-25T08:01:00.000Z'],
    ['reads the minute before as typed', '2026-09-25', '09:59', 'Europe/Berlin', '2026-09-25T08:00:30Z', '2026-09-25T07:59:00.000Z'],
    ['takes the start in another zone', '2026-09-25', '09:00', 'Europe/London', '2026-09-25T08:00:30Z', '2026-09-25T08:00:30.000Z'],
    ['takes the start at the first 02:30', '2026-10-25', '02:30', 'Europe/Berlin', '2026-10-25T00:30:30Z', '2026-10-25T00:30:30.000Z'],
    ['takes the start at the second 02:30', '2026-10-25', '02:30', 'Europe/Berlin', '2026-10-25T01:30:30Z', '2026-10-25T01:30:30.000Z'],
  ])('%s', (_, date, time, zone, start, want) => {
    expect(zonedToUtcAfter(date, time, zone, new Date(start)).toISOString()).toBe(want)
  })
})

describe('stepDate', () => {
  const d = new Date(2026, 0, 31)
  it('moves by the period of the view', () => {
    expect(dayKey(stepDate('month', d, 1))).toBe('2026-02-28')
    expect(dayKey(stepDate('week', d, -1))).toBe('2026-01-24')
    expect(dayKey(stepDate('day', d, 1))).toBe('2026-02-01')
    expect(dayKey(stepDate('agenda', d, 1))).toBe('2026-03-02')
  })
})

describe('all-day conversion', () => {
  it('maps UTC midnight to the same local calendar date', () => {
    const local = utcDateToLocal('2026-03-29T00:00:00Z')
    expect(dayKey(local)).toBe('2026-03-29')
    expect(local.getHours()).toBe(0)
    expect(localDateToUtc(local).toISOString()).toBe('2026-03-29T00:00:00.000Z')
    expect(dayKey(utcDateToLocal(new Date('2026-12-31T00:00:00Z')))).toBe('2026-12-31')
  })
})

describe('small helpers', () => {
  it('parseDayKey and dayKey round-trip', () => {
    expect(dayKey(parseDayKey('2026-02-03'))).toBe('2026-02-03')
    expect(dayKey(parseDayKey('garbage'))).toBe('1970-01-01')
  })

  it('minutes and snapping', () => {
    expect(minutesOfDay(new Date(2026, 0, 1, 13, 45))).toBe(825)
    expect(snapMinutes(14, 30)).toBe(0)
    expect(snapMinutes(15, 30)).toBe(30)
    expect(snapMinutes(-44, 30)).toBe(-30)
    const at = atMinutes(new Date(2026, 2, 29, 18), 9 * 60 + 30)
    expect(at.getHours()).toBe(9)
    expect(at.getMinutes()).toBe(30)
    expect(dayKey(at)).toBe('2026-03-29')
  })
})

describe('movedAs', () => {
  // From Monday 23:30 to Tuesday 09:00: a day on, nine and a half hours back.
  const from = new Date(2026, 10, 9, 23, 30)
  const to = new Date(2026, 10, 10, 9)

  it('moves a date as far as another moved, in days and on the clock', () => {
    expect(movedAs(from, from, to)).toEqual(to)
    expect(movedAs(new Date(2026, 10, 11, 10), from, to)).toEqual(new Date(2026, 10, 11, 19, 30))
  })

  it('moves by days only where asked, keeping the time of day', () => {
    expect(movedAs(new Date(2026, 10, 9), from, to, true)).toEqual(new Date(2026, 10, 10))
    expect(movedAs(new Date(2026, 10, 9, 8, 15), from, to, true)).toEqual(new Date(2026, 10, 10, 8, 15))
  })

  // Summer time ends on 25 October: the wall clock moves, not the instant.
  it('moves on the wall clock across a change of summer time', () => {
    expect(movedAs(new Date(2026, 9, 24, 10), new Date(2026, 9, 24, 10), new Date(2026, 9, 26, 10))).toEqual(new Date(2026, 9, 26, 10))
  })
})

describe('isFormDate, isFormTime', () => {
  it('accept the forms\' values only', () => {
    expect(isFormDate('2026-10-28')).toBe(true)
    expect(isFormDate('28.10.2026')).toBe(false)
    expect(isFormTime('09:40')).toBe(true)
    expect(isFormTime('23:59')).toBe(true)
    expect(isFormTime('24:00')).toBe(false)
    expect(isFormTime('9:40')).toBe(false)
    expect(isFormTime('')).toBe(false)
  })

  // The forms' shape, but no day the calendar has: read as a date, it would be another day (FR-09).
  it.each([
    ['2026-02-28', true],
    ['2026-02-29', false],
    ['2028-02-29', true],
    ['2026-13-01', false],
    ['2026-02-31', false],
    ['2026-00-10', false],
    ['2026-10-00', false],
    ['2026-12-31', true],
  ])('isFormDate(%s) is %s', (value, want) => {
    expect(isFormDate(value)).toBe(want)
  })
})

describe('dayAt', () => {
  it.each([
    ['2026-03-11', '09:30', new Date(2026, 2, 11, 9, 30)],
    ['2026-03-11', '', new Date(2026, 2, 11)],
    ['2026-03-11', 'soon', new Date(2026, 2, 11)],
  ])('reads %s %j as local time', (date, time, at) => {
    expect(dayAt(date, time)).toEqual(at)
  })
})

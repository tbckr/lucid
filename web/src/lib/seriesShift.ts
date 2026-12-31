import { formatInTimeZone } from 'date-fns-tz'
import { type Todo } from './api/schemas'
import { type TaskDates, type TaskRepeat, type ZonedTaskDates } from './calendarTasks'
import { movedAs, utcDateToLocal, utcToZoned, zonedToUtc } from './dates'
import { type CalEvent } from './events'
import { browserTimeZone } from './locale'
import { sameZone, wallDate } from './zones'

/**
 * `seriesShift` mirrors `internal/caldav/seriesshift.go` (FR-17): when a
 * user drags one occurrence of a series, it decides whether the whole series
 * can follow it, and with which RRULE; `moveAllRefusal` asks it about a move
 * of an event and `taskMoveRefusal` about one of a task's repeat, and both
 * say why not. The two implementations of `seriesShift` are checked against
 * the same case table, `internal/caldav/testdata/series-shift.json`.
 * `taskShiftRefusal` mirrors the server's `repeatMoveRefusal`, the check of
 * "all repeats" saved at a later repeat, over a month end too, and
 * `taskRuleRefusal` its `ruleChangeRefusal`, the check of a rule changed or
 * removed there; both are checked against
 * `internal/caldav/testdata/task-repeat-move.json`.
 */

/** RRULE weekday codes, in `Date#getDay()` order (Sunday first). */
const weekdayCodes = ['SU', 'MO', 'TU', 'WE', 'TH', 'FR', 'SA'] as const

/** Index of a plain two-letter weekday code, or -1 for an ordinal (`2MO`) or anything else. */
function weekdayIndex(code: string): number {
  return weekdayCodes.indexOf(code as (typeof weekdayCodes)[number])
}

/** Integer division rounding towards negative infinity, unlike JS "/" and "%". */
function floorDiv(a: number, b: number): number {
  let q = Math.trunc(a / b)
  if (a % b !== 0 && (a < 0) !== (b < 0)) q--
  return q
}

/** Modulo counterpart of floorDiv: always has the sign of b. */
function floorMod(a: number, b: number): number {
  return a - floorDiv(a, b) * b
}

/** The upper-cased name of an RRULE part such as "COUNT=3". */
function rulePartKey(part: string): string {
  const i = part.indexOf('=')
  const key = i === -1 ? part : part.slice(0, i)
  return key.trim().toUpperCase()
}

/** The value of the part named `key` (upper case) of `rule`, as written, or "" if absent. */
function rulePart(rule: string, key: string): string {
  for (const part of rule.split(';')) {
    if (rulePartKey(part) === key) {
      const i = part.indexOf('=')
      return (i === -1 ? '' : part.slice(i + 1)).trim()
    }
  }
  return ''
}

/** `rule` with the value of `key` replaced by `f`'s result; a part `f` keeps is left as written. */
function mapRulePart(rule: string, key: string, f: (v: string) => string): string {
  return rule
    .split(';')
    .map((part) => {
      if (rulePartKey(part) !== key) return part
      const eq = part.indexOf('=')
      const v = (eq === -1 ? '' : part.slice(eq + 1)).trim()
      const nv = f(v)
      return nv !== v ? `${key}=${nv}` : part
    })
    .join(';')
}

/** Whether `rule` recurs on fixed days rather than at a fixed interval from its anchor (case 1). */
function ruleHasFixedDays(rule: string): boolean {
  for (const part of rule.split(';')) {
    switch (rulePartKey(part)) {
      case '':
      case 'FREQ':
      case 'INTERVAL':
      case 'COUNT':
      case 'UNTIL':
      case 'WKST':
        break
      default:
        return true
    }
  }
  return false
}

/** Whether `rule` fixes the time of day via BYHOUR, BYMINUTE or BYSECOND. */
function hasClockParts(rule: string): boolean {
  for (const part of rule.split(';')) {
    switch (rulePartKey(part)) {
      case 'BYHOUR':
      case 'BYMINUTE':
      case 'BYSECOND':
        return true
      default:
        break
    }
  }
  return false
}

/**
 * Whether `rule` is FREQ=WEEKLY with BYDAY as its only part beyond FREQ,
 * INTERVAL, COUNT, UNTIL and WKST, and every BYDAY value a plain weekday
 * without an ordinal — case 2 of `seriesShift`. The FREQ value is compared
 * case-sensitively, matching the Go reference's `rulePart` exactly: it
 * normalizes part names (`rulePartKey`) but not values, so a non-upper-case
 * FREQ value (`freq=weekly`) falls through to case 3 on both sides.
 */
function weeklySimpleByDay(rule: string): boolean {
  if (rulePart(rule, 'FREQ') !== 'WEEKLY') return false
  let byday = ''
  for (const part of rule.split(';')) {
    switch (rulePartKey(part)) {
      case '':
      case 'FREQ':
      case 'INTERVAL':
      case 'COUNT':
      case 'UNTIL':
      case 'WKST':
        break
      case 'BYDAY':
        byday = rulePart(rule, 'BYDAY')
        break
      default:
        return false
    }
  }
  if (byday === '') return false
  for (const day of byday.split(',')) {
    if (weekdayIndex(day.trim()) < 0) return false
  }
  return true
}

/**
 * Case 2 of `seriesShift`: rotates each BYDAY weekday of `rule` by
 * `dayDelta`, mod 7, keeping their order. With INTERVAL > 1 it additionally
 * requires every weekday to land in the same relative week (judged against
 * WKST, MO if absent) — otherwise the occurrences would no longer all be
 * offset by the same amount, and the move is rejected (`null`).
 */
function weeklyByDayShift(rule: string, dayDelta: number): string | null {
  const iv = rulePart(rule, 'INTERVAL')
  const n = iv === '' ? NaN : Number(iv)
  const interval = Number.isInteger(n) ? n : 1

  if (interval > 1) {
    const w = weekdayIndex(rulePart(rule, 'WKST'))
    const wkst = w >= 0 ? w : weekdayIndex('MO')

    let week = 0
    let set = false
    for (const day of rulePart(rule, 'BYDAY').split(',')) {
      const p = floorMod(weekdayIndex(day.trim()) - wkst, 7)
      const wk = floorDiv(p + dayDelta, 7)
      if (!set) {
        week = wk
        set = true
      } else if (wk !== week) {
        return null
      }
    }
  }

  return mapRulePart(rule, 'BYDAY', (v) =>
    v
      .split(',')
      .map((day) => weekdayCodes[floorMod(weekdayIndex(day.trim()) + dayDelta, 7)] ?? '')
      .join(','),
  )
}

/** Parsed "yyyy-MM-ddTHH:mm" wall-clock fields, as written by `seriesShift`'s callers; `days` since 1970-01-01. */
function parseWallClock(s: string): { y: number; mo: number; d: number; days: number; hh: number; mm: number } {
  const m = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})$/.exec(s)
  if (!m) throw new Error(`invalid wall-clock time: ${s}`)
  const [y, mo, d, hh, mm] = m.slice(1).map(Number) as [number, number, number, number, number]
  return { y, mo, d, days: Date.UTC(y, mo - 1, d) / 86400000, hh, mm }
}

/**
 * Decides how the RRULE of a series follows when its start moves from the
 * wall-clock `from` to `to` (both "yyyy-MM-ddTHH:mm", spec §3, FR-17). Only
 * their date and clock fields matter; callers pass wall-clock values already
 * resolved to the series' own time zone. Mirrors
 * `internal/caldav/seriesshift.go`'s `seriesShift`, returning the rule to
 * write, or `null` if the move is not allowed at all — a rejected move must
 * keep the series' original start. One check is the server's alone: with
 * INTERVAL > 1, `from`'s weekday (there DTSTART's) must stay in the BYDAY
 * days' week too, which only matters for a DTSTART off those days, and the
 * browser doesn't know DTSTART.
 */
export function seriesShift(rule: string, from: string, to: string): string | null {
  const f = parseWallClock(from)
  const t = parseWallClock(to)
  const dayDelta = t.days - f.days

  // Case 1: nothing but FREQ, INTERVAL, COUNT, UNTIL, WKST — any move is
  // allowed, the rule stays as written.
  if (!ruleHasFixedDays(rule)) return rule

  // Case 2: FREQ=WEEKLY with BYDAY as its only part beyond the case 1 set,
  // every value a plain weekday — each weekday follows dayDelta.
  if (weeklySimpleByDay(rule)) return weeklyByDayShift(rule, dayDelta)

  // Case 3: everything else with a BY part (BYMONTHDAY, BYDAY with an
  // ordinal, BYSETPOS, BYMONTH, BYYEARDAY, BYWEEKNO, or a weekly rule with
  // further BY parts) — only a same-day move is allowed, and only a
  // same-clock move if the rule fixes the clock itself.
  if (dayDelta !== 0) return null
  if (hasClockParts(rule) && (f.hh !== t.hh || f.mm !== t.mm)) return null
  return rule
}

/** `date` as a "yyyy-MM-ddTHH:mm" wall-clock string in `timeZone`. */
function wallClock(date: Date, timeZone: string): string {
  const { date: d, time } = utcToZoned(date, timeZone)
  return `${d}T${time}`
}

/**
 * `date`'s calendar date in UTC, as a "yyyy-MM-ddT00:00" wall-clock string.
 * All-day events are date-only on the wire (UTC midnight): reading their day
 * through the environment's local getters (as plain `format` does) shifts
 * it west of UTC, where midnight reads back as the previous day even though
 * nothing moved.
 */
function allDayWallClock(date: Date): string {
  return `${formatInTimeZone(date, 'UTC', 'yyyy-MM-dd')}T00:00`
}

/**
 * Why a series cannot follow a move: it stays on its days, or at its times of
 * day; a task series' repeat is not on the day of the month its series
 * repeats on (`offDay`), or the move puts some of its repeats on a day their
 * month lacks (`offMonth`); the series would have no date left (`noDate`); a
 * new rule set at a later repeat would count its interval from where the
 * series starts over, the current repeat moved or a start added, in another
 * period than that repeat's (`offPhase`).
 */
export type ShiftReason = 'fixedDays' | 'fixedTimes' | 'offDay' | 'offMonth' | 'noDate' | 'offPhase'

/**
 * Why the rule `rule` cannot follow its series from the wall clock `from` to
 * `to`, or `null` if it can (FR-17). A refusal is `'fixedTimes'` when the
 * rule fixes the clock itself (BYHOUR, BYMINUTE or BYSECOND) and the move
 * changes the clock — that is what the user can change — and `'fixedDays'`
 * otherwise.
 */
function shiftRefusal(rule: string, from: string, to: string): ShiftReason | null {
  if (seriesShift(rule, from, to) !== null) return null
  const f = parseWallClock(from)
  const t = parseWallClock(to)
  const clockChanged = f.hh !== t.hh || f.mm !== t.mm
  return hasClockParts(rule) && clockChanged ? 'fixedTimes' : 'fixedDays'
}

/**
 * Why a series cannot follow its event all the way to `newStart` (FR-17), or
 * `null` if it can: `seriesShift` of the event's rule from its RECURRENCE-ID
 * (`recurrenceId`, else its start) by the distance the event moves, from its
 * current wall-clock start to `newStart`'s, in days and minutes on the wall
 * clock. That is how far the server moves the series, and an exception at
 * another time of day than its series can cross midnight where the series
 * does not (#6). All-day events have no real zone, so their day comes from
 * the UTC-midnight wire format (`start`), read in UTC, never from
 * `startsAt`; timed events are read in `event.timezone` (the series' own
 * zone, which the server reports for an exception in another too), else in
 * UTC, as the server reads a time in UTC ("Z"), a floating one and one in a
 * zone it cannot resolve, which it reports without `timezone`. Never in the
 * browser's zone, as `taskMoveRefusal`.
 *
 * A refusal is `'fixedTimes'` when the rule fixes the clock itself (BYHOUR,
 * BYMINUTE or BYSECOND) and the move changes the clock — that is what the
 * user can change — and `'fixedDays'` otherwise. All-day events have no
 * clock, so theirs is always `'fixedDays'`.
 */
export function moveAllRefusal(
  event: Pick<CalEvent, 'rrule' | 'allDay' | 'timezone' | 'startsAt' | 'start' | 'recurrenceId'>,
  newStart: Date,
): ShiftReason | null {
  const rid = new Date(event.recurrenceId ?? event.start)
  let ridWall: string
  let from: string
  let to: string
  if (event.allDay) {
    ridWall = allDayWallClock(rid)
    from = allDayWallClock(new Date(event.start))
    to = allDayWallClock(newStart)
  } else {
    const zone = event.timezone || 'UTC'
    ridWall = wallClock(rid, zone)
    from = wallClock(event.startsAt, zone)
    to = wallClock(newStart, zone)
  }
  return shiftRefusal(event.rrule, ridWall, addWallMinutes(ridWall, wallMinutes(to) - wallMinutes(from)))
}

/** Where a series' rule recurs: on the wall clock of `zone`, read at its event `at` (FR-17, FR-18). */
export interface RuleClock {
  at: Date
  zone: string
}

/**
 * A clock in `zone` at `at`, or `null` where the browser can't read that
 * zone: the server resolves zones an older browser may not know yet, and
 * the rule then reads as written, as before Lucid read rules in their zone.
 */
function readableClock(at: Date, zone: string): RuleClock | null {
  try {
    utcToZoned(at, zone)
    return { at, zone }
  } catch {
    return null
  }
}

/**
 * `rule`, which recurs on the wall clock of `from`, as it reads on the wall
 * clock of `to` (FR-17, FR-18), or `null` where it does not read the same
 * there: `seriesShift` from the one wall clock to the other at the series'
 * event `at`, as if the series moved there. A rule without fixed days stays,
 * plain weekdays follow the date, and other fixed days or times only read
 * the same on the same date and clock. Its own zone leaves it as written.
 *
 * The browser shows a series, and its editors build a rule, on its own wall
 * clock; the server evaluates the rule on the series'. Two zones can be a
 * date apart for part of the year only, so `at` is the event the rule is
 * read at, the same for both directions.
 */
export function ruleInZone(rule: string, at: Date, from: string, to: string): string | null {
  return from === to ? rule : seriesShift(rule, wallClock(at, from), wallClock(at, to))
}

/**
 * Where the rule of the event series `event` recurs (FR-17, FR-18), read at
 * the event's place in the rule, its RECURRENCE-ID, not where an exception
 * moved it: a timed series in its own zone, else in UTC, as the server
 * reads a time in UTC, a floating one and one in a zone it cannot resolve
 * (see `moveAllRefusal`); `null` for an all-day series, whose days are
 * dates, the same in every zone, and for a zone the browser can't read.
 */
export function eventRuleClock(event: Pick<CalEvent, 'allDay' | 'timezone' | 'startsAt' | 'recurrenceId'>): RuleClock | null {
  if (event.allDay) return null
  return readableClock(event.recurrenceId ? new Date(event.recurrenceId) : event.startsAt, event.timezone || 'UTC')
}

/**
 * Where the rule of the series of `event` places it on the wall clock of
 * `zone`, as a wall Date of that zone (`wallDate`), once it starts at
 * `start`, a wall Date of `zone` too, by default where it is shown (FR-17,
 * FR-18): at its RECURRENCE-ID, not where an exception moved it, moved as
 * far as `start` lies from the shown start, as a save moves the series; by
 * dates where either is all-day, an all-day event's read as a date, the same
 * in every zone. What a rule leaves to the series' start, the weekday of
 * `FREQ=WEEKLY` or the day of `FREQ=MONTHLY`, is filled in from there
 * (`describeRRule`). A single event is at `start`. By default on the
 * browser's wall clock, where the event's instants are wall Dates already.
 */
export function eventRuleStart(
  event: Pick<CalEvent, 'allDay' | 'startsAt' | 'recurrenceId'>,
  start?: Date,
  allDay: boolean = event.allDay,
  zone: string = browserTimeZone(),
): Date {
  const wall = (at: Date) => (event.allDay || sameZone(zone, browserTimeZone()) ? at : wallDate(at, zone))
  const shown = wall(event.startsAt)
  if (!event.recurrenceId) return start ?? shown
  const rid = event.allDay ? utcDateToLocal(event.recurrenceId) : wall(new Date(event.recurrenceId))
  return movedAs(start ?? shown, shown, rid, allDay || event.allDay)
}

/**
 * Where the rule of the task `todo` recurs, before and after a save that
 * changes it (FR-17, FR-18), read at its current repeat's place in the rule,
 * its RECURRENCE-ID, else at its anchor (start, else due): a timed series in
 * its own zone, else in UTC, as `taskMoveRefusal` reads it, and a single task
 * with a zone of its own in that zone, which the server keeps for a rule it
 * is given. `null` where a rule recurs on dates, or, for a single task
 * without a zone, in the zone the write names, and for a zone the browser
 * can't read.
 */
export function taskRuleClock(todo: Todo): RuleClock | null {
  const anchor = taskAnchor(todo)
  if (!anchor || anchor.allDay) return null
  const zone = (todo.timezone ?? '') || (todo.recurring ? 'UTC' : '')
  return zone ? readableClock(new Date(todo.recurrenceId ?? anchor.at), zone) : null
}

/** The date that places a task's dates (start, else due) as written, with its value type; `null` without one. */
function taskAnchor(d: TaskDates): { at: string; allDay: boolean } | null {
  if (d.start) return { at: d.start, allDay: d.startAllDay }
  if (d.due) return { at: d.due, allDay: d.dueAllDay }
  return null
}

/** A task's start (`row` 0) or due (1) as written, with its value type; `null` without one. */
function taskRow(d: TaskDates, row: 0 | 1): { at: string; allDay: boolean } | null {
  if (row === 0) return d.start ? { at: d.start, allDay: d.startAllDay } : null
  return d.due ? { at: d.due, allDay: d.dueAllDay } : null
}

/** A wire date as a wall-clock string: a date (all-day) by its UTC date, a time in `zone`. */
function taskWallClock(at: string, allDay: boolean, zone: string): string {
  return allDay ? allDayWallClock(new Date(at)) : wallClock(new Date(at), zone)
}

/** Minutes from 1970-01-01T00:00 to the wall-clock string `s`, counted on the wall clock, which has no DST. */
function wallMinutes(s: string): number {
  const { days, hh, mm } = parseWallClock(s)
  return days * 1440 + hh * 60 + mm
}

/** The wall-clock string `minutes` after `s`. */
function addWallMinutes(s: string, minutes: number): string {
  return new Date((wallMinutes(s) + minutes) * 60_000).toISOString().slice(0, 16)
}

/**
 * How many periods of a monthly or yearly rule `taskShiftRefusal` checks, as
 * the server's `eventsChecked`: the months such a rule meets, and whether
 * they fall in a leap year, repeat every 48 of its steps.
 */
const periodsChecked = 48

/** A distance on the wall clock, see `wallSteps`. */
interface WallSteps {
  months: number
  days: number
  minutes: number
}

/**
 * The distance from the wall clock `from` to `to` by which a series with the
 * rule `rule` moves (FR-17), as the server's `wallSteps` counts it: for a
 * monthly or yearly rule, whose repeats keep their day of the month, in
 * calendar months and then days, for any other in calendar days; and the
 * change in the time of day in minutes, none with `byDays`, for a move
 * between a date and a time, which moves by its change of date alone.
 */
function wallSteps(rule: string, from: string, to: string, byDays: boolean): WallSteps {
  const f = parseWallClock(from)
  const t = parseWallClock(to)
  const freq = rulePart(rule, 'FREQ').toUpperCase()
  const byMonth = freq === 'MONTHLY' || freq === 'YEARLY'
  return {
    months: byMonth ? (t.y - f.y) * 12 + t.mo - f.mo : 0,
    days: byMonth ? t.d - f.d : t.days - f.days,
    minutes: byDays ? 0 : t.hh * 60 + t.mm - (f.hh * 60 + f.mm),
  }
}

/**
 * Why a task series with the rule `rule` cannot follow its later repeat from
 * the wall clock `shown` to `to`, moving from `current`, its date at the
 * repeat it moves from, or `null` if it can (FR-17); each "yyyy-MM-ddTHH:mm"
 * on the series' wall clock, `byDays` for a move between a date and a time.
 * Mirrors the server's `repeatMoveRefusal`: `current` moves by `wallSteps`
 * from `shown` to `to`, refused as `shiftRefusal` classifies it where the
 * rule can't follow (`fixedTimes`, `fixedDays`). A monthly or yearly rule
 * without fixed days also refuses a change of months or days from a repeat
 * shown on another day of the month than `current`'s (`offDay`), and one
 * that puts `current`, or a repeat of a later period its INTERVAL counts, on
 * a day its month lacks (`offMonth`); the first `periodsChecked` periods
 * stand for all, those without `current`'s day skipped, as the rule skips
 * them.
 */
export function taskShiftRefusal(rule: string, current: string, shown: string, to: string, byDays = false): ShiftReason | null {
  const steps = wallSteps(rule, shown, to, byDays)
  const refused = shiftRefusal(rule, current, movedWallClock(current, steps))
  return refused ?? monthEndRefusal(rule, current, shown, steps, periodsChecked)
}

/**
 * Why the rule `rule` cannot follow its later repeat, shown at `shown`, moved by `steps` from `current`, the date the
 * series has at the repeat it moves from, over a month end, or `null` if it can (FR-17), as the server's
 * `monthEndRefusal` decides it: a monthly or yearly rule without fixed days refuses a change of months or days from a
 * repeat shown on another day of the month than `current`'s (`offDay`), and one that puts `current`, or a repeat of
 * a later period its INTERVAL counts, on a day its month lacks (`offMonth`). The first `periods` periods, `current`'s
 * first, are checked, those without `current`'s day skipped, as the rule skips them.
 */
function monthEndRefusal(
  rule: string,
  current: string,
  shown: string,
  { months, days }: WallSteps,
  periods: number,
): ShiftReason | null {
  const freq = rulePart(rule, 'FREQ').toUpperCase()
  if ((freq !== 'MONTHLY' && freq !== 'YEARLY') || ruleHasFixedDays(rule) || (months === 0 && days === 0)) return null
  const c = parseWallClock(current)
  if (parseWallClock(shown).d !== c.d) return 'offDay'
  const n = Number(rulePart(rule, 'INTERVAL'))
  const step = (Number.isInteger(n) && n > 1 ? n : 1) * (freq === 'YEARLY' ? 12 : 1)
  // The day of the month `month` (0-based, running on past December) has for `day`, as Date.UTC carries it over.
  const dayOf = (month: number, day: number) => new Date(Date.UTC(c.y, month, day)).getUTCDate()
  for (let i = 0; i < periods; i++) {
    const month = c.mo - 1 + i * step
    if (dayOf(month, c.d) === c.d && dayOf(month + months, c.d + days) !== c.d + days) return 'offMonth'
  }
  return null
}

/**
 * Why a task series with the rule `rule` cannot take the rule `newRule` (`''` for none) set with "all repeats" at its
 * later repeat moved from the wall clock `shown` to `to`, or `null` if it can (FR-17); each "yyyy-MM-ddTHH:mm" on the
 * series' wall clock, `byDays` for a move between a date and a time. Mirrors the server's `ruleChangeRefusal`: the
 * series starts over at its current repeat, at `current`, its date there on the row the move is measured on, which
 * moves by `wallSteps` from `shown` to `to`, counted by the old rule, to `start`, the new rule's first date: `current`
 * moved, or a start added at the repeat, at its distance entered from there. That rule follows nothing, so no fixed
 * days refuse the move, and the new rule makes the later dates: only the current repeat moved is checked, whatever
 * days the old rule is on. The months of a monthly or yearly rule's move must not put it on a month that lacks its day
 * of the month unless the days bring it onto one that month has (`carriedOver`, else `offMonth`); where the month has
 * its day, the days count from there as a plain offset, also over a month end. A rule without fixed days also moves
 * only from a repeat shown on its day of the month onto a day its month has (`monthEndRefusal`). A new rule's INTERVAL
 * must count its periods from `start` in the period of `edited`, the repeat's first date as entered, where the editor
 * shows it (`inPhase`, else `offPhase`): the two dates the server reads what the rule leaves to its start between,
 * both on the wall clock of `start`'s zone. At the current repeat, where `current` is shown, it never refuses:
 * `current` moves onto `to`.
 */
export function taskRuleRefusal(
  rule: string,
  newRule: string,
  current: string,
  shown: string,
  to: string,
  start: string,
  edited: string,
  byDays = false,
): ShiftReason | null {
  const steps = wallSteps(rule, shown, to, byDays)
  const refused = monthEndRefusal(rule, current, shown, steps, 1) ?? (carriedOver(current, steps) ? 'offMonth' : null)
  if (refused) return refused
  return newRule !== '' && !inPhase(newRule, start, edited) ? 'offPhase' : null
}

/**
 * Whether the wall clock `current`, moved by the months and days of `steps` as a monthly or yearly rule's move counts
 * them (`wallSteps`; days alone for any other rule), runs out of the month the months reach, as `Date.UTC` carries it,
 * because that month lacks both its day of the month and the day its days count to (FR-17), as the server's
 * `carriedOver` decides it: the 31st of January moved a month on and a day back, as the repeat of 31 March to 30 April,
 * would go to 30 February, which runs over into March; moved to 20 April, it goes to 20 February. Where the month has
 * `current`'s day, the days count from there as a plain offset, which a month end does not stop: the 1st of January
 * moved as the 15th to the 14th goes to 31 December.
 */
function carriedOver(current: string, { months, days }: WallSteps): boolean {
  const c = parseWallClock(current)
  const dayOf = (day: number) => new Date(Date.UTC(c.y, c.mo - 1 + months, day)).getUTCDate()
  return dayOf(c.d) !== c.d && dayOf(c.d + days) !== c.d + days
}

/**
 * Whether a series from the wall clock `start` counts the INTERVAL of the rule `rule` in the periods of the wall clock
 * `edited`, each "yyyy-MM-ddTHH:mm" (FR-17), as the server's `inPhase` decides it: whether their years, months, weeks
 * from the rule's WKST (Monday without one), days, hours, minutes or seconds lie a whole number of intervals apart.
 * True for an INTERVAL of 1 and for a rule it can't read.
 */
export function inPhase(rule: string, start: string, edited: string): boolean {
  const n = Number(rulePart(rule, 'INTERVAL') || '1')
  const wkst = weekdayIndex(rulePart(rule, 'WKST').toUpperCase() || 'MO')
  if (!Number.isInteger(n) || n <= 1 || wkst === -1) return true
  const s = parseWallClock(start)
  const a = parseWallClock(edited)
  // The day the week of a wall clock starts on, counted from 1970-01-01, a Thursday (Monday 0, as in rrule-go).
  const weekStart = (w: { days: number }) => w.days - floorMod(floorMod(w.days + 3, 7) - floorMod(wkst - 1, 7), 7)
  const minutes = (w: { days: number; hh: number; mm: number }) => w.days * 1440 + w.hh * 60 + w.mm
  let diff: number
  switch (rulePart(rule, 'FREQ').toUpperCase()) {
    case 'YEARLY':
      diff = a.y - s.y
      break
    case 'MONTHLY':
      diff = (a.y - s.y) * 12 + a.mo - s.mo
      break
    case 'WEEKLY':
      diff = (weekStart(a) - weekStart(s)) / 7
      break
    case 'DAILY':
      diff = a.days - s.days
      break
    case 'HOURLY':
      diff = floorDiv(minutes(a), 60) - floorDiv(minutes(s), 60)
      break
    case 'MINUTELY':
      diff = minutes(a) - minutes(s)
      break
    case 'SECONDLY':
      diff = (minutes(a) - minutes(s)) * 60
      break
    default:
      return true
  }
  return floorMod(diff, n) === 0
}

/**
 * The wall clock `s` moved by `steps` (FR-17), as the server's `wallMove`
 * moves a time, a day its month lacks running over into the next one as
 * `time.Date` carries it; a date (`allDay`) by its months and days alone.
 */
function movedWallClock(s: string, { months, days, minutes }: WallSteps, allDay = false): string {
  const w = parseWallClock(s)
  const mm = w.mm + (allDay ? 0 : minutes)
  return new Date(Date.UTC(w.y, w.mo - 1 + months, w.d + days, w.hh, mm)).toISOString().slice(0, 16)
}

/**
 * The wall clock `s`, a time in `zone`, `ms` later, exactly, as the server
 * adds a length to a time (FR-16); a date (`allDay`) by the whole days in
 * `ms`. No time is `s` itself, also one `zone` skips (#8).
 */
function wallClockAfter(s: string, ms: number, allDay: boolean, zone: string): string {
  if (ms === 0) return s
  if (allDay) return movedWallClock(s, { months: 0, days: Math.round(ms / 86_400_000), minutes: 0 }, true)
  return wallClock(new Date(zonedToUtc(s.slice(0, 10), s.slice(11, 16), zone).getTime() + ms), zone)
}

/**
 * Why "all repeats" saved in the editor at the later `repeat` it names
 * (`instanceStart`) cannot move its series to the dates `to` (FR-17), or
 * `null` if it can, as the server's `moveMeasured` decides it; see
 * `taskMoveRefusal` for how wall clocks are read. The series' own dates are
 * those of its current repeat (`repeat.todo`), which an override of another
 * app there can differ from.
 *
 * Of its two dates, its rows, the series loses one the save leaves out and
 * takes one the save adds where the repeat and the series lack it; one only
 * the repeat shows, another app's, stays the repeat's own (`rowsFor`), and
 * where the series would keep no date of its own, the save is refused
 * (`noDate`). The move is measured on the series' first date, its start,
 * else its due, where the repeat and the save have it, else on the other
 * where both have it, else from the start of each, else its due
 * (`measuredRow`): `taskShiftRefusal` from the series' date on that row at
 * its current repeat, a due at the current repeat's length from its
 * RECURRENCE-ID. Then the rule, and the references with it, move from that
 * RECURRENCE-ID to the series' new first date, which must be a move every
 * repeat follows too: the series' date on the row measured, moved as
 * measured, its first date or, where the start goes, its due (from 30 April,
 * due on 1 May, a month later: 1 June, not its start moved plus its length,
 * 31 May); a start added as far from there as it is entered from the date
 * measured to; where it takes the other value type, the date entered put on
 * the day the date measured moves to (the server's `rowDates` and
 * `datesOn`). Where the series recurs from its other date afterwards, that
 * is another move than the one measured even where none was measured: from
 * the 30th onto a due on the 31st, say.
 *
 * With `newRule`, the rule the save sets (`''` removes it), the series starts over at its current repeat instead,
 * moved as far as the repeat moves, as the server's `movedCurrent` moves it, checked by `taskRuleRefusal` from the
 * current repeat's date as listed on the row measured (its due, where a start goes), after `noDate`. The new rule
 * starts where that date moves to, or at a start added, at its distance entered from there, as for a move, and counts
 * its interval from there in the period of the repeat's first date as entered, but one only the repeat shows: a series
 * due on Monday 5 October, given a start two days before its due at the repeat of Thursday the 22nd, starts over on
 * Saturday 3 October, and every 2 weeks from there leaves out the 20th.
 */
function namedMoveRefusal(repeat: TaskRepeat, to: ZonedTaskDates, newRule?: string): ShiftReason | null {
  const { todo, shown } = repeat
  // The rows, [start, due], the series has, the repeat shows and the save has.
  const has: [boolean, boolean] = [!!todo.start, !!todo.due]
  const shows: [boolean, boolean] = [!!shown.start, !!shown.due]
  const enters: [boolean, boolean] = [!!to.start, !!to.due]
  const keeps = (i: 0 | 1) => enters[i] && (has[i] || !shows[i])
  if (!keeps(0) && !keeps(1)) return 'noDate'
  const onDue = !has[0]
  const [first, other]: [0 | 1, 0 | 1] = onDue ? [1, 0] : [0, 1]
  let fromRow: 0 | 1 = shows[0] ? 0 : 1
  let toRow: 0 | 1 = enters[0] ? 0 : 1
  if (shows[first] && enters[first]) fromRow = toRow = first
  else if (shows[other] && enters[other]) fromRow = toRow = other
  const from = taskRow(shown, fromRow)
  const moved = taskRow(to, toRow)
  if (!from || !moved) return null
  // Left out, or empty, for a date or a time the server reads in UTC; the dates entered in the zone the write names.
  const zone = (todo.timezone ?? '') || 'UTC'
  const toZone = (to.timezone ?? '') || zone
  const shownWall = taskWallClock(from.at, from.allDay, zone)
  const movedWall = taskWallClock(moved.at, moved.allDay, toZone)
  const byDays = from.allDay !== moved.allDay
  // Measured on the due of a series with a start (its start removed), the series' due at the current repeat.
  const onSeriesDue = fromRow === 1 && !onDue && has[1]
  const steps = wallSteps(todo.rrule, shownWall, movedWall, byDays)

  // The current repeat's dates are the series' own.
  const [rid, ridDates] = todo.recurrenceId ? [todo.recurrenceId, todo] : [repeat.recurrenceId, shown]
  const ridAllDay = taskAnchor(ridDates)?.allDay ?? from.allDay
  const ruleWall = taskWallClock(rid, ridAllDay, zone)
  // The series' date on the row measured at the current repeat: for a new rule as listed, where the rule starts over;
  // else at its RECURRENCE-ID, a due at the current repeat's length from it.
  let current: string
  if (newRule !== undefined) {
    const at = taskRow(todo, onSeriesDue ? 1 : first)
    if (!at) return null
    current = taskWallClock(at.at, at.allDay, zone)
  } else {
    const length = todo.start && todo.due ? Date.parse(todo.due) - Date.parse(todo.start) : 0
    current = onSeriesDue
      ? taskWallClock(new Date(Date.parse(rid) + length).toISOString(), todo.dueAllDay, zone)
      : ruleWall
    const refused = taskShiftRefusal(todo.rrule, current, shownWall, movedWall, byDays)
    if (refused) return refused
  }

  // Where the series takes the other value type, the date entered on the row measured, but one only the repeat
  // shows, lands on the day the series' date there moves to, and the start entered, else the due, keeps its days
  // to it. Else the series' date on the row measured moves as measured, its first date or, where the start goes,
  // its due, and a date added lies at its distance entered from there.
  const retype = from.allDay === ridAllDay && moved.allDay !== ridAllDay
  // The dates entered, but one only the repeat shows, another app's (the server's `withoutOwnRows`).
  const entered = (i: 0 | 1) => (shows[i] && !has[i] ? null : taskRow(to, i))
  let start: string
  if (retype) {
    const measured = (toRow === 1 && entered(1)) || entered(0) === null ? entered(1) : entered(0)
    const anchor = entered(0) ?? entered(1)
    if (!measured || !anchor) return null
    const dayOf = (at: string) => parseWallClock(taskWallClock(at, measured.allDay, toZone)).days
    const day = movedWallClock(current, { ...steps, days: steps.days + dayOf(anchor.at) - dayOf(measured.at) }, true)
    start = `${day.slice(0, 10)}T00:00`
  } else {
    const change = (i: 0 | 1) => (has[i] && !enters[i] ? 'removed' : enters[i] && !shows[i] ? 'added' : 'kept')
    // A time added to an all-day series by the days between the dates entered, else exactly.
    const dayOf = (at: string) => parseWallClock(taskWallClock(at, false, toZone)).days
    const added = (at: { at: string; allDay: boolean }) =>
      ridAllDay && !at.allDay
        ? (dayOf(at.at) - dayOf(moved.at)) * 86_400_000
        : Date.parse(at.at) - Date.parse(moved.at)
    const startTo = taskRow(to, 0)
    const dueTo = taskRow(to, 1)
    let distance = 0
    if (startTo && change(0) === 'added') distance = added(startTo)
    else if ((onDue || change(0) === 'removed') && dueTo && change(1) === 'added') distance = added(dueTo)
    const measured = movedWallClock(current, steps, onSeriesDue ? todo.dueAllDay : ridAllDay)
    start = wallClockAfter(measured, distance, ridAllDay, toZone)
  }
  if (newRule !== undefined) {
    // Where the editor shows the repeat, as the server hands it to `spellOut` with the new rule's first date, read on
    // the wall clock that date is in: a date's in UTC.
    const edited = entered(0) ?? entered(1)
    if (!edited) return null
    const startAllDay = retype ? edited.allDay : ridAllDay
    const editedWall = taskWallClock(edited.at, edited.allDay, startAllDay ? 'UTC' : toZone)
    return taskRuleRefusal(todo.rrule, newRule, current, shownWall, movedWall, start, editedWall, byDays)
  }
  return taskShiftRefusal(todo.rrule, ruleWall, ruleWall, start, retype)
}

/**
 * Why a task series cannot follow its `repeat` to the dates `to` (FR-17), or
 * `null` if it can, classified as `moveAllRefusal` classifies it. The rule
 * moves from the RECURRENCE-ID of the repeat, or, `from: 'current'` for
 * "all repeats" from a later repeat, of the series' current repeat
 * (`todo.recurrenceId`), by the distance the repeat moves: from the dates it
 * is shown on to `to`, each anchored on its start, else its due, in days and
 * minutes on the wall clock. That is the distance of an override another app
 * moved too, as the server measures it: `applyMove` at the current repeat,
 * whose drags send the series' dates moved by days, and the new series of a
 * split, which starts at the repeat's start, else its due.
 *
 * `from: 'named'` is "all repeats" saved in the editor at a later repeat,
 * which names it (`instanceStart`), checked as the server checks it
 * (`namedMoveRefusal`): from the current repeat's RECURRENCE-ID by the
 * months and days, or days, the repeat moves, on the row the server measures
 * it on, refused over a month end too, and a series left without a date of
 * its own (`noDate`). A time entered is read in the zone the write names for
 * it (`to.timezone`), where the server reads it. With `newRule`, the rule the
 * save sets there (`''` removes it), the series starts over at its current
 * repeat, moved as far, checked by `taskRuleRefusal`; `'repeat'` and
 * `'current'` don't read it.
 *
 * Wall clocks are read in the series' zone (`todo.timezone`), else in UTC,
 * as the server reads a time in UTC ("Z"), a floating one and one in a zone
 * it cannot resolve, which it reports without `timezone`; as an event's
 * (`moveAllRefusal`), never in the browser's zone. A date, all-day, is read
 * by its UTC date. A time given to a repeat shown on a date of a series
 * without a zone, an all-day series, is read in the zone the write names
 * (`to.timezone`), else in UTC, where the server writes it and reads the
 * move. A RECURRENCE-ID is read in the value type of the repeat it names, as
 * shown. A move between a date and a time moves by its change of date alone,
 * as on the server. An off-rule current repeat moves from its RECURRENCE-ID
 * too, where the server takes the rule's instance before it; where they
 * disagree, the server refuses the write. No dates to move to, or none
 * shown, is no move here.
 */
export function taskMoveRefusal(
  repeat: TaskRepeat,
  to: ZonedTaskDates,
  from: 'repeat' | 'current' | 'named',
  newRule?: string,
): ShiftReason | null {
  if (from === 'named') return namedMoveRefusal(repeat, to, newRule)
  const { todo } = repeat
  const shown = taskAnchor(repeat.shown)
  const moved = taskAnchor(to)
  if (!shown || !moved) return null
  // Left out, or empty, for a date or a time the server reads in UTC.
  const zone = (todo.timezone ?? '') || 'UTC'
  // An all-day series takes a time in the write's zone (the server's seriesForm and moveShown).
  const movedZone = shown.allDay && !moved.allDay && !todo.timezone ? (to.timezone ?? '') || 'UTC' : zone
  const shownWall = taskWallClock(shown.at, shown.allDay, zone)
  const movedWall = taskWallClock(moved.at, moved.allDay, movedZone)

  // The current repeat's dates are the series' own.
  const [rid, ridDates] =
    from === 'current' && todo.recurrenceId ? [todo.recurrenceId, todo] : [repeat.recurrenceId, repeat.shown]
  const ridWall = taskWallClock(rid, taskAnchor(ridDates)?.allDay ?? shown.allDay, zone)
  const before = wallMinutes(shownWall)
  const after = wallMinutes(movedWall)
  const distance =
    shown.allDay === moved.allDay ? after - before : (Math.floor(after / 1440) - Math.floor(before / 1440)) * 1440
  return shiftRefusal(todo.rrule, ridWall, addWallMinutes(ridWall, distance))
}

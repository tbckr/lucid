import { describe, expect, it } from 'vitest'
import { apiEvent, calendar, diagnosticsReport, occurrence, todo } from '@/test/fixtures'
import {
  calendarSchema,
  deletedOccurrenceSchema,
  diagnosticsReportSchema,
  eventRestoreSchema,
  eventSchema,
  followingSchema,
  objectContentSchema,
  objectSkeletonSchema,
  parseList,
  restoredTodoSchema,
  sessionSchema,
  skeletonSchema,
  todoFollowingSchema,
  todoOccurrenceSchema,
  todoSchema,
  toCorrupted,
  updatedTodoSchema,
} from './schemas'

// What the backend would never send as an item color (FR-06): the frontend treats each as absent.
const unreadableColors = ['DarkTurquoise', 'red', '#abc', '#00ced1ff', '00ced1', '  ', '', null, 7]

describe('schemas', () => {
  it('accepts a documented event and fills optional fields', () => {
    const { description: _d, location: _l, timezone: _t, rrule: _r, modified: _m, ...minimal } = apiEvent()
    const e = eventSchema.parse(minimal)
    expect(e.description).toBe('')
    expect(e.rrule).toBe('')
    expect(e.modified).toBe(false)
  })

  it('parses modified', () => {
    expect(eventSchema.parse(apiEvent({ modified: true })).modified).toBe(true)
  })

  // FR-18: the zone of DTEND, "" where the server leaves it out.
  it('parses endTimezone, empty when left out', () => {
    const { endTimezone: _e, ...minimal } = apiEvent()
    expect(eventSchema.parse(minimal).endTimezone).toBe('')
    expect(eventSchema.parse(apiEvent({ endTimezone: 'Asia/Tokyo' })).endTimezone).toBe('Asia/Tokyo')
  })

  // #11: an event an override describes keeps its place when the series' repeat changes.
  it('parses override, false when left out', () => {
    expect(eventSchema.parse(apiEvent()).override).toBe(false)
    expect(eventSchema.parse({ ...apiEvent(), override: true }).override).toBe(true)
  })

  it('parses the flags that decide whether a series can be split, false when left out', () => {
    const { first: _f, hasAttendees: _a, ...unflagged } = apiEvent()
    const left = eventSchema.parse(unflagged)
    expect([left.first, left.hasAttendees]).toEqual([false, false])
    const flagged = eventSchema.parse({ ...apiEvent(), first: true, hasAttendees: true })
    expect([flagged.first, flagged.hasAttendees]).toEqual([true, true])
  })

  it('parses the answer of a split: the new series, the old one\'s ETag and an undo token, each optional but the event', () => {
    const e = apiEvent({ id: 'e2' })
    expect(followingSchema.parse({ event: e }).etag).toBe('')
    expect(followingSchema.parse({ event: e }).undoToken).toBeUndefined()
    const full = followingSchema.parse({ event: e, etag: '"3"', undoToken: 'tok' })
    expect([full.event.id, full.etag, full.undoToken]).toEqual(['e2', '"3"', 'tok'])
    expect(followingSchema.safeParse({ etag: '"3"' }).success).toBe(false)
    expect(followingSchema.safeParse({ event: { id: 'e2' } }).success).toBe(false)
  })

  it('keeps the undo token of a change of an event series, and parses events without one', () => {
    expect(eventSchema.parse(apiEvent()).undoToken).toBeUndefined()
    expect(eventSchema.parse(apiEvent({ undoToken: 'tok' })).undoToken).toBe('tok')
  })

  it('rejects events whose end is before start or with bad dates', () => {
    expect(eventSchema.safeParse(apiEvent({ end: '2026-09-25T07:00:00Z' })).success).toBe(false)
    expect(eventSchema.safeParse(apiEvent({ start: 'tomorrow' })).success).toBe(false)
    expect(eventSchema.safeParse(apiEvent({ recurrenceId: '2026-09-25T08:00:00Z' })).success).toBe(true)
  })

  it('reads an item color only as #rrggbb, any case, trimmed, and as absent otherwise (FR-06)', () => {
    expect(eventSchema.parse(apiEvent()).color).toBeUndefined()
    expect(eventSchema.parse({ ...apiEvent(), color: '#00CED1' }).color).toBe('#00ced1')
    expect(eventSchema.parse({ ...apiEvent(), color: '  #00ced1  ' }).color).toBe('#00ced1')
    for (const color of unreadableColors) {
      const parsed = eventSchema.safeParse({ ...apiEvent(), color })
      expect(parsed.success, String(color)).toBe(true)
      expect(parsed.data?.color, String(color)).toBeUndefined()
    }
  })

  it('shows an event list item with a color it cannot read as a normal one, not as corrupted (FR-06, FR-19)', () => {
    const list = [apiEvent({ color: '#00CED1' }), { ...apiEvent({ id: 'e2' }), color: 'red' }]
    const { items, corrupted } = parseList(eventSchema, list, 'c1')
    expect(corrupted).toEqual([])
    expect(items.map((e) => [e.id, e.color])).toEqual([
      ['e1', '#00ced1'],
      ['e2', undefined],
    ])
  })

  it('normalises calendar colors', () => {
    const c = calendarSchema.parse({
      id: 'a',
      stableId: 'sa',
      name: 'A',
      color: 'red',
      readOnly: false,
      supportsEvents: true,
      supportsTodos: false,
    })
    expect(c.color).toBe('#4a45d6')
    expect(c.description).toBe('')
    const base = { id: 'a', stableId: 'sa', name: 'A', readOnly: false, supportsEvents: true, supportsTodos: false }
    expect(calendarSchema.parse({ ...base, color: '#3B82F6FF' }).color).toBe('#3b82f6')
    expect(calendarSchema.parse({ ...base, color: 'abc' }).color).toBe('#aabbcc')
  })

  it('requires the stable ID of a calendar, the key settings follow across restarts', () => {
    const { stableId: _s, ...unkeyed } = calendar()
    expect(calendarSchema.safeParse(unkeyed).success).toBe(false)
    expect(calendarSchema.safeParse({ ...unkeyed, stableId: '' }).success).toBe(false)
    expect(calendarSchema.parse(calendar({ stableId: 'LnPSpWilT2g0Vp-af-NYtX' })).stableId).toBe('LnPSpWilT2g0Vp-af-NYtX')
  })

  it('reads a todo color like an event color, as #rrggbb or absent (FR-06)', () => {
    expect(todoSchema.parse(todo()).color).toBeUndefined()
    expect(todoSchema.parse({ ...todo(), color: '#008080' }).color).toBe('#008080')
    expect(todoSchema.parse({ ...todo(), color: ' #FFA500 ' }).color).toBe('#ffa500')
    for (const color of unreadableColors) {
      const parsed = todoSchema.safeParse({ ...todo(), color })
      expect(parsed.success, String(color)).toBe(true)
      expect(parsed.data?.color, String(color)).toBeUndefined()
    }
  })

  it('parses todos with null checklist and unknown status', () => {
    const t = todoSchema.parse({
      id: 't',
      calendarId: 'c',
      uid: 'u',
      etag: 'e',
      title: 'x',
      checklist: null,
      priority: 3,
      status: 'WHATEVER',
    })
    expect(t.checklist).toEqual([])
    expect(t.status).toBe('NEEDS-ACTION')
    expect(t.dueAllDay).toBe(false)
    expect(todoSchema.safeParse({ ...t, priority: 12 }).success).toBe(false)
  })

  it('defaults the recurrence fields when a todo omits them', () => {
    const t = todoSchema.parse({
      id: 't',
      calendarId: 'c',
      uid: 'u',
      etag: 'e',
      title: 'x',
      priority: 0,
      status: 'NEEDS-ACTION',
    })
    expect(t.rrule).toBe('')
    expect(t.recurring).toBe(false)
    expect(t.fixedDays).toBe(false)
    expect(t.ruleUnsupported).toBe(false)
    expect(t.next).toBeUndefined()
  })

  it('parses what a task of the scope question carries, and leaves it out when the server does', () => {
    const base = {
      id: 't',
      calendarId: 'c',
      uid: 'u',
      etag: 'e',
      title: 'x',
      priority: 0,
      status: 'NEEDS-ACTION',
    }
    const left = todoSchema.parse(base)
    expect(left.hasAttendees).toBe(false)
    expect([left.detachedFrom, left.recurrenceId, left.timezone]).toEqual([undefined, undefined, undefined])
    const carried = todoSchema.parse({
      ...base,
      hasAttendees: true,
      detachedFrom: 'series-uid',
      recurrenceId: '2026-09-25T00:00:00Z',
      timezone: 'Europe/Berlin',
    })
    expect(carried.hasAttendees).toBe(true)
    expect([carried.detachedFrom, carried.recurrenceId, carried.timezone]).toEqual([
      'series-uid',
      '2026-09-25T00:00:00Z',
      'Europe/Berlin',
    ])
    expect(todoSchema.safeParse({ ...base, recurrenceId: 'tomorrow' }).success).toBe(false)
  })

  // FR-18: the zone of a task's DUE, left out where it has none.
  it('parses dueTimezone, absent when left out', () => {
    const base = { id: 't', calendarId: 'c', uid: 'u', etag: 'e', title: 'x', priority: 0, status: 'NEEDS-ACTION' }
    expect(todoSchema.parse(base).dueTimezone).toBeUndefined()
    expect(todoSchema.parse({ ...base, dueTimezone: 'America/New_York' }).dueTimezone).toBe('America/New_York')
  })

  it('updatedTodoSchema keeps the detached copy of a detach, todoSchema strips it', () => {
    const base = {
      id: 't',
      calendarId: 'c',
      uid: 'u',
      etag: 'e',
      title: 'x',
      priority: 0,
      status: 'NEEDS-ACTION',
    }
    expect(updatedTodoSchema.parse(base).detachedCopy).toBeUndefined()
    const withCopy = { ...base, detachedCopy: { ...base, id: 't-copy', detachedFrom: 'u' } }
    const updated = updatedTodoSchema.parse(withCopy)
    expect(updated.detachedCopy?.id).toBe('t-copy')
    expect(updated.detachedCopy?.detachedFrom).toBe('u')
    expect(todoSchema.parse(withCopy)).not.toHaveProperty('detachedCopy')
  })

  it('parses the answer of a split of a task: the new series, the old one and an undo token, which is optional', () => {
    const base = {
      id: 't',
      calendarId: 'c',
      uid: 'u',
      etag: '"1"',
      title: 'x',
      priority: 0,
      status: 'NEEDS-ACTION',
    }
    const answer = { todo: { ...base, id: 't2', uid: 'u2', recurrenceId: '2026-09-28T00:00:00Z' }, series: base }
    const bare = todoFollowingSchema.parse(answer)
    expect([bare.todo.id, bare.series.id, bare.undoToken]).toEqual(['t2', 't', undefined])
    expect(bare.todo.recurrenceId).toBe('2026-09-28T00:00:00Z')
    expect(todoFollowingSchema.parse({ ...answer, undoToken: 'tok' }).undoToken).toBe('tok')
    // The server tells no ETag of the old series that way, which is no reason to refuse the answer.
    expect(todoFollowingSchema.parse({ ...answer, series: { ...base, etag: '' } }).series.etag).toBe('')
    expect(todoFollowingSchema.safeParse({ series: base }).success).toBe(false)
    expect(todoFollowingSchema.safeParse({ todo: answer.todo }).success).toBe(false)
  })

  it('updatedTodoSchema keeps completedCopy, todoSchema strips it', () => {
    const base = {
      id: 't',
      calendarId: 'c',
      uid: 'u',
      etag: 'e',
      title: 'x',
      priority: 0,
      status: 'NEEDS-ACTION',
    }
    const withCopy = { ...base, completedCopy: { ...base, id: 't-copy' } }
    const updated = updatedTodoSchema.parse(withCopy)
    expect(updated.completedCopy?.id).toBe('t-copy')
    const plain = todoSchema.parse(withCopy)
    expect(plain).not.toHaveProperty('completedCopy')
  })

  it('updatedTodoSchema carries an undo token, absent by default', () => {
    const base = {
      id: 't',
      calendarId: 'c',
      uid: 'u',
      etag: 'e',
      title: 'x',
      priority: 0,
      status: 'NEEDS-ACTION',
    }
    expect(updatedTodoSchema.parse(base).undoToken).toBeUndefined()
    expect(updatedTodoSchema.parse({ ...base, undoToken: 'tok' }).undoToken).toBe('tok')
  })

  it('restoredTodoSchema defaults copyKept to false', () => {
    const base = {
      id: 't',
      calendarId: 'c',
      uid: 'u',
      etag: 'e',
      title: 'x',
      priority: 0,
      status: 'NEEDS-ACTION',
    }
    expect(restoredTodoSchema.parse(base).copyKept).toBe(false)
    expect(restoredTodoSchema.parse({ ...base, copyKept: true }).copyKept).toBe(true)
  })

  it('eventRestoreSchema accepts an empty answer and keeps what it carries', () => {
    expect(eventRestoreSchema.parse({})).toEqual({ etag: '', copyKept: false })
    expect(eventRestoreSchema.parse({ etag: '"3"', copyKept: true })).toEqual({ etag: '"3"', copyKept: true })
  })

  it('deletedOccurrenceSchema requires the ETag, the undo token is optional', () => {
    expect(deletedOccurrenceSchema.parse({ etag: '"3"' }).undoToken).toBeUndefined()
    expect(deletedOccurrenceSchema.parse({ etag: '"3"', undoToken: 'tok' })).toEqual({ etag: '"3"', undoToken: 'tok' })
    expect(deletedOccurrenceSchema.safeParse({ undoToken: 'tok' }).success).toBe(false)
  })

  it('requires a CSRF token in sessions', () => {
    expect(sessionSchema.safeParse({ authenticated: false }).success).toBe(false)
    expect(sessionSchema.parse({ authenticated: true, username: 'u', csrfToken: 't' }).username).toBe('u')
  })

  it('keeps the server version and tolerates its absence', () => {
    expect(sessionSchema.parse({ authenticated: false, csrfToken: 't', version: '1.2.3' }).version).toBe('1.2.3')
    expect(sessionSchema.parse({ authenticated: false, csrfToken: 't' }).version).toBeUndefined()
  })
})

describe('todoOccurrenceSchema', () => {
  it('accepts a documented occurrence', () => {
    expect(todoOccurrenceSchema.safeParse(occurrence()).success).toBe(true)
  })

  it('flags a repeat off its rule, false when the server leaves it out', () => {
    const { offRule: _o, ...plain } = occurrence()
    expect(todoOccurrenceSchema.parse(plain).offRule).toBe(false)
    expect(todoOccurrenceSchema.parse({ ...plain, offRule: true }).offRule).toBe(true)
  })

  it('reads an occurrence color like an event color, as #rrggbb or absent (FR-06)', () => {
    expect(todoOccurrenceSchema.parse(occurrence()).color).toBeUndefined()
    expect(todoOccurrenceSchema.parse({ ...occurrence(), color: '#FFA500' }).color).toBe('#ffa500')
    for (const color of unreadableColors) {
      const parsed = todoOccurrenceSchema.safeParse({ ...occurrence(), color })
      expect(parsed.success, String(color)).toBe(true)
      expect(parsed.data?.color, String(color)).toBeUndefined()
    }
  })

  it('rejects an occurrence with an unknown state', () => {
    expect(todoOccurrenceSchema.safeParse(occurrence({ state: 'later' as never })).success).toBe(false)
  })
})

describe('parseList', () => {
  it('turns invalid items into corrupted placeholders', () => {
    const good = apiEvent({ key: 'good' })
    const bad = { key: 'bad', id: 'bad', start: '2026-09-26T10:00:00Z', title: 5 }
    const res = parseList(eventSchema, [good, bad, 'garbage'], 'cal')
    expect(res.items.map((e) => e.key)).toEqual(['good'])
    expect(res.corrupted).toHaveLength(2)
    expect(res.corrupted[0]).toMatchObject({ kind: 'corrupted', key: 'bad', calendarId: 'cal' })
    expect(res.corrupted[0]?.start?.toISOString()).toBe('2026-09-26T10:00:00.000Z')
    expect(res.corrupted[0]?.reason).toContain('title')
    expect(res.corrupted[1]).toMatchObject({ key: 'corrupted:cal:2', start: null })
  })

  it('throws for non-arrays', () => {
    expect(() => parseList(eventSchema, { nope: true }, 'c')).toThrow(TypeError)
  })

  it('toCorrupted falls back to id and handles unparsable start', () => {
    const r = eventSchema.safeParse({ id: 'x', start: 'nope' })
    if (r.success) throw new Error('expected failure')
    expect(toCorrupted({ id: 'x', start: 'nope' }, 'c', 0, r.error)).toMatchObject({ key: 'x', start: null })
  })
})

describe('toCorrupted issues', () => {
  it('lists each issue by field path and code, apart from the reason shown in the UI', () => {
    const raw = { key: 'bad', id: 'bad', title: 5, end: 'zz-canary', start: '2026-09-26T10:00:00Z' }
    const r = eventSchema.safeParse(raw)
    if (r.success) throw new Error('expected failure')
    const item = toCorrupted(raw, 'cal', 0, r.error)
    expect(item.issues.length).toBeGreaterThan(1)
    expect(item.issues).toContainEqual({ path: 'title', code: 'invalid_type' })
    expect(item.issues.map((i) => i.path)).toContain('end')
    for (const issue of item.issues) expect(Object.keys(issue).sort()).toEqual(['code', 'path'])
    // The reason keeps its text for the UI; the issues carry none of it.
    expect(item.reason).toContain('title: ')
    expect(JSON.stringify(item.issues)).not.toContain('zz-canary')
  })

  it('names a failure of the whole item (root)', () => {
    const r = eventSchema.safeParse('garbage')
    if (r.success) throw new Error('expected failure')
    expect(toCorrupted('garbage', 'cal', 3, r.error).issues).toEqual([{ path: '(root)', code: 'invalid_type' }])
  })

  it('counts a refinement of the whole item under its path', () => {
    const raw = apiEvent({ start: '2026-09-25T09:00:00Z', end: '2026-09-25T08:00:00Z' })
    const r = eventSchema.safeParse(raw)
    if (r.success) throw new Error('expected failure')
    expect(toCorrupted(raw, 'cal', 0, r.error).issues).toEqual([{ path: 'end', code: 'custom' }])
  })
})

describe('diagnostics schemas', () => {
  it('accepts a documented report', () => {
    const r = diagnosticsReportSchema.safeParse(diagnosticsReport())
    expect(r.success).toBe(true)
  })

  it('rejects a report without format, or with another one', () => {
    const { format: _f, ...unformatted } = diagnosticsReport()
    expect(diagnosticsReportSchema.safeParse(unformatted).success).toBe(false)
    expect(diagnosticsReportSchema.safeParse({ ...diagnosticsReport(), format: 2 }).success).toBe(false)
  })

  it('keeps an unknown top-level key, and unknown keys inside what it validates', () => {
    const base = diagnosticsReport()
    const raw = {
      ...base,
      future: { a: 1 },
      lucid: { version: '1', mode: 'local', os: 'linux', arch: 'arm64', future: true },
      server: { host: 'h', product: 'p', dav: 'd', future: 'x' },
    }
    const parsed = diagnosticsReportSchema.parse(raw)
    expect(parsed.future).toEqual({ a: 1 })
    expect(parsed.lucid.os).toBe('linux')
    expect(parsed.lucid.future).toBe(true)
    expect(parsed.server.future).toBe('x')
    // The parts the browser does not read stay as they were.
    expect(parsed.calendars).toEqual(base.calendars)
    expect(parsed.account).toEqual(base.account)
    expect(parsed.exchanges).toEqual(base.exchanges)
  })

  it('needs the fields it reads', () => {
    for (const key of ['lucid', 'authenticated', 'server', 'exchanges', 'problems'] as const) {
      const { [key]: _gone, ...rest } = diagnosticsReport()
      expect(diagnosticsReportSchema.safeParse(rest).success, key).toBe(false)
    }
    const { version: _v, ...noVersion } = diagnosticsReport().lucid
    expect(diagnosticsReportSchema.safeParse({ ...diagnosticsReport(), lucid: noVersion }).success).toBe(false)
  })

  it('reads problems with or without an object, request ID and truncation', () => {
    const base = { at: 'x', kind: 'invalid_xml', path: '{home}/', reason: 'HTTP 500', skeleton: { text: '<a/>' } }
    const parsed = diagnosticsReportSchema.parse(
      diagnosticsReport({
        problems: [
          base,
          { ...base, requestId: 'r1', objectId: 'o1', skeleton: { text: '<a/>', truncated: true } },
          { ...base, newKey: 1 },
        ],
      }),
    )
    expect(parsed.problems.map((p) => p.objectId)).toEqual([undefined, 'o1', undefined])
    expect(parsed.problems[0]?.requestId).toBeUndefined()
    expect(parsed.problems[0]?.skeleton.truncated).toBeUndefined()
    expect(parsed.problems[1]?.skeleton.truncated).toBe(true)
    expect(parsed.problems[2]?.newKey).toBe(1)
    // Not filled in: the report stays what the server wrote.
    expect('truncated' in (parsed.problems[0]?.skeleton ?? {})).toBe(false)
  })

  it('rejects a problem without kind, path, reason or skeleton', () => {
    const base = { kind: 'invalid_xml', path: 'p', reason: 'r', skeleton: { text: 't' } }
    for (const key of ['kind', 'path', 'reason', 'skeleton'] as const) {
      const { [key]: _gone, ...rest } = base
      expect(diagnosticsReportSchema.safeParse({ ...diagnosticsReport(), problems: [rest] }).success, key).toBe(false)
    }
  })

  it('reads a skeleton whose truncated flag is left out', () => {
    expect(skeletonSchema.parse({ text: 'BEGIN:VCALENDAR\n' })).toEqual({ text: 'BEGIN:VCALENDAR\n' })
    expect(skeletonSchema.parse({ text: 'x', truncated: true }).truncated).toBe(true)
    expect(skeletonSchema.safeParse({ truncated: true }).success).toBe(false)
  })

  it('reads the skeleton and the content of an object', () => {
    expect(objectSkeletonSchema.parse({ id: 'o1', skeleton: { text: 't' } })).toEqual({
      id: 'o1',
      skeleton: { text: 't' },
    })
    expect(objectSkeletonSchema.safeParse({ id: 'o1' }).success).toBe(false)
    expect(objectContentSchema.parse({ id: 'o1', content: 'BEGIN:VCALENDAR\r\n' })).toEqual({
      id: 'o1',
      content: 'BEGIN:VCALENDAR\r\n',
    })
    expect(objectContentSchema.safeParse({ id: 'o1', content: 5 }).success).toBe(false)
    expect(objectContentSchema.safeParse({ content: 'x' }).success).toBe(false)
  })
})

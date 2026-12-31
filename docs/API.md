# Lucid REST API (v1)

This is the contract between the frontend (`web/`) and the Go backend
(`internal/httpapi`). JSON types mirror `internal/domain/domain.go`.

## Conventions

- Base path: `/api/v1`. Request and response bodies are `application/json`
  (UTF-8). Request bodies are limited to 1 MiB.
- All timestamps are RFC 3339 strings. The backend returns UTC (`...Z`).
  All-day events use midnight UTC of the date, `end` is exclusive.
- IDs (`calendarId`, `eventId`, `todoId`) are opaque URL-safe strings, valid
  until Lucid restarts; persist a calendar's `stableId`, not its `id`. Use
  them verbatim in paths. They are encrypted resource paths under a key that
  exists only in RAM, so access and reverse-proxy logs show nothing of
  usernames, calendar or object names. The routes of one occurrence
  (`.../occurrences/{recurrenceId}`, `.../following/{recurrenceId}`) are the
  exception: their path carries the occurrence's start time, which these logs
  then show, though not the event's or task's name or content. An ID from
  before a restart is `404 not_found`. An ID longer than 1024 characters is
  `400 invalid_input`, so the lists leave out an object whose path on the
  CalDAV server is longer than 752 bytes: its ID would be longer.
- Authentication: session cookie `lucid_session` (HttpOnly, SameSite=Strict,
  and Secure in server mode; in local mode, which serves plain HTTP on the
  loopback interface only, it is not Secure). The frontend never sees
  credentials after login.
- **Local mode `Host` check:** in local mode every request whose `Host`
  header names anything but `localhost` or `127.0.0.1` (any port) is answered
  with a plain-text `403` (`invalid Host header`), not the error envelope. It
  protects against DNS rebinding and is not part of the API error contract.
- **CSRF**: every `POST`, `PUT`, `PATCH`, `DELETE` must send the header
  `X-CSRF-Token: <token>`. The token comes from `GET /api/v1/session` or from
  the login response and is rotated on login. Missing/invalid token → `403`
  with code `csrf_invalid`; the frontend should refetch `/session` and retry once.
- **Concurrency**: `PUT`/`DELETE` of events and todos must send
  `If-Match: <etag>` (the `etag` field, verbatim). Mismatch → `409 conflict`.
- **Freshness**: the event and todo lists (`.../events`, `.../todos`,
  `.../todos/occurrences`) come from a cache that is served without asking
  the CalDAV server for `LUCID_CACHE_FRESHNESS` after its last check, so a
  change made in another app can take that long to show. A request with
  `X-Lucid-Revalidate: 1` skips that window: the backend checks the
  calendar's CTag (or sync-token) first and reloads it only if it changed.
  The frontend sends it on a manual refresh. `Cache-Control: no-cache` does
  not skip it, because browsers add it to every `fetch` made with
  `cache: 'no-store'`.
- **Request ID**: every response carries `X-Request-Id`. The same ID is on
  every log line of the request, and on the exchanges and problems recorded
  for it in the problem report (`requestId`, see *Diagnostics*), so an error
  the user sees can be found in both.
- Errors always have this shape:

  ```json
  { "error": { "code": "conflict", "message": "human readable text" } }
  ```

  | Status | code                  | Meaning                                        |
  |--------|-----------------------|------------------------------------------------|
  | 400    | `invalid_input`       | Validation failed (`message` says why)         |
  | 400    | `forbidden_target`    | Server URL points to a blocked (internal) net  |
  | 400    | `series_move_unsupported` | This series can't move like this, only this one can |
  | 400    | `series_split_unsupported` | This series can't be split, only this one or all can change |
  | 401    | `unauthenticated`     | No/expired session → show login (also after a forced logout, see *Session & Auth*) |
  | 401    | `invalid_credentials` | Login rejected by the CalDAV server            |
  | 403    | `csrf_invalid`        | Missing/wrong CSRF token                       |
  | 403    | `read_only`           | Calendar is read-only                          |
  | 404    | `not_found`           | Calendar/event/todo does not exist             |
  | 409    | `conflict`            | ETag mismatch, reload and retry                |
  | 422    | `discovery_failed`    | No CalDAV service found at the given URL       |
  | 422    | `unsupported_component` | Calendar does not accept this type (event/todo) |
  | 428    | `precondition_required` | `If-Match` header missing                    |
  | 429    | `rate_limited`        | Too many requests (`Retry-After` header set)   |
  | 502    | `upstream_error`      | CalDAV server error / unreachable              |
  | 500    | `internal`            | Unexpected server error                        |

## Session & Auth

### `GET /api/v1/session`

Always `200`. Creates an anonymous session (and cookie) if none exists so the
login request can carry a CSRF token.

```json
{ "authenticated": true, "username": "tim", "serverUrl": "https://dav.example.com", "csrfToken": "...", "version": "1.2.0" }
```

When not logged in: `{ "authenticated": false, "csrfToken": "...", "version": "1.2.0" }`.

`version` is the version of the running binary, as printed by `lucid --version`
(`dev` for builds without version information, `nix-` and the commit for Nix
builds). The SPA shows it on the login page and in the settings.

### `POST /api/v1/auth/login`

Body: `{ "serverUrl": "https://cloud.example.com", "username": "tim", "password": "..." }`

`serverUrl` may be a bare domain (`example.com`); the backend then tries
`https://`, `/.well-known/caldav`, and DNS SRV (`_caldavs._tcp`).
The session ID is rotated. Response `200`: same shape as `GET /session`
(with the new `csrfToken`). Errors: `invalid_input`, `invalid_credentials`,
`discovery_failed`, `forbidden_target`, `upstream_error`, `rate_limited`
(login has a stricter rate limit).

### `POST /api/v1/auth/logout`

`204`. Destroys the session and clears the cookie.

### Forced logout

If the CalDAV server rejects the stored credentials during a request, that is
answers it with `401` or a read with `403` (for example after a password
change, or for an account whose rights were taken away), that request answers
`401 unauthenticated` and the session ends. It is not simply destroyed: it is
replaced by a new *anonymous* session, and the response sets its
`lucid_session` cookie (new session ID and CSRF token; `GET /api/v1/session`
returns the token). The new session holds none of the credentials, but keeps
the pseudonymised part of the diagnostics buffer, so the problem report can
still be downloaded from the login screen and shows what led to the logout.
Object IDs of problems are not kept (`objectId` is gone), since they identify
real paths, and the content routes answer `401` for an anonymous session.

When several requests of one session fail like this at the same time, only one
response sets the new cookie, and the others set no cookie at all: a cookie
cleared by one of them would overwrite the new one. Only if no new session can
be created is the old one destroyed and the cookie cleared.

## Calendars

### `GET /api/v1/calendars`

```json
{ "calendars": [ { "id": "...", "stableId": "LnPSpWilT2g0Vp-af-NYtX", "name": "Personal",
                   "description": "", "color": "#3b82f6",
                   "readOnly": false, "supportsEvents": true, "supportsTodos": false } ] }
```

`stableId` (22 URL-safe characters) is the same across restarts, for the same
account and calendar: the key for settings the frontend persists per calendar.
It never appears in a URL; requests take the `id`. Calendars of the same name
are ordered by it.

`supportsEvents`/`supportsTodos` come from the calendar's
`supported-calendar-component-set`; without it, both are `true`. Some servers
create calendars that hold only events or only todos.

## Events

### `GET /api/v1/calendars/{calendarId}/events?start=<RFC3339>&end=<RFC3339>`

Returns all occurrences overlapping `[start, end)`; recurring series are
expanded server-side. The range may span at most 366 days.

```json
{ "events": [ {
  "id": "...", "key": "...@2025-01-06T09:00:00Z", "calendarId": "...", "uid": "...",
  "etag": "\"abc\"", "title": "Standup", "description": "", "location": "",
  "color": "#00ced1",
  "start": "2025-01-06T09:00:00Z", "end": "2025-01-06T09:15:00Z", "allDay": false,
  "timezone": "Europe/Berlin", "endTimezone": "Europe/Berlin",
  "rrule": "FREQ=WEEKLY;BYDAY=MO", "recurring": true,
  "recurrenceId": "2025-01-06T09:00:00Z", "modified": false } ] }
```

Use `key` as the React key / occurrence identity; `id` identifies the
resource for updates/deletes. `modified` is `true` for an occurrence of a
series whose override visibly changed it (start, duration, all-day, title,
location, description or color); it is omitted (`false`) otherwise.
`override` is `true` for every occurrence an override describes, whatever it
changes, so also where `modified` is `false` (an attendee's reply, an alarm
of its own), and also where the rule no longer has its `recurrenceId`; it is
omitted (`false`) otherwise. Such an occurrence keeps its place when the
series' rule changes (see "Changed rule" under `PUT` below).

`color` is an optional per-event color from an RFC 7986 `VEVENT` `COLOR`
property, always as lower-case `#rrggbb`. After trimming spaces, the property
is read as one of the 148 color names (the 147 CSS3 names and
`rebeccapurple`), in any case, or as `#` and exactly six hex digits, in any
case: `DarkTurquoise` is sent as `"#00ced1"`. Anything else counts as absent
(`#rgb`, `#rrggbbaa`, hex without `#`, `rgb()`, `hsl()`, `transparent`, an
empty value). Without a color, `color` is omitted and clients fall back to the
calendar's `color`. An override without a readable `COLOR` has its series'
color, and one with another color than its series is `modified`. The stored
value stays as written, with one exception: where `PUT …/following/…` makes
the new series a single event and lays the override at `recurrenceId` over
it, an override's `COLOR` that Lucid cannot read gives way to the series' if
Lucid can read that one, as the event was shown in the series' color. Where
the series has none Lucid can read either, the override's stays as written.

`timezone` is the IANA zone of a timed event's `DTSTART`, as its `TZID`
names it: for a series, the zone it recurs in, whose wall clock its moves
count in (see `PUT` below). It is omitted for a date-time in UTC (`Z`) or
floating and a `TZID` the backend can't resolve, which it reads in UTC.
Every event of a series reports the series' zone, also an exception another
client wrote in another zone.

Windows zone names are read as their IANA zone through CLDR 48 territory
`001`, for example `W. Europe Standard Time` as `Europe/Berlin`, in
`DTSTART`, `DTEND`, `DUE`, `EXDATE`, `RDATE` and `RECURRENCE-ID`. The mapping
wins over a `VTIMEZONE` the object carries for that name. A save that sends
the reported zone back keeps the Windows `TZID` and its `VTIMEZONE`.
Outlook's display-name TZIDs, such as `(UTC+01:00) Amsterdam, Berlin, …`,
and any other name the backend can't resolve still read as UTC; their
`VTIMEZONE` is not used. A Windows name is reported by the IANA ID CLDR
gives for it, which for some is an older spelling (`Asia/Calcutta`,
`Europe/Kiev`).

`endTimezone` is the IANA zone of `DTEND`, as its `TZID` names it, else, for
an event with a `DURATION` or no end, that of `DTSTART`. It is omitted for an
end that is a date, a date-time in UTC (`Z`) or floating, or has a `TZID` the
backend can't resolve, whatever zone `DTSTART` is in. Every event of a series
reports the series' zone for its end, also an exception another client gave
an end in another zone (FR-17, FR-18).

`first` is `true` on the occurrence that is the first one of its series
that the server shows, whatever range was asked for: a range that starts
after it has no event with `first`. The series' first one is the earliest
`recurrenceId` among the rule's instances (`DTSTART` included), the `RDATE`s
and the overrides, none of them an `EXDATE` or a cancelled override. A rule
the server cannot read counts as `DTSTART` only. `hasAttendees` is `true` on
every event of a resource where the series or any override has an `ORGANIZER`
or an `ATTENDEE`; it is the same test the server splits a series by, so a
client that offers "this and following events" only without it never offers
what the server refuses. Both are omitted (`false`) otherwise.

`undoToken` is a response-only field, never part of `EventInput` and never
seen in the list: it appears on the response of the changes below that can be
undone (`POST /api/v1/events/{eventId}/undo`, below). The change of a series
whose resource is larger than 1 MiB, such as one with years of overrides, or
that has an `ORGANIZER` or an `ATTENDEE` on any of its events, succeeds without
it.

### `POST /api/v1/calendars/{calendarId}/events`

Body (`EventInput`):

```json
{ "title": "Lunch", "description": "", "location": "", "start": "...", "end": "...",
  "allDay": false, "timezone": "Europe/Berlin", "endTimezone": "Europe/Berlin", "rrule": "" }
```

`201` with the created `Event` (not expanded; for recurring events the
first occurrence). `timezone` is the IANA zone of a timed event's `DTSTART`,
for a series the zone it recurs in, written as `TZID` with a `VTIMEZONE`;
absent, `""` or `"UTC"` writes it in UTC (`Z`) without either, and
`"Etc/UTC"`, UTC picked as a zone, as `TZID=Etc/UTC` with its `VTIMEZONE`,
which the event then reports as `"UTC"`. `endTimezone` is the IANA zone of
`DTEND`, sent like `timezone`; absent, `DTEND` takes `timezone` (FR-18).
A zone sent is the zone a date is in, and so no change of it, where it
names the zone the date's `TZID` resolves to, however that is spelled
(`Europe/Berlin` for `/mozilla.org/20050126_1/Europe/Berlin`): `"UTC"` is UTC
in any form, also a `TZID` that resolves to it, `""` only UTC without a
`TZID`, and `"Etc/UTC"` only a `TZID` that resolves to UTC. A floating time
and a date are in no zone a write names. So the zones an event or a todo
reports, sent back, change nothing, and its dates keep their form as written
(FR-18).
`422 unsupported_component` if the calendar does not accept events
(`supportsEvents: false`).

### `PUT /api/v1/events/{eventId}` (header `If-Match`)

Body: `EventInput`. For an occurrence of a recurring series additionally send
`"instanceStart": <recurrenceId of the edited occurrence>`: the change is
applied to the **whole series** ("All events"). `200` with the updated
`Event` (new `etag`), and an `undoToken` if the change can be undone: the
series was recurring before the change (a save that removes its rule
included), the CalDAV server tells its new `etag`, and the series has no
attendees. A single event gets none.

For a single event, and for a series saved without its rule, which becomes
one, `timezone` and `endTimezone` name the zones of `DTSTART` and `DTEND` as
for `POST`, but each one absent, or sent as the zone its date is in (see
`POST`), keeps the form its date is written in (a `TZID`, also one the
server can't resolve, as it is; UTC; or floating), at the new time; an
absent `endTimezone` follows a `timezone` that is sent. A single event made
recurring keeps its zones the same way, and the series
recurs in its `DTSTART`'s. A `VTIMEZONE` no `TZID` refers to any more goes
(FR-18).

- **Distance:** measured from the occurrence's *shown* start (an exception's
  own start, if the edited occurrence is one), not from `instanceStart`
  itself, to `start`: the series moves by the same change of date and the same
  change of clock time, both in the series' own time zone (into another zone,
  from the shown start's in the old zone to `start`'s in the new one, see
  "Time zone"), so it keeps its clock time across a daylight-saving change.
  The change of date is counted in calendar days, or for a `MONTHLY` or
  `YEARLY` rule without `BY` parts in calendar months and then days of the
  month, from `instanceStart` to that date moved by the days the occurrence
  moved, so its events keep their day of the month. A save that turns the
  series all-day or timed moves its start by the change of date only, a timed
  event's date read in the series' zone and an all-day date as sent; a series
  made timed starts at the clock time of `start` in `timezone`.
- **Changed rule:** read at the occurrence, at `instanceStart` moved as far
  as the occurrence moves: what it leaves to its start (the weekday of
  `FREQ=WEEKLY`, the day of `FREQ=MONTHLY`, the month and day of
  `FREQ=YEARLY`, the clock time) and the periods its `INTERVAL` counts. The
  series' first event goes to the rule's first event from where the series
  started, moved as above, so the occurrence stays one of its rule's events
  where the rule falls on it (a `COUNT`, counted from the series' first
  event, or an `UNTIL` can still end the series before it); the rule is
  written as sent. A weekly series from Tuesday 2026-10-06 sent
  `FREQ=MONTHLY` from its occurrence of 11-10 starts on 10-10. Sent
  `FREQ=WEEKLY;BYDAY=FR` from there, a rule that doesn't fall on the
  occurrence, it starts on 10-09: the occurrence goes, and the response's
  event is the series' next one, 11-13. An override at the occurrence stays
  where it is, as every override does. The first event stays where the
  series moved where it was no event of the old rule (a start set off the
  rule, or a series of dates without one), and the rule is then written with
  what it leaves to its start spelled out as the occurrence gives it, where
  the first event gives it otherwise: such a series from Tuesday 10-06 on
  Fridays sent `FREQ=MONTHLY` from 11-13 gets `FREQ=MONTHLY;BYMONTHDAY=13`.
  Where the rule's `INTERVAL` would count from another period than the
  occurrence's, its first event goes onto the rule as above, and the old one
  stays as an `RDATE`. A changed rule keeps the series in its own zone,
  where it is read and written; only a `timezone` that names another zone
  (see `POST`) moves the series, as under "Time zone", and the rule is then
  read at the occurrence in the new zone.
- **Edited exception:** with the rule and `allDay` unchanged, and with a
  `timezone` that moves the series, the edited exception, if there is one,
  takes `start` and `end`. Any other save that changes the rule or `allDay`
  leaves it at its own start and end (only its `RECURRENCE-ID` shifts along
  with the series).
- **Fields:** only fields changed against the shown occurrence are written
  into the series and into the edited exception, also where the rule or
  `allDay` changes, so an exception's own title does not replace the
  series'; other exceptions keep their own times and fields, only their
  `RECURRENCE-ID` shifts along with the series.
- `UNTIL`, `EXDATE` and `RDATE` shift along with the series in the same
  way (a date-only value by the change of date only).
- The weekdays of a weekly rule with plain `BYDAY` weekdays (no ordinal, no
  other `BY` part) rotate with the shift.
- `400 series_move_unsupported`, and nothing is written, where the series
  can't follow the move ("Only this event" can still move the occurrence
  there; see [RECURRING-EVENTS.md](RECURRING-EVENTS.md#limits)):
  - with the rule and `allDay` unchanged, a rule with fixed days would
    have to move to another day. The frontend does not offer this; the
    check is the server-side safeguard.
  - a `MONTHLY` or `YEARLY` rule without `BY` parts, edited from an
    occurrence on another day of the month than the series' first event
    (an `RDATE`, or an exception left there), would change the date; a
    change of the clock time alone is allowed.
  - for such a rule, the change in months and days would put the series'
    first event or a reference (`EXDATE`, `RDATE`, `RECURRENCE-ID`, and,
    with the rule and `allDay` unchanged, `UNTIL` and the rule's events)
    on a day its month lacks: the 29th to 31st, or February 29 in a
    common year. A monthly series from the 15th can't move to the 31st,
    since February has none. A value on another day of the month than
    the series' first event, such as an `UNTIL` at the end of a month or
    year, or an `RDATE` on the 31st, that a move within the month carries
    past its month's end moves on by calendar days instead, as the events
    do: a series on the 15th with `UNTIL=20261231T225959Z` moved to the
    16th gets `UNTIL=20270101T225959Z`. With a change of month, it is
    refused too.
- **Time zone:** a series has one zone for all its events (single events:
  see above). Without `timezone`, or with the zone the series' `DTSTART` is
  in, however its `TZID` is spelled (see `POST`), it stays in its zone and
  form (a `TZID`, also one the server can't resolve; UTC; or floating), also
  when the rule, `allDay` or the dates change. A `timezone` that names
  another zone (another `TZID`'s, UTC against a `TZID` that doesn't resolve
  to UTC, `"Etc/UTC"` against UTC without one, or any against a floating
  time) moves the series into that zone by its wall clock:
  `DTSTART`, every `EXDATE`, `RDATE` and `RECURRENCE-ID`, and `UNTIL`, each
  read on its wall clock in the old zone, move as the occurrence moved, from
  its shown start in the old zone to `start` in the new one, and the
  references take the new `TZID`, or UTC (a date-only value moves by the
  change of date, a `PERIOD` stays as it is), and a local `UNTIL` is
  written in UTC. A New York series at 18:00
  saved from an occurrence entered at 18:00 Berlin time is at 18:00 Berlin
  time on every date, also where the two zones are another number of hours
  apart. The edited occurrence, also an exception, goes to `start` and
  `end`; other exceptions keep their own start and end, in their own zone.
  `endTimezone` names `DTEND`'s zone; absent, `DTEND` follows a `timezone`
  that is sent, else keeps its own form, and in another zone it keeps its
  exact distance from `DTSTART`. A series made timed takes `timezone`, else
  UTC; an all-day series, or one made all-day, takes none: its `DTSTART` and
  `DTEND` stay dates, whatever zones are sent. A `VTIMEZONE` no
  `TZID` refers to any more goes (FR-17, FR-18).
- `400 invalid_input`, and nothing is written, where a timed recurring event
  saved without `instanceStart`, and with a rule, has a `timezone` that
  names another zone than its `DTSTART`'s (see "Time zone"): a series
  changes its zone through `instanceStart`, from whose occurrence its
  `EXDATE`, `RDATE` and `RECURRENCE-ID` move along; without it, they would
  stay in the old zone next to `DTSTART` in the new one.
- `409 conflict`, and nothing is written, where `instanceStart` is no longer
  an occurrence of the series: neither an event of its rule nor one with an
  override, as in a view not reloaded since the series changed, such as
  since it ended or was split before it (`…/following/…` below). Saved, the
  view's rule would replace the series' new end, bringing the deleted events
  back or listing the new series' events twice. The client reloads the
  series, as after an ETag mismatch.

### `DELETE /api/v1/events/{eventId}` (header `If-Match`)

`204`. Deletes the resource (for recurring events: the whole series).

### `PUT /api/v1/events/{eventId}/occurrences/{recurrenceId}` (header `If-Match`)

Changes only one occurrence of a recurring series ("Only this event"),
writing or editing an override that lives in the same resource. `recurrenceId`
is the occurrence's `recurrenceId`: RFC 3339, UTC, whole seconds, URL-encoded.

Body (`OccurrenceInput`): like `EventInput`, but without `rrule` (the rule
belongs to the series, not the occurrence) and without `instanceStart`:

```json
{ "title": "Lunch", "description": "", "location": "", "start": "...", "end": "...",
  "allDay": false, "timezone": "Europe/Berlin", "endTimezone": "Europe/Berlin" }
```

`timezone` and `endTimezone` are validated as in `EventInput`, but not
written: a series has one zone for all its events, so the override's
`RECURRENCE-ID` and `DTSTART` are written in the form of the series'
`DTSTART`, and its `DTEND` in that of the series' `DTEND`. A zone changes
for all events (`PUT /api/v1/events/{eventId}`) or for this and the
following ones (`…/following/…`) (FR-17, FR-18).

`200` with the changed `Event` (new `etag`), and an `undoToken` if the CalDAV
server tells the new `etag` and the series has no attendees. Its `modified` is
`true` when the override visibly changes the occurrence (as defined for the
event list above), and omitted when the saved values are the ones the series
gives there anyway. The override is written as a full copy of the series, not
a diff, so other CalDAV clients still show a title and the other properties.

Errors:
- `400 invalid_input`: `recurrenceId` is not a valid RFC 3339 timestamp with
  whole seconds, the fields are invalid, or `allDay` does not match the series.
- `404 not_found`: the event does not exist, is not a recurring series, or
  `recurrenceId` is not an occurrence of it.
- `409 conflict`/`428 precondition_required`: as for `PUT /events/{id}` above.

### `DELETE /api/v1/events/{eventId}/occurrences/{recurrenceId}` (header `If-Match`)

Excludes only this occurrence ("Only this event"): writes an `EXDATE` and, in
the same write, removes an existing override at the same instant. If no
occurrence of the series is left afterwards, the resource itself is deleted;
a series whose rule the backend cannot read (such as one with the RFC 7529
parts `RSCALE` or `SKIP`) is always kept.

While the series is kept and the CalDAV server tells its new `etag`: `200`
with the new `etag` in the body and in an `ETag` header, to send with the
series' next write, and, if the change can be undone (the series has no
attendees, see `undoToken` above), an `undoToken`:

```json
{ "etag": "\"def\"", "undoToken": "..." }
```

Once the resource is deleted: `204` without a body, an `ETag` header or an
`undoToken`; there is nothing to restore it from. A kept series whose new
`etag` the server does not tell answers `204` as well. Errors: as for the
`PUT` above.

### `PUT /api/v1/events/{eventId}/following/{recurrenceId}` (header `If-Match`)

Changes this occurrence and the following ones as a series of their own
("This and following events"). The series ends before `recurrenceId`, as the
`DELETE` below ends it, and a new series, a resource with a UID of its own,
goes on from it: a copy of the series with `DTSTART` at `recurrenceId` (for
an `RDATE`, which it keeps, at the rule's next event if there is one; for a
changed rule, at that rule's first event from `recurrenceId` on), the
rule's `COUNT` lowered by the events before it (an `UNTIL` stays), and the
`EXDATE` and `RDATE` values and the overrides from `recurrenceId` on, by the
`RECURRENCE-ID` of an override, never by its own date. Neither refers to the
other; [RECURRING-EVENTS.md](RECURRING-EVENTS.md#this-and-following-events)
has the details. `recurrenceId` is the occurrence's `recurrenceId`: RFC 3339,
UTC, whole seconds, URL-encoded.

Body: `EventInput`; `instanceStart` is ignored, `recurrenceId` is the edited
occurrence. The change applies to the new series as
`PUT /api/v1/events/{eventId}` with `instanceStart` applies it to all events
(distance, edited exception, fields, time zone, see there): a `timezone` that
names another zone than the series' moves the new series into it, while the
series before it stays in its own. `rrule` is the new series' rule: sent as
the series has it (`rrule` of the event in the list), the new series keeps
the rule it inherits, with its lowered `COUNT`, so a move does not count as a
new rule; `""` makes the new series a single event at `start`; any other rule
is the new series' own.

At the series' first event (`first` in the event list above) there is nothing
before it, so this is "all events": it is `PUT /api/v1/events/{eventId}` with
`instanceStart` set to `recurrenceId`, and no new series is created.

Response `200`:

```json
{ "event": { "id": "...", "etag": "\"abc\"", "first": true, "...": "..." },
  "etag": "\"def\"", "undoToken": "..." }
```

- `event`: the edited occurrence in the new series, as the event list shows
  it, with the new series' `id` and `etag`. At the series' first event it is
  the occurrence in the series itself (`event.id` is `eventId`).
- `etag`: the series' new ETag, to send with its next write, `""` when the
  CalDAV server tells none. At the first event it is `event.etag`.
- `undoToken`: as for `PUT /events/{id}` above. The undo writes the series
  back as it was and deletes the new series; once the new series has
  changed, it is refused and writes nothing (see the undo below). There is
  none unless the CalDAV server tells the new `etag` of both series: without
  the series', an undo could not tell its own change from another client's,
  and without the new series', it could not delete the new series, which
  would then stand next to the restored series with every event from
  `recurrenceId` on twice.

The new series is written first, with `If-None-Match: *`, and then the
series, with `If-Match`. If the new series' write fails, the series is not
written. Where the server did not refuse that write (a timeout, a `5xx` of a
proxy), it may have stored the new series all the same: the backend reads
its ETag and deletes it with `If-Match` if it is there. One whose ETag
cannot be read, or is weak, stays (logged), and so does one the server
stores only after that check. If the series' write fails, the new series is
deleted again where that write is known not to have landed: the server
refused it, or the series still has its ETag. A new series whose `etag` the
server did not tell is read again, as after a failed write, and deleted with
the `etag` read; one whose ETag cannot be read, or is weak, stays (logged).
Where its ETag changed, the split counts as saved: `200` with `etag` `""`
and no `undoToken`. Where the ETag cannot be read, the new series stays and
the error is answered.

Errors, with nothing written:
- `400 invalid_input`: `recurrenceId` is not a valid RFC 3339 timestamp with
  whole seconds, or the fields or the `rrule` are invalid. Unlike
  `PUT …/occurrences/…`, the body may change `allDay`, as for
  `PUT /events/{id}`.
- `400 series_split_unsupported`: as for the `DELETE` below, and where the new
  series would be a single event (`recurrenceId` is the last `RDATE`, with no
  event of the rule after it) while the series shows an override off the rule
  after `recurrenceId`, which a single event can't show. A save that removes
  the rule (`rrule` `""` on a series that has one) isn't refused for it: it
  makes the new series the single event entered anyway, and the override
  goes, as do the other events after `recurrenceId`.
- `400 series_move_unsupported`: the new series can't follow the move, as for
  `PUT /events/{id}` above.
- `404 not_found`, `409 conflict`, `428 precondition_required`: as for the
  `DELETE` below.

### `DELETE /api/v1/events/{eventId}/following/{recurrenceId}` (header `If-Match`)

Ends the series before this occurrence ("This and following events"): the
rule gets an `UNTIL` just before `recurrenceId` (the day before for a date,
one second before it otherwise; a `COUNT` of the events before it for a time
zone the backend cannot resolve), and the `EXDATE` and `RDATE`
values and the overrides from `recurrenceId` on are removed, by the
`RECURRENCE-ID` of an override, never by its own date. Earlier events stay as
they are. `recurrenceId` is the occurrence's `recurrenceId`: RFC 3339, UTC,
whole seconds, URL-encoded.

At the series' first event (`first` in the event list above) there is nothing
before it, so this is "all events": the resource is deleted, as by
`DELETE /api/v1/events/{eventId}`. At any later event, the events before it
stay, and so does the resource.

The answer is that of the `DELETE` above for one occurrence: `200` with
`{ "etag": "...", "undoToken": "..." }` and an `ETag` header while the series
is kept and the CalDAV server tells its new `etag`, to send with the series'
next write (`undoToken` as for that `DELETE`), and `204` without a body, an
`ETag` header or an `undoToken` once the resource is deleted or when the new
`etag` is unknown.

Errors:
- `400 invalid_input`: `recurrenceId` is not a valid RFC 3339 timestamp with
  whole seconds.
- `400 series_split_unsupported`, and nothing is written or deleted, where the
  series cannot be split. The first four hold at its first event too, which
  is not deleted then:
  - some event of the resource has an `ORGANIZER` or an `ATTENDEE`
    (`hasAttendees`), as a server that schedules implicitly would tell them;
  - the series has an `EXRULE`, which a new series would count from its own
    start;
  - the series has more than one `RRULE`: the backend reads and ends only the
    first;
  - its rule can't be read by the backend (such as one with the RFC 7529
    parts `RSCALE` or `SKIP`);
  - its rule does not reach `recurrenceId` within the backend's iteration cap;
  - `recurrenceId` is at or before `DTSTART` without being the first event,
    which only an `RDATE` or an override before `DTSTART` leaves possible.
- `404 not_found`: the event does not exist, is not a recurring series, or
  `recurrenceId` is not an event the list shows: no occurrence of the series,
  an `EXDATE`, or an override with `STATUS:CANCELLED`.
- `409 conflict`/`428 precondition_required`: as for `PUT /events/{id}` above.

### `POST /api/v1/events/{eventId}/undo` → `200` `{etag, copyKept}`

Body: `{ "token": "..." }`, strictly decoded; no `If-Match` (the token itself,
single-use and short-lived, is the concurrency control).

Undoes the change that returned `undoToken`, which is one of the changes
above, by writing the series' resource back exactly as that change had read
it. Response `200`:

```json
{ "etag": "\"ghi\"" }
```

`etag` is the resource's new ETag, for the client's next write of the series.
The undo of "this and following events" (`PUT …/following/…`) also deletes
the new series, with `If-Match` of the ETag the split gave it. It reads the
new series' ETag first: if the new series changed since, in Lucid or in
another app, or its ETag is unknown or weak, the undo answers `409 conflict`
and writes nothing, as the restored series would list every event from
`recurrenceId` on a second time next to it; if it was deleted since, the
series is restored and there is nothing to delete. Only a change of the new
series between that read and its delete leaves it next to the restored
series, and the answer has `copyKept: true`. No other change of an event
creates a resource, so it is omitted there.

If the write that restores the series fails without the server's refusal (a
`5xx`, no answer), the undo reads the series back. Only if it is the restored
one does the restore count as applied: its `LAST-MODIFIED`, `DTSTAMP` and
`SEQUENCE` are those of the snapshot, in every component. The undo then
answers `200` without `etag`, and a split's new series is deleted as above.
In any other case (the series is still as the change left it, another client
wrote it since, or it cannot be read) the answer is `502`, nothing is removed,
and the token is kept. A refusal (`4xx`) is answered as above.

| Status | code             | Meaning                                                                      |
|--------|------------------|-------------------------------------------------------------------------------|
| 400    | `invalid_input`  | Malformed body or token                                                     |
| 401    | `unauthenticated`| No/expired session, as elsewhere                                            |
| 403    | `csrf_invalid`   | Missing/wrong CSRF token                                                    |
| 403    | `read_only`      | Calendar is read-only                                                       |
| 404    | `not_found`      | Token unknown, expired, already used, or belongs to another event or to a todo ("nothing to undo") |
| 409    | `conflict`       | The series changed or was deleted since (`If-Match` would have failed), or, for a split, the new series changed since or its ETag is unknown or weak; nothing is written, and the token is used up |
| 429    | `rate_limited`   | Too many requests                                                           |
| 502    | `upstream_error` | CalDAV server error/unreachable, also when the new series of a split cannot be read; the snapshot is kept so the client can retry |

## Todos

### `GET /api/v1/calendars/{calendarId}/todos`

```json
{ "todos": [ { "id": "...", "calendarId": "...", "uid": "...", "etag": "...",
  "title": "Water plants", "description": "", "checklist": [],
  "color": "#008080",
  "start": null, "startAllDay": false,
  "due": "2025-01-07T00:00:00Z", "dueAllDay": true, "priority": 1,
  "status": "NEEDS-ACTION", "completed": null,
  "rrule": "FREQ=WEEKLY", "recurring": true, "fixedDays": false, "ruleUnsupported": false,
  "next": { "start": null, "startAllDay": false, "due": "2025-01-14T00:00:00Z", "dueAllDay": true },
  "recurrenceId": "2025-01-07T00:00:00Z" } ] }
```

`priority`: `0` = none, `1` = highest … `9` = lowest (RFC 5545). `status`:
`NEEDS-ACTION | IN-PROCESS | COMPLETED | CANCELLED`.

`color` is an optional per-todo color from an RFC 7986 `VTODO` `COLOR`
property, always as lower-case `#rrggbb`. After trimming spaces, the property
is read as one of the 148 color names (the 147 CSS3 names and
`rebeccapurple`), in any case, or as `#` and exactly six hex digits, in any
case: `Teal` is sent as `"#008080"`. Anything else counts as absent (`#rgb`,
`#rrggbbaa`, hex without `#`, `rgb()`, `hsl()`, `transparent`, an empty
value). Without a color, `color` is omitted and clients fall back to the
calendar's `color`. A recurring todo reports its series' color, whatever
color an override gave its current repeat. That repeat's own color is in
`GET .../todos/occurrences` below, and a `completedCopy` or `detachedCopy`
made of it, or the task a removed rule leaves of it, has it too. The stored
value stays as written, with one exception: where a repeat becomes a task of
its own, an override's `COLOR` that Lucid cannot read gives way to the
series' if Lucid can read that one, as the repeat was shown in the series'
color. Where the series has none Lucid can read either, the override's stays
as written.

`undoToken` and `copyKept` are response-only fields, never part of `TodoInput`
and never seen here: `undoToken` appears on the responses of the writes below
(`PUT /todos/{todoId}`, detaching or skipping a repeat, and changing or ending
a series from a repeat on) when the change can be undone, and `copyKept` on
the undo endpoint's response when the completed copy it had created could not
be removed.

`start` is the todo's `DTSTART`. A todo with `DTSTART` and `DURATION` but no
`DUE` reports `start + duration` as `due`. When both `start` and `due` are
set, they must both be dates or both have a time, and `start` must not be
after `due`; otherwise `400 invalid_input`. An update that keeps the stored
`start` and `due` skips this check, so todos from other clients can still be
completed. Writing a todo stores `due` as
`DUE` and drops `DURATION`; a `start` or `due` equal to the stored value keeps
the original property, including its `TZID`, unless the write names another
zone for it (see `PUT` below). A write that changes a todo drops the
`VTIMEZONE`s no `TZID` refers to any more, such as that of a repeat's
override a completion rolls past (FR-18).

`timezone` is the IANA zone of the todo's anchor, its `DTSTART`, else its
`DUE`, as its `TZID` names it, like an event's `timezone` for its start: the
zone a series recurs in, whose wall clock its moves count in (see `PUT`
below). It is omitted for a date, a date-time in UTC (`Z`) or floating, and
a `TZID` the backend can't resolve. A series reports its own zone, whatever
zone another client gave its current occurrence.

`dueTimezone` is the IANA zone of `DUE`, as its `TZID` names it, else, for a
`due` that is `start + duration`, that of `DTSTART`. It is omitted for a due
that is a date, a date-time in UTC (`Z`) or floating, or has a `TZID` the
backend can't resolve, whatever zone `DTSTART` is in. A series reports the
zone of its own `DUE`, whatever zone another client gave its current
occurrence (FR-17, FR-18).

`rrule`, `recurring`, `fixedDays`, `ruleUnsupported`, `next` and
`recurrenceId` describe a recurring series (VTODO with `RRULE` or `RDATE`,
FR-17):

- `rrule` is the stored `RRULE` (RFC 5545), empty for a non-recurring todo.
- `recurring` is `true` for any such series, evaluable or not.
- `fixedDays` is `true` when the series recurs on fixed calendar days rather
  than at a fixed interval from its anchor: an `RRULE` part other than
  `FREQ`/`INTERVAL`/`COUNT`/`UNTIL`/`WKST`, or any `RDATE`.
- `ruleUnsupported` is `true` for a series Lucid cannot evaluate: an
  unparsable `RRULE`, one that cannot be evaluated within 100,000 iterations,
  neither `start` nor `due` at all, or any `RDATE`. Such a series is reported
  once, with its stored dates, and does **not** appear in
  `GET .../todos/occurrences`.
- `next` is the earliest open occurrence after the current one (`{ "start",
  "startAllDay", "due", "dueAllDay" }`), or `null` if this is the last (or the
  series is not recurring, or `ruleUnsupported`). Its value types are its own:
  an override can change `start`/`due` between a date and a time independently
  of the current occurrence's or the master's.
- `recurrenceId` is the `RECURRENCE-ID` of the current occurrence of an open
  series (RFC 3339, UTC), the `recurrenceId` it has in
  `GET .../todos/occurrences`: the writes to one repeat below name it so.
  It is the occurrence's original start, not the dates an override moved it
  to, and is omitted for a todo that does not recur, a completed or
  cancelled series, a `ruleUnsupported` one, and one without an open
  occurrence left.

For an open recurring todo, `start` and `due` are not the series' stored
`DTSTART`/`DUE`: they are those of its **current occurrence**, the oldest one
that is still open (`NEEDS-ACTION`/`IN-PROCESS`). Completing or moving the
todo (see `PUT` below) changes which occurrence that is. A `PUT` with
`instanceStart` carries a later repeat's dates instead (below).

`hasAttendees`, `detachedFrom` and `detachedCopy` are omitted (`false`, empty,
absent) unless they apply:

- `hasAttendees` is `true` when any `VTODO` of the todo's resource, the series
  or an override, has an `ORGANIZER` or an `ATTENDEE`; a server that schedules
  implicitly may then have told others of a change. A change of such a resource
  succeeds without an `undoToken` (see `PUT` below), as an event's does.
- `detachedFrom` is the `UID` of the series the todo was detached from, as the
  property `X-LUCID-DETACHED-FROM` stores it. Every write keeps it but one
  that sets or changes the todo's `rrule`, which drops it, as the todo is then
  a series of its own.
- `detachedCopy` is the todo a detach just made of a series' current repeat (a
  `Todo`, with `detachedFrom`), returned only by
  `PUT /todos/{todoId}/occurrences/{recurrenceId}` (below), like
  `completedCopy` by the `PUT` that completes a repeat; never in a list.

### `GET /api/v1/calendars/{calendarId}/todos/occurrences?start=<RFC3339>&end=<RFC3339>`

Returns the occurrences of open, evaluable recurring todos (`recurring: true`,
`ruleUnsupported: false`, not `COMPLETED`/`CANCELLED`) overlapping `[start,
end)`. Same range limit as events: at most 366 days.

```json
{ "occurrences": [ {
  "key": "...@2025-01-14T00:00:00Z", "todoId": "...", "calendarId": "...",
  "recurrenceId": "2025-01-14T00:00:00Z", "title": "Water plants",
  "color": "#008080",
  "start": null, "startAllDay": false,
  "due": "2025-01-14T00:00:00Z", "dueAllDay": true, "state": "upcoming" } ] }
```

`color` is the occurrence's color, as for a todo's `color` above, and follows
`title`: an override's own `COLOR`, else the series' (the `color` of its
todo), and omitted where neither has a readable one, so clients fall back to
the calendar's `color`. An override with a `COLOR` it cannot read has its
series' color.

A repeat of a series with a start whose override, another client's, has a
`DUE` but no `DTSTART` of its own starts at its `recurrenceId`, or at its
`due` where that lies before it, so that `start` never comes after `due`;
so does the todo's own `start` for its current occurrence.

`state` is `current` (the occurrence the todo's own `start`/`due` describe,
and that `PUT` acts on), `upcoming`, or `done` (completed out of order by
another CalDAV client, kept in the list as history). Use `key` as the React
key / occurrence identity; `todoId` identifies the underlying resource, like
a todo's `id`.

`offRule` is `true` for an occurrence whose `recurrenceId` lies after the
series' start on none of its rule's occurrences: an override another client
left there, such as a move of an interval series to an earlier day leaves
behind, or one past the rule's end. No series can go on from it, so
`PUT`/`DELETE /todos/{todoId}/following/{recurrenceId}` refuse it
(`series_split_unsupported`). It is omitted otherwise.

### `POST /api/v1/calendars/{calendarId}/todos`

Body (`TodoInput`): `{ "title", "description", "checklist", "start", "startAllDay", "due", "dueAllDay", "priority", "status", "rrule", "timezone", "dueTimezone", "instanceStart" }` → `201` `Todo`.
Only `PUT /todos/{todoId}` reads `instanceStart` (below); `POST` ignores it.
`422 unsupported_component` if the calendar does not accept todos
(`supportsTodos: false`). `timezone` is the IANA zone of a timed `DTSTART`,
or of `DUE` for a todo without `start`, for a series the zone it recurs in,
written as `TZID` with a `VTIMEZONE`; absent, `""` or `"UTC"` writes it in
UTC (`Z`) without either, and `"Etc/UTC"`, UTC picked as a zone, as
`TZID=Etc/UTC` with its `VTIMEZONE`, which the todo then reports as
`"UTC"`. `dueTimezone` is the IANA zone of `DUE`, sent like `timezone`;
absent, `DUE` takes `timezone`. A date (`startAllDay`, `dueAllDay`) takes no
zone. Whether a zone sent is the one a date is in is judged as for events
(see `POST /events`) (FR-18).

### `PUT /api/v1/todos/{todoId}` (header `If-Match`) → `200` `Todo`

The body replaces the todo's fields, with one exception for `start`: a body
without `start` keeps the stored `DTSTART` (clients that predate the field),
and `null` removes it unless the todo recurs (`RRULE`), which keeps its
`DTSTART` as RFC 5545 requires.

`rrule` follows the same absent/empty/value convention as `TodoInput`:
absent keeps the stored rule, `""` removes it (the todo becomes a single,
non-recurring task at the current occurrence's dates), any other value sets
it. Setting `status` to `COMPLETED` sets `completed`; any other status clears
it.

For a single todo, and for a series saved without its rule, which becomes
one, `timezone` and `dueTimezone` name the zones of `DTSTART` and `DUE` as
for `POST` (`timezone` that of `DUE` for a todo without `start`), but each
one absent, or sent as the zone its date is in (see `POST /events`), keeps
the form its date is written in (a `TZID`, also one the server can't
resolve, as it is; UTC; or floating), at the new time; an absent
`dueTimezone` follows a `timezone` that is sent, and a date the todo has no
property for yet takes the other's form. A zone sent that names another
zone writes the date there, also at the same instant; a date stays a date,
whatever zone is sent. A single todo made recurring keeps its zones the same
way, and the series recurs in its anchor's. A `VTIMEZONE` no `TZID` refers
to any more goes (FR-18).

For a recurring todo, these edits are handled specially:

- **Changing fields** of an open series: the body carries the series'
  `title`, `description`, `checklist` and `priority` with the user's edits,
  and replaces the series' own. A field counts as changed when it differs
  from the series' as stored, the checklist also by the state of its items,
  the current occurrence's progress. A changed one goes into the current
  occurrence's override too, where another client gave it one that the change
  keeps (a change of the fields alone, or any move but one of the last open
  occurrence, below); an unchanged one leaves the occurrence's own value.
  So a title another client gave the current occurrence alone stays, unless
  the title changes.
- **Completing the current occurrence** (`status: COMPLETED` on an open
  series): the backend creates a completed copy — a clone of the occurrence
  as stored, so it can carry an override's own title and notes, under its
  own `id`/`uid`, with no rule and the occurrence's dates; alarms and
  scheduling properties (`ORGANIZER`, `ATTENDEE`) are removed — and rolls the
  master to its next open occurrence (`NEEDS-ACTION`, checklist reset, a
  `COUNT` rule converted to an equivalent `UNTIL` once so the remaining
  occurrence count survives the rewrite). The response is the **rolled
  master**, with the copy attached as `completedCopy`. On the series' last
  occurrence there is no next one: the master itself becomes `COMPLETED` and
  `completedCopy` is absent. If writing the rolled master fails, the
  already-written copy is deleted again and the error is returned (a copy
  whose `etag` the server did not tell is read again for that, and stays,
  logged, where its ETag can't be read or is weak). After a failure
  without the server's clear answer (`5xx`, none at all), the backend
  reads the master's ETag back first: unchanged, the copy goes; changed, the
  completion succeeds without `etag` and without `undoToken`; unreadable, the
  copy stays and the error is returned. An occurrence **off the rule** (an
  override whose `RECURRENCE-ID` lies on none of the rule's occurrences, such
  as a move to an earlier day leaves behind) is not one the master can roll
  onto. When it is the next occurrence, the master's dates stay: completing an
  occurrence of the rule excludes it with an `EXDATE` instead of rolling, and
  completing one off the rule drops its override. Otherwise the master rolls
  as usual, also from an occurrence off the rule.
- **`instanceStart`** (RFC 3339, optional): the `recurrenceId` of a later
  open repeat R the body was edited at, as for events. The body's dates are
  R's as entered. The series moves from its current occurrence by the
  distance R moves from where it is shown to them, on the series' wall
  clock, and takes the length entered (start to due, exact) where it differs
  from R's as shown, else keeps its own. The distance counts on the series'
  own first date (its `start`, else `due`) where R shows it and the body
  keeps it, else on the other. A date only R shows, another client's, goes
  into R's override alone and never moves the series; one the body adds
  reaches the series at the distance entered, and one it removes leaves it
  (a removed `start` puts the series' `DTSTART` onto its `DUE`, which the
  rule must follow: the distance then counts on the due, and the series'
  due moves by it, not with its start, from which a month end can part it;
  from 30 April, due on 1 May, the repeat of 30 June moved from its due of
  1 July to 1 August without its start has the series recur on the 1st
  from 1 June, not on the 31st from 31 May). A body that would leave the
  series without a date is `400 invalid_input`; `PUT …/following/…` saves
  it, as the new series has a
  start of its own. Saved between all-day and timed, a repeat in the series'
  value type changes the series', one another client shows in the other
  keeps it; the date the distance counts on then lands on the series' own
  one moved. A `start` added or removed moves the later overrides' own
  dates as the series' due (see "Moving the series"). R's override, where
  another client wrote one, takes the entered dates and the changed fields,
  its `SEQUENCE` and `LAST-MODIFIED` bumped; the current occurrence's
  override moves along with its own length and takes the changed fields.
  Whether the dates changed, and missing dates, are judged against R as
  shown. Naming the current occurrence it is the `PUT` without it. A repeat
  that is no open one any more (done, excluded, cancelled, before the
  current occurrence, unknown, or of a series that is completed, cancelled
  or does not recur) is `409 conflict`; `status` `COMPLETED` or `CANCELLED`
  with a later repeat is `400 invalid_input`. `POST` and the repeat routes
  ignore it.
- **Moving the series** (`start`/`due` different from the stored ones): the
  master's `DTSTART`/`DUE` become the new dates, keeping their written form
  unless the body names other zones (see "Time zone"; a series without
  `start` recurs on `due`), the override of the current occurrence moves
  along and takes the new dates (that of the last open occurrence goes),
  unless it marks the occurrence done or cancelled, as in a series other
  clients completed to its end: then it stays where it is, as earlier
  completions do (below), and the moved occurrence is open. The series takes
  the length entered where it differs from the occurrence's as shown, else
  keeps its own. The rule follows as far as it can, counted from the current
  occurrence's `RECURRENCE-ID` to the new start in the series' zone: an
  interval rule stays as it is; a weekly rule whose only other part is
  `BYDAY` with plain weekdays rotates its days by the move (`BYDAY=MO,TH`
  moved from a Monday to a Tuesday becomes `BYDAY=TU,FR`; with an `INTERVAL`
  above 1, only where the start and every day stay in one week); any other
  rule on fixed days moves only within the day, and to another time of day
  only without `BYHOUR`, `BYMINUTE` or `BYSECOND`. A move the rule cannot
  follow is `400 series_move_unsupported`, and nothing is written. From a
  later repeat (`instanceStart`), a `MONTHLY` or `YEARLY` series without
  fixed days also refuses a change of date measured at a repeat on another
  day of the month than the series' date it counts from: one another client
  shows there, or a due some days after the start that a month end puts
  there, as on the 1st where the others are on the 31st, measured where the
  start is removed. It also refuses a move that would put one of its
  repeats on a day its month lacks, as an event series does, counted from
  the current occurrence's `RECURRENCE-ID` to the new `DTSTART` as well: a
  series that recurs from its other date afterwards, its due where the
  start is removed or a start that is added, moves by another distance
  than was measured, so one from the 30th, due on the 31st, cannot lose its
  start this way; and a change of time measured at a repeat another client
  shows at another time of day can carry the series past midnight onto a
  day some months lack, which is refused too (`series_move_unsupported`).
  A move at the current occurrence,
  and a drag, which moves the series from it by days, are not refused for
  this: the series then recurs on the day moved to, and RFC 5545 skips the
  months without it.
  A completed or cancelled series, which reports its stored dates, moves from
  its `DTSTART` the same way and is refused alike, although there is no
  "only this one" to offer for it: only a repeat of an open series can be
  detached. An open override at its `DTSTART` moves along and takes the new
  dates, and a done or cancelled one stays where it is; a completed series
  whose rule Lucid cannot evaluate only takes the new dates and drops the
  override at its `DTSTART`, whatever its status. What refers to later
  occurrences moves with them: their overrides, `EXDATE`s and an `UNTIL` from
  the current occurrence on move by the same amount, whole periods of the
  rule included, in the wall clock of the series (counted in calendar months,
  then days, for a `MONTHLY` or `YEARLY` rule). A body that adds the series'
  `start` or removes it, so that the series recurs from its other date, moves
  their `RECURRENCE-ID`s with the rule, but their own `DTSTART` and `DUE`
  both as the series' due moves, on the wall clock of the zone that due is
  written in, so that each with a `DTSTART` of its own keeps its own length
  (a start added at 08:00 to a series due at 09:00, its due now 08:30,
  moves an override's own dates by the half hour, not by the hour; a start
  removed, the due kept, leaves them where they are). One without gets
  none, its `DUE` moving alone; where that leaves the due before its
  `RECURRENCE-ID`, as a start removed before a due kept can, that repeat is
  reported with `start` at its due (see `GET .../todos/occurrences`).
  Earlier ones, such as other clients'
  completions, stay, except an `EXDATE` from the new start on: it excluded an
  occurrence the series left behind, and goes. A move that would put an
  occurrence of the series on one another client already marked done or
  changed, an override that stays, is `400 series_move_unsupported` as well,
  and nothing is written. A change between all-day and timed dates
  converts every override (`RECURRENCE-ID`, `DTSTART`, `DUE`), `EXDATE` and
  the `UNTIL` to the new value type: a date gets the new time of day in the
  series' zone (an `UNTIL` in UTC), a date-time becomes its date in the
  series' zone; the later ones first move by the change in date. In an
  all-day series, an `EXDATE` or a `RECURRENCE-ID` another client wrote with
  a time stands for the occurrence on its date, so with a time it takes the
  new time of day on that date too. A `COUNT` no longer counts the rule's
  instances before the moved occurrence, and an `UNTIL` that would end before
  the new dates moves onto them.
  The **last repeat** (a current occurrence with `next: null`) moves to any
  date, also off a rule on fixed days: the rule then ends at it, with an
  `UNTIL` at the new start in the form RFC 5545 wants with `DTSTART`'s (a
  date, floating, or UTC) in place of a `COUNT` or an `UNTIL`; in a `TZID`
  Lucid cannot resolve, with `COUNT=1` instead. An `EXDATE` from the new
  start on goes, and an override another client left there refuses the move
  as above. Completing the last repeat with new dates moves it the same way;
  an earlier one leaves them on its completed copy, which is no move. A
  current occurrence **another client moved**, whose override shows it at
  another start (else due) than its `RECURRENCE-ID` or a date the series
  lacks, or which lies **off the rule**, moves the series by the distance it
  moves from where it is shown, as an event series moves from an exception,
  with the dates counted as for `instanceStart` (above): a date only its
  override shows, such as a `start` in a series without one, stays that
  override's own and never moves the series, one the body adds or removes
  reaches or leaves the series, and a body that would leave the series
  without a date is `400 invalid_input`. The rule moves by that
  distance from the occurrence's `RECURRENCE-ID`, as above, so a change of
  its time alone keeps the rule's days (`BYDAY=MO` with Monday's repeat
  shown on Wednesday, moved from 09:00 to 10:00 there, recurs on Mondays at
  10:00). From an occurrence off the rule it moves from the rule's last
  instance before it; that instance, done or excluded as the occurrence is
  current, stays out at its new place by its `EXDATE`, which moves along, or
  a new one. The occurrence's override moves along and takes the new dates,
  unless it marks the occurrence done, as the last of a series other clients
  completed can: it stays where it is then, as above. Such an occurrence on
  the rule does not count as moved: the series moves from its
  `RECURRENCE-ID` to the new dates, as from any current occurrence, so the
  moved occurrence is open at them, after a change of its `due` alone too.
  The series then follows where that completion is shown: it takes the
  value type of the new dates, also the other one the completion is shown
  in, which a drag keeps (a timed daily series whose last completion another
  client shows on a date, dragged a day on, becomes an all-day series, and
  its `RECURRENCE-ID`s become dates), and a weekly rule's days move to
  their weekday (`BYDAY=MO` with Monday's completion shown on Wednesday
  becomes `BYDAY=WE`, after a change of its `due` alone too). A done
  occurrence **off the rule** refuses any move, a change of its `due` alone
  too, with `400 series_move_unsupported`, and nothing is written: its
  completion stays, and the rule's last instance before it, which the
  series would move from, stays done or excluded, so no repeat would be
  open at the new dates. Saved between all-day and timed, an occurrence
  shown in the series' own value type, on the date the move counts on,
  changes the series' type, as any move does: the series takes the saved
  dates, moved by whole days so that the date the move counts on lands on
  the series' own one moved and the other keeps its distance in days (a
  start added the day before a due whose date stays leaves the series' dues
  on their days), and every override, `EXDATE` and the `UNTIL` convert as
  above. A time saved counts on its date in the zone the series takes, the
  body's `timezone`, else UTC. One another client already shows in the
  other value type keeps the series' type, but for a completion on the
  rule, as said.
  The series takes the length entered where it differs from the
  occurrence's as shown, else keeps its own, so a change of its `due` alone
  reaches every repeat; the last repeat moves to any date as above, wherever
  it is shown. A move together with a new `rrule` starts the series over,
  and the undo below restores the resource: neither is such a move.
- **Changing `rrule`**: the new rule applies from the current occurrence on,
  in the series' zone unless `timezone` names another (see "Time zone");
  earlier occurrences and completed copies are untouched, except that the
  overrides that stay and an `UNTIL` take the new value type when the dates
  change between all-day and timed, as for a move. The overrides from the
  current occurrence on go, and so do the old rule's `EXDATE`s. The series
  takes the length entered where it differs from the occurrence's as shown,
  else keeps its own, as for a move, so a length only another client's
  override of the current occurrence has does not become the series'. It
  needs a `start` or `due` to recur from, otherwise `400 invalid_input`,
  message *"a repeating task needs a start or due date"*. With
  `instanceStart` (above), the rule still starts at the current occurrence,
  which counts as its first date, from where it is shown (also where another
  client's override moved it, but not where that override shows it in the
  other value type, all-day or timed: then from the series' own date and
  time there), moved as far as R moved and with the length and dates as for
  a move from R, never a length only that override has. What the rule leaves
  to its start is read at R's dates entered and written out where the
  current occurrence, moved, gives it otherwise: the weekday of
  `FREQ=WEEKLY` (`BYDAY`), the day of `FREQ=MONTHLY` (`BYMONTHDAY`), the
  month and day of `FREQ=YEARLY` (`BYMONTH`, unless the rule names its
  months, and `BYMONTHDAY`), and the time of day (`BYHOUR`, `BYMINUTE`,
  `BYSECOND`); parts the rule names itself stay as they are (`FREQ=WEEKLY`
  sent at a repeat on Thursday at 08:00, from a current occurrence another
  client shows on Monday at 10:00, is written
  `FREQ=WEEKLY;BYDAY=TH;BYHOUR=8`). There, `400 series_move_unsupported`,
  with nothing written, refuses a rule whose `INTERVAL` would count its
  periods from where the series starts over (the current occurrence, moved,
  or a `start` added at R, at its distance sent from there) in another
  period than R's dates sent; for a `MONTHLY` or `YEARLY` old rule without
  fixed days, a change of date at an R shown on another day of the month
  than the current occurrence, both on the date the move counts on (as for a
  move from R, under "Moving the series"), and a move that puts the current
  occurrence on a day its month lacks, as it takes the day of the month R
  moves to; and, for one on fixed days, a move whose months put the current
  occurrence on a month that lacks its day of the month, unless its days
  bring it onto a day that month has (on the 31st, R of 31 March moved to 30
  April would put the current occurrence of 31 January on 30 February;
  moved to 20 April, it goes to 20 February). Where that month has the
  current occurrence's day, the days count from there as they fall, also
  over a month end (on the 1st and the 15th, R of 15 January moved to the
  14th moves the current occurrence of 1 January to 31 December).
  The old rule refuses nothing else, neither a move its fixed days cannot
  follow nor one that puts a later repeat on a day its month lacks: the new
  rule makes the later dates. `PUT …/following/…` starts the rule at R
  instead. Without `instanceStart`, none of these is refused.
- **Removing `rrule`** (`""`): the todo keeps the current occurrence's dates
  and loses its overrides and `EXDATE`s. It is the current occurrence alone,
  as shown, also with a length only another client's override of it has,
  unlike a changed rule: that occurrence's override, if it has one, is laid
  over the series first, its own title, notes, priority and alarms
  included, and the changed fields (see "Changing fields") go over those.
  With `instanceStart`, the current occurrence moves as far as R moved,
  from where it is shown, with the length as for a move from R (the one
  entered where it differs from R's as shown, else the series' own), never
  one only its override has; for a `MONTHLY` or `YEARLY` series, a change
  of date at an R shown on another day of the month than the current
  occurrence, unless its rule is on fixed days, and a move that puts that
  occurrence on a day its month lacks (on fixed days, only where its months
  reach a month that lacks its day and its days don't bring it onto one
  that month has), are `400 series_move_unsupported`, as for a changed
  rule, and nothing is written.
- **Time zone:** a series has one zone for all its repeats, its anchor's
  (`DTSTART`, else `DUE`; single todos: see above). Without `timezone`, or
  with the zone its anchor is in, however its `TZID` is spelled (see
  `POST /events`), it stays in its zone and form (a `TZID`, also one the
  server can't resolve; UTC; or floating), also when the rule or the dates
  change. A `timezone` that names another zone (as for events) moves the
  series into that zone by its wall clock: the series moves from the wall
  clock of the repeat saved (the current one, or `instanceStart`'s) as
  shown, in the old zone, to `start` (else `due`) in the new one, and the
  rule's days and what refers to later repeats (their overrides with their
  dates, `EXDATE`s, a UTC `UNTIL`) follow that change of date and clock time
  as under "Moving the series". A New York series at 18:00 saved
  at 18:00 Berlin time is at 18:00 Berlin time on every date, also where the
  two zones are another number of hours apart. Every `RECURRENCE-ID` and
  `EXDATE` takes the new `TZID`, or UTC: those of earlier repeats, such as
  other clients' completions, at their instant, the overrides keeping their
  own dates; a floating `UNTIL` is written in UTC. With a new `rrule`, the
  series starts over at the dates sent, in the new zone, or, with
  `instanceStart`, at the current occurrence moved as far as the named
  repeat moved. `dueTimezone` names `DUE`'s zone; absent, `DUE` follows a
  `timezone` that is sent, else keeps its own form. A `dueTimezone` that
  names another zone, with the dates as they are, writes the series' `DUE`
  there at its instant and moves nothing: the current repeat's override
  keeps its own dates. A series made timed takes `timezone`, else UTC; an
  all-day series, or one made all-day, takes none: its dates stay dates,
  whatever zones are sent. A `VTIMEZONE` no `TZID` refers to any more goes
  (FR-17, FR-18).
- **Completions from other clients**: when changing or removing `rrule`
  drops an override with `STATUS:COMPLETED`, the backend first creates a
  completed todo of its own for it (`If-None-Match: *`), a clone of the
  occurrence like a completed copy that keeps the `COMPLETED` time the other
  client recorded; the response does not report it. If writing the master
  fails, these todos are deleted again and the error is returned, after a
  failure without a clear answer only as for a completed copy. A change
  that created any returns no `undoToken`.

A series with `ruleUnsupported: true` cannot be completed, moved, or given a
new `rrule`: any of those is `400 invalid_input`, message *"the repeat rule
cannot be evaluated"*. Removing its rule (`rrule: ""`) and other field edits
(title, description, checklist, priority, status other than completing it)
still work.

Undo is its own endpoint (`POST /api/v1/todos/{todoId}/undo`, below) rather
than another `PUT`: it restores the todo's resource exactly as the change
that returned `undoToken` had read it, instead of replaying that edit in
reverse. It also removes the completed copy that change left, if any, unless
another client has since changed it (`copyKept: true`), and the todo a detach
made (see below). A change of a todo
whose resource has attendees (`hasAttendees`, wherever in the series they
are, also in an override the change drops) succeeds without an `undoToken`:
the server may have sent them the change with the `SEQUENCE` it carries, and a
restore would write an older one back (RFC 5545 section 3.8.7.4).

### `PUT /api/v1/todos/{todoId}/occurrences/{recurrenceId}` (header `If-Match`) → `200` `Todo`

Detaches the current repeat of a recurring todo ("Only this one"): the repeat
becomes a todo of its own, changed by the body, and the series rolls on to its
next repeat. `recurrenceId` is the repeat's `recurrenceId` from
`GET .../todos/occurrences`: RFC 3339, UTC, whole seconds, URL-encoded.

Body (`TodoInput`), as for `PUT /todos/{todoId}`, with two exceptions: its
`rrule` and `instanceStart` are ignored, as the rule belongs to the series
and the path names the repeat, and its `status` must leave the repeat open
(`NEEDS-ACTION`, `IN-PROCESS`, or absent). `COMPLETED` or `CANCELLED` is
`400 invalid_input`, before anything is read: a repeat is completed through
`PUT /todos/{todoId}`. `start` is handled as there: a body without it, or
without any date, takes the repeat's `start`. `timezone` and `dueTimezone`
are validated as there, but the detached todo takes the body's dates in the
forms the series writes them: a zone is the whole series' (FR-18).

- **The detached todo** is a clone of the repeat as stored, as for a
  completed copy (see `PUT /todos/{todoId}` above), with a new `id`/`uid`.
  It takes the body's dates and the fields the body changes (title, notes,
  checklist with its state, priority), over an override's own. It keeps the
  repeat's alarms: an override's own where it has any, else the series'. It
  stays open with the repeat's progress: its stored status, `NEEDS-ACTION`
  or `IN-PROCESS`, and a `PERCENT-COMPLETE` below 100 stay, and a `status`
  that differs from the series' (`status` of the todo) applies, like the
  other changed fields; a `COMPLETED` date and a `PERCENT-COMPLETE` of 100
  go. Its `X-LUCID-DETACHED-FROM` is the series' `UID` (`detachedFrom`).
- **The series** rolls on as after a completion, to its next repeat, also
  from a repeat off the rule, whose override goes. Its title, notes and
  priority stay as stored, whatever the body says, as only the detached
  repeat changes. It is `NEEDS-ACTION` again, without `PERCENT-COMPLETE`, and
  its own checklist is unchecked, as it belongs to the next repeat now.

The detached todo is written first (`If-None-Match: *`), then the series
(`If-Match`). If the series can't be written, the detached todo is deleted
again, as a completed copy is, and the error is returned. `200` with the
rolled series, the detached todo as `detachedCopy`, and an `undoToken` if the
change can be undone: as for `PUT /todos/{todoId}`, and only where the server
tells the new `etag` of both. The undo restores the series and deletes the
detached todo, unless that changed since (see the undo below).

At the series' **last repeat** (`next: null`) there is no next one to roll
to: the request is `PUT /todos/{todoId}` with the body (without its `rrule`),
which changes the task itself, and answers as that does, without
`detachedCopy`.

Errors:
- `400 invalid_input`: `recurrenceId` is not a valid RFC 3339 timestamp with
  whole seconds; the body is invalid or completes or cancels the repeat;
  `recurrenceId` is a later open repeat than the current one; or Lucid can't
  evaluate the series' rule (*"the repeat rule cannot be evaluated"*).
- `400 series_split_unsupported`: the todo's resource has attendees
  (`hasAttendees`), at any repeat, the last one too. The repeat, still open,
  would leave them: the detached todo is written without `ORGANIZER` and
  `ATTENDEE`, as a completed copy is, and a server that schedules implicitly
  would tell them only that the series rolled on.
- `403 read_only`: the calendar is read-only.
- `404 not_found`: the todo does not exist.
- `409 conflict`: `If-Match` mismatch, or `recurrenceId` is no open
  repeat of the series any more, as in a view not reloaded since the series
  changed elsewhere: it is done, the series rolled past it, it is excluded,
  cancelled or none of the series, or the todo is completed, cancelled, or no
  longer recurs. Reload and retry.
- `428 precondition_required`: `If-Match` missing.

Nothing is written for any of these.

### `DELETE /api/v1/todos/{todoId}/occurrences/{recurrenceId}` (header `If-Match`) → `200` `Todo`

Skips the current repeat of a recurring todo: the series rolls on to its next
repeat as after a completion, without a copy, also from a repeat off the
rule, whose override goes. No field changes but those of the roll: the series
is `NEEDS-ACTION` again, without `PERCENT-COMPLETE`, and its checklist is
unchecked. `200` with the rolled series (new `etag`) and an `undoToken` if the
change can be undone, as for `PUT /todos/{todoId}`.

The series' **last repeat** (`next: null`) is not skipped (`400
invalid_input`): it would leave a series without a repeat; the client deletes
the task instead. Errors otherwise as for the `PUT` above, except that a
resource with attendees is skipped, without an `undoToken`, as nothing new is
written for it.

### `PUT /api/v1/todos/{todoId}/following/{recurrenceId}` (header `If-Match`) → `200` `{todo, series, undoToken}`

Changes this repeat of a recurring todo and the following ones as a series of
their own ("This and following"), as for events (see
`PUT /events/{eventId}/following/{recurrenceId}`). The series ends before
`recurrenceId`, as the `DELETE` below ends it, and a new series, a todo with
an `id` and `uid` of its own, goes on from it, changed by the body.
`recurrenceId` is the repeat's `recurrenceId` from `GET .../todos/occurrences`
(or the todo's own `recurrenceId` for its current repeat): RFC 3339, UTC,
whole seconds, URL-encoded.

The new series is a copy of the series with all its properties, alarms
included, and its `VTIMEZONE`s, with a new `uid`, `SEQUENCE:0`, and `DTSTART`
and `DUE` at the repeat's place in the rule, in the form they are written in
(a series without `start` gets one equal to its `due`, as on a completion).
Its rule's `COUNT` is lowered by the repeats before it; an `UNTIL` stays. The
`EXDATE`s and the overrides from `recurrenceId` on go to it, by the
`RECURRENCE-ID` of an override, never by its own dates, and leave the series.
It is open (`NEEDS-ACTION`, without `COMPLETED` or `PERCENT-COMPLETE`), its
checklist unchecked: the series' progress belongs to its current repeat.
It drops `X-LUCID-DETACHED-FROM`, KDE's pending occurrence and the links to
the series' subtasks (`RELATED-TO;RELTYPE=CHILD`), which stay with the series;
other relations stay. Neither series refers to the other.
[RECURRING-TASKS.md](RECURRING-TASKS.md#writing) has the details.

Body: `TodoInput`, as for `PUT /todos/{todoId}`, but for `instanceStart`,
which is ignored, as the path names the repeat; its status must leave the
repeat open (`NEEDS-ACTION`, `IN-PROCESS`, or absent): `COMPLETED` or
`CANCELLED` is `400 invalid_input`, before anything is read. The body changes
the new series as `PUT /todos/{todoId}` changes a series from its current
repeat, which the repeat is in the new series: new dates move it, the rule
following as far as it can (see "Moving the series" there). The body carries
the series' fields, `title`, `description`, `checklist` and `priority` as the
todo has them, with the user's edits. A `timezone` that names another zone
than the series' moves the new series alone into it, as `PUT /todos/{todoId}`
moves a series (see "Time zone" there), from the repeat as shown; the series
keeps its zone, and each keeps only the `VTIMEZONE`s its `TZID`s refer to
(FR-18). Of the fields, only the changed ones apply: a
field counts as changed when it differs from the series' (the checklist by
the text of its items), and goes into the new series and into the repeat's
override, if it has one; the others stay as the new series inherited them,
and the repeat keeps its own. So a title another client gave the repeat
alone stays the repeat's, and does not become the title of every repeat.
With `rrule: ""`, the new series is the repeat alone, as shown: its override,
if it has one, laid over the series, with its own properties and alarms,
and the changed fields over those, so that the repeat keeps its own title
when only the rule goes or the repeat moves. Its status and its checklist's
state are those of a series that rolls on, though: `NEEDS-ACTION`, every item
unchecked, whatever the body says. `start` is handled as there: a body without it, or without any date,
takes the repeat's `start`. `rrule` is the new series' rule: absent, or sent
as the series has it (`rrule` of the todo, compared case-insensitively), the
new series keeps the rule it inherits, with its lowered `COUNT`, so a move
does not count as a new rule; `""` makes the new series a single todo at the
body's dates; any other rule is the new series' own, from the repeat on, which
drops the overrides it took along.

Completions another client recorded from `recurrenceId` on, overrides with
`STATUS:COMPLETED`, become completed todos of their own first, as when a
changed rule drops them (see "Completions from other clients" under
`PUT /todos/{todoId}`), and leave both series. While the new series keeps
the rule it inherits, it excludes such a repeat of its rule with an `EXDATE`,
so that it shows once, done, as its own todo, and not open again. A rule of
its own drops the `EXDATE`s, as any changed rule does: where it has a repeat
on such a date, that repeat shows open next to the done todo. With
`rrule: ""` the new series has no repeats to show. A change that creates any
returns no `undoToken`.

At the series' **current repeat** nothing comes before it: the request is
`PUT /todos/{todoId}` with the body, also at its last repeat, no new series is
created, and both `todo` and `series` are the series as written.

Response `200`:

```json
{ "todo": { "id": "...", "etag": "\"abc\"", "recurrenceId": "...", "...": "..." },
  "series": { "id": "...", "etag": "\"def\"", "...": "..." }, "undoToken": "..." }
```

- `todo`: the new series, as the todo list shows it, with its `id` and `etag`.
- `series`: the series as written, ending before `recurrenceId`, with its new
  `etag` to send with its next write, `""` when the CalDAV server tells none.
- `undoToken`: as for `PUT /todos/{todoId}`; it undoes the change at the
  series' route, `POST /todos/{todoId}/undo` with the series' `id`. The undo
  writes the series back as it was and deletes the new series; once the new
  series has changed, it is refused and writes nothing (see the undo below).
  There is none unless the CalDAV server tells the new `etag` of both series,
  as for events.

The completed todos of other clients' completions are written first, then
the new series (`If-None-Match: *`), then the series (`If-Match`). The writes
fail as for events: if the new series cannot be written, the series is not
written; if the series cannot be written, the new series is deleted again
where that write is known not to have landed, the server refused it or the
series still has its ETag, and so are the completed todos. Where the series'
ETag changed, the change counts as saved: `200` with `series.etag` `""` and
no `undoToken`. Where it cannot be read, the new series and the completed
todos stay, and the error is answered.

Errors, with nothing written:
- `400 invalid_input`: `recurrenceId` is not a valid RFC 3339 timestamp with
  whole seconds; the body is invalid, or completes or cancels the repeat.
- `400 series_split_unsupported`: as for the `DELETE` below, and also where
  a completion another client recorded from `recurrenceId` on lies beyond
  the backend's iteration cap: the backend can't tell whether it is a repeat
  of the rule, which the new series would show open again. The `DELETE`,
  which makes no new series, ends the series all the same.
- `400 series_move_unsupported`: the new series can't follow the move, as for
  `PUT /todos/{todoId}`.
- `403 read_only`, `404 not_found`, `409 conflict`, `428
  precondition_required`: as for `PUT /todos/{todoId}/occurrences/…` above;
  a `recurrenceId` that is no open repeat of the series any more, as in a view
  not reloaded since, is `409`.

### `DELETE /api/v1/todos/{todoId}/following/{recurrenceId}` (header `If-Match`) → `200` `Todo`

Ends the series of a recurring todo before this repeat ("This and following",
as for events): the rule gets an `UNTIL` just before `recurrenceId` (the day
before for a date, one second before it otherwise, in UTC unless floating; a
`COUNT` of the repeats before it in a time zone the backend cannot resolve),
and the `EXDATE`s and the overrides from `recurrenceId` on are removed, by the
`RECURRENCE-ID` of an override, never by its own dates. Earlier repeats stay
as they are, the current one among them, so the series always keeps an open
repeat. Completions another client recorded from `recurrenceId` on become
completed todos of their own first, as for the `PUT` above, and then there is
no `undoToken`; they are deleted again if the series cannot be written, as
there. `recurrenceId` as for the `PUT` above.

`200` with the series as written (new `etag`, `""` when the CalDAV server
tells none) and an `undoToken` if the change can be undone, as for
`PUT /todos/{todoId}`.

At the series' **current repeat** nothing comes before it: the todo is
deleted, as by `DELETE /api/v1/todos/{todoId}`, also at its last repeat, and
the answer is `204` without a body or an `undoToken`.

Errors, with nothing written or deleted:
- `400 invalid_input`: `recurrenceId` is not a valid RFC 3339 timestamp with
  whole seconds.
- `400 series_split_unsupported`, where the series cannot be split. The first
  four hold at its current repeat too, which is not deleted then:
  - some `VTODO` of the resource has an `ORGANIZER` or an `ATTENDEE`
    (`hasAttendees`), as a server that schedules implicitly would tell them of
    a series that ends and of another with a `uid` of its own;
  - the series has an `EXRULE`, which the backend does not read and a new
    series would count from its own start;
  - the series has more than one `RRULE`: the backend reads and ends only the
    first;
  - its rule can't be evaluated by the backend (`ruleUnsupported`, any
    `RDATE` included);
  - its rule does not reach `recurrenceId` within the backend's iteration cap;
  - `recurrenceId` is a repeat off the rule, an override whose
    `RECURRENCE-ID` lies on none of the rule's occurrences, from which no new
    series can recur.
- `403 read_only`, `404 not_found`, `409 conflict`, `428
  precondition_required`: as for the `PUT` above.

### `POST /api/v1/todos/{todoId}/undo` → `200` `Todo`

Body: `{ "token": "..." }`, strictly decoded; no `If-Match` (the token itself,
single-use and short-lived, is the concurrency control).

Undoes the change that returned `undoToken`. Response `200` with the restored
`Todo` (new `etag`, no `completedCopy`); `copyKept: true` when the completed
copy the change had created could not be removed and still exists.

The undo of a detach also deletes the detached todo, and the undo of a change
of a repeat and the following ones (`PUT …/following/…`) the new series, each
with `If-Match` of the ETag the change gave it. It reads that ETag first: if
the todo changed since, in Lucid or in another client, or its ETag is unknown
or weak, the undo is refused with `409` and writes nothing, as the series
restored next to it would show that repeat, or every repeat from
`recurrenceId` on, twice, and deleting it would lose the change. If it was
deleted since, the series is restored and there is nothing to delete. A
completed copy is a record of its own instead: it may stay (`copyKept`).

If the write that restores the series fails without the server's refusal (a
`5xx`, no answer), the undo reads the series back, as the undo of an event
does. Only if it is the restored one does the restore count as applied: the
answer is `200` without `etag`, and the completed copy is removed as above.
In any other case the answer is `502`, the copy stays, and the token is kept.

| Status | code             | Meaning                                                                      |
|--------|------------------|-------------------------------------------------------------------------------|
| 400    | `invalid_input`  | Malformed body or token                                                     |
| 401    | `unauthenticated`| No/expired session, as elsewhere                                            |
| 403    | `csrf_invalid`   | Missing/wrong CSRF token                                                    |
| 403    | `read_only`      | Calendar is read-only                                                       |
| 404    | `not_found`      | Token unknown, expired, already used, or belongs to another todo ("nothing to undo") |
| 409    | `conflict`       | Todo changed or was deleted since (`If-Match` would have failed), or the todo a detach made or the new series of a split changed since; nothing is written |
| 429    | `rate_limited`   | Too many requests                                                           |
| 502    | `upstream_error` | CalDAV server error/unreachable; the snapshot is kept so the client can retry |

### `DELETE /api/v1/todos/{todoId}` (header `If-Match`) → `204`

## Diagnostics

The problem report (FR-36) is a JSON document about the caller's *own*
session, which the user can download and attach to a bug report. Lucid sends
it nowhere. By default it holds no calendar contents (NFR-36): the trace of the
session's recent CalDAV calls, the problems recorded for objects and answers
Lucid could not use, what it found out about each calendar, and **skeletons**
(the structure of a document, with names and formats but never its values).
The contents of an object go into the report only when the user views that
object and adds it, one object at a time (`.../content` below).

Everything lives in a per-session buffer in memory: it ends with the session,
the one of an anonymous session (created before login) carries over to the
session that logs in, and a forced logout keeps it without object IDs. An
anonymous session keeps at most 30 exchanges and 5 problems, an authenticated
one 100 and 20, the oldest first out (a problem Lucid can recreate by reading
the object again goes before a one-off one).

### `GET /api/v1/diagnostics` → `200` `Report`

Any session, anonymous or authenticated; without a session `401
unauthenticated`. It reads the buffer and makes no request to the CalDAV
server.

```json
{
  "format": 1,
  "createdAt": "2025-03-01T12:00:00Z",
  "lucid": { "version": "1.2.0", "mode": "server", "os": "linux", "arch": "amd64" },
  "authenticated": true,
  "server": { "host": "dav.example.com", "product": "Nextcloud", "dav": "1, 3, calendar-access" },
  "account": { "endpoint": "https://dav.example.com/remote.php/dav/",
               "principal": "/remote.php/dav/principals/users/{user}/",
               "home": "/remote.php/dav/calendars/{user}/" },
  "calendars": [ { "path": "{home}/cal-1a2b3c4d/", "readOnly": false, "events": true, "todos": false,
                   "ctag": true, "syncToken": true, "objects": 12 } ],
  "exchanges": [ { "at": "2025-03-01T11:59:58Z", "requestId": "4f9c0a7e2b1d3c58", "method": "PROPFIND",
                   "host": "dav.example.com", "path": "{home}/", "status": 207, "durationMs": 41,
                   "bytes": 5120, "contentType": "application/xml; charset=utf-8",
                   "server": "Nextcloud", "dav": "1, 3, calendar-access" } ],
  "problems": [ { "at": "2025-03-01T11:59:58Z", "requestId": "4f9c0a7e2b1d3c58", "kind": "unparsable_object",
                  "path": "{home}/cal-1a2b3c4d/obj-5e6f7a8b.ics", "objectId": "...", "reason": "...",
                  "skeleton": { "text": "BEGIN:VCALENDAR\nVERSION:2.0\n...", "truncated": true } } ]
}
```

- `format` is `1`. It changes when a field is removed or changes its meaning,
  not when one is added: ignore unknown fields.
- `lucid.mode` is `"local"` or `"server"` (FR-35); `os` and `arch` are Go's
  `GOOS` and `GOARCH`.
- `authenticated` is whether the session is logged in. `account` is only there
  then: the CalDAV endpoint (origin and path), the principal and the calendar
  home (paths), pseudonymised like the `path` of an exchange, with the user
  name as the one name known: it is `{user}`, structural names such as
  `remote.php` stay, so the layout of the server shows, and every other
  segment is a placeholder (`seg-<h>`, `obj-<h>.ics`, with the trace's `<h>`),
  a calendar whose URL was the endpoint or an account ID too. Only the host
  stays readable. No credentials, query or fragment.
- `server` is what the CalDAV server said about itself: `host` and `product`
  (its `Server` header) of the newest exchange that has one, `dav` the newest
  `DAV` header; empty strings while unknown. If no response had a `Server`
  header, `host` is that of the newest exchange and `product` is empty.
- `calendars` has a note per calendar (capped at 50), sorted by `path`: what
  it supports and how many objects the largest listing returned (`objects`).
  Never its name, description or color.
- `exchanges` are the HTTP calls to the CalDAV server, oldest first. `path`
  is pseudonymised: `{home}` and `{principal}` stand for the account's calendar
  home and principal, the names below them are placeholders (`cal-<h>/`,
  `obj-<h>.ics`, `seg-<h>`, `<h>` being 8 hex characters of a keyed hash that
  exists only in RAM, so two names can be told apart and none is recovered), the
  user name is `{user}`, and structural names such as `remote.php` stay.
  `requestId` is the `X-Request-Id` of the API request that caused the call;
  `error` is a fixed class (`dns`, `connect`, `tls`, `timeout`, `canceled`,
  `ssrf_blocked`, `body_too_large`, `redirect` or `other`), never a message.
  Strings are cut to 512 bytes (the three header fields to 256), and empty
  fields are left out.
- `problems` are things the server sent that Lucid could not use, oldest first,
  with `kind` one of `unparsable_object` (did not parse as iCalendar),
  `invalid_object` (parsed, but a value Lucid cannot use), `invalid_xml` (a
  WebDAV answer that was not the XML expected), `error_response` (the XML error
  body of an error status) and `rejected_write` (a write the server refused,
  with the skeleton of what Lucid sent). `reason` is fixed wording or `HTTP
  <status>`, never the parser's text. `skeleton.text` is at most 4096 bytes,
  cut at a line boundary, with `truncated` set (omitted when `false`).
  `objectId` is the API ID of the calendar object the problem is about, for the
  two routes below; it is left out for a problem without an object, and after a
  forced logout.

### `GET /api/v1/diagnostics/objects/{objectId}` → `200` `{ "id", "skeleton" }`

```json
{ "id": "...", "skeleton": { "text": "BEGIN:VCALENDAR\n..." } }
```

The skeleton of a calendar object as the CalDAV server sends it now: one `GET`
to the server (traced like any other call), then the shape of the data without
its values, as in `problems[].skeleton` (`truncated` is omitted when `false`).
What the report holds of an object the user adds, unless the user adds its
content too. Needs an authenticated
session: `401 unauthenticated` for an anonymous one. `404 not_found` for an ID
that is no object of the account's calendar homes (a calendar's, another
account's, a malformed one; the server is not asked) or an object that is gone;
`400 invalid_input` for an ID longer than 1024 bytes; `502 upstream_error`.
A server that rejects the credentials is a forced logout (see above).

### `GET /api/v1/diagnostics/objects/{objectId}/content` → `200` `{ "id", "content" }`

```json
{ "id": "...", "content": "BEGIN:VCALENDAR\r\nVERSION:2.0\r\n..." }
```

The data of the object as the server sends it, not parsed or changed, so also
an object Lucid cannot read (bytes that are not valid UTF-8 become U+FFFD, as
JSON has no other way). The one answer of Lucid that returns calendar contents
for the report. It is for the user's own session only, on the request of the
user for that object, and is never logged (NFR-36); the frontend adds it to
the downloaded file only after the user viewed the content and ticked a box
for this object. Same authentication and errors as the skeleton route.

## Operations (outside `/api`)

- `GET /healthz` – liveness, `200 {"status":"ok"}`
- `GET /readyz` – readiness, `200 {"status":"ok"}` or `503` while shutting down
- `GET /metrics` – Prometheus metrics, only on the separate listener `LUCID_METRICS_ADDR` (server mode); never on the main listener
- Everything else serves the SPA (`index.html` fallback for unknown non-asset paths).

## Configuration (environment variables only)

Lucid is configured exclusively through environment variables; there are no
secrets in the configuration (the session key is random per start, the TLS key
is a file).

Lucid runs in **local mode** when `LUCID_ADDR` is unset and in **server mode**
when it is set. The Mode column says which mode a variable belongs to. A
variable set for the other mode (even to its default value), or one of the
variables of earlier versions that no longer exist, stops Lucid at startup with
a message that names the variable. For a variable of the other mode it says
which mode that is, for a removed one what replaces it or why it is gone.

| Variable                          | Mode   | Default                    | Description |
|-----------------------------------|--------|----------------------------|-------------|
| `LUCID_ADDR`                      | Server | (unset)                    | Listen address, e.g. `:8080`. Setting it selects server mode; unset runs local mode |
| `LUCID_LOCAL_PORT`                | Local  | `3456`                     | Port on `127.0.0.1`. The only port Lucid tries: if it is taken, Lucid exits |
| `LUCID_OPEN_BROWSER`              | Local  | `true`                     | Open the browser at Lucid's address once it is listening. `false` for development, tests and headless machines |
| `LUCID_METRICS_ADDR`              | Server | (unset)                    | Address of a separate listener that serves `/metrics`. Unset: no `/metrics` at all |
| `LUCID_TLS_CERT`, `LUCID_TLS_KEY` | Server | (unset)                    | Paths of the certificate and key files, both or neither. Serves HTTPS directly. Otherwise TLS must be terminated by a reverse proxy |
| `LUCID_TRUST_PROXY_HEADERS`       | Server | `false`                    | Use `X-Forwarded-For` for the client IP (only behind a trusted proxy) |
| `LUCID_PRIVATE_NETWORKS`          | Both   | local `all`, server `none` | Internal addresses (loopback, private, link-local, ...) that CalDAV servers may have: `all` allows every one, `none` none, and a comma-separated list of CIDRs and addresses (e.g. `192.168.1.10/32`) only those. `all` and `none` are case-insensitive and cannot be mixed with addresses |
| `LUCID_SESSION_TTL`               | Both   | `12h`                      | Absolute session lifetime |
| `LUCID_SESSION_IDLE_TIMEOUT`      | Both   | `2h`                       | Idle timeout, at most `LUCID_SESSION_TTL` |
| `LUCID_RATE_LIMIT_RPS`            | Both   | `20`                       | Token bucket refill per client IP (API) |
| `LUCID_RATE_LIMIT_BURST`          | Both   | `60`                       | Token bucket size |
| `LUCID_LOGIN_RATE_LIMIT_PER_MIN`  | Both   | `10`                       | Login attempts per client IP per minute |
| `LUCID_CACHE_SIZE`                | Both   | `256`                      | Cached entries (LRU), one per user, calendar and component (events or tasks) |
| `LUCID_CACHE_FRESHNESS`           | Both   | `10s`                      | Serve cache without CTag check for this long |
| `LUCID_UPSTREAM_TIMEOUT`          | Both   | `20s`                      | Timeout for requests to CalDAV servers |
| `LUCID_LOG_LEVEL`                 | Both   | `info`                     | `debug`, `info`, `warn`, `error`. Logs go to stdout: text in local mode, JSON in server mode; `debug` adds a line for each API request and each CalDAV call, without contents and with pseudonymised paths (NFR-36) |

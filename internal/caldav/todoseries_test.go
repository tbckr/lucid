package caldav

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-ical"

	"github.com/tbckr/lucid/internal/caldav/caldavtest"
	"github.com/tbckr/lucid/internal/domain"
)

func TestRuleHasFixedDays(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		rrule    string
		hasRDate bool
		want     bool
	}{
		{name: "rolling parts only", rrule: "FREQ=WEEKLY;INTERVAL=2;COUNT=3;UNTIL=20250101T000000Z;WKST=MO"},
		{name: "byday", rrule: "FREQ=WEEKLY;BYDAY=MO", want: true},
		{name: "bymonthday", rrule: "FREQ=MONTHLY;BYMONTHDAY=15", want: true},
		{name: "rdate", rrule: "FREQ=DAILY", hasRDate: true, want: true},
		{name: "lower-case rolling", rrule: "freq=weekly;interval=2;wkst=mo"},
		{name: "lower-case byday", rrule: "freq=weekly;byday=mo", want: true},
		{name: "rdate only", hasRDate: true, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := ruleHasFixedDays(tc.rrule, tc.hasRDate); got != tc.want {
				t.Errorf("ruleHasFixedDays(%q, %v) = %v; want %v", tc.rrule, tc.hasRDate, got, tc.want)
			}
		})
	}
}

// testSeries parses one VTODO per component and returns the series of the
// master (the first without RECURRENCE-ID) and the master itself.
func testSeries(t *testing.T, comps ...[]string) (*todoSeries, *ical.Calendar) {
	t.Helper()
	var lines []string
	for _, c := range comps {
		lines = append(lines, "BEGIN:VTODO", "UID:s", "DTSTAMP:20240101T000000Z", "SUMMARY:Series")
		lines = append(append(lines, c...), "END:VTODO")
	}
	cal := mustParse(t, ics(lines...))
	return newTodoSeries(cal, mainComponent(cal, ical.CompToDo)), cal
}

func checkOcc(t *testing.T, what string, got, want todoOcc) {
	t.Helper()
	if !got.rid.Equal(want.rid) || !sameTime(got.start, want.start) || !sameTime(got.due, want.due) || got.done != want.done {
		t.Errorf("%s = rid %v, start %v, due %v, done %v; want %v, %v, %v, %v",
			what, got.rid, got.start, got.due, got.done, want.rid, want.start, want.due, want.done)
	}
}

func TestNewTodoSeriesNeedsRecurrence(t *testing.T) {
	t.Parallel()
	if s, _ := testSeries(t, []string{"DTSTART:20250310T090000Z"}); s != nil {
		t.Fatalf("newTodoSeries = %+v; want nil for a single todo", s)
	}
}

// TestTodoSeriesSkippedTime checks that a task series reads a repeat at a
// time a change to summer time skips as an event series does, an hour later
// that night (RFC 5545 section 3.3.5), also the repeat a date
// RECURRENCE-ID stands for (A-11, #8, FR-18).
func TestTodoSeriesSkippedTime(t *testing.T) {
	t.Parallel()
	s, _ := testSeries(t, []string{"DTSTART;TZID=America/New_York:20260306T023000", "RRULE:FREQ=DAILY"},
		[]string{"RECURRENCE-ID;VALUE=DATE:20260308", "SUMMARY:Dated"})
	next, err := s.ruleIterator()
	mustNoErr(t, err)
	for _, want := range []time.Time{date(2026, 3, 6, 7, 30), date(2026, 3, 7, 7, 30), date(2026, 3, 8, 7, 30), date(2026, 3, 9, 6, 30)} {
		if got, ok := next(); !ok || !got.Equal(want) {
			t.Errorf("repeat = %v, %v; want %v", got, ok, want)
		}
	}
	if len(s.overrides) != 1 || !s.overrides[0].rid.Equal(date(2026, 3, 8, 7, 30)) {
		t.Errorf("overrides = %+v; want the dated one at 2026-03-08T07:30Z", s.overrides)
	}
}

func TestTodoSeriesWalk(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		lines     []string
		overrides [][]string
		from      time.Time
		want      []time.Time
		offGrid   []time.Time // the RECURRENCE-IDs of want off the rule
	}{
		{
			// RFC 5545: DTSTART is an occurrence even if the rule does not match it.
			name:  "anchor off the rule comes first",
			lines: []string{"DTSTART:20250310T090000Z", "RRULE:FREQ=WEEKLY;BYDAY=TU;UNTIL=20250318T090000Z"},
			want:  []time.Time{date(2025, 3, 10, 9, 0), date(2025, 3, 11, 9, 0), date(2025, 3, 18, 9, 0)},
		},
		{
			// RFC 5545 3.3.10: DTSTART is the first of COUNT occurrences, also off the rule.
			name:  "anchor off the rule counts for COUNT",
			lines: []string{"DTSTART:20250311T090000Z", "RRULE:FREQ=WEEKLY;BYDAY=MO,TH;COUNT=3"},
			want:  []time.Time{date(2025, 3, 11, 9, 0), date(2025, 3, 13, 9, 0), date(2025, 3, 17, 9, 0)},
		},
		{
			name:  "from skips earlier occurrences",
			lines: []string{"DTSTART:20250310T090000Z", "RRULE:FREQ=DAILY;COUNT=5"},
			from:  date(2025, 3, 12, 9, 0),
			want:  []time.Time{date(2025, 3, 12, 9, 0), date(2025, 3, 13, 9, 0), date(2025, 3, 14, 9, 0)},
		},
		{
			// A-10: overrides on no instance take their place by RECURRENCE-ID,
			// a cancelled one excepted; one past the last instance is past the
			// rule's end, and does not count against COUNT.
			name:  "overrides off the rule come in order",
			lines: []string{"DTSTART:20250309T090000Z", "RRULE:FREQ=WEEKLY;COUNT=3"},
			overrides: [][]string{
				{"RECURRENCE-ID:20250310T090000Z", "STATUS:COMPLETED"},
				{"RECURRENCE-ID:20250311T090000Z", "STATUS:CANCELLED"},
				{"RECURRENCE-ID:20250316T090000Z", "DTSTART:20250316T150000Z"},
				{"RECURRENCE-ID:20250317T080000Z"},
				{"RECURRENCE-ID:20250330T090000Z"},
			},
			want: []time.Time{
				date(2025, 3, 9, 9, 0), date(2025, 3, 10, 9, 0), date(2025, 3, 16, 9, 0),
				date(2025, 3, 17, 8, 0), date(2025, 3, 23, 9, 0),
			},
			offGrid: []time.Time{date(2025, 3, 10, 9, 0), date(2025, 3, 17, 8, 0)},
		},
		{
			name:      "from skips earlier overrides off the rule",
			lines:     []string{"DTSTART:20250309T090000Z", "RRULE:FREQ=WEEKLY;COUNT=3"},
			overrides: [][]string{{"RECURRENCE-ID:20250310T090000Z"}, {"RECURRENCE-ID:20250317T090000Z"}},
			from:      date(2025, 3, 16, 9, 0),
			want:      []time.Time{date(2025, 3, 16, 9, 0), date(2025, 3, 17, 9, 0), date(2025, 3, 23, 9, 0)},
			offGrid:   []time.Time{date(2025, 3, 17, 9, 0)},
		},
		{
			// A-11: a date in a timed series is off the rule only on a day
			// without an instance in the series' zone, and stands for the
			// series' time of day there: 20:00 in New York is midnight UTC
			// of the next day.
			name:  "a date override off the rule",
			lines: []string{"DTSTART;TZID=America/New_York:20250310T200000", "RRULE:FREQ=WEEKLY;COUNT=2"},
			overrides: [][]string{
				{"RECURRENCE-ID;VALUE=DATE:20250310", "STATUS:COMPLETED"},
				{"RECURRENCE-ID;VALUE=DATE:20250311"},
			},
			want:    []time.Time{date(2025, 3, 11, 0, 0), date(2025, 3, 12, 0, 0), date(2025, 3, 18, 0, 0)},
			offGrid: []time.Time{date(2025, 3, 12, 0, 0)},
		},
		{
			// The override of the anchor's value type wins, as on the rule.
			name:  "overrides of both value types for one repeat off the rule",
			lines: []string{"DTSTART:20250309T090000Z", "RRULE:FREQ=WEEKLY;COUNT=2"},
			overrides: [][]string{
				{"RECURRENCE-ID;VALUE=DATE:20250310", "STATUS:COMPLETED"},
				{"RECURRENCE-ID:20250310T090000Z"},
			},
			want:    []time.Time{date(2025, 3, 9, 9, 0), date(2025, 3, 10, 9, 0), date(2025, 3, 16, 9, 0)},
			offGrid: []time.Time{date(2025, 3, 10, 9, 0)},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, _ := testSeries(t, append([][]string{tc.lines}, tc.overrides...)...)
			var got, offGrid []time.Time
			err := s.walk(tc.from, func(o todoOcc) bool {
				got = append(got, o.rid)
				if o.offGrid {
					offGrid = append(offGrid, o.rid)
				}
				return true
			})
			mustNoErr(t, err)
			if !slices.EqualFunc(got, tc.want, time.Time.Equal) || !slices.EqualFunc(offGrid, tc.offGrid, time.Time.Equal) {
				t.Errorf("walk visited %v, off the rule %v; want %v, %v", got, offGrid, tc.want, tc.offGrid)
			}
		})
	}
}

// instancesBefore and ruleEnd count as walk does: the anchor first, on the
// rule or off it, and COUNT occurrences in all (FR-17).
func TestTodoSeriesCounting(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		lines  []string
		before time.Time // instancesBefore(before) = n
		n      int
		end    time.Time
	}{
		{
			name:   "anchor on the rule",
			lines:  []string{"DTSTART:20250310T090000Z", "RRULE:FREQ=WEEKLY;BYDAY=MO,TH;COUNT=3"},
			before: date(2025, 3, 17, 9, 0), n: 2,
			end: date(2025, 3, 17, 9, 0),
		},
		{
			name:   "anchor off the rule",
			lines:  []string{"DTSTART:20250311T090000Z", "RRULE:FREQ=WEEKLY;BYDAY=MO,TH;COUNT=3"},
			before: date(2025, 3, 13, 9, 0), n: 1,
			end: date(2025, 3, 17, 9, 0),
		},
		{
			name:   "anchor off the rule is the only one of COUNT=1",
			lines:  []string{"DTSTART:20250311T090000Z", "RRULE:FREQ=WEEKLY;BYDAY=MO,TH;COUNT=1"},
			before: date(2025, 3, 13, 9, 0), n: 1,
			end: date(2025, 3, 11, 9, 0),
		},
		{
			name:   "anchor off the rule with UNTIL",
			lines:  []string{"DTSTART:20250311T090000Z", "RRULE:FREQ=WEEKLY;BYDAY=MO,TH;UNTIL=20250317T090000Z"},
			before: date(2025, 3, 17, 9, 0), n: 2,
			end: date(2025, 3, 17, 9, 0),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, _ := testSeries(t, tc.lines)
			n, err := s.instancesBefore(tc.before)
			mustNoErr(t, err)
			if n != tc.n {
				t.Errorf("instancesBefore(%v) = %d; want %d", tc.before, n, tc.n)
			}
			end, err := s.ruleEnd()
			mustNoErr(t, err)
			if !end.Equal(tc.end) {
				t.Errorf("ruleEnd() = %v; want %v", end, tc.end)
			}
		})
	}
}

func TestTodoSeriesZoneKnown(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		start string
		want  bool
	}{
		{name: "utc", start: "DTSTART:20250310T090000Z", want: true},
		{name: "floating", start: "DTSTART:20250310T090000", want: true},
		{name: "all-day", start: "DTSTART;VALUE=DATE:20250310", want: true},
		{name: "iana", start: "DTSTART;TZID=Europe/Berlin:20250310T090000", want: true},
		{name: "prefixed", start: "DTSTART;TZID=/mozilla.org/20050126_1/Europe/Berlin:20250310T090000", want: true},
		{name: "windows", start: "DTSTART;TZID=W. Europe Standard Time:20250310T090000", want: true},
		{name: "unknown", start: "DTSTART;TZID=Unknown Standard Time:20250310T090000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, _ := testSeries(t, []string{tc.start, "RRULE:FREQ=WEEKLY"})
			if got := s.zoneKnown(); got != tc.want {
				t.Errorf("zoneKnown() = %v; want %v", got, tc.want)
			}
		})
	}
}

func TestTodoSeriesCurrent(t *testing.T) {
	t.Parallel()
	mar := func(d, h int) *time.Time { return ptr(date(2025, 3, d, h, 0)) }
	for _, tc := range []struct {
		name  string
		comps [][]string
		cur   todoOcc
		next  *todoOcc
	}{
		{
			name: "every occurrence done",
			comps: [][]string{
				{"DTSTART:20250310T090000Z", "RRULE:FREQ=DAILY;COUNT=2"},
				{"RECURRENCE-ID:20250310T090000Z", "STATUS:COMPLETED"},
				{"RECURRENCE-ID:20250311T090000Z", "STATUS:COMPLETED"},
			},
			cur: todoOcc{rid: *mar(11, 9), start: mar(11, 9), done: true},
		},
		{
			name: "override due",
			comps: [][]string{
				{"DTSTART:20250310T090000Z", "DUE:20250310T110000Z", "RRULE:FREQ=DAILY"},
				{"RECURRENCE-ID:20250310T090000Z", "DUE:20250310T180000Z"},
			},
			cur:  todoOcc{rid: *mar(10, 9), start: mar(10, 9), due: mar(10, 18)},
			next: &todoOcc{rid: *mar(11, 9), start: mar(11, 9), due: mar(11, 11)},
		},
		{
			name: "moved override keeps its length",
			comps: [][]string{
				{"DTSTART:20250310T090000Z", "DUE:20250310T110000Z", "RRULE:FREQ=DAILY"},
				{"RECURRENCE-ID:20250310T090000Z", "DTSTART:20250310T150000Z"},
			},
			cur:  todoOcc{rid: *mar(10, 9), start: mar(10, 15), due: mar(10, 17)},
			next: &todoOcc{rid: *mar(11, 9), start: mar(11, 9), due: mar(11, 11)},
		},
		{
			name:  "duration",
			comps: [][]string{{"DTSTART:20250310T090000Z", "DURATION:PT2H", "RRULE:FREQ=DAILY"}},
			cur:   todoOcc{rid: *mar(10, 9), start: mar(10, 9), due: mar(10, 11)},
			next:  &todoOcc{rid: *mar(11, 9), start: mar(11, 9), due: mar(11, 11)},
		},
		{
			name:  "anchored on due",
			comps: [][]string{{"DUE:20250310T090000Z", "RRULE:FREQ=DAILY"}},
			cur:   todoOcc{rid: *mar(10, 9), due: mar(10, 9)},
			next:  &todoOcc{rid: *mar(11, 9), due: mar(11, 9)},
		},
		{
			// Summer time starts on 30 Mar 2025: 09:00 in Berlin moves from 08:00 to 07:00 UTC.
			name: "wall clock across dst",
			comps: [][]string{{
				"DTSTART;TZID=Europe/Berlin:20250329T090000", "DUE;TZID=Europe/Berlin:20250329T100000",
				"RRULE:FREQ=DAILY",
			}},
			cur:  todoOcc{rid: *mar(29, 8), start: mar(29, 8), due: mar(29, 9)},
			next: &todoOcc{rid: *mar(30, 7), start: mar(30, 7), due: mar(30, 8)},
		},
		{
			name:  "no occurrence left",
			comps: [][]string{{"DTSTART:20250310T090000Z", "RRULE:FREQ=DAILY;COUNT=1", "EXDATE:20250310T090000Z"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, _ := testSeries(t, tc.comps...)
			cur, next, err := s.current()
			mustNoErr(t, err)
			checkOcc(t, "cur", cur, tc.cur)
			switch {
			case next == nil || tc.next == nil:
				if next != tc.next {
					t.Errorf("next = %+v; want %+v", next, tc.next)
				}
			default:
				checkOcc(t, "next", *next, *tc.next)
			}
		})
	}
}

// TestOccurrenceWithoutOwnStart checks the start Lucid reads for an override
// of a series with a start, the override without a DTSTART of its own
// (FR-16, FR-17): its RECURRENCE-ID, or its own DUE, with that due's value
// type, where the due lies before it, so that its start never comes after
// its due; a due of the other value type lies before it by its date, as a
// RECURRENCE-ID of that type does (A-11). An override with a DTSTART of its
// own, and one of a series without a start, read as they are written.
func TestOccurrenceWithoutOwnStart(t *testing.T) {
	t.Parallel()
	timed := []string{"DTSTART:20261005T080000Z", "DUE:20261005T090000Z", "RRULE:FREQ=WEEKLY;BYDAY=MO,TH"}
	rid := date(2026, 10, 12, 9, 0)
	for _, tc := range []struct {
		name             string
		master, override []string
		rid              time.Time // rid where zero
		start, due       *time.Time
		startAllDay      bool
		dueAllDay        bool
	}{
		{
			name: "a due before its RECURRENCE-ID: from that due", master: timed,
			override: []string{"RECURRENCE-ID:20261012T090000Z", "DUE:20261012T083000Z"},
			start:    ptr(date(2026, 10, 12, 8, 30)), due: ptr(date(2026, 10, 12, 8, 30)),
		},
		{
			name: "a due after its RECURRENCE-ID: from it", master: timed,
			override: []string{"RECURRENCE-ID:20261012T090000Z", "DUE:20261012T093000Z"},
			start:    &rid, due: ptr(date(2026, 10, 12, 9, 30)),
		},
		{
			name: "a due on its RECURRENCE-ID", master: timed,
			override: []string{"RECURRENCE-ID:20261012T090000Z", "DUE:20261012T090000Z"},
			start:    &rid, due: &rid,
		},
		{
			name: "a date due on its RECURRENCE-ID's date: from it", master: timed,
			override: []string{"RECURRENCE-ID:20261012T090000Z", "DUE;VALUE=DATE:20261012"},
			start:    &rid, due: ptr(date(2026, 10, 12, 0, 0)), dueAllDay: true,
		},
		{
			name: "a date due on a date before: from that date", master: timed,
			override: []string{"RECURRENCE-ID:20261012T090000Z", "DUE;VALUE=DATE:20261011"},
			start:    ptr(date(2026, 10, 11, 0, 0)), startAllDay: true, due: ptr(date(2026, 10, 11, 0, 0)), dueAllDay: true,
		},
		{
			name:     "a timed due on the date before an all-day RECURRENCE-ID: from that due",
			master:   []string{"DTSTART;VALUE=DATE:20261005", "DUE;VALUE=DATE:20261005", "RRULE:FREQ=WEEKLY;BYDAY=MO,TH"},
			override: []string{"RECURRENCE-ID;VALUE=DATE:20261012", "DUE:20261011T230000Z"},
			rid:      date(2026, 10, 12, 0, 0),
			start:    ptr(date(2026, 10, 11, 23, 0)), due: ptr(date(2026, 10, 11, 23, 0)),
		},
		{
			name: "a start of its own after its due stays", master: timed,
			override: []string{"RECURRENCE-ID:20261012T090000Z", "DTSTART:20261012T091500Z", "DUE:20261012T083000Z"},
			start:    ptr(date(2026, 10, 12, 9, 15)), due: ptr(date(2026, 10, 12, 8, 30)),
		},
		{
			name: "no due of its own: the series' length", master: timed,
			override: []string{"RECURRENCE-ID:20261012T090000Z", "SUMMARY:Own"},
			start:    &rid, due: ptr(date(2026, 10, 12, 10, 0)),
		},
		{
			name:     "a series without a start",
			master:   []string{"DUE:20261005T090000Z", "RRULE:FREQ=WEEKLY;BYDAY=MO,TH"},
			override: []string{"RECURRENCE-ID:20261012T090000Z", "DUE:20261012T083000Z"},
			due:      ptr(date(2026, 10, 12, 8, 30)),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, _ := testSeries(t, tc.master, tc.override)
			at := tc.rid
			if at.IsZero() {
				at = rid
			}
			occ, ok := s.occurrence(at)
			if !ok {
				t.Fatalf("no occurrence at %v", at)
			}
			checkOcc(t, "occurrence", occ, todoOcc{rid: at, start: tc.start, due: tc.due})
			if occ.startAllDay != tc.startAllDay || occ.dueAllDay != tc.dueAllDay {
				t.Errorf("all-day start %v, due %v; want %v, %v", occ.startAllDay, occ.dueAllDay, tc.startAllDay, tc.dueAllDay)
			}
		})
	}
}

func TestTodoSeriesErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		lines []string
		start *time.Time
	}{
		{name: "invalid rule", lines: []string{"DTSTART:20250310T090000Z", "RRULE:FREQ=DAILY;BYDAY=XX"}, start: ptr(date(2025, 3, 10, 9, 0))},
		{name: "no date", lines: []string{"RRULE:FREQ=DAILY"}},
		{
			// Rolling cannot keep an RDATE off the rule without shifting it (FR-17).
			name:  "rdate",
			lines: []string{"DTSTART:20250310T090000Z", "RRULE:FREQ=WEEKLY", "RDATE:20250312T090000Z"},
			start: ptr(date(2025, 3, 10, 9, 0)),
		},
		{
			// The pending occurrence lies beyond maxRRuleIterations minutes.
			name:  "iteration cap",
			lines: []string{"DTSTART:20250101T000000Z", "RRULE:FREQ=MINUTELY", "X-KDE-LIBKCAL-DTRECURRENCE:20260101T000000Z"},
			start: ptr(date(2025, 1, 1, 0, 0)),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, cal := testSeries(t, tc.lines)
			if _, _, err := s.current(); err == nil {
				t.Error("current() succeeded; want an error")
			}
			if err := s.walk(time.Time{}, func(todoOcc) bool { return true }); err == nil {
				t.Error("walk() succeeded; want an error")
			}
			got := todoFromObject(calObject{path: "/c/s.ics", cal: cal}, objRef{id: "id", calendarID: "c"}, s.master)
			if !got.Recurring || !got.RuleUnsupported || got.Next != nil || !sameTime(got.Start, tc.start) {
				t.Errorf("todo = %+v; want a recurring todo with an unsupported rule at its raw start %v", got, tc.start)
			}
		})
	}
}

// A move refused after it was applied, because it put a repeat on one
// another app changed, leaves the calendar as it was, a VTIMEZONE it added
// included (FR-17).
func TestRefusedMoveLeavesCalendar(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		comps [][]string
		start time.Time
	}{
		{
			// Monday to the Thursday before, which another app completed.
			name: "the moved repeat",
			comps: [][]string{
				{"DTSTART;TZID=Europe/Berlin:20250306T090000", "RRULE:FREQ=WEEKLY;BYDAY=MO,TH", "EXDATE;TZID=Europe/Berlin:20250313T090000"},
				{"RECURRENCE-ID;TZID=Europe/Berlin:20250306T090000", "STATUS:COMPLETED"},
			},
			start: date(2025, 3, 6, 8, 0),
		},
		{
			// The repeat off the rule onto the completed 9th.
			name: "a repeat off the rule",
			comps: [][]string{
				{"DTSTART:20250309T090000Z", "RRULE:FREQ=WEEKLY"},
				{"RECURRENCE-ID:20250309T090000Z", "STATUS:COMPLETED"},
				{"RECURRENCE-ID:20250310T090000Z", "DTSTART:20250312T090000Z"},
			},
			start: date(2025, 3, 11, 9, 0),
		},
		{
			// The last repeat onto the completed 17th.
			name: "the last repeat",
			comps: [][]string{
				{"DTSTART:20250310T090000Z", "RRULE:FREQ=WEEKLY;COUNT=3", "EXDATE:20250317T090000Z,20250331T090000Z"},
				{"RECURRENCE-ID:20250324T090000Z", "STATUS:COMPLETED"},
			},
			start: date(2025, 3, 24, 9, 0),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, cal := testSeries(t, tc.comps...)
			before := encodeCal(t, cal)
			err := s.move(cal, "NEEDS-ACTION", domain.TodoInput{Start: &tc.start, Timezone: ptr("Europe/Berlin")})
			mustErr(t, err, errMoveOntoRepeat)
			if after := encodeCal(t, cal); after != before {
				t.Errorf("calendar after the refused move:\n%s\nwant it as it was:\n%s", after, before)
			}
		})
	}
}

// moveShownCase is a series whose current repeat another app shows away from
// its RECURRENCE-ID, saved with the dates start and due (none where zero)
// with "all", naming the zone tz (none where empty), and what the series
// stores and lists from 1 March to 1 April 2025 afterwards (FR-17, FR-18).
type moveShownCase struct {
	name       string
	master     []string
	overrides  [][]string
	start, due time.Time
	allDay     bool
	tz         string
	stored     []string
	lacks      []string
	next       time.Time
	nextAllDay bool
	dates      []time.Time
	states     []string
}

// checkMoveShown saves the current repeat of the series of tc with tc's
// dates and zone, and checks the outcome.
func checkMoveShown(t *testing.T, tc moveShownCase) {
	t.Helper()
	e := newEnv(t, caldavtest.Options{})
	id := seedSeries(t, e, tc.master, tc.overrides...)
	f := listedTodo(t, e, id)
	in := editInput(&f)
	in.Start, in.Due, in.StartAllDay, in.DueAllDay = &tc.start, nil, tc.allDay, tc.allDay
	if !tc.due.IsZero() {
		in.Due = &tc.due
	}
	if tc.tz != "" {
		in.Timezone = ptr(tc.tz)
	}
	got, _, err := e.svc.UpdateTodo(t.Context(), id, f.ETag, in)
	mustNoErr(t, err)
	if !sameTime(got.Start, &tc.start) || got.StartAllDay != tc.allDay || got.Next == nil ||
		!sameTime(got.Next.Start, &tc.next) || got.Next.StartAllDay != tc.nextAllDay {
		t.Errorf("saved series = %+v, next %+v; want the repeat at %v, then %v", got, got.Next, tc.start, tc.next)
	}
	checkStored(t, "series", storedObject(t, e, id), tc.stored, tc.lacks)
	occs, err := e.svc.ListTodoOccurrences(t.Context(), e.cals["tasks"], date(2025, 3, 1, 0, 0), date(2025, 4, 1, 0, 0))
	mustNoErr(t, err)
	checkTodoOccurrences(t, occs, tc.dates, tc.states)
}

// A current repeat another app shows away from its RECURRENCE-ID, saved
// between all-day and timed with "all", changes the value type of the whole
// series, as a move of any current repeat does: the series takes the dates
// saved, moved from where the repeat is shown onto the rule's date, and
// every reference converts, earlier ones too, the overrides (RECURRENCE-ID,
// DTSTART, DUE), the EXDATEs and the UNTIL; a date gets the new time of day
// in the zone saved, and a time becomes its date (FR-17). A repeat whose
// override already has the other value type is no change of the series'
// type.
func TestMoveShownRetypes(t *testing.T) {
	t.Parallel()
	done, upcoming, current := domain.OccurrenceDone, domain.OccurrenceUpcoming, domain.OccurrenceCurrent
	timed := []string{
		"DTSTART:20250303T090000Z", "DUE:20250303T100000Z", "RRULE:FREQ=WEEKLY;BYDAY=MO;UNTIL=20250331T090000Z",
		"EXDATE:20250317T090000Z",
	}
	// Monday the 10th, shown on Wednesday the 12th; the 3rd is done.
	timedOverrides := [][]string{
		{"RECURRENCE-ID:20250303T090000Z", "STATUS:COMPLETED"},
		{"RECURRENCE-ID:20250310T090000Z", "DTSTART:20250312T090000Z", "DUE:20250312T100000Z", "SUMMARY:Moved"},
		{"RECURRENCE-ID:20250324T090000Z", "SUMMARY:Later"},
	}
	saved := moveShownCase{
		name:      "a timed series saved all-day on the day shown",
		master:    timed,
		overrides: timedOverrides,
		start:     date(2025, 3, 12, 0, 0), due: date(2025, 3, 12, 0, 0), allDay: true,
		stored: []string{
			"DTSTART;VALUE=DATE:20250310", "DUE;VALUE=DATE:20250310", "RRULE:FREQ=WEEKLY;BYDAY=MO;UNTIL=20250331\r\n",
			"EXDATE;VALUE=DATE:20250317", "RECURRENCE-ID;VALUE=DATE:20250303", "RECURRENCE-ID;VALUE=DATE:20250310",
			"DTSTART;VALUE=DATE:20250312", "DUE;VALUE=DATE:20250312", "RECURRENCE-ID;VALUE=DATE:20250324", "SUMMARY:Moved",
		},
		lacks:      []string{"T090000", "T100000"},
		next:       date(2025, 3, 24, 0, 0),
		nextAllDay: true,
		dates:      []time.Time{date(2025, 3, 3, 0, 0), date(2025, 3, 12, 0, 0), date(2025, 3, 24, 0, 0), date(2025, 3, 31, 0, 0)},
		states:     []string{done, current, upcoming, upcoming},
	}
	// Monday the 10th, shown on Wednesday the 12th, of an all-day series.
	dateShown := []string{"RECURRENCE-ID;VALUE=DATE:20250310", "DTSTART;VALUE=DATE:20250312", "SUMMARY:Moved"}
	// West of UTC, a date saved is the evening before in the zone saved
	// from: it counts as written.
	west := saved
	west.name, west.tz = "a timed series saved all-day on the day shown, west of UTC", "America/New_York"
	for _, tc := range []moveShownCase{
		saved,
		west,
		{
			// The days rotate by the day it moved, and the references move
			// by it, before they convert.
			name:      "a timed series saved all-day a day after the day shown",
			master:    timed,
			overrides: timedOverrides,
			start:     date(2025, 3, 13, 0, 0), due: date(2025, 3, 13, 0, 0), allDay: true,
			stored: []string{
				"DTSTART;VALUE=DATE:20250311", "DUE;VALUE=DATE:20250311", "BYDAY=TU", "UNTIL=20250401\r\n",
				"EXDATE;VALUE=DATE:20250318", "RECURRENCE-ID;VALUE=DATE:20250303", "RECURRENCE-ID;VALUE=DATE:20250311",
				"DTSTART;VALUE=DATE:20250313", "DUE;VALUE=DATE:20250313", "RECURRENCE-ID;VALUE=DATE:20250325",
			},
			lacks:      []string{"T090000", "T100000", "BYDAY=MO"},
			next:       date(2025, 3, 25, 0, 0),
			nextAllDay: true,
			dates:      []time.Time{date(2025, 3, 3, 0, 0), date(2025, 3, 13, 0, 0), date(2025, 3, 25, 0, 0)},
			states:     []string{done, current, upcoming},
		},
		{
			// 14:00 to 15:00 in Berlin, an hour ahead of UTC in March before
			// the 30th.
			name: "an all-day series saved timed on the day shown",
			tz:   "Europe/Berlin",
			master: []string{
				"DTSTART;VALUE=DATE:20250303", "DUE;VALUE=DATE:20250303", "RRULE:FREQ=WEEKLY;BYDAY=MO;UNTIL=20250324",
				"EXDATE;VALUE=DATE:20250317",
			},
			overrides: [][]string{
				{"RECURRENCE-ID;VALUE=DATE:20250303", "STATUS:COMPLETED"},
				{"RECURRENCE-ID;VALUE=DATE:20250310", "DTSTART;VALUE=DATE:20250312", "DUE;VALUE=DATE:20250312", "SUMMARY:Moved"},
				{"RECURRENCE-ID;VALUE=DATE:20250324", "SUMMARY:Later"},
			},
			start: date(2025, 3, 12, 13, 0), due: date(2025, 3, 12, 14, 0),
			stored: []string{
				"DTSTART;TZID=Europe/Berlin:20250310T140000", "DUE;TZID=Europe/Berlin:20250310T150000",
				"RRULE:FREQ=WEEKLY;BYDAY=MO;UNTIL=20250324T130000Z\r\n", "EXDATE;TZID=Europe/Berlin:20250317T140000",
				"RECURRENCE-ID;TZID=Europe/Berlin:20250303T140000", "RECURRENCE-ID;TZID=Europe/Berlin:20250310T140000",
				"DTSTART;TZID=Europe/Berlin:20250312T140000", "DUE;TZID=Europe/Berlin:20250312T150000",
				"RECURRENCE-ID;TZID=Europe/Berlin:20250324T140000", "BEGIN:VTIMEZONE",
			},
			lacks:  []string{"VALUE=DATE"},
			next:   date(2025, 3, 24, 13, 0),
			dates:  []time.Time{date(2025, 3, 3, 13, 0), date(2025, 3, 12, 13, 0), date(2025, 3, 24, 13, 0)},
			states: []string{done, current, upcoming},
		},
		{
			// Another app wrote the override with a DATE-TIME RECURRENCE-ID,
			// for the repeat on its date (A-11): it takes the new time on
			// that date, and stays the repeat's.
			name:   "an all-day series saved timed, its repeat's RECURRENCE-ID a time",
			tz:     "Europe/Berlin",
			master: []string{"DTSTART;VALUE=DATE:20250310", "RRULE:FREQ=WEEKLY;BYDAY=MO"},
			overrides: [][]string{
				{"RECURRENCE-ID:20250310T090000Z", "DTSTART;VALUE=DATE:20250312", "SUMMARY:Moved"},
			},
			start: date(2025, 3, 12, 13, 0),
			stored: []string{
				"DTSTART;TZID=Europe/Berlin:20250310T140000", "RECURRENCE-ID;TZID=Europe/Berlin:20250310T140000",
				"DTSTART;TZID=Europe/Berlin:20250312T140000", "SUMMARY:Moved",
			},
			lacks: []string{"VALUE=DATE", "T090000Z"},
			next:  date(2025, 3, 17, 13, 0),
			dates: []time.Time{
				date(2025, 3, 12, 13, 0), date(2025, 3, 17, 13, 0), date(2025, 3, 24, 13, 0), date(2025, 3, 31, 12, 0),
			},
			states: []string{current, upcoming, upcoming, upcoming},
		},
		{
			// 08:00 on Wednesday in Tokyo is Tuesday in UTC: the series keeps
			// its Mondays.
			name:      "an all-day series saved timed far east of UTC",
			master:    []string{"DTSTART;VALUE=DATE:20250310", "RRULE:FREQ=WEEKLY;BYDAY=MO"},
			overrides: [][]string{dateShown},
			start:     date(2025, 3, 11, 23, 0),
			tz:        "Asia/Tokyo",
			stored: []string{
				"DTSTART;TZID=Asia/Tokyo:20250310T080000", "RRULE:FREQ=WEEKLY;BYDAY=MO\r\n",
				"RECURRENCE-ID;TZID=Asia/Tokyo:20250310T080000", "DTSTART;TZID=Asia/Tokyo:20250312T080000",
			},
			lacks: []string{"VALUE=DATE", "BYDAY=SU"},
			next:  date(2025, 3, 16, 23, 0),
			dates: []time.Time{
				date(2025, 3, 11, 23, 0), date(2025, 3, 16, 23, 0), date(2025, 3, 23, 23, 0), date(2025, 3, 30, 23, 0),
			},
			states: []string{current, upcoming, upcoming, upcoming},
		},
		{
			// 20:00 on Wednesday in New York is Thursday in UTC.
			name:      "an all-day series saved timed far west of UTC",
			master:    []string{"DTSTART;VALUE=DATE:20250310", "RRULE:FREQ=WEEKLY;BYDAY=MO"},
			overrides: [][]string{dateShown},
			start:     date(2025, 3, 13, 0, 0),
			tz:        "America/New_York",
			stored: []string{
				"DTSTART;TZID=America/New_York:20250310T200000", "RRULE:FREQ=WEEKLY;BYDAY=MO\r\n",
				"RECURRENCE-ID;TZID=America/New_York:20250310T200000", "DTSTART;TZID=America/New_York:20250312T200000",
			},
			lacks:  []string{"VALUE=DATE", "BYDAY=TU"},
			next:   date(2025, 3, 18, 0, 0),
			dates:  []time.Time{date(2025, 3, 13, 0, 0), date(2025, 3, 18, 0, 0), date(2025, 3, 25, 0, 0)},
			states: []string{current, upcoming, upcoming},
		},
		{
			// Monday the 24th, shown on Monday the 31st, after Berlin went
			// to summer time on the 30th: the series starts at 14:00 on the
			// wall clock there too.
			name:      "an all-day series saved timed across a change of summer time",
			tz:        "Europe/Berlin",
			master:    []string{"DTSTART;VALUE=DATE:20250324", "RRULE:FREQ=WEEKLY;BYDAY=MO"},
			overrides: [][]string{{"RECURRENCE-ID;VALUE=DATE:20250324", "DTSTART;VALUE=DATE:20250331"}},
			start:     date(2025, 3, 31, 12, 0),
			stored: []string{
				"DTSTART;TZID=Europe/Berlin:20250324T140000", "RECURRENCE-ID;TZID=Europe/Berlin:20250324T140000",
				"DTSTART;TZID=Europe/Berlin:20250331T140000",
			},
			lacks:  []string{"VALUE=DATE", "DUE"},
			next:   date(2025, 3, 31, 12, 0),
			dates:  []time.Time{date(2025, 3, 31, 12, 0), date(2025, 3, 31, 12, 0)},
			states: []string{current, upcoming},
		},
		{
			// Monday the 10th lies off a rule from Sunday the 9th, which is
			// excluded: the rule's date the series moves from, and its
			// EXDATE stays there, converted.
			name:      "a repeat off the rule saved all-day on the day shown",
			master:    []string{"DTSTART:20250309T090000Z", "RRULE:FREQ=WEEKLY", "EXDATE:20250309T090000Z"},
			overrides: [][]string{{"RECURRENCE-ID:20250310T090000Z", "DTSTART:20250312T090000Z"}},
			start:     date(2025, 3, 12, 0, 0), allDay: true,
			stored: []string{
				"DTSTART;VALUE=DATE:20250309", "RRULE:FREQ=WEEKLY\r\n", "EXDATE;VALUE=DATE:20250309",
				"RECURRENCE-ID;VALUE=DATE:20250310", "DTSTART;VALUE=DATE:20250312",
			},
			lacks:      []string{"T090000", "DUE"},
			next:       date(2025, 3, 16, 0, 0),
			nextAllDay: true,
			dates:      []time.Time{date(2025, 3, 12, 0, 0), date(2025, 3, 16, 0, 0), date(2025, 3, 23, 0, 0), date(2025, 3, 30, 0, 0)},
			states:     []string{current, upcoming, upcoming, upcoming},
		},
		{
			// Another app made the repeat all-day: saved timed on its day,
			// it takes the series' value type, which stays as it is.
			name:   "a repeat of the other value type saved in the series' own",
			master: []string{"DTSTART:20250310T090000Z", "DUE:20250310T100000Z", "RRULE:FREQ=WEEKLY;BYDAY=MO"},
			overrides: [][]string{
				{"RECURRENCE-ID:20250310T090000Z", "DTSTART;VALUE=DATE:20250312", "DUE;VALUE=DATE:20250312"},
			},
			start: date(2025, 3, 12, 13, 0), due: date(2025, 3, 12, 14, 0),
			stored: []string{
				"DTSTART:20250310T090000Z", "DUE:20250310T100000Z", "RRULE:FREQ=WEEKLY;BYDAY=MO\r\n",
				"RECURRENCE-ID:20250310T090000Z", "DTSTART:20250312T130000Z", "DUE:20250312T140000Z",
			},
			lacks: []string{"VALUE=DATE"},
			next:  date(2025, 3, 17, 9, 0),
			dates: []time.Time{
				date(2025, 3, 12, 13, 0), date(2025, 3, 17, 9, 0), date(2025, 3, 24, 9, 0), date(2025, 3, 31, 9, 0),
			},
			states: []string{current, upcoming, upcoming, upcoming},
		},
		{
			// Dragged a day later, all-day as another app made it: the
			// series moves by that day and stays timed.
			name:   "a repeat of the other value type moved a day keeps the series' type",
			master: []string{"DTSTART:20250310T090000Z", "DUE:20250310T100000Z", "RRULE:FREQ=WEEKLY;BYDAY=MO"},
			overrides: [][]string{
				{"RECURRENCE-ID:20250310T090000Z", "DTSTART;VALUE=DATE:20250312", "DUE;VALUE=DATE:20250312"},
			},
			start: date(2025, 3, 13, 0, 0), due: date(2025, 3, 13, 0, 0), allDay: true,
			stored: []string{
				"DTSTART:20250311T090000Z", "DUE:20250311T100000Z", "RRULE:FREQ=WEEKLY;BYDAY=TU\r\n",
				"RECURRENCE-ID:20250311T090000Z", "DTSTART;VALUE=DATE:20250313", "DUE;VALUE=DATE:20250313",
			},
			lacks:  []string{"BYDAY=MO", "RECURRENCE-ID;VALUE=DATE"},
			next:   date(2025, 3, 18, 9, 0),
			dates:  []time.Time{date(2025, 3, 13, 0, 0), date(2025, 3, 18, 9, 0), date(2025, 3, 25, 9, 0)},
			states: []string{current, upcoming, upcoming},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			checkMoveShown(t, tc)
		})
	}
}

// The current repeat of an all-day series saved timed at its own date, as
// move moves it, converts the references like a repeat shown elsewhere
// does: an EXDATE and an override's RECURRENCE-ID another app wrote with a
// time, for the repeat on their date (A-11), take the new time on that
// date, and keep excluding and changing that repeat; and the series keeps
// its days far from UTC, counted on the wall clock of the zone it takes
// (FR-17).
// TestMoveAtSkippedTime saves the current repeat of task series around the
// night Berlin skips 02:00 to 03:00, 2025-03-30 (#8, FR-17, FR-18). A
// repeat at 02:30 shows at 03:30; the series moves from its own 02:30, as
// its rule has that repeat, so a drag to 04:30 puts it and its EXDATEs at
// 04:30. A new DTSTART or a reference a move puts at 02:30 that night is
// written at 02:30, as computed, and the series keeps that time.
func TestMoveAtSkippedTime(t *testing.T) {
	t.Parallel()
	upcoming, current := domain.OccurrenceUpcoming, domain.OccurrenceCurrent
	for _, tc := range []moveShownCase{
		{
			name:   "from the repeat at a skipped time",
			master: []string{"DTSTART;TZID=Europe/Berlin:20250330T023000", "RRULE:FREQ=DAILY", "EXDATE;TZID=Europe/Berlin:20250331T023000"},
			start:  date(2025, 3, 30, 2, 30),
			stored: []string{"DTSTART;TZID=Europe/Berlin:20250330T043000", "EXDATE;TZID=Europe/Berlin:20250331T043000"},
			lacks:  []string{"T033000"},
			next:   date(2025, 4, 1, 2, 30),
			dates:  []time.Time{date(2025, 3, 30, 2, 30)},
			states: []string{current},
		},
		{
			// Shown on Friday at 05:00, saved on Sunday at 06:00: two days and
			// an hour later, from 01:30 to 02:30 on Sunday.
			name:      "a repeat shown elsewhere moves the series onto a skipped time",
			master:    []string{"DTSTART;TZID=Europe/Berlin:20250328T013000", "RRULE:FREQ=DAILY"},
			overrides: [][]string{{"RECURRENCE-ID;TZID=Europe/Berlin:20250328T013000", "DTSTART;TZID=Europe/Berlin:20250328T050000", "SUMMARY:Moved"}},
			start:     date(2025, 3, 30, 4, 0),
			stored:    []string{"DTSTART;TZID=Europe/Berlin:20250330T023000", "RECURRENCE-ID;TZID=Europe/Berlin:20250330T023000"},
			lacks:     []string{"T033000"},
			next:      date(2025, 3, 31, 0, 30),
			dates:     []time.Time{date(2025, 3, 30, 4, 0), date(2025, 3, 31, 0, 30)},
			states:    []string{current, upcoming},
		},
		{
			name:   "dates made timed onto a skipped time",
			tz:     "Europe/Berlin",
			master: []string{"DTSTART;VALUE=DATE:20250323", "RRULE:FREQ=WEEKLY", "EXDATE;VALUE=DATE:20250330"},
			start:  date(2025, 3, 23, 1, 30),
			stored: []string{"DTSTART;TZID=Europe/Berlin:20250323T023000", "EXDATE;TZID=Europe/Berlin:20250330T023000"},
			lacks:  []string{"VALUE=DATE", "T033000"},
			next:   date(2025, 4, 6, 0, 30),
			dates:  []time.Time{date(2025, 3, 23, 1, 30)},
			states: []string{current},
		},
		{
			// Its start saved as shown, 03:30, the only time a browser can send
			// for it: the series keeps 02:30, and only its due changes.
			name:   "a due changed at the repeat at a skipped time",
			master: []string{"DTSTART;TZID=Europe/Berlin:20250330T023000", "DUE;TZID=Europe/Berlin:20250330T050000", "RRULE:FREQ=DAILY"},
			start:  date(2025, 3, 30, 1, 30),
			due:    date(2025, 3, 30, 4, 0),
			stored: []string{"DTSTART;TZID=Europe/Berlin:20250330T023000", "DUE;TZID=Europe/Berlin:20250330T060000"},
			lacks:  []string{"T033000"},
			next:   date(2025, 3, 31, 0, 30),
			dates:  []time.Time{date(2025, 3, 30, 1, 30), date(2025, 3, 31, 0, 30)},
			states: []string{current, upcoming},
		},
		{
			// Shown on Wednesday, saved on Friday at 02:30: two days later, from
			// Friday's repeat to Sunday, at 02:30.
			name:      "a dated repeat shown elsewhere made timed onto a skipped time",
			tz:        "Europe/Berlin",
			master:    []string{"DTSTART;VALUE=DATE:20250328", "RRULE:FREQ=WEEKLY"},
			overrides: [][]string{{"RECURRENCE-ID;VALUE=DATE:20250328", "DTSTART;VALUE=DATE:20250326", "SUMMARY:Shown"}},
			start:     date(2025, 3, 28, 1, 30),
			stored:    []string{"DTSTART;TZID=Europe/Berlin:20250330T023000", "RECURRENCE-ID;TZID=Europe/Berlin:20250330T023000"},
			lacks:     []string{"T033000"},
			next:      date(2025, 4, 6, 0, 30),
			dates:     []time.Time{date(2025, 3, 28, 1, 30)},
			states:    []string{current},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			checkMoveShown(t, tc)
		})
	}
}

// TestRuleChangedAtSkippedTime changes the rule of a daily Berlin task
// series at 02:30 from its repeat on the night Berlin skips that time, saved
// at the time it shows, 03:30: the series starts over there at 02:30 (#8,
// FR-17, FR-18).
func TestRuleChangedAtSkippedTime(t *testing.T) {
	t.Parallel()
	e := newEnv(t, caldavtest.Options{})
	id := seedSeries(t, e, []string{"DTSTART;TZID=Europe/Berlin:20250330T023000", "RRULE:FREQ=DAILY"})
	f := listedTodo(t, e, id)
	in := editInput(&f)
	in.RRule, in.RRuleOmitted, in.Timezone = "FREQ=DAILY;INTERVAL=2", false, ptr("Europe/Berlin")
	_, _, err := e.svc.UpdateTodo(t.Context(), id, f.ETag, in)
	mustNoErr(t, err)
	checkStored(t, "series", storedObject(t, e, id),
		[]string{"DTSTART;TZID=Europe/Berlin:20250330T023000", "RRULE:FREQ=DAILY;INTERVAL=2"}, []string{"T033000"})
}

// TestExcludeAtSkippedTime excludes the repeat of a daily Berlin task series
// at 02:30 on the night Berlin skips that time: its EXDATE takes 02:30, as
// the rule has that repeat (#8, FR-17).
func TestExcludeAtSkippedTime(t *testing.T) {
	t.Parallel()
	s, cal := testSeries(t, []string{"DTSTART;TZID=Europe/Berlin:20250327T023000", "RRULE:FREQ=DAILY"})
	s.exclude(cal, todoOcc{rid: date(2025, 3, 30, 1, 30)})
	if got, want := propLine(s.master, ical.PropExceptionDates), "EXDATE;TZID=Europe/Berlin:20250330T023000"; got != want {
		t.Errorf("EXDATE = %s; want %s", got, want)
	}
}

// TestDatesOnSkippedTime moves the dates of a save onto the night Berlin
// skips 02:00 to 03:00: the start keeps its 02:30 there as its wall clock,
// at the instant RFC 5545 section 3.3.5 reads it as (#8, FR-17, FR-18).
func TestDatesOnSkippedTime(t *testing.T) {
	t.Parallel()
	moved, at := datesOn(domain.TodoInput{Start: ptr(date(2025, 3, 28, 1, 30))}, date(2025, 3, 30, 0, 0), loadLocation("Europe/Berlin"), false)
	if !at.wall.Equal(date(2025, 3, 30, 2, 30)) || !at.t.Equal(date(2025, 3, 30, 1, 30)) || !sameTime(moved.Start, ptr(date(2025, 3, 30, 1, 30))) {
		t.Errorf("datesOn = %v, %+v; want the start at 02:30 Berlin time, 2025-03-30T01:30Z", moved.Start, at)
	}
}

func TestMoveRetypesDatedRefs(t *testing.T) {
	t.Parallel()
	upcoming, current := domain.OccurrenceUpcoming, domain.OccurrenceCurrent
	for _, tc := range []moveShownCase{
		{
			name:      "references with a time keep their repeats",
			tz:        "Europe/Berlin",
			master:    []string{"DTSTART;VALUE=DATE:20250310", "RRULE:FREQ=WEEKLY;BYDAY=MO", "EXDATE:20250317T090000Z"},
			overrides: [][]string{{"RECURRENCE-ID:20250324T090000Z", "SUMMARY:Later"}},
			start:     date(2025, 3, 10, 13, 0),
			stored: []string{
				"DTSTART;TZID=Europe/Berlin:20250310T140000", "EXDATE;TZID=Europe/Berlin:20250317T140000",
				"RECURRENCE-ID;TZID=Europe/Berlin:20250324T140000", "SUMMARY:Later",
			},
			lacks:  []string{"VALUE=DATE", "T090000Z"},
			next:   date(2025, 3, 24, 13, 0),
			dates:  []time.Time{date(2025, 3, 10, 13, 0), date(2025, 3, 24, 13, 0), date(2025, 3, 31, 12, 0)},
			states: []string{current, upcoming, upcoming},
		},
		{
			// 08:00 on Monday in Tokyo is Sunday in UTC.
			name:   "far east of UTC, the series keeps its days",
			master: []string{"DTSTART;VALUE=DATE:20250310", "RRULE:FREQ=WEEKLY;BYDAY=MO"},
			start:  date(2025, 3, 9, 23, 0),
			tz:     "Asia/Tokyo",
			stored: []string{"DTSTART;TZID=Asia/Tokyo:20250310T080000", "RRULE:FREQ=WEEKLY;BYDAY=MO\r\n"},
			lacks:  []string{"VALUE=DATE", "BYDAY=SU"},
			next:   date(2025, 3, 16, 23, 0),
			dates: []time.Time{
				date(2025, 3, 9, 23, 0), date(2025, 3, 16, 23, 0), date(2025, 3, 23, 23, 0), date(2025, 3, 30, 23, 0),
			},
			states: []string{current, upcoming, upcoming, upcoming},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			checkMoveShown(t, tc)
		})
	}
}

// A repeat whose override another app wrote with a DATE RECURRENCE-ID in a
// timed series, as for the repeat on that date (A-11), shown on another
// day, moves the series by the distance it moves from where it is shown, as
// one with a RECURRENCE-ID of the series' own value type does: from the
// rule's repeat on that date, the RECURRENCE-ID moving along by the change
// in date, in its own value type (FR-17).
func TestMoveShownDateRid(t *testing.T) {
	t.Parallel()
	upcoming, current := domain.OccurrenceUpcoming, domain.OccurrenceCurrent
	master := []string{"DTSTART:20250310T090000Z", "DUE:20250310T100000Z", "RRULE:FREQ=WEEKLY;BYDAY=MO"}
	// Monday the 10th, shown on Wednesday the 12th.
	shown := [][]string{{"RECURRENCE-ID;VALUE=DATE:20250310", "DTSTART:20250312T090000Z", "DUE:20250312T100000Z", "SUMMARY:Dated"}}
	for _, tc := range []moveShownCase{
		{
			name:  "an hour later",
			start: date(2025, 3, 12, 10, 0), due: date(2025, 3, 12, 11, 0),
			stored: []string{
				"DTSTART:20250310T100000Z", "DUE:20250310T110000Z", "RRULE:FREQ=WEEKLY;BYDAY=MO\r\n",
				"RECURRENCE-ID;VALUE=DATE:20250310", "DTSTART:20250312T100000Z", "DUE:20250312T110000Z", "SUMMARY:Dated",
			},
			lacks: []string{"T090000Z"},
			next:  date(2025, 3, 17, 10, 0),
			dates: []time.Time{
				date(2025, 3, 12, 10, 0), date(2025, 3, 17, 10, 0), date(2025, 3, 24, 10, 0), date(2025, 3, 31, 10, 0),
			},
			states: []string{current, upcoming, upcoming, upcoming},
		},
		{
			name:  "a day later",
			start: date(2025, 3, 13, 9, 0), due: date(2025, 3, 13, 10, 0),
			stored: []string{
				"DTSTART:20250311T090000Z", "DUE:20250311T100000Z", "RRULE:FREQ=WEEKLY;BYDAY=TU\r\n",
				"RECURRENCE-ID;VALUE=DATE:20250311", "DTSTART:20250313T090000Z", "DUE:20250313T100000Z", "SUMMARY:Dated",
			},
			lacks:  []string{"BYDAY=MO", "20250310", "20250312"},
			next:   date(2025, 3, 18, 9, 0),
			dates:  []time.Time{date(2025, 3, 13, 9, 0), date(2025, 3, 18, 9, 0), date(2025, 3, 25, 9, 0)},
			states: []string{current, upcoming, upcoming},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tc.master, tc.overrides = master, shown
			checkMoveShown(t, tc)
		})
	}
}

// TestUpdateTodoSeriesRuleKeepsZone checks that a task series whose rule
// changes without a zone stays in the zone it is written in, its DTSTART,
// written next to a DUE it recurs on, too (FR-17, FR-18).
func TestUpdateTodoSeriesRuleKeepsZone(t *testing.T) {
	t.Parallel()
	e := newEnv(t, caldavtest.Options{})
	id, f := seedZoned(t, e, newYorkTimezone, "DUE;TZID=America/New_York:20261027T180000", "RRULE:FREQ=WEEKLY")
	_, _, err := e.svc.UpdateTodo(t.Context(), id, f.ETag, withRule(editInput(&f), "FREQ=WEEKLY;INTERVAL=2"))
	mustNoErr(t, err)
	checkStored(t, "series", storedObject(t, e, id), []string{
		"DTSTART;TZID=America/New_York:20261027T180000", "DUE;TZID=America/New_York:20261027T180000",
		"RRULE:FREQ=WEEKLY;INTERVAL=2\r\n", "TZID:America/New_York",
	}, []string{"DTSTART:2026", "DUE:2026"})
}

// TestUpdateTodoSeriesZoneChange checks that a task series saved from its
// current repeat into another zone moves there by its wall clock: the New
// York series at 18:00, entered at 18:00 Berlin time, is at 18:00 there on
// every date, its EXDATE too, in the new TZID, and New York's VTIMEZONE goes
// (FR-17, FR-18).
func TestUpdateTodoSeriesZoneChange(t *testing.T) {
	t.Parallel()
	e := newEnv(t, caldavtest.Options{})
	id, f := seedZoned(t, e, newYorkTimezone, "DUE;TZID=America/New_York:20261027T180000", "RRULE:FREQ=WEEKLY",
		"EXDATE;TZID=America/New_York:20261110T180000")
	in := editInput(&f)
	in.Due, in.Timezone = ptr(date(2026, 10, 27, 17, 0)), ptr("Europe/Berlin") // 18:00 in Berlin
	got, _, err := e.svc.UpdateTodo(t.Context(), id, f.ETag, in)
	mustNoErr(t, err)
	checkStored(t, "series", storedObject(t, e, id), []string{
		"DTSTART;TZID=Europe/Berlin:20261027T180000", "DUE;TZID=Europe/Berlin:20261027T180000", "RRULE:FREQ=WEEKLY\r\n",
		"EXDATE;TZID=Europe/Berlin:20261110T180000", "TZID:Europe/Berlin",
	}, []string{"America/New_York"})
	if got.Timezone != "Europe/Berlin" || !sameTime(got.Due, in.Due) {
		t.Errorf("series = %+v; want it due at 17:00Z in Europe/Berlin", got)
	}
	occs, err := e.svc.ListTodoOccurrences(t.Context(), e.cals["tasks"], date(2026, 10, 20, 0, 0), date(2026, 11, 20, 0, 0))
	mustNoErr(t, err)
	checkTodoOccurrences(t, occs,
		[]time.Time{date(2026, 10, 27, 17, 0), date(2026, 11, 3, 17, 0), date(2026, 11, 17, 17, 0)},
		[]string{domain.OccurrenceCurrent, domain.OccurrenceUpcoming, domain.OccurrenceUpcoming})
}

// TestUpdateTodoSeriesZoneChangeCarriesUntil checks that a UTC UNTIL moves
// with a task series moved into another zone, on its wall clock: the Berlin
// series at 18:00 until 11-24, moved to 18:00 in New York, ends at 18:00
// there on 11-24, 23:00Z, so it keeps its four repeats (FR-17, FR-18).
func TestUpdateTodoSeriesZoneChangeCarriesUntil(t *testing.T) {
	t.Parallel()
	e := newEnv(t, caldavtest.Options{})
	id, f := seedZoned(t, e, berlinTimezone, "DUE;TZID=Europe/Berlin:20261103T180000", "RRULE:FREQ=WEEKLY;UNTIL=20261124T170000Z")
	in := editInput(&f)
	in.Due, in.Timezone = ptr(date(2026, 11, 3, 23, 0)), ptr("America/New_York") // 18:00 in New York
	_, _, err := e.svc.UpdateTodo(t.Context(), id, f.ETag, in)
	mustNoErr(t, err)
	checkStored(t, "series", storedObject(t, e, id), []string{
		"DUE;TZID=America/New_York:20261103T180000", "RRULE:FREQ=WEEKLY;UNTIL=20261124T230000Z\r\n",
	}, []string{"Europe/Berlin"})
	occs, err := e.svc.ListTodoOccurrences(t.Context(), e.cals["tasks"], date(2026, 11, 1, 0, 0), date(2026, 12, 1, 0, 0))
	mustNoErr(t, err)
	upcoming := domain.OccurrenceUpcoming
	checkTodoOccurrences(t, occs,
		[]time.Time{date(2026, 11, 3, 23, 0), date(2026, 11, 10, 23, 0), date(2026, 11, 17, 23, 0), date(2026, 11, 24, 23, 0)},
		[]string{domain.OccurrenceCurrent, upcoming, upcoming, upcoming})
}

// TestUpdateTodoSeriesZoneChangeFromRepeatShownElsewhere checks that a zone
// change from a current repeat another app shows on another day moves the
// series from where it is shown, on New York's wall clock, to the time
// entered on Berlin's (FR-17, FR-18): Tuesday's repeat shown on Wednesday at
// 18:00, saved at 18:00 Berlin time, puts the series on Tuesdays at 18:00
// there, the repeat on Wednesday at 18:00 there. The later override and
// EXDATE move along in Berlin's TZID, and the completed repeat before keeps
// its instant, in that TZID too.
func TestUpdateTodoSeriesZoneChangeFromRepeatShownElsewhere(t *testing.T) {
	t.Parallel()
	e := newEnv(t, caldavtest.Options{})
	id := e.put(t, "tasks", "r.ics", slices.Concat(newYorkTimezone, []string{
		"BEGIN:VTODO", "UID:r", "DTSTAMP:20240101T000000Z", "SUMMARY:Call",
		"DTSTART;TZID=America/New_York:20261020T180000", "RRULE:FREQ=WEEKLY",
		"EXDATE;TZID=America/New_York:20261117T180000", "END:VTODO",
		"BEGIN:VTODO", "UID:r", "DTSTAMP:20240101T000000Z",
		"RECURRENCE-ID;TZID=America/New_York:20261020T180000", "STATUS:COMPLETED", "END:VTODO",
		"BEGIN:VTODO", "UID:r", "DTSTAMP:20240101T000000Z", "RECURRENCE-ID;TZID=America/New_York:20261027T180000",
		"DTSTART;TZID=America/New_York:20261028T180000", "SUMMARY:Moved", "END:VTODO",
		"BEGIN:VTODO", "UID:r", "DTSTAMP:20240101T000000Z",
		"RECURRENCE-ID;TZID=America/New_York:20261110T180000", "SUMMARY:Later", "END:VTODO",
	})...)
	f := listedTodo(t, e, id)
	if !sameTime(f.Start, ptr(date(2026, 10, 28, 22, 0))) {
		t.Fatalf("listed series = %+v; want its current repeat shown on 10-28 at 22:00Z", f)
	}
	in := editInput(&f)
	in.Start, in.Timezone = ptr(date(2026, 10, 28, 17, 0)), ptr("Europe/Berlin") // 18:00 in Berlin
	got, _, err := e.svc.UpdateTodo(t.Context(), id, f.ETag, in)
	mustNoErr(t, err)
	checkStored(t, "series", storedObject(t, e, id), []string{
		"DTSTART;TZID=Europe/Berlin:20261027T180000", "RRULE:FREQ=WEEKLY\r\n", "EXDATE;TZID=Europe/Berlin:20261117T180000",
		"RECURRENCE-ID;TZID=Europe/Berlin:20261021T000000",
		"RECURRENCE-ID;TZID=Europe/Berlin:20261027T180000", "DTSTART;TZID=Europe/Berlin:20261028T180000",
		"RECURRENCE-ID;TZID=Europe/Berlin:20261110T180000", "TZID:Europe/Berlin",
	}, []string{"America/New_York"})
	if !sameTime(got.Start, in.Start) || got.Timezone != "Europe/Berlin" {
		t.Errorf("series = %+v; want its repeat at 17:00Z in Europe/Berlin", got)
	}
	occs, err := e.svc.ListTodoOccurrences(t.Context(), e.cals["tasks"], date(2026, 10, 15, 0, 0), date(2026, 11, 25, 0, 0))
	mustNoErr(t, err)
	upcoming := domain.OccurrenceUpcoming
	checkTodoOccurrences(t, occs, []time.Time{
		date(2026, 10, 20, 22, 0), date(2026, 10, 28, 17, 0), date(2026, 11, 3, 17, 0), date(2026, 11, 10, 17, 0),
		date(2026, 11, 24, 17, 0),
	}, []string{domain.OccurrenceDone, domain.OccurrenceCurrent, upcoming, upcoming, upcoming})
}

// TestUpdateTodoSeriesNewRuleZoneChange checks that a new rule saved into
// another zone starts the series over at the dates entered, in that zone,
// and that the completed repeat it keeps as history takes the new TZID at
// its instant while keeping its own dates (FR-17, FR-18).
func TestUpdateTodoSeriesNewRuleZoneChange(t *testing.T) {
	t.Parallel()
	e := newEnv(t, caldavtest.Options{})
	id := e.put(t, "tasks", "r.ics", slices.Concat(newYorkTimezone, []string{
		"BEGIN:VTODO", "UID:r", "DTSTAMP:20240101T000000Z", "SUMMARY:Call",
		"DTSTART;TZID=America/New_York:20261020T180000", "RRULE:FREQ=WEEKLY", "END:VTODO",
		"BEGIN:VTODO", "UID:r", "DTSTAMP:20240101T000000Z", "RECURRENCE-ID;TZID=America/New_York:20261020T180000",
		"DTSTART;TZID=America/New_York:20261020T180000", "STATUS:COMPLETED", "END:VTODO",
	})...)
	f := listedTodo(t, e, id)
	in := withRule(editInput(&f), "FREQ=WEEKLY;INTERVAL=2")
	in.Start, in.Timezone = ptr(date(2026, 10, 27, 17, 0)), ptr("Europe/Berlin") // 18:00 in Berlin
	_, _, err := e.svc.UpdateTodo(t.Context(), id, f.ETag, in)
	mustNoErr(t, err)
	checkStored(t, "series", storedObject(t, e, id), []string{
		"DTSTART;TZID=Europe/Berlin:20261027T180000", "RRULE:FREQ=WEEKLY;INTERVAL=2\r\n",
		"RECURRENCE-ID;TZID=Europe/Berlin:20261021T000000", "DTSTART;TZID=America/New_York:20261020T180000",
		"TZID:Europe/Berlin", "TZID:America/New_York",
	}, []string{"RECURRENCE-ID;TZID=America/New_York"})
	occs, err := e.svc.ListTodoOccurrences(t.Context(), e.cals["tasks"], date(2026, 10, 15, 0, 0), date(2026, 11, 20, 0, 0))
	mustNoErr(t, err)
	checkTodoOccurrences(t, occs,
		[]time.Time{date(2026, 10, 20, 22, 0), date(2026, 10, 27, 17, 0), date(2026, 11, 10, 17, 0)},
		[]string{domain.OccurrenceDone, domain.OccurrenceCurrent, domain.OccurrenceUpcoming})
}

// TestUpdateTodoSeriesZoneChangeWritesUntilInUTC checks that a floating task
// series moved into a zone gets its floating UNTIL in UTC, at its wall clock
// moved into that zone, as RFC 5545 section 3.3.10 wants next to a DTSTART
// with a TZID, and keeps its four repeats (FR-17, FR-18).
func TestUpdateTodoSeriesZoneChangeWritesUntilInUTC(t *testing.T) {
	t.Parallel()
	e := newEnv(t, caldavtest.Options{})
	id := seedSeries(t, e, []string{"DTSTART:20261102T090000", "RRULE:FREQ=WEEKLY;UNTIL=20261123T090000"})
	f := listedTodo(t, e, id)
	in := editInput(&f)
	in.Start, in.Timezone = ptr(date(2026, 11, 2, 8, 0)), ptr("Europe/Berlin") // 09:00 in Berlin
	_, _, err := e.svc.UpdateTodo(t.Context(), id, f.ETag, in)
	mustNoErr(t, err)
	checkStored(t, "series", storedObject(t, e, id),
		[]string{"DTSTART;TZID=Europe/Berlin:20261102T090000", "RRULE:FREQ=WEEKLY;UNTIL=20261123T080000Z\r\n"}, nil)
	occs, err := e.svc.ListTodoOccurrences(t.Context(), e.cals["tasks"], date(2026, 11, 1, 0, 0), date(2026, 12, 1, 0, 0))
	mustNoErr(t, err)
	upcoming := domain.OccurrenceUpcoming
	checkTodoOccurrences(t, occs,
		[]time.Time{date(2026, 11, 2, 8, 0), date(2026, 11, 9, 8, 0), date(2026, 11, 16, 8, 0), date(2026, 11, 23, 8, 0)},
		[]string{domain.OccurrenceCurrent, upcoming, upcoming, upcoming})
}

// TestUpdateTodoSeriesDueZone checks that a zone named for a task series'
// due alone writes DUE in it, at its instant, and leaves the series in its
// zone (FR-17, FR-18).
func TestUpdateTodoSeriesDueZone(t *testing.T) {
	t.Parallel()
	e := newEnv(t, caldavtest.Options{})
	id, f := seedZoned(t, e, berlinTimezone,
		"DTSTART;TZID=Europe/Berlin:20261027T100000", "DUE;TZID=Europe/Berlin:20261027T180000", "RRULE:FREQ=WEEKLY")
	in := editInput(&f)
	in.DueTimezone = ptr("America/New_York")
	got, _, err := e.svc.UpdateTodo(t.Context(), id, f.ETag, in)
	mustNoErr(t, err)
	checkStored(t, "series", storedObject(t, e, id), []string{
		"DTSTART;TZID=Europe/Berlin:20261027T100000", "DUE;TZID=America/New_York:20261027T130000",
		"TZID:Europe/Berlin", "TZID:America/New_York",
	}, nil)
	if got.Timezone != "Europe/Berlin" || got.DueTimezone != "America/New_York" || !sameTime(got.Due, f.Due) ||
		!sameNext(got.Next, &domain.TodoDates{Start: ptr(date(2026, 11, 3, 9, 0)), Due: ptr(date(2026, 11, 3, 17, 0))}) {
		t.Errorf("series = %+v, next %+v; want it as it was, due in America/New_York", got, got.Next)
	}
}

// TestUpdateTodoSeriesDueZoneKeepsRepeats checks that a zone named for the
// due alone of a task series writes the series' DUE in it, at its instant,
// and moves nothing: the current repeat's override, at its RECURRENCE-ID or
// showing the repeat on another day, keeps its own dates and its note, and
// the COUNT stays (FR-17, FR-18).
func TestUpdateTodoSeriesDueZoneKeepsRepeats(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		override []string
		shown    time.Time // the current repeat's due as listed
	}{
		{
			name:     "an override at its RECURRENCE-ID",
			override: []string{"DUE;TZID=Europe/Berlin:20261027T200000"},
			shown:    date(2026, 10, 27, 19, 0),
		},
		{
			name:     "an override showing the repeat on another day",
			override: []string{"DTSTART;TZID=Europe/Berlin:20261028T100000", "DUE;TZID=Europe/Berlin:20261028T180000"},
			shown:    date(2026, 10, 28, 17, 0),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, caldavtest.Options{})
			override := slices.Concat([]string{
				"BEGIN:VTODO", "UID:r", "DTSTAMP:20240101T000000Z", "RECURRENCE-ID;TZID=Europe/Berlin:20261027T100000",
				"DESCRIPTION:Own note",
			}, tc.override, []string{"END:VTODO"})
			id := e.put(t, "tasks", "r.ics", slices.Concat(berlinTimezone, []string{
				"BEGIN:VTODO", "UID:r", "DTSTAMP:20240101T000000Z", "SUMMARY:Call",
				"DTSTART;TZID=Europe/Berlin:20261027T100000", "DUE;TZID=Europe/Berlin:20261027T180000",
				"RRULE:FREQ=WEEKLY;COUNT=5", "END:VTODO",
			}, override)...)
			f := listedTodo(t, e, id)
			if !sameTime(f.Due, &tc.shown) {
				t.Fatalf("listed series = %+v; want its current repeat due at %v", f, tc.shown)
			}
			in := editInput(&f)
			in.DueTimezone = ptr("America/New_York")
			got, _, err := e.svc.UpdateTodo(t.Context(), id, f.ETag, in)
			mustNoErr(t, err)
			checkStored(t, "series", storedObject(t, e, id), slices.Concat([]string{
				"DTSTART;TZID=Europe/Berlin:20261027T100000", "DUE;TZID=America/New_York:20261027T130000",
				"RRULE:FREQ=WEEKLY;COUNT=5\r\n", "RECURRENCE-ID;TZID=Europe/Berlin:20261027T100000", "DESCRIPTION:Own note",
				"TZID:Europe/Berlin", "TZID:America/New_York",
			}, tc.override), []string{"DUE;TZID=Europe/Berlin:20261027T180000"})
			if !sameTime(got.Start, f.Start) || !sameTime(got.Due, f.Due) || got.DueTimezone != "America/New_York" ||
				!sameNext(got.Next, &domain.TodoDates{Start: ptr(date(2026, 11, 3, 9, 0)), Due: ptr(date(2026, 11, 3, 17, 0))}) {
				t.Errorf("series = %+v, next %+v; want it as listed, due in America/New_York", got, got.Next)
			}
		})
	}
}

// TestUpdateTodoSeriesDueZoneMovingRepeatsDue checks that a zone named for
// the due of a task series, saved with another due for its current repeat
// another app shows on another day, writes the series' DUE in it at its
// DTSTART plus the length entered, which differs from the repeat's as shown,
// and the repeat's new due in it too (FR-17, FR-18).
func TestUpdateTodoSeriesDueZoneMovingRepeatsDue(t *testing.T) {
	t.Parallel()
	e := newEnv(t, caldavtest.Options{})
	id := e.put(t, "tasks", "r.ics", slices.Concat(berlinTimezone, []string{
		"BEGIN:VTODO", "UID:r", "DTSTAMP:20240101T000000Z", "SUMMARY:Call",
		"DTSTART;TZID=Europe/Berlin:20261027T100000", "DUE;TZID=Europe/Berlin:20261027T180000", "RRULE:FREQ=WEEKLY",
		"END:VTODO",
		"BEGIN:VTODO", "UID:r", "DTSTAMP:20240101T000000Z", "RECURRENCE-ID;TZID=Europe/Berlin:20261027T100000",
		"DTSTART;TZID=Europe/Berlin:20261028T100000", "DUE;TZID=Europe/Berlin:20261028T180000", "END:VTODO",
	})...)
	f := listedTodo(t, e, id)
	in := editInput(&f)
	in.Due, in.DueTimezone = ptr(f.Due.Add(time.Hour)), ptr("America/New_York")
	_, _, err := e.svc.UpdateTodo(t.Context(), id, f.ETag, in)
	mustNoErr(t, err)
	checkStored(t, "series", storedObject(t, e, id), []string{
		"DTSTART;TZID=Europe/Berlin:20261027T100000", "DUE;TZID=America/New_York:20261027T140000",
		"RECURRENCE-ID;TZID=Europe/Berlin:20261027T100000", "DTSTART;TZID=Europe/Berlin:20261028T100000",
		"DUE;TZID=America/New_York:20261028T140000",
	}, []string{"DUE;TZID=Europe/Berlin", "DUE;TZID=America/New_York:20261027T130000"})
}

// TestUpdateTodoSeriesDueZoneKeptLength checks that a zone named for the due
// of a task series, saved with the series' own length for its current repeat
// another app shows on another day with another length, writes the series'
// DUE in it at its instant, which stays, and the repeat's new due in it too
// (FR-17, FR-18).
func TestUpdateTodoSeriesDueZoneKeptLength(t *testing.T) {
	t.Parallel()
	e := newEnv(t, caldavtest.Options{})
	id := e.put(t, "tasks", "r.ics", slices.Concat(berlinTimezone, []string{
		"BEGIN:VTODO", "UID:r", "DTSTAMP:20240101T000000Z", "SUMMARY:Call",
		"DTSTART;TZID=Europe/Berlin:20261027T100000", "DUE;TZID=Europe/Berlin:20261027T180000", "RRULE:FREQ=WEEKLY",
		"END:VTODO",
		"BEGIN:VTODO", "UID:r", "DTSTAMP:20240101T000000Z", "RECURRENCE-ID;TZID=Europe/Berlin:20261027T100000",
		"DTSTART;TZID=Europe/Berlin:20261028T100000", "DUE;TZID=Europe/Berlin:20261028T190000", "END:VTODO",
	})...)
	f := listedTodo(t, e, id)
	in := editInput(&f)
	in.Due, in.DueTimezone = ptr(f.Due.Add(-time.Hour)), ptr("America/New_York")
	_, _, err := e.svc.UpdateTodo(t.Context(), id, f.ETag, in)
	mustNoErr(t, err)
	checkStored(t, "series", storedObject(t, e, id), []string{
		"DTSTART;TZID=Europe/Berlin:20261027T100000", "DUE;TZID=America/New_York:20261027T130000",
		"RECURRENCE-ID;TZID=Europe/Berlin:20261027T100000", "DTSTART;TZID=Europe/Berlin:20261028T100000",
		"DUE;TZID=America/New_York:20261028T130000",
	}, []string{"DUE;TZID=Europe/Berlin"})
}

// TestUpdateTodoSeriesDueZoneShapes checks a zone named for the due alone
// of a task series written otherwise than with DTSTART and DUE: one
// anchored on DUE gets DTSTART = DUE in the zone it recurs in, and one with
// a DURATION gets DUE at that distance from DTSTART, each due then in the
// zone named at its instant, and the repeats stay (FR-17, FR-18).
func TestUpdateTodoSeriesDueZoneShapes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		master, lacks []string
		has           []string
		next          domain.TodoDates
	}{
		{
			name:   "anchored on its due",
			master: []string{"DUE;TZID=Europe/Berlin:20261027T180000", "RRULE:FREQ=WEEKLY"},
			has:    []string{"DTSTART;TZID=Europe/Berlin:20261027T180000", "DUE;TZID=America/New_York:20261027T130000"},
			next:   domain.TodoDates{Start: ptr(date(2026, 11, 3, 17, 0)), Due: ptr(date(2026, 11, 3, 17, 0))},
		},
		{
			name:   "with a duration",
			master: []string{"DTSTART;TZID=Europe/Berlin:20261027T100000", "DURATION:PT8H", "RRULE:FREQ=WEEKLY"},
			has:    []string{"DTSTART;TZID=Europe/Berlin:20261027T100000", "DUE;TZID=America/New_York:20261027T130000"},
			lacks:  []string{"DURATION"},
			next:   domain.TodoDates{Start: ptr(date(2026, 11, 3, 9, 0)), Due: ptr(date(2026, 11, 3, 17, 0))},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, caldavtest.Options{})
			id, f := seedZoned(t, e, berlinTimezone, tc.master...)
			in := editInput(&f)
			in.DueTimezone = ptr("America/New_York")
			got, _, err := e.svc.UpdateTodo(t.Context(), id, f.ETag, in)
			mustNoErr(t, err)
			checkStored(t, "series", storedObject(t, e, id), tc.has, tc.lacks)
			if !sameTime(got.Due, f.Due) || got.DueTimezone != "America/New_York" || !sameNext(got.Next, &tc.next) {
				t.Errorf("series = %+v, next %+v; want it due as listed in America/New_York, next %+v", got, got.Next, tc.next)
			}
		})
	}
}

// TestTodoDatesStayDates checks that a zone a write names for a task's
// dates leaves a date a date, a single task's and a series' alike, as no
// zone makes a date a date-time (FR-18).
func TestTodoDatesStayDates(t *testing.T) {
	t.Parallel()
	for name, rrule := range map[string]string{"single": "", "series": "RRULE:FREQ=WEEKLY"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, caldavtest.Options{})
			id, f := seedZoned(t, e, nil, "DTSTART;VALUE=DATE:20261027", "DUE;VALUE=DATE:20261027", rrule)
			in := editInput(&f)
			in.Start, in.Due = ptr(date(2026, 10, 28, 0, 0)), ptr(date(2026, 10, 28, 0, 0))
			in.Timezone, in.DueTimezone = ptr("Europe/Berlin"), ptr("America/New_York")
			_, _, err := e.svc.UpdateTodo(t.Context(), id, f.ETag, in)
			mustNoErr(t, err)
			checkStored(t, "todo", storedObject(t, e, id),
				[]string{"DTSTART;VALUE=DATE:20261028", "DUE;VALUE=DATE:20261028"}, []string{"TZID", "BEGIN:VTIMEZONE"})
		})
	}
}

// TestCompleteKeepsEtcUTCZone checks that the completed copy of a repeat of
// a task series picked into UTC as Etc/UTC keeps that TZID, with a
// VTIMEZONE for it, as RFC 5545 section 3.2.19 asks one for each TZID
// (FR-17, FR-18).
func TestCompleteKeepsEtcUTCZone(t *testing.T) {
	t.Parallel()
	e := newEnv(t, caldavtest.Options{})
	id := seedSeries(t, e, []string{"DTSTART;TZID=Etc/UTC:20261027T090000", "RRULE:FREQ=WEEKLY"})
	got := completeListed(t, e, id)
	checkStored(t, "copy", storedCopy(t, e, &got), []string{"DTSTART;TZID=Etc/UTC:20261027T090000", "TZID:Etc/UTC"}, nil)
	checkStored(t, "series", storedObject(t, e, id), []string{"DTSTART;TZID=Etc/UTC:20261103T090000"}, nil)
}

// tokyoTimezone is a VTIMEZONE of Asia/Tokyo as clients write it.
var tokyoTimezone = []string{
	"BEGIN:VTIMEZONE", "TZID:Asia/Tokyo",
	"BEGIN:STANDARD", "DTSTART:19700101T000000", "TZOFFSETFROM:+0900", "TZOFFSETTO:+0900", "TZNAME:JST", "END:STANDARD",
	"END:VTIMEZONE",
}

// TestWritesDropUnusedTimezones checks that a write of a task series that
// drops the override whose due alone was in Tokyo drops Tokyo's VTIMEZONE
// too, as RFC 5545 section 3.2.19 asks one for each TZID used, and keeps
// Berlin's: completing and skipping the repeat roll past it, and ending the
// series before it drops it (FR-17, FR-18).
func TestWritesDropUnusedTimezones(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		rid   string // the RECURRENCE-ID of the override in Tokyo
		write func(t *testing.T, e *env, id string)
	}{
		{"a completion", "20250310T090000", func(t *testing.T, e *env, id string) {
			t.Helper()
			completeListed(t, e, id)
		}},
		{"a skip", "20250310T090000", func(t *testing.T, e *env, id string) {
			t.Helper()
			f := listedTodo(t, e, id)
			_, _, err := e.svc.SkipTodoOccurrence(t.Context(), id, f.ETag, *f.RecurrenceID)
			mustNoErr(t, err)
		}},
		{"an end before it", "20250324T090000", func(t *testing.T, e *env, id string) {
			t.Helper()
			f := listedTodo(t, e, id)
			_, _, err := e.svc.DeleteTodoFollowing(t.Context(), id, f.ETag, date(2025, 3, 24, 8, 0))
			mustNoErr(t, err)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, caldavtest.Options{})
			id := e.put(t, "tasks", "r.ics", slices.Concat(berlinTimezone, tokyoTimezone, []string{
				"BEGIN:VTODO", "UID:r", "DTSTAMP:20240101T000000Z", "SUMMARY:Call",
				"DTSTART;TZID=Europe/Berlin:20250310T090000", "DUE;TZID=Europe/Berlin:20250310T100000", "RRULE:FREQ=WEEKLY",
				"END:VTODO",
				"BEGIN:VTODO", "UID:r", "DTSTAMP:20240101T000000Z", "RECURRENCE-ID;TZID=Europe/Berlin:" + tc.rid,
				"DUE;TZID=Asia/Tokyo:" + strings.Replace(tc.rid, "T090000", "T190000", 1), "END:VTODO",
			})...)
			tc.write(t, e, id)
			checkStored(t, "series", storedObject(t, e, id), []string{"TZID:Europe/Berlin"}, []string{"Asia/Tokyo"})
		})
	}
}

// mozillaBerlin is the TZID Thunderbird writes for Europe/Berlin, and
// mozillaBerlinTimezone its VTIMEZONE.
const mozillaBerlin = "/mozilla.org/20050126_1/Europe/Berlin"

var mozillaBerlinTimezone = slices.Concat([]string{"BEGIN:VTIMEZONE", "TZID:" + mozillaBerlin}, berlinTimezone[2:])

// TestTodoZoneSentBackKeepsForm checks that a task saved with the zones it
// reports, as an editor sends them back, keeps its dates as they are
// written: the zone is judged by what a TZID resolves to, not by its
// spelling, and "UTC" and "Etc/UTC" are a TZID that resolves to UTC. A
// series saved so moves nothing, and its current repeat's override keeps
// its own dates and note (FR-17, FR-18).
func TestTodoZoneSentBackKeepsForm(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name             string
		zone             []string
		master, override []string
		sent             string
	}{
		{
			name: "a series in a prefixed zone",
			zone: mozillaBerlinTimezone,
			master: []string{
				"DTSTART;TZID=" + mozillaBerlin + ":20261027T100000", "DUE;TZID=" + mozillaBerlin + ":20261027T180000",
				"RRULE:FREQ=WEEKLY;COUNT=5",
			},
			override: []string{
				"RECURRENCE-ID;TZID=" + mozillaBerlin + ":20261027T100000", "DUE;TZID=" + mozillaBerlin + ":20261027T200000",
				"DESCRIPTION:Own note",
			},
			sent: "Europe/Berlin",
		},
		{name: "a task in UTC as a TZID, sent as UTC", master: []string{"DUE;TZID=UTC:20261027T180000"}, sent: "UTC"},
		{name: "a task in UTC as a TZID, sent as Etc/UTC", master: []string{"DUE;TZID=UTC:20261027T180000"}, sent: "Etc/UTC"},
		{
			name:   "a series in UTC as a TZID, sent as UTC",
			master: []string{"DTSTART;TZID=UTC:20261027T100000", "DUE;TZID=UTC:20261027T180000", "RRULE:FREQ=WEEKLY;COUNT=5"},
			sent:   "UTC",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, caldavtest.Options{})
			lines := slices.Concat(tc.zone, []string{"BEGIN:VTODO", "UID:r", "DTSTAMP:20240101T000000Z", "SUMMARY:Call"},
				tc.master, []string{"END:VTODO"})
			if tc.override != nil {
				lines = slices.Concat(lines, []string{"BEGIN:VTODO", "UID:r", "DTSTAMP:20240101T000000Z"}, tc.override,
					[]string{"END:VTODO"})
			}
			id := e.put(t, "tasks", "r.ics", lines...)
			f := listedTodo(t, e, id)
			in := editInput(&f)
			in.Title, in.Timezone, in.DueTimezone = "Renamed", ptr(tc.sent), ptr(tc.sent)
			got, _, err := e.svc.UpdateTodo(t.Context(), id, f.ETag, in)
			mustNoErr(t, err)
			checkStored(t, "todo", storedObject(t, e, id), slices.Concat(tc.master, tc.override, []string{"SUMMARY:Renamed"}),
				[]string{"TZID=Europe/Berlin", "TZID=Etc/UTC", "DTSTART:2026", "DUE:2026"})
			if !sameTime(got.Start, f.Start) || !sameTime(got.Due, f.Due) || !sameNext(got.Next, f.Next) {
				t.Errorf("saved = %+v; want the dates as listed, %+v", got, f)
			}
		})
	}
}

// TestTodoUTCPickedIsAZone checks that UTC picked as Etc/UTC for a task in
// UTC without a TZID is a zone of its own, written as that TZID with its
// VTIMEZONE, and that "" takes a TZID that resolves to UTC back to "Z"
// (FR-18).
func TestTodoUTCPickedIsAZone(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, stored, sent string
		has, lacks         []string
	}{
		{"Etc/UTC on Z", "DUE:20261027T180000Z", "Etc/UTC", []string{"DUE;TZID=Etc/UTC:20261027T180000", "TZID:Etc/UTC"}, []string{"DUE:2026"}},
		{"\"\" on a TZID of UTC", "DUE;TZID=UTC:20261027T180000", "", []string{"DUE:20261027T180000Z"}, []string{"TZID"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, caldavtest.Options{})
			id, f := seedZoned(t, e, nil, tc.stored)
			in := editInput(&f)
			in.Timezone = ptr(tc.sent)
			_, _, err := e.svc.UpdateTodo(t.Context(), id, f.ETag, in)
			mustNoErr(t, err)
			checkStored(t, "todo", storedObject(t, e, id), tc.has, tc.lacks)
		})
	}
}

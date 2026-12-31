package caldav

import (
	"cmp"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-ical"

	"github.com/tbckr/lucid/internal/caldav/caldavtest"
	"github.com/tbckr/lucid/internal/domain"
)

// berlinMonThu is a task series on Mondays and Thursdays, 08:00 to 09:00 in
// Europe/Berlin, whose current repeat is Monday 5 October 2026; its repeat on
// Thursday the 8th has the RECURRENCE-ID date(2026, 10, 8, 6, 0).
var berlinMonThu = []string{
	"DTSTART;TZID=Europe/Berlin:20261005T080000", "DUE;TZID=Europe/Berlin:20261005T090000", "RRULE:FREQ=WEEKLY;BYDAY=MO,TH",
}

// berlinDue is a series as Tasks.org writes it, without DTSTART, due on
// Mondays and Thursdays at 09:00 in Europe/Berlin from Monday 5 October
// 2026; its repeat on Thursday the 8th has the RECURRENCE-ID
// date(2026, 10, 8, 7, 0).
var berlinDue = []string{"DUE;TZID=Europe/Berlin:20261005T090000", "RRULE:FREQ=WEEKLY;BYDAY=MO,TH"}

// curOwn is another app's override of the current repeat of berlinMonThu,
// Monday 5 October, at its dates, with a title, notes and an alarm of its
// own.
var curOwn = []string{
	"RECURRENCE-ID;TZID=Europe/Berlin:20261005T080000", "SUMMARY:Cur own", "DESCRIPTION:Cur notes",
	"BEGIN:VALARM", "ACTION:DISPLAY", "DESCRIPTION:Cur alarm", "TRIGGER:-PT15M", "END:VALARM",
}

// thuOwn is another app's override of the repeat of berlinMonThu on
// Thursday 8 October, from 08:00 to 12:00 there, with a title, notes and an
// alarm of its own.
var thuOwn = []string{
	"RECURRENCE-ID;TZID=Europe/Berlin:20261008T080000",
	"DTSTART;TZID=Europe/Berlin:20261008T080000", "DUE;TZID=Europe/Berlin:20261008T120000",
	"SUMMARY:Thu own", "DESCRIPTION:Thu notes",
	"BEGIN:VALARM", "ACTION:DISPLAY", "DESCRIPTION:Thu alarm", "TRIGGER:-PT15M", "END:VALARM",
}

// seedBerlin stores a recurring todo "Series" with the given master lines and
// overrides, as seedSeries stores one, after berlinVTimezone in the tasks
// calendar, and returns its ID.
func seedBerlin(t *testing.T, e *env, master []string, overrides ...[]string) string {
	t.Helper()
	lines := append(slices.Clone(berlinVTimezone), "BEGIN:VTODO", "UID:r", "DTSTAMP:20240101T000000Z", "SUMMARY:Series")
	lines = append(append(lines, master...), "END:VTODO")
	for _, o := range overrides {
		lines = append(lines, "BEGIN:VTODO", "UID:r", "DTSTAMP:20240101T000000Z")
		lines = append(append(lines, o...), "END:VTODO")
	}
	return e.put(t, "tasks", "r.ics", lines...)
}

// inZone returns the instant of wall, "2006-01-02 15:04", in zone, in UTC.
func inZone(t *testing.T, zone, wall string) time.Time {
	t.Helper()
	loc, err := time.LoadLocation(zone)
	mustNoErr(t, err)
	at, err := time.ParseInLocation("2006-01-02 15:04", wall, loc)
	mustNoErr(t, err)
	return at.UTC()
}

// berlin returns the instant of wall, "2006-01-02 15:04", in Europe/Berlin,
// in UTC.
func berlin(t *testing.T, wall string) time.Time {
	t.Helper()
	return inZone(t, "Europe/Berlin", wall)
}

// repeatSpans returns the repeats ListTodoOccurrences reports in
// [from, to) of the series id, in order, each as "<start> <due> <state>": a
// time as "01-02 15:04" in zone, a date as "01-02", none as "-".
func repeatSpans(t *testing.T, e *env, id string, from, to time.Time, zone string) []string {
	t.Helper()
	loc, err := time.LoadLocation(zone)
	mustNoErr(t, err)
	occs, err := e.svc.ListTodoOccurrences(t.Context(), e.cals["tasks"], from, to)
	mustNoErr(t, err)
	show := func(at *time.Time, allDay bool) string {
		switch {
		case at == nil:
			return "-"
		case allDay:
			return at.UTC().Format("01-02")
		default:
			return at.In(loc).Format("01-02 15:04")
		}
	}
	var out []string
	for i := range occs {
		if o := &occs[i]; o.TodoID == id {
			out = append(out, show(o.Start, o.StartAllDay)+" "+show(o.Due, o.DueAllDay)+" "+o.State)
		}
	}
	return out
}

// TestSeriesSpan checks the length a move gives a task series, as an event
// series takes it from an exception (FR-16, FR-17): the length entered,
// start to due, where it differs from the repeat's as shown, else the
// series' own; none where the repeat, the entry or the series lacks a start
// or a due, or one of them has another value type.
func TestSeriesSpan(t *testing.T) {
	t.Parallel()
	timed := []string{"DTSTART:20261005T060000Z", "DUE:20261005T070000Z", "RRULE:FREQ=WEEKLY"}
	at := func(h int) *time.Time { return ptr(date(2026, 10, 8, h, 0)) }
	for _, tc := range []struct {
		name   string
		series []string
		shown  todoOcc
		in     domain.TodoInput
		want   time.Duration
		ok     bool
	}{
		{
			name: "a new length is the series'", series: timed,
			shown: todoOcc{start: at(8), due: at(9)}, in: domain.TodoInput{Start: at(8), Due: at(10)},
			want: 2 * time.Hour, ok: true,
		},
		{
			name: "a kept length keeps the series' own", series: timed,
			shown: todoOcc{start: at(8), due: at(12)}, in: domain.TodoInput{Start: at(9), Due: at(13)},
			want: time.Hour, ok: true,
		},
		{
			// The hour entered, though it is the series' own.
			name: "a new length from an override of another length", series: timed,
			shown: todoOcc{start: at(8), due: at(12)}, in: domain.TodoInput{Start: at(8), Due: at(9)},
			want: time.Hour, ok: true,
		},
		{
			name: "a repeat without a start", series: timed,
			shown: todoOcc{due: at(9)}, in: domain.TodoInput{Start: at(8), Due: at(10)},
		},
		{
			name: "an entry of another value type", series: timed,
			shown: todoOcc{start: at(8), due: at(9)},
			in: domain.TodoInput{
				Start: ptr(date(2026, 10, 8, 0, 0)), StartAllDay: true, Due: ptr(date(2026, 10, 9, 0, 0)), DueAllDay: true,
			},
		},
		{
			name: "a series without a start", series: []string{"DUE:20261005T070000Z", "RRULE:FREQ=WEEKLY"},
			shown: todoOcc{start: at(8), due: at(9)}, in: domain.TodoInput{Start: at(8), Due: at(10)},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, _ := testSeries(t, tc.series)
			if got, ok := s.seriesSpan(tc.shown, tc.in); got != tc.want || ok != tc.ok {
				t.Errorf("seriesSpan = %v, %v; want %v, %v", got, ok, tc.want, tc.ok)
			}
		})
	}
}

// TestSetOwnDue checks that setOwnDue gives a task series the length span
// from its own DTSTART, its DUE replacing a DURATION, and that a nil span
// removes its due, while DTSTART, the rule and the overrides stay (FR-16,
// FR-17).
func TestSetOwnDue(t *testing.T) {
	t.Parallel()
	t.Run("a span", func(t *testing.T) {
		t.Parallel()
		s, cal := testSeries(t, []string{"DTSTART:20261005T060000Z", "DURATION:PT1H", "RRULE:FREQ=WEEKLY"},
			[]string{"RECURRENCE-ID:20261008T060000Z", "DUE:20261008T100000Z"})
		s.setOwnDue(cal, ptr(2*time.Hour), s.dueForm)
		checkStored(t, "series", encodeCal(t, cal), []string{
			"DUE:20261005T080000Z", "DTSTART:20261005T060000Z", "RRULE:FREQ=WEEKLY\r\n",
			"RECURRENCE-ID:20261008T060000Z", "DUE:20261008T100000Z",
		}, []string{"DURATION"})
	})
	t.Run("no span", func(t *testing.T) {
		t.Parallel()
		s, cal := testSeries(t, []string{"DTSTART:20261005T060000Z", "DUE:20261005T070000Z", "RRULE:FREQ=WEEKLY"})
		s.setOwnDue(cal, nil, s.dueForm)
		checkStored(t, "series", encodeCal(t, cal), []string{"DTSTART:20261005T060000Z", "RRULE:FREQ=WEEKLY\r\n"}, []string{"DUE:"})
	})
	t.Run("a series without a start keeps its due", func(t *testing.T) {
		t.Parallel()
		s, cal := testSeries(t, []string{"DUE:20261005T070000Z", "RRULE:FREQ=WEEKLY"})
		s.setOwnDue(cal, ptr(2*time.Hour), s.dueForm)
		checkStored(t, "series", encodeCal(t, cal), []string{"DUE:20261005T070000Z"}, []string{"DTSTART", "DUE:20261005T09"})
	})
}

// TestLengthRuleAtRepeatShownElsewhere checks the length a task series takes
// from a save at its current repeat, which another app's override shows at
// other dates, as an event series takes it from an exception (FR-16, FR-17):
// the length entered, start to due, where it differs from the repeat's as
// shown, a change of the due alone included, else the series' own; the
// series moves by the distance the repeat's start moves, and the repeat
// takes the dates entered.
func TestLengthRuleAtRepeatShownElsewhere(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		shown   [2]string // the override's start and due on Monday 5 October, "15:04" in Berlin
		entered [2]string // the start and due saved there
		want    []string  // the repeats from Monday 5 to Thursday 15 October
	}{
		{
			name: "a change of the due alone gives the series that length", shown: [2]string{"10:00", "11:00"},
			entered: [2]string{"10:00", "12:00"},
			want: []string{
				"10-05 10:00 10-05 12:00 current", "10-08 08:00 10-08 10:00 upcoming",
				"10-12 08:00 10-12 10:00 upcoming", "10-15 08:00 10-15 10:00 upcoming",
			},
		},
		{
			name: "a move that keeps the length keeps the series'", shown: [2]string{"10:00", "11:00"},
			entered: [2]string{"12:00", "13:00"},
			want: []string{
				"10-05 12:00 10-05 13:00 current", "10-08 10:00 10-08 11:00 upcoming",
				"10-12 10:00 10-12 11:00 upcoming", "10-15 10:00 10-15 11:00 upcoming",
			},
		},
		{
			name: "a move with a new length gives the series that length", shown: [2]string{"10:00", "11:00"},
			entered: [2]string{"12:00", "15:00"},
			want: []string{
				"10-05 12:00 10-05 15:00 current", "10-08 10:00 10-08 13:00 upcoming",
				"10-12 10:00 10-12 13:00 upcoming", "10-15 10:00 10-15 13:00 upcoming",
			},
		},
		{
			name: "an override of another length moved as it is keeps the series'", shown: [2]string{"10:00", "14:00"},
			entered: [2]string{"11:00", "15:00"},
			want: []string{
				"10-05 11:00 10-05 15:00 current", "10-08 09:00 10-08 10:00 upcoming",
				"10-12 09:00 10-12 10:00 upcoming", "10-15 09:00 10-15 10:00 upcoming",
			},
		},
		{
			name: "an override of another length given a new one", shown: [2]string{"10:00", "14:00"},
			entered: [2]string{"11:00", "13:00"},
			want: []string{
				"10-05 11:00 10-05 13:00 current", "10-08 09:00 10-08 11:00 upcoming",
				"10-12 09:00 10-12 11:00 upcoming", "10-15 09:00 10-15 11:00 upcoming",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, caldavtest.Options{})
			onMonday := func(clock string) string { return "20261005T" + strings.ReplaceAll(clock, ":", "") + "00" }
			id := seedBerlin(t, e, berlinMonThu, []string{
				"RECURRENCE-ID;TZID=Europe/Berlin:20261005T080000",
				"DTSTART;TZID=Europe/Berlin:" + onMonday(tc.shown[0]), "DUE;TZID=Europe/Berlin:" + onMonday(tc.shown[1]),
			})
			f := listedTodo(t, e, id)
			if shown := berlin(t, "2026-10-05 "+tc.shown[0]); !sameTime(f.Start, &shown) {
				t.Fatalf("listed series = %+v; want its current repeat shown at %v", f, shown)
			}
			in := editInput(&f)
			in.Start, in.Due = ptr(berlin(t, "2026-10-05 "+tc.entered[0])), ptr(berlin(t, "2026-10-05 "+tc.entered[1]))
			_, _, err := e.svc.UpdateTodo(t.Context(), id, f.ETag, in)
			mustNoErr(t, err)
			got := repeatSpans(t, e, id, berlin(t, "2026-10-05 00:00"), berlin(t, "2026-10-16 00:00"), "Europe/Berlin")
			if !slices.Equal(got, tc.want) {
				t.Errorf("repeats = %q; want %q", got, tc.want)
			}
		})
	}
}

// TestLengthRuleKeepsDuration checks that a task series written with a
// DURATION keeps it where a move from its current repeat another app moved
// keeps the series' length, as any move of the series leaves it, and that DUE
// replaces it where the move gives the series a new length (FR-16, FR-17).
func TestLengthRuleKeepsDuration(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		length     time.Duration // entered, start to due
		has, lacks []string
	}{
		{
			name: "a kept length keeps the DURATION", length: time.Hour,
			has:   []string{"DTSTART:20250310T100000Z", "DURATION:PT1H", "DUE:20250312T110000Z"},
			lacks: []string{"DUE:20250310"},
		},
		{
			name: "a new length replaces it by DUE", length: 2 * time.Hour,
			has:   []string{"DTSTART:20250310T100000Z", "DUE:20250310T120000Z", "DUE:20250312T120000Z"},
			lacks: []string{"DURATION"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, caldavtest.Options{})
			// Monday's repeat, shown on Wednesday, an hour later there.
			id := seedSeries(t, e, []string{"DTSTART:20250310T090000Z", "DURATION:PT1H", "RRULE:FREQ=WEEKLY;BYDAY=MO"},
				[]string{"RECURRENCE-ID:20250310T090000Z", "DTSTART:20250312T090000Z", "DUE:20250312T100000Z"})
			f := listedTodo(t, e, id)
			in := editInput(&f)
			in.Start = ptr(date(2025, 3, 12, 10, 0))
			in.Due = ptr(in.Start.Add(tc.length))
			_, _, err := e.svc.UpdateTodo(t.Context(), id, f.ETag, in)
			mustNoErr(t, err)
			checkStored(t, "series", storedObject(t, e, id),
				append(tc.has, "RECURRENCE-ID:20250310T100000Z", "DTSTART:20250312T100000Z"), tc.lacks)
		})
	}
}

// TestLengthRuleForFollowing checks that "this and following" saved at a
// later repeat another app's override shows at other dates gives the new
// series the length entered there, which differs from the repeat's as
// shown, as at the current repeat (FR-16, FR-17): its DTSTART moves by the
// two hours the repeat's start moves, its DUE three hours after it, and the
// repeat takes the dates entered.
func TestLengthRuleForFollowing(t *testing.T) {
	t.Parallel()
	e := newEnv(t, caldavtest.Options{})
	id := seedBerlin(t, e, berlinMonThu, []string{
		"RECURRENCE-ID;TZID=Europe/Berlin:20261008T080000",
		"DTSTART;TZID=Europe/Berlin:20261008T100000", "DUE;TZID=Europe/Berlin:20261008T110000",
	})
	res, _ := updateTodoFollowing(t, e, id, date(2026, 10, 8, 6, 0), func(in *domain.TodoInput) {
		in.Start, in.Due = ptr(berlin(t, "2026-10-08 12:00")), ptr(berlin(t, "2026-10-08 15:00"))
	})
	checkStored(t, "N", storedObject(t, e, res.Todo.ID), []string{
		"DTSTART;TZID=Europe/Berlin:20261008T100000", "DUE;TZID=Europe/Berlin:20261008T130000",
		"RECURRENCE-ID;TZID=Europe/Berlin:20261008T100000",
		"DTSTART;TZID=Europe/Berlin:20261008T120000", "DUE;TZID=Europe/Berlin:20261008T150000",
	}, []string{"DUE;TZID=Europe/Berlin:20261008T110000"})
}

// TestRuleChangedForFollowing checks that a rule changed with "this and
// following" at a later repeat another app's override shows at another
// length gives the new series its own length, the one it takes from its
// series, as a rule changed at the current repeat does (FR-16, FR-17): the
// new series starts over at the repeat, which is its current one.
func TestRuleChangedForFollowing(t *testing.T) {
	t.Parallel()
	e := newEnv(t, caldavtest.Options{})
	id := seedBerlin(t, e, berlinMonThu, berlinOverride("20261008", "08:00", "12:00"))
	res, _ := updateTodoFollowing(t, e, id, thursday, func(in *domain.TodoInput) { *in = withRule(*in, "FREQ=WEEKLY") })
	checkStored(t, "N", storedObject(t, e, res.Todo.ID), []string{
		"DTSTART;TZID=Europe/Berlin:20261008T080000", "DUE;TZID=Europe/Berlin:20261008T090000", "RRULE:FREQ=WEEKLY\r\n",
	}, []string{"DUE;TZID=Europe/Berlin:20261008T120000"})
}

// TestMoveAtCurrentKeepsItsOverride checks that a move of all repeats of a
// task series from its current repeat, saved there in the editor or dragged
// with "All repeats" (a body of series dates without instanceStart), keeps
// that repeat's override of another app, with its title, notes and alarm:
// an open one moves along with the later ones and takes the dates entered,
// a done or cancelled one stays where it is, as history, and the series
// takes the length entered where it differs from the repeat's as shown, else
// keeps its own (FR-16, FR-17).
func TestMoveAtCurrentKeepsItsOverride(t *testing.T) {
	t.Parallel()
	// spans returns the repeats of the series id from Monday 5 to Thursday
	// 15 October.
	spans := func(t *testing.T, e *env, id string) []string {
		t.Helper()
		return repeatSpans(t, e, id, berlin(t, "2026-10-05 00:00"), berlin(t, "2026-10-16 00:00"), "Europe/Berlin")
	}

	t.Run("an edit at the current repeat keeps its override, with its notes and alarm", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, caldavtest.Options{})
		id := seedBerlin(t, e, berlinMonThu, curOwn, thuOwn)
		f := listedTodo(t, e, id)
		in := editInput(&f)
		in.Title = "New"
		in.Start, in.Due = ptr(berlin(t, "2026-10-05 10:00")), ptr(berlin(t, "2026-10-05 11:00"))
		_, _, err := e.svc.UpdateTodo(t.Context(), id, f.ETag, in)
		mustNoErr(t, err)
		checkStored(t, "series", storedObject(t, e, id), []string{
			"DTSTART;TZID=Europe/Berlin:20261005T100000", "DUE;TZID=Europe/Berlin:20261005T110000",
			"RECURRENCE-ID;TZID=Europe/Berlin:20261005T100000", "DESCRIPTION:Cur alarm",
			"RECURRENCE-ID;TZID=Europe/Berlin:20261008T100000", "DUE;TZID=Europe/Berlin:20261008T140000",
			"DESCRIPTION:Thu alarm",
		}, []string{"RECURRENCE-ID;TZID=Europe/Berlin:20261005T080000"})
		checkFields(t, e, id, todoFields{"New", "", ""}, map[string]todoFields{
			"20261005T100000": {"New", "Cur notes", ""},
			"20261008T100000": {"Thu own", "Thu notes", ""},
		})
	})

	t.Run("a drag with All repeats keeps the current repeat's override, its fields and the series' length", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, caldavtest.Options{})
		id := seedBerlin(t, e, berlinMonThu, append(slices.Clone(curOwn),
			"DTSTART;TZID=Europe/Berlin:20261005T080000", "DUE;TZID=Europe/Berlin:20261005T120000"))
		f := listedTodo(t, e, id)
		_, _, err := e.svc.UpdateTodo(t.Context(), id, f.ETag, movedBy(&f, 2*time.Hour))
		mustNoErr(t, err)
		want := []string{
			"10-05 10:00 10-05 14:00 current", "10-08 10:00 10-08 11:00 upcoming",
			"10-12 10:00 10-12 11:00 upcoming", "10-15 10:00 10-15 11:00 upcoming",
		}
		if got := spans(t, e, id); !slices.Equal(got, want) {
			t.Errorf("repeats = %q; want %q", got, want)
		}
		checkStored(t, "series", storedObject(t, e, id),
			[]string{"RECURRENCE-ID;TZID=Europe/Berlin:20261005T100000", "DESCRIPTION:Cur alarm"}, nil)
		checkFields(t, e, id, todoFields{"Series", "", ""}, map[string]todoFields{
			"20261005T100000": {"Cur own", "Cur notes", ""},
		})
	})

	// A pin: it holds where the series takes the dates entered as they are,
	// and must hold where it takes the length entered.
	t.Run("a length changed at the current repeat goes to the series", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, caldavtest.Options{})
		id := seedBerlin(t, e, berlinMonThu, []string{
			"RECURRENCE-ID;TZID=Europe/Berlin:20261005T080000",
			"DTSTART;TZID=Europe/Berlin:20261005T080000", "DUE;TZID=Europe/Berlin:20261005T120000",
		})
		f := listedTodo(t, e, id)
		in := editInput(&f)
		in.Start, in.Due = ptr(berlin(t, "2026-10-05 08:00")), ptr(berlin(t, "2026-10-05 10:00"))
		_, _, err := e.svc.UpdateTodo(t.Context(), id, f.ETag, in)
		mustNoErr(t, err)
		want := []string{
			"10-05 08:00 10-05 10:00 current", "10-08 08:00 10-08 10:00 upcoming",
			"10-12 08:00 10-12 10:00 upcoming", "10-15 08:00 10-15 10:00 upcoming",
		}
		if got := spans(t, e, id); !slices.Equal(got, want) {
			t.Errorf("repeats = %q; want %q", got, want)
		}
	})

	// A series as Tasks.org writes it, without DTSTART, gets DTSTART = DUE
	// with a move, and so does the override that moves along.
	t.Run("the override of a series without a start takes the due entered as its start", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, caldavtest.Options{})
		id := seedSeries(t, e, []string{"DUE:20250310T090000Z", "RRULE:FREQ=WEEKLY"},
			[]string{"RECURRENCE-ID:20250310T090000Z", "SUMMARY:Own"})
		moveListed(t, e, id, time.Hour)
		cal := mustParse(t, storedObject(t, e, id))
		master := mainComponent(cal, ical.CompToDo)
		for _, c := range cal.Children {
			if c == master || c.Name != ical.CompToDo {
				continue
			}
			got := func(name string) string {
				if p := c.Props.Get(name); p != nil {
					return p.Value
				}
				return ""
			}
			if rid, start, due := got(ical.PropRecurrenceID), got(ical.PropDateTimeStart), got(ical.PropDue); rid != "20250310T100000Z" ||
				start != "20250310T100000Z" || due != "20250310T100000Z" {
				t.Errorf("override = RECURRENCE-ID %q, DTSTART %q, DUE %q; want each at 10:00 UTC", rid, start, due)
			}
		}
		checkFields(t, e, id, todoFields{"Series", "", ""}, map[string]todoFields{"20250310T100000Z": {"Own", "", ""}})
	})

	// Two apps wrote an override of the current repeat, one of each value
	// type, and the anchor's hides the date's (A-11): both move along, so
	// the date's cannot take over the moved repeat, and the anchor's still
	// holds it.
	t.Run("both overrides of the current repeat move along, the anchor's in front", func(t *testing.T) {
		t.Parallel()
		s, cal := testSeries(t, []string{"DTSTART:20250310T090000Z", "RRULE:FREQ=WEEKLY"},
			[]string{"RECURRENCE-ID:20250310T090000Z", "DESCRIPTION:Timed"},
			[]string{"RECURRENCE-ID;VALUE=DATE:20250310", "DESCRIPTION:Dated"})
		mustNoErr(t, s.move(cal, "NEEDS-ACTION", domain.TodoInput{Start: ptr(date(2025, 3, 10, 10, 0))}))
		checkStored(t, "series", encodeCal(t, cal), []string{
			"RECURRENCE-ID:20250310T100000Z", "DESCRIPTION:Timed", "RECURRENCE-ID;VALUE=DATE:20250310", "DESCRIPTION:Dated",
		}, nil)
		occ, ok := newTodoSeries(cal, s.master).occurrence(date(2025, 3, 10, 10, 0))
		if !ok || occ.override == nil || text(occ.override.Props, ical.PropDescription) != "Timed" {
			t.Errorf("moved repeat = %+v, %v; want it held by the override \"Timed\"", occ, ok)
		}
		// Only the one it is read with takes the dates entered.
		for _, c := range cal.Children {
			if p := c.Props.Get(ical.PropDateTimeStart); p != nil && text(c.Props, ical.PropDescription) == "Dated" {
				t.Errorf("override \"Dated\" took DTSTART %s; want it without dates, as it was", p.Value)
			}
		}
	})

	// The anchor of a completed series holds another app's completion and
	// an open override of the other value type (A-11): the completion stays
	// where it is, as history, and the open one moves along and takes the
	// dates entered, as the moved repeat is then read with it, not its own
	// 15:00 moved along.
	t.Run("a done override of the moved repeat stays, the open one of the other value type moves along", func(t *testing.T) {
		t.Parallel()
		s, cal := testSeries(t, []string{"STATUS:COMPLETED", "DTSTART:20250310T090000Z", "RRULE:FREQ=WEEKLY"},
			[]string{"RECURRENCE-ID:20250310T090000Z", "STATUS:COMPLETED"},
			[]string{"RECURRENCE-ID;VALUE=DATE:20250310", "DTSTART:20250310T150000Z", "DESCRIPTION:Dated"})
		mustNoErr(t, s.move(cal, domain.TodoCompleted, domain.TodoInput{Start: ptr(date(2025, 3, 12, 10, 0))}))
		checkStored(t, "series", encodeCal(t, cal), []string{
			"DTSTART:20250312T100000Z", "RECURRENCE-ID:20250310T090000Z", "RECURRENCE-ID;VALUE=DATE:20250312",
		}, []string{"RECURRENCE-ID:20250312", "RECURRENCE-ID;VALUE=DATE:20250310", "T150000Z", "T160000Z"})
		occ, ok := newTodoSeries(cal, s.master).occurrence(date(2025, 3, 12, 10, 0))
		if !ok || occ.done || occ.override == nil || text(occ.override.Props, ical.PropDescription) != "Dated" ||
			!sameTime(occ.start, ptr(date(2025, 3, 12, 10, 0))) {
			t.Errorf("moved repeat = %+v, %v; want it open at 10:00 on the 12th, held by the override \"Dated\"", occ, ok)
		}
	})
}

// TestEnteredOcc checks the dates an override takes from a save of a task
// series (FR-16, FR-17): those entered, and without a start DTSTART = DUE,
// as for the series.
func TestEnteredOcc(t *testing.T) {
	t.Parallel()
	start, due := ptr(date(2026, 10, 8, 6, 0)), ptr(date(2026, 10, 9, 0, 0))
	for _, tc := range []struct {
		name        string
		in          domain.TodoInput
		start       *time.Time
		startAllDay bool
	}{
		{name: "with a start", in: domain.TodoInput{Start: start, Due: due, DueAllDay: true}, start: start},
		{name: "without a start", in: domain.TodoInput{Due: due, DueAllDay: true}, start: due, startAllDay: true},
	} {
		got := enteredOcc(tc.in)
		if !sameTime(got.start, tc.start) || got.startAllDay != tc.startAllDay || !sameTime(got.due, due) || !got.dueAllDay {
			t.Errorf("%s = %+v; want start %v (all day %v), due %v, a date", tc.name, got, tc.start, tc.startAllDay, due)
		}
	}
}

// TestMovedOverrides checks which overrides of the occurrence a task series
// moves from go with it (FR-17, A-11): the open ones move along, and the
// first of them, in the order occurrence reads them, takes the dates
// entered; a done or cancelled one stays where it is, as history.
func TestMovedOverrides(t *testing.T) {
	t.Parallel()
	timedDone := []string{"RECURRENCE-ID:20250310T090000Z", "STATUS:COMPLETED", "DESCRIPTION:Timed"}
	dated := []string{"RECURRENCE-ID;VALUE=DATE:20250310", "DESCRIPTION:Dated"}
	cancelled := []string{"RECURRENCE-ID:20250317T090000Z", "STATUS:CANCELLED", "DESCRIPTION:Cancelled"}
	weekly := []string{"DTSTART:20250310T090000Z", "RRULE:FREQ=WEEKLY"}
	timedRid := dateValue{t: date(2025, 3, 10, 9, 0)}
	datedRid := dateValue{t: date(2025, 3, 10, 0, 0), allDay: true}
	cancelledRid := dateValue{t: date(2025, 3, 17, 9, 0)}
	for _, tc := range []struct {
		name      string
		overrides [][]string
		rid       time.Time
		own       string // the DESCRIPTION of the override that takes the dates, "" for none
		held      []dateValue
		moves     []dateValue
	}{
		{
			name: "a done one stays, the open one of the other value type takes the dates", overrides: [][]string{timedDone, dated, cancelled},
			rid: date(2025, 3, 10, 9, 0), own: "Dated", held: []dateValue{timedRid}, moves: []dateValue{datedRid, cancelledRid},
		},
		{
			name: "an open one of the anchor's value type comes first", overrides: [][]string{{"RECURRENCE-ID:20250310T090000Z", "DESCRIPTION:Timed"}, dated},
			rid: date(2025, 3, 10, 9, 0), own: "Timed", moves: []dateValue{timedRid, datedRid},
		},
		{
			name: "a cancelled one stays", overrides: [][]string{timedDone, dated, cancelled},
			rid: date(2025, 3, 17, 9, 0), held: []dateValue{cancelledRid}, moves: []dateValue{timedRid, datedRid},
		},
		{name: "none", overrides: [][]string{timedDone}, rid: date(2025, 3, 24, 9, 0), moves: []dateValue{timedRid}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, _ := testSeries(t, append([][]string{weekly}, tc.overrides...)...)
			own, held := s.movedOverrides(tc.rid)
			got := ""
			if own != nil {
				got = text(own.Props, ical.PropDescription)
			}
			if got != tc.own {
				t.Errorf("own = %q; want %q", got, tc.own)
			}
			for _, d := range tc.held {
				if !held(d) {
					t.Errorf("held(%v) = false; want true", d.t)
				}
			}
			for _, d := range tc.moves {
				if held(d) {
					t.Errorf("held(%v) = true; want false", d.t)
				}
			}
		})
	}
}

// allRepeatsAt saves "All repeats" of the series id at its repeat rid as the
// editor sends it there: the input a client sends for that repeat (see
// followingInput), changed by edit, with instanceStart rid, and the series'
// ETag as listed. It returns UpdateTodo's answer.
func allRepeatsAt(t *testing.T, e *env, id string, rid time.Time, edit func(in *domain.TodoInput)) (domain.Todo, *domain.Snapshot, error) {
	t.Helper()
	f := listedTodo(t, e, id)
	in := followingInput(t, e, &f, rid)
	if edit != nil {
		edit(&in)
	}
	in.InstanceStart = &rid
	return e.svc.UpdateTodo(t.Context(), id, f.ETag, in)
}

// overrideAt returns the stored override of the series id whose
// RECURRENCE-ID value is rid, as written, and fails the test if it has none.
func overrideAt(t *testing.T, e *env, id, rid string) *ical.Component {
	t.Helper()
	data := storedObject(t, e, id)
	for _, c := range mustParse(t, data).Children {
		if p := c.Props.Get(ical.PropRecurrenceID); c.Name == ical.CompToDo && p != nil && p.Value == rid {
			return c
		}
	}
	t.Fatalf("no override %s in:\n%s", rid, data)
	return nil
}

// monThuSpans returns the repeats of a series on berlinMonThu's days from
// Monday 5 to Thursday 15 October 2026 as repeatSpans reports them, with
// the start and due of each, "15:04" in Berlin, in order; the first is the
// current one.
func monThuSpans(spans ...[2]string) []string {
	days := []string{"10-05", "10-08", "10-12", "10-15"}
	out := make([]string, len(spans))
	for i, sp := range spans {
		state := domain.OccurrenceUpcoming
		if i == 0 {
			state = domain.OccurrenceCurrent
		}
		out[i] = days[i] + " " + sp[0] + " " + days[i] + " " + sp[1] + " " + state
	}
	return out
}

// thursday is the RECURRENCE-ID of berlinMonThu's repeat on Thursday 8
// October 2026, the later repeat the tests save "All repeats" at.
var thursday = date(2026, 10, 8, 6, 0)

// berlinOverride returns another app's override of berlinMonThu's repeat on
// day, "20261005" or "20261008", shown from start to due, "15:04" in Berlin.
func berlinOverride(day, start, due string) []string {
	at := func(clock string) string {
		return "TZID=Europe/Berlin:" + day + "T" + strings.ReplaceAll(clock, ":", "") + "00"
	}
	return []string{"RECURRENCE-ID;TZID=Europe/Berlin:" + day + "T080000", "DTSTART;" + at(start), "DUE;" + at(due)}
}

// TestAllRepeatsFromLaterRepeat checks "All repeats" saved at a later repeat
// R of a task series, Thursday 8 October of a series on Mondays and
// Thursdays, as an event series is saved from one of its events (FR-16,
// FR-17): the series moves from its current repeat by the distance R moves
// from where it is shown, and takes the length entered where it differs from
// R's as shown, else keeps its own. R's override, another app's, takes the
// dates entered; a repeat without one gets none, and shows the series' new
// dates. The current repeat's override moves along with its own length.
func TestAllRepeatsFromLaterRepeat(t *testing.T) {
	t.Parallel()
	dueAtNoon := []string{
		"DTSTART;TZID=Europe/Berlin:20261005T080000", "DUE;TZID=Europe/Berlin:20261005T120000", "RRULE:FREQ=WEEKLY;BYDAY=MO,TH",
	}
	type span = [2]string
	all := func(sp span) []span { return []span{sp, sp, sp, sp} }
	for _, tc := range []struct {
		name     string
		master   []string // berlinMonThu where nil
		cur, thu span     // the overrides' dates on Monday 5 and Thursday 8, none where zero
		entered  span     // at Thursday 8
		want     []span   // Monday 5, Thursday 8, Monday 12, Thursday 15
		lacks    []string
	}{
		{name: "O2: the repeat's own length entered back", thu: span{"08:00", "12:00"}, entered: span{"08:00", "09:00"}, want: all(span{"08:00", "09:00"})},
		{
			name: "a move that keeps the repeat's length", thu: span{"08:00", "12:00"}, entered: span{"10:00", "14:00"},
			want: []span{{"10:00", "11:00"}, {"10:00", "14:00"}, {"10:00", "11:00"}, {"10:00", "11:00"}},
		},
		{
			name: "C1: a later start", thu: span{"06:00", "09:00"}, entered: span{"08:30", "09:00"},
			want: []span{{"10:30", "11:00"}, {"08:30", "09:00"}, {"10:30", "11:00"}, {"10:30", "11:00"}},
		},
		{
			name: "D1: a repeat moved elsewhere, its due earlier", thu: span{"10:00", "11:00"}, entered: span{"10:00", "10:30"},
			want: []span{{"08:00", "08:30"}, {"10:00", "10:30"}, {"08:00", "08:30"}, {"08:00", "08:30"}},
		},
		{name: "B1", master: dueAtNoon, thu: span{"08:00", "09:00"}, entered: span{"08:00", "11:00"}, want: all(span{"08:00", "11:00"})},
		{name: "E1: both dates moved", thu: span{"08:00", "12:00"}, entered: span{"14:00", "16:00"}, want: all(span{"14:00", "16:00"})},
		{
			name: "a repeat without an override", entered: span{"08:00", "10:00"}, want: all(span{"08:00", "10:00"}),
			lacks: []string{"RECURRENCE-ID"},
		},
		{
			name: "ii-a: the current repeat another app moved keeps its dates", cur: span{"10:00", "11:00"}, entered: span{"08:00", "10:00"},
			want: []span{{"10:00", "11:00"}, {"08:00", "10:00"}, {"08:00", "10:00"}, {"08:00", "10:00"}},
		},
		{
			name: "ii-b: the current repeat's override moves with its own length", cur: span{"08:00", "12:00"}, entered: span{"09:00", "10:00"},
			want: []span{{"09:00", "13:00"}, {"09:00", "10:00"}, {"09:00", "10:00"}, {"09:00", "10:00"}},
		},
		{
			name: "ii-b: a new length leaves the current override's", cur: span{"08:00", "12:00"}, entered: span{"08:00", "10:00"},
			want: []span{{"08:00", "12:00"}, {"08:00", "10:00"}, {"08:00", "10:00"}, {"08:00", "10:00"}},
		},
		{name: "ii-c", master: dueAtNoon, cur: span{"08:00", "09:00"}, entered: span{"08:00", "09:00"}, want: all(span{"08:00", "09:00"})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, caldavtest.Options{})
			master := tc.master
			if master == nil {
				master = berlinMonThu
			}
			var overrides [][]string
			if tc.cur != (span{}) {
				overrides = append(overrides, berlinOverride("20261005", tc.cur[0], tc.cur[1]))
			}
			if tc.thu != (span{}) {
				overrides = append(overrides, berlinOverride("20261008", tc.thu[0], tc.thu[1]))
			}
			id := seedBerlin(t, e, master, overrides...)
			_, _, err := allRepeatsAt(t, e, id, thursday, func(in *domain.TodoInput) {
				in.Start, in.Due = ptr(berlin(t, "2026-10-08 "+tc.entered[0])), ptr(berlin(t, "2026-10-08 "+tc.entered[1]))
			})
			mustNoErr(t, err)
			got := repeatSpans(t, e, id, berlin(t, "2026-10-05 00:00"), berlin(t, "2026-10-16 00:00"), "Europe/Berlin")
			if want := monThuSpans(tc.want...); !slices.Equal(got, want) {
				t.Errorf("repeats = %q; want %q", got, want)
			}
			checkStored(t, "series", storedObject(t, e, id), nil, tc.lacks)
		})
	}
}

// TestAllRepeatsFromLaterAcrossDST checks the length "All repeats" saved at a
// later repeat R gives a task series across a change of daylight saving
// time, as an event series takes it (FR-16, FR-17, FR-18): the length
// entered, exact (RFC 5545 section 3.8.5.3), so R shows the dates entered
// and the repeats whose span crosses the change end an hour off on the wall
// clock. The start stays at R's as shown.
func TestAllRepeatsFromLaterAcrossDST(t *testing.T) {
	t.Parallel()
	weekly := func(start, due string) []string {
		return []string{"DTSTART;TZID=Europe/Berlin:" + start, "DUE;TZID=Europe/Berlin:" + due, "RRULE:FREQ=WEEKLY"}
	}
	j1 := weekly("20260320T090000", "20260323T090000")
	for _, tc := range []struct {
		name   string
		master []string
		from   string    // the current repeat's day, "2006-01-02" in Berlin
		rid    time.Time // R
		due    string    // entered at R, "2006-01-02 15:04" in Berlin
		stored string    // the series' DUE
		want   []string  // the repeats in the 15 days from `from` on
	}{
		{
			name: "J1", master: j1, from: "2026-03-20", rid: date(2026, 3, 27, 8, 0), due: "2026-03-27 09:30",
			stored: "DUE;TZID=Europe/Berlin:20260320T093000",
			want:   []string{"03-20 09:00 03-20 09:30 current", "03-27 09:00 03-27 09:30 upcoming", "04-03 09:00 04-03 09:30 upcoming"},
		},
		{
			name: "J1 back to 09:00", master: j1, from: "2026-03-20", rid: date(2026, 3, 27, 8, 0), due: "2026-03-30 09:00",
			stored: "DUE;TZID=Europe/Berlin:20260323T080000",
			want:   []string{"03-20 09:00 03-23 08:00 current", "03-27 09:00 03-30 09:00 upcoming", "04-03 09:00 04-06 08:00 upcoming"},
		},
		{
			name: "J2 spring", master: weekly("20260321T220000", "20260322T060000"), from: "2026-03-21",
			rid: date(2026, 3, 28, 21, 0), due: "2026-03-28 22:30", stored: "DUE;TZID=Europe/Berlin:20260321T223000",
			want: []string{"03-21 22:00 03-21 22:30 current", "03-28 22:00 03-28 22:30 upcoming", "04-04 22:00 04-04 22:30 upcoming"},
		},
		{
			name: "autumn", master: weekly("20261017T220000", "20261018T060000"), from: "2026-10-17",
			rid: date(2026, 10, 24, 20, 0), due: "2026-10-24 23:00", stored: "DUE;TZID=Europe/Berlin:20261017T230000",
			want: []string{"10-17 22:00 10-17 23:00 current", "10-24 22:00 10-24 23:00 upcoming", "10-31 22:00 10-31 23:00 upcoming"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, caldavtest.Options{})
			id := seedBerlin(t, e, tc.master)
			_, _, err := allRepeatsAt(t, e, id, tc.rid, func(in *domain.TodoInput) { in.Due = ptr(berlin(t, tc.due)) })
			mustNoErr(t, err)
			checkStored(t, "series", storedObject(t, e, id), []string{tc.master[0], tc.stored}, nil)
			from := berlin(t, tc.from+" 00:00")
			if got := repeatSpans(t, e, id, from, from.AddDate(0, 0, 15), "Europe/Berlin"); !slices.Equal(got, tc.want) {
				t.Errorf("repeats = %q; want %q", got, tc.want)
			}
		})
	}
}

// TestAllRepeatsFromLaterZones checks the zones of "All repeats" saved at a
// later repeat R of a task series, ported from the client's former
// computation of them (FR-16, FR-17, FR-18). Another zone moves the series
// from R's wall clock as shown, in the old zone, to the one entered, in the
// new zone, so it keeps its clock whatever the zones' offsets do between its
// current repeat and R. Panama's name counts as a zone change from New York,
// though R's instant stays. A repeat that loses its time moves the series by
// New York's days, and a zone named for the start alone leaves the due in
// its own.
func TestAllRepeatsFromLaterZones(t *testing.T) {
	t.Parallel()
	// Due Tuesdays at 18:00 in New York: on summer time at the current
	// repeat, 27 October 2026, and on winter time at R, 3 November.
	weekly := []string{"DUE;TZID=America/New_York:20261027T180000", "RRULE:FREQ=WEEKLY"}
	nov3 := date(2026, 11, 3, 23, 0)
	// due returns an edit that saves the due at, in zone where not "".
	due := func(at time.Time, zone string) func(in *domain.TodoInput) {
		return func(in *domain.TodoInput) {
			in.Due = &at
			if zone != "" {
				in.Timezone, in.DueTimezone = &zone, &zone
			}
		}
	}
	dateDue := func(in *domain.TodoInput) { in.Due, in.DueAllDay = ptr(date(2026, 11, 3, 0, 0)), true }
	for _, tc := range []struct {
		name      string
		master    []string // weekly where nil
		overrides [][]string
		rid       time.Time // R; nov3 where zero
		edit      func(in *domain.TodoInput)
		stored    []string
		spans     []string // the first two repeats in UTC, unchecked where nil
	}{
		{
			name: "12 keeps 18:00 in Tokyo", edit: due(date(2026, 11, 3, 9, 0), "Asia/Tokyo"),
			stored: []string{"DUE;TZID=Asia/Tokyo:20261027T180000"},
			spans:  []string{"10-27 09:00 10-27 09:00 current", "11-03 09:00 11-03 09:00 upcoming"},
		},
		{
			name: "13 keeps 18:00 in Berlin", edit: due(date(2026, 11, 3, 17, 0), "Europe/Berlin"),
			stored: []string{"DUE;TZID=Europe/Berlin:20261027T180000"},
			spans:  []string{"10-27 17:00 10-27 17:00 current", "11-03 17:00 11-03 17:00 upcoming"},
		},
		{
			name: "14 keeps 18:00 in Chicago", edit: due(date(2026, 11, 4, 0, 0), "America/Chicago"),
			stored: []string{"DUE;TZID=America/Chicago:20261027T180000"},
			spans:  []string{"10-27 23:00 10-27 23:00 current", "11-04 00:00 11-04 00:00 upcoming"},
		},
		{
			name: "15 keeps 18:00 in Panama, R's instant kept", edit: due(nov3, "America/Panama"),
			stored: []string{"DUE;TZID=America/Panama:20261027T180000"},
			spans:  []string{"10-27 23:00 10-27 23:00 current", "11-03 23:00 11-03 23:00 upcoming"},
		},
		{
			name: "16 moves from the old wall clock to the new", edit: due(date(2026, 11, 4, 0, 0), "Asia/Tokyo"),
			stored: []string{"DUE;TZID=Asia/Tokyo:20261028T090000"},
			spans:  []string{"10-28 00:00 10-28 00:00 current", "11-04 00:00 11-04 00:00 upcoming"},
		},
		{
			name: "18 a week later in its own zone", edit: due(date(2026, 11, 10, 23, 0), ""),
			stored: []string{"DUE;TZID=America/New_York:20261103T180000"},
			spans:  []string{"11-03 23:00 11-03 23:00 current", "11-10 23:00 11-10 23:00 upcoming"},
		},
		{
			name: "18 19:00 in its own zone", edit: due(date(2026, 11, 4, 0, 0), ""),
			stored: []string{"DUE;TZID=America/New_York:20261027T190000"},
			spans:  []string{"10-27 23:00 10-27 23:00 current", "11-04 00:00 11-04 00:00 upcoming"},
		},
		{
			name: "19 a repeat that loses its time, by New York's days", edit: dateDue,
			stored: []string{"DUE;VALUE=DATE:20261027"},
			spans:  []string{"10-27 10-27 current", "11-03 11-03 upcoming"},
		},
		{
			name:      "19 also from a repeat another app moved an hour",
			master:    []string{"DUE;TZID=America/New_York:20261027T170000", "RRULE:FREQ=WEEKLY"},
			overrides: [][]string{{"RECURRENCE-ID;TZID=America/New_York:20261103T170000", "DUE;TZID=America/New_York:20261103T180000"}},
			rid:       date(2026, 11, 3, 22, 0), edit: dateDue,
			stored: []string{"DUE;VALUE=DATE:20261027"},
		},
		{
			name: "H1 a start zone alone, the due kept in New York",
			master: []string{
				"DTSTART;TZID=America/New_York:20261027T180000", "DUE;TZID=America/New_York:20261027T183000", "RRULE:FREQ=WEEKLY",
			},
			edit: func(in *domain.TodoInput) {
				in.Start, in.Due = ptr(nov3), ptr(date(2026, 11, 3, 23, 30))
				in.Timezone, in.DueTimezone = ptr("America/Panama"), ptr("America/New_York")
			},
			stored: []string{"DTSTART;TZID=America/Panama:20261027T180000", "DUE;TZID=America/New_York:20261027T193000"},
			spans:  []string{"10-27 23:00 10-27 23:30 current", "11-03 23:00 11-03 23:30 upcoming"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, caldavtest.Options{})
			master, rid := tc.master, tc.rid
			if master == nil {
				master = weekly
			}
			if rid.IsZero() {
				rid = nov3
			}
			id := seedSeries(t, e, master, tc.overrides...)
			_, _, err := allRepeatsAt(t, e, id, rid, tc.edit)
			mustNoErr(t, err)
			checkStored(t, "series", storedObject(t, e, id), tc.stored, nil)
			if tc.spans == nil {
				return
			}
			got := repeatSpans(t, e, id, date(2026, 10, 26, 0, 0), date(2026, 11, 12, 0, 0), "UTC")
			if first := got[:min(len(got), 2)]; !slices.Equal(first, tc.spans) {
				t.Errorf("first repeats = %q; want %q", first, tc.spans)
			}
		})
	}
}

// TestAllRepeatsFromLaterKeepsOtherAppsOverrides checks that "All repeats"
// saved at a later repeat R keeps the overrides another app wrote, with
// their notes and alarms (FR-17): the current repeat's moves along and takes
// the changed fields, unbumped, as it only moved; R's takes the dates
// entered and the changed fields, its SEQUENCE and LAST-MODIFIED bumped, as
// an edited event exception's.
func TestAllRepeatsFromLaterKeepsOtherAppsOverrides(t *testing.T) {
	t.Parallel()
	e := newEnv(t, caldavtest.Options{})
	id := seedBerlin(t, e, berlinMonThu, curOwn, thuOwn)
	_, _, err := allRepeatsAt(t, e, id, thursday, func(in *domain.TodoInput) {
		in.Title = "New"
		in.Start, in.Due = ptr(berlin(t, "2026-10-08 10:00")), ptr(berlin(t, "2026-10-08 11:00"))
	})
	mustNoErr(t, err)
	checkStored(t, "series", storedObject(t, e, id), []string{
		"DTSTART;TZID=Europe/Berlin:20261005T100000",
		"RECURRENCE-ID;TZID=Europe/Berlin:20261005T100000", "DESCRIPTION:Cur alarm",
		"RECURRENCE-ID;TZID=Europe/Berlin:20261008T100000",
		"DTSTART;TZID=Europe/Berlin:20261008T100000", "DUE;TZID=Europe/Berlin:20261008T110000",
		"DESCRIPTION:Thu alarm",
	}, []string{"DUE;TZID=Europe/Berlin:20261008T120000"})
	checkFields(t, e, id, todoFields{"New", "", ""}, map[string]todoFields{
		"20261005T100000": {"New", "Cur notes", ""},
		"20261008T100000": {"New", "Thu notes", ""},
	})
	thu := overrideAt(t, e, id, "20261008T100000")
	if seq, mod := propLine(thu, ical.PropSequence), propLine(thu, ical.PropLastModified); seq != "SEQUENCE:1" ||
		mod != "LAST-MODIFIED:20250301T120000Z" {
		t.Errorf("R's override has %q, %q; want SEQUENCE:1 and LAST-MODIFIED at the change", seq, mod)
	}
	if seq := propLine(overrideAt(t, e, id, "20261005T100000"), ical.PropSequence); seq != "" {
		t.Errorf("the current repeat's override has %q; want no SEQUENCE", seq)
	}
}

// TestAllRepeatsFromLaterFields checks the fields "All repeats" saved at a
// later repeat R writes into R's override, another app's, with its dates as
// they are (FR-17): those that differ from the series', bumping it, as for a
// change from the current repeat. So the series' own title typed back at R
// leaves R's own one, where an event's exception would take it.
func TestAllRepeatsFromLaterFields(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		edit         func(in *domain.TodoInput)
		title, notes string
		seq          string
	}{
		{name: "a new title", edit: func(in *domain.TodoInput) { in.Title = "New" }, title: "New", notes: "Thu notes", seq: "SEQUENCE:1"},
		{name: "the series' title typed back", edit: func(in *domain.TodoInput) { in.Title = "Series" }, title: "Thu own", notes: "Thu notes"},
		{
			name: "new notes", edit: func(in *domain.TodoInput) { in.Description = "New notes" }, title: "Thu own", notes: "New notes",
			seq: "SEQUENCE:1",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, caldavtest.Options{})
			id := seedBerlin(t, e, berlinMonThu, thuOwn)
			_, _, err := allRepeatsAt(t, e, id, thursday, tc.edit)
			mustNoErr(t, err)
			thu := overrideAt(t, e, id, "20261008T080000")
			if got := (todoFields{text(thu.Props, ical.PropSummary), text(thu.Props, ical.PropDescription), ""}); got != (todoFields{tc.title, tc.notes, ""}) {
				t.Errorf("R's override = %+v; want %q, %q", got, tc.title, tc.notes)
			}
			if seq := propLine(thu, ical.PropSequence); seq != tc.seq {
				t.Errorf("R's override has %q; want %q", seq, tc.seq)
			}
			checkStored(t, "series", storedObject(t, e, id), []string{
				"DTSTART;TZID=Europe/Berlin:20261005T080000", "DTSTART;TZID=Europe/Berlin:20261008T080000",
				"DUE;TZID=Europe/Berlin:20261008T120000",
			}, nil)
		})
	}
}

// TestAllRepeatsFromLaterBumpsDatesAlone checks that R's override, another
// app's, gets its SEQUENCE and LAST-MODIFIED bumped where it takes the dates
// entered alone, as an edited event exception does (FR-17).
func TestAllRepeatsFromLaterBumpsDatesAlone(t *testing.T) {
	t.Parallel()
	e := newEnv(t, caldavtest.Options{})
	id := seedBerlin(t, e, berlinMonThu, thuOwn)
	_, _, err := allRepeatsAt(t, e, id, thursday, func(in *domain.TodoInput) { in.Due = ptr(berlin(t, "2026-10-08 10:00")) })
	mustNoErr(t, err)
	thu := overrideAt(t, e, id, "20261008T080000")
	if seq, due := propLine(thu, ical.PropSequence), propLine(thu, ical.PropDue); seq != "SEQUENCE:1" ||
		due != "DUE;TZID=Europe/Berlin:20261008T100000" {
		t.Errorf("R's override has %q, %q; want SEQUENCE:1 and the due entered", seq, due)
	}
}

// TestAllRepeatsFromLaterJudgesAgainstRepeat checks that "All repeats" saved
// at a later repeat R judges whether the dates changed, and fills in the
// missing ones, against R as shown, not the current repeat (FR-16, FR-17):
// R's dates as shown move nothing, the current repeat's dates entered at R
// move the series by the distance between them, and a body without a start
// keeps R's.
func TestAllRepeatsFromLaterJudgesAgainstRepeat(t *testing.T) {
	t.Parallel()
	t.Run("R's own dates move nothing", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, caldavtest.Options{})
		id := seedBerlin(t, e, berlinMonThu)
		_, _, err := allRepeatsAt(t, e, id, thursday, func(in *domain.TodoInput) { in.Title = "New" })
		mustNoErr(t, err)
		checkStored(t, "series", storedObject(t, e, id), []string{"DTSTART;TZID=Europe/Berlin:20261005T080000", "SUMMARY:New"}, nil)
	})
	t.Run("the current repeat's dates entered at R move the series", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, caldavtest.Options{})
		id := seedBerlin(t, e, berlinMonThu)
		_, _, err := allRepeatsAt(t, e, id, thursday, func(in *domain.TodoInput) {
			in.Start, in.Due = ptr(berlin(t, "2026-10-05 08:00")), ptr(berlin(t, "2026-10-05 09:00"))
		})
		mustNoErr(t, err)
		checkStored(t, "series", storedObject(t, e, id), []string{"DTSTART;TZID=Europe/Berlin:20261002T080000", "BYDAY=FR,MO"}, nil)
	})
	t.Run("a body without a start keeps R's", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, caldavtest.Options{})
		id := seedBerlin(t, e, berlinMonThu, berlinOverride("20261008", "10:00", "11:00"))
		_, _, err := allRepeatsAt(t, e, id, thursday, func(in *domain.TodoInput) {
			in.Title, in.Start, in.StartOmitted, in.Due = "New", nil, true, ptr(berlin(t, "2026-10-08 11:00"))
		})
		mustNoErr(t, err)
		checkStored(t, "series", storedObject(t, e, id),
			[]string{"DTSTART;TZID=Europe/Berlin:20261005T080000", "DTSTART;TZID=Europe/Berlin:20261008T100000"},
			[]string{"DTSTART;TZID=Europe/Berlin:20261005T100000"})
	})
}

// TestAllRepeatsFromLaterRefuses checks that "All repeats" saved at a repeat
// that is no open one of its series any more is a conflict, as the routes of
// one repeat refuse it, and that a later repeat is not completed or
// cancelled that way, as on those routes: nothing is written (FR-17,
// NFR-26).
func TestAllRepeatsFromLaterRefuses(t *testing.T) {
	t.Parallel()
	for _, tc := range staleRepeats {
		t.Run("stale: "+tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, caldavtest.Options{})
			id := seedSeries(t, e, tc.master, tc.overrides...)
			seeded := storedObject(t, e, id)
			f := listedTodo(t, e, id)
			in := editInput(&f)
			in.Status, in.InstanceStart = domain.TodoNeedsAction, &tc.rid // the view showed the series open
			e.mock.ResetCounts()
			_, _, err := e.svc.UpdateTodo(t.Context(), id, f.ETag, in)
			mustErr(t, err, domain.ErrConflict)
			mustWriteNothing(t, e, id, seeded)
		})
	}
	// A monthly rule on the 5th cannot follow a move to the 6th: only that
	// repeat could move there (FR-17).
	t.Run("a move the rule cannot follow", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, caldavtest.Options{})
		id := seedBerlin(t, e, []string{
			"DTSTART;TZID=Europe/Berlin:20261005T080000", "DUE;TZID=Europe/Berlin:20261005T090000", "RRULE:FREQ=MONTHLY;BYMONTHDAY=5",
		})
		seeded := storedObject(t, e, id)
		e.mock.ResetCounts()
		_, _, err := allRepeatsAt(t, e, id, date(2026, 11, 5, 7, 0), func(in *domain.TodoInput) {
			in.Start, in.Due = ptr(berlin(t, "2026-11-06 08:00")), ptr(berlin(t, "2026-11-06 09:00"))
		})
		mustErr(t, err, domain.ErrSeriesMoveUnsupported)
		mustWriteNothing(t, e, id, seeded)
	})
	for _, status := range []string{domain.TodoCompleted, domain.TodoCancelled} {
		t.Run("a later repeat "+status, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, caldavtest.Options{})
			id := seedBerlin(t, e, berlinMonThu)
			seeded := storedObject(t, e, id)
			e.mock.ResetCounts()
			_, _, err := allRepeatsAt(t, e, id, thursday, func(in *domain.TodoInput) { in.Status = status })
			mustErr(t, err, domain.ErrInvalidInput)
			mustWriteNothing(t, e, id, seeded)
		})
	}
}

// TestMoveFromRefusedLeavesCalendar checks that moveFrom refuses a move
// from a later repeat that puts the series' current repeat on another app's
// completion, which stays, and leaves the calendar as it was, as move does
// (FR-17): the repeat of the 17th moved back a week moves the current one,
// the 10th, onto the 3rd, and the series' start from the 24th to there.
func TestMoveFromRefusedLeavesCalendar(t *testing.T) {
	t.Parallel()
	s, cal := testSeries(t, []string{"DTSTART:20250224T090000Z", "RRULE:FREQ=WEEKLY"},
		[]string{"RECURRENCE-ID:20250224T090000Z", "STATUS:COMPLETED"},
		[]string{"RECURRENCE-ID:20250303T090000Z", "STATUS:COMPLETED"})
	cur, _, err := s.current()
	mustNoErr(t, err)
	at, found, err := s.repeatAt(date(2025, 3, 17, 9, 0))
	if err != nil || !found {
		t.Fatalf("repeatAt = %v, %v; want the repeat of the 17th", found, err)
	}
	before := encodeCal(t, cal)
	err = s.moveFrom(cal, cur, at, domain.TodoInput{Start: ptr(date(2025, 3, 10, 9, 0))})
	mustErr(t, err, errMoveOntoRepeat)
	if after := encodeCal(t, cal); after != before {
		t.Errorf("calendar after the refused move:\n%s\nwant it as it was:\n%s", after, before)
	}
}

// TestAllRepeatsAtCurrentIsTodaysPath checks that instanceStart naming the
// current repeat is the change of the series from it, as without it (FR-17).
func TestAllRepeatsAtCurrentIsTodaysPath(t *testing.T) {
	t.Parallel()
	saved := func(instance *time.Time) string {
		t.Helper()
		e := newEnv(t, caldavtest.Options{})
		id := seedBerlin(t, e, berlinMonThu, thuOwn)
		f := listedTodo(t, e, id)
		in := movedBy(&f, time.Hour)
		in.InstanceStart = instance
		_, _, err := e.svc.UpdateTodo(t.Context(), id, f.ETag, in)
		mustNoErr(t, err)
		return storedObject(t, e, id)
	}
	got, want := saved(ptr(date(2026, 10, 5, 6, 0))), saved(nil)
	if got != want {
		t.Errorf("saved at the current repeat:\n%s\nwant it as without instanceStart:\n%s", got, want)
	}
	checkStored(t, "series", got, []string{"DTSTART;TZID=Europe/Berlin:20261005T090000"}, nil)
}

// TestSameLengthFromEveryRepeat checks that one edit gives a task series one
// length, wherever it is saved (FR-16, FR-17): at the current repeat another
// app moved, at a later repeat with "All repeats", and at a later repeat
// with "This and following", each shown from 10:00 to 11:00 and saved from
// 12:00 to 15:00 there.
func TestSameLengthFromEveryRepeat(t *testing.T) {
	t.Parallel()
	// span returns DUE minus DTSTART of the master of the todo id as stored.
	span := func(t *testing.T, e *env, id string) time.Duration {
		t.Helper()
		c := mainComponent(mustParse(t, storedObject(t, e, id)), ical.CompToDo)
		start, err := parseDateProp(c.Props.Get(ical.PropDateTimeStart))
		mustNoErr(t, err)
		due, err := parseDateProp(c.Props.Get(ical.PropDue))
		mustNoErr(t, err)
		return due.t.Sub(start.t)
	}
	entered := func(t *testing.T, day string) func(in *domain.TodoInput) {
		t.Helper()
		return func(in *domain.TodoInput) {
			in.Start, in.Due = ptr(berlin(t, day+" 12:00")), ptr(berlin(t, day+" 15:00"))
		}
	}
	for _, tc := range []struct {
		name string
		save func(t *testing.T, e *env) string // returns the ID of the series that takes the length
	}{
		{name: "the current repeat another app moved", save: func(t *testing.T, e *env) string {
			t.Helper()
			id := seedBerlin(t, e, berlinMonThu, berlinOverride("20261005", "10:00", "11:00"))
			f := listedTodo(t, e, id)
			in := editInput(&f)
			entered(t, "2026-10-05")(&in)
			_, _, err := e.svc.UpdateTodo(t.Context(), id, f.ETag, in)
			mustNoErr(t, err)
			return id
		}},
		{name: "a later repeat", save: func(t *testing.T, e *env) string {
			t.Helper()
			id := seedBerlin(t, e, berlinMonThu, berlinOverride("20261008", "10:00", "11:00"))
			_, _, err := allRepeatsAt(t, e, id, thursday, entered(t, "2026-10-08"))
			mustNoErr(t, err)
			return id
		}},
		{name: "this and following", save: func(t *testing.T, e *env) string {
			t.Helper()
			id := seedBerlin(t, e, berlinMonThu, berlinOverride("20261008", "10:00", "11:00"))
			res, _ := updateTodoFollowing(t, e, id, thursday, entered(t, "2026-10-08"))
			return res.Todo.ID
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, caldavtest.Options{})
			if got := span(t, e, tc.save(t, e)); got != 3*time.Hour {
				t.Errorf("series' length = %v; want 3h", got)
			}
		})
	}
}

// TestAllRepeatsFromLaterUndo checks that the undo of "All repeats" saved at
// a later repeat restores the resource as read (FR-17).
func TestAllRepeatsFromLaterUndo(t *testing.T) {
	t.Parallel()
	e := newEnv(t, caldavtest.Options{})
	id := seedBerlin(t, e, berlinMonThu, curOwn, thuOwn)
	seeded := storedObject(t, e, id)
	_, snap, err := allRepeatsAt(t, e, id, thursday, func(in *domain.TodoInput) {
		in.Title = "New"
		in.Start, in.Due = ptr(berlin(t, "2026-10-08 10:00")), ptr(berlin(t, "2026-10-08 11:00"))
	})
	mustNoErr(t, err)
	if snap == nil {
		t.Fatal("snapshot = nil; want one")
	}
	_, err = e.svc.RestoreTodo(t.Context(), *snap)
	mustNoErr(t, err)
	if got := storedObject(t, e, id); got != seeded {
		t.Errorf("restored:\n%s\nwant as seeded:\n%s", got, seeded)
	}
}

// TestAllRepeatsFromLaterEdges checks "All repeats" saved at a later repeat
// that lies off the rule, which moves the series from its current repeat as
// any later one does, and at the last repeat before the rule's UNTIL, whose
// move the UNTIL follows (FR-17).
func TestAllRepeatsFromLaterEdges(t *testing.T) {
	t.Parallel()
	t.Run("a repeat off the rule", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, caldavtest.Options{})
		id := seedBerlin(t, e, []string{
			"DTSTART;TZID=Europe/Berlin:20261005T080000", "DUE;TZID=Europe/Berlin:20261005T090000", "RRULE:FREQ=WEEKLY",
		}, []string{
			"RECURRENCE-ID;TZID=Europe/Berlin:20261007T080000",
			"DTSTART;TZID=Europe/Berlin:20261007T080000", "DUE;TZID=Europe/Berlin:20261007T090000", "SUMMARY:Off",
		})
		_, _, err := allRepeatsAt(t, e, id, date(2026, 10, 7, 6, 0), func(in *domain.TodoInput) {
			in.Start, in.Due = ptr(berlin(t, "2026-10-07 09:00")), ptr(berlin(t, "2026-10-07 10:00"))
		})
		mustNoErr(t, err)
		want := []string{"10-05 09:00 10-05 10:00 current", "10-07 09:00 10-07 10:00 upcoming", "10-12 09:00 10-12 10:00 upcoming"}
		if got := repeatSpans(t, e, id, berlin(t, "2026-10-05 00:00"), berlin(t, "2026-10-14 00:00"), "Europe/Berlin"); !slices.Equal(got, want) {
			t.Errorf("repeats = %q; want %q", got, want)
		}
	})
	t.Run("the last repeat before UNTIL", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, caldavtest.Options{})
		id := seedBerlin(t, e, []string{
			"DTSTART;TZID=Europe/Berlin:20261005T080000", "DUE;TZID=Europe/Berlin:20261005T090000",
			"RRULE:FREQ=WEEKLY;BYDAY=MO,TH;UNTIL=20261008T235959Z",
		})
		_, _, err := allRepeatsAt(t, e, id, thursday, func(in *domain.TodoInput) {
			in.Start, in.Due = ptr(berlin(t, "2026-10-09 08:00")), ptr(berlin(t, "2026-10-09 09:00"))
		})
		mustNoErr(t, err)
		checkStored(t, "series", storedObject(t, e, id), []string{"UNTIL=20261009T235959Z", "BYDAY=TU,FR"}, nil)
		want := []string{"10-06 08:00 10-06 09:00 current", "10-09 08:00 10-09 09:00 upcoming"}
		if got := repeatSpans(t, e, id, berlin(t, "2026-10-05 00:00"), berlin(t, "2026-10-21 00:00"), "Europe/Berlin"); !slices.Equal(got, want) {
			t.Errorf("repeats = %q; want %q", got, want)
		}
	})
}

// TestRepeatRoutesIgnoreInstanceStart checks that the routes of one repeat
// ignore instanceStart, as their path names the repeat (FR-17): "This and
// following" at the current repeat is the change of the series from it, and
// so is a detach at the last repeat, measured there.
func TestRepeatRoutesIgnoreInstanceStart(t *testing.T) {
	t.Parallel()
	t.Run("this and following at the current repeat", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, caldavtest.Options{})
		id := seedBerlin(t, e, berlinMonThu)
		updateTodoFollowing(t, e, id, date(2026, 10, 5, 6, 0), func(in *domain.TodoInput) {
			shiftedBy(time.Hour)(in)
			in.InstanceStart = ptr(thursday)
		})
		got := repeatSpans(t, e, id, berlin(t, "2026-10-05 00:00"), berlin(t, "2026-10-16 00:00"), "Europe/Berlin")
		if want := monThuSpans([][2]string{{"09:00", "10:00"}, {"09:00", "10:00"}, {"09:00", "10:00"}, {"09:00", "10:00"}}...); !slices.Equal(got, want) {
			t.Errorf("repeats = %q; want %q", got, want)
		}
	})
	t.Run("a detach at the last repeat", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, caldavtest.Options{})
		id := seedBerlin(t, e, []string{
			"DTSTART;TZID=Europe/Berlin:20261005T080000", "DUE;TZID=Europe/Berlin:20261005T090000", "RRULE:FREQ=WEEKLY;COUNT=1",
		})
		f := listedTodo(t, e, id)
		in := movedBy(&f, time.Hour)
		in.InstanceStart = ptr(thursday)
		_, _, err := e.svc.DetachTodoOccurrence(t.Context(), id, f.ETag, date(2026, 10, 5, 6, 0), in)
		mustNoErr(t, err)
		checkStored(t, "series", storedObject(t, e, id), []string{"DTSTART;TZID=Europe/Berlin:20261005T090000"}, nil)
	})
}

// TestMoveCompletionShownElsewhere checks that a move of all repeats of a
// task series from a current repeat that is done, another app's completion
// on the rule shown away from its rule date, moves the series from that rule
// date to the dates entered, as from a done repeat shown there, and leaves
// the completion where it is, as history (FR-17): an open series whose
// repeats other apps all completed reports its last, done one, here one
// shown at 15:00 instead of 09:00. Moved, the series is open at the dates
// entered, as a completed series reopened from its anchor is. So is a change
// of its due alone: the series' repeat then lies at the start shown, off the
// completion's RECURRENCE-ID, so the completion holds none of the series'
// repeats (see keepApart). As the series follows the dates entered there, it
// takes their value type, also the other one the completion is shown in,
// and a weekly rule's days their weekday, where an open repeat shown
// elsewhere keeps both (see moveShown).
func TestMoveCompletionShownElsewhere(t *testing.T) {
	t.Parallel()
	master := []string{"DTSTART:20250310T090000Z", "RRULE:FREQ=DAILY;COUNT=2"}
	done := []string{"RECURRENCE-ID:20250310T090000Z", "STATUS:COMPLETED"}
	elsewhere := []string{"RECURRENCE-ID:20250311T090000Z", "DTSTART:20250311T150000Z", "STATUS:COMPLETED", "SUMMARY:Elsewhere"}
	// checkCompletion asserts that the completion shown elsewhere stayed as
	// it was, without a due of its own.
	checkCompletion := func(t *testing.T, e *env, id string) {
		t.Helper()
		ov := overrideAt(t, e, id, "20250311T090000Z")
		for name, want := range map[string]string{
			ical.PropDateTimeStart: "DTSTART:20250311T150000Z", ical.PropDue: "",
			ical.PropStatus: "STATUS:COMPLETED", ical.PropSummary: "SUMMARY:Elsewhere",
		} {
			if got := propLine(ov, name); got != want {
				t.Errorf("completion %s = %q; want %q", name, got, want)
			}
		}
	}
	t.Run("a drag reopens the series at the dates entered", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, caldavtest.Options{})
		id := seedSeries(t, e, master, done, elsewhere)
		if f := listedTodo(t, e, id); !sameTime(f.Start, ptr(date(2025, 3, 11, 15, 0))) || f.RecurrenceID != nil {
			t.Fatalf("listed series = %+v; want it all done, at its last repeat as shown", f)
		}
		got := moveListed(t, e, id, 24*time.Hour)
		if moved := ptr(date(2025, 3, 12, 15, 0)); !sameTime(got.Start, moved) || !sameTime(got.RecurrenceID, moved) {
			t.Errorf("moved series = %+v; want it open at %v", got, moved)
		}
		checkStored(t, "series", storedObject(t, e, id), []string{
			"DTSTART:20250312T150000Z", "RRULE:FREQ=DAILY;COUNT=1\r\n", "RECURRENCE-ID:20250310T090000Z",
		}, []string{"RECURRENCE-ID:20250312", "DTSTART:20250312T090000Z"})
		checkCompletion(t, e, id)
		occs, err := e.svc.ListTodoOccurrences(t.Context(), e.cals["tasks"], date(2025, 3, 10, 0, 0), date(2025, 3, 14, 0, 0))
		mustNoErr(t, err)
		checkTodoOccurrences(t, occs,
			[]time.Time{date(2025, 3, 10, 9, 0), date(2025, 3, 11, 15, 0), date(2025, 3, 12, 15, 0)},
			[]string{domain.OccurrenceDone, domain.OccurrenceDone, domain.OccurrenceCurrent})
	})
	t.Run("a change of its due alone reopens it at the dates entered", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, caldavtest.Options{})
		id := seedSeries(t, e, master, done, elsewhere)
		f := listedTodo(t, e, id)
		in := editInput(&f)
		in.Due = ptr(date(2025, 3, 11, 16, 0))
		got, _, err := e.svc.UpdateTodo(t.Context(), id, f.ETag, in)
		mustNoErr(t, err)
		if at := ptr(date(2025, 3, 11, 15, 0)); !sameTime(got.Start, at) || !sameTime(got.Due, in.Due) || !sameTime(got.RecurrenceID, at) {
			t.Errorf("changed series = %+v; want it open at %v to %v", got, at, in.Due)
		}
		checkStored(t, "series", storedObject(t, e, id), []string{
			"DTSTART:20250311T150000Z\r\nDUE:20250311T160000Z", "RRULE:FREQ=DAILY;COUNT=1\r\n",
		}, []string{"DTSTART:20250310T090000Z"})
		checkCompletion(t, e, id)
	})
	// A drag keeps the value type the completion is shown in, a date, so the
	// timed series becomes all-day, and every reference converts to a date,
	// the completions' RECURRENCE-IDs too (see retypeRefs).
	t.Run("a drag of a completion shown on a date makes the series all-day", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, caldavtest.Options{})
		id := seedSeries(t, e, master, done,
			[]string{"RECURRENCE-ID:20250311T090000Z", "DTSTART;VALUE=DATE:20250311", "STATUS:COMPLETED"})
		if f := listedTodo(t, e, id); !sameTime(f.Start, ptr(date(2025, 3, 11, 0, 0))) || !f.StartAllDay {
			t.Fatalf("listed series = %+v; want it at its last repeat as shown, on 11 March", f)
		}
		got := moveListed(t, e, id, 24*time.Hour)
		if moved := ptr(date(2025, 3, 12, 0, 0)); !sameTime(got.Start, moved) || !got.StartAllDay || !sameTime(got.RecurrenceID, moved) {
			t.Errorf("moved series = %+v; want it open on %v, all-day", got, moved)
		}
		checkStored(t, "series", storedObject(t, e, id), []string{
			"DTSTART;VALUE=DATE:20250312", "RRULE:FREQ=DAILY;COUNT=1\r\n",
			"RECURRENCE-ID;VALUE=DATE:20250310", "RECURRENCE-ID;VALUE=DATE:20250311", "DTSTART;VALUE=DATE:20250311",
		}, []string{"T090000Z"})
	})
	// The rule moves from the completion's RECURRENCE-ID, a Monday, to the
	// dates entered on the Wednesday it is shown on: its day follows, also
	// for a change of the due alone, which keeps the start shown.
	t.Run("a change of its due alone moves a weekly rule onto the day the completion is shown on", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, caldavtest.Options{})
		id := seedSeries(t, e,
			[]string{"DTSTART:20250310T090000Z", "DUE:20250310T100000Z", "RRULE:FREQ=WEEKLY;BYDAY=MO;COUNT=2"}, done,
			[]string{"RECURRENCE-ID:20250317T090000Z", "DTSTART:20250319T090000Z", "STATUS:COMPLETED"})
		f := listedTodo(t, e, id)
		if !sameTime(f.Start, ptr(date(2025, 3, 19, 9, 0))) || f.RecurrenceID != nil {
			t.Fatalf("listed series = %+v; want it all done, at its last repeat as shown, Wednesday 19 March", f)
		}
		in := editInput(&f)
		in.Due = ptr(date(2025, 3, 19, 11, 0))
		got, _, err := e.svc.UpdateTodo(t.Context(), id, f.ETag, in)
		mustNoErr(t, err)
		if at := ptr(date(2025, 3, 19, 9, 0)); !sameTime(got.Start, at) || !sameTime(got.Due, in.Due) || !sameTime(got.RecurrenceID, at) {
			t.Errorf("changed series = %+v; want it open at %v to %v", got, at, in.Due)
		}
		checkStored(t, "series", storedObject(t, e, id), []string{
			"DTSTART:20250319T090000Z\r\nDUE:20250319T110000Z", "RRULE:FREQ=WEEKLY;BYDAY=WE;COUNT=1\r\n",
			"RECURRENCE-ID:20250317T090000Z",
		}, []string{"BYDAY=MO"})
	})
}

// TestMoveOffRuleCompletionRefused checks that a move of all repeats of a
// task series from a current repeat that is done and off the rule is
// refused with ErrSeriesMoveUnsupported, writing nothing (FR-17): an open
// series whose repeats other apps all completed, its last completion at
// 15:00 off its 09:00 rule and every instance after it excluded, reports
// that completion. It stays where it is, as history, and the rule cannot
// start off its days, so no repeat of the series would be open at the dates
// entered: a drag would leave none open and answer with a time nobody
// entered, a move by an hour would show nothing moved, and a change of the
// due alone would lose that due.
func TestMoveOffRuleCompletionRefused(t *testing.T) {
	t.Parallel()
	offRule := []string{"RECURRENCE-ID:20250310T150000Z", "DTSTART:20250310T150000Z", "STATUS:COMPLETED"}
	for _, series := range []struct {
		name      string
		master    []string
		overrides [][]string
	}{
		{
			name:      "the rule's instance before it completed",
			master:    []string{"DTSTART:20250310T090000Z", "RRULE:FREQ=DAILY;COUNT=2", "EXDATE:20250311T090000Z"},
			overrides: [][]string{{"RECURRENCE-ID:20250310T090000Z", "STATUS:COMPLETED"}, offRule},
		},
		{
			name:      "every instance of the rule excluded",
			master:    []string{"DTSTART:20250310T090000Z", "RRULE:FREQ=DAILY;COUNT=2", "EXDATE:20250310T090000Z,20250311T090000Z"},
			overrides: [][]string{offRule},
		},
	} {
		for _, edit := range []struct {
			name string
			in   func(f *domain.Todo) domain.TodoInput
		}{
			{name: "a drag", in: func(f *domain.Todo) domain.TodoInput { return movedBy(f, 24*time.Hour) }},
			{name: "a move by an hour", in: func(f *domain.Todo) domain.TodoInput { return movedBy(f, time.Hour) }},
			{name: "a change of its due alone", in: func(f *domain.Todo) domain.TodoInput {
				in := editInput(f)
				in.Due = ptr(date(2025, 3, 10, 16, 0))
				return in
			}},
		} {
			t.Run(series.name+", "+edit.name, func(t *testing.T) {
				t.Parallel()
				e := newEnv(t, caldavtest.Options{})
				id := seedSeries(t, e, series.master, series.overrides...)
				f := listedTodo(t, e, id)
				if !sameTime(f.Start, ptr(date(2025, 3, 10, 15, 0))) || f.RecurrenceID != nil {
					t.Fatalf("listed series = %+v; want it open, all done, at its completion off the rule", f)
				}
				seeded := storedObject(t, e, id)
				e.mock.ResetCounts()
				_, _, err := e.svc.UpdateTodo(t.Context(), id, f.ETag, edit.in(&f))
				mustErr(t, err, domain.ErrSeriesMoveUnsupported)
				mustErr(t, err, errMoveDoneOffRule)
				mustWriteNothing(t, e, id, seeded)
			})
		}
	}
}

// TestMoveShownLeavesItsDoneOverride checks that a move of a task series
// from its current repeat another app moved leaves a done override of that
// repeat where it is, as history, as move leaves one of a repeat on its rule
// date (FR-17, A-11): two apps wrote an override of the repeat, the
// anchor's value type an open one that shows it at 15:00, the other a
// completion on its date. The open one moves along and takes the dates
// entered, the completion stays on its date, which the moved series leaves.
func TestMoveShownLeavesItsDoneOverride(t *testing.T) {
	t.Parallel()
	s, cal := testSeries(t, []string{"DTSTART:20250310T090000Z", "RRULE:FREQ=DAILY;COUNT=3"},
		[]string{"RECURRENCE-ID:20250310T090000Z", "DTSTART:20250310T150000Z", "DESCRIPTION:Timed"},
		[]string{"RECURRENCE-ID;VALUE=DATE:20250310", "STATUS:COMPLETED", "DESCRIPTION:Dated"})
	mustNoErr(t, s.move(cal, domain.TodoNeedsAction, domain.TodoInput{Start: ptr(date(2025, 3, 11, 15, 0))}))
	checkStored(t, "series", encodeCal(t, cal), []string{
		"DTSTART:20250311T090000Z", "RRULE:FREQ=DAILY;COUNT=3\r\n",
		"RECURRENCE-ID:20250311T090000Z", "DTSTART:20250311T150000Z", "RECURRENCE-ID;VALUE=DATE:20250310",
	}, []string{"RECURRENCE-ID:20250310T090000Z", "RECURRENCE-ID;VALUE=DATE:20250311"})
	occ, ok := newTodoSeries(cal, s.master).occurrence(date(2025, 3, 11, 9, 0))
	if !ok || occ.done || occ.override == nil || text(occ.override.Props, ical.PropDescription) != "Timed" {
		t.Errorf("moved repeat = %+v, %v; want it open, held by the override \"Timed\"", occ, ok)
	}
}

// TestRowsFor checks what a save of a task series from one of its
// occurrences does with each row of the series, its start and its due
// (FR-16, FR-17): a row the save keeps, and one only the occurrence shown
// has, another app's, stay as the series has them, or lacks them; one
// entered where the occurrence and the series lack it is added; one the
// save leaves out where the series has it is removed; and a save that would
// leave the series without a date of its own is refused.
func TestRowsFor(t *testing.T) {
	t.Parallel()
	at := func(h int) *time.Time { return ptr(date(2026, 10, 8, h, 0)) }
	dueOnly := []string{"DUE:20261005T070000Z", "RRULE:FREQ=WEEKLY;BYDAY=MO,TH"}
	both := []string{"DTSTART:20261005T060000Z", "DUE:20261005T070000Z", "RRULE:FREQ=WEEKLY;BYDAY=MO,TH"}
	for _, tc := range []struct {
		name   string
		series []string
		shown  todoOcc
		in     domain.TodoInput
		want   seriesRows
		err    error
	}{
		{
			name: "a start only the repeat shows stays its own", series: dueOnly,
			shown: todoOcc{start: at(6), due: at(7)}, in: domain.TodoInput{Start: at(8), Due: at(7)},
			want: seriesRows{start: rowKept, due: rowKept},
		},
		{
			name: "a start added at a repeat of a series without one", series: dueOnly,
			shown: todoOcc{due: at(7)}, in: domain.TodoInput{Start: at(6), Due: at(7)},
			want: seriesRows{start: rowAdded, due: rowKept},
		},
		{
			name: "a start added in place of the due", series: dueOnly,
			shown: todoOcc{due: at(7)}, in: domain.TodoInput{Start: at(6)},
			want: seriesRows{start: rowAdded, due: rowRemoved},
		},
		{
			name: "a due removed from a series with both", series: both,
			shown: todoOcc{start: at(6), due: at(7)}, in: domain.TodoInput{Start: at(6)},
			want: seriesRows{start: rowKept, due: rowRemoved},
		},
		{
			name: "the series' only date removed, the start being the repeat's own", series: dueOnly,
			shown: todoOcc{start: at(6), due: at(7)}, in: domain.TodoInput{Start: at(6)},
			err: errRuleNeedsDate,
		},
		{
			name:   "the series' only date removed, the due being the repeat's own",
			series: []string{"DTSTART:20261005T060000Z", "RRULE:FREQ=WEEKLY;BYDAY=MO,TH"},
			shown:  todoOcc{start: at(6), due: at(8)}, in: domain.TodoInput{Due: at(8)},
			err: errRuleNeedsDate,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, _ := testSeries(t, tc.series)
			got, err := s.rowsFor(tc.shown, tc.in)
			if got != tc.want || !errors.Is(err, tc.err) {
				t.Errorf("rowsFor = %+v, %v; want %+v, %v", got, err, tc.want, tc.err)
			}
		})
	}
}

// TestOwnRow checks which occurrences of a task series show a row of their
// own, a date the series lacks, as another app writes one into an override
// (FR-17): a start in a series anchored on DUE, a due in one without DUE and
// DURATION; neither the rows the series has, nor an occurrence without an
// override. withoutOwnRows leaves such a row out of a save with both, as it
// goes into the override alone.
func TestOwnRow(t *testing.T) {
	t.Parallel()
	const rule = "RRULE:FREQ=WEEKLY;BYDAY=MO,TH"
	for _, tc := range []struct {
		name     string
		series   []string
		override []string // none where nil
		want     bool
		keeps    [2]bool // the rows, {start, due}, withoutOwnRows keeps of a save with both
	}{
		{
			name: "a start in a series without one", series: []string{"DUE:20261005T060000Z", rule},
			override: []string{"RECURRENCE-ID:20261008T060000Z", "DTSTART:20261008T050000Z"}, want: true,
			keeps: [2]bool{false, true},
		},
		{
			name: "a due in a series without one", series: []string{"DTSTART:20261005T060000Z", rule},
			override: []string{"RECURRENCE-ID:20261008T060000Z", "DUE:20261008T080000Z"}, want: true,
			keeps: [2]bool{true, false},
		},
		{
			name: "both rows in a series with both", series: []string{"DTSTART:20261005T060000Z", "DUE:20261005T070000Z", rule},
			override: []string{"RECURRENCE-ID:20261008T060000Z", "DTSTART:20261008T050000Z", "DUE:20261008T080000Z"},
			keeps:    [2]bool{true, true},
		},
		{name: "no override", series: []string{"DUE:20261005T060000Z", rule}, keeps: [2]bool{true, true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			comps := [][]string{tc.series}
			if tc.override != nil {
				comps = append(comps, tc.override)
			}
			s, _ := testSeries(t, comps...)
			occ, ok := s.occurrence(date(2026, 10, 8, 6, 0))
			if !ok {
				t.Fatal("no occurrence on Thursday 8 October")
			}
			if got := s.ownRow(occ); got != tc.want {
				t.Errorf("ownRow = %v; want %v", got, tc.want)
			}
			in := domain.TodoInput{Start: ptr(date(2026, 10, 8, 5, 0)), Due: ptr(date(2026, 10, 8, 8, 0))}
			if got := inRows(s.withoutOwnRows(occ, in)); got != tc.keeps {
				t.Errorf("withoutOwnRows keeps %v; want %v", got, tc.keeps)
			}
		})
	}
}

// TestRowDates checks the dates a move that adds or removes a row of a task
// series gives the series, from its date on the row the move is measured
// on, moved, to (FR-16, FR-17): a row it keeps at to; one added at the
// distance entered from the date the move was measured to; none for one
// removed, so a removed start leaves DTSTART on the due, which the move is
// measured on then. The DTSTART it returns is the start, else the due, and
// the dates carry the zones the save names.
func TestRowDates(t *testing.T) {
	t.Parallel()
	const rule = "RRULE:FREQ=WEEKLY;BYDAY=MO,TH"
	at := func(d, h, m int) *time.Time { return ptr(time.Date(2026, 10, d, h, m, 0, 0, time.UTC)) }
	for _, tc := range []struct {
		name       string
		series     []string
		rows       seriesRows
		in         domain.TodoInput
		to         *time.Time // the series' date on the row measured, moved; Monday 5 October, 07:00 where nil
		measured   *time.Time // the date of in the move was measured to
		start, due *time.Time // the dates returned, none where nil
	}{
		{
			name: "a start added to a series without one", series: []string{"DUE:20261005T080000Z", rule},
			rows: seriesRows{start: rowAdded}, in: domain.TodoInput{Start: at(8, 6, 30), Due: at(8, 7, 0)},
			measured: at(8, 7, 0), start: at(5, 6, 30), due: at(5, 7, 0),
		},
		{
			name: "a start added in place of the due", series: []string{"DUE:20261005T080000Z", rule},
			rows: seriesRows{start: rowAdded, due: rowRemoved}, in: domain.TodoInput{Start: at(8, 7, 0)},
			measured: at(8, 7, 0), start: at(5, 7, 0),
		},
		{
			// Measured on the due, to is the series' due moved (see
			// movedMeasured): the due lies there, not at the series' length
			// from to, as it did while to was the start moved.
			name: "a start removed", series: []string{"DTSTART:20261005T070000Z", "DUE:20261005T080000Z", rule},
			rows: seriesRows{start: rowRemoved}, in: domain.TodoInput{Due: at(8, 8, 0)},
			to: at(5, 8, 0), measured: at(8, 8, 0), due: at(5, 8, 0),
		},
		{
			name: "a due removed", series: []string{"DTSTART:20261005T070000Z", "DUE:20261005T080000Z", rule},
			rows: seriesRows{due: rowRemoved}, in: domain.TodoInput{Start: at(8, 7, 0)},
			measured: at(8, 7, 0), start: at(5, 7, 0),
		},
		{
			name: "a due added", series: []string{"DTSTART:20261005T070000Z", rule},
			rows: seriesRows{due: rowAdded}, in: domain.TodoInput{Start: at(8, 7, 0), Due: at(8, 7, 45)},
			measured: at(8, 7, 0), start: at(5, 7, 0), due: at(5, 7, 45),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, _ := testSeries(t, tc.series)
			in := tc.in
			in.Timezone, in.DueTimezone = ptr("Asia/Tokyo"), ptr("Europe/Berlin")
			to := dateValue{t: *cmp.Or(tc.to, at(5, 7, 0))}
			dates, first := s.rowDates(to, *tc.measured, tc.rows, in, time.UTC)
			if !sameTime(dates.Start, tc.start) || !sameTime(dates.Due, tc.due) {
				t.Errorf("rowDates = start %v, due %v; want %v, %v", dates.Start, dates.Due, tc.start, tc.due)
			}
			if want := cmp.Or(tc.start, tc.due); !first.t.Equal(*want) {
				t.Errorf("DTSTART at %v; want %v", first.t, *want)
			}
			if *dates.Timezone != "Asia/Tokyo" || *dates.DueTimezone != "Europe/Berlin" {
				t.Errorf("zones = %v, %v; want the save's", *dates.Timezone, *dates.DueTimezone)
			}
		})
	}
}

// TestMeasuredRows checks the rows a move of a task series is measured on,
// from the occurrence shown to the save (FR-16, FR-17): the series' anchor
// row, its start, else its due, where both have it; else the other row
// where both have it; else the start of each, else its due.
func TestMeasuredRows(t *testing.T) {
	t.Parallel()
	both, start, due := [2]bool{true, true}, [2]bool{true, false}, [2]bool{false, true}
	for _, tc := range []struct {
		name           string
		onDue          bool
		shown, in      [2]bool
		fromDue, toDue bool
	}{
		{name: "a series with a start, both with both rows", shown: both, in: both},
		{name: "G1: a series without a start, both with both rows", onDue: true, shown: both, in: both, fromDue: true, toDue: true},
		{name: "#11: the start removed", shown: both, in: due, fromDue: true, toDue: true},
		{name: "G2: a start added at a repeat without one", onDue: true, shown: due, in: both, fromDue: true, toDue: true},
		{name: "a start alone shown, a due alone saved", shown: start, in: due, toDue: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if fromDue, toDue := measuredRow(tc.onDue, tc.shown, tc.in); fromDue != tc.fromDue || toDue != tc.toDue {
				t.Errorf("measuredRow = %v, %v; want %v, %v", fromDue, toDue, tc.fromDue, tc.toDue)
			}
		})
	}
	t.Run("the values of the rows", func(t *testing.T) {
		t.Parallel()
		s, _ := testSeries(t, []string{"DUE;VALUE=DATE:20261005", "RRULE:FREQ=WEEKLY;BYDAY=MO,TH"})
		shown := todoOcc{start: ptr(date(2026, 10, 8, 6, 0)), due: ptr(date(2026, 10, 8, 0, 0)), dueAllDay: true}
		in := domain.TodoInput{Start: ptr(date(2026, 10, 8, 7, 0)), Due: ptr(date(2026, 10, 9, 0, 0)), DueAllDay: true}
		from, to := s.measuredRows(shown, in)
		if !from.t.Equal(date(2026, 10, 8, 0, 0)) || !from.allDay || !to.t.Equal(date(2026, 10, 9, 0, 0)) || !to.allDay {
			t.Errorf("measuredRows = %+v, %+v; want the dues, 8 and 9 October, dates", from, to)
		}
	})
}

// TestDatesOnMeasured checks that datesOn puts the date a retyping move is
// measured on onto the day, the due where asked, else the start, and the
// other date at its distance in whole days, returning the start, else due
// (FR-17).
func TestDatesOnMeasured(t *testing.T) {
	t.Parallel()
	day := date(2026, 10, 5, 0, 0)
	both := domain.TodoInput{Start: ptr(date(2026, 10, 7, 8, 0)), Due: ptr(date(2026, 10, 8, 10, 0))}
	for _, tc := range []struct {
		name       string
		in         domain.TodoInput
		onDue      bool
		start, due *time.Time
	}{
		{name: "on the due", in: both, onDue: true, start: ptr(date(2026, 10, 4, 8, 0)), due: ptr(date(2026, 10, 5, 10, 0))},
		{name: "on the start", in: both, start: ptr(date(2026, 10, 5, 8, 0)), due: ptr(date(2026, 10, 6, 10, 0))},
		{
			name: "on the start where there is no due", in: domain.TodoInput{Start: both.Start}, onDue: true,
			start: ptr(date(2026, 10, 5, 8, 0)),
		},
		{name: "on the due where there is no start", in: domain.TodoInput{Due: both.Due}, due: ptr(date(2026, 10, 5, 10, 0))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			moved, at := datesOn(tc.in, day, time.UTC, tc.onDue)
			if !sameTime(moved.Start, tc.start) || !sameTime(moved.Due, tc.due) {
				t.Errorf("datesOn = %v, %v; want %v, %v", moved.Start, moved.Due, tc.start, tc.due)
			}
			if want := cmp.Or(tc.start, tc.due); !at.t.Equal(*want) {
				t.Errorf("DTSTART at %v; want %v", at.t, *want)
			}
		})
	}
}

// TestMeasuredDay checks the date a retyping move from the instance at from
// puts the date measured onto (FR-17): from's own, moved; measured on the
// due of a series with a start, the date of its due there, moved.
func TestMeasuredDay(t *testing.T) {
	t.Parallel()
	late, _ := testSeries(t, []string{
		"DTSTART;TZID=Europe/Berlin:20261005T230000", "DUE;TZID=Europe/Berlin:20261006T003000", "RRULE:FREQ=WEEKLY",
	})
	onDue, _ := testSeries(t, []string{"DUE;TZID=Europe/Berlin:20261005T230000", "RRULE:FREQ=WEEKLY"})
	from := date(2026, 10, 5, 21, 0) // Monday 23:00 in Berlin
	for _, tc := range []struct {
		name    string
		s       *todoSeries
		fromDue bool
		days    int
		want    time.Time
	}{
		{name: "the start", s: late, want: date(2026, 10, 5, 0, 0)},
		{name: "the due the day after the start", s: late, fromDue: true, want: date(2026, 10, 6, 0, 0)},
		{name: "the due the day after the start, moved", s: late, fromDue: true, days: 2, want: date(2026, 10, 8, 0, 0)},
		{name: "the due of a series without a start", s: onDue, fromDue: true, want: date(2026, 10, 5, 0, 0)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var shift func(dateValue) dateValue
			if tc.days != 0 {
				shift = tc.s.wallMove(0, tc.days, 0, tc.s.anchor.loc())
			}
			if got := tc.s.measuredDay(tc.s.event(from), shift, tc.fromDue); !got.Equal(tc.want) {
				t.Errorf("measuredDay = %v; want %v", got, tc.want)
			}
		})
	}
}

// TestOwnMoves checks how a move that makes a task series recur from its
// other date moves its overrides' own dates (FR-16, FR-17): both as the
// series' due moves, from its wall clock in the zone it was written in to
// the new one's, so that an override keeps its own length; between a date
// and a time by the change in date alone; with the rule where the series
// lacks a due before or after.
func TestOwnMoves(t *testing.T) {
	t.Parallel()
	rule := "RRULE:FREQ=WEEKLY;BYDAY=MO,TH"
	for _, tc := range []struct {
		name          string
		series, moved []string // the master before and after the move, from Monday 5 October
		ref           time.Duration
		want          string // where a value at Thursday 8 October, 09:00 in Berlin, lands, "2006-01-02 15:04" there; "" where nothing moves
	}{
		{
			name: "a start added to a series without one: as its due", series: []string{"DUE;TZID=Europe/Berlin:20261005T090000", rule},
			moved: []string{"DTSTART;TZID=Europe/Berlin:20261005T080000", "DUE;TZID=Europe/Berlin:20261005T083000", rule},
			ref:   -time.Hour, want: "2026-10-08 08:30",
		},
		{
			name: "a start added before the due it keeps: they stay", series: []string{"DUE;TZID=Europe/Berlin:20261005T090000", rule},
			moved: []string{"DTSTART;TZID=Europe/Berlin:20261005T080000", "DUE;TZID=Europe/Berlin:20261005T090000", rule},
			ref:   -time.Hour,
		},
		{
			name:   "a start removed: as its due, not with the rule",
			series: []string{"DTSTART;TZID=Europe/Berlin:20261005T080000", "DUE;TZID=Europe/Berlin:20261005T090000", rule},
			moved:  []string{"DTSTART;TZID=Europe/Berlin:20261005T100000", "DUE;TZID=Europe/Berlin:20261005T100000", rule},
			ref:    2 * time.Hour, want: "2026-10-08 10:00",
		},
		{
			name:   "a start removed before the due it keeps: they stay",
			series: []string{"DTSTART;TZID=Europe/Berlin:20261005T080000", "DUE;TZID=Europe/Berlin:20261005T090000", rule},
			moved:  []string{"DTSTART;TZID=Europe/Berlin:20261005T090000", "DUE;TZID=Europe/Berlin:20261005T090000", rule},
			ref:    time.Hour,
		},
		{
			// 03:00 in New York is 09:00 in Berlin.
			name:   "a start removed before a due kept in another zone: they stay",
			series: []string{"DTSTART;TZID=Europe/Berlin:20261005T080000", "DUE;TZID=America/New_York:20261005T030000", rule},
			moved:  []string{"DTSTART;TZID=Europe/Berlin:20261005T090000", "DUE;TZID=America/New_York:20261005T030000", rule},
			ref:    time.Hour,
		},
		{
			name:   "a start removed, its due moved in another zone: as that due, on that zone's wall clock",
			series: []string{"DTSTART;TZID=Europe/Berlin:20261005T080000", "DUE;TZID=America/New_York:20261005T030000", rule},
			moved:  []string{"DTSTART;TZID=Europe/Berlin:20261005T100000", "DUE;TZID=America/New_York:20261005T040000", rule},
			ref:    2 * time.Hour, want: "2026-10-08 10:00",
		},
		{
			name:   "a start added in another zone than the due it keeps: they stay",
			series: []string{"DUE;TZID=America/New_York:20261005T030000", rule},
			moved:  []string{"DTSTART;TZID=Europe/Berlin:20261005T080000", "DUE;TZID=America/New_York:20261005T030000", rule},
			ref:    5 * time.Hour,
		},
		{
			// The time of a later override, another app's, of an all-day
			// series stays its own: only dates convert, see retypeRefs.
			name:   "a start added at a time to an all-day series, its due's date kept: they stay",
			series: []string{"DUE;VALUE=DATE:20261005", rule},
			moved:  []string{"DTSTART;TZID=Europe/Berlin:20261005T080000", "DUE;TZID=Europe/Berlin:20261005T100000", rule},
			ref:    8 * time.Hour,
		},
		{
			// On the wall clock of Berlin, where the series' due was
			// written, before retypeRefs makes them dates.
			name:   "a start removed and the due made a date a day later: by that day",
			series: []string{"DTSTART;TZID=Europe/Berlin:20261005T080000", "DUE;TZID=Europe/Berlin:20261005T090000", rule},
			moved:  []string{"DTSTART;VALUE=DATE:20261006", "DUE;VALUE=DATE:20261006", rule},
			ref:    24 * time.Hour, want: "2026-10-09 09:00",
		},
		{
			name: "a due a series lacked: with the rule", series: []string{"DTSTART;TZID=Europe/Berlin:20261005T080000", rule},
			moved: []string{"DTSTART;TZID=Europe/Berlin:20261005T090000", "DUE;TZID=Europe/Berlin:20261005T090000", rule},
			ref:   time.Hour, want: "2026-10-08 10:00",
		},
		{
			name: "a due the series loses: with the rule", series: []string{"DUE;TZID=Europe/Berlin:20261005T090000", rule},
			moved: []string{"DTSTART;TZID=Europe/Berlin:20261005T100000", rule},
			ref:   time.Hour, want: "2026-10-08 10:00",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, _ := testSeries(t, tc.series)
			_, cal := testSeries(t, tc.moved)
			ref := s.wallMove(0, 0, int(tc.ref/time.Second), s.anchor.loc())
			own := s.ownMoves(mainComponent(cal, ical.CompToDo), s.anchor.t, ref)
			switch {
			case tc.want == "" && own != nil:
				t.Errorf("a value at Thursday 09:00 moves to %v; want nothing moved", own(dateValue{t: berlin(t, "2026-10-08 09:00")}).t)
			case tc.want == "":
			case own == nil:
				t.Errorf("nothing moves; want a value at Thursday 09:00 at %s", tc.want)
			default:
				if got, want := own(dateValue{t: berlin(t, "2026-10-08 09:00")}).t, berlin(t, tc.want); !got.Equal(want) {
					t.Errorf("a value at Thursday 09:00 moves to %v; want %v", got, want)
				}
			}
		})
	}
	t.Run("into a new zone, at its wall clock", func(t *testing.T) {
		t.Parallel()
		s, _ := testSeries(t, []string{"DUE;TZID=America/New_York:20261027T180000", "RRULE:FREQ=WEEKLY"})
		_, cal := testSeries(t, []string{"DTSTART;TZID=Asia/Tokyo:20261027T170000", "DUE;TZID=Asia/Tokyo:20261027T180000", "RRULE:FREQ=WEEKLY"})
		own := s.ownMoves(mainComponent(cal, ical.CompToDo), date(2026, 10, 27, 22, 0), nil)
		if own == nil {
			t.Fatal("nothing moves; want the due at its wall clock in Tokyo")
		}
		if got, want := own(dateValue{t: date(2026, 11, 10, 23, 0)}).t, date(2026, 11, 10, 9, 0); !got.Equal(want) {
			t.Errorf("DUE at 18:00 in New York moves to %v; want 18:00 in Tokyo, %v", got, want)
		}
	})
}

// TestWallDistance checks the distance a move of a task series counts from
// one date to another, each on the wall clock of its own zone (FR-17,
// FR-18): in calendar days for a weekly rule, in calendar months and then
// days for a monthly one, and without the time of day between a date and a
// time.
func TestWallDistance(t *testing.T) {
	t.Parallel()
	weekly, _ := testSeries(t, berlinMonThu)
	monthly, _ := testSeries(t, []string{"DTSTART:20260131T100000Z", "RRULE:FREQ=MONTHLY"})
	berlinLoc, newYork := loadLocation("Europe/Berlin"), loadLocation("America/New_York")
	for _, tc := range []struct {
		name               string
		s                  *todoSeries
		from, to           dateValue
		months, days, secs int
	}{
		{
			name: "a weekly rule in days and the time of day", s: weekly,
			from: dateValue{t: berlin(t, "2026-10-05 08:00").In(berlinLoc)}, to: dateValue{t: berlin(t, "2026-10-08 09:30").In(berlinLoc)},
			days: 3, secs: 90 * 60,
		},
		{
			name: "a monthly rule in months and then days", s: monthly,
			from: dateValue{t: date(2026, 1, 31, 10, 0)}, to: dateValue{t: date(2026, 3, 1, 9, 0)},
			months: 2, days: -30, secs: -3600,
		},
		{
			name: "each on its own zone's wall clock", s: weekly,
			from: dateValue{t: berlin(t, "2026-10-05 09:00").In(newYork)}, to: dateValue{t: berlin(t, "2026-10-05 09:00").In(berlinLoc)},
			secs: 6 * 3600,
		},
		{
			name: "a date to a time by its date alone", s: weekly,
			from: dateValue{t: date(2026, 10, 5, 0, 0), allDay: true}, to: dateValue{t: berlin(t, "2026-10-06 23:30").In(berlinLoc)},
			days: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if months, days, secs := tc.s.wallDistance(tc.from, tc.to); months != tc.months || days != tc.days || secs != tc.secs {
				t.Errorf("wallDistance = %d months, %d days, %d s; want %d, %d, %d", months, days, secs, tc.months, tc.days, tc.secs)
			}
		})
	}
}

// TestWallMoveIn checks a move on the wall clock of a given zone (FR-17,
// FR-18): a time from its wall clock there to the moved one in another
// zone, a date by its months and days.
func TestWallMoveIn(t *testing.T) {
	t.Parallel()
	newYork, berlinLoc := loadLocation("America/New_York"), loadLocation("Europe/Berlin")
	// 09:00 in Berlin is 03:00 in New York, an hour later 04:00, which
	// lands at 04:00 in Berlin.
	move := wallMoveIn(newYork, 0, 0, 3600, berlinLoc)
	if got, want := move(dateValue{t: berlin(t, "2026-10-08 09:00")}).t, berlin(t, "2026-10-08 04:00"); !got.Equal(want) {
		t.Errorf("09:00 in Berlin moves to %v; want %v", got, want)
	}
	day := wallMoveIn(newYork, 1, 2, 3600, berlinLoc)(dateValue{t: date(2026, 10, 8, 0, 0), allDay: true})
	if want := date(2026, 11, 10, 0, 0); !day.allDay || !day.t.Equal(want) {
		t.Errorf("8 October moves to %+v; want the date %v", day, want)
	}
}

// TestRecursFromOther checks when a save makes a task series recur from its
// other date (FR-17): from a start it gains, or from its due where it loses
// its start.
func TestRecursFromOther(t *testing.T) {
	t.Parallel()
	onStart, _ := testSeries(t, berlinMonThu)
	onDue, _ := testSeries(t, berlinDue)
	start := ptr(date(2026, 10, 5, 6, 0))
	for _, tc := range []struct {
		name string
		s    *todoSeries
		in   domain.TodoInput
		want bool
	}{
		{name: "a series with a start keeps it", s: onStart, in: domain.TodoInput{Start: start}},
		{name: "a series with a start loses it", s: onStart, in: domain.TodoInput{Due: start}, want: true},
		{name: "a series without a start gains one", s: onDue, in: domain.TodoInput{Start: start, Due: start}, want: true},
		{name: "a series without a start stays so", s: onDue, in: domain.TodoInput{Due: start}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := tc.s.recursFromOther(tc.in); got != tc.want {
				t.Errorf("recursFromOther = %v; want %v", got, tc.want)
			}
		})
	}
}

// rowEdit returns an edit that saves start and due, "2006-01-02 15:04" in
// Berlin, each a time, none where "".
func rowEdit(start, due string) func(t *testing.T, in *domain.TodoInput) {
	return func(t *testing.T, in *domain.TodoInput) {
		t.Helper()
		at := func(wall string) *time.Time {
			if wall == "" {
				return nil
			}
			return ptr(berlin(t, wall))
		}
		in.Start, in.StartAllDay, in.Due, in.DueAllDay = at(start), false, at(due), false
	}
}

// rowDates returns an edit that saves start and due as they are, dates
// where allDay, none where nil.
func rowDates(start, due *time.Time, allDay bool) func(t *testing.T, in *domain.TodoInput) {
	return func(_ *testing.T, in *domain.TodoInput) {
		in.Start, in.StartAllDay, in.Due, in.DueAllDay = start, allDay, due, allDay
	}
}

// rowCase is a save of a task series in TestAllRepeatsRowRules,
// TestAllRepeatsPortedShapes and TestRuleChangedAtLaterRepeat, and what it
// writes.
type rowCase struct {
	name      string
	master    []string
	overrides [][]string
	plain     bool       // seeded by seedSeries, without Berlin's VTIMEZONE; else seedBerlin
	rid       *time.Time // R, saved with instanceStart; nil: the current repeat, without it
	edit      func(t *testing.T, in *domain.TodoInput)
	body      func(f *domain.Todo) domain.TodoInput // at the current repeat; editInput where nil
	err       error                                 // nothing is written then
	has       []string
	lacks     []string
	noDue     bool // the master has no DUE
	// check, where set, checks the stored series id further.
	check func(t *testing.T, e *env, id string)
	// spans are the repeats in [from, to), Monday 5 to Thursday 15 October
	// in Berlin where zero, as repeatSpans reports them in zone (Berlin
	// where "").
	spans    []string
	from, to time.Time
	zone     string
}

// run seeds the series of c, saves it and checks what it wrote.
func (c rowCase) run(t *testing.T) {
	t.Helper()
	e := newEnv(t, caldavtest.Options{})
	seed := seedBerlin
	if c.plain {
		seed = seedSeries
	}
	id := seed(t, e, c.master, c.overrides...)
	seeded := storedObject(t, e, id)
	var err error
	if c.rid != nil {
		e.mock.ResetCounts()
		_, _, err = allRepeatsAt(t, e, id, *c.rid, func(in *domain.TodoInput) {
			if c.edit != nil {
				c.edit(t, in)
			}
		})
	} else {
		f := listedTodo(t, e, id)
		in := editInput(&f)
		if c.body != nil {
			in = c.body(&f)
		}
		if c.edit != nil {
			c.edit(t, &in)
		}
		e.mock.ResetCounts()
		_, _, err = e.svc.UpdateTodo(t.Context(), id, f.ETag, in)
	}
	if c.err != nil {
		mustErr(t, err, c.err)
		mustWriteNothing(t, e, id, seeded)
		return
	}
	mustNoErr(t, err)
	stored := storedObject(t, e, id)
	checkStored(t, "series", stored, c.has, c.lacks)
	if c.noDue {
		if p := mainComponent(mustParse(t, stored), ical.CompToDo).Props.Get(ical.PropDue); p != nil {
			t.Errorf("master has DUE %s; want none", p.Value)
		}
	}
	if c.check != nil {
		c.check(t, e, id)
	}
	if c.spans == nil {
		return
	}
	from, to, zone := c.from, c.to, cmp.Or(c.zone, "Europe/Berlin")
	if from.IsZero() {
		from, to = berlin(t, "2026-10-05 00:00"), berlin(t, "2026-10-16 00:00")
	}
	if got := repeatSpans(t, e, id, from, to, zone); !slices.Equal(got, c.spans) {
		t.Errorf("repeats = %q; want %q", got, c.spans)
	}
}

// TestAllRepeatsRowRules checks the rows a move of all repeats of a task
// series changes, saved at a later repeat R or at the current one, as it
// has two optional dates (FR-16, FR-17, FR-18): it is measured on the
// series' own date where R shows it and the save keeps it, else on the
// other; a date only R shows, another app's, goes into R's override alone
// and never moves the series, at the current repeat too; one the user adds
// reaches the series at the distance entered; one the user removes leaves
// it, a removed start putting the series' start onto its due, which the
// rule must follow; and a save that would leave the series without a date
// of its own is refused. Saved between all-day and timed, a repeat in the
// series' value type changes the series', one another app shows in the
// other keeps it.
func TestAllRepeatsRowRules(t *testing.T) {
	t.Parallel()
	thuDue := date(2026, 10, 8, 7, 0) // berlinDue's R
	dateOf := func(m time.Month, d int) *time.Time { return ptr(date(2026, m, d, 0, 0)) }
	// startOnly is berlinMonThu without a due.
	startOnly := []string{"DTSTART;TZID=Europe/Berlin:20261005T080000", "RRULE:FREQ=WEEKLY;BYDAY=MO,TH"}
	for _, tc := range []rowCase{
		{
			name: "G1: a start only the repeat has never moves the series", master: berlinDue,
			overrides: [][]string{{
				"RECURRENCE-ID;TZID=Europe/Berlin:20261008T090000",
				"DTSTART;TZID=Europe/Berlin:20261008T060000", "DUE;TZID=Europe/Berlin:20261008T120000",
			}},
			rid: &thuDue, edit: rowEdit("2026-10-08 08:00", "2026-10-08 12:00"),
			has:   []string{"DUE;TZID=Europe/Berlin:20261005T090000", "DTSTART;TZID=Europe/Berlin:20261008T080000"},
			lacks: []string{"DTSTART;TZID=Europe/Berlin:20261005", "DUE;TZID=Europe/Berlin:20261005T110000"},
		},
		{
			name:   "G1 on fixed days is accepted",
			master: []string{"DUE;TZID=Europe/Berlin:20261008T090000", "RRULE:FREQ=MONTHLY;BYMONTHDAY=8"},
			overrides: [][]string{{
				"RECURRENCE-ID;TZID=Europe/Berlin:20261108T090000",
				"DTSTART;TZID=Europe/Berlin:20261107T090000", "DUE;TZID=Europe/Berlin:20261108T090000",
			}},
			rid: ptr(date(2026, 11, 8, 8, 0)), edit: rowEdit("2026-11-06 09:00", "2026-11-08 09:00"),
			has:   []string{"DUE;TZID=Europe/Berlin:20261008T090000", "DTSTART;TZID=Europe/Berlin:20261106T090000"},
			lacks: []string{"DTSTART;TZID=Europe/Berlin:20261008"},
		},
		{
			name: "T5: neither does one only the current repeat has", master: berlinDue,
			overrides: [][]string{{
				"RECURRENCE-ID;TZID=Europe/Berlin:20261005T090000",
				"DTSTART;TZID=Europe/Berlin:20261005T060000", "DUE;TZID=Europe/Berlin:20261005T120000",
			}},
			edit:  rowEdit("2026-10-05 08:00", "2026-10-05 12:00"),
			has:   []string{"DUE;TZID=Europe/Berlin:20261005T090000", "DTSTART;TZID=Europe/Berlin:20261005T080000"},
			lacks: []string{"DUE;TZID=Europe/Berlin:20261005T110000"},
		},
		{
			name:   "at the current repeat, a due only its override has stays its own",
			master: []string{"DTSTART;TZID=Europe/Berlin:20261005T080000", "RRULE:FREQ=WEEKLY;BYDAY=MO,TH"},
			overrides: [][]string{{
				"RECURRENCE-ID;TZID=Europe/Berlin:20261005T080000",
				"DTSTART;TZID=Europe/Berlin:20261005T080000", "DUE;TZID=Europe/Berlin:20261005T120000",
			}},
			body:  func(f *domain.Todo) domain.TodoInput { return movedBy(f, 2*time.Hour) },
			noDue: true,
			has:   []string{"RECURRENCE-ID;TZID=Europe/Berlin:20261005T100000", "DUE;TZID=Europe/Berlin:20261005T140000"},
			spans: []string{
				"10-05 10:00 10-05 14:00 current", "10-08 10:00 - upcoming", "10-12 10:00 - upcoming", "10-15 10:00 - upcoming",
			},
		},
		{
			name: "G2: a start the user adds reaches the series", master: berlinDue,
			rid: &thuDue, edit: rowEdit("2026-10-08 08:00", "2026-10-08 08:30"),
			has: []string{
				"DTSTART;TZID=Europe/Berlin:20261005T080000", "DUE;TZID=Europe/Berlin:20261005T083000", "BYDAY=MO,TH",
			},
			spans: monThuSpans([][2]string{{"08:00", "08:30"}, {"08:00", "08:30"}, {"08:00", "08:30"}, {"08:00", "08:30"}}...),
		},
		{
			// The rule recurs from the start added, an hour before the due it
			// recurred from, and so do the references to its repeats.
			name: "G2: a later override follows the rule to the start added", master: berlinDue,
			overrides: [][]string{{"RECURRENCE-ID;TZID=Europe/Berlin:20261012T090000", "SUMMARY:Later"}},
			rid:       &thuDue, edit: rowEdit("2026-10-08 08:00", "2026-10-08 08:30"),
			has:   []string{"RECURRENCE-ID;TZID=Europe/Berlin:20261012T080000"},
			lacks: []string{"RECURRENCE-ID;TZID=Europe/Berlin:20261012T09", "RECURRENCE-ID;TZID=Europe/Berlin:20261012T0830"},
			spans: monThuSpans([][2]string{{"08:00", "08:30"}, {"08:00", "08:30"}, {"08:00", "08:30"}, {"08:00", "08:30"}}...),
		},
		{
			name: "a due the user adds reaches the series", master: startOnly,
			rid: ptr(thursday), edit: rowEdit("2026-10-08 08:00", "2026-10-08 09:30"),
			has:   []string{"DTSTART;TZID=Europe/Berlin:20261005T080000", "DUE;TZID=Europe/Berlin:20261005T093000"},
			spans: monThuSpans([][2]string{{"08:00", "09:30"}, {"08:00", "09:30"}, {"08:00", "09:30"}, {"08:00", "09:30"}}...),
		},
		{
			name: "a due the user adds with a move reaches the moved series", master: startOnly,
			rid: ptr(thursday), edit: rowEdit("2026-10-08 09:00", "2026-10-08 09:30"),
			has:   []string{"DTSTART;TZID=Europe/Berlin:20261005T090000", "DUE;TZID=Europe/Berlin:20261005T093000"},
			spans: monThuSpans([][2]string{{"09:00", "09:30"}, {"09:00", "09:30"}, {"09:00", "09:30"}, {"09:00", "09:30"}}...),
		},
		{
			// Measured from the due shown to the start saved, an hour later.
			name: "a start the user puts in place of the due", master: berlinDue,
			rid: &thuDue, edit: rowEdit("2026-10-08 10:00", ""),
			has: []string{"DTSTART;TZID=Europe/Berlin:20261005T100000"}, lacks: []string{"DUE;"},
			spans: []string{
				"10-05 10:00 - current", "10-08 10:00 - upcoming", "10-12 10:00 - upcoming", "10-15 10:00 - upcoming",
			},
		},
		{
			// Measured from the start shown to the due saved, an hour later.
			name: "a due the user puts in place of the start", master: startOnly,
			rid: ptr(thursday), edit: rowEdit("", "2026-10-08 09:00"),
			has:   []string{"DTSTART;TZID=Europe/Berlin:20261005T090000", "DUE;TZID=Europe/Berlin:20261005T090000"},
			spans: monThuSpans([][2]string{{"09:00", "09:00"}, {"09:00", "09:00"}, {"09:00", "09:00"}, {"09:00", "09:00"}}...),
		},
		{
			name: "K1: removing the series' only date is refused", master: berlinDue,
			overrides: [][]string{{"RECURRENCE-ID;TZID=Europe/Berlin:20261008T090000", "DTSTART;TZID=Europe/Berlin:20261008T080000"}},
			rid:       &thuDue, edit: rowEdit("2026-10-08 08:00", ""), err: domain.ErrInvalidInput,
		},
		{
			name: "a due the user removes leaves the series", master: berlinMonThu,
			rid: ptr(thursday), edit: rowEdit("2026-10-08 08:00", ""),
			has: []string{"DTSTART;TZID=Europe/Berlin:20261005T080000"}, lacks: []string{"DUE;"},
			spans: []string{
				"10-05 08:00 - current", "10-08 08:00 - upcoming", "10-12 08:00 - upcoming", "10-15 08:00 - upcoming",
			},
		},
		{
			name: "#11 on fixed hours is refused, the start moving onto the due",
			master: []string{
				"DTSTART;TZID=Europe/Berlin:20261005T080000", "DUE;TZID=Europe/Berlin:20261005T090000",
				"RRULE:FREQ=WEEKLY;BYDAY=MO,TH;BYHOUR=8",
			},
			rid: ptr(thursday), edit: rowEdit("", "2026-10-08 09:00"), err: errMoveFixedDays,
		},
		{
			name:   "#17 a start the repeat gains, in the new zone",
			master: []string{"DUE;TZID=America/New_York:20261027T180000", "RRULE:FREQ=WEEKLY"}, plain: true,
			rid: ptr(date(2026, 11, 3, 23, 0)),
			edit: func(_ *testing.T, in *domain.TodoInput) {
				in.Start, in.StartAllDay, in.Due, in.DueAllDay = ptr(date(2026, 11, 3, 8, 0)), false, ptr(date(2026, 11, 3, 9, 0)), false
				in.Timezone, in.DueTimezone = ptr("Asia/Tokyo"), ptr("Asia/Tokyo")
			},
			has: []string{"DTSTART;TZID=Asia/Tokyo:20261027T170000", "DUE;TZID=Asia/Tokyo:20261027T180000"},
			spans: []string{
				"10-27 08:00 10-27 09:00 current", "11-03 08:00 11-03 09:00 upcoming", "11-10 08:00 11-10 09:00 upcoming",
			},
			from: date(2026, 10, 26, 0, 0), to: date(2026, 11, 12, 0, 0), zone: "UTC",
		},
		{
			// In the new zone, the rule recurs from the start added, an hour
			// before the due it recurred from, and so does a later override.
			name:   "#17: a later override follows the rule into the new zone",
			master: []string{"DUE;TZID=America/New_York:20261027T180000", "RRULE:FREQ=WEEKLY"}, plain: true,
			overrides: [][]string{{"RECURRENCE-ID;TZID=America/New_York:20261110T180000", "SUMMARY:Later"}},
			rid:       ptr(date(2026, 11, 3, 23, 0)),
			edit: func(_ *testing.T, in *domain.TodoInput) {
				in.Start, in.StartAllDay, in.Due, in.DueAllDay = ptr(date(2026, 11, 3, 8, 0)), false, ptr(date(2026, 11, 3, 9, 0)), false
				in.Timezone, in.DueTimezone = ptr("Asia/Tokyo"), ptr("Asia/Tokyo")
			},
			has:   []string{"RECURRENCE-ID;TZID=Asia/Tokyo:20261110T170000"},
			lacks: []string{"America/New_York:"},
			spans: []string{
				"10-27 08:00 10-27 09:00 current", "11-03 08:00 11-03 09:00 upcoming", "11-10 08:00 11-10 09:00 upcoming",
			},
			from: date(2026, 10, 26, 0, 0), to: date(2026, 11, 12, 0, 0), zone: "UTC",
		},
		{
			name:   "F1: a due time at a repeat another app shows at a time",
			master: []string{"DUE;VALUE=DATE:20261005", "RRULE:FREQ=WEEKLY;BYDAY=MO,TH"},
			overrides: [][]string{{
				"RECURRENCE-ID;VALUE=DATE:20261008", "DTSTART:20261008T080000Z", "DUE:20261008T120000Z",
			}},
			rid: dateOf(10, 8), edit: rowDates(ptr(date(2026, 10, 8, 8, 0)), ptr(date(2026, 10, 8, 9, 0)), false),
			has: []string{"DUE;VALUE=DATE:20261005", "DUE:20261008T090000Z"}, lacks: []string{"DUE;VALUE=DATE:20261006"},
		},
		{
			name:   "F1: a date change there moves the series by days",
			master: []string{"DUE;VALUE=DATE:20261005", "RRULE:FREQ=WEEKLY;BYDAY=MO,TH"},
			overrides: [][]string{{
				"RECURRENCE-ID;VALUE=DATE:20261008", "DTSTART:20261008T080000Z", "DUE:20261008T120000Z",
			}},
			rid: dateOf(10, 8), edit: rowDates(ptr(date(2026, 10, 9, 8, 0)), ptr(date(2026, 10, 9, 12, 0)), false),
			has: []string{
				"DUE;VALUE=DATE:20261006", "BYDAY=TU,FR", "RECURRENCE-ID;VALUE=DATE:20261009", "DUE:20261009T120000Z",
			},
		},
		{
			name: "F2: a due date at a repeat another app shows as a date", master: berlinMonThu,
			overrides: [][]string{{
				"RECURRENCE-ID;TZID=Europe/Berlin:20261008T080000", "DTSTART;VALUE=DATE:20261008", "DUE;VALUE=DATE:20261008",
			}},
			rid: ptr(thursday), edit: rowDates(dateOf(10, 8), dateOf(10, 9), true),
			has: []string{
				"DTSTART;TZID=Europe/Berlin:20261005T080000", "DUE;TZID=Europe/Berlin:20261005T090000", "DUE;VALUE=DATE:20261009",
			},
		},
		{
			name: "a later repeat in the series' type made all-day", master: berlinMonThu,
			rid: ptr(thursday), edit: rowDates(dateOf(10, 8), dateOf(10, 8), true),
			has:   []string{"DTSTART;VALUE=DATE:20261005", "DUE;VALUE=DATE:20261005"},
			spans: []string{"10-05 10-05 current", "10-08 10-08 upcoming", "10-12 10-12 upcoming", "10-15 10-15 upcoming"},
		},
		{
			// A date the series gains with a time keeps out the start only
			// the repeat has: the series' DUE takes the time, on its own date.
			name:      "G1 where a time makes an all-day series timed",
			master:    []string{"DUE;VALUE=DATE:20261005", "RRULE:FREQ=WEEKLY;BYDAY=MO,TH"},
			overrides: [][]string{{"RECURRENCE-ID;VALUE=DATE:20261008", "DTSTART:20261008T080000Z"}},
			rid:       dateOf(10, 8), edit: rowDates(ptr(date(2026, 10, 8, 8, 0)), ptr(date(2026, 10, 8, 10, 0)), false),
			has: []string{
				"DTSTART:20261005T100000Z", "DUE:20261005T100000Z",
				"RECURRENCE-ID:20261008T100000Z", "DTSTART:20261008T080000Z", "DUE:20261008T100000Z",
			},
			lacks: []string{"DTSTART:20261005T080000Z", "VALUE=DATE"},
		},
		{
			// Another app shows the repeat at a time, which keeps the series
			// all-day: the start added lies the day before the due, as
			// entered, and the rule recurs from it.
			name:      "a time added where another app shows a time keeps an all-day series all-day",
			master:    []string{"DUE;VALUE=DATE:20261005", "RRULE:FREQ=WEEKLY;BYDAY=MO,TH"},
			overrides: [][]string{{"RECURRENCE-ID;VALUE=DATE:20261008", "DUE:20261008T070000Z"}},
			rid:       dateOf(10, 8), edit: rowDates(ptr(date(2026, 10, 7, 6, 0)), ptr(date(2026, 10, 8, 7, 0)), false),
			has: []string{
				"DTSTART;VALUE=DATE:20261004", "DUE;VALUE=DATE:20261005", "BYDAY=SU,WE",
				"RECURRENCE-ID;VALUE=DATE:20261007", "DTSTART:20261007T060000Z", "DUE:20261008T070000Z",
			},
			lacks: []string{"DTSTART:20261003", "DTSTART:20261004"},
		},
		{
			// Another app shows the repeat as a date, which keeps the series
			// timed: the due added lies a day after the start, as entered.
			name: "a date added where another app shows a date keeps a timed series timed", master: startOnly,
			overrides: [][]string{{"RECURRENCE-ID;TZID=Europe/Berlin:20261008T080000", "DTSTART;VALUE=DATE:20261008"}},
			rid:       ptr(thursday), edit: rowDates(dateOf(10, 9), dateOf(10, 10), true),
			has: []string{
				"DTSTART;TZID=Europe/Berlin:20261006T080000", "DUE;TZID=Europe/Berlin:20261007T080000", "BYDAY=TU,FR",
				"RECURRENCE-ID;TZID=Europe/Berlin:20261009T080000", "DTSTART;VALUE=DATE:20261009", "DUE;VALUE=DATE:20261010",
			},
			lacks: []string{"DUE;VALUE=DATE:20261007"},
		},
		{
			// A date the series gains in place of its time keeps out the due
			// only the repeat has: the series' start takes the date alone.
			name: "G1 where a date makes a timed series all-day", master: startOnly,
			overrides: [][]string{{"RECURRENCE-ID;TZID=Europe/Berlin:20261008T080000", "DUE;TZID=Europe/Berlin:20261008T120000"}},
			rid:       ptr(thursday), edit: rowDates(dateOf(10, 8), dateOf(10, 8), true),
			noDue: true,
			has: []string{
				"DTSTART;VALUE=DATE:20261005",
				"RECURRENCE-ID;VALUE=DATE:20261008", "DTSTART;VALUE=DATE:20261008", "DUE;VALUE=DATE:20261008",
			},
			spans: []string{"10-05 - current", "10-08 10-08 upcoming", "10-12 - upcoming", "10-15 - upcoming"},
		},
		{
			// Measured on the due, which keeps its date: the series' dues keep
			// theirs, the start added lies the day before them, as entered,
			// and the rule recurs from it.
			name:   "a start added the day before, where a time makes an all-day series timed, keeps the dues on their days",
			master: []string{"DUE;VALUE=DATE:20261005", "RRULE:FREQ=WEEKLY;BYDAY=MO,TH"},
			rid:    dateOf(10, 8), edit: rowDates(ptr(date(2026, 10, 7, 8, 0)), ptr(date(2026, 10, 8, 10, 0)), false),
			has: []string{"DTSTART:20261004T080000Z", "DUE:20261005T100000Z", "BYDAY=SU,WE"},
			spans: []string{
				"10-04 08:00 10-05 10:00 current", "10-07 08:00 10-08 10:00 upcoming",
				"10-11 08:00 10-12 10:00 upcoming", "10-14 08:00 10-15 10:00 upcoming",
			},
			from: date(2026, 10, 4, 0, 0), to: date(2026, 10, 16, 0, 0), zone: "UTC",
		},
		{
			name:   "a start date added the day before, where a date makes a timed series all-day, keeps the dues on their days",
			master: berlinDue, rid: &thuDue, edit: rowDates(dateOf(10, 7), dateOf(10, 8), true),
			has:   []string{"DTSTART;VALUE=DATE:20261004", "DUE;VALUE=DATE:20261005", "BYDAY=SU,WE"},
			spans: []string{"10-04 10-05 current", "10-07 10-08 upcoming", "10-11 10-12 upcoming", "10-14 10-15 upcoming"},
			from:  berlin(t, "2026-10-04 00:00"), to: berlin(t, "2026-10-16 00:00"),
		},
		{
			// The references follow the rule to the start added, the day
			// before the due they recurred on, and then take its time.
			name:      "a later override follows the rule to a start added the day before, where a time makes an all-day series timed",
			master:    []string{"DUE;VALUE=DATE:20261005", "RRULE:FREQ=WEEKLY;BYDAY=MO,TH"},
			overrides: [][]string{{"RECURRENCE-ID;VALUE=DATE:20261012", "SUMMARY:Later"}},
			rid:       dateOf(10, 8), edit: rowDates(ptr(date(2026, 10, 7, 8, 0)), ptr(date(2026, 10, 8, 10, 0)), false),
			has:   []string{"DTSTART:20261004T080000Z", "BYDAY=SU,WE", "RECURRENCE-ID:20261011T080000Z"},
			lacks: []string{"RECURRENCE-ID:20261012", "RECURRENCE-ID;VALUE=DATE"},
			spans: []string{
				"10-04 08:00 10-05 10:00 current", "10-07 08:00 10-08 10:00 upcoming",
				"10-11 08:00 10-12 10:00 upcoming", "10-14 08:00 10-15 10:00 upcoming",
			},
			from: date(2026, 10, 4, 0, 0), to: date(2026, 10, 16, 0, 0), zone: "UTC",
		},
		{
			// The current repeat, which another app shows a day later, takes
			// the dates entered; the series keeps its dues on their days.
			name:      "at the current repeat another app moved, a start added the day before, where a time makes an all-day series timed, keeps the dues on their days",
			master:    []string{"DUE;VALUE=DATE:20261005", "RRULE:FREQ=WEEKLY;BYDAY=MO,TH"},
			overrides: [][]string{{"RECURRENCE-ID;VALUE=DATE:20261005", "DUE;VALUE=DATE:20261006"}},
			edit:      rowDates(ptr(date(2026, 10, 5, 8, 0)), ptr(date(2026, 10, 6, 10, 0)), false),
			has: []string{
				"DTSTART:20261004T080000Z", "DUE:20261005T100000Z", "BYDAY=SU,WE",
				"RECURRENCE-ID:20261004T080000Z", "DTSTART:20261005T080000Z", "DUE:20261006T100000Z",
			},
			spans: []string{
				"10-05 08:00 10-06 10:00 current", "10-07 08:00 10-08 10:00 upcoming",
				"10-11 08:00 10-12 10:00 upcoming", "10-14 08:00 10-15 10:00 upcoming",
			},
			from: date(2026, 10, 4, 0, 0), to: date(2026, 10, 16, 0, 0), zone: "UTC",
		},
		{
			// Monday the 10th lies off a rule from Sunday the 9th, which is
			// excluded: measured on the due, which keeps its date, the rule
			// moves from the 9th to the start added the day before, and the
			// EXDATE that keeps it out moves along.
			name:      "off the rule, a start added the day before, where a date makes a timed series all-day, keeps the rule's date out",
			master:    []string{"DUE:20250309T090000Z", "RRULE:FREQ=WEEKLY", "EXDATE:20250309T090000Z"},
			plain:     true,
			overrides: [][]string{{"RECURRENCE-ID:20250310T090000Z", "DUE:20250312T090000Z"}},
			edit:      rowDates(ptr(date(2025, 3, 11, 0, 0)), ptr(date(2025, 3, 12, 0, 0)), true),
			has: []string{
				"DTSTART;VALUE=DATE:20250308", "DUE;VALUE=DATE:20250309", "EXDATE;VALUE=DATE:20250308",
				"RECURRENCE-ID;VALUE=DATE:20250309", "DTSTART;VALUE=DATE:20250311", "DUE;VALUE=DATE:20250312",
			},
			lacks: []string{"EXDATE;VALUE=DATE:20250309", "T090000Z"},
			spans: []string{"03-11 03-12 current", "03-15 03-16 upcoming", "03-22 03-23 upcoming"},
			from:  date(2025, 3, 8, 0, 0), to: date(2025, 3, 24, 0, 0), zone: "UTC",
		},
		{
			// Measured on the due, a day after the start: with the start
			// removed, the series recurs on its dues' days, as before.
			name: "a start removed, where a date makes a timed series all-day, keeps the dues on their days",
			master: []string{
				"DTSTART;TZID=Europe/Berlin:20261005T230000", "DUE;TZID=Europe/Berlin:20261006T003000",
				"RRULE:FREQ=WEEKLY;BYDAY=MO,TH",
			},
			rid: ptr(date(2026, 10, 8, 21, 0)), edit: rowDates(nil, dateOf(10, 9), true),
			has:   []string{"DTSTART;VALUE=DATE:20261006", "DUE;VALUE=DATE:20261006", "BYDAY=TU,FR"},
			spans: []string{"10-06 10-06 current", "10-09 10-09 upcoming", "10-13 10-13 upcoming", "10-16 10-16 upcoming"},
			from:  berlin(t, "2026-10-05 00:00"), to: berlin(t, "2026-10-17 00:00"),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tc.run(t)
		})
	}
}

// ownDueAlone returns a check that the override of a task series whose
// RECURRENCE-ID value, as written, is rid has no DTSTART and the DUE due
// alone, as propLines writes it.
func ownDueAlone(rid, due string) func(t *testing.T, e *env, id string) {
	return func(t *testing.T, e *env, id string) {
		t.Helper()
		o := overrideAt(t, e, id, rid)
		if got := propLines(o, ical.PropDateTimeStart); len(got) > 0 {
			t.Errorf("override %s has %q; want no DTSTART", rid, got)
		}
		if got := propLines(o, ical.PropDue); !slices.Equal(got, []string{due}) {
			t.Errorf("override %s has %q; want %q", rid, got, due)
		}
	}
}

// TestAllRepeatsOwnDates checks how the overrides of later repeats, another
// app's, move where a move of all repeats of a task series adds or removes
// its start, saved at a later repeat R or at the current one, so that the
// series recurs from another of its dates (FR-16, FR-17): their
// RECURRENCE-IDs follow the rule, from the date it recurred from to the one
// it recurs from now; their own DTSTART and DUE both move as the series'
// due does, on the wall clock of the zone it is written in, so that each
// with a start of its own keeps its own length, its start never after its
// due (RFC 5545 section 3.8.2.3); one without gets none, its due moving
// alone, and reads from that due where it lies before its RECURRENCE-ID
// (see TestOverrideReadFromItsDue).
func TestAllRepeatsOwnDates(t *testing.T) {
	t.Parallel()
	thuDue := date(2026, 10, 8, 7, 0) // berlinDue's R
	// A series from 08:00 in Berlin to 03:00 in New York, 09:00 in Berlin,
	// and another app's override of its repeat on Monday the 12th, from
	// 08:00 in Berlin to 04:00 in New York, 10:00 in Berlin.
	startBerlinDueNY := []string{
		"DTSTART;TZID=Europe/Berlin:20261005T080000", "DUE;TZID=America/New_York:20261005T030000", "RRULE:FREQ=WEEKLY;BYDAY=MO,TH",
	}
	startBerlinDueNYOwn := []string{
		"RECURRENCE-ID;TZID=Europe/Berlin:20261012T080000",
		"DTSTART;TZID=Europe/Berlin:20261012T080000", "DUE;TZID=America/New_York:20261012T040000",
	}
	// berlinDue's dues written in New York, 03:00 there.
	dueNY := []string{"DUE;TZID=America/New_York:20261005T030000", "RRULE:FREQ=WEEKLY;BYDAY=MO,TH"}
	// Another app's override of berlinMonThu's repeat on Monday the 12th,
	// due at 08:30 there, without a start of its own.
	mondayDueOnly := []string{"RECURRENCE-ID;TZID=Europe/Berlin:20261012T080000", "DUE;TZID=Europe/Berlin:20261012T083000"}
	// The series' start removed, its due kept, the override's due stays
	// before its RECURRENCE-ID: Lucid reads it from that due, and writes it
	// as it is, without a start.
	dueOnlyKept := ownDueAlone("20261012T090000", "DUE;TZID=Europe/Berlin:20261012T083000")
	dueOnlySpans := monThuSpans([][2]string{{"09:00", "09:00"}, {"09:00", "09:00"}, {"08:30", "08:30"}, {"09:00", "09:00"}}...)
	// startBerlinKeepDueNY saves a start at 08:00 in Berlin on day,
	// "2006-01-02", before the due kept at 09:00 there, in New York.
	startBerlinKeepDueNY := func(day string) func(t *testing.T, in *domain.TodoInput) {
		return func(t *testing.T, in *domain.TodoInput) {
			t.Helper()
			rowEdit(day+" 08:00", day+" 09:00")(t, in)
			in.Timezone, in.DueTimezone = ptr("Europe/Berlin"), ptr("America/New_York")
		}
	}
	for _, tc := range []rowCase{
		{
			name: "G2: a later override's own due moves as the series' due", master: berlinDue,
			overrides: [][]string{{"RECURRENCE-ID;TZID=Europe/Berlin:20261012T090000", "DUE;TZID=Europe/Berlin:20261012T090000"}},
			rid:       &thuDue, edit: rowEdit("2026-10-08 08:00", "2026-10-08 08:30"),
			has:   []string{"RECURRENCE-ID;TZID=Europe/Berlin:20261012T080000", "DUE;TZID=Europe/Berlin:20261012T083000"},
			lacks: []string{"DUE;TZID=Europe/Berlin:20261012T080000"},
			spans: monThuSpans([][2]string{{"08:00", "08:30"}, {"08:00", "08:30"}, {"08:00", "08:30"}, {"08:00", "08:30"}}...),
		},
		{
			// The series' due stays: so does the override's.
			name: "G2: a later override's own due stays where a start is added before the series' due", master: berlinDue,
			overrides: [][]string{{"RECURRENCE-ID;TZID=Europe/Berlin:20261012T090000", "DUE;TZID=Europe/Berlin:20261012T090000"}},
			rid:       &thuDue, edit: rowEdit("2026-10-08 08:00", "2026-10-08 09:00"),
			has: []string{
				"DTSTART;TZID=Europe/Berlin:20261005T080000", "DUE;TZID=Europe/Berlin:20261005T090000",
				"RECURRENCE-ID;TZID=Europe/Berlin:20261012T080000", "DUE;TZID=Europe/Berlin:20261012T090000",
			},
			lacks: []string{"DUE;TZID=Europe/Berlin:20261012T080000"},
			spans: monThuSpans([][2]string{{"08:00", "09:00"}, {"08:00", "09:00"}, {"08:00", "09:00"}, {"08:00", "09:00"}}...),
		},
		{
			// In the new zone, the series' due keeps its wall clock, 18:00, and
			// so does the override's own, written in its own zone; its
			// RECURRENCE-ID follows the rule to the start added, an hour
			// before.
			name:   "#17: a later override's own due moves as the series' due into the new zone",
			master: []string{"DUE;TZID=America/New_York:20261027T180000", "RRULE:FREQ=WEEKLY"}, plain: true,
			overrides: [][]string{{
				"RECURRENCE-ID;TZID=America/New_York:20261110T180000", "DUE;TZID=America/New_York:20261110T180000",
			}},
			rid: ptr(date(2026, 11, 3, 23, 0)),
			edit: func(_ *testing.T, in *domain.TodoInput) {
				in.Start, in.StartAllDay, in.Due, in.DueAllDay = ptr(date(2026, 11, 3, 8, 0)), false, ptr(date(2026, 11, 3, 9, 0)), false
				in.Timezone, in.DueTimezone = ptr("Asia/Tokyo"), ptr("Asia/Tokyo")
			},
			has: []string{"RECURRENCE-ID;TZID=Asia/Tokyo:20261110T170000", "DUE;TZID=America/New_York:20261110T040000"},
			spans: []string{
				"10-27 08:00 10-27 09:00 current", "11-03 08:00 11-03 09:00 upcoming", "11-10 08:00 11-10 09:00 upcoming",
			},
			from: date(2026, 10, 26, 0, 0), to: date(2026, 11, 12, 0, 0), zone: "UTC",
		},
		{
			// The series had no start: the override's own start moves as its
			// due, so that it keeps its own length.
			name: "G2: a later override's own start and due move as the series' due", master: berlinDue,
			overrides: [][]string{{
				"RECURRENCE-ID;TZID=Europe/Berlin:20261012T090000",
				"DTSTART;TZID=Europe/Berlin:20261012T060000", "DUE;TZID=Europe/Berlin:20261012T084500",
			}},
			rid: &thuDue, edit: rowEdit("2026-10-08 08:00", "2026-10-08 08:30"),
			has: []string{
				"RECURRENCE-ID;TZID=Europe/Berlin:20261012T080000",
				"DTSTART;TZID=Europe/Berlin:20261012T053000", "DUE;TZID=Europe/Berlin:20261012T081500",
			},
		},
		{
			name:      "a later override's own due stays where a start date added to an all-day series leaves the dues",
			master:    []string{"DUE;VALUE=DATE:20261005", "RRULE:FREQ=WEEKLY;BYDAY=MO,TH"},
			overrides: [][]string{{"RECURRENCE-ID;VALUE=DATE:20261012", "DUE:20261012T070000Z"}},
			rid:       ptr(date(2026, 10, 8, 0, 0)), edit: rowDates(ptr(date(2026, 10, 7, 0, 0)), ptr(date(2026, 10, 8, 0, 0)), true),
			has: []string{
				"DTSTART;VALUE=DATE:20261004", "DUE;VALUE=DATE:20261005", "BYDAY=SU,WE",
				"RECURRENCE-ID;VALUE=DATE:20261011", "DUE:20261012T070000Z",
			},
			lacks: []string{"DUE:20261011"},
		},
		{
			// #11: the series' start moves onto its due, which stays: so do
			// the override's own dates, which move as the series' due; its
			// RECURRENCE-ID follows the rule.
			name: "a later override's own dates stay where the series' start is removed and its due stays", master: berlinMonThu,
			overrides: [][]string{{
				"RECURRENCE-ID;TZID=Europe/Berlin:20261012T080000",
				"DTSTART;TZID=Europe/Berlin:20261012T080000", "DUE;TZID=Europe/Berlin:20261012T100000",
			}},
			rid: ptr(thursday), edit: rowEdit("", "2026-10-08 09:00"),
			has: []string{
				"DTSTART;TZID=Europe/Berlin:20261005T090000", "DUE;TZID=Europe/Berlin:20261005T090000",
				"RECURRENCE-ID;TZID=Europe/Berlin:20261012T090000",
				"DTSTART;TZID=Europe/Berlin:20261012T080000", "DUE;TZID=Europe/Berlin:20261012T100000",
			},
			lacks: []string{"DTSTART;TZID=Europe/Berlin:20261012T090000", "DUE;TZID=Europe/Berlin:20261012T110000"},
			spans: monThuSpans([][2]string{{"09:00", "09:00"}, {"09:00", "09:00"}, {"08:00", "10:00"}, {"09:00", "09:00"}}...),
		},
		{
			// Moved by the start's hour, its own start would lie after its
			// own due (RFC 5545 section 3.8.2.3).
			name: "a later override shorter than the series keeps its start before its due where the series' start is removed", master: berlinMonThu,
			overrides: [][]string{{
				"RECURRENCE-ID;TZID=Europe/Berlin:20261012T080000",
				"DTSTART;TZID=Europe/Berlin:20261012T083000", "DUE;TZID=Europe/Berlin:20261012T090000",
			}},
			rid: ptr(thursday), edit: rowEdit("", "2026-10-08 09:00"),
			has: []string{
				"RECURRENCE-ID;TZID=Europe/Berlin:20261012T090000",
				"DTSTART;TZID=Europe/Berlin:20261012T083000", "DUE;TZID=Europe/Berlin:20261012T090000",
			},
			lacks: []string{"DTSTART;TZID=Europe/Berlin:20261012T093000"},
			spans: monThuSpans([][2]string{{"09:00", "09:00"}, {"09:00", "09:00"}, {"08:30", "09:00"}, {"09:00", "09:00"}}...),
		},
		{
			// The series' start, removed, lands on its due moved onto the
			// start's place: the rule and the references stay, the
			// override's own dates move the hour the series' due does, so it
			// keeps its length.
			name:   "a later override's own dates move as the series' due where its start is removed and its due moved onto it",
			master: append(slices.Clone(berlinMonThu), "EXDATE;TZID=Europe/Berlin:20261015T080000"),
			overrides: [][]string{{
				"RECURRENCE-ID;TZID=Europe/Berlin:20261012T080000",
				"DTSTART;TZID=Europe/Berlin:20261012T080000", "DUE;TZID=Europe/Berlin:20261012T100000",
			}},
			rid: ptr(thursday), edit: rowEdit("", "2026-10-08 08:00"),
			has: []string{
				"DTSTART;TZID=Europe/Berlin:20261005T080000", "DUE;TZID=Europe/Berlin:20261005T080000",
				"EXDATE;TZID=Europe/Berlin:20261015T080000", "RECURRENCE-ID;TZID=Europe/Berlin:20261012T080000",
				"DTSTART;TZID=Europe/Berlin:20261012T070000", "DUE;TZID=Europe/Berlin:20261012T090000",
			},
			spans: []string{
				"10-05 08:00 10-05 08:00 current", "10-08 08:00 10-08 08:00 upcoming", "10-12 07:00 10-12 09:00 upcoming",
			},
		},
		{
			// The series' due, in New York, stays: so do the override's own
			// dates, read on that due's wall clock, not on the start's.
			name: "a later override's own dates stay where the series' start is removed and its due in another zone stays", master: startBerlinDueNY,
			overrides: [][]string{startBerlinDueNYOwn},
			rid:       ptr(thursday), edit: rowEdit("", "2026-10-08 09:00"),
			has: []string{
				"DTSTART;TZID=Europe/Berlin:20261005T090000", "DUE;TZID=America/New_York:20261005T030000",
				"RECURRENCE-ID;TZID=Europe/Berlin:20261012T090000",
				"DTSTART;TZID=Europe/Berlin:20261012T080000", "DUE;TZID=America/New_York:20261012T040000",
			},
			lacks: []string{"DTSTART;TZID=Europe/Berlin:20261012T090000", "DUE;TZID=America/New_York:20261011"},
			spans: monThuSpans([][2]string{{"09:00", "09:00"}, {"09:00", "09:00"}, {"08:00", "10:00"}, {"09:00", "09:00"}}...),
		},
		{
			// The series' due stays in New York, where its start, added,
			// moves the series into Berlin: the override's own due stays too.
			name: "a later override's own due stays where a start in another zone is added before the series' due", master: dueNY,
			overrides: [][]string{{"RECURRENCE-ID;TZID=America/New_York:20261012T030000", "DUE;TZID=America/New_York:20261012T040000"}},
			rid:       &thuDue, edit: startBerlinKeepDueNY("2026-10-08"),
			has: []string{
				"DTSTART;TZID=Europe/Berlin:20261005T080000", "DUE;TZID=America/New_York:20261005T030000",
				"RECURRENCE-ID;TZID=Europe/Berlin:20261012T080000", "DUE;TZID=America/New_York:20261012T040000",
			},
			lacks: []string{"DUE;TZID=America/New_York:20261011"},
			spans: monThuSpans([][2]string{{"08:00", "09:00"}, {"08:00", "09:00"}, {"08:00", "10:00"}, {"08:00", "09:00"}}...),
		},
		{
			name: "a later override without a start of its own keeps its due alone where the series' start is removed and its due stays", master: berlinMonThu,
			overrides: [][]string{mondayDueOnly},
			rid:       ptr(thursday), edit: rowEdit("", "2026-10-08 09:00"),
			has: []string{
				"DTSTART;TZID=Europe/Berlin:20261005T090000", "DUE;TZID=Europe/Berlin:20261005T090000",
				"RECURRENCE-ID;TZID=Europe/Berlin:20261012T090000",
			},
			check: dueOnlyKept, spans: dueOnlySpans,
		},
		{
			name: "at the current repeat, a later override's own due moves as the series' due where a start is added", master: berlinDue,
			overrides: [][]string{{"RECURRENCE-ID;TZID=Europe/Berlin:20261012T090000", "DUE;TZID=Europe/Berlin:20261012T090000"}},
			edit:      rowEdit("2026-10-05 08:00", "2026-10-05 08:30"),
			has: []string{
				"DTSTART;TZID=Europe/Berlin:20261005T080000", "DUE;TZID=Europe/Berlin:20261005T083000",
				"RECURRENCE-ID;TZID=Europe/Berlin:20261012T080000", "DUE;TZID=Europe/Berlin:20261012T083000",
			},
			spans: monThuSpans([][2]string{{"08:00", "08:30"}, {"08:00", "08:30"}, {"08:00", "08:30"}, {"08:00", "08:30"}}...),
		},
		{
			name: "at the current repeat, a later override's own dates stay where the series' start is removed and its due stays", master: berlinMonThu,
			overrides: [][]string{{
				"RECURRENCE-ID;TZID=Europe/Berlin:20261012T080000",
				"DTSTART;TZID=Europe/Berlin:20261012T080000", "DUE;TZID=Europe/Berlin:20261012T100000",
			}},
			edit: rowEdit("", "2026-10-05 09:00"),
			has: []string{
				"DTSTART;TZID=Europe/Berlin:20261005T090000", "DUE;TZID=Europe/Berlin:20261005T090000",
				"RECURRENCE-ID;TZID=Europe/Berlin:20261012T090000",
				"DTSTART;TZID=Europe/Berlin:20261012T080000", "DUE;TZID=Europe/Berlin:20261012T100000",
			},
			lacks: []string{"DTSTART;TZID=Europe/Berlin:20261012T090000", "DUE;TZID=Europe/Berlin:20261012T110000"},
			spans: monThuSpans([][2]string{{"09:00", "09:00"}, {"09:00", "09:00"}, {"08:00", "10:00"}, {"09:00", "09:00"}}...),
		},
		{
			name: "at the current repeat, a later override shorter than the series keeps its start before its due where the series' start is removed", master: berlinMonThu,
			overrides: [][]string{{
				"RECURRENCE-ID;TZID=Europe/Berlin:20261012T080000",
				"DTSTART;TZID=Europe/Berlin:20261012T083000", "DUE;TZID=Europe/Berlin:20261012T090000",
			}},
			edit: rowEdit("", "2026-10-05 09:00"),
			has: []string{
				"RECURRENCE-ID;TZID=Europe/Berlin:20261012T090000",
				"DTSTART;TZID=Europe/Berlin:20261012T083000", "DUE;TZID=Europe/Berlin:20261012T090000",
			},
			lacks: []string{"DTSTART;TZID=Europe/Berlin:20261012T093000"},
			spans: monThuSpans([][2]string{{"09:00", "09:00"}, {"09:00", "09:00"}, {"08:30", "09:00"}, {"09:00", "09:00"}}...),
		},
		{
			name: "at the current repeat, a later override without a start of its own keeps its due alone where the series' start is removed and its due stays", master: berlinMonThu,
			overrides: [][]string{mondayDueOnly},
			edit:      rowEdit("", "2026-10-05 09:00"),
			has: []string{
				"DTSTART;TZID=Europe/Berlin:20261005T090000", "DUE;TZID=Europe/Berlin:20261005T090000",
				"RECURRENCE-ID;TZID=Europe/Berlin:20261012T090000",
			},
			check: dueOnlyKept, spans: dueOnlySpans,
		},
		{
			name:   "at the current repeat, a later override's own dates stay where the series' start is removed and its due in another zone stays",
			master: startBerlinDueNY, overrides: [][]string{startBerlinDueNYOwn},
			edit: rowEdit("", "2026-10-05 09:00"),
			has: []string{
				"DTSTART;TZID=Europe/Berlin:20261005T090000", "DUE;TZID=America/New_York:20261005T030000",
				"RECURRENCE-ID;TZID=Europe/Berlin:20261012T090000",
				"DTSTART;TZID=Europe/Berlin:20261012T080000", "DUE;TZID=America/New_York:20261012T040000",
			},
			lacks: []string{"DTSTART;TZID=Europe/Berlin:20261012T090000", "DUE;TZID=America/New_York:20261011"},
			spans: monThuSpans([][2]string{{"09:00", "09:00"}, {"09:00", "09:00"}, {"08:00", "10:00"}, {"09:00", "09:00"}}...),
		},
		{
			name:   "at the current repeat, a later override's own due stays where a start in another zone is added before the series' due",
			master: dueNY, overrides: [][]string{{"RECURRENCE-ID;TZID=America/New_York:20261012T030000", "DUE;TZID=America/New_York:20261012T040000"}},
			edit: startBerlinKeepDueNY("2026-10-05"),
			has: []string{
				"DTSTART;TZID=Europe/Berlin:20261005T080000", "DUE;TZID=America/New_York:20261005T030000",
				"RECURRENCE-ID;TZID=Europe/Berlin:20261012T080000", "DUE;TZID=America/New_York:20261012T040000",
			},
			lacks: []string{"DUE;TZID=America/New_York:20261011"},
			spans: monThuSpans([][2]string{{"08:00", "09:00"}, {"08:00", "09:00"}, {"08:00", "10:00"}, {"08:00", "09:00"}}...),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tc.run(t)
		})
	}
}

// TestOverrideReadFromItsDue checks another app's override of a task series
// with a start, the override without a DTSTART of its own and with a DUE
// before its RECURRENCE-ID, as another app writes one or a start removed
// from the series leaves one (see TestAllRepeatsOwnDates; FR-16, FR-17):
// Lucid reads it from that due, so that the occurrence listing and the
// current repeat show its start on its due, never after it, and a change of
// its dates saved there carries no start after its due. One whose due lies
// after its RECURRENCE-ID reads from its RECURRENCE-ID, as before.
func TestOverrideReadFromItsDue(t *testing.T) {
	t.Parallel()
	// dueOnly is another app's override of berlinMonThu's repeat on day,
	// "20261005" or "20261012", due at due, "150405" in Berlin, without a
	// start of its own.
	dueOnly := func(day, due string) []string {
		return []string{"RECURRENCE-ID;TZID=Europe/Berlin:" + day + "T080000", "DUE;TZID=Europe/Berlin:" + day + "T" + due}
	}
	spans := func(t *testing.T, e *env, id string, want []string) {
		t.Helper()
		if got := repeatSpans(t, e, id, berlin(t, "2026-10-05 00:00"), berlin(t, "2026-10-16 00:00"), "Europe/Berlin"); !slices.Equal(got, want) {
			t.Errorf("repeats = %q; want %q", got, want)
		}
	}
	t.Run("a later repeat lists from another app's due before its RECURRENCE-ID", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, caldavtest.Options{})
		id := seedBerlin(t, e, berlinMonThu, dueOnly("20261012", "073000"))
		spans(t, e, id, monThuSpans([][2]string{{"08:00", "09:00"}, {"08:00", "09:00"}, {"07:30", "07:30"}, {"08:00", "09:00"}}...))
	})
	t.Run("a later repeat lists from its RECURRENCE-ID where another app's due lies after it", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, caldavtest.Options{})
		id := seedBerlin(t, e, berlinMonThu, dueOnly("20261012", "083000"))
		spans(t, e, id, monThuSpans([][2]string{{"08:00", "09:00"}, {"08:00", "09:00"}, {"08:00", "08:30"}, {"08:00", "09:00"}}...))
	})
	t.Run("the current repeat reads from another app's due before its RECURRENCE-ID", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, caldavtest.Options{})
		id := seedBerlin(t, e, berlinMonThu, dueOnly("20261005", "073000"))
		f := listedTodo(t, e, id)
		if at := ptr(berlin(t, "2026-10-05 07:30")); !sameTime(f.Start, at) || !sameTime(f.Due, at) {
			t.Errorf("current repeat from %v to %v; want both at %v", f.Start, f.Due, at)
		}
		spans(t, e, id, monThuSpans([][2]string{{"07:30", "07:30"}, {"08:00", "09:00"}, {"08:00", "09:00"}, {"08:00", "09:00"}}...))
	})
	t.Run("a date change saved at a later repeat read from its due is accepted", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, caldavtest.Options{})
		id := seedBerlin(t, e, berlinMonThu, dueOnly("20261012", "083000"))
		_, _, err := allRepeatsAt(t, e, id, thursday, func(in *domain.TodoInput) { rowEdit("", "2026-10-08 09:00")(t, in) })
		mustNoErr(t, err)
		_, _, err = allRepeatsAt(t, e, id, berlin(t, "2026-10-12 09:00"), shiftedBy(24*time.Hour))
		mustNoErr(t, err)
		spans(t, e, id, []string{
			"10-06 09:00 10-06 09:00 current", "10-09 09:00 10-09 09:00 upcoming", "10-13 08:30 10-13 08:30 upcoming",
		})
	})
	t.Run("a date change saved at the current repeat read from its due is accepted", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, caldavtest.Options{})
		id := seedBerlin(t, e, berlinMonThu, dueOnly("20261005", "073000"))
		f := listedTodo(t, e, id)
		_, _, err := e.svc.UpdateTodo(t.Context(), id, f.ETag, movedBy(&f, 24*time.Hour))
		mustNoErr(t, err)
		spans(t, e, id, []string{
			"10-06 07:30 10-06 07:30 current", "10-09 08:00 10-09 09:00 upcoming", "10-13 08:00 10-13 09:00 upcoming",
		})
	})
}

// TestRowRulesForFollowing checks that "this and following" saved at a
// later repeat R of a task series without a start, R showing a start of its
// own, saves the due the user removes there (FR-16, FR-17): the new series N
// gets a start of its own when it is split off, so the due leaves N, where
// "All repeats" would leave the series without a date (K1).
func TestRowRulesForFollowing(t *testing.T) {
	t.Parallel()
	e := newEnv(t, caldavtest.Options{})
	id := seedBerlin(t, e, berlinDue,
		[]string{"RECURRENCE-ID;TZID=Europe/Berlin:20261008T090000", "DTSTART;TZID=Europe/Berlin:20261008T080000"})
	res, _ := updateTodoFollowing(t, e, id, date(2026, 10, 8, 7, 0), func(in *domain.TodoInput) { in.Due = nil })
	checkStored(t, "N", storedObject(t, e, res.Todo.ID), []string{
		"RECURRENCE-ID;TZID=Europe/Berlin:20261008T090000", "DTSTART;TZID=Europe/Berlin:20261008T080000",
	}, []string{"DUE;"})
}

// TestAllRepeatsPortedShapes checks the shapes of the dates "All repeats"
// saved at a later repeat R gives a task series, ported from the client's
// former computation of them (FR-16, FR-17, FR-18): R is Thursday 8 October
// of a series on Mondays and Thursdays. "+title" saves R's dates as shown
// with a new title, which moves nothing.
func TestAllRepeatsPortedShapes(t *testing.T) {
	t.Parallel()
	const rule = "RRULE:FREQ=WEEKLY;BYDAY=MO,TH"
	thuDue, thuDate := date(2026, 10, 8, 7, 0), date(2026, 10, 8, 0, 0)
	title := func(_ *testing.T, in *domain.TodoInput) { in.Title = "New" }
	// due returns an edit that saves the due at, a time, the start left
	// as R shows it.
	due := func(at func(t *testing.T) time.Time) func(t *testing.T, in *domain.TodoInput) {
		return func(t *testing.T, in *domain.TodoInput) {
			t.Helper()
			in.Due, in.DueAllDay = ptr(at(t)), false
		}
	}
	inBerlin := func(wall string) func(t *testing.T) time.Time {
		return func(t *testing.T) time.Time {
			t.Helper()
			return berlin(t, wall)
		}
	}
	allDayShownAtTime := [][]string{{"RECURRENCE-ID;VALUE=DATE:20261008", "DUE:20261008T070000Z"}}
	ownStart := [][]string{{
		"RECURRENCE-ID;TZID=Europe/Berlin:20261008T090000",
		"DTSTART;TZID=Europe/Berlin:20261008T080000", "DUE;TZID=Europe/Berlin:20261008T090000",
	}}
	for _, tc := range []rowCase{
		{
			name: "1 moves the series as far as a later repeat moved, on the wall clock", master: berlinDue,
			rid: &thuDue, edit: due(inBerlin("2026-10-09 10:00")),
			has: []string{"DUE;TZID=Europe/Berlin:20261006T100000", "BYDAY=TU,FR"},
			spans: []string{
				"10-06 10:00 10-06 10:00 current", "10-09 10:00 10-09 10:00 upcoming", "10-13 10:00 10-13 10:00 upcoming",
			},
			from: berlin(t, "2026-10-04 00:00"), to: berlin(t, "2026-10-16 00:00"),
		},
		{
			name: "2 keeps the series' dates where the repeat's stay", master: berlinDue, rid: &thuDue, edit: title,
			has: []string{"DUE;TZID=Europe/Berlin:20261005T090000"}, lacks: []string{"DTSTART;TZID=Europe/Berlin:20261005"},
		},
		{
			name:   "3 keeps an all-day series all-day where a later repeat shown at a time stays",
			master: []string{"DUE;VALUE=DATE:20261005", rule}, overrides: allDayShownAtTime, rid: &thuDate, edit: title,
			has: []string{"DUE;VALUE=DATE:20261005", "DUE:20261008T070000Z"},
		},
		{
			name:   "4a keeps the series without a start where a later repeat's own start stays",
			master: berlinDue, overrides: ownStart, rid: &thuDue, edit: title,
			has: []string{"DUE;TZID=Europe/Berlin:20261005T090000"}, lacks: []string{"DTSTART;TZID=Europe/Berlin:20261005"},
		},
		{
			name:   "4b the due moves the series, the repeat's own start stays its own",
			master: berlinDue, overrides: ownStart, rid: &thuDue, edit: rowEdit("2026-10-08 08:00", "2026-10-08 10:00"),
			spans: []string{
				"10-05 10:00 10-05 10:00 current", "10-08 08:00 10-08 10:00 upcoming",
				"10-12 10:00 10-12 10:00 upcoming", "10-15 10:00 10-15 10:00 upcoming",
			},
		},
		{
			// Adapted: the server lists R of a series with a start with one.
			name:   "5 keeps the series' start where a later repeat's stays",
			master: berlinMonThu, rid: ptr(thursday), edit: title,
			has: []string{"DTSTART;TZID=Europe/Berlin:20261005T080000", "DUE;TZID=Europe/Berlin:20261005T090000"},
		},
		{
			name:   "6 keeps the wall clock across the DST change",
			master: []string{"DUE;TZID=Europe/Berlin:20261022T090000", rule},
			rid:    ptr(date(2026, 10, 29, 8, 0)), edit: due(inBerlin("2026-10-30 09:00")),
			has: []string{"DUE;TZID=Europe/Berlin:20261023T090000", "BYDAY=TU,FR"},
			spans: []string{
				"10-23 09:00 10-23 09:00 current", "10-27 09:00 10-27 09:00 upcoming", "10-30 09:00 10-30 09:00 upcoming",
			},
			from: berlin(t, "2026-10-22 00:00"), to: berlin(t, "2026-11-01 00:00"),
		},
		{
			name:   "7 takes the entered length",
			master: []string{"DTSTART;TZID=Europe/Berlin:20261005T090000", "DUE;TZID=Europe/Berlin:20261005T100000", rule},
			rid:    &thuDue, edit: rowEdit("2026-10-08 09:00", "2026-10-08 11:00"),
			has: []string{"DUE;TZID=Europe/Berlin:20261005T110000"},
		},
		{
			name:   "8 keeps the seconds of a due moved onto its start",
			master: []string{"DTSTART;TZID=Europe/Berlin:20261005T100030", "DUE;TZID=Europe/Berlin:20261005T110000", rule},
			rid:    ptr(time.Date(2026, 10, 8, 8, 0, 30, 0, time.UTC)),
			edit:   rowDates(ptr(time.Date(2026, 10, 8, 8, 0, 30, 0, time.UTC)), ptr(time.Date(2026, 10, 8, 8, 0, 30, 0, time.UTC)), false),
			has:    []string{"DTSTART;TZID=Europe/Berlin:20261005T100030", "DUE;TZID=Europe/Berlin:20261005T100030"},
		},
		{
			name:   "9a a start date the user adds to an all-day series",
			master: []string{"DUE;VALUE=DATE:20261005", rule}, rid: &thuDate,
			edit: rowDates(ptr(date(2026, 10, 7, 0, 0)), ptr(thuDate), true),
			has:  []string{"DTSTART;VALUE=DATE:20261004", "DUE;VALUE=DATE:20261005", "BYDAY=SU,WE"},
		},
		{
			name:   "9b a time given at a repeat of an all-day series makes it timed",
			master: []string{"DUE;VALUE=DATE:20261005", rule}, rid: &thuDate,
			edit: func(t *testing.T, in *domain.TodoInput) {
				t.Helper()
				due(inBerlin("2026-10-08 10:00"))(t, in)
				in.Timezone = ptr("Europe/Berlin")
			},
			has: []string{"DUE;TZID=Europe/Berlin:20261005T100000"}, lacks: []string{"VALUE=DATE"},
		},
		{
			name:   "10a a repeat another app shows at a time keeps an all-day series all-day",
			master: []string{"DUE;VALUE=DATE:20261005", rule}, overrides: allDayShownAtTime, rid: &thuDate,
			edit: due(func(*testing.T) time.Time { return date(2026, 10, 8, 8, 0) }),
			has:  []string{"DUE;VALUE=DATE:20261005", "DUE:20261008T080000Z"},
		},
		{
			name:      "10b a repeat another app shows as a date keeps a timed series timed",
			master:    berlinDue,
			overrides: [][]string{{"RECURRENCE-ID;TZID=Europe/Berlin:20261008T090000", "DUE;VALUE=DATE:20261008"}},
			rid:       &thuDue, edit: due(inBerlin("2026-10-08 10:00")),
			has: []string{"DUE;TZID=Europe/Berlin:20261005T090000", "DUE;TZID=Europe/Berlin:20261008T100000"},
		},
		{
			name:   "11 removes a date the repeat loses",
			master: []string{"DTSTART;TZID=Europe/Berlin:20261005T080000", "DUE;TZID=Europe/Berlin:20261005T090000", rule},
			rid:    ptr(thursday), edit: rowEdit("", "2026-10-08 09:00"),
			has: []string{"DTSTART;TZID=Europe/Berlin:20261005T090000", "DUE;TZID=Europe/Berlin:20261005T090000"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tc.run(t)
		})
	}
}

// repeatMoveCase is one row of the case table shared with the browser's
// taskShiftRefusal and taskRuleRefusal (FR-17): a move of a later repeat of
// a task series, shown at Shown, to To, from the series' current repeat at
// Current, each a wall clock in the series' zone, "2006-01-02T15:04"; ByDays
// for a move between a date and a time; NewRule, where set, the rule the
// save gives the series instead, "" for none, and, for a rule, Start, where
// it starts over, and Edited, the repeat's first date as entered, which
// spellOut reads. Want is null for a move the series follows, else the
// browser's reason.
type repeatMoveCase struct {
	Name    string  `json:"name"`
	Rule    string  `json:"rule"`
	NewRule *string `json:"newRule"`
	Current string  `json:"current"`
	Shown   string  `json:"shown"`
	To      string  `json:"to"`
	Start   string  `json:"start"`
	Edited  string  `json:"edited"`
	ByDays  bool    `json:"byDays"`
	Want    *string `json:"want"`
}

// readRepeatMoveCases reads the case table shared with the browser.
func readRepeatMoveCases(t *testing.T) []repeatMoveCase {
	t.Helper()
	data, err := os.ReadFile("testdata/task-repeat-move.json")
	if err != nil {
		t.Fatalf("read testdata: %v", err)
	}
	var cases []repeatMoveCase
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatalf("unmarshal testdata: %v", err)
	}
	return cases
}

// TestRepeatMoveRefusal checks repeatMoveRefusal against the case table
// shared with the browser's taskShiftRefusal (FR-17): the series moves from
// its current repeat by the months and days, or days, its later repeat moves
// from where it is shown; a rule on fixed days refuses what seriesShift
// refuses, and a monthly or yearly rule a repeat shown on another day of the
// month, or a move onto a day some of its months lack. The rows with a new
// rule check ruleChangeRefusal, shared with the browser's taskRuleRefusal:
// the current repeat alone moves, which no rule on fixed days refuses;
// whatever days the old rule is on, its months must not put it on a month
// that lacks its day unless its days bring it onto one that month has, and
// on fixed days the days carry it over a month end; and a new rule's
// INTERVAL must count from where the series starts over in the period of
// the repeat saved, as entered.
func TestRepeatMoveRefusal(t *testing.T) {
	t.Parallel()
	reasons := map[string]error{
		"fixedDays": errMoveFixedDays, "fixedTimes": errMoveFixedDays, "offDay": errRepeatOffDay, "offMonth": errRepeatOffMonth,
		"offPhase": errRuleOffPhase,
	}
	wall := func(t *testing.T, s string) time.Time {
		t.Helper()
		w, err := time.Parse("2006-01-02T15:04", s)
		mustNoErr(t, err)
		return w
	}
	for _, c := range readRepeatMoveCases(t) {
		t.Run(c.Name, func(t *testing.T) {
			t.Parallel()
			current, shown, to := wall(t, c.Current), wall(t, c.Shown), wall(t, c.To)
			var err error
			if c.NewRule != nil {
				var start, edited time.Time
				if *c.NewRule != "" {
					start, edited = wall(t, c.Start), wall(t, c.Edited)
				}
				err = ruleChangeRefusal(c.Rule, *c.NewRule, current, shown, to, start, edited, c.ByDays)
			} else {
				err = repeatMoveRefusal(c.Rule, current, shown, to, c.ByDays)
			}
			if c.Want == nil {
				mustNoErr(t, err)
				return
			}
			want, ok := reasons[*c.Want]
			if !ok {
				t.Fatalf("unknown reason %q", *c.Want)
			}
			if !errors.Is(err, want) || !errors.Is(err, domain.ErrSeriesMoveUnsupported) {
				t.Fatalf("refusal = %v; want %v", err, want)
			}
		})
	}
}

// TestWallSteps checks the distance between two wall clocks by which a move
// of a series moves its values (FR-17): a monthly or yearly rule's in
// calendar months and then days, any other rule's in calendar days, with
// the change in the time of day unless the move is by days alone.
func TestWallSteps(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name               string
		rule               string
		from, to           time.Time
		byDays             bool
		months, days, secs int
	}{
		{
			name: "a monthly rule from the 31st to the 30th of the next month", rule: "FREQ=MONTHLY",
			from: date(2026, 3, 31, 9, 0), to: date(2026, 4, 30, 9, 0), months: 1, days: -1,
		},
		{
			name: "a monthly rule within its month, an hour later", rule: "FREQ=MONTHLY",
			from: date(2026, 1, 15, 9, 0), to: date(2026, 1, 31, 10, 0), days: 16, secs: 3600,
		},
		{
			name: "a weekly rule from Monday to Friday", rule: "FREQ=WEEKLY",
			from: date(2026, 10, 5, 9, 0), to: date(2026, 10, 9, 9, 0), days: 4,
		},
		{
			name: "a weekly rule by its days alone", rule: "FREQ=WEEKLY",
			from: date(2026, 10, 5, 9, 0), to: date(2026, 10, 5, 10, 30), byDays: true,
		},
		{
			name: "a yearly rule onto February 29", rule: "FREQ=YEARLY",
			from: date(2028, 2, 28, 9, 0), to: date(2028, 2, 29, 9, 0), days: 1,
		},
		{
			name: "a daily rule over a month end in calendar days", rule: "FREQ=DAILY",
			from: date(2026, 1, 31, 9, 0), to: date(2026, 2, 1, 9, 0), days: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if months, days, secs := wallSteps(tc.rule, tc.from, tc.to, tc.byDays); months != tc.months || days != tc.days || secs != tc.secs {
				t.Errorf("wallSteps = %d months, %d days, %d s; want %d, %d, %d", months, days, secs, tc.months, tc.days, tc.secs)
			}
		})
	}
}

// TestWallMoved checks the wall clock a move of a task series by wallSteps'
// months, days and seconds gives a date (FR-17): each forwards and back on
// its own, a day its month lacks and a time past midnight running over into
// the next, and all three at once.
func TestWallMoved(t *testing.T) {
	t.Parallel()
	mid := date(2026, 1, 15, 9, 30)
	for _, tc := range []struct {
		name               string
		w                  time.Time
		months, days, secs int
		want               time.Time
	}{
		{name: "two months later", w: mid, months: 2, want: date(2026, 3, 15, 9, 30)},
		{name: "two months earlier, into the year before", w: mid, months: -2, want: date(2025, 11, 15, 9, 30)},
		{name: "three days later", w: mid, days: 3, want: date(2026, 1, 18, 9, 30)},
		{name: "three days earlier", w: mid, days: -3, want: date(2026, 1, 12, 9, 30)},
		{name: "an hour and a half later", w: mid, secs: 5400, want: date(2026, 1, 15, 11, 0)},
		{name: "an hour and a half earlier", w: mid, secs: -5400, want: date(2026, 1, 15, 8, 0)},
		{name: "a month from the 31st runs over a day its month lacks", w: date(2026, 1, 31, 9, 0), months: 1, want: date(2026, 3, 3, 9, 0)},
		{name: "an hour past midnight runs over into the next day", w: date(2026, 1, 31, 23, 30), secs: 3600, want: date(2026, 2, 1, 0, 30)},
		{name: "a month, a day back and an hour at once", w: date(2026, 3, 31, 9, 0), months: 1, days: -1, secs: 3600, want: date(2026, 4, 30, 10, 0)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := wallMoved(tc.w, tc.months, tc.days, tc.secs); !got.Equal(tc.want) || got.Location() != time.UTC {
				t.Errorf("wallMoved(%v, %d, %d, %d) = %v; want %v, read as UTC", tc.w, tc.months, tc.days, tc.secs, got, tc.want)
			}
		})
	}
}

// TestMeasuredAt checks the date of a task series at an instance of its rule
// on the row a move is measured on (FR-17): the instance itself, or, for the
// due of a series with a start, its due there.
func TestMeasuredAt(t *testing.T) {
	t.Parallel()
	late, _ := testSeries(t, []string{
		"DTSTART;TZID=Europe/Berlin:20261005T230000", "DUE;TZID=Europe/Berlin:20261006T003000", "RRULE:FREQ=WEEKLY",
	})
	onDue, _ := testSeries(t, []string{"DUE;TZID=Europe/Berlin:20261005T230000", "RRULE:FREQ=WEEKLY"})
	noDue, _ := testSeries(t, []string{"DTSTART;TZID=Europe/Berlin:20261005T230000", "RRULE:FREQ=WEEKLY"})
	at := date(2026, 10, 5, 21, 0) // Monday 23:00 in Berlin
	for _, tc := range []struct {
		name    string
		s       *todoSeries
		fromDue bool
		want    time.Time
	}{
		{name: "the start", s: late, want: at},
		{name: "the due of a series with a start", s: late, fromDue: true, want: date(2026, 10, 5, 22, 30)},
		{name: "the due of a series without a start", s: onDue, fromDue: true, want: at},
		{name: "a series without a due", s: noDue, fromDue: true, want: at},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := tc.s.measuredAt(tc.s.event(at), tc.fromDue); !got.t.Equal(tc.want) || got.allDay {
				t.Errorf("measuredAt = %+v; want %v, a time", got, tc.want)
			}
		})
	}
}

// TestMovedMeasured checks the date a move of a task series from an instance
// of its rule puts its date on the row measured onto (FR-17): the instance
// moved, or, for the due of a series with a start, its due there moved as
// measured, which a monthly rule can put on another day of the month than
// its start moved plus its length.
func TestMovedMeasured(t *testing.T) {
	t.Parallel()
	// From 30 April at 9:00 in Berlin, due on 1 May, monthly.
	dayBefore, _ := testSeries(t, []string{
		"DTSTART;TZID=Europe/Berlin:20260430T090000", "DUE;TZID=Europe/Berlin:20260501T090000", "RRULE:FREQ=MONTHLY",
	})
	onDue, _ := testSeries(t, []string{"DUE;TZID=Europe/Berlin:20260501T090000", "RRULE:FREQ=MONTHLY"})
	for _, tc := range []struct {
		name    string
		s       *todoSeries
		from    string // the instance, in Berlin
		fromDue bool
		months  int // the move, none where 0
		want    string
	}{
		{name: "the start, moved", s: dayBefore, from: "2026-04-30 09:00", months: 1, want: "2026-05-30 09:00"},
		{name: "the due, moved as measured", s: dayBefore, from: "2026-04-30 09:00", fromDue: true, months: 1, want: "2026-06-01 09:00"},
		{name: "the due, without a move", s: dayBefore, from: "2026-04-30 09:00", fromDue: true, want: "2026-05-01 09:00"},
		{name: "the due of a series without a start", s: onDue, from: "2026-05-01 09:00", fromDue: true, months: 1, want: "2026-06-01 09:00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var shift func(dateValue) dateValue
			if tc.months != 0 {
				shift = tc.s.wallMove(tc.months, 0, 0, tc.s.anchor.loc())
			}
			got := tc.s.movedMeasured(tc.s.event(berlin(t, tc.from)), shift, tc.fromDue)
			if want := berlin(t, tc.want); !got.t.Equal(want) || got.allDay {
				t.Errorf("movedMeasured = %+v; want %v, a time", got, want)
			}
		})
	}
}

// TestAllRepeatsFromLaterRefusesMonthEnd checks that "All repeats" saved at a
// later repeat of a monthly task series refuses a move that puts one of its
// repeats on a day its month lacks, as an event series refuses it, and
// writes nothing (FR-17): from 31 January, the repeat of 31 March moved to
// 30 April would move the series to 30 February, which runs over into
// March. That holds for a move between a time and a date too, and for one
// measured on the due, from the series' due, whose day of the month a month
// end can shift at a repeat. It holds too where the series recurs from
// another of its dates than before, its due where the start is removed or
// a start that is added, so that its rule moves by another distance than
// was measured (see refShift). A move every month can follow moves the
// series and its later references by the months and days measured, so they
// stay on its repeats; a start removed has the series recur from its due
// moved as measured, also where its start moved so would lie on a day some
// months lack.
func TestAllRepeatsFromLaterRefusesMonthEnd(t *testing.T) {
	t.Parallel()
	monthly := []string{"DTSTART;TZID=Europe/Berlin:20260131T090000", "RRULE:FREQ=MONTHLY"}
	// Another app's override of the repeat of 31 May.
	may := []string{"RECURRENCE-ID;TZID=Europe/Berlin:20260531T090000", "SUMMARY:May own"}
	march := berlin(t, "2026-03-31 09:00")
	at := func(wall string) func(t *testing.T, in *domain.TodoInput) {
		return func(t *testing.T, in *domain.TodoInput) {
			t.Helper()
			in.Start = ptr(berlin(t, wall))
		}
	}
	onDate := func(y int, m time.Month, d int) func(t *testing.T, in *domain.TodoInput) {
		return func(t *testing.T, in *domain.TodoInput) {
			t.Helper()
			in.Start, in.StartAllDay = ptr(date(y, m, d, 0, 0)), true
		}
	}
	// From 30 January at 9:00, due a day later, monthly: its dues are on the
	// 31st, but on the 1st where a month has no 31st, as on 1 May.
	dayBefore := []string{
		"DTSTART;TZID=Europe/Berlin:20260130T090000", "DUE;TZID=Europe/Berlin:20260131T090000", "RRULE:FREQ=MONTHLY",
	}
	dueAt := func(wall string) func(t *testing.T, in *domain.TodoInput) {
		return func(t *testing.T, in *domain.TodoInput) {
			t.Helper()
			in.Start, in.Due = nil, ptr(berlin(t, wall))
		}
	}
	for _, tc := range []struct {
		name      string
		master    []string
		overrides [][]string
		rid       time.Time
		edit      func(t *testing.T, in *domain.TodoInput)
		want      error // errRepeatOffMonth where nil
	}{
		{name: "to the 30th of the next month", master: monthly, rid: march, edit: at("2026-04-30 09:00")},
		{name: "to the 30th of the next month, as a date", master: monthly, overrides: [][]string{may}, rid: march, edit: onDate(2026, 4, 30)},
		{
			// From 29 January to its due on the 31st, the start removed at the
			// repeat of 29 March and its due moved from the 31st to 30 April:
			// the series' due of 31 January would move to 30 February.
			name: "a start removed, measured from the series' due",
			master: []string{
				"DTSTART;TZID=Europe/Berlin:20260129T090000", "DUE;TZID=Europe/Berlin:20260131T090000", "RRULE:FREQ=MONTHLY",
			},
			rid:  berlin(t, "2026-03-29 09:00"),
			edit: dueAt("2026-04-30 09:00"),
		},
		{
			// The repeat of 30 April is due on 1 May, the series on the 31st
			// at its current repeat: a day moved from there is not one the
			// series' due moves by.
			name:   "a start removed at a repeat due on another day of the month than the series",
			master: dayBefore, rid: berlin(t, "2026-04-30 09:00"), edit: dueAt("2026-05-02 09:00"), want: errRepeatOffDay,
		},
		{
			// The due of the repeat of 30 March kept: the series would recur
			// from its due of 31 January, and lose April's repeat of the
			// 30th, which another app moved, and those of June, September
			// and November.
			name:      "a start removed, the series moved onto its due's day of the month",
			master:    dayBefore,
			overrides: [][]string{{"RECURRENCE-ID;TZID=Europe/Berlin:20260430T090000", "SUMMARY:April own"}},
			rid:       berlin(t, "2026-03-30 09:00"),
			edit:      dueAt("2026-03-31 09:00"),
		},
		{
			name:   "a start removed, the series moved onto its due's day of the month, as a date",
			master: dayBefore, rid: berlin(t, "2026-03-30 09:00"),
			edit: func(t *testing.T, in *domain.TodoInput) {
				t.Helper()
				in.Start, in.Due, in.DueAllDay = nil, ptr(date(2026, 3, 31, 0, 0)), true
			},
		},
		{
			name:   "a start removed from an all-day series, which then recurs from its due on the 31st",
			master: []string{"DTSTART;VALUE=DATE:20260130", "DUE;VALUE=DATE:20260131", "RRULE:FREQ=MONTHLY"},
			rid:    date(2026, 3, 30, 0, 0),
			edit: func(t *testing.T, in *domain.TodoInput) {
				t.Helper()
				in.Start = nil
			},
		},
		{
			// Due on the 1st at 9:00: a start the day before, both made
			// dates at the repeat of 1 March, would have the series recur
			// from 31 January.
			name:   "a start the day before a due on the 1st, both made dates",
			master: []string{"DUE;TZID=Europe/Berlin:20260201T090000", "RRULE:FREQ=MONTHLY"},
			rid:    berlin(t, "2026-03-01 09:00"),
			edit: func(t *testing.T, in *domain.TodoInput) {
				t.Helper()
				in.Start, in.StartAllDay = ptr(date(2026, 2, 28, 0, 0)), true
				in.Due, in.DueAllDay = ptr(date(2026, 3, 1, 0, 0)), true
			},
		},
		{
			// An all-day series due on the 1st, whose repeat of 1 March
			// another app shows at 9:00: a start the day before would have
			// it recur from 31 January.
			name:      "a start the day before added to an all-day series at a repeat shown at a time",
			master:    []string{"DUE;VALUE=DATE:20260201", "RRULE:FREQ=MONTHLY"},
			overrides: [][]string{{"RECURRENCE-ID;VALUE=DATE:20260301", "DUE;TZID=Europe/Berlin:20260301T090000"}},
			rid:       date(2026, 3, 1, 0, 0),
			edit: func(t *testing.T, in *domain.TodoInput) {
				t.Helper()
				in.Start, in.Timezone = ptr(berlin(t, "2026-02-28 09:00")), ptr("Europe/Berlin")
			},
		},
		{
			// At 23:30 from 30 January; another app shows the repeat of 30
			// March at 10:00. An hour later moves nothing there past
			// midnight, but the series to 00:30 on 31 January.
			name:   "a time moved past midnight of the series' date onto the 31st",
			master: []string{"DTSTART;TZID=Europe/Berlin:20260130T233000", "RRULE:FREQ=MONTHLY"},
			overrides: [][]string{{
				"RECURRENCE-ID;TZID=Europe/Berlin:20260330T233000", "DTSTART;TZID=Europe/Berlin:20260330T100000",
			}},
			rid:  berlin(t, "2026-03-30 23:30"),
			edit: at("2026-03-30 11:00"),
		},
		{
			// Due on the 1st without a start: a start the day before, added
			// at the repeat of 1 March, would have the series recur from 31
			// January.
			name:   "a start added the day before a due on the 1st",
			master: []string{"DUE;TZID=Europe/Berlin:20260201T090000", "RRULE:FREQ=MONTHLY"},
			rid:    berlin(t, "2026-03-01 09:00"),
			edit: func(t *testing.T, in *domain.TodoInput) {
				t.Helper()
				in.Start = ptr(berlin(t, "2026-02-28 09:00"))
			},
		},
	} {
		t.Run("refuses "+tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, caldavtest.Options{})
			id := seedBerlin(t, e, tc.master, tc.overrides...)
			seeded := storedObject(t, e, id)
			e.mock.ResetCounts()
			_, _, err := allRepeatsAt(t, e, id, tc.rid, func(in *domain.TodoInput) { tc.edit(t, in) })
			want := tc.want
			if want == nil {
				want = errRepeatOffMonth
			}
			mustErr(t, err, want)
			mustErr(t, err, domain.ErrSeriesMoveUnsupported)
			mustWriteNothing(t, e, id, seeded)
		})
	}
	for _, tc := range []struct {
		name      string
		master    []string // monthly with May's override where nil
		overrides [][]string
		rid       time.Time
		edit      func(t *testing.T, in *domain.TodoInput)
		has       []string
		lacks     []string
	}{
		{
			name: "to the 20th of the next month", edit: at("2026-04-20 09:00"),
			has:   []string{"DTSTART;TZID=Europe/Berlin:20260220T090000", "RECURRENCE-ID;TZID=Europe/Berlin:20260620T090000"},
			lacks: []string{"20260531"},
		},
		{
			name: "to the 20th of the next month, as a date", edit: onDate(2026, 4, 20),
			has:   []string{"DTSTART;VALUE=DATE:20260220", "RECURRENCE-ID;VALUE=DATE:20260620"},
			lacks: []string{"20260531"},
		},
		{
			// From the 10th, due on the 12th: every month has the 12th.
			name: "a start removed, the series moved onto its due's day within the month",
			master: []string{
				"DTSTART;TZID=Europe/Berlin:20260110T090000", "DUE;TZID=Europe/Berlin:20260112T090000", "RRULE:FREQ=MONTHLY",
			},
			rid: berlin(t, "2026-03-10 09:00"), edit: dueAt("2026-03-12 09:00"),
			has:   []string{"DTSTART;TZID=Europe/Berlin:20260112T090000", "RRULE:FREQ=MONTHLY\r\n"},
			lacks: []string{"20260110"},
		},
		{
			// From 30 April, due on 1 May: the repeat of 30 June, due on 1
			// July, moved to 1 August moves the series' due of 1 May a month
			// as measured, to 1 June, and the series recurs from there on the
			// 1st, also in June, September and November; another app's
			// override of 30 August follows the rule onto 1 October. Before,
			// the due lay a day after the start moved a month, on 31 May, a
			// day June lacks, and the move was refused.
			name: "a start removed, its due a month later",
			master: []string{
				"DTSTART;TZID=Europe/Berlin:20260430T090000", "DUE;TZID=Europe/Berlin:20260501T090000", "RRULE:FREQ=MONTHLY",
			},
			overrides: [][]string{{"RECURRENCE-ID;TZID=Europe/Berlin:20260830T090000", "SUMMARY:August own"}},
			rid:       berlin(t, "2026-06-30 09:00"), edit: dueAt("2026-08-01 09:00"),
			has: []string{
				"DTSTART;TZID=Europe/Berlin:20260601T090000", "DUE;TZID=Europe/Berlin:20260601T090000", "RRULE:FREQ=MONTHLY\r\n",
				"RECURRENCE-ID;TZID=Europe/Berlin:20261001T090000",
			},
			lacks: []string{"20260430", "20260531", "20260830"},
		},
		{
			name:   "a start added the day before a due on the 15th",
			master: []string{"DUE;TZID=Europe/Berlin:20260215T090000", "RRULE:FREQ=MONTHLY"},
			rid:    berlin(t, "2026-03-15 09:00"),
			edit: func(t *testing.T, in *domain.TodoInput) {
				t.Helper()
				in.Start = ptr(berlin(t, "2026-03-14 09:00"))
			},
			has: []string{
				"DTSTART;TZID=Europe/Berlin:20260214T090000", "DUE;TZID=Europe/Berlin:20260215T090000", "RRULE:FREQ=MONTHLY\r\n",
			},
		},
	} {
		t.Run("follows "+tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, caldavtest.Options{})
			master, overrides, rid := tc.master, tc.overrides, tc.rid
			if master == nil {
				master, overrides, rid = monthly, [][]string{may}, march
			}
			id := seedBerlin(t, e, master, overrides...)
			_, _, err := allRepeatsAt(t, e, id, rid, func(in *domain.TodoInput) { tc.edit(t, in) })
			mustNoErr(t, err)
			checkStored(t, "series", storedObject(t, e, id), tc.has, tc.lacks)
		})
	}
}

// TestAllRepeatsAtCurrentOverMonthEnd checks that a monthly task series moved
// to the 31st at its current repeat, without instanceStart, as the editor
// saves it there and a drag of any repeat sends it, still moves (FR-17): it
// then recurs on the 31st, and RFC 5545 skips the months without one. A
// start removed at a current repeat another app moved, which moves the
// series as measured there (see moveShown), has the series recur from its
// due moved as measured, on the day the due was moved to.
func TestAllRepeatsAtCurrentOverMonthEnd(t *testing.T) {
	t.Parallel()
	t.Run("to the 31st", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, caldavtest.Options{})
		id := seedBerlin(t, e, []string{"DTSTART;TZID=Europe/Berlin:20260115T090000", "RRULE:FREQ=MONTHLY"})
		f := listedTodo(t, e, id)
		in := editInput(&f)
		in.Start = ptr(berlin(t, "2026-01-31 09:00"))
		_, _, err := e.svc.UpdateTodo(t.Context(), id, f.ETag, in)
		mustNoErr(t, err)
		checkStored(t, "series", storedObject(t, e, id), []string{"DTSTART;TZID=Europe/Berlin:20260131T090000", "RRULE:FREQ=MONTHLY\r\n"}, nil)
	})
	t.Run("a start removed at a repeat another app moved, its due a month later", func(t *testing.T) {
		t.Parallel()
		// From 30 April at 9:00, due on 1 May, monthly; another app shows
		// the current repeat an hour later. Its start removed and its due
		// moved from 1 May to 1 June: the series' due of 1 May moves a month
		// as measured, so the series recurs on the 1st, and the override,
		// moved along, has the due entered. Before, the series' due lay a
		// day after its start moved a month, on 31 May, and the series
		// lacked the repeats of June, September and November.
		rowCase{
			master: []string{
				"DTSTART;TZID=Europe/Berlin:20260430T090000", "DUE;TZID=Europe/Berlin:20260501T090000", "RRULE:FREQ=MONTHLY",
			},
			overrides: [][]string{{
				"RECURRENCE-ID;TZID=Europe/Berlin:20260430T090000",
				"DTSTART;TZID=Europe/Berlin:20260430T100000", "DUE;TZID=Europe/Berlin:20260501T100000",
			}},
			edit: func(t *testing.T, in *domain.TodoInput) {
				t.Helper()
				in.Start, in.Due = nil, ptr(berlin(t, "2026-06-01 10:00"))
			},
			has: []string{
				"DTSTART;TZID=Europe/Berlin:20260601T090000", "DUE;TZID=Europe/Berlin:20260601T090000", "RRULE:FREQ=MONTHLY\r\n",
				"RECURRENCE-ID;TZID=Europe/Berlin:20260601T090000", "DUE;TZID=Europe/Berlin:20260601T100000",
			},
			lacks: []string{"20260531", "20260430"},
			spans: []string{
				"06-01 10:00 06-01 10:00 current", "07-01 09:00 07-01 09:00 upcoming", "08-01 09:00 08-01 09:00 upcoming",
				"09-01 09:00 09-01 09:00 upcoming", "10-01 09:00 10-01 09:00 upcoming", "11-01 09:00 11-01 09:00 upcoming",
			},
			from: berlin(t, "2026-05-01 00:00"), to: berlin(t, "2026-12-01 00:00"),
		}.run(t)
	})
}

// TestRuleChangedAtLaterRepeat checks a rule changed or removed with "All
// repeats" at a later repeat R of a task series, Thursday 8 October of a
// series on Mondays and Thursdays (FR-16, FR-17): the series starts over at
// its current repeat, which counts as its first date, and what a plain rule
// takes from its start, the weekday or the day of the month, is read at R's
// dates as entered and written out, as the editor shows it there. Without a
// change of R's dates the current repeat stays where it is shown; with one
// it moves as far, at the length entered where it differs from R's as
// shown, else at the series' own, never at the length another app's
// override of the current repeat has. "Does not repeat" leaves the current
// repeat a single task, moved as far. A rule whose INTERVAL counts its
// periods from where the series starts over, the current repeat moved or a
// start added at R, in another period than R's dates entered, and a move
// that puts the current repeat on a day its month lacks, from a rule on
// fixed days only where its months reach a month without its day and its
// days don't bring it onto one, are refused, and nothing is written; on
// fixed days, the days count as a plain offset from a day the months keep,
// also over a month end. A rule changed at the current repeat keeps the
// series' length too.
//
// The old rule follows nothing, so a new start or due, added or removed at
// R, is not held to it over a month end, as a move that keeps the rule is
// (see TestAllRepeatsFromLaterRefusesMonthEnd): it starts the new rule at
// the current repeat as R's change moves it.
func TestRuleChangedAtLaterRepeat(t *testing.T) {
	t.Parallel()
	thu, mon12 := thursday, date(2026, 10, 12, 6, 0)
	// Another app's override of the current repeat, Monday 5 October, four
	// hours long.
	curLong := berlinOverride("20261005", "08:00", "12:00")
	rule := func(rr string, edit func(t *testing.T, in *domain.TodoInput)) func(t *testing.T, in *domain.TodoInput) {
		return func(t *testing.T, in *domain.TodoInput) {
			t.Helper()
			if edit != nil {
				edit(t, in)
			}
			*in = withRule(*in, rr)
		}
	}
	// R's dates entered on Thursday 8 October, "15:04" in Berlin.
	onThu := func(start, due string) func(t *testing.T, in *domain.TodoInput) {
		return func(t *testing.T, in *domain.TodoInput) {
			t.Helper()
			in.Start, in.Due = ptr(berlin(t, "2026-10-08 "+start)), ptr(berlin(t, "2026-10-08 "+due))
		}
	}
	from, to := berlin(t, "2026-10-05 00:00"), berlin(t, "2026-10-23 00:00")
	// A single task: the master has no RRULE (the VTIMEZONE has its own).
	noRule := func(t *testing.T, e *env, id string) {
		t.Helper()
		if p := mainComponent(mustParse(t, storedObject(t, e, id)), ical.CompToDo).Props.Get(ical.PropRecurrenceRule); p != nil {
			t.Errorf("master has RRULE %s; want none", p.Value)
		}
	}
	// From 30 January at 9:00, due a day later, monthly.
	dayBefore := []string{
		"DTSTART;TZID=Europe/Berlin:20260130T090000", "DUE;TZID=Europe/Berlin:20260131T090000", "RRULE:FREQ=MONTHLY",
	}
	for _, c := range []rowCase{
		{
			name: `"Every week" picked at Thursday's repeat repeats on Thursdays, the current repeat first`,
			rid:  &thu, edit: rule("FREQ=WEEKLY", nil),
			has: []string{"RRULE:FREQ=WEEKLY;BYDAY=TH\r\n", "DTSTART;TZID=Europe/Berlin:20261005T080000"},
			spans: []string{
				"10-05 08:00 10-05 09:00 current", "10-08 08:00 10-08 09:00 upcoming",
				"10-15 08:00 10-15 09:00 upcoming", "10-22 08:00 10-22 09:00 upcoming",
			},
		},
		{
			name: "moved there too, from the current repeat moved as far",
			rid:  &thu,
			edit: rule("FREQ=WEEKLY", func(t *testing.T, in *domain.TodoInput) {
				t.Helper()
				in.Start, in.Due = ptr(berlin(t, "2026-10-09 09:00")), ptr(berlin(t, "2026-10-09 10:00"))
			}),
			has: []string{
				"RRULE:FREQ=WEEKLY;BYDAY=FR\r\n", "DTSTART;TZID=Europe/Berlin:20261006T090000", "DUE;TZID=Europe/Berlin:20261006T100000",
			},
			spans: []string{"10-06 09:00 10-06 10:00 current", "10-09 09:00 10-09 10:00 upcoming", "10-16 09:00 10-16 10:00 upcoming"},
		},
		{
			// Another app shows the current repeat at 10:00: it stays there,
			// at the series' length, and the rule takes Thursday's time.
			name:      "the current repeat stays where another app shows it, the rule at the later repeat's time",
			overrides: [][]string{berlinOverride("20261005", "10:00", "12:00")}, rid: &thu, edit: rule("FREQ=WEEKLY", nil),
			has: []string{
				"DTSTART;TZID=Europe/Berlin:20261005T100000", "DUE;TZID=Europe/Berlin:20261005T110000",
				"RRULE:FREQ=WEEKLY;BYDAY=TH;BYHOUR=8\r\n",
			},
			spans: []string{
				"10-05 10:00 10-05 11:00 current", "10-08 08:00 10-08 09:00 upcoming",
				"10-15 08:00 10-15 09:00 upcoming", "10-22 08:00 10-22 09:00 upcoming",
			},
		},
		{
			name: `"Every month" takes the later repeat's day`,
			rid:  &thu, edit: rule("FREQ=MONTHLY", nil),
			has: []string{"RRULE:FREQ=MONTHLY;BYMONTHDAY=8\r\n", "DTSTART;TZID=Europe/Berlin:20261005T080000"},
		},
		{
			name: "every 2 weeks in the current repeat's week",
			rid:  &thu, edit: rule("FREQ=WEEKLY;INTERVAL=2", nil),
			has: []string{"RRULE:FREQ=WEEKLY;INTERVAL=2;BYDAY=TH\r\n", "DTSTART;TZID=Europe/Berlin:20261005T080000"},
			spans: []string{
				"10-05 08:00 10-05 09:00 current", "10-08 08:00 10-08 09:00 upcoming", "10-22 08:00 10-22 09:00 upcoming",
			},
		},
		{
			// Review Focus 5.
			name:      "a new rule keeps the series' length over the current override's",
			overrides: [][]string{curLong}, rid: &thu, edit: rule("FREQ=WEEKLY", onThu("09:00", "10:00")),
			has: []string{
				"DTSTART;TZID=Europe/Berlin:20261005T090000", "DUE;TZID=Europe/Berlin:20261005T100000", "RRULE:FREQ=WEEKLY;BYDAY=TH\r\n",
			},
			lacks: []string{"DUE;TZID=Europe/Berlin:20261005T130000"},
		},
		{
			// Shown 08:00 to 12:00 there, as listed.
			name:      "a rule changed at the current repeat keeps the series' length over its override's",
			overrides: [][]string{curLong}, edit: rule("FREQ=WEEKLY", nil),
			has: []string{
				"DTSTART;TZID=Europe/Berlin:20261005T080000", "DUE;TZID=Europe/Berlin:20261005T090000", "RRULE:FREQ=WEEKLY\r\n",
			},
			lacks: []string{"DUE;TZID=Europe/Berlin:20261005T120000"},
		},
		{
			name: `"Does not repeat" leaves the current repeat moved as far`,
			rid:  &thu, edit: rule("", onThu("10:00", "11:00")),
			has:   []string{"DTSTART;TZID=Europe/Berlin:20261005T100000", "DUE;TZID=Europe/Berlin:20261005T110000"},
			check: noRule,
		},
		{
			name:      `"Does not repeat" with O2's dates`,
			overrides: [][]string{berlinOverride("20261008", "08:00", "12:00")}, rid: &thu, edit: rule("", onThu("08:00", "09:00")),
			has:   []string{"DTSTART;TZID=Europe/Berlin:20261005T080000", "DUE;TZID=Europe/Berlin:20261005T090000"},
			lacks: []string{"RECURRENCE-ID"}, check: noRule,
		},
		{
			// Review Focus 5.
			name:      `"Does not repeat" keeps the series' length over the current override's`,
			overrides: [][]string{curLong}, rid: &thu, edit: rule("", onThu("09:00", "10:00")),
			has:   []string{"DTSTART;TZID=Europe/Berlin:20261005T090000", "DUE;TZID=Europe/Berlin:20261005T100000"},
			lacks: []string{"DUE;TZID=Europe/Berlin:20261005T130000"}, check: noRule,
		},
		{
			name: "a new rule at a repeat made a date starts the current repeat on its date",
			rid:  &thu,
			edit: rule("FREQ=WEEKLY", func(t *testing.T, in *domain.TodoInput) {
				t.Helper()
				in.Start, in.StartAllDay = ptr(date(2026, 10, 8, 0, 0)), true
				in.Due, in.DueAllDay = ptr(date(2026, 10, 8, 0, 0)), true
			}),
			has: []string{"DTSTART;VALUE=DATE:20261005", "DUE;VALUE=DATE:20261005", "RRULE:FREQ=WEEKLY;BYDAY=TH\r\n"},
		},
		{
			// The repeat of 30 March, due on the 31st, its start removed:
			// the new rule recurs from the current repeat's due of 31
			// January, where the old one, kept, would lose its shorter
			// months (see TestAllRepeatsFromLaterRefusesMonthEnd).
			name:   "a new rule with the start removed recurs from the current repeat's due",
			master: dayBefore, rid: ptr(berlin(t, "2026-03-30 09:00")),
			edit: rule("FREQ=MONTHLY;INTERVAL=2", func(t *testing.T, in *domain.TodoInput) {
				t.Helper()
				in.Start = nil
			}),
			has: []string{
				"DTSTART;TZID=Europe/Berlin:20260131T090000", "DUE;TZID=Europe/Berlin:20260131T090000", "RRULE:FREQ=MONTHLY;INTERVAL=2\r\n",
			},
			lacks: []string{"20260130"},
		},
		{
			// Due on the 1st without a start: a start the day before, added
			// at the repeat of 1 March, starts the new rule on 31 January,
			// on the day the start entered there gives it.
			name:   "a new rule with a start added starts from it, as far from the due as entered",
			master: []string{"DUE;TZID=Europe/Berlin:20260201T090000", "RRULE:FREQ=MONTHLY"}, rid: ptr(berlin(t, "2026-03-01 09:00")),
			edit: rule("FREQ=MONTHLY;COUNT=12", func(t *testing.T, in *domain.TodoInput) {
				t.Helper()
				in.Start = ptr(berlin(t, "2026-02-28 09:00"))
			}),
			has: []string{
				"DTSTART;TZID=Europe/Berlin:20260131T090000", "DUE;TZID=Europe/Berlin:20260201T090000",
				"RRULE:FREQ=MONTHLY;COUNT=12;BYMONTHDAY=28\r\n",
			},
		},
		{
			// On the 1st and the 15th: the repeat of 15 January moved a day
			// moves the current repeat of 1 January as far, onto a day every
			// month has. The old rule follows nothing, so a current repeat
			// on another of its days than the repeat's is no refusal.
			name:   "a new rule from a rule on two fixed days moves the current repeat as far",
			master: []string{"DTSTART;TZID=Europe/Berlin:20260101T090000", "RRULE:FREQ=MONTHLY;BYMONTHDAY=1,15"},
			rid:    ptr(berlin(t, "2026-01-15 09:00")),
			edit: rule("FREQ=MONTHLY", func(t *testing.T, in *domain.TodoInput) {
				t.Helper()
				in.Start = ptr(berlin(t, "2026-01-16 09:00"))
			}),
			has: []string{"DTSTART;TZID=Europe/Berlin:20260102T090000", "RRULE:FREQ=MONTHLY;BYMONTHDAY=16\r\n"},
		},
		{
			// The repeat of 15 January moved a day back: the current repeat
			// of 1 January moves a day back too, over the start of its
			// month, onto 31 December, a day that month has; the new rule
			// keeps the 14th that was entered.
			name:   "a new rule from a rule on two fixed days moves the current repeat back over the start of its month",
			master: []string{"DTSTART;TZID=Europe/Berlin:20260101T090000", "RRULE:FREQ=MONTHLY;BYMONTHDAY=1,15"},
			rid:    ptr(berlin(t, "2026-01-15 09:00")),
			edit: rule("FREQ=MONTHLY", func(t *testing.T, in *domain.TodoInput) {
				t.Helper()
				in.Start = ptr(berlin(t, "2026-01-14 09:00"))
			}),
			has: []string{"DTSTART;TZID=Europe/Berlin:20251231T090000", "RRULE:FREQ=MONTHLY;BYMONTHDAY=14\r\n"},
		},
		{
			name:   `"Does not repeat" from a rule on two fixed days moves the current repeat back over the start of its month`,
			master: []string{"DTSTART;TZID=Europe/Berlin:20260101T090000", "RRULE:FREQ=MONTHLY;BYMONTHDAY=1,15"},
			rid:    ptr(berlin(t, "2026-01-15 09:00")),
			edit: rule("", func(t *testing.T, in *domain.TodoInput) {
				t.Helper()
				in.Start = ptr(berlin(t, "2026-01-14 09:00"))
			}),
			has: []string{"DTSTART;TZID=Europe/Berlin:20251231T090000"}, check: noRule,
		},
		{
			// The repeat of 1 February moved to the 28th, 27 days on: the
			// current repeat of 15 January moves as far, over the end of its
			// month, onto 11 February.
			name:   "a new rule from a rule on two fixed days moves the current repeat on over the end of its month",
			master: []string{"DTSTART;TZID=Europe/Berlin:20260115T090000", "RRULE:FREQ=MONTHLY;BYMONTHDAY=1,15"},
			rid:    ptr(berlin(t, "2026-02-01 09:00")),
			edit: rule("FREQ=MONTHLY", func(t *testing.T, in *domain.TodoInput) {
				t.Helper()
				in.Start = ptr(berlin(t, "2026-02-28 09:00"))
			}),
			has: []string{"DTSTART;TZID=Europe/Berlin:20260211T090000", "RRULE:FREQ=MONTHLY;BYMONTHDAY=28\r\n"},
		},
		{
			// On the first Monday: the repeat of Monday 6 April moved to
			// Friday the 3rd moves the current repeat of Monday 2 February
			// three days back, onto Friday 30 January.
			name:   "a new rule from a rule on the first Monday moves the current repeat back over the start of its month",
			master: []string{"DTSTART;TZID=Europe/Berlin:20260202T090000", "RRULE:FREQ=MONTHLY;BYDAY=1MO"},
			rid:    ptr(berlin(t, "2026-04-06 09:00")),
			edit: rule("FREQ=MONTHLY", func(t *testing.T, in *domain.TodoInput) {
				t.Helper()
				in.Start = ptr(berlin(t, "2026-04-03 09:00"))
			}),
			has: []string{"DTSTART;TZID=Europe/Berlin:20260130T090000", "RRULE:FREQ=MONTHLY;BYMONTHDAY=3\r\n"},
		},
		{
			// Due on Mondays and Thursdays without a start: a start an hour
			// before the due of Thursday 22 October starts the series over an
			// hour before its current repeat's due, in that repeat's week,
			// two weeks before the 22nd.
			name:   "every 2 weeks from a start added in the week of the series' due there",
			master: berlinDue, rid: ptr(date(2026, 10, 22, 7, 0)),
			edit: rule("FREQ=WEEKLY;INTERVAL=2", func(t *testing.T, in *domain.TodoInput) {
				t.Helper()
				in.Start = ptr(berlin(t, "2026-10-22 08:00"))
			}),
			has: []string{
				"DTSTART;TZID=Europe/Berlin:20261005T080000", "DUE;TZID=Europe/Berlin:20261005T090000",
				"RRULE:FREQ=WEEKLY;INTERVAL=2;BYDAY=TH\r\n",
			},
			spans: []string{
				"10-05 08:00 10-05 09:00 current", "10-08 08:00 10-08 09:00 upcoming", "10-22 08:00 10-22 09:00 upcoming",
			},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if c.master == nil {
				c.master = berlinMonThu
			}
			if c.spans != nil {
				c.from, c.to = from, to
			}
			c.run(t)
		})
	}
	for _, tc := range []struct {
		name   string
		master []string // berlinMonThu where nil
		rid    time.Time
		edit   func(t *testing.T, in *domain.TodoInput)
		want   error
	}{
		{
			// Review Focus 2.
			name: "every 2 weeks a week after the current repeat is refused", rid: mon12,
			edit: rule("FREQ=WEEKLY;INTERVAL=2", nil), want: errRuleOffPhase,
		},
		{
			name:   "a new rule over a month end is refused",
			master: []string{"DTSTART;TZID=Europe/Berlin:20260131T090000", "RRULE:FREQ=MONTHLY"},
			rid:    berlin(t, "2026-03-31 09:00"),
			edit: rule("FREQ=MONTHLY;INTERVAL=2", func(t *testing.T, in *domain.TodoInput) {
				t.Helper()
				in.Start = ptr(berlin(t, "2026-04-30 09:00"))
			}),
			want: errRepeatOffMonth,
		},
		{
			name:   `"Does not repeat" over a month end is refused`,
			master: []string{"DTSTART;TZID=Europe/Berlin:20260131T090000", "RRULE:FREQ=MONTHLY"},
			rid:    berlin(t, "2026-03-31 09:00"),
			edit: rule("", func(t *testing.T, in *domain.TodoInput) {
				t.Helper()
				in.Start = ptr(berlin(t, "2026-04-30 09:00"))
			}),
			want: errRepeatOffMonth,
		},
		{
			// Due on Mondays and Thursdays without a start: a start added on
			// Tuesday 20 October at the repeat due on Thursday the 22nd starts
			// the series over two days before its current repeat's due, on
			// Saturday 3 October, three weeks before the 20th, so every 2
			// weeks on Tuesdays would leave the 20th out.
			name:   "every 2 weeks from a start added in another week than the series' due there is refused",
			master: berlinDue, rid: date(2026, 10, 22, 7, 0),
			edit: rule("FREQ=WEEKLY;INTERVAL=2", func(t *testing.T, in *domain.TodoInput) {
				t.Helper()
				in.Start = ptr(berlin(t, "2026-10-20 09:00"))
			}),
			want: errRuleOffPhase,
		},
		{
			// On the 31st by its days: the current repeat of 31 January,
			// moved as far as the repeat of 31 March to 30 April, would go to
			// 30 February, which runs over into March.
			name:   "a new rule over a month end from a rule on fixed days is refused",
			master: []string{"DTSTART;TZID=Europe/Berlin:20260131T090000", "RRULE:FREQ=MONTHLY;BYMONTHDAY=31"},
			rid:    berlin(t, "2026-03-31 09:00"),
			edit: rule("FREQ=MONTHLY", func(t *testing.T, in *domain.TodoInput) {
				t.Helper()
				in.Start = ptr(berlin(t, "2026-04-30 09:00"))
			}),
			want: errRepeatOffMonth,
		},
		{
			name:   `"Does not repeat" over a month end from a rule on fixed days is refused`,
			master: []string{"DTSTART;TZID=Europe/Berlin:20260131T090000", "RRULE:FREQ=MONTHLY;BYMONTHDAY=31"},
			rid:    berlin(t, "2026-03-31 09:00"),
			edit: rule("", func(t *testing.T, in *domain.TodoInput) {
				t.Helper()
				in.Start = ptr(berlin(t, "2026-04-30 09:00"))
			}),
			want: errRepeatOffMonth,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			master := tc.master
			if master == nil {
				master = berlinMonThu
			}
			e := newEnv(t, caldavtest.Options{})
			id := seedBerlin(t, e, master)
			seeded := storedObject(t, e, id)
			e.mock.ResetCounts()
			_, _, err := allRepeatsAt(t, e, id, tc.rid, func(in *domain.TodoInput) { tc.edit(t, in) })
			mustErr(t, err, tc.want)
			mustErr(t, err, domain.ErrSeriesMoveUnsupported)
			mustWriteNothing(t, e, id, seeded)
		})
	}
}

// TestMovedCurrent checks the dates a rule changed or removed at a repeat of
// a task series gives its current repeat (FR-16, FR-17): at the current
// repeat those entered, at the series' length for a new rule unless a new
// one is entered, and as they are without a rule; at a later repeat the
// current repeat's own, where it is shown, moved by the distance the later
// repeat moves, also into a zone named for the series, with the length
// entered where it differs from the later repeat's, else the series' own,
// never that of the current repeat's override; a value type and the rows
// as the save gives them to the series. It refuses, as ruleChangeRefusal
// does, a new rule whose INTERVAL counts from another period, and a save
// that would leave the series without a date of its own.
func TestMovedCurrent(t *testing.T) {
	t.Parallel()
	monThu := []string{"DTSTART:20261005T060000Z", "DUE:20261005T070000Z", "RRULE:FREQ=WEEKLY;BYDAY=MO,TH"}
	curLong := []string{"RECURRENCE-ID:20261005T060000Z", "DTSTART:20261005T060000Z", "DUE:20261005T100000Z"}
	thu := date(2026, 10, 8, 6, 0)
	dates := func(start, due *time.Time) domain.TodoInput { return domain.TodoInput{Start: start, Due: due} }
	at := func(d, h, mi int) *time.Time { return ptr(date(2026, 10, d, h, mi)) }
	for _, tc := range []struct {
		name       string
		series     [][]string // monThu alone where nil
		at         time.Time  // the current repeat where zero
		in         domain.TodoInput
		newRule    string
		start, due *time.Time
		allDay     bool
		err        error
	}{
		{
			name: "at the current repeat, its dates", in: dates(at(5, 6, 0), at(5, 7, 0)), newRule: "FREQ=WEEKLY",
			start: at(5, 6, 0), due: at(5, 7, 0),
		},
		{
			name: "at the current repeat, the series' length over its override's", series: [][]string{monThu, curLong},
			in: dates(at(5, 6, 0), at(5, 10, 0)), newRule: "FREQ=WEEKLY", start: at(5, 6, 0), due: at(5, 7, 0),
		},
		{
			name: "at the current repeat without a rule, its dates as shown", series: [][]string{monThu, curLong},
			in: dates(at(5, 6, 0), at(5, 10, 0)), start: at(5, 6, 0), due: at(5, 10, 0),
		},
		{
			name: "at a later repeat moved a day", at: thu, in: dates(at(9, 6, 0), at(9, 7, 0)), newRule: "FREQ=WEEKLY",
			start: at(6, 6, 0), due: at(6, 7, 0),
		},
		{
			name: "at a later repeat kept, the series' length over the current override's", series: [][]string{monThu, curLong},
			at: thu, in: dates(at(8, 6, 0), at(8, 7, 0)), newRule: "FREQ=WEEKLY", start: at(5, 6, 0), due: at(5, 7, 0),
		},
		{
			name: "at a later repeat given a new length", at: thu, in: dates(at(8, 6, 0), at(8, 8, 0)), newRule: "FREQ=WEEKLY",
			start: at(5, 6, 0), due: at(5, 8, 0),
		},
		{
			name:   "a current repeat another app moved stays where it is shown",
			series: [][]string{monThu, {"RECURRENCE-ID:20261005T060000Z", "DTSTART:20261005T090000Z", "DUE:20261005T120000Z"}},
			at:     thu, in: dates(at(8, 6, 0), at(8, 7, 0)), newRule: "FREQ=WEEKLY", start: at(5, 9, 0), due: at(5, 10, 0),
		},
		{
			name: "every 2 weeks a week after the current repeat", at: date(2026, 10, 12, 6, 0),
			in: dates(at(12, 6, 0), at(12, 7, 0)), newRule: "FREQ=WEEKLY;INTERVAL=2", err: errRuleOffPhase,
		},
		{
			// Its start on Tuesday 20 October, two days before the due of
			// Thursday the 22nd: the series would start on Saturday 3
			// October, three weeks before.
			name: "every 2 weeks from a start added in another week than the due", series: [][]string{{"DUE:20261005T070000Z", "RRULE:FREQ=WEEKLY;BYDAY=MO,TH"}},
			at: date(2026, 10, 22, 7, 0), in: dates(at(20, 7, 0), at(22, 7, 0)), newRule: "FREQ=WEEKLY;INTERVAL=2", err: errRuleOffPhase,
		},
		{
			name: "a series without a start", series: [][]string{{"DUE:20261005T070000Z", "RRULE:FREQ=WEEKLY;BYDAY=MO,TH"}},
			at: date(2026, 10, 8, 7, 0), in: dates(nil, at(9, 7, 0)), newRule: "FREQ=WEEKLY", due: at(6, 7, 0),
		},
		{
			name: "a later repeat made a date", at: thu,
			in:      domain.TodoInput{Start: at(8, 0, 0), StartAllDay: true, Due: at(8, 0, 0), DueAllDay: true},
			newRule: "FREQ=WEEKLY", start: at(5, 0, 0), due: at(5, 0, 0), allDay: true,
		},
		{
			name: "the due removed at a later repeat moved an hour", at: thu, in: dates(at(8, 7, 0), nil), start: at(5, 7, 0),
		},
		{
			// Another app shows the current repeat on a date: it moves from
			// its time in the series, which keeps its value type.
			name: "a current repeat shown on a date",
			series: [][]string{monThu, {
				"RECURRENCE-ID:20261005T060000Z", "DTSTART;VALUE=DATE:20261005", "DUE;VALUE=DATE:20261005",
			}},
			at: thu, in: dates(at(8, 7, 0), at(8, 8, 0)), newRule: "FREQ=WEEKLY", start: at(5, 7, 0), due: at(5, 8, 0),
		},
		{
			// 06:00 on Thursday in Tokyo, the clock of the series kept: the
			// current repeat at 06:00 on Monday in Tokyo.
			name: "a zone named for the series", at: thu,
			in: domain.TodoInput{
				Start: ptr(inZone(t, "Asia/Tokyo", "2026-10-08 06:00")), Due: ptr(inZone(t, "Asia/Tokyo", "2026-10-08 07:00")),
				Timezone: ptr("Asia/Tokyo"), DueTimezone: ptr("Asia/Tokyo"),
			},
			newRule: "FREQ=WEEKLY", start: at(4, 21, 0), due: at(4, 22, 0),
		},
		{name: "no date left", at: thu, newRule: "FREQ=WEEKLY", err: errRuleNeedsDate},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			comps := tc.series
			if comps == nil {
				comps = [][]string{monThu}
			}
			s, _ := testSeries(t, comps...)
			cur, _, err := s.current()
			mustNoErr(t, err)
			occ := cur
			if !tc.at.IsZero() {
				var found bool
				occ, found, err = s.repeatAt(tc.at)
				mustNoErr(t, err)
				if !found {
					t.Fatalf("no repeat at %v", tc.at)
				}
			}
			got, err := s.movedCurrent(cur, occ, tc.in, tc.newRule)
			if tc.err != nil {
				mustErr(t, err, tc.err)
				return
			}
			mustNoErr(t, err)
			if !sameTime(got.Start, tc.start) || !sameTime(got.Due, tc.due) ||
				tc.start != nil && got.StartAllDay != tc.allDay || tc.due != nil && got.DueAllDay != tc.allDay {
				t.Errorf("movedCurrent = start %v (all-day %v), due %v (all-day %v); want %v, %v (all-day %v)",
					got.Start, got.StartAllDay, got.Due, got.DueAllDay, tc.start, tc.due, tc.allDay)
			}
		})
	}
}

// TestMonthEndRefusal checks the month-end part of repeatMoveRefusal and
// ruleChangeRefusal (FR-17): a monthly or yearly rule without fixed days
// refuses a change of months or days from a repeat shown on another day of
// the month than the current repeat's, and one that puts the current
// repeat, or a repeat of the periods checked after it, on a day its month
// lacks.
func TestMonthEndRefusal(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                 string
		rule                 string
		current, shown       time.Time
		months, days, checks int
		want                 error
	}{
		{name: "to the 31st, all periods", rule: "FREQ=MONTHLY", current: date(2026, 1, 15, 9, 0), shown: date(2026, 3, 15, 9, 0), days: 16, checks: eventsChecked, want: errRepeatOffMonth},
		{name: "to the 31st, the current repeat alone", rule: "FREQ=MONTHLY", current: date(2026, 1, 15, 9, 0), shown: date(2026, 3, 15, 9, 0), days: 16, checks: 1},
		{name: "the current repeat onto 30 February", rule: "FREQ=MONTHLY", current: date(2026, 1, 31, 9, 0), shown: date(2026, 3, 31, 9, 0), months: 1, days: -1, checks: 1, want: errRepeatOffMonth},
		{name: "from another day", rule: "FREQ=YEARLY", current: date(2026, 1, 31, 9, 0), shown: date(2027, 2, 1, 9, 0), days: 1, checks: 1, want: errRepeatOffDay},
		{name: "a weekly rule", rule: "FREQ=WEEKLY", current: date(2026, 1, 31, 9, 0), shown: date(2026, 2, 7, 9, 0), days: 30, checks: 1},
		{name: "fixed days", rule: "FREQ=MONTHLY;BYMONTHDAY=1,15", current: date(2026, 1, 1, 9, 0), shown: date(2026, 1, 15, 9, 0), days: 1, checks: 1},
		{name: "no change of date", rule: "FREQ=MONTHLY", current: date(2026, 1, 31, 9, 0), shown: date(2026, 4, 1, 9, 0), checks: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := monthEndRefusal(tc.rule, tc.current, tc.shown, tc.months, tc.days, tc.checks)
			if tc.want == nil {
				mustNoErr(t, err)
				return
			}
			mustErr(t, err, tc.want)
		})
	}
}

// TestCarriedOver checks when the current repeat of a task series, moved by
// the months and days of a monthly or yearly rule's move, runs out of the
// month the months reach, which ruleChangeRefusal refuses whatever days the
// old rule is on (FR-17): only where that month, forward or back, also in
// another year, lacks both its day of the month and the day its days count
// to, as 31 January moved a month on and a day back. Where the month has its
// day, the days count from there as a plain offset, also over a month end.
func TestCarriedOver(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		current      time.Time
		months, days int
		want         bool
	}{
		{name: "onto 30 February", current: date(2026, 1, 31, 9, 0), months: 1, days: -1, want: true},
		{name: "onto 31 February", current: date(2026, 1, 31, 9, 0), months: 1, want: true},
		{name: "onto 31 April, a month back", current: date(2026, 5, 31, 9, 0), months: -1, want: true},
		{name: "onto 0 February, back before the 1st", current: date(2026, 1, 30, 9, 0), months: 1, days: -30, want: true},
		{name: "a month on from the 31st onto the 28th", current: date(2026, 1, 31, 9, 0), months: 1, days: -3},
		{name: "a month on from the 31st onto the 20th", current: date(2026, 1, 31, 9, 0), months: 1, days: -11},
		{name: "onto the 31st of its month", current: date(2026, 1, 30, 9, 0), days: 1},
		{name: "past the end of its month", current: date(2026, 1, 15, 9, 0), days: 27},
		{name: "back before the 1st", current: date(2026, 1, 1, 9, 0), days: -1},
		{name: "a month on, then past the end of that month", current: date(2026, 1, 28, 9, 0), months: 1, days: 3},
		{name: "into another year by days", current: date(2026, 12, 15, 9, 0), days: 20},
		{name: "into another year onto 31 February", current: date(2026, 12, 31, 9, 0), months: 2, want: true},
		{name: "onto 29 February of a common year", current: date(2028, 2, 29, 9, 0), months: 12, want: true},
		{name: "onto 29 February of a leap year", current: date(2028, 2, 29, 9, 0), months: 48},
		{name: "within its month a year later", current: date(2026, 3, 31, 9, 0), months: 12, days: -11},
		{name: "no move", current: date(2026, 1, 31, 9, 0)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := carriedOver(tc.current, tc.months, tc.days); got != tc.want {
				t.Errorf("carriedOver = %v; want %v", got, tc.want)
			}
		})
	}
}

// TestMeasuredMove checks what a save at an occurrence of a task series is
// measured between, as moveMeasured and movedCurrent measure it (FR-17,
// FR-18): the occurrence's date on the row measured, in the series' zone,
// and the date entered, in the zone the series goes to, or, moved between
// dates and times, in the zone a time takes; and the shift between them.
func TestMeasuredMove(t *testing.T) {
	t.Parallel()
	s, _ := testSeries(t, []string{"DTSTART:20261005T060000Z", "DUE:20261005T070000Z", "RRULE:FREQ=WEEKLY;BYDAY=MO,TH"})
	occ, found, err := s.repeatAt(date(2026, 10, 8, 6, 0))
	mustNoErr(t, err)
	if !found {
		t.Fatal("no repeat on Thursday")
	}
	mon := s.event(date(2026, 10, 5, 6, 0))
	for _, tc := range []struct {
		name   string
		in     domain.TodoInput
		dest   time.Time // its wall clock, read as UTC
		zone   string
		retype bool
		moved  time.Time // mon moved; mon where zero, for no shift
	}{
		{name: "a day later", in: domain.TodoInput{Start: ptr(date(2026, 10, 9, 6, 0))}, dest: date(2026, 10, 9, 6, 0), zone: "UTC", moved: date(2026, 10, 6, 6, 0)},
		{name: "kept", in: domain.TodoInput{Start: ptr(date(2026, 10, 8, 6, 0))}, dest: date(2026, 10, 8, 6, 0), zone: "UTC"},
		{
			name: "made a date", in: domain.TodoInput{Start: ptr(date(2026, 10, 9, 0, 0)), StartAllDay: true},
			dest: date(2026, 10, 9, 0, 0), zone: "UTC", retype: true, moved: date(2026, 10, 6, 6, 0),
		},
		{
			name: "in another zone", in: domain.TodoInput{Start: ptr(inZone(t, "Asia/Tokyo", "2026-10-08 07:00")), Timezone: ptr("Asia/Tokyo")},
			dest: date(2026, 10, 8, 7, 0), zone: "Asia/Tokyo", moved: inZone(t, "Asia/Tokyo", "2026-10-05 07:00"),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			shown, dest, retype, shift := s.measuredMove(occ, tc.in)
			if !shown.t.Equal(thursday) || retype != tc.retype {
				t.Errorf("shown %v, retype %v; want %v, %v", shown.t, retype, thursday, tc.retype)
			}
			if w := dest.wallIn(dest.loc()); !w.Equal(tc.dest) || !dest.allDay && dest.t.Location().String() != tc.zone {
				t.Errorf("dest = %v in %v; want %v in %s", w, dest.t.Location(), tc.dest, tc.zone)
			}
			switch {
			case tc.moved.IsZero() && shift != nil:
				t.Errorf("shift moves %v to %v; want none", mon.t, shift(mon).t)
			case !tc.moved.IsZero() && (shift == nil || !shift(mon).t.Equal(tc.moved)):
				t.Errorf("shift = %v; want %v moved to %v", shift != nil, mon.t, tc.moved)
			}
		})
	}
}

// TestEntryAnchor checks the date a rule set at a later repeat is read at
// (FR-17): the start entered, else the due, on the wall clock of the zone
// the series goes to, a date by its date.
func TestEntryAnchor(t *testing.T) {
	t.Parallel()
	tokyo, err := time.LoadLocation("Asia/Tokyo")
	mustNoErr(t, err)
	start, due := date(2026, 10, 8, 22, 0), date(2026, 10, 9, 0, 0)
	got := entryAnchor(domain.TodoInput{Start: &start, Due: &due, DueAllDay: true}, tokyo)
	if w := got.wallIn(got.loc()); got.allDay || !w.Equal(date(2026, 10, 9, 7, 0)) {
		t.Errorf("entryAnchor of a start = %v, all-day %v; want 07:00 on 9 October in Tokyo", w, got.allDay)
	}
	got = entryAnchor(domain.TodoInput{Due: &due, DueAllDay: true}, tokyo)
	if w := got.wallIn(got.loc()); !got.allDay || !w.Equal(due) {
		t.Errorf("entryAnchor of a due = %v, all-day %v; want 9 October, a date", w, got.allDay)
	}
}

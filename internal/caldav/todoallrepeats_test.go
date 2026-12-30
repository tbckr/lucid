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
//
//nolint:unused // shared with the tests of a series without DTSTART that build on these helpers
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

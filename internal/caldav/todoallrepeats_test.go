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
	curOwn := []string{
		"RECURRENCE-ID;TZID=Europe/Berlin:20261005T080000", "SUMMARY:Cur own", "DESCRIPTION:Cur notes",
		"BEGIN:VALARM", "ACTION:DISPLAY", "DESCRIPTION:Cur alarm", "TRIGGER:-PT15M", "END:VALARM",
	}
	thuOwn := []string{
		"RECURRENCE-ID;TZID=Europe/Berlin:20261008T080000",
		"DTSTART;TZID=Europe/Berlin:20261008T080000", "DUE;TZID=Europe/Berlin:20261008T120000",
		"SUMMARY:Thu own", "DESCRIPTION:Thu notes",
		"BEGIN:VALARM", "ACTION:DISPLAY", "DESCRIPTION:Thu alarm", "TRIGGER:-PT15M", "END:VALARM",
	}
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

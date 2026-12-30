package caldav

import (
	"cmp"
	"errors"
	"net/http"
	"path"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-ical"

	"github.com/tbckr/lucid/internal/caldav/caldavtest"
	"github.com/tbckr/lucid/internal/domain"
)

// repeatsOf returns the recurrence IDs of the repeats of the series id that
// ListTodoOccurrences reports from February to May 2025, by state: those a
// client picks one from (FR-17).
func repeatsOf(t *testing.T, e *env, id string) map[string][]time.Time {
	t.Helper()
	occs, err := e.svc.ListTodoOccurrences(t.Context(), e.cals["tasks"], date(2025, 2, 1, 0, 0), date(2025, 6, 1, 0, 0))
	mustNoErr(t, err)
	out := map[string][]time.Time{}
	for i := range occs {
		if o := &occs[i]; o.TodoID == id {
			out[o.State] = append(out[o.State], o.RecurrenceID)
		}
	}
	return out
}

// currentRepeat returns the recurrence ID of the current repeat of the
// series id, as ListTodoOccurrences reports it.
func currentRepeat(t *testing.T, e *env, id string) time.Time {
	t.Helper()
	cur := repeatsOf(t, e, id)[domain.OccurrenceCurrent]
	if len(cur) != 1 {
		t.Fatalf("current repeats = %v; want one", cur)
	}
	return cur[0]
}

// mustWriteNothing asserts that a change made after the mock's counts were
// reset wrote nothing: no PUT or DELETE, and the series id is still seeded,
// alone in the calendar.
func mustWriteNothing(t *testing.T, e *env, id, seeded string) {
	t.Helper()
	if n := e.mock.Count(http.MethodPut) + e.mock.Count(http.MethodDelete); n != 0 {
		t.Errorf("%d writes; want none", n)
	}
	if stored := storedObject(t, e, id); stored != seeded {
		t.Errorf("stored resource:\n%s\nwant it unchanged:\n%s", stored, seeded)
	}
	if paths := e.mock.ObjectPaths(e.paths["tasks"]); len(paths) != 1 {
		t.Errorf("objects = %v; want the series only", paths)
	}
}

// storedDetached returns the stored data of the detached copy in got.
func storedDetached(t *testing.T, e *env, got *domain.Todo) string {
	t.Helper()
	if got.DetachedCopy == nil {
		t.Fatalf("no detached copy in %+v", got)
	}
	return storedObject(t, e, got.DetachedCopy.ID)
}

// detachCurrent detaches the current repeat of the series id with the input
// in(f) as a client sends it for the todo f as listed, and returns the
// answer and its snapshot.
func detachCurrent(t *testing.T, e *env, id string, in func(f *domain.Todo) domain.TodoInput) (domain.Todo, *domain.Snapshot) {
	t.Helper()
	f := listedTodo(t, e, id)
	got, snap, err := e.svc.DetachTodoOccurrence(t.Context(), id, f.ETag, currentRepeat(t, e, id), in(&f))
	mustNoErr(t, err)
	return got, snap
}

// staleRepeats are repeats a view not reloaded since may still show that are
// no open repeats of their series any more: done, rolled past, excluded,
// cancelled, or never one of it, of a series that is still open or of one
// that is not (FR-17).
var staleRepeats = []struct {
	name      string
	master    []string
	overrides [][]string
	rid       time.Time
}{
	{
		name:      "a repeat another app completed",
		master:    []string{"DTSTART:20250310T090000Z", "RRULE:FREQ=WEEKLY"},
		overrides: [][]string{{"RECURRENCE-ID:20250310T090000Z", "STATUS:COMPLETED"}},
		rid:       date(2025, 3, 10, 9, 0),
	},
	{
		name:      "a later repeat another app completed",
		master:    []string{"DTSTART:20250310T090000Z", "RRULE:FREQ=WEEKLY"},
		overrides: [][]string{{"RECURRENCE-ID:20250317T090000Z", "STATUS:COMPLETED"}},
		rid:       date(2025, 3, 17, 9, 0),
	},
	{
		name:   "a repeat the series rolled past",
		master: []string{"DTSTART:20250317T090000Z", "RRULE:FREQ=WEEKLY"},
		rid:    date(2025, 3, 10, 9, 0),
	},
	{
		name:   "no repeat of the series",
		master: []string{"DTSTART:20250310T090000Z", "RRULE:FREQ=WEEKLY"},
		rid:    date(2025, 3, 11, 9, 0),
	},
	{
		name:   "an excluded repeat",
		master: []string{"DTSTART:20250310T090000Z", "RRULE:FREQ=WEEKLY", "EXDATE:20250317T090000Z"},
		rid:    date(2025, 3, 17, 9, 0),
	},
	{
		name:      "a cancelled repeat",
		master:    []string{"DTSTART:20250310T090000Z", "RRULE:FREQ=WEEKLY"},
		overrides: [][]string{{"RECURRENCE-ID:20250317T090000Z", "STATUS:CANCELLED"}},
		rid:       date(2025, 3, 17, 9, 0),
	},
	{
		name:   "a completed series",
		master: []string{"DTSTART:20250310T090000Z", "RRULE:FREQ=WEEKLY", "STATUS:COMPLETED", "COMPLETED:20250305T100000Z"},
		rid:    date(2025, 3, 10, 9, 0),
	},
	{
		name:   "a task without a rule",
		master: []string{"DTSTART:20250310T090000Z"},
		rid:    date(2025, 3, 10, 9, 0),
	},
}

// TestOpenRepeat checks where openRepeat places a repeat a client names in
// its series, as the routes of one repeat and "All repeats" at a repeat read
// it (FR-17): the current one with the open one after it, the current one
// that is the last, or a later open one, on the rule or off it. A repeat
// that is done, excluded, before the current one or none of the series, and
// any repeat of a series that is completed, is stale; a rule Lucid cannot
// walk is errRuleUnsupported.
func TestOpenRepeat(t *testing.T) {
	t.Parallel()
	// Mondays and Thursdays from Monday 5 October 2026, four times: Thursday
	// the 8th is done, Thursday the 15th excluded, and another app moved a
	// repeat off the rule onto Tuesday the 13th.
	master := []string{"DTSTART:20261005T060000Z", "RRULE:FREQ=WEEKLY;BYDAY=MO,TH;COUNT=4", "EXDATE:20261015T060000Z"}
	overrides := [][]string{
		{"RECURRENCE-ID:20261008T060000Z", "STATUS:COMPLETED"},
		{"RECURRENCE-ID:20261013T060000Z", "DTSTART:20261013T060000Z"},
	}
	at := func(d int) time.Time { return date(2026, time.October, d, 6, 0) }
	for _, tc := range []struct {
		name   string
		master []string
		rid    time.Time
		place  repeatPlace
		next   *time.Time
		err    error
	}{
		{name: "the current repeat", master: master, rid: at(5), place: repeatCurrent, next: ptr(at(12))},
		{name: "a later repeat", master: master, rid: at(12), place: repeatLater},
		{name: "a later repeat off the rule", master: master, rid: at(13), place: repeatLater},
		{name: "a done repeat", master: master, rid: at(8), err: errStaleRepeat},
		{name: "an excluded repeat", master: master, rid: at(15), err: errStaleRepeat},
		{name: "a repeat before the current one", master: master, rid: date(2026, time.September, 28, 6, 0), err: errStaleRepeat},
		{name: "no repeat of the series", master: master, rid: date(2026, time.October, 7, 6, 0), err: errStaleRepeat},
		{name: "a completed series", master: append(slices.Clone(master), "STATUS:COMPLETED"), rid: at(5), err: errStaleRepeat},
		{name: "the last repeat", master: []string{"DTSTART:20261005T060000Z", "RRULE:FREQ=WEEKLY;COUNT=1"}, rid: at(5), place: repeatLast},
		// Thursday the 8th alone, done.
		{name: "a series whose every repeat is done", master: []string{"DTSTART:20261008T060000Z", "RRULE:FREQ=WEEKLY;COUNT=1"}, rid: at(8), err: errStaleRepeat},
		{name: "a task without a rule", master: []string{"DTSTART:20261005T060000Z"}, rid: at(5), err: errStaleRepeat},
		{
			name: "a rule Lucid cannot walk", master: []string{"DTSTART:20261005T060000Z", "RRULE:FREQ=WEEKLY", "RDATE:20261007T060000Z"},
			rid: at(12), err: errRuleUnsupported,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, cal := testSeries(t, append([][]string{tc.master}, overrides...)...)
			c := mainComponent(cal, ical.CompToDo)
			occ, place, next, err := openRepeat(s, todoFromObject(calObject{cal: cal}, objRef{}, c), tc.rid)
			if !errors.Is(err, tc.err) {
				t.Fatalf("openRepeat = %v; want %v", err, tc.err)
			}
			if tc.err != nil {
				return
			}
			var gotNext *time.Time
			if next != nil {
				gotNext = &next.rid
			}
			if !occ.rid.Equal(tc.rid) || place != tc.place || !sameTime(gotNext, tc.next) {
				t.Errorf("openRepeat = %v, place %d, next %v; want %v, %d, %v", occ.rid, place, gotNext, tc.rid, tc.place, tc.next)
			}
		})
	}
}

// The routes of one repeat read the todo as UpdateTodo does, and refuse
// alike, before anything is written: a missing ETag, a calendar Lucid may
// not write, a todo that is gone, and a resource of an event (FR-17).
func TestLoadTodoRepeatRefuses(t *testing.T) {
	t.Parallel()
	weekly := []string{"DTSTART:20250310T090000Z", "RRULE:FREQ=WEEKLY"}
	rid := date(2025, 3, 10, 9, 0)
	for _, tc := range []struct {
		name string
		// id seeds what the request names and returns its ID and ETag.
		id   func(t *testing.T, e *env) (id, etag string)
		want error
	}{
		{"no etag", func(t *testing.T, e *env) (string, string) {
			t.Helper()
			return seedSeries(t, e, weekly), ""
		}, domain.ErrInvalidInput},
		{"a read-only calendar", func(t *testing.T, e *env) (string, string) {
			t.Helper()
			return e.put(t, "holidays", "r.ics", "BEGIN:VTODO", "UID:r", "DTSTAMP:20240101T000000Z", "SUMMARY:Series",
				"DTSTART:20250310T090000Z", "RRULE:FREQ=WEEKLY", "END:VTODO"), `"x"`
		}, domain.ErrReadOnly},
		{"a todo that is gone", func(t *testing.T, e *env) (string, string) {
			t.Helper()
			id := seedSeries(t, e, weekly)
			f := listedTodo(t, e, id)
			mustNoErr(t, e.svc.DeleteTodo(t.Context(), id, f.ETag))
			return id, f.ETag
		}, domain.ErrNotFound},
		{"an event", func(t *testing.T, e *env) (string, string) {
			t.Helper()
			id := e.put(t, "work", "ev.ics", "BEGIN:VEVENT", "UID:ev", "DTSTAMP:20240101T000000Z", "SUMMARY:Event",
				"DTSTART:20250310T090000Z", "DTEND:20250310T100000Z", "RRULE:FREQ=WEEKLY", "END:VEVENT")
			// Its ETag as the server tells it, so that only its kind refuses.
			objPath, _, err := e.p.ids.decodeObjectID(e.mock.HomePath(), id)
			mustNoErr(t, err)
			etag, err := e.svc.(*service).objectETag(t.Context(), objPath)
			mustNoErr(t, err)
			return id, etag
		}, domain.ErrNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, caldavtest.Options{})
			id, etag := tc.id(t, e)
			e.mock.ResetCounts()
			_, _, err := e.svc.DetachTodoOccurrence(t.Context(), id, etag, rid, domain.TodoInput{Title: "x", RRuleOmitted: true})
			mustErr(t, err, tc.want)
			_, _, err = e.svc.SkipTodoOccurrence(t.Context(), id, etag, rid)
			mustErr(t, err, tc.want)
			if n := e.mock.Count(http.MethodPut) + e.mock.Count(http.MethodDelete); n != 0 {
				t.Errorf("%d writes; want none", n)
			}
		})
	}
}

// Detaching the current repeat of a task series makes it a task of its own,
// changed as the client asks, while the series rolls on to its next repeat
// unchanged (FR-17; Review Focus 1 and 5).
func TestDetachTodoOccurrence(t *testing.T) {
	t.Parallel()

	// Review Focus 1: the copy is the repeat at its new time, under its new
	// title, open, with its alarm, its checklist as checked and its origin;
	// the series goes on at its own time on its next day, under its own
	// title, with its checklist unchecked.
	t.Run("the copy takes the change, the series keeps its time and title", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, caldavtest.Options{})
		id := seedSeries(t, e, []string{
			"DTSTART;TZID=Europe/Berlin:20250310T090000", "DUE;TZID=Europe/Berlin:20250310T100000",
			"RRULE:FREQ=WEEKLY;BYDAY=MO,TH", "PRIORITY:3", `DESCRIPTION:Notes\n\n- [x] a`, "PERCENT-COMPLETE:40", "X-FOO:bar",
			"BEGIN:VALARM", "ACTION:DISPLAY", "TRIGGER:-PT15M", "DESCRIPTION:Reminder", "END:VALARM",
		})
		seeded := storedObject(t, e, id)
		got, snap := detachCurrent(t, e, id, func(f *domain.Todo) domain.TodoInput {
			in := movedBy(f, time.Hour)
			in.Title = "Renamed"
			return in
		})

		if got.Title != "Series" || got.Priority != 3 || got.Description != "Notes" || got.Status != domain.TodoNeedsAction ||
			!reflect.DeepEqual(got.Checklist, []domain.ChecklistItem{{Text: "a"}}) || got.DetachedFrom != "" || got.CompletedCopy != nil ||
			!sameTime(got.Start, ptr(date(2025, 3, 13, 8, 0))) || !sameTime(got.Due, ptr(date(2025, 3, 13, 9, 0))) ||
			!sameNext(got.Next, &domain.TodoDates{Start: ptr(date(2025, 3, 17, 8, 0)), Due: ptr(date(2025, 3, 17, 9, 0))}) {
			t.Errorf("rolled series = %+v; want it at Thursday 09:00, as it was", got)
		}
		c := got.DetachedCopy
		if c == nil {
			t.Fatalf("no detached copy in %+v", got)
		}
		if c.Title != "Renamed" || c.Priority != 3 || c.Description != "Notes" || c.Status != domain.TodoNeedsAction ||
			!reflect.DeepEqual(c.Checklist, []domain.ChecklistItem{{Text: "a", Done: true}}) || c.Completed != nil ||
			!sameTime(c.Start, ptr(date(2025, 3, 10, 9, 0))) || !sameTime(c.Due, ptr(date(2025, 3, 10, 10, 0))) ||
			c.Recurring || c.DetachedFrom != "r" || c.ID == id || c.UID == "r" || c.ETag == "" || c.CalendarID != e.cals["tasks"] {
			t.Errorf("detached copy = %+v; want the renamed repeat at Monday 10:00", c)
		}
		checkStored(t, "series", storedObject(t, e, id), []string{
			"DTSTART;TZID=Europe/Berlin:20250313T090000", "DUE;TZID=Europe/Berlin:20250313T100000",
			"RRULE:FREQ=WEEKLY;BYDAY=MO,TH\r\n", "SUMMARY:Series", `DESCRIPTION:Notes\n\n- [ ] a`, "PRIORITY:3",
			"STATUS:NEEDS-ACTION", "BEGIN:VALARM", "TRIGGER:-PT15M", "X-FOO:bar",
		}, []string{"Renamed", "PERCENT-COMPLETE", "COMPLETED", "X-LUCID-DETACHED-FROM"})
		checkStored(t, "copy", storedDetached(t, e, &got), []string{
			"DTSTART;TZID=Europe/Berlin:20250310T100000", "DUE;TZID=Europe/Berlin:20250310T110000", "BEGIN:VTIMEZONE",
			"SUMMARY:Renamed", "X-LUCID-DETACHED-FROM:r\r\n", "STATUS:NEEDS-ACTION", `DESCRIPTION:Notes\n\n- [x] a`,
			"PRIORITY:3", "PERCENT-COMPLETE:40", "BEGIN:VALARM", "TRIGGER:-PT15M", "DESCRIPTION:Reminder", "X-FOO:bar",
		}, []string{"RRULE:FREQ=WEEKLY", "\r\nUID:r\r\n", "COMPLETED", "RECURRENCE-ID"})
		if n := len(e.mock.ObjectPaths(e.paths["tasks"])); n != 2 {
			t.Errorf("%d objects; want the series and the detached task", n)
		}
		if cur := repeatsOf(t, e, id)[domain.OccurrenceCurrent]; len(cur) != 1 || !cur[0].Equal(date(2025, 3, 13, 8, 0)) {
			t.Errorf("current repeat = %v; want Thursday", cur)
		}
		if snap == nil || string(snap.Data) != seeded || snap.ETag != got.ETag ||
			!reflect.DeepEqual(snap.Created, []domain.CreatedRef{{ID: c.ID, ETag: c.ETag}}) {
			t.Errorf("snapshot = %+v; want the seeded series, and the copy as one that may not stay", snap)
		}
	})

	// The detached copy is the repeat, still open, with its progress: its
	// stored open status and a PERCENT-COMPLETE below 100 stay, and a status
	// the body changes from the series' applies like any changed field;
	// only what would mark it done goes. The series rolls on open, without
	// PERCENT-COMPLETE (FR-17).
	for _, tc := range []struct {
		name       string
		master     []string
		overrides  [][]string
		status     string // the body's, "" for the series' as listed
		want       string // the copy's status
		has, lacks []string
	}{
		{
			name:   "the series' progress stays",
			master: []string{"STATUS:IN-PROCESS", "PERCENT-COMPLETE:40"},
			want:   domain.TodoInProcess,
			has:    []string{"STATUS:IN-PROCESS", "PERCENT-COMPLETE:40"},
		},
		{
			// The body echoes the series' status, which the repeat's own
			// differs from: no change.
			name:      "an override's own progress stays",
			overrides: [][]string{{"RECURRENCE-ID:20250310T090000Z", "STATUS:IN-PROCESS", "PERCENT-COMPLETE:40"}},
			want:      domain.TodoInProcess,
			has:       []string{"STATUS:IN-PROCESS", "PERCENT-COMPLETE:40"},
		},
		{
			name:   "a status the body changes applies",
			status: domain.TodoInProcess,
			want:   domain.TodoInProcess,
			has:    []string{"STATUS:IN-PROCESS"},
			lacks:  []string{"PERCENT-COMPLETE"},
		},
		{
			name:   "a status the body changes back applies",
			master: []string{"STATUS:IN-PROCESS", "PERCENT-COMPLETE:40"},
			status: domain.TodoNeedsAction,
			want:   domain.TodoNeedsAction,
			has:    []string{"STATUS:NEEDS-ACTION", "PERCENT-COMPLETE:40"},
		},
		{
			name:   "what marks it done goes",
			master: []string{"STATUS:IN-PROCESS", "PERCENT-COMPLETE:100", "COMPLETED:20250301T100000Z"},
			want:   domain.TodoInProcess,
			has:    []string{"STATUS:IN-PROCESS"},
			lacks:  []string{"PERCENT-COMPLETE", "COMPLETED:"},
		},
	} {
		t.Run("progress: "+tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, caldavtest.Options{})
			id := seedSeries(t, e, append([]string{"DTSTART:20250310T090000Z", "RRULE:FREQ=WEEKLY"}, tc.master...), tc.overrides...)
			got, _ := detachCurrent(t, e, id, func(f *domain.Todo) domain.TodoInput {
				in := editInput(f)
				in.Status = cmp.Or(tc.status, in.Status)
				return in
			})
			if c := got.DetachedCopy; c == nil || c.Status != tc.want || c.Completed != nil {
				t.Errorf("detached copy = %+v; want it %s", c, tc.want)
			}
			checkStored(t, "copy", storedDetached(t, e, &got), tc.has, tc.lacks)
			checkStored(t, "series", storedObject(t, e, id), []string{"STATUS:NEEDS-ACTION"},
				[]string{"PERCENT-COMPLETE", "COMPLETED:", "IN-PROCESS"})
		})
	}

	// An override's own fields and alarms are the repeat's: the copy takes
	// them, and the series keeps its own (FR-17).
	t.Run("a repeat an override changed keeps its own fields and alarms", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, caldavtest.Options{})
		id := seedSeries(t, e,
			[]string{
				"DTSTART:20250310T090000Z", "RRULE:FREQ=WEEKLY",
				"BEGIN:VALARM", "ACTION:DISPLAY", "TRIGGER:-PT15M", "DESCRIPTION:Series alarm", "END:VALARM",
			},
			[]string{
				"RECURRENCE-ID:20250310T090000Z", "DTSTART:20250310T150000Z", "SUMMARY:Moved title",
				"BEGIN:VALARM", "ACTION:DISPLAY", "TRIGGER:-PT1H", "DESCRIPTION:Own alarm", "END:VALARM",
			})
		got, _ := detachCurrent(t, e, id, editInput)
		if c := got.DetachedCopy; c == nil || c.Title != "Moved title" || !sameTime(c.Start, ptr(date(2025, 3, 10, 15, 0))) {
			t.Errorf("detached copy = %+v; want the override's title and time", c)
		}
		cp := storedDetached(t, e, &got)
		checkStored(t, "copy", cp, []string{"SUMMARY:Moved title", "DTSTART:20250310T150000Z", "TRIGGER:-PT1H", "Own alarm"},
			[]string{"TRIGGER:-PT15M", "Series alarm", "RECURRENCE-ID"})
		if n := strings.Count(cp, "BEGIN:VALARM"); n != 1 {
			t.Errorf("copy has %d alarms; want the override's one:\n%s", n, cp)
		}
		checkStored(t, "series", storedObject(t, e, id), []string{"DTSTART:20250317T090000Z", "SUMMARY:Series", "TRIGGER:-PT15M"},
			[]string{"RECURRENCE-ID", "Moved title", "TRIGGER:-PT1H"})
	})

	// A series that carries the origin of another one (written by some
	// app) passes it on to its clones: the copy's own is set over it, never
	// added next to it (FR-17).
	t.Run("the origin is set over one the series carries", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, caldavtest.Options{})
		id := seedSeries(t, e, []string{"DTSTART:20250310T090000Z", "RRULE:FREQ=WEEKLY", "X-LUCID-DETACHED-FROM:abc"})
		got, _ := detachCurrent(t, e, id, editInput)
		cp := storedDetached(t, e, &got)
		if n := strings.Count(cp, "X-LUCID-DETACHED-FROM"); n != 1 || got.DetachedCopy.DetachedFrom != "r" {
			t.Errorf("copy has %d origins, reports %q; want only r:\n%s", n, got.DetachedCopy.DetachedFrom, cp)
		}
	})

	// A body without start takes the repeat's dates, as for PUT /todos/{id}
	// (FR-16).
	t.Run("dates left out are the repeat's", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, caldavtest.Options{})
		id := seedSeries(t, e, []string{"DTSTART:20250310T090000Z", "DUE:20250310T100000Z", "RRULE:FREQ=WEEKLY"})
		got, _ := detachCurrent(t, e, id, func(f *domain.Todo) domain.TodoInput {
			in := editInput(f)
			in.Start, in.StartOmitted, in.Title = nil, true, "Renamed"
			return in
		})
		if c := got.DetachedCopy; c == nil || c.Title != "Renamed" ||
			!sameTime(c.Start, ptr(date(2025, 3, 10, 9, 0))) || !sameTime(c.Due, ptr(date(2025, 3, 10, 10, 0))) {
			t.Errorf("detached copy = %+v; want the repeat's dates", c)
		}
	})

	// A current repeat off the rule leaves with its override, as on
	// completion; before one off the rule, the master cannot roll and the
	// repeat gets an EXDATE (A-10, FR-17).
	for _, tc := range []struct {
		name       string
		master     []string
		overrides  [][]string
		copyStart  time.Time
		next       time.Time
		has, lacks []string
	}{
		{
			name:      "a repeat off the rule leaves with its override",
			master:    []string{"DTSTART:20250309T090000Z", "RRULE:FREQ=WEEKLY", "EXDATE:20250309T090000Z"},
			overrides: [][]string{{"RECURRENCE-ID:20250310T090000Z", "DTSTART:20250310T150000Z"}},
			copyStart: date(2025, 3, 10, 15, 0),
			next:      date(2025, 3, 16, 9, 0),
			has:       []string{"DTSTART:20250316T090000Z"},
			lacks:     []string{"RECURRENCE-ID", "DTSTART:20250310T150000Z"},
		},
		{
			name:      "a repeat before one off the rule is excluded",
			master:    []string{"DTSTART:20250309T090000Z", "RRULE:FREQ=WEEKLY"},
			overrides: [][]string{{"RECURRENCE-ID:20250311T090000Z"}},
			copyStart: date(2025, 3, 9, 9, 0),
			next:      date(2025, 3, 11, 9, 0),
			has:       []string{"DTSTART:20250309T090000Z", "EXDATE:20250309T090000Z", "RECURRENCE-ID:20250311T090000Z"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, caldavtest.Options{})
			id := seedSeries(t, e, tc.master, tc.overrides...)
			got, snap := detachCurrent(t, e, id, editInput)
			if c := got.DetachedCopy; c == nil || !sameTime(c.Start, &tc.copyStart) || !sameTime(got.Start, &tc.next) || snap == nil {
				t.Errorf("series = %+v, copy = %+v, snapshot %v; want the copy at %v, the series at %v",
					got, c, snap != nil, tc.copyStart, tc.next)
			}
			checkStored(t, "series", storedObject(t, e, id), tc.has, tc.lacks)
		})
	}

	// The last repeat has no next one for the series to roll to: "only this
	// one" is all of it, the change of the task itself; the rule of the
	// body is the series' and ignored (FR-17).
	t.Run("the last repeat changes the task itself", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, caldavtest.Options{})
		id := seedSeries(t, e, []string{"DTSTART:20250310T090000Z", "RRULE:FREQ=WEEKLY;COUNT=1"})
		seeded := storedObject(t, e, id)
		got, snap := detachCurrent(t, e, id, func(f *domain.Todo) domain.TodoInput {
			in := withRule(movedBy(f, 24*time.Hour), "FREQ=DAILY")
			in.Title = "Renamed"
			return in
		})
		if got.DetachedCopy != nil || got.Title != "Renamed" || !sameTime(got.Start, ptr(date(2025, 3, 11, 9, 0))) ||
			got.RRule != "FREQ=WEEKLY;UNTIL=20250311T090000Z" || got.Next != nil {
			t.Errorf("changed task = %+v; want it renamed and moved, the rule ending at it", got)
		}
		if paths := e.mock.ObjectPaths(e.paths["tasks"]); len(paths) != 1 {
			t.Errorf("objects = %v; want the series only", paths)
		}
		if snap == nil || string(snap.Data) != seeded || len(snap.Created) != 0 {
			t.Errorf("snapshot = %+v; want the seeded series alone", snap)
		}
	})

	t.Run("a later repeat is refused", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, caldavtest.Options{})
		id := seedSeries(t, e, []string{"DTSTART:20250310T090000Z", "RRULE:FREQ=WEEKLY;BYDAY=MO,TH"})
		seeded := storedObject(t, e, id)
		f := listedTodo(t, e, id)
		later := repeatsOf(t, e, id)[domain.OccurrenceUpcoming][0]
		e.mock.ResetCounts()
		_, _, err := e.svc.DetachTodoOccurrence(t.Context(), id, f.ETag, later, editInput(&f))
		mustErr(t, err, domain.ErrInvalidInput)
		mustWriteNothing(t, e, id, seeded)
	})

	// A view not reloaded since the series changed elsewhere is stale: the
	// repeat it shows is no open one any more (FR-17, NFR-26).
	for _, tc := range staleRepeats {
		t.Run("stale: "+tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, caldavtest.Options{})
			id := seedSeries(t, e, tc.master, tc.overrides...)
			seeded := storedObject(t, e, id)
			f := listedTodo(t, e, id)
			// The view showed the series open.
			in := editInput(&f)
			in.Status = domain.TodoNeedsAction
			e.mock.ResetCounts()
			_, _, err := e.svc.DetachTodoOccurrence(t.Context(), id, f.ETag, tc.rid, in)
			mustErr(t, err, domain.ErrConflict)
			mustWriteNothing(t, e, id, seeded)
		})
	}

	// The repeat, still open, would leave the attendees, whom a server that
	// schedules implicitly would tell only that the series rolled on, so a
	// series with any is refused, also at its last repeat (FR-17).
	for _, tc := range []struct {
		name      string
		master    []string
		overrides [][]string
	}{
		{"an attendee of the series", []string{"DTSTART:20250310T090000Z", "RRULE:FREQ=WEEKLY", "ATTENDEE:mailto:you@example.com"}, nil},
		{
			"an organizer of an override",
			[]string{"DTSTART:20250310T090000Z", "RRULE:FREQ=WEEKLY"},
			[][]string{{"RECURRENCE-ID:20250317T090000Z", "DTSTART:20250318T090000Z", "ORGANIZER:mailto:me@example.com"}},
		},
		{"an attendee at the last repeat", []string{"DTSTART:20250310T090000Z", "RRULE:FREQ=WEEKLY;COUNT=1", "ATTENDEE:mailto:you@example.com"}, nil},
	} {
		t.Run("refused with "+tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, caldavtest.Options{})
			id := seedSeries(t, e, tc.master, tc.overrides...)
			seeded := storedObject(t, e, id)
			f := listedTodo(t, e, id)
			rid := currentRepeat(t, e, id)
			e.mock.ResetCounts()
			_, _, err := e.svc.DetachTodoOccurrence(t.Context(), id, f.ETag, rid, editInput(&f))
			mustErr(t, err, domain.ErrSeriesSplitUnsupported)
			mustWriteNothing(t, e, id, seeded)
		})
	}

	// Completing goes through PUT /todos/{id}: a detached repeat stays open,
	// and the body is refused before anything is read (FR-17).
	for _, status := range []string{domain.TodoCompleted, domain.TodoCancelled} {
		t.Run("a body "+status+" is refused", func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, caldavtest.Options{})
			id := seedSeries(t, e, []string{"DTSTART:20250310T090000Z", "RRULE:FREQ=WEEKLY"})
			seeded := storedObject(t, e, id)
			f := listedTodo(t, e, id)
			rid := currentRepeat(t, e, id)
			in := editInput(&f)
			in.Status = status
			e.mock.ResetCounts()
			_, _, err := e.svc.DetachTodoOccurrence(t.Context(), id, f.ETag, rid, in)
			mustErr(t, err, domain.ErrInvalidInput)
			for _, m := range []string{http.MethodGet, "PROPFIND", "REPORT"} {
				if n := e.mock.Count(m); n != 0 {
					t.Errorf("%s count = %d; want nothing read", m, n)
				}
			}
			mustWriteNothing(t, e, id, seeded)
		})
	}

	t.Run("a rule Lucid cannot evaluate is refused", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, caldavtest.Options{})
		id := seedSeries(t, e, []string{"DTSTART:20250310T090000Z", "RRULE:FREQ=DAILY;BYDAY=XX"})
		seeded := storedObject(t, e, id)
		f := listedTodo(t, e, id)
		e.mock.ResetCounts()
		_, _, err := e.svc.DetachTodoOccurrence(t.Context(), id, f.ETag, date(2025, 3, 10, 9, 0), editInput(&f))
		mustErr(t, err, domain.ErrInvalidInput)
		mustWriteNothing(t, e, id, seeded)
	})

	t.Run("a stale etag is a conflict", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, caldavtest.Options{})
		id := seedSeries(t, e, []string{"DTSTART:20250310T090000Z", "RRULE:FREQ=WEEKLY"})
		seeded := storedObject(t, e, id)
		f := listedTodo(t, e, id)
		e.mock.ResetCounts()
		_, _, err := e.svc.DetachTodoOccurrence(t.Context(), id, "bogus", date(2025, 3, 10, 9, 0), editInput(&f))
		mustErr(t, err, domain.ErrConflict)
		mustWriteNothing(t, e, id, seeded)
	})

	// The series' write is refused: the detached task goes again, as a
	// completed copy does (FR-17, A-01).
	t.Run("a refused write of the series removes the copy", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, caldavtest.Options{})
		id := seedSeries(t, e, []string{"DTSTART:20250310T090000Z", "RRULE:FREQ=WEEKLY"})
		seeded := storedObject(t, e, id)
		f := listedTodo(t, e, id)
		rid := currentRepeat(t, e, id)
		objPath, _, err := e.p.ids.decodeObjectID(e.mock.HomePath(), id)
		mustNoErr(t, err)
		e.mock.SetHook(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodPut && r.URL.Path == objPath {
				w.WriteHeader(http.StatusPreconditionFailed)
				return true
			}
			return false
		})
		e.mock.ResetCounts()
		_, _, err = e.svc.DetachTodoOccurrence(t.Context(), id, f.ETag, rid, editInput(&f))
		mustErr(t, err, domain.ErrConflict)
		if n := e.mock.Count(http.MethodDelete); n != 1 {
			t.Errorf("DELETE count = %d; want the copy's", n)
		}
		if stored := storedObject(t, e, id); stored != seeded {
			t.Errorf("series:\n%s\nwant it unchanged:\n%s", stored, seeded)
		}
		if paths := e.mock.ObjectPaths(e.paths["tasks"]); len(paths) != 1 {
			t.Errorf("objects = %v; want the series only", paths)
		}
	})

	t.Run("the undo restores the series and removes the copy", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, caldavtest.Options{})
		id := seedSeries(t, e, []string{"DTSTART:20250310T090000Z", "RRULE:FREQ=WEEKLY;BYDAY=MO,TH", `DESCRIPTION:- [x] a`})
		seeded := storedObject(t, e, id)
		before := listedTodo(t, e, id)
		_, snap := detachCurrent(t, e, id, editInput)
		if snap == nil {
			t.Fatal("no snapshot")
		}
		got, err := e.svc.RestoreTodo(t.Context(), *snap)
		mustNoErr(t, err)
		if stored := storedObject(t, e, id); stored != seeded {
			t.Errorf("restored resource:\n%s\nwant the seeded one:\n%s", stored, seeded)
		}
		if paths := e.mock.ObjectPaths(e.paths["tasks"]); len(paths) != 1 {
			t.Errorf("objects = %v; want the series only", paths)
		}
		if got.ETag == "" || !reflect.DeepEqual(got, before) {
			t.Errorf("restored todo = %+v; want it as listed before the change, %+v", got, before)
		}
	})

	// Review Focus 5: the detached task changed in another app since; the
	// series restored next to it would show that repeat twice, so the undo
	// is refused and writes nothing.
	t.Run("the undo is refused once the detached task changed", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, caldavtest.Options{})
		id := seedSeries(t, e, []string{"DTSTART:20250310T090000Z", "RRULE:FREQ=WEEKLY"})
		got, snap := detachCurrent(t, e, id, editInput)
		if snap == nil {
			t.Fatal("no snapshot")
		}
		rolled := storedObject(t, e, id)
		copyPath, _, err := e.p.ids.decodeObjectID(e.mock.HomePath(), got.DetachedCopy.ID)
		mustNoErr(t, err)
		other := strings.Replace(storedDetached(t, e, &got), "SUMMARY:Series", "SUMMARY:Other", 1)
		if _, err := e.mock.PutObject(e.paths["tasks"], path.Base(copyPath), other); err != nil {
			t.Fatalf("PutObject: %v", err)
		}
		e.mock.ResetCounts()
		_, err = e.svc.RestoreTodo(t.Context(), *snap)
		mustErr(t, err, domain.ErrConflict)
		if n := e.mock.Count(http.MethodPut) + e.mock.Count(http.MethodDelete); n != 0 {
			t.Errorf("%d writes; want none", n)
		}
		if stored := storedObject(t, e, id); stored != rolled {
			t.Errorf("series:\n%s\nwant it as the detach left it:\n%s", stored, rolled)
		}
		if stored := storedDetached(t, e, &got); stored != other {
			t.Errorf("detached task:\n%s\nwant the other app's change:\n%s", stored, other)
		}
	})

	// An undo could never tell a detached task whose ETag is unknown from
	// one changed since, and would always be refused: there is none (FR-17).
	t.Run("no undo when the copy's etag is unknown", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, caldavtest.Options{})
		id := seedSeries(t, e, []string{"DTSTART:20250310T090000Z", "RRULE:FREQ=WEEKLY"})
		answerCreateWithoutETag(e.mock, e.paths["tasks"], "")
		got, snap := detachCurrent(t, e, id, editInput)
		if got.DetachedCopy == nil || got.DetachedCopy.ETag != "" || got.ETag == "" || snap != nil {
			t.Errorf("detach = %+v, snapshot %+v; want a copy without ETag, and no snapshot", got, snap)
		}
	})
}

// Skipping the current repeat of a task series rolls the series on to its
// next repeat, as completing it does, without a copy (FR-17).
func TestSkipTodoOccurrence(t *testing.T) {
	t.Parallel()

	t.Run("rolls on without a copy", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, caldavtest.Options{})
		id := seedSeries(t, e, []string{
			"DTSTART;TZID=Europe/Berlin:20250310T090000", "RRULE:FREQ=WEEKLY;BYDAY=MO,TH",
			"PRIORITY:3", `DESCRIPTION:Notes\n\n- [x] a`, "PERCENT-COMPLETE:40",
		})
		seeded := storedObject(t, e, id)
		f := listedTodo(t, e, id)
		got, snap, err := e.svc.SkipTodoOccurrence(t.Context(), id, f.ETag, currentRepeat(t, e, id))
		mustNoErr(t, err)
		if got.Title != "Series" || got.Priority != 3 || got.Description != "Notes" || got.Status != domain.TodoNeedsAction ||
			!reflect.DeepEqual(got.Checklist, []domain.ChecklistItem{{Text: "a"}}) ||
			got.CompletedCopy != nil || got.DetachedCopy != nil || !sameTime(got.Start, ptr(date(2025, 3, 13, 8, 0))) {
			t.Errorf("rolled series = %+v; want it at Thursday, as it was", got)
		}
		checkStored(t, "series", storedObject(t, e, id), []string{
			"DTSTART;TZID=Europe/Berlin:20250313T090000", "RRULE:FREQ=WEEKLY;BYDAY=MO,TH\r\n", `DESCRIPTION:Notes\n\n- [ ] a`,
		}, []string{"PERCENT-COMPLETE"})
		if paths := e.mock.ObjectPaths(e.paths["tasks"]); len(paths) != 1 {
			t.Errorf("objects = %v; want the series only", paths)
		}
		if snap == nil || string(snap.Data) != seeded || snap.ETag != got.ETag || len(snap.Created) != 0 {
			t.Errorf("snapshot = %+v; want the seeded series alone", snap)
		}
	})

	t.Run("a repeat off the rule leaves with its override", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, caldavtest.Options{})
		id := seedSeries(t, e, []string{"DTSTART:20250309T090000Z", "RRULE:FREQ=WEEKLY", "EXDATE:20250309T090000Z"},
			[]string{"RECURRENCE-ID:20250310T090000Z", "DTSTART:20250310T150000Z"})
		f := listedTodo(t, e, id)
		got, _, err := e.svc.SkipTodoOccurrence(t.Context(), id, f.ETag, currentRepeat(t, e, id))
		mustNoErr(t, err)
		if !sameTime(got.Start, ptr(date(2025, 3, 16, 9, 0))) {
			t.Errorf("rolled series = %+v; want it at 16 March", got)
		}
		checkStored(t, "series", storedObject(t, e, id), []string{"DTSTART:20250316T090000Z"}, []string{"RECURRENCE-ID"})
	})

	// The client deletes the task instead: skipped, the last repeat would
	// leave a series without one.
	t.Run("the last repeat is refused", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, caldavtest.Options{})
		id := seedSeries(t, e, []string{"DTSTART:20250310T090000Z", "RRULE:FREQ=WEEKLY;COUNT=1"})
		seeded := storedObject(t, e, id)
		f := listedTodo(t, e, id)
		rid := currentRepeat(t, e, id)
		e.mock.ResetCounts()
		_, _, err := e.svc.SkipTodoOccurrence(t.Context(), id, f.ETag, rid)
		mustErr(t, err, domain.ErrInvalidInput)
		mustWriteNothing(t, e, id, seeded)
	})

	t.Run("a later repeat is refused", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, caldavtest.Options{})
		id := seedSeries(t, e, []string{"DTSTART:20250310T090000Z", "RRULE:FREQ=WEEKLY"})
		seeded := storedObject(t, e, id)
		f := listedTodo(t, e, id)
		later := repeatsOf(t, e, id)[domain.OccurrenceUpcoming][0]
		e.mock.ResetCounts()
		_, _, err := e.svc.SkipTodoOccurrence(t.Context(), id, f.ETag, later)
		mustErr(t, err, domain.ErrInvalidInput)
		mustWriteNothing(t, e, id, seeded)
	})

	for _, tc := range staleRepeats {
		t.Run("stale: "+tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, caldavtest.Options{})
			id := seedSeries(t, e, tc.master, tc.overrides...)
			seeded := storedObject(t, e, id)
			f := listedTodo(t, e, id)
			e.mock.ResetCounts()
			_, _, err := e.svc.SkipTodoOccurrence(t.Context(), id, f.ETag, tc.rid)
			mustErr(t, err, domain.ErrConflict)
			mustWriteNothing(t, e, id, seeded)
		})
	}

	t.Run("a rule Lucid cannot evaluate is refused", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, caldavtest.Options{})
		id := seedSeries(t, e, []string{"DTSTART:20250310T090000Z", "RRULE:FREQ=DAILY;BYDAY=XX"})
		seeded := storedObject(t, e, id)
		f := listedTodo(t, e, id)
		e.mock.ResetCounts()
		_, _, err := e.svc.SkipTodoOccurrence(t.Context(), id, f.ETag, date(2025, 3, 10, 9, 0))
		mustErr(t, err, domain.ErrInvalidInput)
		mustWriteNothing(t, e, id, seeded)
	})

	t.Run("the undo restores the repeat", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, caldavtest.Options{})
		id := seedSeries(t, e, []string{"DTSTART:20250310T090000Z", "RRULE:FREQ=WEEKLY;COUNT=3"})
		seeded := storedObject(t, e, id)
		before := listedTodo(t, e, id)
		_, snap, err := e.svc.SkipTodoOccurrence(t.Context(), id, before.ETag, currentRepeat(t, e, id))
		mustNoErr(t, err)
		if snap == nil {
			t.Fatal("no snapshot")
		}
		got, err := e.svc.RestoreTodo(t.Context(), *snap)
		mustNoErr(t, err)
		if stored := storedObject(t, e, id); stored != seeded {
			t.Errorf("restored resource:\n%s\nwant the seeded one:\n%s", stored, seeded)
		}
		if got.ETag == "" || !reflect.DeepEqual(got, before) {
			t.Errorf("restored todo = %+v; want it as listed before the change, %+v", got, before)
		}
	})

	// Skipping writes no new resource, so attendees are no refusal; as for
	// any change of such a resource, there is no undo (RFC 5545 section
	// 3.8.7.4).
	t.Run("a series with attendees skips without an undo", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, caldavtest.Options{})
		id := seedSeries(t, e, []string{"DTSTART:20250310T090000Z", "RRULE:FREQ=WEEKLY", "ATTENDEE:mailto:you@example.com"})
		f := listedTodo(t, e, id)
		got, snap, err := e.svc.SkipTodoOccurrence(t.Context(), id, f.ETag, currentRepeat(t, e, id))
		mustNoErr(t, err)
		if !sameTime(got.Start, ptr(date(2025, 3, 17, 9, 0))) || snap != nil {
			t.Errorf("rolled series = %+v, snapshot %+v; want it at 17 March, without one", got, snap)
		}
		checkStored(t, "series", storedObject(t, e, id), []string{"DTSTART:20250317T090000Z", "ATTENDEE:mailto:you@example.com"}, nil)
	})
}

// TestDetachIgnoresZones checks that the zones a detach names are not
// written, a zone being the whole series': the detached task takes its dates
// in the series' forms, and a zone sent is no change of them, so that a
// repeat whose dates another app wrote with its start after its due can
// still be detached unchanged (FR-17, FR-18).
func TestDetachIgnoresZones(t *testing.T) {
	t.Parallel()
	e := newEnv(t, caldavtest.Options{})
	id := seedSeries(t, e, []string{
		"DTSTART;TZID=Europe/Berlin:20250310T110000", "DUE;TZID=Europe/Berlin:20250310T100000", "RRULE:FREQ=WEEKLY",
	})
	got, _ := detachCurrent(t, e, id, func(f *domain.Todo) domain.TodoInput {
		in := editInput(f)
		in.Timezone, in.DueTimezone = ptr("America/New_York"), ptr("Asia/Tokyo")
		return in
	})
	checkStored(t, "copy", storedDetached(t, e, &got),
		[]string{"DTSTART;TZID=Europe/Berlin:20250310T110000", "DUE;TZID=Europe/Berlin:20250310T100000"},
		[]string{"America/New_York", "Asia/Tokyo"})
	checkStored(t, "series", storedObject(t, e, id), []string{"DTSTART;TZID=Europe/Berlin:20250317T110000"}, nil)
}

// Detaching the current repeat of a series leaves the series its color, and
// the task has the color the repeat was shown in, its override's own, else
// the series': no jump to the calendar's color. An override whose COLOR
// cannot be read showed the series' color: the task takes the series' COLOR
// where Lucid can read it, and else keeps the override's as written (FR-06,
// FR-17).
func TestDetachKeepsColor(t *testing.T) {
	t.Parallel()
	weekly := []string{"DTSTART:20250310T090000Z", "RRULE:FREQ=WEEKLY"}
	current := func(color string) []string {
		return []string{"RECURRENCE-ID:20250310T090000Z", "DTSTART:20250310T090000Z", "COLOR:" + color}
	}
	for _, tc := range []struct {
		name        string
		series      []string // the series' COLOR line, if any
		seriesColor string   // and the color it reports
		overrides   [][]string
		want        string   // the task's color
		has, lacks  []string // its stored COLOR lines
	}{
		{
			name: "the series' color", series: []string{"COLOR:teal"}, seriesColor: "#008080",
			want: "#008080", has: []string{"COLOR:teal"},
		},
		{
			name: "the color of the repeat's override", series: []string{"COLOR:teal"}, seriesColor: "#008080",
			overrides: [][]string{current("orange")}, want: "#ffa500", has: []string{"COLOR:orange"}, lacks: []string{"COLOR:teal"},
		},
		{
			name: "the series' color for an unreadable one", series: []string{"COLOR:teal"}, seriesColor: "#008080",
			overrides: [][]string{current("#abc")}, want: "#008080", has: []string{"COLOR:teal"}, lacks: []string{"COLOR:#abc"},
		},
		{
			name: "an unreadable one as written where the series has none", overrides: [][]string{current("#abc")},
			want: "", has: []string{"COLOR:#abc"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, caldavtest.Options{})
			id := seedSeries(t, e, slices.Concat(tc.series, weekly), tc.overrides...)
			got, _ := detachCurrent(t, e, id, func(f *domain.Todo) domain.TodoInput { return movedBy(f, time.Hour) })
			if got.Color != tc.seriesColor {
				t.Errorf("series color = %q; want %q", got.Color, tc.seriesColor)
			}
			if got.DetachedCopy == nil || got.DetachedCopy.Color != tc.want {
				t.Errorf("detached task = %+v; want color %q", got.DetachedCopy, tc.want)
			}
			checkStored(t, "series", storedObject(t, e, id), tc.series, []string{"COLOR:orange", "COLOR:#abc"})
			checkStored(t, "task", storedDetached(t, e, &got), tc.has, tc.lacks)
		})
	}
}

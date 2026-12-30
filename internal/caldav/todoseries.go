package caldav

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-ical"

	"github.com/tbckr/lucid/internal/domain"
)

// This file reads recurring VTODOs as Tasks.org, Apple, Thunderbird and KDE
// write them (FR-17; docs/RECURRING-TASKS.md).

// propKDEPending is where KDE records the pending occurrence of a rolling
// series whose DTSTART stays at the first occurrence.
const propKDEPending = "X-KDE-LIBKCAL-DTRECURRENCE"

// propDetachedFrom is the property of a todo that was detached from a series:
// the UID of that series. Lucid writes it only when it detaches a repeat, and
// drops it when the todo gets a rule of its own (FR-17).
const propDetachedFrom = "X-LUCID-DETACHED-FROM"

var (
	errNoAnchor = errors.New("recurring todo without DTSTART or DUE")
	// errRDate makes a series with RDATE unsupported: rolling it forward
	// cannot keep an RDATE off its rule without shifting the rule, and such
	// task series are rare (FR-17).
	errRDate    = errors.New("recurring todo with RDATE")
	errRRuleCap = fmt.Errorf("RRULE exceeds %d iterations", maxRRuleIterations)
	// errRuleUnsupported rejects completing or moving an occurrence of a
	// series whose rule Lucid cannot evaluate (FR-17).
	errRuleUnsupported error = &domain.ValidationError{Msg: "the repeat rule cannot be evaluated"}
	// errRuleNeedsDate rejects a series without a date to recur from (FR-17).
	errRuleNeedsDate error = &domain.ValidationError{Msg: "a repeating task needs a start or due date"}
	// errMoveOntoRepeat refuses a move of a task series that puts one of its
	// repeats on one another app already changed, see keepApart (FR-17).
	errMoveOntoRepeat = fmt.Errorf("%w: the move puts a repeat on one another app already changed",
		domain.ErrSeriesMoveUnsupported)
	// errMoveDoneOffRule refuses a move of a task series from its current
	// occurrence where that is another app's completion off the rule, see
	// move (FR-17).
	errMoveDoneOffRule = fmt.Errorf("%w: the current repeat is another app's completion off the rule",
		domain.ErrSeriesMoveUnsupported)
)

// todoSeries is a recurring VTODO and what other clients recorded in it, as
// read (FR-17): roll and move rewrite the master, and decide on the series
// they were read from, never on a master they have already written.
type todoSeries struct {
	master      *ical.Component
	rrule       string         // RRULE as read (trimmed), "" if none
	anchor      dateValue      // DTSTART, or DUE without DTSTART
	onDue       bool           // anchored on DUE
	startAllDay bool           // master DTSTART value type (only meaningful when set)
	dueAllDay   bool           // master DUE (or DURATION-derived) value type
	startForm   dateForm       // how DTSTART is written; DUE's form when anchored on DUE
	dueForm     dateForm       // how DUE is written; DTSTART's form without DUE
	dueOffset   *time.Duration // DUE (or DURATION) − DTSTART when both exist
	// overrides holds one override per RECURRENCE-ID Lucid can read, in
	// RECURRENCE-ID order. atRid and onDay find the override of a rule
	// instance, exdates and exdays its EXDATE: by instant for the anchor's
	// value type, by date for the other (see seriesOverride).
	overrides []seriesOverride
	atRid     map[int64]*ical.Component     // the anchor's value type, by instant (Unix)
	onDay     map[time.Time]*ical.Component // the other value type, by date
	exdates   map[int64]bool                // the anchor's value type, by instant (Unix)
	exdays    map[time.Time]bool            // the other value type, by date
	pending   time.Time                     // X-KDE-LIBKCAL-DTRECURRENCE, zero if absent
	fixedDays bool
	err       error // non-nil: the rule cannot be evaluated
}

// seriesOverride is an override of a series, with the place of its
// RECURRENCE-ID (FR-17). RFC 5545 wants a RECURRENCE-ID and an EXDATE in the
// anchor's value type, and they match an instance at the same instant, in
// whatever form they are written. One of the other value type, a date in a
// timed series or a date-time in an all-day one, stands for the instance on
// its date in the series' zone, the date it is written with (A-11): day is
// that date, and rid that day at the anchor's time of day.
type seriesOverride struct {
	c   *ical.Component
	rid time.Time
	day time.Time // zero for the anchor's value type
}

// todoOcc is one occurrence: rid is its original start; start/due its effective
// dates, with the value type (date or date-time) they were read with (FR-16, FR-17).
type todoOcc struct {
	rid                    time.Time
	start, due             *time.Time
	startAllDay, dueAllDay bool
	done                   bool            // completed by an override
	override               *ical.Component // nil for rule-generated occurrences
	// offGrid marks an override off the rule (A-10): its RECURRENCE-ID lies
	// from the anchor on and before the rule's last instance, but on none
	// of them, as a move of an interval series to an earlier day leaves the
	// overrides of the occurrences it moves back past.
	offGrid bool
}

// newTodoSeries reads the series of master in cal. It returns nil when master
// has neither RRULE nor RDATE.
func newTodoSeries(cal *ical.Calendar, master *ical.Component) *todoSeries {
	if !isRecurring(master) {
		return nil
	}
	rr := rruleString(master)
	s := &todoSeries{
		master:    master,
		rrule:     rr,
		atRid:     map[int64]*ical.Component{},
		onDay:     map[time.Time]*ical.Component{},
		exdates:   map[int64]bool{},
		exdays:    map[time.Time]bool{},
		fixedDays: ruleHasFixedDays(rr, master.Props.Get(ical.PropRecurrenceDates) != nil),
	}
	start, startErr := parseDateProp(master.Props.Get(ical.PropDateTimeStart))
	due, dueErr := parseDateProp(master.Props.Get(ical.PropDue))
	s.startForm, s.dueForm, _ = storedForms(master)
	switch {
	case startErr == nil:
		s.anchor, s.startAllDay = start, start.allDay
		if dueErr == nil {
			s.dueAllDay = due.allDay
			off := due.t.Sub(start.t)
			s.dueOffset = &off
		} else if p := master.Props.Get(ical.PropDuration); p != nil {
			// DURATION stands for DUE, as for single todos (FR-16).
			if dur, err := parseDuration(p.Value); err == nil {
				s.dueAllDay = start.allDay
				off := dur.addTo(start.t).Sub(start.t)
				s.dueOffset = &off
			}
		}
	case dueErr == nil:
		// Tasks.org writes series without DTSTART; they recur on DUE.
		s.anchor, s.onDue, s.dueAllDay = due, true, due.allDay
	default:
		s.err = errNoAnchor
	}
	switch {
	case s.err != nil:
	case master.Props.Get(ical.PropRecurrenceDates) != nil:
		s.err = errRDate
	case rr != "":
		_, s.err = ruleInstances(rr, s.anchor)
	}

	for _, c := range cal.Children {
		if c == master || c.Name != master.Name {
			continue
		}
		// Instants, not strings: other clients write RECURRENCE-ID in UTC,
		// with TZID or floating, whatever DTSTART uses.
		rid, err := parseDateProp(c.Props.Get(ical.PropRecurrenceID))
		switch {
		case err != nil:
		case rid.allDay == s.anchor.allDay:
			s.atRid[rid.t.Unix()] = c
		default:
			s.onDay[civilDate(rid.t)] = c
		}
	}
	for u, c := range s.atRid {
		s.overrides = append(s.overrides, seriesOverride{c: c, rid: time.Unix(u, 0).UTC()})
	}
	for day, c := range s.onDay {
		// Overrides of both value types for one repeat: the anchor's wins,
		// as in occurrence.
		if rid := s.ridOn(day); s.atRid[rid.Unix()] == nil {
			s.overrides = append(s.overrides, seriesOverride{c: c, rid: rid, day: day})
		}
	}
	slices.SortFunc(s.overrides, func(a, b seriesOverride) int { return a.rid.Compare(b.rid) })
	for _, p := range master.Props.Values(ical.PropExceptionDates) {
		dvs, err := parseDateList(&p)
		if err != nil {
			continue
		}
		for _, d := range dvs {
			if d.allDay == s.anchor.allDay {
				s.exdates[d.t.Unix()] = true
			} else {
				s.exdays[civilDate(d.t)] = true
			}
		}
	}
	if d, err := parseDateProp(master.Props.Get(propKDEPending)); err == nil {
		s.pending = d.t
	}
	return s
}

// ridOf returns the RECURRENCE-ID of the override o as placeRef places it:
// by instant in the anchor's value type, else by the date it is written
// with (A-11).
func (s *todoSeries) ridOf(o seriesOverride) dateValue {
	if o.day.IsZero() {
		return dateValue{t: o.rid, allDay: s.anchor.allDay}
	}
	return dateValue{t: o.day, allDay: !s.anchor.allDay}
}

// dayOf returns the date of the instant t in the series' zone (A-11).
func (s *todoSeries) dayOf(t time.Time) time.Time {
	return civilDate(t.In(s.anchor.loc()))
}

// ridOn returns the instant an instance on day would have: day at the
// anchor's time of day in the series' zone, or day itself in an all-day
// series (A-11).
func (s *todoSeries) ridOn(day time.Time) time.Time {
	if s.anchor.allDay {
		return day
	}
	loc := s.anchor.loc()
	a := s.anchor.wallIn(loc)
	y, m, d := day.Date()
	return zoned(time.Date(y, m, d, a.Hour(), a.Minute(), a.Second(), 0, time.UTC), loc)
}

// place compares where the override o lies with the rule instance t: by
// instant, or by date in the series' zone when o's RECURRENCE-ID has the
// other value type (A-11).
func (s *todoSeries) place(o seriesOverride, t time.Time) int {
	if o.day.IsZero() {
		return o.rid.Compare(t)
	}
	return o.day.Compare(s.dayOf(t))
}

// placeRef compares where d, a RECURRENCE-ID or EXDATE value as written,
// lies with the rule instance t, as place does (A-11): a value of the other
// value type by its date. A date is midnight UTC, so west of UTC its instant
// lies before an instance on the day before it.
func (s *todoSeries) placeRef(d dateValue, t time.Time) int {
	if d.allDay == s.anchor.allDay {
		return d.t.Compare(t)
	}
	return civilDate(d.t).Compare(s.dayOf(t))
}

// refsFrom returns whether a RECURRENCE-ID or EXDATE value lies on or after
// the rule instance t, as placeRef places it: what a new rule from t on
// replaces (FR-17).
func (s *todoSeries) refsFrom(t time.Time) func(d dateValue) bool {
	return func(d dateValue) bool { return s.placeRef(d, t) >= 0 }
}

// zoneKnown reports whether Lucid knows the zone the anchor of s is written
// in, see knownZone (FR-17).
func (s *todoSeries) zoneKnown() bool {
	return knownZone(s.anchor)
}

// knownZone reports whether Lucid knows the zone d is written in: it has no
// TZID, or one Lucid resolves (FR-17). Lucid reads the wall clock of any
// other TZID as UTC, so an instant it derives from d, such as an UNTIL,
// would be off by the zone's offset.
func knownZone(d dateValue) bool {
	return d.param == "" || d.tzid != ""
}

// ruleHasFixedDays reports whether a series recurs on fixed days rather than
// at a fixed interval from its anchor: an RRULE with a part other than FREQ,
// INTERVAL, COUNT, UNTIL or WKST, or any RDATE (FR-17).
func ruleHasFixedDays(rrule string, hasRDate bool) bool {
	if hasRDate {
		return true
	}
	for part := range strings.SplitSeq(rrule, ";") {
		switch rulePartKey(part) {
		case "", "FREQ", "INTERVAL", "COUNT", "UNTIL", "WKST":
		default:
			return true
		}
	}
	return false
}

// rulePartKey returns the upper-case name of an RRULE part such as "COUNT=3".
func rulePartKey(part string) string {
	key, _, _ := strings.Cut(part, "=")
	return strings.ToUpper(strings.TrimSpace(key))
}

// rulePart returns the value of the part key (upper case) of rrule, as
// written, or "" if it has none.
func rulePart(rrule, key string) string {
	for part := range strings.SplitSeq(rrule, ";") {
		if rulePartKey(part) == key {
			_, v, _ := strings.Cut(part, "=")
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// ruleIterator returns an iterator over the occurrences the rule of s
// yields, in order, see ruleInstances (FR-17): the anchor, then the rule's
// instances after it, the anchor counting against a COUNT also where the
// rule does not match it. It fails when the rule cannot be evaluated, a
// series with RDATE included.
//
// walk, instancesBefore and ruleEnd all count with it, so that a write
// (roll, move) counts the occurrences as Lucid reads them.
func (s *todoSeries) ruleIterator() (next func() (time.Time, bool), err error) {
	if s.err != nil {
		return nil, s.err
	}
	events, err := ruleInstances(s.rrule, s.anchor)
	if err != nil {
		return nil, err
	}
	return func() (time.Time, bool) {
		ev, ok := events()
		return ev.t, ok
	}, nil
}

// walk calls fn for the occurrences with rid >= from, in order, until fn
// returns false: those of ruleIterator, without EXDATEs and cancelled
// overrides, and the overrides off the rule (FR-17). An override off the
// rule (see todoOcc.offGrid) comes in RECURRENCE-ID order among the rule's
// instances, as an occurrence of its own, without counting against a COUNT
// (A-10); one past the rule's last instance lies past its end, and walk
// leaves it out. It fails when the rule cannot be evaluated (a series with
// RDATE included) or hits maxRRuleIterations before fn stops.
func (s *todoSeries) walk(from time.Time, fn func(todoOcc) bool) error {
	next, err := s.ruleIterator()
	if err != nil {
		return err
	}
	// The overrides from `from` on, until an instance reaches them: those of
	// the anchor's value type by instant, the others by date (see place).
	var byInstant, byDate []seriesOverride
	for _, o := range s.overrides {
		switch {
		case s.place(o, from) < 0:
		case o.day.IsZero():
			byInstant = append(byInstant, o)
		default:
			byDate = append(byDate, o)
		}
	}
	// The rule advances lazily, so that fn can stop before the next
	// iteration counts against the cap.
	for steps := 0; ; steps++ {
		if steps == maxRRuleIterations {
			return errRRuleCap
		}
		t, ok := next()
		if !ok {
			return nil
		}
		// An override an instance passes without matching it is off the rule.
		var offGrid []seriesOverride
		for ; len(byInstant) > 0 && s.place(byInstant[0], t) <= 0; byInstant = byInstant[1:] {
			if s.place(byInstant[0], t) < 0 {
				offGrid = append(offGrid, byInstant[0])
			}
		}
		for ; len(byDate) > 0 && s.place(byDate[0], t) <= 0; byDate = byDate[1:] {
			if s.place(byDate[0], t) < 0 {
				offGrid = append(offGrid, byDate[0])
			}
		}
		if t.Before(from) { // offGrid is empty: the overrides lie from `from` on
			continue
		}
		slices.SortFunc(offGrid, func(a, b seriesOverride) int { return a.rid.Compare(b.rid) })
		for _, o := range offGrid {
			if occ, ok := s.overrideOcc(o); ok {
				occ.offGrid = true
				if !fn(occ) {
					return nil
				}
			}
		}
		if occ, ok := s.occurrence(t); ok && !fn(occ) {
			return nil
		}
	}
}

// occurrence returns the rule's occurrence at the instance rid, or false if
// it is excluded or cancelled. Its override and EXDATE are those at rid's
// instant, or of the other value type, on rid's date (A-11).
func (s *todoSeries) occurrence(rid time.Time) (todoOcc, bool) {
	if s.exdates[rid.Unix()] || s.exdays[s.dayOf(rid)] {
		return todoOcc{}, false
	}
	// The anchor's value type wins.
	ov, other := s.overridesAt(rid)
	if ov == nil {
		ov = other
	}
	return s.occurrenceWith(rid, ov)
}

// overridesAt returns the overrides of the rule instance rid of s, as
// occurrence finds them (A-11): same at rid's instant, of the anchor's value
// type, and other on rid's date in the series' zone, of the other; nil where
// there is none.
func (s *todoSeries) overridesAt(rid time.Time) (same, other *ical.Component) {
	return s.atRid[rid.Unix()], s.onDay[s.dayOf(rid)]
}

// movedOverrides tells what a move of the series s from its occurrence rid
// does with the overrides of rid, one of each value type, as occurrence
// finds them (see overridesAt, A-11): an open one moves along, and own, the
// one the moved occurrence is then read with, its first open one in the
// order occurrence reads them, takes the dates entered, nil where none is
// open; held reports whether d, a RECURRENCE-ID, is that of one that is done
// or cancelled, which stays where it is, as history, as the earlier
// completions do (FR-17).
func (s *todoSeries) movedOverrides(rid time.Time) (own *ical.Component, held func(d dateValue) bool) {
	same, other := s.overridesAt(rid)
	closed := func(ov *ical.Component) bool {
		switch strings.ToUpper(strings.TrimSpace(text(ov.Props, ical.PropStatus))) {
		case domain.TodoCompleted, domain.TodoCancelled:
			return true
		}
		return false
	}
	for _, ov := range []*ical.Component{same, other} {
		if ov != nil && !closed(ov) {
			own = ov
			break
		}
	}
	return own, func(d dateValue) bool {
		ov := other
		if d.allDay == s.anchor.allDay {
			ov = same
		}
		return ov != nil && s.placeRef(d, rid) == 0 && closed(ov)
	}
}

// enteredOcc returns the dates of in as an occurrence's, as an override
// takes them from a move of its series: without a start, DTSTART = DUE, as
// for the series (FR-16, FR-17).
func enteredOcc(in domain.TodoInput) todoOcc {
	occ := todoOcc{start: in.Start, startAllDay: in.StartAllDay, due: in.Due, dueAllDay: in.DueAllDay}
	if occ.start == nil {
		occ.start, occ.startAllDay = in.Due, in.DueAllDay
	}
	return occ
}

// overrideOcc returns the occurrence of the override o at the instant of its
// RECURRENCE-ID (for the other value type: on its date, see
// seriesOverride), or false if it is excluded there or cancelled (FR-17).
func (s *todoSeries) overrideOcc(o seriesOverride) (todoOcc, bool) {
	day := o.day
	if day.IsZero() {
		day = s.dayOf(o.rid)
	}
	if s.exdates[o.rid.Unix()] || s.exdays[day] {
		return todoOcc{}, false
	}
	return s.occurrenceWith(o.rid, o.c)
}

// occurrenceWith returns the occurrence at rid with the override ov (nil if
// none), or false if ov cancels it.
//
// An override without a DTSTART of its own starts at rid, as the series'
// start puts it, unless its own DUE lies before rid, placed as placeRef
// places a RECURRENCE-ID (A-11): then it starts at that due, with its value
// type, so that its start never comes after its due (FR-16, FR-17). Another
// app writes such an override, and a start removed from its series before
// a due that stays leaves one: DTSTART and the RECURRENCE-IDs move onto the
// series' due, the override's own due stays, see ownMoves. A move adds no
// start to it; only dates saved at that repeat itself go into it.
func (s *todoSeries) occurrenceWith(rid time.Time, ov *ical.Component) (todoOcc, bool) {
	occ := todoOcc{rid: rid, override: ov, startAllDay: s.startAllDay, dueAllDay: s.dueAllDay}
	if s.onDue {
		occ.due = &rid
	} else {
		occ.start = &rid
	}
	if ov := occ.override; ov != nil {
		status := strings.ToUpper(strings.TrimSpace(text(ov.Props, ical.PropStatus)))
		if status == domain.TodoCancelled {
			return todoOcc{}, false
		}
		occ.done = status == domain.TodoCompleted
		// An override's own DTSTART/DUE value type wins over the master's (FR-17).
		start, startErr := parseDateProp(ov.Props.Get(ical.PropDateTimeStart))
		if startErr == nil {
			occ.start, occ.startAllDay = &start.t, start.allDay
		}
		if d, err := parseDateProp(ov.Props.Get(ical.PropDue)); err == nil {
			occ.due, occ.dueAllDay = &d.t, d.allDay
			if startErr != nil && !s.onDue && s.placeRef(d, rid) < 0 {
				occ.start, occ.startAllDay = &d.t, d.allDay
			}
		}
	}
	if !s.onDue && occ.due == nil && s.dueOffset != nil {
		due := occ.start.Add(*s.dueOffset)
		occ.due = &due
	}
	return occ, true
}

// current returns the earliest occurrence that is not done, from the anchor
// or KDE's pending occurrence on, and the next one that is not done (nil if
// none). When every occurrence is done, cur is the last one; when there is
// none at all, cur is the zero todoOcc.
func (s *todoSeries) current() (cur todoOcc, next *todoOcc, err error) {
	from := s.anchor.t
	if s.pending.After(from) {
		from = s.pending
	}
	found := false
	err = s.walk(from, func(o todoOcc) bool {
		switch {
		case o.done && !found:
			cur = o
		case o.done:
		case !found:
			cur, found = o, true
		default:
			next = &o
			return false
		}
		return true
	})
	if err != nil {
		return todoOcc{}, nil, err
	}
	return cur, next, nil
}

// reported returns the occurrence whose dates a todo read from s with the
// given status reports (see setSeries): the current occurrence of an open
// series, else one at the anchor, of which only rid is set (FR-17). last
// reports whether it is the series' last open occurrence: open itself, with
// no open one after it.
func (s *todoSeries) reported(status string) (occ todoOcc, last bool) {
	if status != domain.TodoCompleted && status != domain.TodoCancelled {
		if cur, next, err := s.current(); err == nil && !cur.rid.IsZero() {
			return cur, !cur.done && next == nil
		}
	}
	return todoOcc{rid: s.anchor.t}, false
}

// setSeries fills the series fields of t, a todo read from s.master, and
// moves an open series to its current occurrence, with that occurrence's own
// value types (FR-16, FR-17): an override can carry a value type that
// differs from the master's, and the current and next occurrence each keep
// their own rather than the master's. A completed or cancelled master, a
// rule Lucid cannot evaluate and a series without any occurrence left keep
// the master's dates. An open current occurrence also gives its
// RECURRENCE-ID, by which a client names it: the task list shows no
// occurrences.
func (s *todoSeries) setSeries(t *domain.Todo) {
	t.RRule, t.Recurring, t.FixedDays = s.rrule, true, s.fixedDays
	if t.Status == domain.TodoCompleted || t.Status == domain.TodoCancelled {
		return
	}
	cur, next, err := s.current()
	if err != nil {
		t.RuleUnsupported = true
		return
	}
	if cur.rid.IsZero() {
		return
	}
	t.Start, t.Due = utcPtr(cur.start), utcPtr(cur.due)
	t.StartAllDay, t.DueAllDay = cur.startAllDay, cur.dueAllDay
	if !cur.done {
		// The repeat the writes to one repeat name, as the listing does.
		t.RecurrenceID = utcPtr(&cur.rid)
	}
	if next != nil {
		t.Next = &domain.TodoDates{
			Start: utcPtr(next.start), StartAllDay: next.startAllDay,
			Due: utcPtr(next.due), DueAllDay: next.dueAllDay,
		}
	}
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

// roll moves the master of s from its completed current occurrence cur to
// next, keeping the form other clients wrote its dates in (FR-15, FR-17):
// DTSTART and DUE (DTSTART = DUE for a series anchored on DUE, as RFC 5545
// wants DTSTART with RRULE) move to next's place in the rule, a COUNT
// becomes the UNTIL of the last occurrence, and the override of cur and
// KDE's pending occurrence go. In a zone Lucid cannot resolve (see
// zoneKnown) that UNTIL would be off by the zone's offset, so the COUNT
// stays instead, lowered by the occurrences before next, which the new
// DTSTART on the rule leaves behind. It fails, without changing anything,
// when the rule cannot be evaluated to its end (up to next for a COUNT that
// stays).
//
// Next's override, if any, stays and keeps moving that occurrence: the
// master takes the rule's dates (next.rid), not the override's, or the whole
// series would shift with it. Next is an instance of the rule: the master
// cannot take the place of an occurrence off it (see todoOcc.offGrid)
// without moving the rule. Cur can lie off it: everything between cur and
// next is done, and cur's override goes like any other (A-10).
func (s *todoSeries) roll(cal *ical.Calendar, cur, next todoOcc) error {
	c := s.master
	if p := c.Props.Get(ical.PropRecurrenceRule); p != nil && hasRulePart(s.rrule, "COUNT") {
		if !s.zoneKnown() {
			before, err := s.instancesBefore(next.rid)
			if err != nil {
				return err
			}
			p.Value = lowerCount(s.rrule, before)
		} else {
			last, err := s.ruleEnd()
			if err != nil {
				return err
			}
			p.Value = countToUntil(s.rrule, last, s.startForm)
		}
	}
	s.anchorAt(cal, s.event(next.rid))
	dropOccurrence(cal, c, cur)
	c.Props.Del(propKDEPending)
	return nil
}

// rollPast rolls the series s past its current occurrence cur, which leaves
// it, completed, detached or skipped, to next, the next open one (FR-17, A-10):
// the master rolls onto next (see roll), also from an occurrence off the rule
// (see todoOcc.offGrid), whose override goes with the roll. When next lies off
// the rule, the master stays where it is: cur, off the rule, only loses its
// override, and cur, an instance, gets an EXDATE (see exclude). A VTIMEZONE
// only the override that goes referred to goes too (see pruneVTimezones,
// FR-18). It fails with errRuleUnsupported, leaving cal as it was, when the
// rule cannot be evaluated as roll needs it.
func (s *todoSeries) rollPast(cal *ical.Calendar, cur, next todoOcc) error {
	switch {
	case next.offGrid && cur.offGrid:
		dropOccurrence(cal, s.master, cur)
	case next.offGrid:
		s.exclude(cal, cur)
	default:
		if err := s.roll(cal, cur, next); err != nil {
			return errRuleUnsupported
		}
	}
	pruneVTimezones(cal)
	return nil
}

// exclude excludes the completed rule instance occ of s, whose next
// occurrence lies off the rule, where the master cannot roll (FR-17, A-10):
// an EXDATE in the form the anchor is written in, and occ's override goes.
// The first later completion whose next occurrence is an instance rolls the
// master past it.
func (s *todoSeries) exclude(cal *ical.Calendar, occ todoOcc) {
	s.master.Props.Add(seriesValueProp(cal, ical.PropExceptionDates, s.event(occ.rid), s.startForm))
	dropOccurrence(cal, s.master, occ)
}

// anchorAt writes the master's DTSTART and DUE for the rule date t, in the
// form they are written in (FR-17), at t's wall clock, which can be one its
// zone skips (see ruleEvent, #8): DUE keeps its distance to DTSTART, and a
// series anchored on DUE gets DTSTART = DUE, as RFC 5545 wants DTSTART with
// RRULE.
func (s *todoSeries) anchorAt(cal *ical.Calendar, t dateValue) {
	s.anchorIn(cal, t, nil, s.startForm, s.dueForm)
}

// anchorIn is anchorAt with DTSTART written in the form start and DUE in the
// form due, those a write names zones for (see zonesFor, FR-18). With a
// span, the length a move gives the series (see seriesSpan), DUE lies span
// after DTSTART instead and replaces a DURATION, which RFC 5545 does not
// allow next to it (FR-16, FR-17).
func (s *todoSeries) anchorIn(cal *ical.Calendar, t dateValue, span *time.Duration, start, due dateForm) {
	c := s.master
	c.Props.Set(seriesValueProp(cal, ical.PropDateTimeStart, t, start))
	switch {
	case s.onDue:
		c.Props.Set(seriesValueProp(cal, ical.PropDue, t, due))
		c.Props.Del(ical.PropDuration) // invalid without DTSTART; DUE stands
	case span != nil:
		d := t.t.Add(*span)
		setSeriesDate(cal, c, ical.PropDue, &d, due)
		c.Props.Del(ical.PropDuration)
	case c.Props.Get(ical.PropDue) != nil && s.dueOffset != nil:
		// A DURATION stays: it is relative to DTSTART.
		d := t.t.Add(*s.dueOffset)
		setSeriesDate(cal, c, ical.PropDue, &d, due)
	}
}

// event returns the repeat of the rule of s at the instant t, with the wall
// clock the rule gives it, also one its zone skips, where it shows an hour
// later (see ruleEvent, #8, FR-17).
func (s *todoSeries) event(t time.Time) dateValue {
	return ruleEvent(s.rrule, s.anchor, t)
}

// move moves the series s from the occurrence a todo with the given status
// reports (see reported) to the dates of in (FR-10, FR-17), so that the
// moved occurrence is the current one and the later ones move with it:
//   - the dates become DTSTART and DUE in the form the series is written in,
//     DUE at the length entered where it differs from the moved
//     occurrence's as shown, else at the series' own, see seriesSpan
//     (FR-16);
//   - the open overrides of the moved occurrence, another app's (one of
//     each value type, A-11), move along with the later references, with
//     their own fields, and the one it is then read with takes the dates of
//     in; a done or cancelled one stays where it is, as history, as the
//     earlier completions do (see keepApart); KDE's pending occurrence goes;
//   - the rule follows as seriesShift says, from the moved occurrence's rule
//     date to the new DTSTART, both on the wall clock of the series' zone: a
//     weekly rule's days rotate with the move, any other rule on fixed days
//     moves only within its day, and only to another time of day where it
//     fixes none. A move it cannot follow is errMoveFixedDays;
//   - a COUNT no longer counts the occurrences before the moved one, which
//     the new DTSTART, on the rule, leaves behind;
//   - an UNTIL from the moved occurrence on and the references to later
//     occurrences (their overrides with their dates, EXDATEs) move by the
//     whole distance, see refShift and movedRule, as the rule's later
//     instances move; where the series then recurs from its other date, a
//     start in gains or loses, their overrides' own DTSTART and DUE both
//     move as the series' due instead, see ownMoves (FR-16); earlier
//     ones, such as other apps' completions, stay,
//     but an EXDATE among them from the new DTSTART on goes: it excluded an
//     occurrence the series left behind, not one of the moved series. An
//     EXDATE of the moved occurrence, which only the anchor of a completed
//     or cancelled series can have, goes too: moved along, it would
//     exclude the new DTSTART;
//   - a move that adds or removes the time moves them by its change in
//     date only (see refShift), then rewrites UNTIL and the references in
//     the new value type, see retypeRefs;
//   - an UNTIL before the new DTSTART moves onto it;
//   - a zone in names for the anchor other than the series' moves the series
//     into that zone by its wall clock (see zonesFor): the distance runs
//     from the moved occurrence's wall clock in the series' zone to in's in
//     the new one, the rule's days follow it as seriesShift says, and so do
//     the later references, a UTC UNTIL too; the references the move leaves
//     in place keep their instant, and every RECURRENCE-ID and EXDATE takes
//     the new form, as DTSTART does (see rezoneRefs).
//
// The series' last open occurrence moves to any date instead, on fixed days
// too: seriesShift does not decide, and the rule ends there, see endAt, so
// that it stays the only one. It acts as a single task: the series takes the
// dates of in as they are, and its override goes. Its references stay where
// they are, but an EXDATE from the new DTSTART on goes, as it could only
// exclude the moved occurrence. An open current occurrence another app
// moved, off the rule (see todoOcc.offGrid) or shown away from its
// RECURRENCE-ID by its override (see shownElsewhere), moves the series by
// the distance it moves from where it is shown instead, as moveShown says;
// its override moves along. So does one whose override shows a date the
// series lacks (see ownRow): that date stays the override's own (see
// rowsFor), where the dates of in, written as they are, would give it to the
// series. A done one, the last occurrence of a series other apps completed,
// keeps its completion where it is instead, as history. One on the rule
// shown away from its RECURRENCE-ID moves the series from that RECURRENCE-ID
// instead, as one shown there does, so the moved occurrence is open at the
// dates of in, as a completed series' anchor is. The series then follows
// where the completion is shown, as it does not for an open one shown
// elsewhere: it takes the value type of in, also the other one the
// completion shows it in, which a drag keeps, and a weekly rule's days
// rotate onto in's weekday, also for a change of the due alone. One off the
// rule refuses any move (errMoveDoneOffRule), a change of the due alone too:
// the rule could only move from its instance before it, done or excluded,
// so no occurrence would be open at the dates of in. A rule Lucid cannot
// evaluate (of a completed series) only gets its dates moved, as they are,
// the override at its anchor dropped, whatever its status, and its
// references converted.
//
// It fails, leaving cal as it was, when in has no date or, moved from an
// occurrence another app moved, would leave the series without one of its
// own (see rowsFor), the current occurrence is a done one off the rule, the
// rule cannot follow the move, the rule cannot be walked up to the moved
// occurrence, or the move puts an occurrence of the series on one that an
// override it left in place holds, see keepApart.
//
// Where the moved occurrence lies in the series (the instances before it)
// is decided on the series as read, s: once shifted, the rewritten rule no
// longer says where the moved occurrence lay.
func (s *todoSeries) move(cal *ical.Calendar, status string, in domain.TodoInput) error {
	saved := saveCalendar(cal)
	stayed, err := s.applyMove(cal, status, in)
	if err == nil {
		err = s.keepApart(cal, stayed)
	}
	if err != nil {
		saved.restore(cal)
	}
	return err
}

// applyMove applies the move of move to cal and returns the overrides it
// left in place, neither moved nor dropped, for keepApart (FR-17).
func (s *todoSeries) applyMove(cal *ical.Calendar, status string, in domain.TodoInput) ([]*ical.Component, error) {
	start, form := seriesStart(s.master, in)
	if start == nil {
		return nil, errRuleNeedsDate
	}
	z := s.zonesFor(in)
	c := s.master
	p := c.Props.Get(ical.PropRecurrenceRule)
	evaluable := p != nil && s.err == nil && s.rrule != ""
	occ, last := s.reported(status)
	last = last && evaluable
	// A done occurrence off the rule refuses the move: its completion stays,
	// and the rule moves from an instance before it that stays done or
	// excluded, so no occurrence would be open at the dates entered (FR-17).
	if occ.offGrid && occ.done {
		return nil, errMoveDoneOffRule
	}
	// A done occurrence on the rule moves from its rule date, wherever its
	// override shows it: that completion stays, see movedOverrides, so the
	// series takes the dates entered, their value type and day included, as
	// a completed series' anchor does (FR-17). An open one whose override
	// shows a date the series lacks keeps that date its own, see rowsFor.
	if evaluable && !last && !occ.done && (occ.offGrid || shownElsewhere(occ) || s.ownRow(occ)) {
		return s.moveShown(cal, occ, in)
	}
	rid := occ.rid
	// As writeSeriesDates writes it: at the wall clock of the zone the series
	// goes to, where it keeps the time of day of the repeat moved (see
	// enteredAt, #8).
	at := enteredAt(s.event(rid), *start, z.to)
	to, _ := parseDateProp(seriesValueProp(nil, ical.PropDateTimeStart, at, form))
	rule, before := s.rrule, 0
	// moves tells a move of the series from occ, which takes occ's open
	// overrides along, see later; the last occurrence and a rule Lucid
	// cannot evaluate drop occ's override.
	moves := evaluable && !last
	if moves {
		var ok bool
		if rule, ok = seriesShift(rule, s.event(rid).wallIn(s.anchor.loc()), to.wallIn(to.loc())); !ok {
			return nil, errMoveFixedDays
		}
		var err error
		if before, err = s.instancesBefore(rid); err != nil {
			return nil, errRuleUnsupported
		}
	}
	// The overrides of the moved occurrence: a done or cancelled one stays
	// where it is (held), an open one moves along, and own takes in's dates
	// below, see movedOverrides. A completed or cancelled master reports only
	// its anchor (see reported), whose overrides count alike.
	own, held := s.movedOverrides(rid)
	if !moves {
		own = nil
	}
	// What moves: the references from the moved occurrence on, its open
	// overrides among them.
	later := func(d dateValue) bool {
		at := s.placeRef(d, rid)
		return at > 0 || at == 0 && !held(d)
	}
	// What the move leaves in place: on the last occurrence everything, else
	// what refers to the occurrences before the moved one, and its done or
	// cancelled overrides. Of that, an EXDATE from the new DTSTART on goes.
	// An EXDATE of the moved occurrence goes too, as moved along it would
	// exclude the new DTSTART: only the anchor that reported falls back to
	// can have one, as an open occurrence is never excluded. A rule Lucid
	// cannot evaluate keeps its references, as it has no occurrences to tell
	// them by.
	stays := func(d dateValue) bool { return last || !later(d) }
	var stayed []*ical.Component
	if evaluable {
		stayed = s.overridesWhere(cal, stays)
		dropExdates(c, func(d dateValue) bool { return s.placeRef(d, rid) == 0 || stays(d) && notBefore(d, to) })
	}
	// The series' length follows the one entered where it differs from occ's
	// as shown, else stays, see seriesSpan (FR-16); the last occurrence takes
	// in as it is.
	dates := in
	if moves {
		if span, ok := s.seriesSpan(occ, in); ok {
			due := in.Start.Add(span)
			dates.Due = &due
		}
	}
	writeSeriesDates(cal, c, dates, &at)
	var refs refMoves
	if moves {
		shift := s.refShift(rid, to, z.to)
		if shift == nil && z.rezone {
			shift = s.wallMove(0, 0, 0, z.to)
		}
		p.Value = movedRule(rule, before, rid, shift, z.rezone)
		// The later references move with the rule; their overrides' own
		// dates as the series' due, where it now recurs from its other date,
		// see ownMoves.
		refs = movesAlike(shift)
		if s.recursFromOther(dates) {
			refs.own = s.ownMoves(c, rid, shift)
		}
	} else {
		dropOccurrence(cal, c, occ)
	}
	c.Props.Del(propKDEPending)
	switch {
	case z.rezone:
		s.rezoneRefs(cal, later, refs, form)
	case refs.moving():
		s.shiftRefs(cal, later, refs)
	}
	s.retypeRefs(cal, to)
	// The last occurrence ends the rule; else UNTIL never ends before the
	// moved series starts, compared in the value type and zone the series
	// now has.
	switch loc := to.loc(); {
	case last:
		p.Value = endAt(p.Value, to)
	case evaluable && untilBefore(p.Value, to.t, loc):
		p.Value = untilAt(p.Value, to.t, loc)
	}
	if own != nil {
		// own takes in's dates, in the forms the series has now.
		newTodoSeries(cal, c).setEntryDates(own, enteredOcc(in))
	}
	return stayed, nil
}

// moveShown moves the series s, whose current occurrence occ, open, another
// app moved, by the distance occ moves from where it is shown to the dates
// of in, as an event series moves from an exception (FR-17): occ lies off
// the rule (see todoOcc.offGrid), its override shows it away from its
// RECURRENCE-ID (see shownElsewhere), or a date the series lacks (see
// ownRow). It is moveMeasured measured at occ itself, and returns the
// overrides it left in place, for keepApart.
func (s *todoSeries) moveShown(cal *ical.Calendar, occ todoOcc, in domain.TodoInput) ([]*ical.Component, error) {
	return s.moveMeasured(cal, occ, occ, in)
}

// moveMeasured moves the series s from its current occurrence cur on by the
// distance its occurrence at moves from where it is shown to the dates of
// in, as an event series moves from the event edited (FR-17): at is cur,
// open, another app moved (see moveShown), or the later open occurrence "All
// repeats" was saved at (see moveFrom). cur is open: move refuses a done one
// off the rule and moves a done one on the rule from its RECURRENCE-ID. The
// rule moves by that distance from its instance prev, as move moves it from
// an occurrence: its days as seriesShift says, from prev to prev moved, both
// on the wall clock of the series' zone, its COUNT and UNTIL, and the later
// references by the whole distance, cur's open overrides and at's among
// them; the one at is read with then takes the dates of in. A done or
// cancelled override of cur, of the value type cur is not read with (A-11),
// stays where it is, as history, as move leaves one (see movedOverrides).
// The series takes the length entered, start to due, where it differs from
// at's as shown, as an event series takes it from an exception, and keeps
// its own otherwise, see seriesSpan (FR-16).
//
// A task has two optional dates, its rows, so the distance is measured on
// the series' own first date, its start, else its due, where at shows it
// and in keeps it, else on the other, see measuredRows. A date only at
// shows, of another app's override, goes into that override alone and never
// moves the series; one in adds reaches the series at its distance entered
// from the date measured, and one in removes leaves it, a removed start
// putting the series' DTSTART onto its DUE, which the move is measured on
// then and which moves as measured, from which the rule then recurs (see
// rowsFor, rowDates and movedMeasured). The rule then follows from prev to
// the new DTSTART, and the references move by that distance, as move moves
// them from an occurrence (see refShift). Where the series then recurs from
// its other date, a start added or removed, the later overrides' own
// DTSTART and DUE both move as the series' due does instead, see ownMoves.
// A save that would leave the series without a date of its own fails with
// errRuleNeedsDate, before anything changes.
//
// For an instance of the rule, prev is cur's RECURRENCE-ID, so that a change
// of its time alone keeps the rule's days, and cur's override moves from
// there. An occurrence off the rule is none of the rule's instances, so the
// rule cannot be anchored on it, or a rule on fixed days would start off its
// days and an interval rule would recur from another day; prev is its last
// instance before cur instead, done, excluded or cancelled, as cur is
// current: its EXDATE moves along to the new anchor, or an EXDATE there
// keeps it out, and an override of it stays where it is. The references
// before prev stay, but for an EXDATE from the new anchor on, as in move.
//
// An occurrence at whose date measured is shown in the series' value type,
// and which in moves between a date and a time, changes the series' value
// type, as a move of any current occurrence does: the master takes in's
// dates, but for those only at shows, moved by whole days so that the date
// measured lies on the date its series' own moves to from prev (see datesOn
// and measuredDay), and the other at its distance in days entered; the rule
// and the references then move from prev to the new DTSTART, by its change
// in date only, and the references convert, earlier ones too, see
// retypeRefs. One another app already shows in the
// other value type keeps the series' type. A move that keeps the date
// measured, such as a change of the due alone of a series with a start,
// moves nothing: at's override takes in's dates, and the series' DUE the
// length entered where it is new (see seriesSpan), or the distance entered
// where in adds it, or none where in removes it (FR-17). A zone in names for
// the anchor other than the series' moves the series into it as move does,
// by the distance from where at is shown, on the wall clock of the series'
// zone, to in's dates on the new zone's, with the references in the new form
// (see zonesFor and rezoneRefs); one named for the due alone writes the
// series' DUE in it, see rezoneDue and setOwnDue.
//
// It returns the overrides it left in place, for keepApart, and fails,
// without changing anything, as move does. Saved at a later repeat (at not
// cur), it also fails where the rule cannot follow the distance measured
// there from the date the series has at prev on the row measured, or the
// move of the rule from prev to the new DTSTART, over a month end too, see
// repeatMoveRefusal.
func (s *todoSeries) moveMeasured(cal *ical.Calendar, cur, at todoOcc, in domain.TodoInput) ([]*ical.Component, error) {
	rows, err := s.rowsFor(at, in)
	if err != nil {
		return nil, err
	}
	moved := enteredOcc(in)
	loc := s.anchor.loc()
	_, form := seriesStart(s.master, in)
	z := s.zonesFor(in)
	shown, dest, retype, shift := s.measuredMove(at, in)
	// The series' new length, nil where it keeps its own.
	var span *time.Duration
	if d, ok := s.seriesSpan(at, in); ok && d != *s.dueOffset {
		span = &d
	}
	// own, at's override, takes in's dates; cur's done or cancelled ones
	// stay (held).
	own, _ := s.movedOverrides(at.rid)
	_, held := s.movedOverrides(cur.rid)
	if shift == nil && !retype && !z.rezone && rows.start == rowKept {
		// Nothing moves, so no EXDATE goes to prev, the COUNT stays, and no
		// override lands on another (see keepApart).
		switch {
		case rows.due == rowRemoved:
			s.setOwnDue(cal, nil, z.due)
		case rows.due == rowAdded:
			d := in.Due.Sub(dest.t)
			s.setOwnDue(cal, &d, z.due)
		case span != nil:
			// DUE in the form z.due, as rezoneDue writes it.
			s.setOwnDue(cal, span, z.due)
		case !sameZoneForm(z.due, s.dueForm):
			s.rezoneDue(cal, z.due)
		}
		entry := s
		if !sameZoneForm(z.due, s.dueForm) {
			// own takes in's dates in the form DUE has now.
			entry = newTodoSeries(cal, s.master)
		}
		if own != nil {
			entry.setEntryDates(own, moved)
		}
		return nil, nil
	}
	if shift == nil && z.rezone {
		shift = s.wallMove(0, 0, 0, z.to)
	}
	prev, before, err := s.movedFrom(cur)
	if err != nil {
		return nil, errRuleUnsupported
	}
	// From prev at the wall clock the rule gives it, which can be one its
	// zone skips (see ruleEvent, #8).
	from := s.event(prev)
	fromDue, toDue := measuredRow(s.onDue, occRows(at), inRows(in))
	// Saved at a later repeat, the series moves by the distance measured
	// there only where every repeat can, as an event series moves from an
	// event (see repeatMoveRefusal), counted from the date it has at prev on
	// the row measured, where the references follow the rule from (see
	// refShift). At the current repeat (moveShown), and for a drag, which
	// sends the series' dates without instanceStart and so moves from the
	// current repeat (see applyMove), it moves as before (FR-17).
	later := !cur.rid.Equal(at.rid)
	if later {
		if err := repeatMoveRefusal(s.rrule, s.measuredAt(from, fromDue).wallIn(loc), shown.wallIn(shown.loc()),
			dest.wallIn(dest.loc()), shown.allDay != dest.allDay); err != nil {
			return nil, err
		}
	}
	to := from
	if shift != nil {
		to = shift(from)
	}
	// The master's new DTSTART, as written: to; retyped, in's dates moved by
	// whole days, the date measured onto the date its series' own moves to
	// (see measuredDay); with a row added or removed, where its rows put it.
	start := to
	reshaped := !retype && rows != seriesRows{}
	var dates domain.TodoInput
	var startAt dateValue
	switch {
	case retype:
		dates, startAt = datesOn(s.withoutOwnRows(at, in), s.measuredDay(from, shift, fromDue), form.zone(), toDue)
	case reshaped:
		dates, startAt = s.rowDates(s.movedMeasured(from, shift, fromDue), dest.t, rows, in, form.zone())
	}
	if retype || reshaped {
		_, form := seriesStart(s.master, dates)
		start, _ = parseDateProp(seriesValueProp(nil, ical.PropDateTimeStart, startAt, form))
	}
	// Saved at a later repeat, the rule, and the references with it, move
	// from prev to the new DTSTART, which every repeat must follow too, over
	// a month end too (FR-17, see refShift): where the series recurs from its
	// other date, its due where the start goes or a start that comes, or
	// takes the other value type, that is another move than the one
	// measured, also where nothing was measured to move; and the distance
	// measured at a repeat another app shows at another time of day can take
	// prev past midnight, onto another day.
	if later {
		if err := repeatMoveRefusal(s.rrule, from.wallIn(loc), from.wallIn(loc), start.wallIn(start.loc()),
			from.allDay != start.allDay); err != nil {
			return nil, err
		}
	}
	rule, ok := seriesShift(s.rrule, from.wallIn(loc), start.wallIn(start.loc()))
	if !ok {
		return nil, errMoveFixedDays
	}
	// The new anchor: to; retyped or with a row added or removed, the new
	// DTSTART, to which the rule's instances, and the references to them,
	// move from prev, as from a move to it: a retyped one in the value type
	// the references have until retypeRefs converts them.
	anchor := to
	if retype || reshaped {
		if shift = s.refShift(prev, start, z.to); shift == nil && z.rezone {
			shift = s.wallMove(0, 0, 0, z.to)
		}
		anchor = start
		if retype {
			anchor = from
			if shift != nil {
				anchor = shift(from)
			}
		}
	}
	c := s.master
	// What moves: the references after prev, and those of cur itself where
	// prev is its RECURRENCE-ID, but for cur's done or cancelled overrides.
	moves := func(d dateValue) bool {
		p := s.placeRef(d, prev)
		return (p > 0 || p == 0 && !cur.offGrid) && !held(d)
	}
	stays := func(d dateValue) bool { return !moves(d) }
	stayed := s.overridesWhere(cal, stays)
	dropExdates(c, func(d dateValue) bool {
		return stays(d) && (s.placeRef(d, prev) == 0 || notBefore(d, anchor))
	})
	// The references move with the rule; their overrides' own dates as the
	// series' due, where it now recurs from its other date, see ownMoves.
	refs := movesAlike(shift)
	if retype || reshaped {
		writeSeriesDates(cal, c, dates, &startAt)
		if s.recursFromOther(dates) {
			refs.own = s.ownMoves(c, prev, shift)
		}
	} else {
		s.anchorIn(cal, to, span, z.start, z.due)
	}
	c.Props.Get(ical.PropRecurrenceRule).Value = movedRule(rule, before, prev, shift, z.rezone)
	c.Props.Del(propKDEPending)
	switch {
	case z.rezone:
		s.rezoneRefs(cal, moves, refs, z.start)
	case refs.moving():
		s.shiftRefs(cal, moves, refs)
	}
	if cur.offGrid {
		c.Props.Add(seriesValueProp(cal, ical.PropExceptionDates, anchor, z.start))
	}
	entry := s
	if retype {
		s.retypeRefs(cal, start)
	}
	if retype || z.rezone || !sameZoneForm(z.due, s.dueForm) {
		// own takes in's dates in the forms the series has now.
		entry = newTodoSeries(cal, c)
	}
	if own != nil {
		entry.setEntryDates(own, moved)
	}
	return stayed, nil
}

// measuredMove returns the dates a save of in at the occurrence at of the
// series s is measured between, see measuredRows, and how the series' values
// move by the distance between them (nil: they stay, see shiftBetween), as
// moveMeasured and movedCurrent measure it (FR-17, FR-18): shown is at's on
// the wall clock of the series' zone; dest is in's on that of the zone the
// series goes to, its own or the one in names (see zonesFor), or, where in
// moves a date shown in the series' value type between dates and times
// (retype), of the zone a time saved there takes, as writeSeriesDates writes
// it (see seriesStart): the date the user saved there.
func (s *todoSeries) measuredMove(at todoOcc, in domain.TodoInput) (shown, dest dateValue, retype bool, shift func(dateValue) dateValue) {
	_, form := seriesStart(s.master, in)
	z := s.zonesFor(in)
	shown, dest = s.measuredRows(at, in)
	shown.t = shown.t.In(s.anchor.loc())
	retype = shown.allDay == s.anchor.allDay && dest.allDay != s.anchor.allDay
	if retype && !dest.allDay {
		dest.t = dest.t.In(form.zone())
	} else {
		dest.t = dest.t.In(z.to)
	}
	return shown, dest, retype, s.shiftBetween(shown, dest, z.to)
}

// seriesSpan returns the length, due minus start, that a move of the series
// s from its occurrence shown, with the dates it is shown at, to the dates
// of in gives it, as an event series takes it from an exception (FR-16,
// FR-17): in's, where it differs from shown's, else the series' own. Lengths
// are exact (RFC 5545 section 3.8.5.3). It reports false where shown, in or
// the series lacks a start or a due, a series anchored on DUE included, or
// where they do not all have one value type.
func (s *todoSeries) seriesSpan(shown todoOcc, in domain.TodoInput) (time.Duration, bool) {
	allDay := s.startAllDay
	if s.onDue || s.dueOffset == nil || s.dueAllDay != allDay ||
		shown.start == nil || shown.due == nil || shown.startAllDay != allDay || shown.dueAllDay != allDay ||
		in.Start == nil || in.Due == nil || in.StartAllDay != allDay || in.DueAllDay != allDay {
		return 0, false
	}
	if span := in.Due.Sub(*in.Start); span != shown.due.Sub(*shown.start) {
		return span, true
	}
	return *s.dueOffset, true
}

// setOwnDue writes the DUE of the master of s at its own DTSTART plus span,
// in the form due, for a write that leaves DTSTART where it is (FR-16,
// FR-17): DUE replaces a DURATION, which RFC 5545 does not allow next to
// it, and a nil span removes both. DTSTART, the rule with its COUNT, the
// EXDATEs and every override stay as they are. A master without a DTSTART
// Lucid can read keeps its due.
func (s *todoSeries) setOwnDue(cal *ical.Calendar, span *time.Duration, due dateForm) {
	c := s.master
	if span == nil {
		c.Props.Del(ical.PropDue)
		c.Props.Del(ical.PropDuration)
		return
	}
	start, err := parseDateProp(c.Props.Get(ical.PropDateTimeStart))
	if err != nil {
		return
	}
	at := start.t.Add(*span)
	setSeriesDate(cal, c, ical.PropDue, &at, due)
	c.Props.Del(ical.PropDuration)
}

// rowChange is what a move of a task series from one of its occurrences does
// with one of the series' two optional dates, its rows: the start and the
// due (FR-16, FR-17), see rowsFor.
type rowChange int

const (
	// rowKept leaves the row as the series has it, or lacks it.
	rowKept rowChange = iota
	// rowAdded is a row the save has where the occurrence shown and the
	// series lack it: it reaches the series at the distance entered.
	rowAdded
	// rowRemoved is a row the occurrence shown and the series have and the
	// save leaves out: it leaves the series.
	rowRemoved
)

// seriesRows is what a move does with the start and the due of a task
// series, see rowsFor (FR-17).
type seriesRows struct{ start, due rowChange }

// rows reports which of its rows, {start, due}, the series s has: a start
// unless it is anchored on DUE, a due where it is or has DUE or DURATION
// (FR-16, FR-17). An occurrence without an override shows these.
func (s *todoSeries) rows() [2]bool {
	return [2]bool{!s.onDue, s.onDue || s.dueOffset != nil}
}

// occRows reports which rows, {start, due}, the occurrence o shows.
func occRows(o todoOcc) [2]bool { return [2]bool{o.start != nil, o.due != nil} }

// inRows reports which rows, {start, due}, the save in has.
func inRows(in domain.TodoInput) [2]bool { return [2]bool{in.Start != nil, in.Due != nil} }

// rowsFor returns what a move of the series s from its occurrence shown, as
// it is shown, to the dates of in does with each row of the series (FR-16,
// FR-17): a row in has where shown and the series lack it is added, one the
// series has and in lacks is removed, any other stays. A row only shown has,
// of another app's override, stays too: the series keeps lacking it, and it
// goes into that override alone. It fails with errRuleNeedsDate where the
// series would keep no date of its own, before anything changes.
func (s *todoSeries) rowsFor(shown todoOcc, in domain.TodoInput) (seriesRows, error) {
	has, shows, enters := s.rows(), occRows(shown), inRows(in)
	var change [2]rowChange
	keeps := false
	for i := range change {
		switch {
		case has[i] && !enters[i]:
			change[i] = rowRemoved
		case enters[i] && !shows[i]:
			change[i] = rowAdded
		}
		keeps = keeps || enters[i] && (has[i] || !shows[i])
	}
	if !keeps {
		return seriesRows{}, errRuleNeedsDate
	}
	return seriesRows{start: change[0], due: change[1]}, nil
}

// measuredRow returns the rows a move of a task series, anchored on DUE
// where onDue, is measured on, fromDue for the occurrence shown, which has
// the rows shown, and toDue for the save, which has the rows in, each
// {start, due} (FR-16, FR-17): the series' anchor row, its start, else its
// due, where both have it; else the other row where both have it; else the
// start of each, else its due.
func measuredRow(onDue bool, shown, in [2]bool) (fromDue, toDue bool) {
	anchor, other := 0, 1
	if onDue {
		anchor, other = 1, 0
	}
	switch {
	case shown[anchor] && in[anchor]:
		return onDue, onDue
	case shown[other] && in[other]:
		return !onDue, !onDue
	}
	return !shown[0], !in[0]
}

// measuredRows returns the dates a move of the series s from its occurrence
// shown to the dates of in is measured between, with their value types, see
// measuredRow (FR-16, FR-17). in has a date, as rowsFor makes sure.
func (s *todoSeries) measuredRows(shown todoOcc, in domain.TodoInput) (from, to dateValue) {
	fromDue, toDue := measuredRow(s.onDue, occRows(shown), inRows(in))
	if fromDue {
		from = dateValue{t: *shown.due, allDay: shown.dueAllDay}
	} else {
		from = dateValue{t: *shown.start, allDay: shown.startAllDay}
	}
	if toDue {
		return from, dateValue{t: *in.Due, allDay: in.DueAllDay}
	}
	return from, dateValue{t: *in.Start, allDay: in.StartAllDay}
}

// ownRow reports whether the override of the occurrence occ shows a row the
// series s lacks, as another app writes one (FR-17): a start of a series
// anchored on DUE, or a due of one without DUE and DURATION. It goes into
// that override alone, see rowsFor.
func (s *todoSeries) ownRow(occ todoOcc) bool {
	has, shows := s.rows(), occRows(occ)
	return shows[0] && !has[0] || shows[1] && !has[1]
}

// withoutOwnRows returns in without the rows the occurrence shown has of its
// own, another app's, that the series s lacks (see ownRow): they go into its
// override alone, not into the series (FR-17).
func (s *todoSeries) withoutOwnRows(shown todoOcc, in domain.TodoInput) domain.TodoInput {
	has, shows := s.rows(), occRows(shown)
	if shows[0] && !has[0] {
		in.Start = nil
	}
	if shows[1] && !has[1] {
		in.Due = nil
	}
	return in
}

// rowDates returns the dates the master of s takes from a move that adds or
// removes one of its rows (see rowsFor), and its DTSTART, else DUE, at the
// wall clock it is written with (FR-16, FR-17, FR-18): to is the series'
// date on the row the move is measured on, moved as measured (see
// movedMeasured), and measured the date of in the move was measured to (see
// measuredRows). A row the series keeps lies at to: its anchor, or, where a
// removed start has the move measured on the due, its due, moved as the
// repeat's due moved, not at the series' length from its start moved, from
// which a month end can part it (from 30 April, due on 1 May, a month
// later: 1 June, not 31 May). One added lies at in's distance from
// measured, exact; one removed is none, so a removed start puts DTSTART onto
// the due, as writeSeriesDates writes it. They take the zones in names, so
// that they are written in the forms of zonesFor.
//
// An added row takes the series' value type, as the dates it keeps have it:
// in has another only where another app shows the occurrence in it, which
// keeps the series' type (see moveMeasured). A time added to an all-day
// series lies the days from to that its date lies from measured's, each read
// in loc, the zone a time saved counts on its date in (see seriesStart); a
// date added to a timed series at in's distance, whole days.
func (s *todoSeries) rowDates(to dateValue, measured time.Time, rows seriesRows, in domain.TodoInput, loc *time.Location) (domain.TodoInput, dateValue) {
	added := func(at *time.Time, allDay bool) *dateValue {
		if to.allDay && !allDay {
			days := civilDate(at.In(loc)).Sub(civilDate(measured.In(loc))) / (24 * time.Hour)
			day := to.t.AddDate(0, 0, int(days))
			return &dateValue{t: day, wall: day, allDay: true}
		}
		return &dateValue{t: to.t.Add(at.Sub(measured)), allDay: to.allDay}
	}
	var start, due *dateValue
	switch {
	case rows.start == rowAdded:
		start = added(in.Start, in.StartAllDay)
	case rows.start == rowKept && !s.onDue:
		start = &to
	}
	switch {
	case rows.due == rowAdded:
		due = added(in.Due, in.DueAllDay)
	case rows.due == rowKept && (s.onDue || s.dueOffset != nil):
		// A series with a start keeps its due here only where the start
		// goes, the move measured on the due (see measuredRow).
		due = &to
	}
	dates := domain.TodoInput{Timezone: in.Timezone, DueTimezone: in.DueTimezone}
	at := due
	if start != nil {
		at = start
		dates.Start, dates.StartAllDay = &start.t, start.allDay
	}
	if due != nil {
		dates.Due, dates.DueAllDay = &due.t, due.allDay
	}
	return dates, *at
}

// datesOn returns in with its dates moved onto day, a date, by whole days,
// for a series retyped from an occurrence shown on another day (FR-17): its
// due where onDue, else its start, or the other where in lacks it, the date
// the move is measured on (see measuredRow), falls on day at its own
// wall-clock time in loc, the zone the series writes it in, or in UTC for a
// date (see seriesStart), and in's other date, of the same value type (see
// TodoInput.ValidateDates), keeps its distance in whole days to it. It also
// returns in's start, else due, as written there: on its wall clock, also
// one the zone skips on day (#8).
func datesOn(in domain.TodoInput, day time.Time, loc *time.Location, onDue bool) (domain.TodoInput, dateValue) {
	measured, allDay := in.Start, in.StartAllDay
	if onDue && in.Due != nil || measured == nil {
		measured, allDay = in.Due, in.DueAllDay
	}
	anchor := in.Start
	if anchor == nil {
		anchor = in.Due
	}
	zone := time.UTC
	if !allDay {
		zone = loc
	}
	days := int(day.Sub(civilDate(measured.In(zone))) / (24 * time.Hour))
	moved := func(t time.Time) dateValue {
		return atWall(wallClock(t, zone).AddDate(0, 0, days), zone)
	}
	move := func(t *time.Time) *time.Time {
		if t == nil {
			return nil
		}
		m := moved(*t).t
		return &m
	}
	at := moved(*anchor)
	at.allDay = allDay
	in.Start, in.Due = move(in.Start), move(in.Due)
	return in, at
}

// measuredDay returns the date, in the series' zone, that a move of the
// series s from its instance at from by shift (nil: none) puts the date it
// is measured on onto, for datesOn (FR-17): from's date moved, or, measured
// on the due of a series that recurs from its start (fromDue, see
// measuredRow), the date of its due there moved, which can lie days after
// (see measuredAt).
func (s *todoSeries) measuredDay(from dateValue, shift func(dateValue) dateValue, fromDue bool) time.Time {
	return civilDate(s.movedMeasured(from, shift, fromDue).wallIn(s.anchor.loc()))
}

// movedMeasured returns the date of the series s at its instance from on
// the row a move of it is measured on (see measuredAt), moved by shift
// (nil: none), the distance measured (FR-17): from moved, or, measured on
// the due of a series that recurs from its start, its due there moved, as
// measured, which a monthly rule can put on another day of the month than
// from moved plus the series' length (from 30 April, due on 1 May, a month
// later: 1 June, not 31 May).
func (s *todoSeries) movedMeasured(from dateValue, shift func(dateValue) dateValue, fromDue bool) dateValue {
	at := s.measuredAt(from, fromDue)
	if shift != nil {
		at = shift(at)
	}
	return at
}

// measuredAt returns the date of the series s at its instance from on the
// row a move of it is measured on (FR-17): from itself, or, measured on the
// due of a series that recurs from its start (fromDue, see measuredRow), its
// due there.
func (s *todoSeries) measuredAt(from dateValue, fromDue bool) dateValue {
	if fromDue && !s.onDue && s.dueOffset != nil {
		return dateValue{t: from.t.Add(*s.dueOffset), allDay: s.dueAllDay}
	}
	return from
}

// movedFrom returns the instance of the rule of s that moveShown moves the
// series from for its current occurrence occ, and the number of the rule's
// occurrences before it, counted as instancesBefore counts them (FR-17):
// occ's RECURRENCE-ID for an instance of the rule; for an occurrence off
// the rule, which lies after the anchor, an instance, the rule's last
// instance before it. It fails when the rule cannot be walked that far.
func (s *todoSeries) movedFrom(occ todoOcc) (prev time.Time, before int, err error) {
	if !occ.offGrid {
		before, err = s.instancesBefore(occ.rid)
		return occ.rid, before, err
	}
	prev, n, err := s.lastBefore(occ.rid)
	if err == nil && n == 0 {
		err = errRuleUnsupported // the anchor, an instance, comes before occ
	}
	return prev, n - 1, err
}

// shownElsewhere reports whether the override of the occurrence occ shows
// it away from its RECURRENCE-ID, at another start (else due), as another
// app moves one repeat (FR-17).
func shownElsewhere(occ todoOcc) bool {
	return occ.override != nil && !occAnchor(occ).Equal(occ.rid)
}

// keepApart refuses with errMoveOntoRepeat a move of the series s, as
// applied to cal, that put one of its occurrences on the RECURRENCE-ID of
// an override in stayed, one the move left in place (FR-17): on an instance
// of the moved rule, the moved occurrence's own included, that override
// would take over a repeat it never belonged to, such as another app's
// completion marking it done; on the RECURRENCE-ID of an override the move
// moved, two overrides would hold one repeat. An override in stayed that
// lies on neither, as a done one a move to an earlier day goes back past,
// stays as history off the rule (A-10).
func (s *todoSeries) keepApart(cal *ical.Calendar, stayed []*ical.Component) error {
	if len(stayed) == 0 {
		return nil
	}
	ns := newTodoSeries(cal, s.master) // a rule it cannot walk fails below
	if ns == nil {
		return nil
	}
	left := make(map[*ical.Component]bool, len(stayed))
	for _, o := range stayed {
		left[o] = true
	}
	var stays, moved []dateValue
	for _, o := range cal.Children {
		if o == s.master || o.Name != s.master.Name {
			continue
		}
		rid, err := parseDateProp(o.Props.Get(ical.PropRecurrenceID))
		switch {
		case err != nil:
		case left[o]:
			stays = append(stays, rid)
		default:
			moved = append(moved, rid)
		}
	}
	for _, u := range stays {
		for _, m := range moved {
			if ns.sameRepeat(u, m) {
				return errMoveOntoRepeat
			}
		}
		on, err := ns.onInstance(u)
		switch {
		case err != nil:
			return errRuleUnsupported
		case on:
			return errMoveOntoRepeat
		}
	}
	return nil
}

// onInstance reports whether d, a RECURRENCE-ID, lies on an instance of the
// rule of s, placed by placeRef: one ruleIterator yields, also where an
// EXDATE excludes it (FR-17).
func (s *todoSeries) onInstance(d dateValue) (bool, error) {
	next, err := s.ruleIterator()
	if err != nil {
		return false, err
	}
	for range maxRRuleIterations {
		t, ok := next()
		if !ok {
			return false, nil
		}
		switch c := s.placeRef(d, t); {
		case c == 0:
			return true, nil
		case c < 0:
			return false, nil
		}
	}
	return false, errRRuleCap
}

// sameRepeat reports whether the RECURRENCE-IDs a and b stand for one
// occurrence of s: the same instant in the anchor's value type, else the
// same date in the series' zone (A-11).
func (s *todoSeries) sameRepeat(a, b dateValue) bool {
	if a.allDay == s.anchor.allDay && b.allDay == s.anchor.allDay {
		return a.t.Equal(b.t)
	}
	return s.refDate(a).Equal(s.refDate(b))
}

// refDate returns the date a RECURRENCE-ID or EXDATE value d stands for, as
// placeRef places it: of the anchor's value type, its date in the series'
// zone; of the other, the date it is written with (A-11).
func (s *todoSeries) refDate(d dateValue) time.Time {
	if d.allDay == s.anchor.allDay {
		return s.dayOf(d.t)
	}
	return civilDate(d.t)
}

// overridesWhere returns the overrides of the master of s in cal whose
// RECURRENCE-ID keep reports (FR-17).
func (s *todoSeries) overridesWhere(cal *ical.Calendar, keep func(rid dateValue) bool) []*ical.Component {
	var out []*ical.Component
	for _, o := range cal.Children {
		if o == s.master || o.Name != s.master.Name {
			continue
		}
		if rid, err := parseDateProp(o.Props.Get(ical.PropRecurrenceID)); err == nil && keep(rid) {
			out = append(out, o)
		}
	}
	return out
}

// notBefore reports whether the date value d does not lie before to: by
// instant for the same value type, else by date, each in its own zone
// (FR-17).
func notBefore(d, to dateValue) bool {
	if d.allDay == to.allDay {
		return !d.t.Before(to.t)
	}
	return !civilDate(d.t.In(d.loc())).Before(civilDate(to.t.In(to.loc())))
}

// dropExdates removes the EXDATE values of master that drop reports, as
// written, and an EXDATE property it leaves without values; a value Lucid
// cannot read stays, but an empty one, which is none, goes (FR-17).
func dropExdates(master *ical.Component, drop func(dateValue) bool) {
	props := master.Props[ical.PropExceptionDates]
	if len(props) == 0 {
		return
	}
	kept := props[:0]
	for _, p := range props {
		var vals []string
		for v := range strings.SplitSeq(p.Value, ",") {
			at, _, _ := strings.Cut(strings.TrimSpace(v), "/")
			if at == "" {
				continue
			}
			if d, err := parseDateValue(at, p.Params); err == nil && drop(d) {
				continue
			}
			vals = append(vals, v)
		}
		if len(vals) > 0 {
			p.Value = strings.Join(vals, ",")
			kept = append(kept, p)
		}
	}
	if len(kept) == 0 {
		master.Props.Del(ical.PropExceptionDates)
		return
	}
	master.Props[ical.PropExceptionDates] = kept
}

// calendarState is what a move of a series can change in a calendar: the
// list of its components, and the properties of each, so that a move
// refused after it was applied leaves the calendar as it was (FR-17).
type calendarState struct {
	children []*ical.Component
	props    map[*ical.Component]ical.Props
}

// saveCalendar returns the state of cal, see calendarState.
func saveCalendar(cal *ical.Calendar) calendarState {
	st := calendarState{children: slices.Clone(cal.Children), props: make(map[*ical.Component]ical.Props, len(cal.Children))}
	for _, c := range cal.Children {
		props := make(ical.Props, len(c.Props))
		for name, ps := range c.Props {
			props[name] = cloneProps(ps)
		}
		st.props[c] = props
	}
	return st
}

// restore puts cal back into the state st.
func (st calendarState) restore(cal *ical.Calendar) {
	cal.Children = st.children
	for c, props := range st.props {
		c.Props = props
	}
}

// instancesBefore returns the number of occurrences of the rule of s before
// t, counted as walk and ruleEnd count them (see ruleIterator): an anchor
// off the rule counts too, as it does against a COUNT (FR-17).
func (s *todoSeries) instancesBefore(t time.Time) (int, error) {
	_, n, err := s.lastBefore(t)
	return n, err
}

// lastBefore returns the last occurrence of the rule of s before t, zero if
// none, and the number of occurrences before t, prev included, counted as
// instancesBefore counts them (FR-17).
func (s *todoSeries) lastBefore(t time.Time) (prev time.Time, before int, err error) {
	next, err := s.ruleIterator()
	if err != nil {
		return time.Time{}, 0, err
	}
	for n := range maxRRuleIterations {
		i, ok := next()
		if !ok || !i.Before(t) {
			return prev, n, nil
		}
		prev = i
	}
	return time.Time{}, 0, errRRuleCap
}

// refShift returns how moving the occurrence rid to to, the new anchor as
// written in the zone toLoc, moves the references to later occurrences, see
// shiftBetween (FR-17).
func (s *todoSeries) refShift(rid time.Time, to dateValue, toLoc *time.Location) func(dateValue) dateValue {
	return s.shiftBetween(s.event(rid), to, toLoc)
}

// shiftBetween returns how a move from `from` to `to` moves the values of
// the series s, or nil when they stay (FR-17): in the wall clock of the
// series, as the rule's instances move, by whole periods too. A monthly or
// yearly interval rule moves them by its calendar months and then days,
// whose instances keep their day of the month; any other rule by its
// calendar days, where a weekly rule on fixed days rotates its days with
// them (see seriesShift, which lets any other rule on fixed days move within
// the day only).
//
// A move between a date and a time moves them by its change in date only,
// from from's date to to's, each in its own zone: the series' for a time of
// the series. They keep their value type, which retypeRefs changes
// afterwards, setting the time of day.
//
// A moved time lands on its moved wall clock in toLoc, the series' zone or,
// on a zone change, the one the series moves into, see wallMove (FR-18):
// from's wall clock is read in the series' zone, to's in toLoc. It is nil
// for no change of date or clock time, also where the zone changes.
func (s *todoSeries) shiftBetween(from, to dateValue, toLoc *time.Location) func(dateValue) dateValue {
	months, days, secs := s.wallDistance(from, to)
	if months == 0 && days == 0 && secs == 0 {
		return nil
	}
	return s.wallMove(months, days, secs, toLoc)
}

// wallDistance returns the distance from `from` to `to`, each on the wall
// clock of its own zone, as shiftBetween moves the values of the series s
// by it, see wallSteps (FR-17, FR-18): with the change in the time of day
// where both are of one value type, else by days alone.
func (s *todoSeries) wallDistance(from, to dateValue) (months, days, secs int) {
	return wallSteps(s.rrule, from.wallIn(from.loc()), to.wallIn(to.loc()), from.allDay != to.allDay)
}

// wallSteps returns the distance from the wall clock from to the wall clock
// to, each read as UTC, by which a move of a series with the rule rrule
// moves its values (FR-17): a monthly or yearly rule's, whose occurrences
// keep their day of the month, in calendar months and then days, any other
// rule's in calendar days; and the change in the time of day, none with
// byDays, for a move between a date and a time, which moves them by its
// change in date only.
func wallSteps(rrule string, from, to time.Time, byDays bool) (months, days, secs int) {
	switch strings.ToUpper(rulePart(rrule, "FREQ")) {
	case "MONTHLY", "YEARLY":
		months = (to.Year()-from.Year())*12 + int(to.Month()) - int(from.Month())
		days = to.Day() - from.Day()
	default:
		days = int(civilDate(to).Sub(civilDate(from)) / (24 * time.Hour))
	}
	if !byDays {
		secs = secondOfDay(to) - secondOfDay(from)
	}
	return months, days, secs
}

// wallMove returns how a move by months, days and secs on the wall clock of
// the series s moves its values (FR-17, FR-18): a DATE by the months and
// days, a time from its wall clock in the series' zone, which can be one the
// zone skips (#8), to the moved one in toLoc, the series' zone or the one a
// zone change moves it into; with no months, days or seconds, that is the
// wall clock it keeps in toLoc.
func (s *todoSeries) wallMove(months, days, secs int, toLoc *time.Location) func(dateValue) dateValue {
	return wallMoveIn(s.anchor.loc(), months, days, secs, toLoc)
}

// wallMoveIn is wallMove on the wall clock of loc instead of the series'
// zone (FR-17, FR-18): a DATE moves by the months and days, a time from its
// wall clock in loc, which can be one loc skips (#8), to the moved one in
// toLoc.
func wallMoveIn(loc *time.Location, months, days, secs int, toLoc *time.Location) func(dateValue) dateValue {
	return func(d dateValue) dateValue {
		if d.allDay {
			day := d.t.AddDate(0, months, days)
			return dateValue{t: day, wall: day, allDay: true}
		}
		w := d.wallIn(loc)
		return atWall(time.Date(w.Year(), w.Month()+time.Month(months), w.Day()+days,
			w.Hour(), w.Minute(), w.Second()+secs, w.Nanosecond(), time.UTC), toLoc)
	}
}

// civilDate returns midnight UTC of t's date in its own location.
func civilDate(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// secondOfDay returns the wall-clock time of t in seconds since midnight.
func secondOfDay(t time.Time) int {
	return t.Hour()*3600 + t.Minute()*60 + t.Second()
}

// movedRule returns rrule for a series moved from its occurrence rid
// (FR-17): its COUNT without the before occurrences that preceded rid (see
// lowerCount); its UNTIL, from rid on, moved by shift (nil: kept), in its own
// form. An UNTIL on rid itself makes the moved occurrence the last one, and
// it stays the last wherever it moves. With toUTC, for a series a zone change
// moves into a TZID or UTC, a floating UNTIL, which Lucid reads on the
// series' wall clock, is written in UTC, at the instant of its moved wall
// clock in the new zone, as RFC 5545 section 3.3.10 wants an UNTIL next to
// such a DTSTART (see movedUntil, FR-18).
func movedRule(rrule string, before int, rid time.Time, shift func(dateValue) dateValue, toUTC bool) string {
	rrule = lowerCount(rrule, before)
	if shift == nil {
		return rrule
	}
	moved := func(d dateValue) dateValue {
		if d.t.Before(rid) {
			return d
		}
		return shift(d)
	}
	return mapRulePart(rrule, "UNTIL", func(v string) string {
		if d, err := parseDateValue(v, nil); toUTC && err == nil && d.floating {
			return moved(d).t.UTC().Format(icalDateTimeUTC)
		}
		p := ical.Prop{Value: v}
		shiftDatePropBy(&p, moved)
		return p.Value
	})
}

// lowerCount returns rrule with its COUNT lowered by the before occurrences
// that a new DTSTART leaves behind, to at least one (FR-17).
func lowerCount(rrule string, before int) string {
	return mapRulePart(rrule, "COUNT", func(v string) string {
		n, err := strconv.Atoi(v)
		if err != nil || before == 0 {
			return v
		}
		return strconv.Itoa(max(n-before, 1))
	})
}

// untilBefore reports whether rrule has an UNTIL before to; a DATE compares
// with to's date in loc (FR-17).
func untilBefore(rrule string, to time.Time, loc *time.Location) bool {
	for part := range strings.SplitSeq(rrule, ";") {
		if rulePartKey(part) != "UNTIL" {
			continue
		}
		_, v, _ := strings.Cut(part, "=")
		d, err := parseDateValue(v, nil)
		switch {
		case err != nil:
			return false
		case d.allDay:
			return d.t.Before(civilDate(to.In(loc)))
		default:
			return d.t.Before(to)
		}
	}
	return false
}

// untilAt returns rrule with its UNTIL at to, written in the UNTIL's own
// form: a DATE (to's date in loc), floating or UTC (FR-17).
func untilAt(rrule string, to time.Time, loc *time.Location) string {
	return mapRulePart(rrule, "UNTIL", func(v string) string {
		p := ical.Prop{Value: v}
		shiftDatePropBy(&p, func(d dateValue) dateValue {
			if d.allDay {
				return dateValue{t: civilDate(to.In(loc))}
			}
			return dateValue{t: to}
		})
		return p.Value
	})
}

// mapRulePart replaces the value of the part key (upper case) of rrule by
// f's result; a part f keeps is left as written.
func mapRulePart(rrule, key string, f func(string) string) string {
	parts := strings.Split(rrule, ";")
	for i, part := range parts {
		if rulePartKey(part) != key {
			continue
		}
		_, v, _ := strings.Cut(part, "=")
		if nv := f(strings.TrimSpace(v)); nv != strings.TrimSpace(v) {
			parts[i] = key + "=" + nv
		}
	}
	return strings.Join(parts, ";")
}

// refMoves is how a move of a task series moves its references (FR-17):
// ref those to its occurrences, the overrides' RECURRENCE-IDs and the
// EXDATEs (and RDATEs, which rezoneRefs rewrites), as the rule's instances
// move; own the overrides' own DTSTART and DUE, both alike, so that one
// with both keeps its own length. A nil one keeps them.
type refMoves struct{ ref, own func(dateValue) dateValue }

// movesAlike returns the refMoves of a move that moves every reference by
// shift, as a move does that leaves the series recurring from the date it
// recurred from (FR-17).
func movesAlike(shift func(dateValue) dateValue) refMoves {
	return refMoves{ref: shift, own: shift}
}

// moving reports whether m moves anything.
func (m refMoves) moving() bool { return m.ref != nil || m.own != nil }

// recursFromOther reports whether in, written as the dates of the series s,
// makes it recur from its other date (FR-16, FR-17): from a start it gains,
// where it recurred from its due, or from its due, where it loses its start
// (DTSTART = DUE, see writeSeriesDates).
func (s *todoSeries) recursFromOther(in domain.TodoInput) bool {
	return s.onDue == (in.Start != nil)
}

// ownMoves returns how a move of the series s from its instance prev, which
// makes it recur from its other date (see recursFromOther), moves its
// overrides' own DTSTART and DUE (FR-16, FR-17): both as the series' due
// moves, from prev to the new DUE of c, the master with its new dates, so
// that another app's override takes no distance nobody entered, as the one
// from the date the rule recurred from to the other would be. One with a
// DTSTART of its own keeps its own length, its start never after its due;
// one without gets none, and its due, moved alone, can lie before its
// RECURRENCE-ID, which follows the rule, as where a start is removed before
// a due that stays: Lucid reads it from that due then, see occurrenceWith.
// The distance is counted on the wall clock of the zone the series' due is
// written in, as shiftBetween counts it, and moves them from that wall
// clock to the one of the zone the new DUE is written in: a due kept, in a
// zone of its own, keeps them. A move between a date and a time moves them
// by its change in date only, on the wall clock of the due's old zone, as
// retypeRefs converts them afterwards. Where the series lacks a due before
// or after the move, they move by ref, the rule's move from the date prev
// recurred from to the new DTSTART, see refShift.
func (s *todoSeries) ownMoves(c *ical.Component, prev time.Time, ref func(dateValue) dateValue) func(dateValue) dateValue {
	to, err := parseDateProp(c.Props.Get(ical.PropDue))
	if err != nil || !s.onDue && s.dueOffset == nil {
		return ref
	}
	from := s.event(prev)
	if !s.onDue {
		from = dateValue{t: from.t.Add(*s.dueOffset).In(s.dueForm.zone()), allDay: s.dueAllDay}
	}
	read, land := from.loc(), to.loc()
	if from.allDay != to.allDay {
		land = read
	}
	months, days, secs := s.wallDistance(from, to)
	if months == 0 && days == 0 && secs == 0 && read.String() == land.String() {
		return nil
	}
	return wallMoveIn(read, months, days, secs, land)
}

// shiftRefs moves the references of the master of s in cal that moves
// reports, placed by placeRef, by m (FR-17): the RECURRENCE-ID, DTSTART and
// DUE of their overrides, by their RECURRENCE-ID, and EXDATE values.
func (s *todoSeries) shiftRefs(cal *ical.Calendar, moves func(dateValue) bool, m refMoves) {
	master := s.master
	for _, o := range cal.Children {
		if o == master || o.Name != master.Name {
			continue
		}
		if r, err := parseDateProp(o.Props.Get(ical.PropRecurrenceID)); err != nil || !moves(r) {
			continue
		}
		shiftOwnDates(o, m)
		if m.ref != nil {
			vals := o.Props[ical.PropRecurrenceID]
			for i := range vals {
				shiftDatePropBy(&vals[i], m.ref)
			}
		}
	}
	if m.ref == nil {
		return
	}
	vals := master.Props[ical.PropExceptionDates]
	for i := range vals {
		shiftDatePropBy(&vals[i], func(d dateValue) dateValue {
			if !moves(d) {
				return d
			}
			return m.ref(d)
		})
	}
}

// shiftOwnDates moves the own DTSTART and DUE of the override o by m's own,
// kept where nil (FR-17).
func shiftOwnDates(o *ical.Component, m refMoves) {
	if m.own == nil {
		return
	}
	for _, name := range []string{ical.PropDateTimeStart, ical.PropDue} {
		vals := o.Props[name]
		for i := range vals {
			shiftDatePropBy(&vals[i], m.own)
		}
	}
}

// rezoneRefs writes the references of the master of s in cal in the form f
// of a series whose zone changes, as DTSTART is written (FR-17, FR-18): the
// RECURRENCE-IDs of its overrides and its EXDATE and RDATE values, so that
// none is left in another form than DTSTART's, the mixed forms other clients
// misread (see rezoneRecurrenceRefs). Those moves reports, placed by
// placeRef, move by m, as shiftRefs moves them, their overrides' own
// DTSTART and DUE too, which keep their form; the others, which the write
// leaves in place, keep their instant, which Lucid matches them by, and
// their overrides' own dates as they are, as a completed repeat keeps them.
// With a nil m.ref none of the references moves. A DATE among them moves as
// shiftDatePropBy moves it and stays a DATE (see rezoneDateProp).
func (s *todoSeries) rezoneRefs(cal *ical.Calendar, moves func(dateValue) bool, m refMoves, f dateForm) {
	carry := func(d dateValue) dateValue {
		if m.ref != nil && moves(d) {
			return m.ref(d)
		}
		return d
	}
	master := s.master
	for _, o := range cal.Children {
		if o == master || o.Name != master.Name {
			continue
		}
		r, err := parseDateProp(o.Props.Get(ical.PropRecurrenceID))
		if err != nil {
			continue
		}
		if moves != nil && moves(r) {
			shiftOwnDates(o, m)
		}
		vals := o.Props[ical.PropRecurrenceID]
		for i := range vals {
			rezoneDateProp(cal, &vals[i], carry, carry, f)
		}
	}
	for _, name := range []string{ical.PropExceptionDates, ical.PropRecurrenceDates} {
		vals := master.Props[name]
		for i := range vals {
			rezoneDateProp(cal, &vals[i], carry, carry, f)
		}
	}
}

// retypeRefs converts the references of s into the value type of to, the
// master's DTSTART as just written, when it differs from the anchor's as
// read (FR-17), see convertRefs: a time added takes to's time of day in
// to's zone, a time removed takes the date in the zone the series was read
// in. A series read without an anchor has no value type to convert from.
func (s *todoSeries) retypeRefs(cal *ical.Calendar, to dateValue) {
	switch {
	case errors.Is(s.err, errNoAnchor), to.allDay == s.anchor.allDay:
	case to.allDay:
		s.convertRefs(cal, true, 0, s.anchor.loc(), to.form())
	default:
		s.convertRefs(cal, false, time.Duration(secondOfDay(to.wallIn(to.loc())))*time.Second, to.loc(), to.form())
	}
}

// convertRefs rewrites UNTIL, EXDATE, the overrides' RECURRENCE-ID and their
// own DTSTART/DUE of master into the value type of the new anchor (FR-17):
// DATE → DATE-TIME at the new anchor's time of day in the series' zone (UNTIL
// in UTC, the rest in the series' form); DATE-TIME → DATE as the date in the
// series' zone.
//
// loc is the series' zone: the new anchor's for DATE-TIME, the one the
// series was read in for DATE; f is the new anchor's form, and a floating
// one gets a floating UNTIL, as RFC 5545 3.3.10 wants. A reference already
// of the new value type stays as written, unless it shares an EXDATE with
// one that is not (see retypeDateProp), or it stood for a date: in an
// all-day series, a DATE-TIME EXDATE and the RECURRENCE-ID of an override of
// that value type stand for the repeat on their date as written (A-11), so
// with a time they take the new anchor's time of day on that date, as the
// repeat does. An override hidden behind one of the anchor's value type for
// the same repeat (see newTodoSeries) keeps its RECURRENCE-ID: it would hold
// that repeat too.
func (s *todoSeries) convertRefs(cal *ical.Calendar, toAllDay bool, timeOfDay time.Duration, loc *time.Location, f dateForm) {
	c := s.master
	// The overrides that stand for the repeat on their date (A-11).
	dated := map[*ical.Component]bool{}
	for _, o := range s.overrides {
		if !o.day.IsZero() {
			dated[o.c] = true
		}
	}
	conv := func(d dateValue) dateValue {
		if toAllDay {
			day := civilDate(d.wallIn(loc))
			return dateValue{t: day, wall: day, allDay: true}
		}
		// A DATE is midnight UTC of its day; the time of day is on the wall
		// clock, also on a day the zone changes its offset, and written so
		// where the zone skips it (#8).
		y, m, day := d.t.Date()
		return atWall(time.Date(y, m, day, 0, 0, int(timeOfDay/time.Second), 0, time.UTC), loc)
	}
	if p := c.Props.Get(ical.PropRecurrenceRule); p != nil {
		p.Value = mapRulePart(p.Value, "UNTIL", func(v string) string {
			d, err := parseDateValue(v, nil)
			switch {
			case err != nil || d.allDay == toAllDay:
				return v
			case toAllDay:
				return conv(d).t.Format(icalDate)
			case f.floating:
				return conv(d).t.UTC().Format(icalDateTime)
			default:
				return conv(d).t.UTC().Format(icalDateTimeUTC)
			}
		})
	}
	exdates := c.Props[ical.PropExceptionDates]
	for i := range exdates {
		retypeDateProp(cal, &exdates[i], toAllDay, !toAllDay, f, conv)
	}
	for _, o := range cal.Children {
		if o == c || o.Name != c.Name {
			continue
		}
		for _, name := range []string{ical.PropRecurrenceID, ical.PropDateTimeStart, ical.PropDue} {
			all := !toAllDay && name == ical.PropRecurrenceID && dated[o]
			vals := o.Props[name]
			for i := range vals {
				retypeDateProp(cal, &vals[i], toAllDay, all, f, conv)
			}
		}
	}
}

// retypeDateProp rewrites the date property p in the form f when one of its
// values is not of the value type toAllDay, or for all (FR-17): such values,
// or all of them, by conv, the others at their own instant, on the wall clock
// they are written with where f writes them in its zone (#8). Its parameters
// other than VALUE and TZID stay; one that cannot be read stays as written.
func retypeDateProp(cal *ical.Calendar, p *ical.Prop, toAllDay, all bool, f dateForm, conv func(dateValue) dateValue) {
	converts := func(d dateValue) bool { return all || d.allDay != toAllDay }
	dvs, err := parseDateList(p)
	if err != nil || !slices.ContainsFunc(dvs, converts) {
		return
	}
	var np *ical.Prop
	vals := make([]string, len(dvs))
	for i, d := range dvs {
		v := d
		if converts(d) {
			v = conv(d)
		}
		np = seriesValueProp(cal, p.Name, v, f)
		vals[i] = np.Value
	}
	if p.Params == nil {
		p.Params = ical.Params{}
	}
	for _, k := range []string{ical.ParamValue, ical.ParamTimezoneID} {
		if v, ok := np.Params[k]; ok {
			p.Params[k] = v
		} else {
			p.Params.Del(k)
		}
	}
	p.Value = strings.Join(vals, ",")
}

// dropOverrides removes the overrides of master from cal whose
// RECURRENCE-ID drop reports (FR-17).
func dropOverrides(cal *ical.Calendar, master *ical.Component, drop func(rid dateValue) bool) {
	cal.Children = slices.DeleteFunc(cal.Children, func(o *ical.Component) bool {
		if o == master || o.Name != master.Name {
			return false
		}
		rid, err := parseDateProp(o.Props.Get(ical.PropRecurrenceID))
		return err == nil && drop(rid)
	})
}

// dropOccurrence removes the overrides of the occurrence occ of master from
// cal (FR-17): those at occ's instant, and the one it was read with, whose
// RECURRENCE-ID can be of the other value type (A-11).
func dropOccurrence(cal *ical.Calendar, master *ical.Component, occ todoOcc) {
	dropOverrides(cal, master, func(rid dateValue) bool { return rid.t.Equal(occ.rid) })
	if occ.override != nil {
		cal.Children = slices.DeleteFunc(cal.Children, func(o *ical.Component) bool { return o == occ.override })
	}
}

// ruleEnd returns the last occurrence of the rule of s, counted as walk
// counts them (see ruleIterator), so an anchor off the rule is one of a
// COUNT; that is the anchor when the rule yields nothing after it. It fails
// for a rule that does not end within maxRRuleIterations (FR-17).
func (s *todoSeries) ruleEnd() (time.Time, error) {
	next, err := s.ruleIterator()
	if err != nil {
		return time.Time{}, err
	}
	var last time.Time
	for range maxRRuleIterations {
		t, ok := next()
		if !ok {
			return last, nil
		}
		last = t
	}
	return time.Time{}, errRRuleCap
}

// hasRulePart reports whether rrule has a part named key (upper case).
func hasRulePart(rrule, key string) bool {
	for part := range strings.SplitSeq(rrule, ";") {
		if rulePartKey(part) == key {
			return true
		}
	}
	return false
}

// countToUntil replaces the COUNT of rrule by an UNTIL at last, the final
// occurrence, so that the rule keeps its end when DTSTART rolls forward or
// leaves the rule (FR-17). UNTIL follows DTSTART's form f (RFC 5545
// 3.3.10): a DATE for an all-day series, floating for a floating one, UTC
// otherwise. For a TZID Lucid cannot resolve, last would be the wall clock
// read as UTC, so callers keep the COUNT then (see zoneKnown). An UNTIL next
// to the COUNT (not allowed by RFC 5545) is replaced too. A rule without
// COUNT is returned unchanged.
func countToUntil(rrule string, last time.Time, f dateForm) string {
	if !hasRulePart(rrule, "COUNT") {
		return rrule
	}
	return withEnd(rrule, "UNTIL="+untilValue(last, f))
}

// endAt returns rrule ending at to, the new DTSTART as written of a series
// moved at its last occurrence, so that the moved occurrence stays its only
// one and no instance of the rule comes back on its old day (FR-17): an
// UNTIL at to in the form DTSTART's needs (see untilValue) takes the place
// of its COUNT and UNTIL. In a zone Lucid cannot resolve (see knownZone)
// that UNTIL would be off by the zone's offset, so the rule ends with
// COUNT=1 instead, DTSTART being its first occurrence.
func endAt(rrule string, to dateValue) string {
	if !knownZone(to) {
		return withEnd(rrule, "COUNT=1")
	}
	return withEnd(rrule, "UNTIL="+untilValue(to.t, to.form()))
}

// untilValue returns the UNTIL value at t for a DTSTART written in the form
// f, as RFC 5545 3.3.10 wants it: a DATE for an all-day series, floating for
// a floating one, UTC otherwise (FR-17).
func untilValue(t time.Time, f dateForm) string {
	switch {
	case f.allDay:
		return t.UTC().Format(icalDate)
	case f.floating:
		return t.UTC().Format(icalDateTime)
	default:
		return t.UTC().Format(icalDateTimeUTC)
	}
}

// withEnd returns rrule with its COUNT and UNTIL replaced by end, a rule
// part such as "COUNT=1", written where the first of them was, else last
// (FR-17).
func withEnd(rrule, end string) string {
	var out []string
	placed := false
	for part := range strings.SplitSeq(rrule, ";") {
		switch rulePartKey(part) {
		case "COUNT", "UNTIL":
			if !placed {
				out, placed = append(out, end), true
			}
		default:
			out = append(out, part)
		}
	}
	if !placed {
		out = append(out, end)
	}
	return strings.Join(out, ";")
}

// setSeriesDate writes the date property name of c in the form f (FR-17):
//   - a DATE when f.allDay;
//   - with f.param as TZID, verbatim, when set: the wall clock in the zone
//     it resolves to, else the wall clock it was read with (as UTC);
//   - with f.tzid as TZID, for a zone of Lucid's choosing (a new rule) or
//     one a write names, unless it resolves to UTC;
//   - floating (a wall clock without "Z") when f.floating;
//   - else in UTC.
//
// A TZID gets a VTIMEZONE in cal unless one with that TZID exists, Lucid
// cannot resolve it, or cal is nil (see entryCalendar), also one that
// resolves to UTC, such as Etc/UTC, as RFC 5545 section 3.2.19 asks one for
// each TZID (FR-18). A nil t removes the property.
func setSeriesDate(cal *ical.Calendar, c *ical.Component, name string, t *time.Time, f dateForm) {
	if t == nil {
		c.Props.Del(name)
		return
	}
	c.Props.Set(seriesDateProp(cal, name, *t, f))
}

// seriesDateProp returns the date property name at t in the form f, see
// setSeriesDate, which also says when it adds a VTIMEZONE to cal (FR-17).
func seriesDateProp(cal *ical.Calendar, name string, t time.Time, f dateForm) *ical.Prop {
	return seriesValueProp(cal, name, dateValue{t: t}, f)
}

// seriesValueProp is seriesDateProp for the value d: a local DATE-TIME takes
// d's wall clock in the zone it is written in, which can be one the zone
// skips (see wallIn, #8, FR-17, FR-18).
func seriesValueProp(cal *ical.Calendar, name string, d dateValue, f dateForm) *ical.Prop {
	tzid := cmp.Or(f.param, f.tzid)
	var loc *time.Location
	if tzid != "" {
		loc = loadLocation(tzid)
	}
	switch {
	case f.allDay:
		return newDateProp(name, d.t, true, nil)
	case f.param != "" || (loc != nil && loc != time.UTC):
		wall := d.wallIn(time.UTC)
		if loc != nil {
			wall = d.wallIn(loc)
		}
		p := ical.NewProp(name)
		p.Params.Set(ical.ParamTimezoneID, tzid)
		p.Value = wall.Truncate(time.Second).Format(icalDateTime)
		if cal != nil && loc != nil {
			ensureVTimezoneAs(cal, tzid, loc, wall.Year())
		}
		return p
	case f.floating:
		p := ical.NewProp(name)
		p.Value = d.wallIn(time.UTC).Truncate(time.Second).Format(icalDateTime)
		return p
	default:
		return newDateProp(name, d.t, false, nil)
	}
}

// storedForms returns the forms DTSTART and DUE of c are written in, each
// standing in for the other when missing; ok is false when c has neither
// (FR-17).
func storedForms(c *ical.Component) (start, due dateForm, ok bool) {
	s, startErr := parseDateProp(c.Props.Get(ical.PropDateTimeStart))
	d, dueErr := parseDateProp(c.Props.Get(ical.PropDue))
	switch {
	case startErr == nil && dueErr == nil:
		return s.form(), d.form(), true
	case startErr == nil:
		return s.form(), s.form(), true
	case dueErr == nil:
		return d.form(), d.form(), true
	}
	return dateForm{}, dateForm{}, false
}

// writeSeriesDates writes the start and due of in as DTSTART and DUE of the
// recurring todo c (FR-10, FR-17). Without a start, DTSTART = DUE, as RFC
// 5545 wants DTSTART with RRULE; DUE replaces a DURATION. Each keeps the form
// c writes it in, also for a new rule and a todo that did not recur yet,
// unless in names a zone for it, see seriesStart and todoForms (FR-18). at,
// if set, is in's start, else its due, at the wall clock it is written with,
// which can be one its zone skips (see enteredAt and datesOn, #8).
func writeSeriesDates(cal *ical.Calendar, c *ical.Component, in domain.TodoInput, at *dateValue) {
	start, startForm := seriesStart(c, in)
	_, dueForm := todoForms(c, in)
	if at != nil && start != nil {
		c.Props.Set(seriesValueProp(cal, ical.PropDateTimeStart, *at, startForm))
	} else {
		setSeriesDate(cal, c, ical.PropDateTimeStart, start, startForm)
	}
	if at != nil && in.Start == nil && in.Due != nil {
		c.Props.Set(seriesValueProp(cal, ical.PropDue, *at, dueForm))
	} else {
		setSeriesDate(cal, c, ical.PropDue, in.Due, dueForm)
	}
	c.Props.Del(ical.PropDuration)
}

// seriesStart returns the DTSTART writeSeriesDates writes for in on the
// recurring todo c, in's start, else its due, nil if neither, and the form
// it writes it in (FR-17, FR-18): the one c writes its anchor in, DTSTART,
// else DUE, unless in.Timezone names a zone (see formFor), a DATE for a date
// and UTC for a date given a time without a zone (see dateForm.ofType).
func seriesStart(c *ical.Component, in domain.TodoInput) (*time.Time, dateForm) {
	startForm, _, _ := storedForms(c)
	start, allDay := in.Start, in.StartAllDay
	if start == nil {
		start, allDay = in.Due, in.DueAllDay
	}
	return start, formFor(in.Timezone, startForm).ofType(allDay)
}

// seriesZones is where a write of a task series puts its timed dates, see
// zonesFor (FR-17, FR-18).
type seriesZones struct {
	start, due dateForm // the forms of the master's DTSTART and DUE
	// rezone tells a zone change of the anchor: a zone the write names that
	// differs from the anchor's form (see sameZoneForm), which moves the
	// series into to by its wall clock.
	rezone bool
	to     *time.Location // the series' zone, or the one it moves into
}

// zonesFor returns the seriesZones of a write in of the timed series s
// (FR-17, FR-18): its DTSTART (else DUE) and DUE stay in their forms unless
// in names other zones for them, see zoneChangeOf. Another anchor zone is a
// zone change, which moves the series into it; one named for the due alone
// changes DUE's form only. An all-day series, or one moved between dates and
// times, has none: its dates convert instead (see retypeRefs).
func (s *todoSeries) zonesFor(in domain.TodoInput) seriesZones {
	c := zoneChangeOf(s.startForm, s.dueForm, in)
	z := seriesZones{start: s.startForm, due: s.dueForm, to: s.anchor.loc()}
	if c.startMoves {
		z.start, z.rezone, z.to = c.start, true, c.start.zone()
	}
	if c.dueMoves {
		z.due = c.due
	}
	return z
}

// rezoneDue writes the due of the series s in cal in the form due at the
// instant it has, for a write that names another zone for the due alone and
// moves nothing (FR-17, FR-18): DUE, or a DURATION as DUE at its distance
// from DTSTART, as RFC 5545 allows only one of them. A series anchored on
// DUE gets DTSTART = DUE first, in the form DUE has, as RFC 5545 wants
// DTSTART with RRULE and as a move writes it: it recurs where it did. The
// overrides keep their own dates.
func (s *todoSeries) rezoneDue(cal *ical.Calendar, due dateForm) {
	c := s.master
	at, err := parseDateProp(c.Props.Get(ical.PropDue))
	if err != nil {
		if s.dueOffset == nil || s.onDue {
			return
		}
		at = dateValue{t: s.anchor.t.Add(*s.dueOffset)}
	}
	if at.allDay {
		return
	}
	if s.onDue {
		start := cloneProps(c.Props[ical.PropDue][:1])[0]
		start.Name = ical.PropDateTimeStart
		c.Props.Set(&start)
	}
	c.Props.Set(seriesValueProp(cal, ical.PropDue, at, due))
	c.Props.Del(ical.PropDuration)
}

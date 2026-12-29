package caldav

import (
	"cmp"
	"context"
	"crypto/rand"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-ical"
	"github.com/teambition/rrule-go"

	"github.com/tbckr/lucid/internal/diag"
	"github.com/tbckr/lucid/internal/domain"
)

// Bounds for recurrence expansion (PRD risk 1: expensive infinite series).
const (
	// maxInstancesPerSeries caps the occurrences returned per series and window.
	maxInstancesPerSeries = 1000
	// maxRRuleIterations caps the RRULE iterations per series, including
	// those before the window.
	maxRRuleIterations = 100_000
)

// ListEvents implements domain.CalendarService.
func (s *service) ListEvents(ctx context.Context, calendarID string, start, end time.Time) ([]domain.Event, error) {
	if s.err != nil {
		return nil, s.err
	}
	calPath, err := s.p.ids.decodeCalendarID(s.homePath, calendarID)
	if err != nil {
		return nil, err
	}
	if !end.After(start) {
		return nil, &domain.ValidationError{Msg: "end must be after start"}
	}
	objs, err := s.objects(ctx, calPath, ical.CompEvent)
	if err != nil {
		return nil, err
	}
	events := []domain.Event{}
	for _, o := range objs {
		evs, err := expandObject(o, s.ref(o.path, calendarID), start, end)
		if err != nil {
			// The event stays out of the listing, or is shown as far as it can be.
			s.objectProblem(ctx, diag.ProblemInvalidObject, o.path, encodeForSkeleton(o.cal), err)
		}
		events = append(events, evs...)
	}
	slices.SortFunc(events, func(a, b domain.Event) int {
		return cmp.Or(a.Start.Compare(b.Start), cmp.Compare(a.Key, b.Key))
	})
	return events, nil
}

// timing is the parsed start and duration of a VEVENT, and the form its end
// is written in: DTEND's, else, for an event with a DURATION or neither,
// DTSTART's (FR-18).
type timing struct {
	start dateValue
	end   dateForm
	dur   span
}

func parseTiming(c *ical.Component) (timing, error) {
	st, err := parseDateProp(c.Props.Get(ical.PropDateTimeStart))
	if err != nil {
		return timing{}, fmt.Errorf("DTSTART: %w", err)
	}
	tm := timing{start: st, end: st.form()}
	switch {
	case c.Props.Get(ical.PropDateTimeEnd) != nil:
		en, err := parseDateProp(c.Props.Get(ical.PropDateTimeEnd))
		if err != nil {
			return timing{}, fmt.Errorf("DTEND: %w", err)
		}
		tm.end = en.form()
		if st.allDay && en.allDay {
			tm.dur.days = int(en.t.Sub(st.t).Round(24*time.Hour) / (24 * time.Hour))
		} else {
			tm.dur.exact = en.t.Sub(st.t)
		}
	case c.Props.Get(ical.PropDuration) != nil:
		d, err := parseDuration(c.Props.Get(ical.PropDuration).Value)
		if err != nil {
			return timing{}, fmt.Errorf("DURATION: %w", err)
		}
		tm.dur = d
	case st.allDay:
		tm.dur.days = 1
	}
	if tm.dur.days < 0 || tm.dur.exact < 0 {
		tm.dur = span{}
		if st.allDay {
			tm.dur.days = 1
		}
	}
	return tm, nil
}

// baseEvent fills the fields shared by all occurrences of a component.
func baseEvent(o calObject, ref objRef, c *ical.Component) domain.Event {
	return domain.Event{
		ID:          ref.id,
		Key:         ref.id,
		CalendarID:  ref.calendarID,
		UID:         text(c.Props, ical.PropUID),
		ETag:        o.etag,
		Title:       text(c.Props, ical.PropSummary),
		Description: text(c.Props, ical.PropDescription),
		Location:    text(c.Props, ical.PropLocation),
		Color:       itemColor(text(c.Props, ical.PropColor)),
		RRule:       rruleString(c),
	}
}

func rruleString(c *ical.Component) string {
	if p := c.Props.Get(ical.PropRecurrenceRule); p != nil {
		return strings.TrimSpace(p.Value)
	}
	return ""
}

func isRecurring(c *ical.Component) bool {
	return c.Props.Get(ical.PropRecurrenceRule) != nil || c.Props.Get(ical.PropRecurrenceDates) != nil
}

// at returns ev placed at occStart with the given timing.
func at(ev domain.Event, tm timing, occStart time.Time) domain.Event {
	occStart = occStart.In(tm.start.loc())
	ev.Start = occStart.UTC()
	ev.End = tm.dur.addTo(occStart).UTC()
	ev.AllDay = tm.start.allDay
	ev.Timezone = tm.start.tzid
	ev.EndTimezone = tm.end.tzid
	return ev
}

// asOccurrence marks ev as the occurrence with the given recurrence ID.
func asOccurrence(ev domain.Event, rid time.Time) domain.Event {
	rid = rid.UTC()
	ev.Recurring = true
	ev.RecurrenceID = &rid
	ev.Key = ev.ID + "@" + rid.Format(time.RFC3339)
	return ev
}

func overlaps(ev domain.Event, from, to time.Time) bool {
	if !ev.End.After(ev.Start) {
		return !ev.Start.Before(from) && ev.Start.Before(to)
	}
	return ev.Start.Before(to) && ev.End.After(from)
}

// expandObject returns all occurrences of the events in o overlapping
// [from, to).
func expandObject(o calObject, ref objRef, from, to time.Time) ([]domain.Event, error) {
	var master *ical.Component
	var orphans []*ical.Component
	for _, c := range o.cal.Children {
		if c.Name != ical.CompEvent {
			continue
		}
		if c.Props.Get(ical.PropRecurrenceID) != nil {
			orphans = append(orphans, c)
			continue
		}
		if master == nil {
			master = c
		}
	}
	if master == nil {
		// Only overridden instances (e.g. a single invitation): show them as-is.
		var out []domain.Event
		attendees := hasAttendees(o.cal, ical.CompEvent)
		for _, c := range orphans {
			tm, err := parseTiming(c)
			if err != nil {
				return out, err
			}
			ev := at(baseEvent(o, ref, c), tm, tm.start.t)
			ev.HasAttendees = attendees
			if rid, err := parseDateProp(c.Props.Get(ical.PropRecurrenceID)); err == nil {
				t := rid.t.UTC()
				ev.RecurrenceID = &t
			}
			if overlaps(ev, from, to) {
				out = append(out, ev)
			}
		}
		return out, nil
	}

	tm, err := parseTiming(master)
	if err != nil {
		return nil, err
	}
	base := baseEvent(o, ref, master)
	// Judged on the whole resource, once, for each of its events (FR-17).
	base.HasAttendees = hasAttendees(o.cal, ical.CompEvent)
	if !isRecurring(master) {
		ev := at(base, tm, tm.start.t)
		if overlaps(ev, from, to) {
			return []domain.Event{ev}, nil
		}
		return nil, nil
	}

	overrides := recurrenceOverrides(o.cal, master)
	exdates := exceptionDates(master)

	occs, err := expandSeries(master, tm.start, from.Add(-tm.dur.approx()), to)
	var out []domain.Event
	for _, occ := range occs {
		if exdates[occ.Unix()] || overrides[occ.Unix()] != nil {
			continue
		}
		ev := asOccurrence(at(base, tm, occ), occ)
		if overlaps(ev, from, to) {
			out = append(out, ev)
		}
	}
	for ridUnix, c := range overrides {
		if exdates[ridUnix] || isCancelled(c) {
			continue
		}
		rid := time.Unix(ridUnix, 0)
		otm, oerr := parseTiming(c)
		if oerr != nil {
			otm = instanceTiming(tm, rid)
		}
		ev := base
		ev.Title = textOr(c.Props, ical.PropSummary, base.Title)
		ev.Description = textOr(c.Props, ical.PropDescription, base.Description)
		ev.Location = textOr(c.Props, ical.PropLocation, base.Location)
		ev.Color = overrideColor(c, base.Color)
		ev.Modified = overrideModified(c, otm, rid, master, tm)
		ev.Override = true
		ev = asOccurrence(at(ev, otm, otm.start.t), rid)
		// The series' zones, which its rule recurs in and a move of it is
		// judged in, also for an exception another client wrote in others
		// (#6, FR-17, FR-18).
		ev.Timezone, ev.EndTimezone = tm.start.tzid, tm.end.tzid
		if overlaps(ev, from, to) {
			out = append(out, ev)
		}
	}
	if len(out) > 0 {
		// Looked up once for the series, not for each occurrence (FR-17).
		first := firstOccurrence(o.cal, master, tm)
		for i := range out {
			out[i].First = out[i].RecurrenceID.Equal(first)
		}
	}
	return out, err
}

// exceptionDates returns the instants of the EXDATEs of the series master, as
// Unix seconds. An EXDATE property that cannot be read is left out (FR-17).
func exceptionDates(master *ical.Component) map[int64]bool {
	exdates := map[int64]bool{}
	for _, p := range master.Props.Values(ical.PropExceptionDates) {
		dvs, err := parseDateList(&p)
		if err != nil {
			continue
		}
		for _, d := range dvs {
			exdates[d.t.Unix()] = true
		}
	}
	return exdates
}

// recurrenceOverrides returns the events of cal that override an occurrence
// of the series master, by the instant of their RECURRENCE-ID as Unix
// seconds. An override whose RECURRENCE-ID cannot be read is left out, and of
// two for the same instant the later wins (FR-17).
func recurrenceOverrides(cal *ical.Calendar, master *ical.Component) map[int64]*ical.Component {
	overrides := map[int64]*ical.Component{}
	for _, c := range cal.Children {
		if c == master || c.Name != master.Name || c.Props.Get(ical.PropRecurrenceID) == nil {
			continue
		}
		if rid, err := parseDateProp(c.Props.Get(ical.PropRecurrenceID)); err == nil {
			overrides[rid.t.Unix()] = c
		}
	}
	return overrides
}

// isCancelled reports whether the override c has STATUS:CANCELLED, which
// ListEvents shows as no event, like an EXDATE (FR-17).
func isCancelled(c *ical.Component) bool {
	return strings.EqualFold(text(c.Props, ical.PropStatus), "CANCELLED")
}

// overrideColor returns the color of the override c: its own COLOR resolved
// by itemColor, or seriesColor, the series' resolved color, where it has none
// or none it can read (FR-06, FR-17).
func overrideColor(c *ical.Component, seriesColor string) string {
	if own := itemColor(text(c.Props, ical.PropColor)); own != "" {
		return own
	}
	return seriesColor
}

// overlaysProp reports whether ov's property name replaces master's where
// layOver and cloneOccurrence lay the override ov over its series master to
// make the occurrence an item of its own (FR-06, FR-17). Every property
// does but in one case: a COLOR of ov that itemColor cannot read, where it
// can read master's. ov was then shown in the series' color (see
// overrideColor), so the item keeps master's COLOR and does not jump to its
// calendar's color. Where master has no COLOR itemColor can read either, ov
// was shown in its calendar's color, as the item is with either value, so
// the item keeps ov's as written, for the clients that read it.
func overlaysProp(master, ov *ical.Component, name string) bool {
	return name != ical.PropColor || itemColor(text(ov.Props, ical.PropColor)) != "" ||
		itemColor(text(master.Props, ical.PropColor)) == ""
}

// overrideModified reports whether an override visibly changes its
// occurrence from what the series would otherwise give: a start that differs
// from rid, a different duration or all-day flag, or an effective title,
// location, description or color that differs from the master's. Invisible
// differences, such as PARTSTAT or an added VALARM, do not count (FR-06,
// FR-17).
func overrideModified(c *ical.Component, otm timing, rid time.Time, master *ical.Component, tm timing) bool {
	switch {
	case !otm.start.t.Equal(rid):
		return true
	case otm.dur != tm.dur:
		return true
	case otm.start.allDay != tm.start.allDay:
		return true
	}
	masterTitle := text(master.Props, ical.PropSummary)
	masterLocation := text(master.Props, ical.PropLocation)
	masterDescription := text(master.Props, ical.PropDescription)
	masterColor := itemColor(text(master.Props, ical.PropColor))
	return textOr(c.Props, ical.PropSummary, masterTitle) != masterTitle ||
		textOr(c.Props, ical.PropLocation, masterLocation) != masterLocation ||
		textOr(c.Props, ical.PropDescription, masterDescription) != masterDescription ||
		overrideColor(c, masterColor) != masterColor
}

// expandSeries returns the start times of the series in [from, to): DTSTART
// and the RRULE instances after it, counted as ruleInstances does, and
// RDATEs, in the series' location, sorted and unique.
func expandSeries(c *ical.Component, st dateValue, from, to time.Time) ([]time.Time, error) {
	loc := st.loc()
	var out []time.Time
	seen := map[int64]bool{}
	add := func(t time.Time) {
		if !t.Before(from) && t.Before(to) && len(out) < maxInstancesPerSeries && !seen[t.Unix()] {
			seen[t.Unix()] = true
			out = append(out, t.In(loc))
		}
	}

	next, err := ruleInstances(rruleString(c), st)
	if err != nil {
		add(st.t)
	} else {
		for range maxRRuleIterations {
			ev, ok := next()
			if !ok || !ev.t.Before(to) || len(out) >= maxInstancesPerSeries {
				break
			}
			add(ev.t)
		}
	}
	for _, p := range c.Props.Values(ical.PropRecurrenceDates) {
		dvs, perr := parseDateList(&p)
		if perr != nil {
			continue
		}
		for _, d := range dvs {
			add(d.t)
		}
	}
	slices.SortFunc(out, time.Time.Compare)
	return out, err
}

// ruleInstances returns an iterator over the occurrences of a series from
// DTSTART start with the RRULE value rule ("" for none), in order: start,
// then the rule's instances after it (FR-17). DTSTART is the first occurrence
// also where the rule does not match it, and it counts against a COUNT (RFC
// 5545 3.3.10), so a COUNT rule yields COUNT occurrences in all. rrule-go
// leaves such a DTSTART out and yields COUNT instances besides it, so after
// it at most COUNT − 1 follow. A series without a rule yields start only.
//
// The rule recurs on start's wall clock: rrule-go runs on that clock read as
// UTC, which no daylight-saving change moves, and each event is the instant
// zoned reads its wall clock as, also one the zone skips, which is kept,
// counted and shows an hour later (RFC 5545 3.3.10 as erratum 4271 corrects
// it). In start's zone, rrule-go would build them with time.Date, which reads
// such a time one way east of UTC and the other west of it, and a DTSTART at
// a skipped time would put every event an hour off. UNTIL bounds the events
// by instant: one in UTC as it is, any other read on the series' wall clock
// as zoned reads it. Each event comes with its wall clock and start's form
// (#8, FR-18).
func ruleInstances(rule string, start dateValue) (next func() (dateValue, bool), err error) {
	loc := start.loc()
	dtstart := start.wallIn(loc)
	event := func(w time.Time) dateValue {
		ev := atWall(w, loc)
		ev.allDay, ev.tzid, ev.param, ev.floating = start.allDay, start.tzid, start.param, start.floating
		return ev
	}
	var ruleNext func() (time.Time, bool)
	var until time.Time // the last instant an event may have; zero: none
	left := -1          // instances still allowed after dtstart; < 0: no COUNT
	if rule != "" {
		opt, err := rrule.StrToROptionInLocation(rule, time.UTC)
		if err != nil {
			return nil, fmt.Errorf("invalid RRULE: %w", err)
		}
		if !opt.Until.IsZero() {
			until = opt.Until
			if !strings.HasSuffix(strings.ToUpper(rulePart(rule, "UNTIL")), "Z") {
				until = zoned(opt.Until, loc)
			}
			opt.Until = time.Time{}
		}
		opt.Dtstart = dtstart
		r, err := rrule.NewRRule(*opt)
		if err != nil {
			return nil, fmt.Errorf("invalid RRULE: %w", err)
		}
		ruleNext = r.Iterator()
		if n := r.OrigOptions.Count; n > 0 {
			left = n - 1
		}
	}
	started := false
	return func() (dateValue, bool) {
		if !started {
			started = true
			return event(dtstart), true
		}
		if ruleNext == nil || left == 0 {
			return dateValue{}, false
		}
		w, ok := ruleNext()
		if ok && w.Equal(dtstart) { // the rule's first instance: DTSTART on the rule
			w, ok = ruleNext()
		}
		var ev dateValue
		if ok {
			ev = event(w)
		}
		if !ok || !until.IsZero() && ev.t.After(until) {
			ruleNext = nil
			return dateValue{}, false
		}
		if left > 0 {
			left--
		}
		return ev, true
	}, nil
}

// ruleEvent returns the event of the series from DTSTART start with the RRULE
// value rule at the instant t, as ruleInstances yields it: with the wall clock
// its rule gives it, also one its zone skips, where it shows an hour later,
// so that Lucid writes it, and moves the series from it, at the series' time
// (#8, FR-17). An instant that is no event of the rule, such as an RDATE or an
// override off it, or one of a rule Lucid cannot read, is t on its own wall
// clock, in start's zone and form.
func ruleEvent(rule string, start dateValue, t time.Time) dateValue {
	if next, err := ruleInstances(rule, start); err == nil {
		for range maxRRuleIterations {
			ev, ok := next()
			if !ok || ev.t.After(t) {
				break
			}
			if ev.t.Equal(t) {
				return ev
			}
		}
	}
	return dateValue{t: t.In(start.loc()), allDay: start.allDay, tzid: start.tzid, param: start.param, floating: start.floating}
}

// normalizeEventInput validates in and returns the normalized RRULE.
func normalizeEventInput(in domain.EventInput) (string, error) {
	if err := in.Validate(); err != nil {
		return "", err
	}
	return normalizeRRule(in.RRule, in.Start.UTC())
}

// trimRRule strips surrounding space and an "RRULE:" prefix from raw.
func trimRRule(raw string) string {
	rr := strings.TrimSpace(raw)
	if len(rr) >= 6 && strings.EqualFold(rr[:6], "RRULE:") {
		rr = strings.TrimSpace(rr[6:])
	}
	return rr
}

// normalizeRRule strips "RRULE:", rejects line breaks and validates the rule
// against dtstart; "" stays "" (FR-17).
func normalizeRRule(raw string, dtstart time.Time) (string, error) {
	rr := trimRRule(raw)
	if rr == "" {
		return "", nil
	}
	if strings.ContainsAny(rr, "\r\n") {
		return "", &domain.ValidationError{Msg: "invalid rrule"}
	}
	if _, err := ruleInstances(rr, dateValue{t: dtstart}); err != nil {
		return "", &domain.ValidationError{Msg: "invalid rrule"}
	}
	return rr, nil
}

// CreateEvent implements domain.CalendarService.
func (s *service) CreateEvent(ctx context.Context, calendarID string, in domain.EventInput) (domain.Event, error) {
	if s.err != nil {
		return domain.Event{}, s.err
	}
	calPath, err := s.p.ids.decodeCalendarID(s.homePath, calendarID)
	if err != nil {
		return domain.Event{}, err
	}
	rr, err := normalizeEventInput(in)
	if err != nil {
		return domain.Event{}, err
	}
	if err := s.checkWritable(ctx, calPath, ical.CompEvent); err != nil {
		return domain.Event{}, err
	}

	now := s.p.now().UTC()
	uid := newUID()
	cal := newCalendar()
	ev := newComponent(ical.CompEvent, uid, now)
	cal.Children = append(cal.Children, ev)
	// Without a zone sent, a new event is in UTC (FR-18).
	startForm := formFor(in.Timezone, dateForm{})
	applyEventFields(cal, ev, in, rr, in.Start, in.End, startForm, endFormFor(in.EndTimezone, in.Timezone, startForm))

	o := calObject{path: objectPath(calPath, uid+".ics"), cal: cal}
	o.etag, err = s.putObject(ctx, o.path, cal, "", true)
	s.invalidate(calPath)
	if err != nil {
		return domain.Event{}, err
	}
	return eventAt(o, s.ref(o.path, calendarID), ev, nil)
}

// UpdateEvent implements domain.CalendarService. Unknown properties and
// components (alarms, attendees, X- properties) are preserved. "All events"
// from an instanceStart the series no longer shows is ErrConflict, with
// nothing written (see checkShown). The change of a series that was
// recurring before it, also one that removes the rule, returns the snapshot
// RestoreEvent undoes it with, see eventSnapshot (FR-17).
func (s *service) UpdateEvent(ctx context.Context, eventID, etag string, in domain.EventInput) (domain.Event, *domain.Snapshot, error) {
	if s.err != nil {
		return domain.Event{}, nil, s.err
	}
	objPath, calPath, err := s.p.ids.decodeObjectID(s.homePath, eventID)
	if err != nil {
		return domain.Event{}, nil, err
	}
	if err := requireETag(etag); err != nil {
		return domain.Event{}, nil, err
	}
	rr, err := normalizeEventInput(in)
	if err != nil {
		return domain.Event{}, nil, err
	}
	if err := s.checkWritable(ctx, calPath, ""); err != nil {
		return domain.Event{}, nil, err
	}
	cal, current, raw, err := s.getObject(ctx, objPath)
	if err != nil {
		return domain.Event{}, nil, err
	}
	if current != "" && current != etag {
		return domain.Event{}, nil, fmt.Errorf("%w: etag mismatch", domain.ErrConflict)
	}
	master := mainComponent(cal, ical.CompEvent)
	if master == nil {
		return domain.Event{}, nil, fmt.Errorf("%w: %w", domain.ErrNotFound, errWrongComponent)
	}
	if err := checkShown(cal, master, in.InstanceStart); err != nil {
		return domain.Event{}, nil, err
	}

	// Judged before the change, which may remove the rule.
	wasRecurring, attendees := isRecurring(master), hasAttendees(cal, ical.CompEvent)
	now := s.p.now().UTC()
	instance, moved, err := applySeriesEdit(cal, master, in, rr, now)
	if err != nil {
		return domain.Event{}, nil, err
	}
	bumpChangeProps(master, now)
	masterFirst(cal, master)

	o := calObject{path: objPath, cal: cal}
	o.etag, err = s.putObject(ctx, objPath, cal, etag, false)
	s.invalidate(calPath)
	if err != nil {
		return domain.Event{}, nil, err
	}
	var snap *domain.Snapshot
	if wasRecurring {
		snap = s.eventSnapshot(eventID, raw, o.etag, attendees)
	}
	ev, err := editedEvent(o, s.ref(objPath, s.p.ids.encode(calPath)), master, instance, moved, in)
	if err != nil {
		return domain.Event{}, nil, err
	}
	return ev, snap, nil
}

// checkShown refuses "all events" from instanceStart, if set, where the
// series master in cal no longer has that occurrence, as loadSeries checks
// it: an instance of its rule, or one with an override (FR-17, NFR-26).
// Sent from a view not reloaded since the series ended or split before it,
// with the ETag that change gave, the edit would write the view's old rule
// back, bringing deleted events back or showing those of a new series
// twice. The series changed since the view was loaded, so it is
// ErrConflict, which reloads the view, as an ETag that no longer matches
// does. A single event, and a series whose timing Lucid cannot read,
// applySeriesEdit edits as entered.
func checkShown(cal *ical.Calendar, master *ical.Component, instanceStart *time.Time) error {
	if instanceStart == nil || !isRecurring(master) {
		return nil
	}
	tm, tmErr := parseTiming(master)
	rid := instanceStart.UTC()
	if tmErr == nil && findOverride(cal, master, rid) == nil && !isInstance(master, tm, rid) {
		return fmt.Errorf("%w: not an occurrence of the series", domain.ErrConflict)
	}
	return nil
}

// editedEvent returns the event that a change through applySeriesEdit left
// in o, whose master is master, for the answer (FR-17): after a move of the
// series, the event ListEvents shows at moved, else eventAt's event at
// instance, with First and HasAttendees as expandObject sets them, so the
// answer tells the client what the list does.
func editedEvent(o calObject, ref objRef, master *ical.Component, instance, moved *time.Time, in domain.EventInput) (domain.Event, error) {
	if moved != nil {
		if ev, ok := shownAt(o, ref, *moved, in.Start, in.End); ok {
			return ev, nil
		}
	}
	ev, err := eventAt(o, ref, master, instance)
	if err != nil {
		return domain.Event{}, err
	}
	// As expandObject sets them; eventAt parsed the timing already.
	ev.HasAttendees = hasAttendees(o.cal, ical.CompEvent)
	if tm, err := parseTiming(master); err == nil && ev.RecurrenceID != nil {
		ev.First = ev.RecurrenceID.Equal(firstOccurrence(o.cal, master, tm))
	}
	return ev, nil
}

// shownFrom returns t where the series master in cal shows an event there,
// an instance of its rule, an RDATE or an override, else its first instance
// after t, as the event list shows the edited event of a changed rule that
// doesn't fall on it (#11, FR-17), else t, also for a series whose timing
// Lucid cannot read.
func shownFrom(cal *ical.Calendar, master *ical.Component, t time.Time) time.Time {
	tm, err := parseTiming(master)
	if err != nil || isInstance(master, tm, t) || findOverride(cal, master, t) != nil {
		return t
	}
	if _, from, err := placeInRule(master, tm, t); err == nil && !from.t.IsZero() {
		return from.t.UTC()
	}
	return t
}

// applySeriesEdit applies the change in, whose normalized rule is rr, to the
// event master in cal, in memory, as UpdateEvent saves it (FR-17), and
// returns where the edited event is then:
//   - "all events" from the occurrence in.InstanceStart of a series whose
//     rule and all-day flag stay as they are: the series moves as moveSeries
//     moves it, instance is in.Start and moved the occurrence's recurrence ID
//     after the move;
//   - from such an occurrence with a changed rule or all-day flag: the series
//     moves as the edited event moved and takes the rule rr, read at the
//     edited event (see startOnRule), and instance is in.Start, or, where
//     the series no longer shows an event there, its next one (see
//     shownFrom, #11); moved is the recurrence ID of an exception edited
//     with a zone change, which goes where it was entered;
//   - otherwise, for a single event and a series whose rule goes (rr == ""):
//     the fields and dates of in, as entered, in the forms DTSTART and DTEND
//     have, or those the zones in names (see formFor, endFormFor, FR-18),
//     and both are nil. A series saved without instanceStart is written so
//     too.
//
// A series stays in its zone and form, whatever else changes, unless in
// names another start zone: then it moves into that zone by its wall clock,
// see seriesFormsFor and wallShift (FR-17, FR-18). Without instanceStart, it
// has no event to move from, and a series that keeps a rule and names another
// start zone is refused with domain.ErrInvalidInput (see rezonesTimed). A
// VTIMEZONE the change leaves without a TZID referring to it goes (see
// pruneVTimezones).
//
// A move the series cannot follow is domain.ErrSeriesMoveUnsupported, see
// moveSeries, and cal may be changed in part then: the caller writes nothing.
// It neither bumps master nor puts it first: the caller does.
func applySeriesEdit(cal *ical.Calendar, master *ical.Component, in domain.EventInput, rr string, now time.Time) (instance, moved *time.Time, err error) {
	start, end := in.Start, in.End
	oldTm, tmErr := parseTiming(master)
	series := in.InstanceStart != nil && isRecurring(master) && tmErr == nil
	sf := seriesFormsFor(oldTm, in)
	switch {
	case series && rr == rruleString(master) && in.AllDay == oldTm.start.allDay:
		// "All events" with the rule and all-day flag as they are (spec
		// section 3, FR-17).
		rid, err := moveSeries(cal, master, oldTm, in, sf, now)
		if err != nil {
			return nil, nil, err
		}
		instance, moved = &in.Start, &rid
	case series && rr != "":
		// A changed rule or all-day flag applies to the whole series as
		// entered: move it as the edited event moved from where it was
		// shown (see wallShift), and take the new duration (spec section 3
		// item 4, FR-17). A changed all-day flag moves DTSTART by dates
		// instead (see toggledStart); the references keep their value type
		// and move by the shift (docs/RECURRING-EVENTS.md, Limits). A timed
		// series stays in its zone and form, also with a changed rule, unless
		// in names another start zone: then it moves into it by its wall
		// clock, with its references in its new form (see
		// rezoneRecurrenceRefs), and the edited event, also an exception,
		// goes where it was entered (FR-18). A move the series cannot follow
		// is refused as in moveSeries, judged on DTSTART and the references,
		// since the rule is the one entered, and nothing is written. A
		// changed rule is read at the edited event, where the editor built
		// it, and DTSTART goes to its first event from where it moved, see
		// startOnRule, unless it was set off the old rule (see startsOnRule,
		// #9). Where the rule doesn't fall on the edited event, that event is
		// gone, while an exception there stays, as every exception does
		// (#11). Of title, description and location only what changed from
		// the event as shown goes into the series, see
		// applyChangedEventFields.
		rid := *in.InstanceStart
		ov, shown := shownOccurrence(cal, master, oldTm, rid)
		mv, err := wallShift(rruleString(master), oldTm.start, rid, shown.start, enteredAt(shown.start, in.Start, sf.to), sf.to)
		if err != nil {
			return nil, nil, err
		}
		toggled := in.AllDay != oldTm.start.allDay
		// DTSTART moves on its wall clock as written, which can be one its
		// zone skips (#8), in the series' zone whatever its form, and into
		// the zone in names (see carry).
		shifted := func(v dateValue) (dateValue, error) {
			if !toggled {
				return mv.carry(v), nil
			}
			return toggledStart(rruleString(master), v, rid, shown.start, in, sf.start.zone())
		}
		at, err := shifted(oldTm.start)
		if err != nil {
			return nil, nil, err
		}
		if sf.rezone {
			rezoneRecurrenceRefs(cal, master, mv, sf.start)
		} else {
			shiftRecurrenceRefs(cal, master, mv.shift)
		}
		if mv.lost {
			return nil, nil, errMoveOffMonth
		}
		// The edited event's place in the rule, moved as DTSTART moved, where
		// the editor reads and builds the rule (#7, #9).
		edited, err := shifted(ruleEvent(rruleString(master), oldTm.start, rid))
		if err != nil {
			return nil, nil, err
		}
		// A start set off the old rule stays, and the new rule names what it
		// leaves to its start as the edited event gives it (see spellOut),
		// unless its INTERVAL would count from another period than the
		// edited event's: then the start goes onto the rule and the old one
		// stays as an RDATE (#11).
		var keptAsDate *dateValue
		if old := rruleString(master); rr != old {
			switch {
			case startsOnRule(old, oldTm.start):
				at = startOnRule(rr, at, edited)
			case inPhase(rr, at, edited):
				rr = spellOut(rr, at, edited)
			default:
				kept := at
				if at = startOnRule(rr, at, edited); !at.t.Equal(kept.t) {
					keptAsDate = &kept
				}
			}
		}
		end = at.t.Add(in.End.Sub(in.Start))
		applyEventSchedule(cal, master, in, rr, at, end, sf.start, sf.end)
		if keptAsDate != nil {
			if d, err := parseDateProp(master.Props.Get(ical.PropDateTimeStart)); err == nil {
				master.Props.Add(seriesValueProp(cal, ical.PropRecurrenceDates, *keptAsDate, d.form()))
			}
		}
		listed := shownFrom(cal, master, in.Start)
		instance = &listed
		changed := applyChangedEventFields(master, ov, in)
		if sf.rezone && ov != nil {
			setEventDates(cal, ov, in, sf.start, sf.end)
			changed = true
			if r, err := parseDateProp(ov.Props.Get(ical.PropRecurrenceID)); err == nil {
				rid := r.t.UTC()
				moved = &rid
			}
		}
		if changed {
			bumpChangeProps(ov, now)
		}
	default:
		if rr != "" && isRecurring(master) && tmErr == nil && rezonesTimed(oldTm.start, in) {
			// A series saved without instanceStart has no event to move its
			// references from: refused rather than DTSTART written in the new
			// zone next to EXDATE, RDATE and RECURRENCE-ID in the old one,
			// which other clients drop or refuse (FR-17, FR-18).
			return nil, nil, errZoneWithoutInstance
		}
		if rr == "" {
			removeRecurrence(cal, master)
		}
		// Each date keeps its form unless in names a zone for it, also a
		// single event made recurring, whose zone, if any, the series
		// takes, and a series whose rule goes (FR-18). A timing
		// Lucid cannot read, the zero timing, is UTC.
		startForm := formFor(in.Timezone, oldTm.start.form())
		applyEventFields(cal, master, in, rr, start, end, startForm, endFormFor(in.EndTimezone, in.Timezone, oldTm.end))
	}
	pruneVTimezones(cal)
	return instance, moved, nil
}

// errZoneWithoutInstance refuses a new start zone for a recurring event saved
// without instanceStart, see applySeriesEdit (FR-17, FR-18).
var errZoneWithoutInstance error = &domain.ValidationError{
	Msg: "the time zone of a recurring event changes only with instanceStart",
}

// rezonesTimed reports whether in names another zone for the timed start st
// and keeps it timed: a zone change, judged as formFor judges it (see
// sentIsKept), so the zone st is in, however its TZID is spelled, is none
// (FR-18). A date has no zone to change.
func rezonesTimed(st dateValue, in domain.EventInput) bool {
	return !st.allDay && !in.AllDay && in.Timezone != nil && !sentIsKept(*in.Timezone, st.form())
}

// seriesForms are the forms "all events" writes a series' DTSTART and DTEND
// in, and the zone its values go to (FR-17, FR-18).
type seriesForms struct {
	start, end dateForm
	// rezone tells a zone change: a start zone the write names that differs
	// from DTSTART's form (see sameZoneForm), which moves the series into to
	// by its wall clock (see wallShift).
	rezone bool
	to     *time.Location // the series' zone, or the one it moves into
}

// seriesFormsFor returns the seriesForms of the series with the timing tm
// for the change in (FR-17, FR-18):
//   - a timed series stays in DTSTART's form and zone unless in.Timezone
//     names another, which is a zone change; DTEND takes the form endFormFor
//     gives, its own unless in names a zone for it or for the start;
//   - an all-day series keeps its DATEs whatever zones in names, as RFC 5545
//     section 3.8.2.2 wants DTEND of DTSTART's value type, and so does one
//     made all-day (see applyEventSchedule);
//   - an all-day series made timed takes the zone in names, else UTC, and so
//     does DTEND, unless in names one for it; its references move in UTC,
//     the all-day series' zone, and DTSTART into the new one (see
//     toggledStart).
func seriesFormsFor(tm timing, in domain.EventInput) seriesForms {
	sf := seriesForms{start: tm.start.form(), end: tm.end, to: tm.start.loc()}
	switch {
	case tm.start.allDay && !in.AllDay:
		sf.start = formFor(in.Timezone, dateForm{})
		sf.end = endFormFor(in.EndTimezone, in.Timezone, sf.start)
	case tm.start.allDay || in.AllDay:
		// DATEs, as they are or as applyEventSchedule writes them.
	default:
		if f := formFor(in.Timezone, sf.start); !sameZoneForm(f, sf.start) {
			sf.start, sf.rezone, sf.to = f, true, f.zone()
		}
		sf.end = endFormFor(in.EndTimezone, in.Timezone, tm.end)
	}
	return sf
}

// setEventDates writes in.Start and in.End into the override ov of a series,
// as its DTSTART in the form start and its DTEND in the form end, and drops
// a DURATION: the edited exception goes where it was entered (FR-17,
// FR-18).
func setEventDates(cal *ical.Calendar, ov *ical.Component, in domain.EventInput, start, end dateForm) {
	ov.Props.Set(seriesDateProp(cal, ical.PropDateTimeStart, in.Start, start))
	// DTEND equals DTSTART for an event without length, as applyEventSchedule writes it (FR-09).
	ov.Props.Set(seriesDateProp(cal, ical.PropDateTimeEnd, in.End, end))
	ov.Props.Del(ical.PropDuration)
}

// shownOccurrence returns the override of the series master at the
// occurrence rid, nil if there is none, and the timing ListEvents shows that
// event with: the override's own, else the series' at rid, as expandObject
// does (spec section 3 item 1, FR-17), with the wall clock its rule gives it,
// which can be one its zone skips (see ruleEvent, #8).
func shownOccurrence(cal *ical.Calendar, master *ical.Component, tm timing, rid time.Time) (*ical.Component, timing) {
	ov := findOverride(cal, master, rid)
	if ov != nil {
		if otm, err := parseTiming(ov); err == nil {
			return ov, otm
		}
	}
	return ov, timing{start: ruleEvent(rruleString(master), tm.start, rid), end: tm.end, dur: tm.dur}
}

// instanceTiming returns the timing of the series tm at its occurrence rid.
func instanceTiming(tm timing, rid time.Time) timing {
	return timing{start: dateValue{t: rid.In(tm.start.loc()), allDay: tm.start.allDay, tzid: tm.start.tzid}, end: tm.end, dur: tm.dur}
}

// moveSeries applies an "all events" edit of the occurrence
// in.InstanceStart to the series master in cal whose rule and all-day flag
// stay as they are (spec section 3, FR-17), and returns that occurrence's
// recurrence ID after the move.
//
//   - The series moves as the event moved from where it was shown (the
//     override's DTSTART for an exception): by the same change of date (in
//     calendar months and days for a monthly or yearly rule without BY
//     parts, else in calendar days, see dateShift) and of clock time in the
//     series' zone, see wallShift. Its rule follows as seriesShift says,
//     and UNTIL, EXDATE, RDATE and the RECURRENCE-IDs move the same way;
//     DTEND moves as DTSTART did.
//   - A start zone in names that differs from the series' moves it into
//     that zone by its wall clock, from the shown start's in the old zone to
//     in.Start's in the new one (sf, see seriesFormsFor and wallShift), and
//     its references take its new form (see rezoneRecurrenceRefs), UNTIL
//     UTC (see movedUntil, FR-18). DTEND is written in sf.end, at its exact
//     distance from DTSTART where that form changes (RFC 5545 section
//     3.8.5.3).
//   - A move the series cannot follow is domain.ErrSeriesMoveUnsupported,
//     and UpdateEvent writes nothing: one seriesShift refuses (a rule on
//     fixed days or times), a change of date dateShift refuses, or one that
//     puts DTSTART, an event of the rule or a reference on a day its month
//     lacks (see seriesMove.at).
//   - Of title, description, location and duration, only what changed from
//     the event as shown is written into the series, so an exception's own
//     title does not replace the series'.
//   - An exception edited this way takes the change too: in.Start, in.End,
//     in the series' forms, and the changed fields. Other exceptions keep
//     their own times and fields, as with Apple, SOGo, InfCloud and
//     Thunderbird.
func moveSeries(cal *ical.Calendar, master *ical.Component, tm timing, in domain.EventInput, sf seriesForms, now time.Time) (time.Time, error) {
	rid := in.InstanceStart.UTC()
	ov, shown := shownOccurrence(cal, master, tm, rid)
	oldRule := rruleString(master)
	f, endForm, rezone := sf.start, sf.end, sf.rezone
	mv, err := wallShift(oldRule, tm.start, rid, shown.start, enteredAt(shown.start, in.Start, sf.to), sf.to)
	if err != nil {
		return time.Time{}, err
	}
	dur := in.End.Sub(in.Start)
	durChanged := dur != shown.dur.addTo(shown.start.t).Sub(shown.start.t)

	// On the series' wall clock as written, which can be one its zone skips
	// (#8), as seriesShift wants, and on the moved one in its new zone.
	newStart := mv.carry(tm.start)
	rule, ok := seriesShift(oldRule, tm.start.wallIn(mv.loc), newStart.wallIn(mv.to))
	if !ok {
		return time.Time{}, errMoveFixedDays
	}
	rule = mapRulePart(rule, "UNTIL", func(v string) string {
		return movedUntil(v, mv, rezone && !f.floating)
	})
	if rezone {
		rezoneRecurrenceRefs(cal, master, mv, f)
	} else {
		shiftRecurrenceRefs(cal, master, mv.shift)
	}
	mv.shiftEvents(oldRule, tm.start)
	if mv.lost {
		return time.Time{}, errMoveOffMonth
	}
	if rule != "" {
		p := ical.NewProp(ical.PropRecurrenceRule)
		p.Value = rule
		master.Props.Set(p)
	}

	master.Props.Set(seriesValueProp(cal, ical.PropDateTimeStart, newStart, f))
	hasEnd := master.Props.Get(ical.PropDateTimeEnd) != nil
	switch {
	case durChanged:
		master.Props.Del(ical.PropDuration)
		// DTEND equals DTSTART for an event without length, as applyEventSchedule writes it (FR-09).
		master.Props.Set(seriesDateProp(cal, ical.PropDateTimeEnd, newStart.t.Add(dur), endForm))
	case (rezone || !sameZoneForm(endForm, tm.end)) && (hasEnd || !sameZoneForm(endForm, f)):
		// DTEND in another zone, or an end zone of its own for a DURATION,
		// at its exact distance from DTSTART (FR-18).
		master.Props.Del(ical.PropDuration)
		master.Props.Set(seriesDateProp(cal, ical.PropDateTimeEnd, tm.dur.addTo(newStart.t), endForm))
	case hasEnd:
		// DTEND moves as DTSTART did, so the series keeps its duration, also
		// where a move by months puts the two in months of other lengths.
		// Without a rule the move counts days, which cannot fail.
		asStart, _ := wallShift("", tm.start, tm.start.t, tm.start, newStart, mv.loc)
		shiftDatePropBy(master.Props.Get(ical.PropDateTimeEnd), asStart.shift)
	}

	applyChangedEventFields(master, ov, in)

	if ov != nil {
		setEventDates(cal, ov, in, f, endForm)
		bumpChangeProps(ov, now)
	}
	return mv.carry(ruleEvent(oldRule, tm.start, rid)).t, nil
}

// movedUntil returns the UNTIL value v of a series moved by mv, as shift
// moves it, in its own form (FR-17, FR-18). With toUTC, for a series moved
// into a TZID or UTC, a floating UNTIL, which Lucid reads on the series'
// wall clock (see ruleInstances), is written in UTC, the instant of its
// moved wall clock in the new zone, as RFC 5545 section 3.3.10 wants a
// UNTIL next to such a DTSTART: kept floating, python-dateutil refuses the
// rule.
func movedUntil(v string, mv *seriesMove, toUTC bool) string {
	if d, err := parseDateValue(v, nil); toUTC && err == nil && d.floating {
		return mv.at(d.wall, mv.secs, mv.to).t.UTC().Format(icalDateTimeUTC)
	}
	p := ical.Prop{Value: v}
	shiftDatePropBy(&p, mv.shift)
	return p.Value
}

// applyChangedEventFields writes the title, description and location of in
// into the series master, each only where it differs from the event as shown:
// the override ov's own value, else the master's. An exception's own title
// does not replace the series' title that way. A changed field goes into ov,
// the exception edited, too (spec section 3 items 3 and 5, FR-17). ov is nil
// where the edited event is no exception. It returns whether it wrote a field
// into ov, which the caller then bumps (see bumpChangeProps).
func applyChangedEventFields(master, ov *ical.Component, in domain.EventInput) (changedOverride bool) {
	for _, field := range []struct{ name, value string }{
		{ical.PropSummary, in.Title},
		{ical.PropDescription, in.Description},
		{ical.PropLocation, in.Location},
	} {
		shownValue := text(master.Props, field.name)
		if ov != nil {
			shownValue = textOr(ov.Props, field.name, shownValue)
		}
		if field.value == shownValue {
			continue
		}
		setText(master.Props, field.name, field.value)
		if ov != nil {
			setTextKept(ov.Props, field.name, field.value)
			changedOverride = true
		}
	}
	return changedOverride
}

// Why "all events" refuses to move a series, besides errMoveFixedDays
// (FR-17). Each is a domain.ErrSeriesMoveUnsupported: only the edited event
// can move there.
var (
	errMoveOffDay = fmt.Errorf("%w: the event is not on the day of the month its series repeats on",
		domain.ErrSeriesMoveUnsupported)
	errMoveOffMonth = fmt.Errorf("%w: the move puts a date of the series on a day its month lacks",
		domain.ErrSeriesMoveUnsupported)
)

// wallShift returns how "all events" moves the values of the series whose
// rule is rule and whose DTSTART is st when its occurrence rid, shown at
// from, moves to to in the zone toLoc, the series' own or the one a write
// moves it into (spec section 3 items 1 and 2, FR-17, FR-18): by the same
// change of date (see dateShift) and the same change of clock time, from the
// shown start's wall clock in the series' zone to to's in toLoc. The series
// repeats on that wall clock, so a move by the absolute time in between
// would put EXDATEs, RECURRENCE-IDs and DTSTART itself an hour off across a
// daylight-saving change, and, into another zone, wherever the two zones'
// UTC offsets differ by another amount than at the edited event, which also
// puts an event near midnight on another date. Each value is read on the
// wall clock it is written with, which can be one its zone skips (#8). It
// fails where dateShift does.
func wallShift(rule string, st dateValue, rid time.Time, from, to dateValue, toLoc *time.Location) (*seriesMove, error) {
	loc := st.loc()
	f, t := from.wallIn(loc), to.wallIn(toLoc)
	change, err := dateShift(rule, st.wallIn(loc), wallClock(rid, loc), f, t)
	if err != nil {
		return nil, err
	}
	return &seriesMove{loc: loc, to: toLoc, date: change, secs: secondOfDay(t) - secondOfDay(f), day: st.wallIn(loc).Day()}, nil
}

// enteredAt returns the start at entered for the event shown from, as the
// value at its wall clock in the series' zone loc (#8, FR-17, FR-18): from's
// own wall clock on at's date where at is that wall clock's instant there,
// else at's. An event at a time its zone skips shows an hour later, 03:30 for
// a series at 02:30 on the night Berlin changes to summer time, and a browser
// can enter that time only as the one it shows: saved there, by an edit of
// its title, its rule or its end, or dropped there from another day, it
// keeps the series' 02:30, while any other time moves the series from 02:30
// (see ruleEvent).
func enteredAt(from dateValue, at time.Time, loc *time.Location) dateValue {
	fw, aw := from.wallIn(loc), wallClock(at, loc)
	kept := time.Date(aw.Year(), aw.Month(), aw.Day(), fw.Hour(), fw.Minute(), fw.Second(), fw.Nanosecond(), time.UTC)
	if zoned(kept, loc).Equal(at) {
		return atWall(kept, loc)
	}
	return atWall(aw, loc)
}

// seriesMove is how "all events" moves the values of a series, see
// wallShift (FR-17).
type seriesMove struct {
	loc  *time.Location // the series' zone
	to   *time.Location // the zone it moves into: loc, or the one a write names (FR-18)
	date dateMove       // the change of date
	secs int            // the change of clock time, in seconds
	day  int            // DTSTART's day of the month in the series' zone
	// lost tells that shift moved a value onto a day its month lacks (see
	// at): the series cannot follow the move.
	lost bool
}

// shift returns the value d moved, and sets lost where its date leaves the
// month the move counts it into (see at, FR-17). A DATE moves by the change
// of date only. A UTC or TZID value names an instant, which moves with the
// series' wall clock, from the one it is written with where that is the
// series' zone, which can be one the zone skips (#8), into mv.to, and is
// then written in its own form again; a floating value, or one with a TZID
// Lucid cannot resolve, moves on its own wall clock, as a floating UNTIL is
// read on the series' (see ruleInstances).
func (mv *seriesMove) shift(d dateValue) dateValue {
	if d.allDay {
		return mv.at(d.t, 0, time.UTC)
	}
	if d.floating || d.tzid == "" && d.param != "" {
		zone := d.t.Location() // its wall clock, read as UTC
		return mv.at(d.wallIn(zone), mv.secs, zone)
	}
	return mv.at(d.wallIn(mv.loc), mv.secs, mv.to)
}

// carry returns the value d moved into mv.to, for a value written in the
// series' new form, DTSTART or a reference after a zone change (see
// rezoneRecurrenceRefs, FR-17, FR-18): a DATE by the change of date, any
// other on the series' wall clock at the instant Lucid reads it as, a
// floating value or one with a TZID Lucid cannot resolve as UTC, and on the
// wall clock it is written with where that is the series' zone, which can
// be one the zone skips (#8).
func (mv *seriesMove) carry(d dateValue) dateValue {
	if d.allDay {
		return mv.at(d.t, 0, time.UTC)
	}
	return mv.at(d.wallIn(mv.loc), mv.secs, mv.to)
}

// at returns w moved by the change of date and then by secs seconds on its
// own wall clock, and sets lost where the date leaves its month (see
// dateMove.date, FR-17): on DTSTART's day of the month, the rule's day,
// whose events would not follow, or with a change of month, which would
// put the value elsewhere than the events. A value on another day, such as
// an UNTIL at the end of a month or an RDATE on the 31st, that a move of
// days alone carries into the next month moves exactly as by calendar
// days, which keeps it with the events. w is a wall clock, read as UTC, in
// loc, and so is the result, also one loc skips (see atWall, #8).
func (mv *seriesMove) at(w time.Time, secs int, loc *time.Location) dateValue {
	y, m, d, ok := mv.date.date(w)
	if !ok && (mv.date.months != 0 || w.Day() == mv.day) {
		mv.lost = true
	}
	return atWall(time.Date(y, m, d, w.Hour(), w.Minute(), w.Second()+secs, w.Nanosecond(), time.UTC), loc)
}

// eventsChecked is how many events of a series shiftEvents moves (FR-17).
// While every fourth year is a leap year, the months a monthly rule meets,
// and whether they fall in a leap year, repeat every 48 of its steps, and a
// yearly rule's every 4. A century year without February 29, such as 2100,
// breaks that cycle and counts only among the first 48 events.
const eventsChecked = 48

// shiftEvents moves the events of the series with the rule rule from DTSTART
// st as shift does, only so that lost tells of one moved onto a day its
// month lacks (FR-17): a monthly series moved from its 15th to the 31st
// would lose its events in the months without a 31st. A move in calendar
// days loses none. The first eventsChecked events stand for all, and a rule
// Lucid cannot read has only DTSTART, which the caller moves itself.
func (mv *seriesMove) shiftEvents(rule string, st dateValue) {
	if !mv.date.byMonth {
		return
	}
	next, err := ruleInstances(rule, st)
	if err != nil {
		return
	}
	for range eventsChecked {
		ev, ok := next()
		if !ok {
			return
		}
		mv.shift(ev)
	}
}

// dateMove is a change of date, see dateShift (FR-17).
type dateMove struct {
	months, days int
	// byMonth: counted in calendar months and then days of the month, which
	// can name a day the month lacks; else in calendar days, months 0.
	byMonth bool
}

// date returns the date of t moved by mv, as the year, month and day to pass
// to time.Date, and whether those name a day of that month (FR-17). A move
// counted in months and days can name a day the month lacks, the 29th to
// 31st, or February 29 in a common year, which time.Date carries into the
// next month: the value would land elsewhere than the move counts it. A
// move in calendar days always lands where it counts.
func (mv dateMove) date(t time.Time) (y int, m time.Month, d int, ok bool) {
	y, m, d = t.Date()
	m += time.Month(mv.months)
	d += mv.days
	return y, m, d, !mv.byMonth || time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Day() == d
}

// dateShift returns the change of date by which a series with the rule rule
// and DTSTART start moves when its occurrence rid, shown at from, moves to
// to, each read in its own location (spec section 3 items 1 and 2, FR-17).
// The occurrence moves from its own date, rid's, by the calendar days from
// from to to: an exception can be shown on another day than its
// RECURRENCE-ID, and the rule's instances move from the latter. For a
// MONTHLY or YEARLY rule without BY parts, whose events keep the day of the
// month of DTSTART, the change is counted from rid to where it moves in
// calendar months and then days of the month, as todoSeries.refShift counts
// it, so that a move across a month end keeps each later event on the moved
// one's day of the month. Such a rule refuses to change the date from an
// occurrence on another day of the month than DTSTART's, such as an RDATE
// (errMoveOffDay): counted in months and days from there, the rule's events
// would move by another number of days than the edited one, and counted in
// days, they would leave their day of the month. For any other rule the
// change is those calendar days.
func dateShift(rule string, start, rid, from, to time.Time) (dateMove, error) {
	moved := dateDays(to) - dateDays(from)
	if freq := strings.ToUpper(rulePart(rule, "FREQ")); (freq != "MONTHLY" && freq != "YEARLY") ||
		ruleHasFixedDays(rule, false) {
		return dateMove{days: moved}, nil
	}
	if moved != 0 && rid.Day() != start.Day() {
		return dateMove{}, errMoveOffDay
	}
	y, m, d := rid.Date()
	dest := time.Date(y, m, d+moved, 0, 0, 0, 0, time.UTC)
	return dateMove{months: (dest.Year()-y)*12 + int(dest.Month()) - int(m), days: dest.Day() - d, byMonth: true}, nil
}

// toggledStart returns the new DTSTART of the series with the rule rule and
// DTSTART st whose all-day flag "all events" changes, from its occurrence
// rid shown at from, as in sets it (spec section 3 item 4, FR-17). DTSTART's
// date moves by the change of date (see dateShift) between the dates the
// user saw and entered, each read where it is meant, rather than measured in
// one zone and written in another, which put it off by a daylight-saving
// change between DTSTART and the edited event:
//   - made all-day, from the edited event's date in the series' zone to the
//     date entered (in.Start's in UTC), DTSTART's own date and rid's read
//     in the series' zone too;
//   - made timed, from the all-day date shown to in.Start's date in the
//     zone loc the series goes into, the one the write names, else UTC (see
//     applySeriesEdit, FR-18), at in.Start's clock time there, so the series
//     shows the time entered on both sides of a daylight-saving change.
//
// The timed DTSTART is that wall clock, also one the zone skips, as written
// (#8). It fails where dateShift does, and where DTSTART's date would land on
// a day its month lacks (errMoveOffMonth).
func toggledStart(rule string, st dateValue, rid time.Time, from dateValue, in domain.EventInput, loc *time.Location) (dateValue, error) {
	zone := st.loc() // the series' zone, UTC for an all-day series
	to := in.Start.UTC()
	if !in.AllDay {
		to = in.Start.In(loc)
	}
	start := st.wallIn(zone)
	change, err := dateShift(rule, start, wallClock(rid, zone), from.wallIn(zone), to)
	if err != nil {
		return dateValue{}, err
	}
	y, m, d, ok := change.date(start)
	if !ok {
		return dateValue{}, errMoveOffMonth
	}
	if in.AllDay {
		day := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
		return dateValue{t: day, wall: day, allDay: true}, nil
	}
	return atWall(time.Date(y, m, d, to.Hour(), to.Minute(), to.Second(), 0, time.UTC), to.Location()), nil
}

// startOnRule returns the DTSTART of a series whose rule changes to rule
// from its event edited, after the series moved to start (#9, #11, FR-17):
// the first event of rule from start on, or from edited where that lies
// before start, as the new series of a split from an RDATE starts at the old
// rule's next event after it, with rule read at edited, as the editor builds
// it there. What the rule leaves to its start, the weekday of FREQ=WEEKLY,
// the day of FREQ=MONTHLY, the month and day of FREQ=YEARLY and the clock
// time, comes from edited, and the periods its INTERVAL counts are edited's,
// so edited stays an event of the rule where it is one, and DTSTART is one,
// as RFC 5545 section 3.8.5.3 asks. A COUNT, counted from DTSTART, or an
// UNTIL can still end the series before edited. The rule itself stays as it
// is: a DTSTART on edited's weekday, day and clock implies the same parts.
// Kept at start, a weekly series from Tuesday 10-06 changed to "Every month"
// from its event of 11-10 repeats on the 6th, and a rule with every part
// written out has start as an event off the rule, which RFC 5545 leaves
// undefined and clients read differently: Lucid counts it, as section 3.3.10
// does for COUNT (see ruleInstances), rrule-go leaves it out. So a rule
// edited is no event of moves DTSTART too, also from the series' first
// event: changed to "Every week on Friday" from its event of Tuesday 11-10,
// the series starts on Friday 10-09, and the edited event is gone.
//
// Both are read on their wall clock in start's zone, and so is the result,
// also a time that zone skips (#8). It is start for a rule edited is no
// event of by its hours, minutes or seconds (see onClock), for one Lucid
// cannot read, where the rule has no event within maxRRuleIterations, and
// where its first event lies after its UNTIL, so that a series doesn't move
// past its end.
func startOnRule(rule string, start, edited dateValue) dateValue {
	loc := start.loc()
	s, a := start.wallIn(loc), edited.wallIn(loc)
	from := s
	if a.Before(s) {
		from = a
	}
	opt, err := rrule.StrToROptionInLocation(rule, time.UTC)
	if err != nil {
		return start
	}
	readAt(opt, a)
	if !onClock(opt, a) {
		return start
	}
	// The last instant an event may have, as ruleInstances reads UNTIL;
	// zero: none.
	until := opt.Until
	if !until.IsZero() && !strings.HasSuffix(strings.ToUpper(rulePart(rule, "UNTIL")), "Z") {
		until = zoned(opt.Until, loc)
	}
	// Counted from DTSTART, they would end the search early.
	opt.Count, opt.Until = 0, time.Time{}
	opt.Dtstart = periodsBefore(opt, a, from)
	r, err := rrule.NewRRule(*opt)
	if err != nil {
		return start
	}
	next := r.Iterator()
	for range maxRRuleIterations {
		w, ok := next()
		if !ok {
			break
		}
		if w.Before(from) {
			continue
		}
		first := atWall(w, loc)
		if !until.IsZero() && first.t.After(until) {
			break
		}
		return first
	}
	return start
}

// readAt fills in what the rule opt leaves to its start from the wall clock
// w, as rrule-go fills it in from DTSTART (RFC 5545 section 3.3.10), so that
// opt recurs as it does from w, from a start at the beginning of any of w's
// periods (see periodsBefore, #9, FR-17).
func readAt(opt *rrule.ROption, w time.Time) {
	if len(opt.Byweekno)+len(opt.Byyearday)+len(opt.Bymonthday)+len(opt.Byweekday)+len(opt.Byeaster) == 0 {
		switch opt.Freq {
		case rrule.YEARLY:
			if len(opt.Bymonth) == 0 {
				opt.Bymonth = []int{int(w.Month())}
			}
			opt.Bymonthday = []int{w.Day()}
		case rrule.MONTHLY:
			opt.Bymonthday = []int{w.Day()}
		case rrule.WEEKLY:
			opt.Byweekday = []rrule.Weekday{[...]rrule.Weekday{
				rrule.SU, rrule.MO, rrule.TU, rrule.WE, rrule.TH, rrule.FR, rrule.SA,
			}[w.Weekday()]}
		default: // a daily or shorter rule leaves no day to its start
		}
	}
	if len(opt.Byhour) == 0 && opt.Freq < rrule.HOURLY {
		opt.Byhour = []int{w.Hour()}
	}
	if len(opt.Byminute) == 0 && opt.Freq < rrule.MINUTELY {
		opt.Byminute = []int{w.Minute()}
	}
	if len(opt.Bysecond) == 0 && opt.Freq < rrule.SECONDLY {
		opt.Bysecond = []int{w.Second()}
	}
}

// spellOut returns the RRULE value rule of a series whose DTSTART start,
// set off its old rule, stays (#11, FR-17), with what rule leaves to its
// start written out as its event edited gives it, where start gives it
// otherwise: the weekday of FREQ=WEEKLY, the day of FREQ=MONTHLY, the month
// with the day of FREQ=YEARLY, as rrule-go and RFC 5545 section 3.3.10 take
// the month from the start only without a day, and the clock time (see
// readAt). So a preset repeats on the day it named at edited, not on
// start's: "Every month on day 13" from 11-13 of a series from Tuesday 10-06
// is BYMONTHDAY=13. Both are read on their wall clock in start's zone. The
// parts are appended to rule as it is written; parts it names itself, and a
// rule Lucid cannot read, stay as they are.
func spellOut(rule string, start, edited dateValue) string {
	loc := start.loc()
	orig, err := rrule.StrToROptionInLocation(rule, time.UTC)
	if err != nil {
		return rule
	}
	from, at := *orig, *orig
	readAt(&from, start.wallIn(loc))
	readAt(&at, edited.wallIn(loc))
	var parts []string
	ints := func(key string, vs []int) {
		s := make([]string, len(vs))
		for i, v := range vs {
			s[i] = strconv.Itoa(v)
		}
		parts = append(parts, key+"="+strings.Join(s, ","))
	}
	month := len(orig.Bymonth) == 0 && len(at.Bymonth) > 0 &&
		(!slices.Equal(from.Bymonth, at.Bymonth) || !slices.Equal(from.Bymonthday, at.Bymonthday))
	if month {
		ints("BYMONTH", at.Bymonth)
	}
	if month || !slices.Equal(from.Bymonthday, at.Bymonthday) {
		ints("BYMONTHDAY", at.Bymonthday)
	}
	if !slices.Equal(from.Byweekday, at.Byweekday) {
		days := make([]string, len(at.Byweekday))
		for i, d := range at.Byweekday {
			days[i] = d.String()
		}
		parts = append(parts, "BYDAY="+strings.Join(days, ","))
	}
	for _, part := range []struct {
		key      string
		from, at []int
	}{{"BYHOUR", from.Byhour, at.Byhour}, {"BYMINUTE", from.Byminute, at.Byminute}, {"BYSECOND", from.Bysecond, at.Bysecond}} {
		if !slices.Equal(part.from, part.at) {
			ints(part.key, part.at)
		}
	}
	if len(parts) == 0 {
		return rule
	}
	return rule + ";" + strings.Join(parts, ";")
}

// inPhase reports whether the DTSTART start of a series counts the INTERVAL
// of the RRULE value rule in the periods of its event edited (#11, FR-17):
// whether their years, months, weeks from the rule's WKST, days, hours,
// minutes or seconds, read on their wall clock in start's zone, lie a whole
// number of intervals apart. Only then does a start set off the old rule
// stay with rule spelled out (see spellOut): every other week from Tuesday
// 10-06 has Friday 11-06 among its events, not 11-13. It is true for an
// INTERVAL of 1 and for a rule Lucid cannot read.
func inPhase(rule string, start, edited dateValue) bool {
	opt, err := rrule.StrToROptionInLocation(rule, time.UTC)
	if err != nil || opt.Interval <= 1 {
		return true
	}
	loc := start.loc()
	s, a := start.wallIn(loc), edited.wallIn(loc)
	// The day of t's week start, Monday 0 as in rrule-go.
	weekStart := func(t time.Time) int { return dateDays(t) - ((int(t.Weekday())+6)%7-opt.Wkst.Day()+7)%7 }
	units := func(d time.Duration) int { return int(a.Truncate(d).Sub(s.Truncate(d)) / d) }
	var diff int
	switch opt.Freq {
	case rrule.YEARLY:
		diff = a.Year() - s.Year()
	case rrule.MONTHLY:
		diff = (a.Year()-s.Year())*12 + int(a.Month()) - int(s.Month())
	case rrule.WEEKLY:
		diff = (weekStart(a) - weekStart(s)) / 7
	case rrule.DAILY:
		diff = dateDays(a) - dateDays(s)
	case rrule.HOURLY:
		diff = units(time.Hour)
	case rrule.MINUTELY:
		diff = units(time.Minute)
	default: // SECONDLY
		diff = units(time.Second)
	}
	n := opt.Interval
	return (diff%n+n)%n == 0
}

// startsOnRule reports whether the DTSTART start of a series with the RRULE
// value rule is an event of that rule, not only the first event RFC 5545
// counts it as (#9, FR-17). Only such a start follows a changed rule to its
// first event (see startOnRule): one off the rule was set there, as the
// repeat editor lets a new series start and other clients write it, and
// stays. A series without a rule, or with one Lucid cannot read, has none.
func startsOnRule(rule string, start dateValue) bool {
	opt, err := rrule.StrToROptionInLocation(rule, time.UTC)
	if err != nil {
		return false
	}
	opt.Count, opt.Until = 0, time.Time{}
	opt.Dtstart = start.wallIn(start.loc())
	if !onClock(opt, opt.Dtstart) {
		return false
	}
	r, err := rrule.NewRRule(*opt)
	if err != nil {
		return false
	}
	first, ok := r.Iterator()()
	return ok && first.Equal(opt.Dtstart)
}

// onClock reports whether the wall clock w is on the hours, minutes and
// seconds the rule opt steps through below a day, BYHOUR for an hourly or
// shorter rule, BYMINUTE for a minutely or shorter one, BYSECOND for a
// secondly one (#9, FR-17). rrule-go steps by INTERVAL from DTSTART until it
// meets one of them, forever if the steps from w's phase never do, such as
// 09:00 for every 4 hours from 10:00. From a start in w's phase, it meets w's.
func onClock(opt *rrule.ROption, w time.Time) bool {
	return (opt.Freq < rrule.HOURLY || len(opt.Byhour) == 0 || slices.Contains(opt.Byhour, w.Hour())) &&
		(opt.Freq < rrule.MINUTELY || len(opt.Byminute) == 0 || slices.Contains(opt.Byminute, w.Minute())) &&
		(opt.Freq < rrule.SECONDLY || len(opt.Bysecond) == 0 || slices.Contains(opt.Bysecond, w.Second()))
}

// periodsBefore returns a start, at or before the wall clock s, of the rule
// opt whose periods, every INTERVAL, are those of the wall clock a (#9,
// FR-17): a whole number of intervals before a's period, at its start, the
// start of a year, a month, a week or a day, or a's own minute and second
// for an hourly rule, its second for a minutely one. A week starts on the
// rule's WKST: rrule-go applies BYSETPOS to the days of DTSTART's week from
// DTSTART on, so a start within the week would count positions among fewer
// days and yield days off the rule.
func periodsBefore(opt *rrule.ROption, a, s time.Time) time.Time {
	n := max(opt.Interval, 1)
	// The periods to go back by: at least periods, in whole intervals.
	back := func(periods int) int { return (periods + n - 1) / n * n }
	// The time to go back by in periods of length d.
	backBy := func(d time.Duration) time.Duration { return time.Duration(back(int((a.Sub(s)+d-1)/d))) * d }
	days := dateDays(a) - dateDays(s)
	day := time.Date(a.Year(), a.Month(), a.Day(), 0, 0, 0, 0, time.UTC)
	switch opt.Freq {
	case rrule.YEARLY:
		return time.Date(a.Year()-back(a.Year()-s.Year()), time.January, 1, 0, 0, 0, 0, time.UTC)
	case rrule.MONTHLY:
		months := (a.Year()-s.Year())*12 + int(a.Month()) - int(s.Month())
		return time.Date(a.Year(), a.Month()-time.Month(back(months)), 1, 0, 0, 0, 0, time.UTC)
	case rrule.WEEKLY:
		// Back to the start of the week, Monday 0 as in rrule-go.
		weekday := (int(a.Weekday()) + 6) % 7
		return day.AddDate(0, 0, -7*back((days+6)/7)-(weekday-opt.Wkst.Day()+7)%7)
	case rrule.DAILY:
		return day.AddDate(0, 0, -back(days))
	case rrule.HOURLY:
		return a.Add(-backBy(time.Hour))
	case rrule.MINUTELY:
		return a.Add(-backBy(time.Minute))
	default: // SECONDLY
		return a.Add(-backBy(time.Second))
	}
}

// rezoneRecurrenceRefs carries the DATE-TIME values of EXDATE, RDATE and
// RECURRENCE-ID by mv into its new zone and writes them in the series' new
// form f, as DTSTART is written (see carry, FR-17, FR-18). Left in their own
// zone, or floating, next to a DTSTART in another, they would be the mixed
// forms Nextcloud Calendar drops, InfCloud duplicates, Roundcube misdates,
// and Radicale and SabreDAV reject (see docs/RECURRING-EVENTS.md). A value
// read as UTC, a floating one or one with a TZID Lucid cannot resolve, is
// carried as the instant Lucid matches it by. DATE values move by the change
// of date, and PERIOD values stay as they are.
func rezoneRecurrenceRefs(cal *ical.Calendar, master *ical.Component, mv *seriesMove, f dateForm) {
	for _, name := range []string{ical.PropExceptionDates, ical.PropRecurrenceDates} {
		vals := master.Props[name]
		for i := range vals {
			rezoneDateProp(cal, &vals[i], mv.carry, mv.shift, f)
		}
	}
	for _, c := range cal.Children {
		if c == master || c.Name != master.Name {
			continue
		}
		vals := c.Props[ical.PropRecurrenceID]
		for i := range vals {
			rezoneDateProp(cal, &vals[i], mv.carry, mv.shift, f)
		}
	}
}

// rezoneDateProp writes the DATE-TIME values of p moved by carry in the form
// f, see rezoneRecurrenceRefs and todoSeries.rezoneRefs (FR-18). A property
// with a value of another type, a DATE or a PERIOD, or one that does not
// parse, moves as shiftDatePropBy moves it by shift, since its values share
// its parameters.
func rezoneDateProp(cal *ical.Calendar, p *ical.Prop, carry, shift func(dateValue) dateValue, f dateForm) {
	parts := strings.Split(p.Value, ",")
	tzid := ""
	for i, v := range parts {
		d, err := parseDateValue(v, p.Params)
		if err != nil || d.allDay {
			shiftDatePropBy(p, shift)
			return
		}
		q := seriesValueProp(cal, p.Name, carry(d), f)
		parts[i], tzid = q.Value, q.Params.Get(ical.ParamTimezoneID)
	}
	if tzid == "" {
		p.Params.Del(ical.ParamTimezoneID)
	} else {
		p.Params.Set(ical.ParamTimezoneID, tzid)
	}
	p.Value = strings.Join(parts, ",")
}

// shownAt returns the event of o with the recurrence ID rid as ListEvents
// shows it in [start, end], if it is there (FR-17).
func shownAt(o calObject, ref objRef, rid, start, end time.Time) (domain.Event, bool) {
	evs, _ := expandObject(o, ref, start, end.Add(time.Second))
	for i := range evs {
		if evs[i].RecurrenceID != nil && evs[i].RecurrenceID.Equal(rid) {
			return evs[i], true
		}
	}
	return domain.Event{}, false
}

// DeleteEvent implements domain.CalendarService. For recurring events the
// whole series is deleted.
func (s *service) DeleteEvent(ctx context.Context, eventID, etag string) error {
	return s.deleteByID(ctx, eventID, etag)
}

func (s *service) deleteByID(ctx context.Context, id, etag string) error {
	if s.err != nil {
		return s.err
	}
	objPath, calPath, err := s.p.ids.decodeObjectID(s.homePath, id)
	if err != nil {
		return err
	}
	if err := requireETag(etag); err != nil {
		return err
	}
	if err := s.checkWritable(ctx, calPath, ""); err != nil {
		return err
	}
	err = s.deleteObject(ctx, objPath, etag)
	s.invalidate(calPath)
	return err
}

// applyEventFields writes the EventInput fields into c. start/end may differ
// from in.Start/in.End for series updates; startForm and endForm are the
// forms of a timed DTSTART and DTEND, see applyEventSchedule.
func applyEventFields(cal *ical.Calendar, c *ical.Component, in domain.EventInput, rr string, start, end time.Time, startForm, endForm dateForm) {
	setText(c.Props, ical.PropSummary, in.Title)
	setText(c.Props, ical.PropDescription, in.Description)
	setText(c.Props, ical.PropLocation, in.Location)
	applyEventSchedule(cal, c, in, rr, dateValue{t: start}, end, startForm, endForm)
}

// applyEventSchedule writes the rule rr (unless empty) and the dates of
// applyEventFields into c, and leaves its title, description and location
// alone (FR-17). A timed DTSTART is written in startForm and DTEND in
// endForm, each as seriesValueProp writes it (FR-18): a single event's in
// its own zones, which a write can name, a series' in its zone, so that it
// recurs on that zone's wall clock across daylight-saving changes. The form
// of a DATE, such as that of an all-day event made timed, is UTC. A DTSTART
// in a zone takes start's wall clock there, which can be one the zone skips
// (#8). Every TZID written gets its VTIMEZONE; removing one no longer
// referred to is the caller's (see pruneVTimezones).
func applyEventSchedule(cal *ical.Calendar, c *ical.Component, in domain.EventInput, rr string, start dateValue, end time.Time, startForm, endForm dateForm) {
	if rr != "" {
		p := ical.NewProp(ical.PropRecurrenceRule)
		p.Value = rr
		c.Props.Set(p)
	}

	c.Props.Del(ical.PropDuration)
	if in.AllDay {
		sd, ed := dateOnly(start.t), dateOnly(end)
		if !end.UTC().Equal(ed) {
			ed = ed.AddDate(0, 0, 1) // round a partial last day up
		}
		if !ed.After(sd) {
			ed = sd.AddDate(0, 0, 1)
		}
		c.Props.Set(newDateProp(ical.PropDateTimeStart, sd, true, nil))
		c.Props.Set(newDateProp(ical.PropDateTimeEnd, ed, true, nil))
		return
	}
	timed := func(f dateForm) dateForm {
		if f.allDay {
			return dateForm{}
		}
		return f
	}
	c.Props.Set(seriesValueProp(cal, ical.PropDateTimeStart, start, timed(startForm)))
	// An event without length is written with DTEND equal to DTSTART (FR-09),
	// as Thunderbird, Nextcloud, Evolution, GNOME Calendar, DAVx⁵ and iCloud's
	// web interface write it, although RFC 5545 3.8.2.2 wants DTEND later.
	// The other forms are worse: iCloud refuses a timed event with neither
	// DTEND nor DURATION (404), RFC 5545 3.8.2.5 calls a DURATION "positive",
	// and GNOME Calendar shows a non-recurring event with DURATION:PT0S or
	// without an end as all-day.
	c.Props.Set(seriesDateProp(cal, ical.PropDateTimeEnd, end, timed(endForm)))
}

// removeRecurrence turns a series into a single event.
func removeRecurrence(cal *ical.Calendar, master *ical.Component) {
	master.Props.Del(ical.PropRecurrenceRule)
	master.Props.Del(ical.PropRecurrenceDates)
	master.Props.Del(ical.PropExceptionDates)
	cal.Children = slices.DeleteFunc(cal.Children, func(c *ical.Component) bool {
		return c != master && c.Name == master.Name && c.Props.Get(ical.PropRecurrenceID) != nil
	})
}

// shiftRecurrenceRefs moves EXDATE, RDATE and RECURRENCE-ID values by shift
// (see wallShift) so that exceptions and overrides stay attached to the
// shifted series (FR-17).
func shiftRecurrenceRefs(cal *ical.Calendar, master *ical.Component, shift func(dateValue) dateValue) {
	for _, name := range []string{ical.PropExceptionDates, ical.PropRecurrenceDates} {
		vals := master.Props[name]
		for i := range vals {
			shiftDatePropBy(&vals[i], shift)
		}
	}
	for _, c := range cal.Children {
		if c == master || c.Name != master.Name {
			continue
		}
		vals := c.Props[ical.PropRecurrenceID]
		for i := range vals {
			shiftDatePropBy(&vals[i], shift)
		}
	}
}

// shiftDatePropBy replaces each DATE or DATE-TIME value of p by shift's
// result, written in the value's own form (FR-17): a local one with the
// result's wall clock in its zone, which can be one the zone skips (#8).
func shiftDatePropBy(p *ical.Prop, shift func(dateValue) dateValue) {
	parts := strings.Split(p.Value, ",")
	for i, v := range parts {
		if strings.Contains(v, "/") {
			continue // PERIOD values are left alone
		}
		d, err := parseDateValue(v, p.Params)
		if err != nil {
			continue
		}
		r := shift(d)
		loc := d.t.Location()
		if r.t.Equal(d.t) && r.wallIn(loc).Equal(d.wallIn(loc)) {
			continue // kept verbatim
		}
		switch {
		case d.allDay:
			parts[i] = r.t.UTC().Format(icalDate)
		case strings.HasSuffix(strings.TrimSpace(v), "Z"):
			parts[i] = r.t.UTC().Format(icalDateTimeUTC)
		default:
			parts[i] = r.wallIn(loc).Format(icalDateTime)
		}
	}
	p.Value = strings.Join(parts, ",")
}

// eventAt converts component c of o into an Event. For recurring events it
// returns the occurrence at occ (or at DTSTART if occ is nil).
func eventAt(o calObject, ref objRef, c *ical.Component, occ *time.Time) (domain.Event, error) {
	tm, err := parseTiming(c)
	if err != nil {
		return domain.Event{}, invalidData("invalid event", err)
	}
	start := tm.start.t
	if occ != nil {
		start = *occ
	}
	ev := at(baseEvent(o, ref, c), tm, start)
	if isRecurring(c) {
		ev = asOccurrence(ev, ev.Start)
	}
	return ev, nil
}

// newUID returns a random RFC 4122 version 4 UUID.
func newUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

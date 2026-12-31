package caldav

// This file implements "All repeats" saved at a later repeat of a task
// series (FR-17): the series moves from its current repeat by the distance
// that repeat moves from where it is shown, as an event series moves from
// the event edited (see moveSeries).

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-ical"

	"github.com/tbckr/lucid/internal/domain"
)

// moveFrom moves the series s, read from cal, for "All repeats" saved at its
// later open occurrence at with the dates of in, from its current occurrence
// cur on, see moveMeasured (FR-17, FR-18): by the distance at moves from
// where it is shown to in's dates, on the series' own first date where at
// shows it and in keeps it, else on the other (see measuredRows), on the
// wall clock of the series' zone, or into the zone in names, as move moves
// the series from cur (the rule, its COUNT and UNTIL, the later references),
// at the length entered, start to due, where it differs from at's as shown,
// else at the series' own (see seriesSpan, FR-16). A date only at shows goes
// into its override alone; one in adds or removes reaches or leaves the
// series (see rowsFor). at's override, another app's, takes in's dates;
// cur's moves along with its own dates and length. A repeat without an
// override gets none: it shows the series' new dates.
//
// It fails, leaving cal as it was, as move does: where the save would leave
// the series without a date of its own (errRuleNeedsDate), where the rule
// cannot follow the move (see repeatMoveRefusal) or cannot be walked to cur,
// and where the move puts an occurrence of the series on one that an
// override it left in place holds, see keepApart.
func (s *todoSeries) moveFrom(cal *ical.Calendar, cur, at todoOcc, in domain.TodoInput) error {
	saved := saveCalendar(cal)
	stayed, err := s.moveMeasured(cal, cur, at, in)
	if err == nil {
		err = s.keepApart(cal, stayed)
	}
	if err != nil {
		saved.restore(cal)
	}
	return err
}

// Why "All repeats" saved at a later repeat refuses to move a task series,
// besides errMoveFixedDays: the task side of errMoveOffDay and
// errMoveOffMonth (FR-17). Each is a domain.ErrSeriesMoveUnsupported: only
// "This and following repeats" can move from there.
var (
	errRepeatOffDay = fmt.Errorf("%w: the repeat is not on the day of the month its series repeats on",
		domain.ErrSeriesMoveUnsupported)
	errRepeatOffMonth = fmt.Errorf("%w: the move puts a repeat of the series on a day its month lacks",
		domain.ErrSeriesMoveUnsupported)
	// errRuleOffPhase refuses a rule set with "All repeats" at a later
	// repeat whose INTERVAL counts its periods from where the series starts
	// over, its current repeat, moved, or a start added at the repeat, in
	// another period than the repeat's, so that the series would recur in
	// other weeks or months than the editor shows there (FR-17, see
	// ruleChangeRefusal). An event series keeps its start as an RDATE there
	// (#11), which a task series cannot (errRDate), and moving the current
	// repeat onto the new rule would move a due task silently: "This and
	// following repeats" starts the rule at the repeat instead.
	errRuleOffPhase = fmt.Errorf("%w: the new rule counts its intervals from where the series starts over in another period than the repeat it was changed at",
		domain.ErrSeriesMoveUnsupported)
)

// repeatMoveRefusal returns why a task series with the rule rule cannot
// follow its later repeat from shown to to, moving from current, the date
// it has at the instance it moves from, or nil if it can, as an event
// series is refused a move from an event (FR-17, see dateShift and
// seriesMove.shiftEvents). Each is a wall clock in the series' zone, read
// as UTC; byDays for a move between a date and a time.
//
// current moves by wallSteps from shown to to, and seriesShift decides
// whether the rule follows (errMoveFixedDays). A monthly or yearly rule
// without fixed days, whose repeats keep their day of the month, also
// refuses a change of months or days
//   - from a repeat shown on another day of the month than current's
//     (errRepeatOffDay): counted from there, the months and days would move
//     the series elsewhere than the repeat;
//   - that puts current, or a repeat of a later period its INTERVAL counts,
//     on a day its month lacks (errRepeatOffMonth), which RFC 5545 skips: a
//     series on the 15th moved to the 31st loses its repeats in the shorter
//     months, and one on the 31st moved to the 30th of the next month would
//     put January's on 30 February, which runs over into March.
//
// The first eventsChecked periods, current's first, stand for all, those
// without current's day skipped, as the rule skips them; COUNT and UNTIL are
// not read.
func repeatMoveRefusal(rule string, current, shown, to time.Time, byDays bool) error {
	months, days, secs := wallSteps(rule, shown, to, byDays)
	if _, ok := seriesShift(rule, current, wallMoved(current, months, days, secs)); !ok {
		return errMoveFixedDays
	}
	return monthEndRefusal(rule, current, shown, months, days, eventsChecked)
}

// wallMoved returns the wall clock w, read as UTC, moved by months, days and
// secs, a day its month lacks running over into the next, as time.Date
// carries it (FR-17).
func wallMoved(w time.Time, months, days, secs int) time.Time {
	y, m, d := w.Date()
	return time.Date(y, m+time.Month(months), d+days, w.Hour(), w.Minute(), w.Second()+secs, 0, time.UTC)
}

// monthEndRefusal returns why the rule rule cannot follow its later repeat,
// shown at shown, moved by months and days on the wall clock, from current,
// the date the series has at the repeat it moves from, or nil if it can
// (FR-17, see repeatMoveRefusal): a monthly or yearly rule without fixed
// days refuses a change of months or days from a repeat shown on another
// day of the month than current's (errRepeatOffDay), and one that puts
// current, or a repeat of a later period its INTERVAL counts, on a day its
// month lacks (errRepeatOffMonth). The first periods periods, current's
// first, are checked, those without current's day skipped, as the rule skips
// them.
func monthEndRefusal(rule string, current, shown time.Time, months, days, periods int) error {
	freq := strings.ToUpper(rulePart(rule, "FREQ"))
	if freq != "MONTHLY" && freq != "YEARLY" || ruleHasFixedDays(rule, false) || months == 0 && days == 0 {
		return nil
	}
	y, m, d := current.Date()
	if shown.Day() != d {
		return errRepeatOffDay
	}
	step := 1
	if n, err := strconv.Atoi(rulePart(rule, "INTERVAL")); err == nil && n > 1 {
		step = n
	}
	if freq == "YEARLY" {
		step *= 12
	}
	for i := range periods {
		at := m + time.Month(i*step)
		if time.Date(y, at, d, 0, 0, 0, 0, time.UTC).Day() != d {
			continue
		}
		if time.Date(y, at+time.Month(months), d+days, 0, 0, 0, 0, time.UTC).Day() != d+days {
			return errRepeatOffMonth
		}
	}
	return nil
}

// ruleChangeRefusal returns why a task series with the rule rule cannot
// take the rule newRule, "" for none, set with "All repeats" at its later
// repeat moved from shown to to, or nil if it can (FR-17). Each is a wall
// clock in the series' zone, read as UTC; byDays for a move between a date
// and a time. The series starts over at its current repeat, at current, its
// date there on the row the move is measured on (see movedCurrent), which
// moves by wallSteps from shown to to, counted by the old rule, as for a
// move that keeps the rule (see repeatMoveRefusal), to start, the new
// rule's first date, its DTSTART, else DUE: current moved, or a start added
// at the repeat, at its distance entered from there (see rowDates). start
// and edited, the repeat's first date as entered, are the two dates
// spellOut reads what the new rule leaves to its start between, each a wall
// clock in the zone of start, read as UTC:
//   - the old rule follows nothing, so no rule on fixed days refuses the
//     move (no errMoveFixedDays), and the new rule makes the later dates:
//     only the current repeat moved is checked, whatever days the old rule
//     is on. The months of a monthly or yearly rule's move must not put it
//     on a month that lacks its day of the month unless the days bring it
//     onto one that month has (errRepeatOffMonth, see carriedOver); where
//     the month has its day, the days count from there as a plain offset,
//     also over a month end. A monthly or yearly rule without fixed days
//     also refuses a change of months or days from a repeat shown on
//     another day of the month than current's, and one that puts current on
//     a day its month lacks, see monthEndRefusal (one on fixed days, the 1st
//     and the 15th say, repeats on other days than current's anyway);
//   - a new rule's INTERVAL must count its periods from start in the period
//     of edited, where the editor shows the repeat, see inPhase: else
//     errRuleOffPhase. A due-only series given a start two days before its
//     due at the repeat of Thursday 22 October starts over on Saturday 3
//     October, before its current repeat's due on Monday the 5th: every 2
//     weeks from there leaves out the week of the start entered on the 20th.
//
// At the current repeat, where current is shown, it never refuses: current
// moves onto to.
func ruleChangeRefusal(rule, newRule string, current, shown, to, start, edited time.Time, byDays bool) error {
	months, days, _ := wallSteps(rule, shown, to, byDays)
	if err := monthEndRefusal(rule, current, shown, months, days, 1); err != nil {
		return err
	}
	if carriedOver(current, months, days) {
		return errRepeatOffMonth
	}
	if newRule != "" && !inPhase(newRule, dateValue{t: start}, dateValue{t: edited}) {
		return errRuleOffPhase
	}
	return nil
}

// carriedOver reports whether current, a wall clock read as UTC, moved by
// months and days as a monthly or yearly rule's move counts them (see
// wallSteps; days alone for any other rule), runs out of the month the
// months reach, as time.Date carries it, because that month lacks both its
// day of the month and the day its days count to (FR-17): the 31st of
// January moved a month on and a day back, as the repeat of 31 March to 30
// April, would go to 30 February, which runs over into March; moved to 20
// April, it goes to 20 February. Where the month has current's day, the
// days count from there as a plain offset, which a month end does not stop:
// the 1st of January moved as the 15th to the 14th goes to 31 December.
func carriedOver(current time.Time, months, days int) bool {
	y, m, d := current.Date()
	if time.Date(y, m+time.Month(months), d, 0, 0, 0, 0, time.UTC).Day() == d {
		return false
	}
	return time.Date(y, m+time.Month(months), d+days, 0, 0, 0, 0, time.UTC).Day() != d+days
}

// movedCurrent returns in with the dates a rule changed, newRule, or
// removed, newRule "", at the open occurrence at of the series s gives its
// current occurrence cur, from which the rule starts over, or the single
// task that stays (FR-16, FR-17, FR-18):
//   - At cur itself, in's dates, but for a new rule at the series' length,
//     unless the length entered differs from cur's as shown (see
//     seriesSpan), so that the series takes no length only another app's
//     override of cur has; without a rule, in's dates as they are, cur alone
//     as shown (see aloneAsShown).
//   - At a later occurrence, cur's own date where it is shown, its start,
//     else the due of a series without one (where another app shows cur in
//     the other value type, as the rule gives it, in the series' type),
//     moved by the distance at moves from where it is shown to in's dates,
//     on the row and the wall clock moveMeasured measures it on, also into
//     a zone in names (see measuredMove); without a change at at, it stays
//     where it is shown. The other date lies at the length entered where it
//     differs from at's as shown, else at the series' own, never at that of
//     cur's override. A date in adds or removes reaches or leaves the series
//     as moveMeasured has it, and one only at's override shows is left out
//     (see rowsFor and rowDates); one in moves between dates and times puts
//     in's dates on the date cur moves to (see datesOn).
//
// It fails, before anything changes, at a later occurrence: where the
// series would keep no date of its own (errRuleNeedsDate, see rowsFor), and
// as ruleChangeRefusal refuses the move, from cur's date on the row
// measured, and the new rule from the first of the dates it returns, read
// with at's first date as entered, as applyTodoEdit hands both to spellOut
// (see entryAnchor).
func (s *todoSeries) movedCurrent(cur, at todoOcc, in domain.TodoInput, newRule string) (domain.TodoInput, error) {
	if cur.rid.Equal(at.rid) {
		if span, ok := s.seriesSpan(at, in); ok && newRule != "" {
			due := in.Start.Add(span)
			in.Due = &due
		}
		return in, nil
	}
	rows, err := s.rowsFor(at, in)
	if err != nil {
		return in, err
	}
	loc := s.anchor.loc()
	_, form := seriesStart(s.master, in)
	z := s.zonesFor(in)
	shown, dest, retype, shift := s.measuredMove(at, in)
	if shift == nil && z.rezone {
		shift = s.wallMove(0, 0, 0, z.to)
	}
	fromDue, toDue := measuredRow(s.onDue, occRows(at), inRows(in))
	// cur where another app's override shows it, else as the rule gives
	// it, also where the override shows it in the other value type.
	base, own := s.event(cur.rid), dateValue{t: occAnchor(cur), allDay: cur.startAllDay}
	if s.onDue {
		own = dateValue{t: *cur.due, allDay: cur.dueAllDay}
	}
	if cur.override != nil && own.allDay == s.anchor.allDay {
		base = own
	}
	var dates domain.TodoInput
	switch {
	case retype:
		dates, _ = datesOn(s.withoutOwnRows(at, in), s.measuredDay(base, shift, fromDue), form.zone(), toDue)
	case rows != seriesRows{}:
		dates, _ = s.rowDates(s.movedMeasured(base, shift, fromDue), dest.t, rows, in, form.zone())
	default:
		start := base
		if shift != nil {
			start = shift(base)
		}
		if s.onDue {
			dates.Due, dates.DueAllDay = &start.t, start.allDay
			break
		}
		dates.Start, dates.StartAllDay = &start.t, start.allDay
		if s.dueOffset != nil {
			span := *s.dueOffset
			if d, ok := s.seriesSpan(at, in); ok {
				span = d
			}
			due := start.t.Add(span)
			dates.Due, dates.DueAllDay = &due, s.dueAllDay
		}
	}
	// Where the new rule starts and where the editor shows at, on the wall
	// clock of the zone the series goes to, as spellOut reads them.
	first, edited := entryAnchor(dates, z.to), entryAnchor(s.withoutOwnRows(at, in), z.to)
	if err := ruleChangeRefusal(s.rrule, newRule, s.measuredAt(base, fromDue).wallIn(loc), shown.wallIn(shown.loc()),
		dest.wallIn(dest.loc()), first.wallIn(first.loc()), edited.wallIn(first.loc()), shown.allDay != dest.allDay); err != nil {
		return in, err
	}
	in.Start, in.StartAllDay, in.Due, in.DueAllDay = dates.Start, dates.StartAllDay, dates.Due, dates.DueAllDay
	return in, nil
}

// entryAnchor returns the start of in, else its due, as a value read on the
// wall clock of loc, a date by its date, as spellOut reads it for a rule
// set at a later repeat, and ruleChangeRefusal the phase of its INTERVAL
// (FR-17).
func entryAnchor(in domain.TodoInput, loc *time.Location) dateValue {
	at, allDay := in.Start, in.StartAllDay
	if at == nil {
		at, allDay = in.Due, in.DueAllDay
	}
	return dateValue{t: at.In(loc), allDay: allDay}
}

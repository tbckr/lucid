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
	y, m, d := current.Date()
	moved := time.Date(y, m+time.Month(months), d+days, current.Hour(), current.Minute(), current.Second()+secs, 0, time.UTC)
	if _, ok := seriesShift(rule, current, moved); !ok {
		return errMoveFixedDays
	}
	freq := strings.ToUpper(rulePart(rule, "FREQ"))
	if freq != "MONTHLY" && freq != "YEARLY" || ruleHasFixedDays(rule, false) || months == 0 && days == 0 {
		return nil
	}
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
	for i := range eventsChecked {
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

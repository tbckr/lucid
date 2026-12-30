package caldav

// This file implements "All repeats" saved at a later repeat of a task
// series (FR-17): the series moves from its current repeat by the distance
// that repeat moves from where it is shown, as an event series moves from
// the event edited (see moveSeries).

import (
	"github.com/emersion/go-ical"

	"github.com/tbckr/lucid/internal/domain"
)

// moveFrom moves the series s, read from cal, for "All repeats" saved at its
// later open occurrence at with the dates of in, from its current occurrence
// cur on, see moveMeasured (FR-17, FR-18): by the distance at moves from
// where it is shown (its start, else its due) to in's dates, on the wall
// clock of the series' zone, or into the zone in names, as move moves the
// series from cur (the rule, its COUNT and UNTIL, the later references), at
// the length entered, start to due, where it differs from at's as shown,
// else at the series' own (see seriesSpan, FR-16). at's override, another
// app's, takes in's dates; cur's moves along with its own dates and length.
// A repeat without an override gets none: it shows the series' new dates.
//
// It fails, leaving cal as it was, as move does: where the rule cannot
// follow the move or cannot be walked to cur, and where the move puts an
// occurrence of the series on one that an override it left in place holds,
// see keepApart.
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

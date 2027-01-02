package competition

import (
	"fmt"
	"time"
)

// Quarter is a season of the points leaderboard. It starts on the first Sunday
// of January, April, July or October at 00:00 UTC.
type Quarter struct {
	Year   int
	Number int // 1 to 4
}

// QuarterOf returns the quarter that t is in.
func QuarterOf(t time.Time) Quarter {
	t = t.UTC()
	q := Quarter{t.Year(), (int(t.Month())-1)/3 + 1}
	if !t.Before(q.Start()) {
		return q
	}
	if q.Number == 1 {
		return Quarter{q.Year - 1, 4}
	}
	return Quarter{q.Year, q.Number - 1}
}

// ParseQuarter reads what String writes.
func ParseQuarter(s string) (Quarter, error) {
	var q Quarter
	if _, err := fmt.Sscanf(s, "%d-Q%d", &q.Year, &q.Number); err != nil || q.String() != s || q.Number < 1 || q.Number > 4 {
		return Quarter{}, fmt.Errorf("invalid quarter %q", s)
	}
	return q, nil
}

// String returns the quarter as it is stored, such as "2027-Q1".
func (q Quarter) String() string {
	return fmt.Sprintf("%d-Q%d", q.Year, q.Number)
}

// Start returns when the quarter starts.
func (q Quarter) Start() time.Time {
	first := time.Date(q.Year, time.Month(3*q.Number-2), 1, 0, 0, 0, 0, time.UTC)
	return first.AddDate(0, 0, (7-int(first.Weekday()))%7)
}

// End returns when the next quarter starts.
func (q Quarter) End() time.Time {
	return Quarter{q.Year, q.Number + 1}.Start() // time.Date turns month 13 into January
}

// Weeks returns how many weeks the quarter has, 12 to 14.
func (q Quarter) Weeks() int {
	return int(q.End().Sub(q.Start()) / week)
}

const week = 7 * 24 * time.Hour

// Week is a week of competitions, from a Sunday 00:00 UTC to the next one.
type Week struct{ Start time.Time }

// WeekOf returns the week that t is in.
func WeekOf(t time.Time) Week { return Week{weekStartOf(t)} }

// Previous returns the week before w.
func (w Week) Previous() Week { return Week{w.Start.Add(-week)} }

// Quarter returns the quarter that the week belongs to.
func (w Week) Quarter() Quarter { return QuarterOf(w.Start) }

// Number returns which week of its quarter it is, from 1.
func (w Week) Number() int { return int(w.Start.Sub(w.Quarter().Start())/week) + 1 }

// weekStartOf returns the start of the week that t is in: the last Sunday
// 00:00 UTC up to t.
func weekStartOf(t time.Time) time.Time {
	return nextWeekStart(t).AddDate(0, 0, -7)
}

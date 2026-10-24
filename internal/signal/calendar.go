package signal

import (
	"fmt"
	"sort"
	"time"
)

// Holiday is one public holiday.
type Holiday struct {
	Date string `json:"date"` // YYYY-MM-DD
	Name string `json:"name"`
}

// Calendar answers whether a date is a public holiday. Users can add or remove
// dates on top of the built-in rules (CTL-02).
type Calendar struct {
	ID      string            `json:"id"`
	Added   map[string]string `json:"added,omitempty"`
	Removed map[string]bool   `json:"removed,omitempty"`
	rules   func(year int) []Holiday
}

// NewCalendar returns the built-in calendar for id ("za" or "none").
func NewCalendar(id string) *Calendar {
	c := &Calendar{ID: id}
	if id == "za" {
		c.rules = SouthAfricanHolidays
	}
	return c
}

// Holidays lists the holidays of a year, including user changes, sorted.
func (c *Calendar) Holidays(year int) []Holiday {
	var out []Holiday
	if c.rules != nil {
		for _, h := range c.rules(year) {
			if !c.Removed[h.Date] {
				out = append(out, h)
			}
		}
	}
	for d, name := range c.Added {
		if len(d) >= 4 && d[:4] == fmt.Sprint(year) {
			out = append(out, Holiday{d, name})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Date < out[j].Date })
	return out
}

// IsHoliday reports whether date is a public holiday and its name.
func (c *Calendar) IsHoliday(date time.Time) (bool, string) {
	key := date.Format("2006-01-02")
	for _, h := range c.Holidays(date.Year()) {
		if h.Date == key {
			return true, h.Name
		}
	}
	return false, ""
}

// DayType returns weekday, saturday, sunday or holiday for a date.
func (c *Calendar) DayType(date time.Time) string {
	if ok, _ := c.IsHoliday(date); ok {
		return "holiday"
	}
	switch date.Weekday() {
	case time.Saturday:
		return "saturday"
	case time.Sunday:
		return "sunday"
	}
	return "weekday"
}

// SouthAfricanHolidays applies the Public Holidays Act: fixed dates, Good
// Friday, Family Day (Easter Monday), and the rule that a holiday falling on a
// Sunday moves the holiday to the following Monday.
func SouthAfricanHolidays(year int) []Holiday {
	date := func(m time.Month, d int) time.Time { return time.Date(year, m, d, 0, 0, 0, 0, time.UTC) }
	fixed := []struct {
		t    time.Time
		name string
	}{
		{date(time.January, 1), "New Year's Day"},
		{date(time.March, 21), "Human Rights Day"},
		{date(time.April, 27), "Freedom Day"},
		{date(time.May, 1), "Workers' Day"},
		{date(time.June, 16), "Youth Day"},
		{date(time.August, 9), "National Women's Day"},
		{date(time.September, 24), "Heritage Day"},
		{date(time.December, 16), "Day of Reconciliation"},
		{date(time.December, 25), "Christmas Day"},
		{date(time.December, 26), "Day of Goodwill"},
	}
	easter := Easter(year)
	set := map[string]string{}
	add := func(t time.Time, name string) {
		key := t.Format("2006-01-02")
		if _, ok := set[key]; ok {
			set[key] += " / " + name
			return
		}
		set[key] = name
	}
	for _, f := range fixed {
		add(f.t, f.name)
	}
	add(easter.AddDate(0, 0, -2), "Good Friday")
	add(easter.AddDate(0, 0, 1), "Family Day")
	for _, f := range fixed {
		if f.t.Weekday() == time.Sunday {
			monday := f.t.AddDate(0, 0, 1)
			if _, taken := set[monday.Format("2006-01-02")]; !taken {
				add(monday, f.name+" (observed)")
			}
		}
	}
	out := make([]Holiday, 0, len(set))
	for d, n := range set {
		out = append(out, Holiday{d, n})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Date < out[j].Date })
	return out
}

// Easter returns Easter Sunday (Gregorian) using the anonymous algorithm.
func Easter(year int) time.Time {
	a := year % 19
	b, c := year/100, year%100
	d, e := b/4, b%4
	f := (b + 8) / 25
	g := (b - f + 1) / 3
	h := (19*a + b - d - g + 15) % 30
	i, k := c/4, c%4
	l := (32 + 2*e + 2*i - h - k) % 7
	m := (a + 11*h + 22*l) / 451
	month := (h + l - 7*m + 114) / 31
	day := (h+l-7*m+114)%31 + 1
	return time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
}

// Scheduler selects the active plan of an intersection for a simulation time
// (seconds after midnight of the run's base date, possibly beyond 24 h).
type Scheduler struct {
	Entries  []ScheduleRule
	BaseDate time.Time // zero when the scenario gives a day type only
	DayType  string    // used when BaseDate is zero
	Calendar *Calendar
}

type ScheduleRule struct {
	DayTypes map[string]bool
	StartS   float64
	Plan     string
}

func parseClock(s string) (float64, error) {
	t, err := time.Parse("15:04", s)
	if err != nil {
		return 0, fmt.Errorf("invalid time %q (use HH:MM)", s)
	}
	return float64(t.Hour()*3600 + t.Minute()*60), nil
}

// dayTypeAt returns the day type for simulation time t.
func (s *Scheduler) dayTypeAt(t float64) string {
	if s.BaseDate.IsZero() || s.Calendar == nil {
		if s.DayType == "" {
			return "weekday"
		}
		return s.DayType
	}
	day := int(t / 86400)
	return s.Calendar.DayType(s.BaseDate.AddDate(0, 0, day))
}

// PlanAt returns the plan active at simulation time t. When no rule for the
// day type has started yet, the last rule of that day type applies (it
// carried over from the previous day).
func (s *Scheduler) PlanAt(t float64) string {
	dt := s.dayTypeAt(t)
	tod := t - float64(int(t/86400))*86400
	best, last := "", ""
	bestStart, lastStart := -1.0, -1.0
	for _, r := range s.Entries {
		if !r.DayTypes[dt] {
			continue
		}
		if r.StartS <= tod && r.StartS > bestStart {
			best, bestStart = r.Plan, r.StartS
		}
		if r.StartS > lastStart {
			last, lastStart = r.Plan, r.StartS
		}
	}
	if best != "" {
		return best
	}
	if last != "" {
		return last
	}
	if len(s.Entries) > 0 {
		return s.Entries[0].Plan
	}
	return ""
}

// NewScheduler builds a scheduler from an intersection's schedule.
func NewScheduler(entries []modelSchedule, base time.Time, dayType string, cal *Calendar) (*Scheduler, error) {
	s := &Scheduler{BaseDate: base, DayType: dayType, Calendar: cal}
	for _, e := range entries {
		start, err := parseClock(e.Start)
		if err != nil {
			return nil, err
		}
		types := map[string]bool{}
		for _, d := range e.DayTypes {
			types[d] = true
		}
		s.Entries = append(s.Entries, ScheduleRule{DayTypes: types, StartS: start, Plan: e.Plan})
	}
	return s, nil
}

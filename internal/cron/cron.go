// Package cron reads five-field cron schedules (minute hour day-of-month month
// day-of-week) and finds when they next fire.
//
// Fields take *, numbers, a-b ranges, /n steps and lists; months and days of
// the week also take three-letter names, and 7 is Sunday too. As in Vixie
// cron, when both day fields are restricted a day matches either one. The
// macros @hourly, @daily, @weekly, @monthly and @yearly are shorthands.
package cron

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Schedule is a parsed cron expression.
type Schedule struct {
	minute, hour, dom, month, dow uint64 // bit i set: value i matches
	domStar, dowStar              bool
}

var macros = map[string]string{
	"@hourly":   "0 * * * *",
	"@daily":    "0 0 * * *",
	"@midnight": "0 0 * * *",
	"@weekly":   "0 0 * * 0",
	"@monthly":  "0 0 1 * *",
	"@yearly":   "0 0 1 1 *",
	"@annually": "0 0 1 1 *",
}

var (
	monthNames = []string{"jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"}
	dayNames   = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}
)

// Parse reads a cron expression.
func Parse(expr string) (*Schedule, error) {
	expr = strings.TrimSpace(expr)
	if m, ok := macros[strings.ToLower(expr)]; ok {
		expr = m
	}
	f := strings.Fields(expr)
	if len(f) != 5 {
		return nil, fmt.Errorf("a schedule has five fields, minute hour day month weekday, such as 0 9 * * 1-5; %q has %d", expr, len(f))
	}
	var s Schedule
	var err error
	if s.minute, err = field(f[0], "minute", 0, 59, nil); err != nil {
		return nil, err
	}
	if s.hour, err = field(f[1], "hour", 0, 23, nil); err != nil {
		return nil, err
	}
	if s.dom, err = field(f[2], "day of the month", 1, 31, nil); err != nil {
		return nil, err
	}
	if s.month, err = field(f[3], "month", 1, 12, monthNames); err != nil {
		return nil, err
	}
	if s.dow, err = field(f[4], "day of the week", 0, 7, dayNames); err != nil {
		return nil, err
	}
	if s.dow&(1<<7) != 0 { // 7 is Sunday too
		s.dow |= 1
	}
	s.domStar, s.dowStar = f[2] == "*" || f[2] == "?", f[4] == "*" || f[4] == "?"
	return &s, nil
}

func field(text, what string, min, max int, names []string) (uint64, error) {
	var bits uint64
	num := func(v string) (int, error) {
		for i, n := range names {
			if strings.EqualFold(v, n) {
				return i + min, nil
			}
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < min || n > max {
			return 0, fmt.Errorf("the %s %q is not a number from %d to %d", what, v, min, max)
		}
		return n, nil
	}
	for _, part := range strings.Split(text, ",") {
		rng, stepText, hasStep := strings.Cut(part, "/")
		step := 1
		if hasStep {
			n, err := strconv.Atoi(stepText)
			if err != nil || n < 1 || n > max {
				return 0, fmt.Errorf("the step %q of the %s is not a number from 1 to %d", stepText, what, max)
			}
			step = n
		}
		lo, hi := min, max
		switch {
		case rng == "*" || rng == "?":
		case strings.Contains(rng, "-"):
			a, b, _ := strings.Cut(rng, "-")
			var err error
			if lo, err = num(a); err != nil {
				return 0, err
			}
			if hi, err = num(b); err != nil {
				return 0, err
			}
			if lo > hi {
				return 0, fmt.Errorf("the %s range %q goes backwards", what, rng)
			}
		default:
			n, err := num(rng)
			if err != nil {
				return 0, err
			}
			lo, hi = n, n
			if hasStep {
				hi = max
			}
		}
		for i := lo; i <= hi; i += step {
			bits |= 1 << i
		}
	}
	return bits, nil
}

func (s *Schedule) dayMatches(t time.Time) bool {
	dom := s.dom&(1<<t.Day()) != 0
	dow := s.dow&(1<<int(t.Weekday())) != 0
	if s.domStar || s.dowStar {
		return dom && dow
	}
	return dom || dow
}

// Next returns the first time after t, to the minute, that s fires in t's
// location; zero if it never does within five years (such as 0 0 30 2 *).
// Clock times that a daylight saving change skips do not fire.
func (s *Schedule) Next(t time.Time) time.Time {
	loc := t.Location()
	t = t.Truncate(time.Minute).Add(time.Minute)
	end := t.AddDate(5, 0, 0)
	for day := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc); day.Before(end); day = day.AddDate(0, 0, 1) {
		if s.month&(1<<int(day.Month())) == 0 || !s.dayMatches(day) {
			continue
		}
		for h := 0; h < 24; h++ {
			if s.hour&(1<<h) == 0 {
				continue
			}
			for m := 0; m < 60; m++ {
				if s.minute&(1<<m) == 0 {
					continue
				}
				c := time.Date(day.Year(), day.Month(), day.Day(), h, m, 0, 0, loc)
				if c.Hour() != h || c.Minute() != m || c.Day() != day.Day() { // skipped by a clock change
					continue
				}
				if !c.Before(t) {
					return c
				}
			}
		}
	}
	return time.Time{}
}

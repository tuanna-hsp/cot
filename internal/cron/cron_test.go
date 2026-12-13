package cron

import (
	"testing"
	"time"
)

func TestNext(t *testing.T) {
	utc := time.UTC
	at := func(s string) time.Time {
		v, err := time.ParseInLocation("2006-01-02 15:04", s, utc)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, c := range []struct{ expr, from, want string }{
		{"* * * * *", "2026-12-13 10:00", "2026-12-13 10:01"},
		{"0 9 * * 1-5", "2026-12-12 08:00", "2026-12-14 09:00"}, // Saturday → Monday
		{"0 9 * * mon-fri", "2026-12-14 09:00", "2026-12-15 09:00"},
		{"*/15 * * * *", "2026-12-13 10:07", "2026-12-13 10:15"},
		{"5/20 * * * *", "2026-12-13 10:26", "2026-12-13 10:45"},
		{"30 2 1 * *", "2026-12-13 00:00", "2027-01-01 02:30"},
		{"0 0 * * 7", "2026-12-13 00:00", "2026-12-20 00:00"},    // 7 is Sunday
		{"0 0 13 * fri", "2026-12-12 00:00", "2026-12-13 00:00"}, // either day field
		{"0 0 29 feb *", "2026-03-01 00:00", "2028-02-29 00:00"},
		{"@daily", "2026-12-13 10:00", "2026-12-14 00:00"},
		{"0 12 * jan,jul *", "2026-12-13 00:00", "2027-01-01 12:00"},
	} {
		s, err := Parse(c.expr)
		if err != nil {
			t.Fatalf("%s: %v", c.expr, err)
		}
		if got := s.Next(at(c.from)); !got.Equal(at(c.want)) {
			t.Errorf("%s from %s: got %s, want %s", c.expr, c.from, got.Format("2006-01-02 15:04 Mon"), c.want)
		}
	}
	if s, _ := Parse("0 0 30 2 *"); !s.Next(at("2026-01-01 00:00")).IsZero() {
		t.Error("February 30th fired")
	}
	for _, bad := range []string{"", "* * * *", "60 * * * *", "* 24 * * *", "* * 0 * *", "* * * 13 *", "* * * * 8", "5-1 * * * *", "*/0 * * * *", "a * * * *", "* * * * * *"} {
		if _, err := Parse(bad); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
}

func TestNextAcrossClockChanges(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("no time zone data")
	}
	s, _ := Parse("30 2 * * *")
	// 2:30 does not exist on 2026-03-08 in New York.
	got := s.Next(time.Date(2026, 3, 7, 12, 0, 0, 0, ny))
	if got.Day() != 9 || got.Hour() != 2 || got.Minute() != 30 {
		t.Fatalf("got %s", got)
	}
	s, _ = Parse("0 9 * * *")
	if got := s.Next(time.Date(2026, 3, 7, 12, 0, 0, 0, ny)); got.Day() != 8 || got.Hour() != 9 {
		t.Fatalf("got %s", got)
	}
}

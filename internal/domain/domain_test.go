package domain

import (
	"testing"
	"time"
)

func at(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02", s, time.Local)
	if err != nil {
		panic(err)
	}
	return t
}

func TestAddWorkdays(t *testing.T) {
	c := defaultSettings()
	c.Holidays = "2026-12-25"
	for _, x := range []struct {
		from string
		n    int64
		want string
	}{
		{"2026-12-21", 3, "2026-12-24"},
		{"2026-12-24", 1, "2026-12-28"}, // over the holiday and the weekend
		{"2026-12-26", 0, "2026-12-28"}, // a Saturday moves to Monday
		{"2026-12-28", -1, "2026-12-24"},
		{"2026-12-27", -2, "2026-12-23"},
	} {
		if got := c.AddWorkdays(at(x.from), x.n); !got.Equal(at(x.want)) {
			t.Errorf("%s %+d = %s, want %s", x.from, x.n, got.Format("2006-01-02"), x.want)
		}
	}
}

func TestCharge(t *testing.T) {
	for _, x := range []struct {
		line   Line
		pieces int64
		want   float64
	}{
		{Line{Basis: PerPiece, Price: 0.35}, 200, 70},
		{Line{Basis: PerPiece, Price: 0.35, MinCharge: 90}, 200, 90},
		{Line{Basis: PerKilo, Price: 2.4, Grams: 125}, 1000, 300},
		{Line{Basis: PerLot, Price: 180}, 5, 180},
		{Line{Basis: PerLot, Price: 180}, 0, 0},
		{Line{Basis: PerPiece, Price: 1, Rework: true}, 50, 0},
	} {
		if got := x.line.Charge(x.pieces); got != x.want {
			t.Errorf("%+v for %d = %g, want %g", x.line, x.pieces, got, x.want)
		}
	}
}

package fresh_test

import (
	"testing"
	"time"

	"github.com/Episkey-G/codecairn/internal/fresh"
	"github.com/Episkey-G/codecairn/internal/ledger"
)

func TestIsDormant(t *testing.T) {
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	old, recent := now.AddDate(0, 0, -120), now.AddDate(0, 0, -10)
	watched := ledger.Usage{Since: now.AddDate(0, 0, -200), Last: map[string]time.Time{"used": recent, "stale-use": old}}
	young := ledger.Usage{Since: now.AddDate(0, 0, -20), Last: map[string]time.Time{}}
	cases := []struct {
		name, id, status, verifiedAt string
		u                            ledger.Usage
		days                         int
		want                         bool
	}{
		{"最近用过", "used", fresh.Changed, "2026-01-01", watched, 90, false},
		{"上次用在 120 天前", "stale-use", fresh.Changed, "2026-01-01", watched, 90, true},
		{"从没用过、核实很久了", "never", fresh.Touched, "2026-01-01", watched, 90, true},
		{"从没用过、刚核实", "never", fresh.Changed, "2026-11-30", watched, 90, false},
		{"命中记录还不够 90 天", "never", fresh.Changed, "2026-01-01", young, 90, false},
		{"没过期不休眠", "stale-use", fresh.Fresh, "2026-01-01", watched, 90, false},
		{"关掉", "stale-use", fresh.Changed, "2026-01-01", watched, 0, false},
	}
	for _, c := range cases {
		if got := fresh.IsDormant(c.id, c.status, c.verifiedAt, c.u, c.days, now); got != c.want {
			t.Errorf("%s：got %v", c.name, got)
		}
	}
}

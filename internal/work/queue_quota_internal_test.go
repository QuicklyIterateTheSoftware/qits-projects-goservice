package work

import (
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

func TestWhatALimitHoldsBack(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	in := func(d time.Duration) *time.Time { at := now.Add(d); return &at }
	limit := func(window string, used float64, resets *time.Time, ago time.Duration) workspaces.ProviderQuota {
		return workspaces.ProviderQuota{Harness: "CLAUDE", Window: window, UsedPercent: used, ResetsAt: resets, ReportedAt: now.Add(-ago)}
	}
	half, week := 150*time.Minute, 7*24*time.Hour
	for name, c := range map[string]struct {
		limits []workspaces.ProviderQuota
		until  *time.Time
	}{
		"nothing is known":                       {nil, nil},
		"half of the time, half used":            {[]workspaces.ProviderQuota{limit("FIVE_HOUR", 50, in(half), 0)}, in(0)},
		"half of the time, just under":           {[]workspaces.ProviderQuota{limit("FIVE_HOUR", 49.9, in(half), 0)}, nil},
		"half of the time, 60%":                  {[]workspaces.ProviderQuota{limit("FIVE_HOUR", 60, in(half), 0)}, in(30 * time.Minute)},
		"9% in the first minute":                 {[]workspaces.ProviderQuota{limit("FIVE_HOUR", 9, in(5*time.Hour-time.Minute), 0)}, nil},
		"10% in the first minute":                {[]workspaces.ProviderQuota{limit("FIVE_HOUR", 10, in(5*time.Hour-time.Minute), 0)}, in(29 * time.Minute)},
		"90% at the end":                         {[]workspaces.ProviderQuota{limit("FIVE_HOUR", 90, in(time.Minute), 0)}, in(time.Minute)},
		"89% at the end":                         {[]workspaces.ProviderQuota{limit("FIVE_HOUR", 89, in(time.Minute), 0)}, nil},
		"the weekly limit has no pace":           {[]workspaces.ProviderQuota{limit("WEEKLY", 89.9, in(week-time.Hour), 0)}, nil},
		"90% of the weekly limit":                {[]workspaces.ProviderQuota{limit("WEEKLY", 90, in(30*time.Hour), 0)}, in(30 * time.Hour)},
		"a reset that has passed":                {[]workspaces.ProviderQuota{limit("WEEKLY", 100, in(-time.Second), time.Hour)}, nil},
		"a reset right now":                      {[]workspaces.ProviderQuota{limit("WEEKLY", 100, in(0), time.Hour)}, nil},
		"no reset, 80%":                          {[]workspaces.ProviderQuota{limit("FIVE_HOUR", 80, nil, time.Minute)}, nil},
		"no reset, 95%":                          {[]workspaces.ProviderQuota{limit("FIVE_HOUR", 95, nil, time.Hour)}, in(4 * time.Hour)},
		"no reset, a window ago":                 {[]workspaces.ProviderQuota{limit("FIVE_HOUR", 95, nil, 5*time.Hour)}, nil},
		"a clock that is behind: not begun yet":  {[]workspaces.ProviderQuota{limit("FIVE_HOUR", 20, in(5*time.Hour+10*time.Minute), 0)}, in(70 * time.Minute)},
		"a window that this service has not got": {[]workspaces.ProviderQuota{limit("MONTHLY", 100, in(time.Hour), 0)}, nil},
		"the one that ends last is said": {[]workspaces.ProviderQuota{limit("FIVE_HOUR", 95, in(time.Hour), 0),
			limit("WEEKLY", 92, in(40*time.Hour), 0)}, in(40 * time.Hour)},
	} {
		got := heldBack(c.limits, now)
		if (got == nil) != (c.until == nil) || got != nil && !got.until.Equal(*c.until) {
			t.Errorf("%s: %+v, want until %v", name, got, c.until)
		}
	}
	if got := heldBack([]workspaces.ProviderQuota{limit("FIVE_HOUR", 62.9, in(half), 0)}, now).why; got != "it has used 62% of its 5-hour limit, so it gets no new work until 2026-12-28T12:38:42Z" {
		t.Error(got)
	}
}

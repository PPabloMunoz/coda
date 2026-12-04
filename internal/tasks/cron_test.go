package tasks

import (
	"testing"
	"time"
)

func TestNextWeeklyRun(t *testing.T) {
	loc := time.UTC
	// Wednesday 2026-12-02 10:00 UTC -> next Friday 2026-12-04 03:00.
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, loc)
	got := nextWeeklyRun(now, time.Friday, 3, 0)
	want := time.Date(2026, 12, 4, 3, 0, 0, 0, loc)
	if !got.Equal(want) {
		t.Errorf("next Friday = %s, want %s", got.Format(time.RFC3339), want.Format(time.RFC3339))
	}

	// Friday before 03:00 -> same day 03:00.
	now = time.Date(2026, 12, 4, 2, 0, 0, 0, loc)
	got = nextWeeklyRun(now, time.Friday, 3, 0)
	want = time.Date(2026, 12, 4, 3, 0, 0, 0, loc)
	if !got.Equal(want) {
		t.Errorf("same Friday = %s, want %s", got.Format(time.RFC3339), want.Format(time.RFC3339))
	}

	// Friday after 03:00 -> next Friday.
	now = time.Date(2026, 12, 4, 4, 0, 0, 0, loc)
	got = nextWeeklyRun(now, time.Friday, 3, 0)
	want = time.Date(2026, 12, 11, 3, 0, 0, 0, loc)
	if !got.Equal(want) {
		t.Errorf("after Friday = %s, want %s", got.Format(time.RFC3339), want.Format(time.RFC3339))
	}

	// Exactly at 03:00 is not strictly after -> next week.
	now = time.Date(2026, 12, 4, 3, 0, 0, 0, loc)
	got = nextWeeklyRun(now, time.Friday, 3, 0)
	want = time.Date(2026, 12, 11, 3, 0, 0, 0, loc)
	if !got.Equal(want) {
		t.Errorf("at Friday 03:00 = %s, want %s", got.Format(time.RFC3339), want.Format(time.RFC3339))
	}
}

func TestEnqueueRefreshDiscographiesDedup(t *testing.T) {
	q := NewQueue(nil, nil)
	q.EnqueueRefreshDiscographies()
	q.EnqueueRefreshDiscographies()
	q.mu.Lock()
	n := 0
	for _, item := range q.items {
		if item.Key == TaskRefreshDiscographies {
			n++
		}
	}
	q.mu.Unlock()
	if n != 1 {
		t.Errorf("refresh tasks = %d, want 1", n)
	}
	if !q.HasTask(TaskRefreshDiscographies, "") {
		t.Error("HasTask should report the queued refresh")
	}
}

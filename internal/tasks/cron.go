package tasks

import (
	"context"
	"time"

	"github.com/ppablomunoz/coda/internal/utils"
)

var (
	scanRootsInterval             = 6 * time.Hour
	pruneArtistsInterval          = 24 * time.Hour
	deleteInactiveArtistsInterval = 24 * 7 * time.Hour // Once every week
	// refreshDiscographiesWeekday is the weekly all-artist discography
	// refresh: Friday at 03:00 server-local time, so new releases land
	// overnight without competing with daytime imports.
	refreshDiscographiesWeekday = time.Friday
	refreshDiscographiesHour    = 3
	refreshDiscographiesMinute  = 0
)

// schedulerQueue is the subset of the task queue the scheduler enqueues to.
type schedulerQueue interface {
	EnqueueScan(force bool)
	EnqueuePrune()
	EnqueueDeleteInactiveArtists()
	EnqueueRefreshDiscographies()
}

var _ schedulerQueue = (*Queue)(nil)

type Scheduler struct {
	queue schedulerQueue
	log   utils.Logger
}

// NewScheduler returns a Scheduler enqueueing periodic scan/prune/delete work.
func NewScheduler(q schedulerQueue, log utils.Logger) *Scheduler {
	return &Scheduler{queue: q, log: utils.OrNoop(log)}
}

// Start ticks every 6h (scan), 24h (prune), 7d (delete inactive), and every
// Friday at 03:00 local time (refresh all discographies) until ctx ends.
func (s *Scheduler) Start(ctx context.Context) {
	nextRefresh := nextWeeklyRun(time.Now(), refreshDiscographiesWeekday,
		refreshDiscographiesHour, refreshDiscographiesMinute)
	s.log.Debugf(
		"scheduler started (scan interval=%s prune interval=%s delete-inactive-artists interval=%s next discography refresh=%s)",
		scanRootsInterval, pruneArtistsInterval, deleteInactiveArtistsInterval,
		nextRefresh.Format(time.RFC3339),
	)
	scanTicker := time.NewTicker(scanRootsInterval)
	defer scanTicker.Stop()
	pruneTicker := time.NewTicker(pruneArtistsInterval)
	defer pruneTicker.Stop()
	deleteInactiveArtistsTicker := time.NewTicker(deleteInactiveArtistsInterval)
	defer deleteInactiveArtistsTicker.Stop()
	refreshTimer := time.NewTimer(time.Until(nextRefresh))
	defer refreshTimer.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-scanTicker.C:
			s.log.Debug("scheduler tick: enqueuing scan")
			s.queue.EnqueueScan(false)
		case <-pruneTicker.C:
			s.log.Debug("scheduler tick: enqueuing prune")
			s.queue.EnqueuePrune()
		case <-deleteInactiveArtistsTicker.C:
			s.log.Debug("scheduler tick: enqueuing deleting inactive artists")
			s.queue.EnqueueDeleteInactiveArtists()
		case <-refreshTimer.C:
			s.log.Debug("scheduler tick: enqueuing discography refresh")
			s.queue.EnqueueRefreshDiscographies()
			nextRefresh = nextWeeklyRun(time.Now(), refreshDiscographiesWeekday,
				refreshDiscographiesHour, refreshDiscographiesMinute)
			refreshTimer.Reset(time.Until(nextRefresh))
			s.log.Debugf("scheduler next discography refresh=%s",
				nextRefresh.Format(time.RFC3339))
		}
	}
}

// nextWeeklyRun returns the next local-time occurrence of weekday at
// hour:minute strictly after now.
func nextWeeklyRun(now time.Time, weekday time.Weekday, hour, minute int) time.Time {
	candidate := time.Date(now.Year(), now.Month(), now.Day(), hour, minute, 0, 0, now.Location())
	delta := (int(weekday) - int(candidate.Weekday()) + 7) % 7
	candidate = candidate.AddDate(0, 0, delta)
	if !candidate.After(now) {
		candidate = candidate.AddDate(0, 0, 7)
	}
	return candidate
}

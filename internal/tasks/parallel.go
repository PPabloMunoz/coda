package tasks

import (
	"context"
	"sync"
)

// parallelEach runs fn for every item with up to workers goroutines and
// returns only when all started work finished, so the queue never advances
// to the next task early. Workers never log or touch shared stats; the
// caller folds indexed outcomes sequentially after the wait so output stays
// deterministic. A canceled context stops feeding new items; in-flight work
// runs to completion. Callers must tolerate unstarted slots when the
// context fires mid-feed.
func parallelEach[T any](ctx context.Context, items []T, workers int, fn func(context.Context, T)) {
	if workers < 1 {
		workers = 1
	}
	if len(items) < workers {
		workers = len(items)
	}
	if workers <= 1 {
		for _, item := range items {
			select {
			case <-ctx.Done():
				return
			default:
			}
			fn(ctx, item)
		}
		return
	}
	jobs := make(chan int)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				fn(ctx, items[idx])
			}
		}()
	}
feed:
	for i := range items {
		select {
		case <-ctx.Done():
			break feed
		case jobs <- i:
		}
	}
	close(jobs)
	wg.Wait()
}

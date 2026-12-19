package utils

import (
	"context"
	"fmt"
	"io"
	"sync"
)

// KeyedMutex is a set of named mutexes: Lock serializes callers per key
// while different keys proceed in parallel. Unlike a sync.Map of
// *sync.Mutex entries, entries are reference-counted and evicted as soon
// as the last holder/waiter for a key leaves, so a long-lived process
// does not accumulate one entry per key ever touched. Lock also honors
// ctx: a waiter whose context is canceled stops waiting instead of
// stacking behind the holder (and its reference is cleaned up).
//
// The zero value is ready to use. Lock returns an idempotent unlock
// func; the caller must invoke it exactly when the critical section ends.
type KeyedMutex[K comparable] struct {
	mu      sync.Mutex
	entries map[K]*keyedMutexEntry
}

type keyedMutexEntry struct {
	// sem holds at most one token: sending acquires the mutex, receiving
	// releases it. A channel (not sync.Mutex) so acquisition can select
	// on ctx.Done().
	sem chan struct{}
	// refs counts current holders plus waiters. Increments happen under
	// KeyedMutex.mu before blocking, decrements after releasing, so an
	// entry is only evicted (refs == 0) when nobody holds or waits on it
	// and a fresh entry for the key can safely replace it.
	refs int
}

// Lock acquires the mutex for key, waiting until it is free or ctx is
// canceled. On success it returns the unlock func for the section.
func (k *KeyedMutex[K]) Lock(ctx context.Context, key K) (func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	k.mu.Lock()
	if k.entries == nil {
		k.entries = make(map[K]*keyedMutexEntry)
	}
	e, ok := k.entries[key]
	if !ok {
		e = &keyedMutexEntry{sem: make(chan struct{}, 1)}
		k.entries[key] = e
	}
	e.refs++
	k.mu.Unlock()

	select {
	case e.sem <- struct{}{}:
	case <-ctx.Done():
		k.releaseRef(key, e)
		return nil, fmt.Errorf("utils: wait for lock: %w", ctx.Err())
	}
	// Both cases ready: Go may have chosen the send even though ctx is
	// already done. Hand the token back instead of entering the section
	// on a dead context.
	if err := ctx.Err(); err != nil {
		<-e.sem
		k.releaseRef(key, e)
		return nil, fmt.Errorf("utils: wait for lock: %w", err)
	}

	var once sync.Once
	return func() {
		once.Do(func() {
			<-e.sem
			k.releaseRef(key, e)
		})
	}, nil
}

// releaseRef drops one holder/waiter reference, evicting the entry when
// the last reference goes away.
func (k *KeyedMutex[K]) releaseRef(key K, e *keyedMutexEntry) {
	k.mu.Lock()
	defer k.mu.Unlock()
	e.refs--
	if e.refs == 0 {
		delete(k.entries, key)
	}
}

// CopyWithContext copies src to dst like io.Copy, but checks ctx between
// chunks so a canceled context aborts the copy instead of running to
// completion. A Read already in flight still runs to its own return
// (filesystems can block there regardless); the check bounds the extra
// work to one chunk past cancellation.
func CopyWithContext(ctx context.Context, dst io.Writer, src io.Reader) error {
	if ctx == nil {
		ctx = context.Background()
	}
	buf := make([]byte, 32<<10)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, rerr := src.Read(buf)
		if n > 0 {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return werr
			}
		}
		if rerr != nil {
			if rerr == io.EOF {
				return nil
			}
			return rerr
		}
	}
}

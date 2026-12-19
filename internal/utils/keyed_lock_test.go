package utils

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
)

func (k *KeyedMutex[K]) entryCount() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return len(k.entries)
}

func TestKeyedMutexSerializesSameKey(t *testing.T) {
	km := &KeyedMutex[string]{}
	const goroutines, perGoroutine = 8, 25

	// Deliberately unlocked: only the keyed mutex makes the
	// read-modify-write lossless.
	counter := 0
	var wg sync.WaitGroup
	for range goroutines {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range perGoroutine {
				unlock, err := km.Lock(context.Background(), "same")
				if err != nil {
					t.Errorf("Lock: %v", err)
					return
				}
				counter++
				unlock()
			}
		}()
	}
	wg.Wait()
	if counter != goroutines*perGoroutine {
		t.Errorf("counter = %d, want %d (lost updates mean the lock did not serialize)",
			counter, goroutines*perGoroutine)
	}
	if got := km.entryCount(); got != 0 {
		t.Errorf("entries after all releases = %d, want 0 (eviction leak)", got)
	}
}

func TestKeyedMutexDifferentKeysDoNotBlock(t *testing.T) {
	km := &KeyedMutex[string]{}
	unlockA, err := km.Lock(context.Background(), "a")
	if err != nil {
		t.Fatalf("Lock a: %v", err)
	}
	defer unlockA()

	// "b" must acquire immediately while "a" is held; a canceled-ctx
	// attempt proves no waiting happened (it would still succeed here,
	// so use a done channel with a goroutine instead).
	done := make(chan func(), 1)
	go func() {
		unlockB, err := km.Lock(context.Background(), "b")
		if err != nil {
			t.Errorf("Lock b: %v", err)
			done <- func() {}
			return
		}
		done <- unlockB
	}()
	unlockB := <-done
	unlockB()

	if got := km.entryCount(); got != 1 {
		t.Errorf("entries = %d, want 1 (only a held)", got)
	}
}

func TestKeyedMutexContextCancelWhileWaiting(t *testing.T) {
	km := &KeyedMutex[string]{}
	unlock, err := km.Lock(context.Background(), "k")
	if err != nil {
		t.Fatalf("Lock: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := km.Lock(ctx, "k"); !errors.Is(err, context.Canceled) {
		t.Errorf("Lock with canceled ctx err = %v, want context.Canceled", err)
	}
	// The failed waiter's reference must be cleaned up: releasing the
	// holder evicts the entry entirely.
	unlock()
	if got := km.entryCount(); got != 0 {
		t.Errorf("entries after cancel + release = %d, want 0", got)
	}

	// A waiter canceled mid-wait also leaves nothing behind, and the key
	// is immediately reusable.
	unlock, err = km.Lock(context.Background(), "k")
	if err != nil {
		t.Fatalf("re-Lock: %v", err)
	}
	wctx, wcancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, err := km.Lock(wctx, "k")
		errCh <- err
	}()
	wcancel()
	if err := <-errCh; !errors.Is(err, context.Canceled) {
		t.Errorf("waiting Lock err = %v, want context.Canceled", err)
	}
	unlock()
	if got := km.entryCount(); got != 0 {
		t.Errorf("entries after mid-wait cancel + release = %d, want 0", got)
	}
}

type cancelOnWriteWriter struct {
	bytes.Buffer
	cancel context.CancelFunc
	called bool
}

func (w *cancelOnWriteWriter) Write(p []byte) (int, error) {
	if !w.called {
		w.called = true
		w.cancel()
	}
	return w.Buffer.Write(p)
}

func TestCopyWithContext(t *testing.T) {
	ctx := context.Background()
	var dst bytes.Buffer
	if err := CopyWithContext(ctx, &dst, strings.NewReader("hello world")); err != nil {
		t.Fatalf("CopyWithContext: %v", err)
	}
	if dst.String() != "hello world" {
		t.Errorf("copied = %q, want %q", dst.String(), "hello world")
	}

	// Pre-canceled: nothing is read.
	cctx, ccancel := context.WithCancel(context.Background())
	ccancel()
	dst.Reset()
	if err := CopyWithContext(cctx, &dst, strings.NewReader("hello")); !errors.Is(err, context.Canceled) {
		t.Errorf("pre-canceled copy err = %v, want context.Canceled", err)
	}
	if dst.Len() != 0 {
		t.Errorf("pre-canceled copy wrote %d bytes, want 0", dst.Len())
	}

	// Canceled between chunks: the next chunk check aborts instead of
	// draining the reader.
	wctx, wcancel := context.WithCancel(context.Background())
	defer wcancel()
	cw := &cancelOnWriteWriter{cancel: wcancel}
	big := strings.Repeat("x", 64<<10)
	if err := CopyWithContext(wctx, cw, strings.NewReader(big)); !errors.Is(err, context.Canceled) {
		t.Errorf("mid-copy cancel err = %v, want context.Canceled", err)
	}
	if cw.Len() >= len(big) {
		t.Errorf("mid-copy cancel wrote %d of %d bytes, want early stop", cw.Len(), len(big))
	}
}

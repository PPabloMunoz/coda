package tags

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
)

// TestPooledModuleReuse pins the pool contract: a released instance for a
// dir is handed out again for the same dir/mode, while a discarded one
// (error/panic path in withPooledModule) is never reused.
func TestPooledModuleReuse(t *testing.T) {
	dir := t.TempDir()

	first, err := acquireModule(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	releaseModule(first, false)

	second, err := acquireModule(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	if second != first {
		t.Fatalf("expected pooled instance reuse, got a fresh one")
	}

	// Discard (the error path): next acquire must be a different instance.
	releaseModule(second, true)
	third, err := acquireModule(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseModule(third, true)
	if third == first {
		t.Fatalf("discarded instance was reused")
	}

	// A different mount mode never shares an instance.
	rw, err := acquireModule(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseModule(rw, true)
	if rw == third {
		t.Fatalf("read-write acquire returned the read-only instance")
	}
}

// TestPooledConcurrentReads hammers the pool from many goroutines on the
// same file; every read must observe the same tags. Run under -race in CI.
func TestPooledConcurrentReads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "song.wav")
	writeWav(t, path)
	if err := WriteTags(context.Background(), path, map[string][]string{"TITLE": {"Pooled"}, "ARTIST": {"Poolers"}}); err != nil {
		t.Fatal(err)
	}

	const workers = 16
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 10 {
				snap, err := Read(context.Background(), path)
				if err != nil {
					errs <- err
					return
				}
				if snap.Title != "Pooled" || snap.ArtistRaw != "Poolers" {
					errs <- fmt.Errorf("title=%q artist=%q, want Pooled/Poolers", snap.Title, snap.ArtistRaw)
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent read: %v", err)
		}
	}
}

// TestReadAudioProperties pins the pooled properties decode against a
// known WAV (mono, 44.1kHz, 16-bit, 100ms): every reported field must
// land in the right slot of the guest struct.
func TestReadAudioProperties(t *testing.T) {
	path := filepath.Join(t.TempDir(), "song.wav")
	writeWav(t, path)

	props, err := ReadAudioProperties(context.Background(), path)
	if err != nil {
		t.Fatalf("ReadAudioProperties = %v", err)
	}
	if props.Format != "wav" || props.InnerCodec != "pcm" {
		t.Errorf("format/codec = %q/%q, want wav/pcm", props.Format, props.InnerCodec)
	}
	if props.SampleRate != 44100 || props.Channels != 1 || props.BitDepth != 16 {
		t.Errorf("sample/channels/depth = %d/%d/%d, want 44100/1/16",
			props.SampleRate, props.Channels, props.BitDepth)
	}
	if props.DurationMs < 90 || props.DurationMs > 110 {
		t.Errorf("duration = %dms, want ~100ms", props.DurationMs)
	}
	if props.BitRate < 700 || props.BitRate > 710 {
		t.Errorf("bitrate = %d kbps, want ~705 (44100*16/1000)", props.BitRate)
	}
}

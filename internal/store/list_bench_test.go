package store

import (
	"context"
	"fmt"
	"testing"

	"github.com/ppablomunoz/coda/internal/tags"
)

// BenchmarkListQueries measures the list endpoints' COUNT + page queries at
// catalog scale (20k files, 5k artists): default sort pages and
// diacritic-insensitive text searches.
func BenchmarkListQueries(b *testing.B) {
	root := b.TempDir()
	st, err := NewStore(root+"/bench.db", []string{root}, testBenchLog())
	if err != nil {
		b.Fatalf("NewStore = %v", err)
	}
	b.Cleanup(st.Close)
	if err := st.AddRootDirs(ctx()); err != nil {
		b.Fatalf("AddRootDirs = %v", err)
	}
	prev := syncReadTags
	stubSyncProperties(b)
	syncReadTags = func(_ context.Context, path string) (*tags.Snapshot, error) { return &tags.Snapshot{}, nil }
	defer func() { syncReadTags = prev }()

	const nFiles = 20000
	files := make([]ScannedFile, 0, nFiles)
	for i := 0; i < nFiles; i++ {
		files = append(files, ScannedFile{
			LibraryRoot: root,
			Path:        fmt.Sprintf("%s/artist%03d/album%03d/track%05d.mp3", root, i%100, (i/100)%100, i),
			SizeBytes:   int64(1000 + i), MtimeNs: int64(1000 + i), FormatHint: "mp3",
		})
	}
	if _, err := st.SyncLocalFiles(ctx(), files, "2024-06-01 00:00:00", SyncOptions{}); err != nil {
		b.Fatalf("seed files = %v", err)
	}
	// 5000 artists in one tx.
	tx, err := st.db.BeginTx(ctx(), nil)
	if err != nil {
		b.Fatal(err)
	}
	stmt, err := tx.Prepare(`INSERT INTO artists(id, name, sort_name, active, in_library) VALUES (?, ?, ?, 1, 1)`)
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = stmt.Close() }()
	for i := 0; i < 5000; i++ {
		name := fmt.Sprintf("Artist %04d", i)
		if i%50 == 0 {
			name = fmt.Sprintf("Sofía Artist %04d", i)
		}
		if _, err := stmt.Exec(benchMBID(i), name, fmt.Sprintf("Artist %04d, Sofía", i)); err != nil {
			b.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		b.Fatal(err)
	}

	b.Run("files-default-page", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			if _, _, err := st.ListFiles(ctx(), FileListOptions{PageOptions: PageOptions{Limit: 20}}); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("files-q-nomatch", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			if _, _, err := st.ListFiles(ctx(), FileListOptions{SearchOptions: SearchOptions{Query: "zzqqxnomatch"}, PageOptions: PageOptions{Limit: 20}}); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("files-q-tail", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			if _, _, err := st.ListFiles(ctx(), FileListOptions{SearchOptions: SearchOptions{Query: "track19999"}, PageOptions: PageOptions{Limit: 20}}); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("artists-default-page", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			if _, _, err := st.ListArtists(ctx(), ArtistListOptions{PageOptions: PageOptions{Limit: 20}}); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("artists-q-accent", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			if _, _, err := st.ListArtists(ctx(), ArtistListOptions{SearchOptions: SearchOptions{Query: "sofia artist 4950"}, PageOptions: PageOptions{Limit: 20}}); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("artists-q-nomatch", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			if _, _, err := st.ListArtists(ctx(), ArtistListOptions{SearchOptions: SearchOptions{Query: "zzqqx"}, PageOptions: PageOptions{Limit: 20}}); err != nil {
				b.Fatal(err)
			}
		}
	})
}

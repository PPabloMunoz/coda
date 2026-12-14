package store

import (
	"fmt"
	"testing"

	"github.com/ppablomunoz/coda/internal/tags"
)

func benchMBID(n int) string { return fmt.Sprintf("%08x-0000-4000-8000-%012x", n, n) }

func BenchmarkSuggestTracks(b *testing.B) {
	st, err := NewStore(b.TempDir()+"/bench.db", nil, testBenchLog())
	if err != nil {
		b.Fatalf("NewStore = %v", err)
	}
	b.Cleanup(st.Close)
	const nArtists, nReleases, nTracks = 100, 2000, 10
	for i := 0; i < nArtists; i++ {
		if err := st.CreateArtist(ctx(), Artist{ID: benchMBID(100000 + i), Name: fmt.Sprintf("Artist %03d", i)}); err != nil {
			b.Fatalf("CreateArtist = %v", err)
		}
	}
	releases := make([]FullReleaseParams, 0, nReleases)
	for r := 0; r < nReleases; r++ {
		artistID := benchMBID(100000 + (r % nArtists))
		credit := testCredit(artistID, fmt.Sprintf("Artist %03d", r%nArtists))
		rel := FullReleaseParams{
			ID: benchMBID(200000 + r), Title: fmt.Sprintf("Album Title Number %d", r),
			Credit: credit,
			Group:  ReleaseGroupParams{ID: benchMBID(300000 + r), Title: fmt.Sprintf("Group Title %d", r), Type: "album", Credit: credit},
		}
		for t := 0; t < nTracks; t++ {
			title := fmt.Sprintf("Track Word%d Song%d", r, t)
			if r%500 == 0 && t == 0 {
				title = "Sofía Café Noche"
			}
			rel.Tracks = append(rel.Tracks, TrackParams{
				ID: benchMBID(400000 + r*nTracks + t), ReleaseID: rel.ID, Disc: 1,
				Position: t + 1, Number: fmt.Sprintf("%d", t+1), Title: title,
				Credit: credit, RecordingID: benchMBID(600000 + r*nTracks + t),
			})
		}
		releases = append(releases, rel)
	}
	if err := st.SaveDiscography(ctx(), releases); err != nil {
		b.Fatalf("SaveDiscography = %v", err)
	}
	lateTrack := releases[nReleases-1].Tracks[3]

	b.Run("unmatched", func(b *testing.B) {
		snap := &tags.Snapshot{Title: "Zzqqxwindow", Album: "Qqxxenalbum", Artists: []string{"Nobody Matching"}}
		for i := 0; i < b.N; i++ {
			if _, err := st.SuggestTracks(ctx(), SuggestOptions{Snapshot: snap}); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("title-hit-late", func(b *testing.B) {
		snap := &tags.Snapshot{Title: lateTrack.Title, Artists: []string{"Artist 099"}}
		for i := 0; i < b.N; i++ {
			if _, err := st.SuggestTracks(ctx(), SuggestOptions{Snapshot: snap}); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("accent-fold-hit", func(b *testing.B) {
		snap := &tags.Snapshot{Title: "sofia cafe noche", Artists: []string{"Artist 000"}}
		for i := 0; i < b.N; i++ {
			if _, err := st.SuggestTracks(ctx(), SuggestOptions{Snapshot: snap}); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("exact-mbid", func(b *testing.B) {
		snap := &tags.Snapshot{MBReleaseTrackID: lateTrack.ID}
		for i := 0; i < b.N; i++ {
			if _, err := st.SuggestTracks(ctx(), SuggestOptions{Snapshot: snap}); err != nil {
				b.Fatal(err)
			}
		}
	})
}

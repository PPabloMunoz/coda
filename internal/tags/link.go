package tags

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"go.senan.xyz/taglib"
)

type LinkInfo struct {
	Title, Album, ArtistDisplay, AlbumArtistDisplay, Date string
	Artists, AlbumArtists, MBArtistIDs, MBAlbumArtistIDs  []string
	TrackNumber, DiscNumber                               int
	// DiscTotal is the highest disc number on the release (1 for single-disc).
	// It drives filename formatting only; tags still write DiscNumber.
	DiscTotal int
	// FolderArtist is the library folder name source: the canonical name of
	// the first artist of the release-group credit (falling back to release,
	// then track credit). Tags still carry the full credited names.
	FolderArtist                                             string
	MBTrackID, MBReleaseTrackID, MBAlbumID, MBReleaseGroupID string
	ReleaseType, ReleaseStatus                               string
}

// LinkKeys are the only keys link writes, and the only ones unlink clears.
func LinkKeys() []string {
	return []string{
		taglib.Title, taglib.Album, taglib.Artist, taglib.Artists,
		taglib.AlbumArtist, albumArtistsKey,
		taglib.TrackNumber, taglib.DiscNumber, taglib.Date,
		taglib.MusicBrainzTrackID, taglib.MusicBrainzReleaseTrackID,
		taglib.MusicBrainzAlbumID, taglib.MusicBrainzReleaseGroupID,
		taglib.MusicBrainzArtistID, taglib.MusicBrainzAlbumArtistID,
		taglib.ReleaseType, taglib.ReleaseStatus,
	}
}

// SnapshotFromLink builds a write-ready Snapshot from link info for tags.ToMap.
func SnapshotFromLink(info *LinkInfo) *Snapshot {
	s := &Snapshot{
		Title:            info.Title,
		Album:            info.Album,
		ArtistRaw:        info.ArtistDisplay,
		Artists:          info.Artists,
		AlbumArtist:      info.AlbumArtistDisplay,
		AlbumArtists:     info.AlbumArtists,
		TrackNumber:      info.TrackNumber,
		DiscNumber:       info.DiscNumber,
		Date:             info.Date,
		MBTrackID:        info.MBTrackID,
		MBReleaseTrackID: info.MBReleaseTrackID,
		MBAlbumID:        info.MBAlbumID,
		MBReleaseGroupID: info.MBReleaseGroupID,
		MBArtistIDs:      info.MBArtistIDs,
		MBAlbumArtistIDs: info.MBAlbumArtistIDs,
		ReleaseType:      info.ReleaseType,
		ReleaseStatus:    info.ReleaseStatus,
	}
	return s
}

// ToMap converts s to a taglib map with only LinkKeys, skipping blanks and zero numbers.
func ToMap(s *Snapshot) map[string][]string {
	out := map[string][]string{}
	put := func(k, v string) {
		if strings.TrimSpace(v) != "" {
			out[k] = []string{v}
		}
	}
	put(taglib.Title, s.Title)
	put(taglib.Album, s.Album)
	put(taglib.Artist, s.ArtistRaw)
	put(taglib.AlbumArtist, s.AlbumArtist)
	if len(s.AlbumArtists) > 0 {
		out[albumArtistsKey] = append([]string(nil), s.AlbumArtists...)
	}
	put(taglib.Date, s.Date)
	put(taglib.MusicBrainzTrackID, s.MBTrackID)
	put(taglib.MusicBrainzReleaseTrackID, s.MBReleaseTrackID)
	put(taglib.MusicBrainzAlbumID, s.MBAlbumID)
	put(taglib.MusicBrainzReleaseGroupID, s.MBReleaseGroupID)
	put(taglib.ReleaseType, s.ReleaseType)
	put(taglib.ReleaseStatus, s.ReleaseStatus)
	if len(s.Artists) > 0 {
		out[taglib.Artists] = s.Artists
	}
	if s.TrackNumber > 0 {
		out[taglib.TrackNumber] = []string{strconv.Itoa(s.TrackNumber)}
	}
	if s.DiscNumber > 0 {
		out[taglib.DiscNumber] = []string{strconv.Itoa(s.DiscNumber)}
	}
	if len(s.MBArtistIDs) > 0 {
		out[taglib.MusicBrainzArtistID] = append([]string(nil), s.MBArtistIDs...)
	}
	if len(s.MBAlbumArtistIDs) > 0 {
		out[taglib.MusicBrainzAlbumArtistID] = append([]string(nil), s.MBAlbumArtistIDs...)
	}
	return out
}

// WriteTags writes tags to path and normalizes MP3 TXXX descriptions to
// Picard casing. Both passes land on a temp copy that replaces path
// atomically, so a crash mid-write cannot corrupt the file.
func WriteTags(ctx context.Context, path string, tags map[string][]string) error {
	return WriteTagsAndCover(ctx, path, tags, nil)
}

// WriteTagsAndCover writes tags and, when img is non-empty, the front cover
// in a single atomic temp-copy + rename. A nil or empty img skips the cover
// pass, making this a single-rewrite tags-only write. TagLib tag writes
// preserve existing pictures, and the MP3 TXXX normalization runs between
// the two TagLib calls, so the combined result matches the old sequential
// WriteTags + WriteCover pair with one file copy and one ownership
// preservation instead of two. The temp file is not fsynced before rename
// (experiment to cut NAS round-trips).
func WriteTagsAndCover(ctx context.Context, path string, tags map[string][]string, img []byte) error {
	return mutate(ctx, path, func(ctx context.Context, tmp string) error {
		if err := writeTagsPooled(ctx, tmp, tags, 0); err != nil {
			return fmt.Errorf("tags: write %q: %w", path, err)
		}
		if err := normalizeMP3TXXX(ctx, tmp); err != nil {
			return fmt.Errorf("tags: write %q: %w", path, err)
		}
		if len(img) > 0 {
			if err := writeImagePooled(ctx, tmp, img); err != nil {
				return fmt.Errorf("tags: write cover %q: %w", path, err)
			}
		}
		return nil
	})
}

// ClearTags removes only LinkKeys from path, preserving all other frames
// (including the embedded cover), then normalizes MP3 TXXX. The
// read-modify-write runs on a temp copy of path that replaces it
// atomically.
func ClearTags(ctx context.Context, path string) error {
	return ClearTagsAndCover(ctx, path, false)
}

// ClearTagsAndCoverInPlace clears LinkKeys by editing path directly, with
// no temp copy, fsync, chmod, chown, or rename. When withCover is true it
// also removes the embedded front cover, but only when the file actually
// has one (a coverless file skips the image pass entirely). Experiment to
// cut NAS round-trips: a crash mid-write can corrupt the audio file itself,
// unlike the temp-copy mutate path. Callers still serialize on the
// per-path lock.
func ClearTagsAndCoverInPlace(ctx context.Context, path string, withCover bool) error {
	unlock, err := fileLocks.Lock(ctx, filepath.Clean(path))
	if err != nil {
		return fmt.Errorf("tags: lock %q: %w", path, err)
	}
	defer unlock()

	raw, err := readTagsPooled(ctx, path)
	if err != nil {
		return fmt.Errorf("tags: read %q: %w", path, err)
	}
	for _, k := range LinkKeys() {
		delete(raw, k)
	}
	if err := writeTagsPooled(ctx, path, raw, uint8(taglib.Clear)); err != nil {
		return fmt.Errorf("tags: clear %q: %w", path, err)
	}
	if err := normalizeMP3TXXX(ctx, path); err != nil {
		return fmt.Errorf("tags: clear %q: %w", path, err)
	}
	if withCover {
		img, imgErr := readImagePooled(ctx, path)
		if imgErr != nil || len(img) > 0 {
			if err := writeImagePooled(ctx, path, nil); err != nil {
				return fmt.Errorf("tags: clear cover %q: %w", path, err)
			}
		}
	}
	return nil
}

// ClearTagsAndCover clears LinkKeys in a single temp-copy + rename. When
// withCover is true it also removes the embedded front cover in the same
// rewrite; when false the cover is preserved and no image pass runs.
func ClearTagsAndCover(ctx context.Context, path string, withCover bool) error {
	return mutate(ctx, path, func(ctx context.Context, tmp string) error {
		raw, err := readTagsPooled(ctx, tmp)
		if err != nil {
			return fmt.Errorf("tags: read %q: %w", path, err)
		}
		for _, k := range LinkKeys() {
			delete(raw, k)
		}
		if err := writeTagsPooled(ctx, tmp, raw, uint8(taglib.Clear)); err != nil {
			return fmt.Errorf("tags: clear %q: %w", path, err)
		}
		if err := normalizeMP3TXXX(ctx, tmp); err != nil {
			return fmt.Errorf("tags: clear %q: %w", path, err)
		}
		if withCover {
			if err := writeImagePooled(ctx, tmp, nil); err != nil {
				return fmt.Errorf("tags: clear cover %q: %w", path, err)
			}
		}
		return nil
	})
}

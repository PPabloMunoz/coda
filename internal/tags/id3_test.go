package tags

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/bogem/id3v2/v2"
	"go.senan.xyz/taglib"
)

const testAlbumID = "aa768ef0-3c9c-4cb9-a504-47ae65c29653"

// seedMP3 creates an ID3-only .mp3 file with the given TXXX frames.
// Both libraries read such files, so no real audio or gitignored
// testdata is needed.
func seedMP3(t *testing.T, frames []id3v2.UserDefinedTextFrame) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "song.mp3")
	if err := os.WriteFile(path, []byte{}, 0o644); err != nil {
		t.Fatalf("write empty mp3: %v", err)
	}
	tag, err := id3v2.Open(path, id3v2.Options{Parse: false})
	if err != nil {
		t.Fatalf("id3v2.Open = %v", err)
	}
	tag.SetVersion(4)
	for _, f := range frames {
		tag.AddUserDefinedTextFrame(f)
	}
	if err := tag.Save(); err != nil {
		t.Fatalf("tag.Save = %v", err)
	}
	_ = tag.Close()
	return path
}

// taglibValue reads a single TXXX-backed property via TagLib.
func taglibValue(t *testing.T, path, key string) []string {
	t.Helper()
	raw, err := taglib.ReadTags(path)
	if err != nil {
		t.Fatalf("taglib.ReadTags = %v", err)
	}
	return raw[key]
}

// txxxFrames returns the parsed TXXX frames for description assertions.
func txxxFrames(t *testing.T, path string) []id3v2.UserDefinedTextFrame {
	t.Helper()
	tag, err := id3v2.Open(path, id3v2.Options{Parse: true})
	if err != nil {
		t.Fatalf("id3v2.Open = %v", err)
	}
	defer func() { _ = tag.Close() }()
	var out []id3v2.UserDefinedTextFrame
	for _, f := range tag.GetFrames("TXXX") {
		frame, ok := f.(id3v2.UserDefinedTextFrame)
		if !ok {
			t.Fatalf("TXXX frame has type %T, want UserDefinedTextFrame", f)
		}
		out = append(out, frame)
	}
	return out
}

// TestNormalizeMP3TXXXRepairsUTF16Duplicate reproduces the Navidrome split:
// a pre-existing UTF-16 Picard-cased frame plus TagLib's uppercase UTF-8
// frame. Before the UTF-8 forcing fix, the re-added UTF-16BE frame came
// back from TagLib as mojibake ("þ＀愀愀…"), so Navidrome could not use the
// MusicBrainz album ID and split the album in two.
func TestNormalizeMP3TXXXRepairsUTF16Duplicate(t *testing.T) {
	path := seedMP3(t, []id3v2.UserDefinedTextFrame{
		{Encoding: id3v2.EncodingUTF16, Description: "MusicBrainz Album Id", Value: testAlbumID},
		{Encoding: id3v2.EncodingUTF8, Description: "MUSICBRAINZ ALBUM ID", Value: testAlbumID},
	})

	if err := normalizeMP3TXXX(context.Background(), path); err != nil {
		t.Fatalf("normalizeMP3TXXX = %v", err)
	}

	if got := taglibValue(t, path, "MUSICBRAINZ_ALBUMID"); len(got) != 1 || got[0] != testAlbumID {
		t.Errorf("taglib MUSICBRAINZ_ALBUMID = %q, want [%q]", got, testAlbumID)
	}

	var matched []id3v2.UserDefinedTextFrame
	for _, f := range txxxFrames(t, path) {
		if f.Description == "MusicBrainz Album Id" {
			matched = append(matched, f)
		}
	}
	if len(matched) != 1 {
		t.Fatalf("MusicBrainz Album Id frames = %d, want 1 (merged): %v", len(matched), matched)
	}
	if !matched[0].Encoding.Equals(id3v2.EncodingUTF8) {
		t.Errorf("merged frame encoding = %v, want UTF-8", matched[0].Encoding)
	}
	if got := splitTXXXValues(matched[0].Value); len(got) != 1 || got[0] != testAlbumID {
		t.Errorf("merged frame values = %q, want [%q]", got, testAlbumID)
	}
}

// TestNormalizeMP3TXXXRepairsCasedUTF16Only covers frames that already
// have Picard casing but are stored as UTF-16. They previously skipped
// the rewrite entirely (changed stayed false) and kept the unreadable
// encoding.
func TestNormalizeMP3TXXXRepairsCasedUTF16Only(t *testing.T) {
	path := seedMP3(t, []id3v2.UserDefinedTextFrame{
		{Encoding: id3v2.EncodingUTF16, Description: "MusicBrainz Album Id", Value: testAlbumID},
	})

	if err := normalizeMP3TXXX(context.Background(), path); err != nil {
		t.Fatalf("normalizeMP3TXXX = %v", err)
	}

	if got := taglibValue(t, path, "MUSICBRAINZ_ALBUMID"); len(got) != 1 || got[0] != testAlbumID {
		t.Errorf("taglib MUSICBRAINZ_ALBUMID = %q, want [%q]", got, testAlbumID)
	}
	for _, f := range txxxFrames(t, path) {
		if f.Description == "MusicBrainz Album Id" && !f.Encoding.Equals(id3v2.EncodingUTF8) {
			t.Errorf("frame encoding = %v, want UTF-8", f.Encoding)
		}
	}
}

// TestNormalizeMP3TXXXMergesMultiValue verifies duplicate descriptions
// that differ only by casing keep every distinct value after the merge.
func TestNormalizeMP3TXXXMergesMultiValue(t *testing.T) {
	const otherID = "e8979f75-9110-4df8-ac70-898898d080d1"
	path := seedMP3(t, []id3v2.UserDefinedTextFrame{
		{Encoding: id3v2.EncodingUTF8, Description: "MUSICBRAINZ ARTIST ID", Value: testAlbumID},
		{Encoding: id3v2.EncodingUTF8, Description: "MusicBrainz Artist Id", Value: otherID},
	})

	if err := normalizeMP3TXXX(context.Background(), path); err != nil {
		t.Fatalf("normalizeMP3TXXX = %v", err)
	}

	got := taglibValue(t, path, "MUSICBRAINZ_ARTISTID")
	if len(got) != 2 || got[0] != testAlbumID || got[1] != otherID {
		t.Errorf("taglib MUSICBRAINZ_ARTISTID = %q, want [%q %q]", got, testAlbumID, otherID)
	}
}

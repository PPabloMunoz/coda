package server

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"

	apperrors "github.com/ppablomunoz/coda/internal/errors"
	"github.com/ppablomunoz/coda/internal/store"
	"github.com/ppablomunoz/coda/internal/tags"
	"github.com/ppablomunoz/coda/internal/tasks"
	"github.com/ppablomunoz/coda/internal/utils"
)

// getLocalFiles lists scanned files with linked/unlinked, query, format, and track filters.
func (h *Handler) getLocalFiles(c *gin.Context) {
	ctx := c.Request.Context()

	linked, err := parseOptionalBool(c.Query("linked"))
	if err != nil {
		h.writeAppError(c, err)
		return
	}
	if linked == nil && c.Query("unlink") != "" {
		value := false
		linked = &value
	}

	limit, offset, err := parseLimitAndOffset(c)
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	files, total, err := h.files.ListFiles(
		ctx, store.FileListOptions{
			SearchOptions: store.SearchOptions{Query: c.Query("q")},
			SortOptions:   store.SortOptions{Sort: c.Query("sort"), Order: c.Query("order")},
			PageOptions:   store.PageOptions{Limit: limit, Offset: offset},
			Linked:        linked,
			IncludeTrack:  hasInclude(c, "track"),
			Format:        c.Query("format"),
		})
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	response := Response[[]store.LocalFile]{
		Total: total,
		Items: files,
	}

	c.JSON(http.StatusOK, response)
}

// getLocalFile returns one file by id, optionally with its linked track context.
func (h *Handler) getLocalFile(c *gin.Context) {
	ctx := c.Request.Context()

	localFileID, err := requireLocalFileID(c.Param("id"))
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	file, err := h.files.GetFile(
		ctx,
		localFileID,
		hasInclude(c, "track"),
	)
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	c.JSON(http.StatusOK, file)
}

// stats returns total/linked/unlinked and per-format file counts.
func (h *Handler) stats(c *gin.Context) {
	ctx := c.Request.Context()
	stats, err := h.files.GetLocalFilesStats(ctx)
	if err != nil {
		h.writeAppError(c, err)
		return
	}
	c.JSON(http.StatusOK, stats)
}

type PostLinkBody struct {
	TrackID string `json:"track_id"`
}

// link writes release tags and cover to a file, moves it to its library path,
// and records the track link (204). Occupied destinations fail with 409 untouched.
func (h *Handler) link(c *gin.Context) {
	ctx := c.Request.Context()

	localFileID, err := requireLocalFileID(c.Param("id"))
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	var body PostLinkBody

	if err := c.ShouldBindBodyWith(&body, binding.JSON); err != nil {
		h.writeAppError(c, apperrors.Wrap(
			apperrors.ErrInvalidInput,
			fmt.Errorf("body invalid: %w", err)),
		)
		return
	}

	trackID, err := requireMBID(body.TrackID)
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	start := time.Now()

	// The shared pipeline (tasks.LinkFile) serializes per file and per
	// destination, moves with no-replace semantics before writing tags, and
	// maps an occupied destination to ErrAlreadyExists (409).
	if _, _, err := tasks.LinkFile(ctx, h.files, h.coverDir, localFileID, trackID); err != nil {
		h.writeAppError(c, err)
		return
	}

	h.log.Infof("link file=%d track=%q done in %s", localFileID, trackID, time.Since(start))
	c.JSON(http.StatusNoContent, nil)
}

// unlink clears a file's link tags and its embedded cover (when it has one)
// and removes its DB track link (204). The tag clear edits the file in
// place with no temp copy or fsync (experiment for NAS speed; a crash
// mid-write can corrupt the file). It holds the per-file operation lock so
// a concurrent link/refresh for the same file serializes instead of
// interleaving on a stale path.
func (h *Handler) unlink(c *gin.Context) {
	ctx := c.Request.Context()

	localFileID, err := requireLocalFileID(c.Param("id"))
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	start := time.Now()

	unlock, err := tasks.LockFileOp(ctx, localFileID)
	if err != nil {
		h.writeAppError(c, err)
		return
	}
	defer unlock()

	localFile, err := h.files.GetFile(ctx, localFileID, false)
	if err != nil {
		h.writeAppError(c, fmt.Errorf("unlink file=%d load: %w", localFileID, err))
		return
	}

	if err := tags.ClearTagsAndCoverInPlace(ctx, localFile.Path, true); err != nil {
		h.writeAppError(c, apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("unlink file=%d clear tags -> %w", localFileID, err)),
		)
		return
	}

	err = h.files.Unlink(ctx, localFileID)
	if err != nil {
		h.writeAppError(c, fmt.Errorf("unlink file=%d save: %w", localFileID, err))
		return
	}

	h.log.Infof("unlink file=%d done in %s", localFileID, time.Since(start))
	c.JSON(http.StatusNoContent, nil)
}

// deleteLocalFile permanently deletes an unlinked file from disk and removes
// its DB row (204). Linked files are refused with 409 so an explicit unlink
// comes first; nothing is touched in that case. It holds the per-file
// operation lock so a concurrent link/unlink/refresh for the same file
// serializes instead of interleaving on a stale path. A file already missing
// from disk still drops its row and answers 204; a missing row or a file
// under a removed root answers 404. When the deleted file was the last entry
// in its folder, that folder is removed too (best-effort; see
// removeEmptyParentDir).
func (h *Handler) deleteLocalFile(c *gin.Context) {
	ctx := c.Request.Context()

	localFileID, err := requireLocalFileID(c.Param("id"))
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	start := time.Now()

	unlock, err := tasks.LockFileOp(ctx, localFileID)
	if err != nil {
		h.writeAppError(c, err)
		return
	}
	defer unlock()

	localFile, err := h.files.GetFile(ctx, localFileID, false)
	if err != nil {
		h.writeAppError(c, fmt.Errorf("delete file=%d load: %w", localFileID, err))
		return
	}

	if localFile.TrackID != nil {
		h.writeAppError(c, apperrors.Wrap(
			apperrors.ErrAlreadyExists,
			fmt.Errorf("file %d is linked; unlink first", localFileID),
		))
		return
	}

	root, err := h.files.GetRoot(ctx, localFile.RootID)
	if err != nil {
		h.writeAppError(c, fmt.Errorf("delete file=%d load root: %w", localFileID, err))
		return
	}

	cleanPath := filepath.Clean(localFile.Path)
	rel, err := filepath.Rel(filepath.Clean(root.Path), cleanPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		h.writeAppError(c, apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("delete file=%d path outside root", localFileID)),
		)
		return
	}

	if fi, err := os.Lstat(localFile.Path); err != nil {
		if !os.IsNotExist(err) {
			h.writeAppError(c, apperrors.Wrap(
				apperrors.ErrInternal,
				fmt.Errorf("delete file=%d stat: %w", localFileID, err)),
			)
			return
		}
	} else if !fi.Mode().IsRegular() {
		h.writeAppError(c, apperrors.Wrap(
			apperrors.ErrInvalidInput,
			fmt.Errorf("file %d is not a regular file", localFileID)),
		)
		return
	}

	if err := os.Remove(localFile.Path); err != nil && !os.IsNotExist(err) {
		h.writeAppError(c, apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("delete file=%d remove: %w", localFileID, err)),
		)
		return
	}

	if err := h.files.DeleteFile(ctx, localFileID); err != nil {
		h.writeAppError(c, fmt.Errorf("delete file=%d save: %w", localFileID, err))
		return
	}

	// Best-effort: the file and its row are gone, so a folder-cleanup failure
	// must not fail the request — it only logs.
	if err := removeEmptyParentDir(root.Path, localFile.Path); err != nil {
		h.log.Warnf("delete file=%d remove empty parent of %q: %v", localFileID, localFile.Path, err)
	}

	h.log.Infof("delete file=%d done in %s", localFileID, time.Since(start))
	c.JSON(http.StatusNoContent, nil)
}

// removeEmptyParentDir removes the immediate parent folder of filePath when
// it is inside rootPath, is not rootPath itself, and is truly empty on disk.
// A folder holding anything else (another file, a stray sidecar, a subfolder)
// is kept untouched, and only the immediate parent is considered — parents
// above it are never climbed. A folder that no longer exists is not an
// error; unexpected filesystem errors are returned for the caller to log.
func removeEmptyParentDir(rootPath, filePath string) error {
	parent := filepath.Dir(filepath.Clean(filePath))
	rel, err := filepath.Rel(filepath.Clean(rootPath), parent)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil
	}
	entries, err := os.ReadDir(parent)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if len(entries) > 0 {
		return nil
	}
	if err := os.Remove(parent); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		// A file landing in the folder between the check and the remove
		// makes Remove fail on a now-non-empty folder; that is the keep
		// case, not a failure.
		if again, rerr := os.ReadDir(parent); rerr == nil && len(again) > 0 {
			return nil
		}
		return err
	}
	return nil
}

// refreshLocalFile rewrites tags/cover for an already-linked file and moves it
// to its current library path (204). It runs the shared link pipeline, so an
// occupied destination fails with 409 and the source is untouched.
func (h *Handler) refreshLocalFile(c *gin.Context) {
	ctx := c.Request.Context()

	localFileID, err := requireLocalFileID(c.Param("id"))
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	localFile, err := h.files.GetFile(ctx, localFileID, false)
	if err != nil {
		h.writeAppError(c, fmt.Errorf("refresh file=%d load: %w", localFileID, err))
		return
	}

	if localFile.TrackID == nil {
		h.writeAppError(c, apperrors.Wrap(
			apperrors.ErrInvalidInput,
			fmt.Errorf("file is not linked")),
		)
		return
	}

	start := time.Now()
	trackID := *localFile.TrackID

	if _, _, err := tasks.LinkFile(ctx, h.files, h.coverDir, localFileID, trackID); err != nil {
		h.writeAppError(c, err)
		return
	}

	h.log.Infof("refresh file=%d track=%q done in %s", localFileID, trackID, time.Since(start))
	c.JSON(http.StatusNoContent, nil)
}

type switchFileReleaseResponse struct {
	Changed      bool   `json:"changed"`
	GroupID      string `json:"group_id"`
	ReleaseID    string `json:"release_id"`
	ReleaseTitle string `json:"release_title,omitempty"`
}

// switchFileRelease replaces the saved release of the group tagged on an
// unlinked file with the file's tagged release. It is deliberately stricter
// than the release-group switch: the outgoing release must have no linked
// files, so no local file is remapped or unlinked. Any release status is
// accepted (the file's tags are authoritative), and the file itself stays
// unlinked.
func (h *Handler) switchFileRelease(c *gin.Context) {
	ctx := c.Request.Context()

	localFileID, err := requireLocalFileID(c.Param("id"))
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	// Serialize with link/unlink/refresh for this file: another request must
	// not change its tags or link state between the read below and the switch.
	unlock, err := tasks.LockFileOp(ctx, localFileID)
	if err != nil {
		h.writeAppError(c, err)
		return
	}
	defer unlock()

	file, err := h.files.GetFile(ctx, localFileID, false)
	if err != nil {
		h.writeAppError(c, err)
		return
	}
	if file.TrackID != nil {
		h.writeAppError(c, apperrors.Wrap(
			apperrors.ErrAlreadyExists,
			fmt.Errorf("file %d is already linked", localFileID),
		))
		return
	}

	snap, err := tags.Read(ctx, file.Path)
	if err != nil {
		h.writeAppError(c, apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("switch file=%d read tags: %w", localFileID, err),
		))
		return
	}

	groupID := strings.TrimSpace(snap.MBReleaseGroupID)
	releaseID := strings.TrimSpace(snap.MBAlbumID)
	if utils.ValidateMBID(groupID) != nil || utils.ValidateMBID(releaseID) != nil {
		h.writeAppError(c, apperrors.Wrap(
			apperrors.ErrInvalidInput,
			fmt.Errorf("file %d has no usable release-group and release MBIDs", localFileID),
		))
		return
	}

	currentID, err := h.files.GetReleaseIDOfGroup(ctx, groupID)
	if err != nil {
		h.writeAppError(c, fmt.Errorf("switch file=%d group=%q: %w", localFileID, groupID, err))
		return
	}
	if currentID == releaseID {
		c.JSON(http.StatusOK, switchFileReleaseResponse{
			Changed:   false,
			GroupID:   groupID,
			ReleaseID: releaseID,
		})
		return
	}

	// Fail before the MusicBrainz round-trip when the outgoing release still
	// has links. ReplaceReleaseIfNoLinkedFiles rechecks inside the tx.
	hasLinks, err := h.files.ReleaseHasLinkedFiles(ctx, currentID)
	if err != nil {
		h.writeAppError(c, err)
		return
	}
	if hasLinks {
		h.writeAppError(c, apperrors.Wrap(
			apperrors.ErrAlreadyExists,
			fmt.Errorf("release %s has linked files", currentID),
		))
		return
	}

	newRelease, err := h.mb.GetReleaseByIDAnyStatus(ctx, groupID, releaseID)
	if err != nil {
		if apperrors.Is(err, apperrors.ErrNotFound) ||
			apperrors.Is(err, apperrors.ErrInvalidInput) {
			h.writeAppError(c, err)
			return
		}
		h.writeAppError(c, apperrors.Wrap(
			apperrors.ErrMusicBrainzFailed,
			fmt.Errorf("switch file=%d fetch release: %w", localFileID, err),
		))
		return
	}

	start := time.Now()
	stRelease := tasks.FullReleaseFromMB(*newRelease)
	if err := h.files.ReplaceReleaseIfNoLinkedFiles(ctx, groupID, stRelease); err != nil {
		h.writeAppError(c, err)
		return
	}

	// The outgoing release's cached cover no longer belongs to the group.
	_ = h.files.DeleteCover(ctx, currentID)
	h.removeCoverFiles(currentID)
	// Warm the cover for the next link attempt; best-effort and low priority.
	h.queue.EnqueuePrefetchCover(releaseID)

	h.log.Infof("switch file=%d group=%q release=%q done in %s",
		localFileID, groupID, releaseID, time.Since(start))
	c.JSON(http.StatusOK, switchFileReleaseResponse{
		Changed:      true,
		GroupID:      groupID,
		ReleaseID:    releaseID,
		ReleaseTitle: stRelease.Title,
	})
}

// requireLocalFileID validates a numeric file id path param, mapping failures to ErrInvalidID.
func requireLocalFileID(raw string) (int64, error) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id < 1 {
		return 0, apperrors.ErrInvalidID
	}
	return id, nil
}

// getFileSuggestions returns ranked link suggestions for an unlinked file
// (200). Tag reads are best-effort: a missing/unreadable file yields empty
// suggestions, never a 500 — the next scan heals or prunes the row.
// Already-linked files are 409; nothing here writes tags or moves files.
func (h *Handler) getFileSuggestions(c *gin.Context) {
	ctx := c.Request.Context()

	localFileID, err := requireLocalFileID(c.Param("id"))
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	limit := 5
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		limit, err = strconv.Atoi(raw)
		if err != nil || limit < 1 || limit > 10 {
			h.writeAppError(c, apperrors.Wrap(
				apperrors.ErrInvalidInput,
				fmt.Errorf("invalid 'limit' parameter: must be an integer between 1 and 10")),
			)
			return
		}
	}

	// Optional artist scope for second-chance suggestions after the wizard's
	// artist step. Malformed is 400; unknown is 404 from the store lookup.
	artistID := strings.TrimSpace(c.Query("artist"))
	if artistID != "" {
		artistID, err = requireMBID(artistID)
		if err != nil {
			h.writeAppError(c, err)
			return
		}
	}

	file, err := h.files.GetFile(ctx, localFileID, false)
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	if file.TrackID != nil {
		h.writeAppError(c, apperrors.Wrap(
			apperrors.ErrAlreadyExists,
			fmt.Errorf("file %d is already linked", localFileID)),
		)
		return
	}

	snap, err := tags.Read(ctx, file.Path)
	if err != nil {
		h.log.Errorf("suggest file=%d read tags -> %v", localFileID, err)
		c.JSON(http.StatusOK, store.SuggestionResult{
			Suggestions: []store.SuggestedTrack{},
		})
		return
	}

	root, err := h.files.GetRoot(ctx, file.RootID)
	if err != nil {
		h.writeAppError(c, fmt.Errorf("suggest file=%d load root: %w", localFileID, err))
		return
	}

	res, err := h.files.SuggestTracks(ctx, store.SuggestOptions{
		RootPath: root.Path,
		FilePath: file.Path,
		Snapshot: snap,
		Limit:    limit,
		ArtistID: artistID,
	})
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	c.JSON(http.StatusOK, res)
}

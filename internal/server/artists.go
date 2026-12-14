package server

import (
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"

	apperrors "github.com/ppablomunoz/coda/internal/errors"
	"github.com/ppablomunoz/coda/internal/store"
	"github.com/ppablomunoz/coda/internal/tasks"
)

// getArtists lists library (or all with ?all=true) artists with pagination and optional track stats.
func (h *Handler) getArtists(c *gin.Context) {
	limit, offset, err := parseLimitAndOffset(c)
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	artists, total, err := h.artists.ListArtists(
		c.Request.Context(), store.ArtistListOptions{
			SearchOptions:     store.SearchOptions{Query: c.Query("q")},
			SortOptions:       store.SortOptions{Sort: c.Query("sort"), Order: c.Query("order")},
			PageOptions:       store.PageOptions{Limit: limit, Offset: offset},
			IncludeTrackStats: hasInclude(c, "track_stats"),
			All:               c.Query("all") == "true",
		})
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	response := Response[[]store.Artist]{
		Total: total,
		Items: artists,
	}

	c.JSON(http.StatusOK, response)
}

// getArtist returns one artist, hiding collaboration-only rows unless ?all=true.
func (h *Handler) getArtist(c *gin.Context) {
	artistID, err := requireMBID(c.Param("id"))
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	artist, err := h.artists.GetArtistByID(c.Request.Context(), artistID)
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	// Collaboration-only artists are hidden unless ?all=true.
	if c.Query("all") != "true" && artist.InLibrary != 1 {
		h.writeAppError(c, apperrors.ErrNotFound)
		return
	}

	if hasInclude(c, "track_stats") {
		stats, err := h.artists.GetArtistTrackStats(
			c.Request.Context(), artistID,
		)
		if err != nil {
			h.writeAppError(c, err)
			return
		}
		artist.Stats = stats
	}

	c.JSON(http.StatusOK, artist)
}

// getArtistImportStatus returns the queued/running/done/failed import state for an artist.
func (h *Handler) getArtistImportStatus(c *gin.Context) {
	artistID, err := requireMBID(c.Param("id"))
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	art, err := h.artists.GetArtistByID(c.Request.Context(), artistID)
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	// Collaboration-only artists are hidden unless ?all=true.
	if c.Query("all") != "true" && art.InLibrary != 1 {
		h.writeAppError(c, apperrors.ErrNotFound)
		return
	}

	c.JSON(http.StatusOK, h.queue.ArtistImportStatus(artistID))
}

// refreshArtist requeues a discography import for a library artist (202).
func (h *Handler) refreshArtist(c *gin.Context) {
	artistID, err := requireMBID(c.Param("id"))
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	art, err := h.artists.GetArtistByID(c.Request.Context(), artistID)
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	// Discography imports require library membership.
	if art.InLibrary != 1 {
		h.writeAppError(c, apperrors.ErrNotFound)
		return
	}

	c.JSON(http.StatusAccepted, h.queue.EnqueueRefreshArtist(artistID))
}

// refreshArtistTagsResponse is the 202 body for an artist-wide tag refresh.
type refreshArtistTagsResponse struct {
	Releases int `json:"releases"`
	Files    int `json:"files"`
}

// refreshArtistTags queues a background tag/cover/path rewrite for every
// file linked to the artist's primary release groups (202). It fans out to
// the same relink task the single-group refresh uses, so the work dedupes
// while queued and survives a restart. Groups with no saved release are
// skipped via the has-release filter; releases with no linked files queue
// nothing. Only primary groups are covered — guest appearances belong to
// another artist's page. A repeat press while the run is queued/running
// answers 202 with the same counts and queues nothing new; progress is
// observable at GET /artists/:id/refresh-tags/status.
func (h *Handler) refreshArtistTags(c *gin.Context) {
	ctx := c.Request.Context()
	artistID, err := requireMBID(c.Param("id"))
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	art, err := h.artists.GetArtistByID(ctx, artistID)
	if err != nil {
		h.writeAppError(c, err)
		return
	}
	if art.InLibrary != 1 {
		h.writeAppError(c, apperrors.ErrNotFound)
		return
	}

	primary := true
	hasRelease := true
	const pageSize = 100
	releases := map[string]int{}
	filesTotal := 0
	offset := 0
	for {
		groups, total, err := h.artists.ListReleaseGroups(
			ctx, store.ReleaseGroupListOptions{
				ArtistID:    artistID,
				Primary:     &primary,
				HasRelease:  &hasRelease,
				PageOptions: store.PageOptions{Limit: pageSize, Offset: offset},
			})
		if err != nil {
			h.writeAppError(c, err)
			return
		}

		for _, g := range groups {
			releaseID, err := h.artists.GetReleaseIDOfGroup(ctx, g.ID)
			if err != nil {
				if apperrors.Is(err, apperrors.ErrNotFound) {
					continue
				}
				h.writeAppError(c, err)
				return
			}
			if _, ok := releases[releaseID]; ok {
				continue
			}

			files, err := h.artists.ListFilesByRelease(ctx, releaseID)
			if err != nil {
				h.writeAppError(c, err)
				return
			}
			if len(files) == 0 {
				continue
			}
			releases[releaseID] = len(files)
			filesTotal += len(files)
		}

		offset += len(groups)
		if len(groups) == 0 || offset >= total {
			break
		}
	}

	_, started := h.queue.BeginRefreshTags(tasks.RefreshScopeArtist, artistID, releases)
	queued := false
	if started {
		for releaseID := range releases {
			h.queue.EnqueueRelinkRelease(releaseID)
		}
		queued = len(releases) > 0
	}

	h.log.Infof("refresh tags artist=%q releases=%d files=%d queued=%v",
		artistID, len(releases), filesTotal, queued)
	c.JSON(http.StatusAccepted, refreshArtistTagsResponse{
		Releases: len(releases),
		Files:    filesTotal,
	})
}

// getArtistRefreshTagsStatus returns the observable tag-refresh lifecycle
// for an artist page run (queued/running/done/failed, idle when no run has
// started this session). 404 for artists not in the library.
func (h *Handler) getArtistRefreshTagsStatus(c *gin.Context) {
	artistID, err := requireMBID(c.Param("id"))
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	art, err := h.artists.GetArtistByID(c.Request.Context(), artistID)
	if err != nil {
		h.writeAppError(c, err)
		return
	}
	if art.InLibrary != 1 {
		h.writeAppError(c, apperrors.ErrNotFound)
		return
	}

	c.JSON(http.StatusOK, h.queue.RefreshTagsStatus(tasks.RefreshScopeArtist, artistID))
}

type PostArtistBody struct {
	ID string `json:"id" binding:"required"`
}

// postArtist adds an artist from MusicBrainz by MBID: 201 created, 200 when promoting
// a collaborator or already in the library (refresh still requeued).
func (h *Handler) postArtist(c *gin.Context) {
	ctx := c.Request.Context()
	var body PostArtistBody

	if err := c.ShouldBindBodyWith(&body, binding.JSON); err != nil {
		h.writeAppError(c, apperrors.Wrap(
			apperrors.ErrInvalidInput,
			fmt.Errorf("body invalid: %w", err)),
		)
		return
	}

	artistID, err := requireMBID(body.ID)
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	// Check DB
	art, err := h.artists.GetArtistByID(ctx, artistID)
	if err != nil && !apperrors.Is(err, apperrors.ErrNotFound) {
		h.writeAppError(c, err)
		return
	}

	if art != nil && art.InLibrary == 1 {
		h.queue.EnqueueRefreshArtist(art.ID)
		c.JSON(http.StatusOK, art)
		return
	}
	promoting := art != nil

	// Fetch MusicBrainz
	artist, err := h.mb.GetArtistByID(ctx, artistID)
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	stArtist := tasks.ArtistFromMB(artist)
	if err := h.artists.CreateArtist(ctx, stArtist); err != nil {
		h.writeAppError(c, err)
		return
	}

	// Import discography (CreateArtist marks the row in_library = 1).
	h.queue.EnqueueRefreshArtist(stArtist.ID)

	if promoting {
		c.JSON(http.StatusOK, stArtist)
		return
	}

	c.JSON(http.StatusCreated, stArtist)
}

// deleteArtist removes an artist's primary/guest-only groups and returns pruned collaborators.
// ?permanent=true also tombstones the artist so imports and re-adds cannot
// resurrect it until the tombstone is removed from /ignored.
func (h *Handler) deleteArtist(c *gin.Context) {
	ctx := c.Request.Context()
	artistID, err := requireMBID(c.Param("id"))
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	permanent, err := parseOptionalBool(c.Query("permanent"))
	if err != nil {
		h.writeAppError(c, apperrors.Wrap(
			apperrors.ErrInvalidInput,
			fmt.Errorf("invalid 'permanent' parameter: must be a boolean"),
		))
		return
	}

	pruned, err := h.artists.DeleteArtist(ctx, artistID, permanent != nil && *permanent)
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	// The artist is gone; its import status entry would linger forever.
	h.queue.ForgetArtistImport(artistID)

	c.JSON(http.StatusOK, map[string]int64{"pruned": pruned})
}

package server

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"

	apperrors "github.com/ppablomunoz/coda/internal/errors"
	"github.com/ppablomunoz/coda/internal/musicbrainz"
	"github.com/ppablomunoz/coda/internal/store"
	"github.com/ppablomunoz/coda/internal/tasks"
)

type updateReleaseBody struct {
	NewReleaseID string `json:"new_release_id"`
}

type postReleaseGroupBody struct {
	ID string `json:"id"`
}

type setReleaseGroupActiveBody struct {
	Active *bool `json:"active"`
}

// getReleaseGroups lists release groups with artist/type/has-release/primary filters.
func (h *Handler) getReleaseGroups(c *gin.Context) {
	ctx := c.Request.Context()

	limit, offset, err := parseLimitAndOffset(c)
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	artistID, err := requireOptionalMBID(c.Query("artist"))
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	includeRelease := hasInclude(c, "release")

	groupType := strings.ToLower(strings.TrimSpace(c.Query("type")))
	switch groupType {
	case "", "album", "ep", "single", "other":
	default:
		h.writeAppError(c, apperrors.Wrap(
			apperrors.ErrInvalidInput,
			fmt.Errorf("invalid 'type' parameter"),
		))
		return
	}

	hasRelease, err := parseOptionalBool(c.Query("has_release"))
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	primary, err := parseOptionalBool(c.Query("primary"))
	if err != nil {
		h.writeAppError(c, err)
		return
	}
	if primary != nil && artistID == "" {
		h.writeAppError(c, apperrors.Wrap(
			apperrors.ErrInvalidInput,
			fmt.Errorf("primary requires artist"),
		))
		return
	}

	groups, total, err := h.releases.ListReleaseGroups(
		ctx, store.ReleaseGroupListOptions{
			SearchOptions:  store.SearchOptions{Query: c.Query("q")},
			SortOptions:    store.SortOptions{Sort: c.Query("sort"), Order: c.Query("order")},
			PageOptions:    store.PageOptions{Limit: limit, Offset: offset},
			ArtistID:       artistID,
			IncludeRelease: includeRelease,
			Type:           groupType,
			HasRelease:     hasRelease,
			Primary:        primary,
		})
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	response := Response[[]store.ReleaseGroupParams]{
		Total: total,
		Items: groups,
	}

	c.JSON(http.StatusOK, response)
}

// getReleaseGroup returns one release group by MBID.
func (h *Handler) getReleaseGroup(c *gin.Context) {
	ctx := c.Request.Context()

	releaseGroupID, err := requireMBID(c.Param("id"))
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	group, err := h.releases.GetReleaseGroup(
		ctx, releaseGroupID,
	)
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	c.JSON(http.StatusOK, group)
}

// getGroupReleases lists the official editions of a release group, live
// from MusicBrainz (oldest first, undated last). The switch-release picker
// uses it to offer every switchable edition instead of asking for an MBID.
func (h *Handler) getGroupReleases(c *gin.Context) {
	ctx := c.Request.Context()

	releaseGroupID, err := requireMBID(c.Param("id"))
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	summaries, err := h.mb.BrowseReleasesByGroup(ctx, releaseGroupID)
	if err != nil {
		if apperrors.Is(err, apperrors.ErrNotFound) {
			h.writeAppError(c, err)
			return
		}
		h.writeAppError(c, apperrors.Wrap(
			apperrors.ErrMusicBrainzFailed,
			fmt.Errorf("list group releases: %w", err),
		))
		return
	}

	response := Response[[]musicbrainz.ReleaseSummary]{
		Total: len(summaries),
		Items: summaries,
	}

	c.JSON(http.StatusOK, response)
}

// postReleaseGroup adds a single release group by MBID. Any primary type
// and any release status are accepted: the earliest official edition is
// kept, falling back to the earliest edition of any status when the group
// has no official release. The group's credited artist must already be a
// library member; otherwise the request is rejected so the group is always
// reachable from an artist page. An already-stored group returns 200, a
// tombstoned group 403, an unknown group or one without releases 404.
func (h *Handler) postReleaseGroup(c *gin.Context) {
	ctx := c.Request.Context()

	var body postReleaseGroupBody
	if err := c.ShouldBindBodyWith(&body, binding.JSON); err != nil {
		h.writeAppError(c, apperrors.Wrap(
			apperrors.ErrInvalidInput,
			fmt.Errorf("body invalid: %w", err)),
		)
		return
	}

	groupID, err := requireMBID(body.ID)
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	if existing, err := h.releases.GetReleaseGroup(ctx, groupID); err == nil {
		c.JSON(http.StatusOK, existing)
		return
	} else if !apperrors.Is(err, apperrors.ErrNotFound) {
		h.writeAppError(c, err)
		return
	}

	if ignored, err := h.releases.IsIgnored(ctx, groupID); err != nil {
		h.writeAppError(c, err)
		return
	} else if ignored {
		h.writeAppError(c, apperrors.ErrForbidden)
		return
	}

	mbGroup, err := h.mb.GetReleaseGroupByID(ctx, groupID)
	if err != nil {
		if apperrors.Is(err, apperrors.ErrNotFound) {
			h.writeAppError(c, err)
			return
		}
		h.writeAppError(c, apperrors.Wrap(
			apperrors.ErrMusicBrainzFailed,
			fmt.Errorf("fetch release group: %w", err),
		))
		return
	}
	if strings.TrimSpace(mbGroup.Title) == "" {
		h.writeAppError(c, apperrors.Wrap(
			apperrors.ErrInvalidInput,
			fmt.Errorf("release group has no title"),
		))
		return
	}

	artistIDs := make([]string, 0, len(mbGroup.ArtistCredit))
	for _, credit := range mbGroup.ArtistCredit {
		if strings.TrimSpace(credit.Artist.ID) != "" {
			artistIDs = append(artistIDs, credit.Artist.ID)
		}
	}
	inLibrary, err := h.releases.AnyArtistInLibrary(ctx, artistIDs)
	if err != nil {
		h.writeAppError(c, err)
		return
	}
	if !inLibrary {
		h.writeAppError(c, apperrors.Wrap(
			apperrors.ErrInvalidInput,
			fmt.Errorf("release group artist not in library"),
		))
		return
	}

	summaries, err := h.mb.BrowseReleasesByGroupAnyStatus(ctx, groupID)
	if err != nil {
		if apperrors.Is(err, apperrors.ErrNotFound) {
			h.writeAppError(c, err)
			return
		}
		h.writeAppError(c, apperrors.Wrap(
			apperrors.ErrMusicBrainzFailed,
			fmt.Errorf("list group releases: %w", err),
		))
		return
	}
	if len(summaries) == 0 {
		h.writeAppError(c, apperrors.Wrap(
			apperrors.ErrNotFound,
			fmt.Errorf("release group has no releases"),
		))
		return
	}
	chosen := summaries[0].ID
	for _, s := range summaries {
		if strings.EqualFold(strings.TrimSpace(s.Status), "official") {
			chosen = s.ID
			break
		}
	}

	full, err := h.mb.GetReleaseByIDAnyStatus(ctx, groupID, chosen)
	if err != nil {
		if apperrors.Is(err, apperrors.ErrNotFound) ||
			apperrors.Is(err, apperrors.ErrInvalidInput) {
			h.writeAppError(c, err)
			return
		}
		h.writeAppError(c, apperrors.Wrap(
			apperrors.ErrMusicBrainzFailed,
			fmt.Errorf("fetch release: %w", err),
		))
		return
	}

	stRelease := tasks.FullReleaseFromMB(*full)
	if err := h.releases.SaveReleaseGroup(ctx, stRelease); err != nil {
		h.writeAppError(c, err)
		return
	}

	h.queue.EnqueuePrefetchCover(stRelease.ID)
	for _, entry := range stRelease.Group.Credit {
		if strings.TrimSpace(entry.ArtistID) != "" {
			h.queue.EnqueuePrefetchArtistCover(entry.ArtistID)
		}
	}

	group, err := h.releases.GetReleaseGroup(ctx, groupID)
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	c.JSON(http.StatusCreated, group)
}

// replaceRelease swaps a group's kept release for another official release in the same group.
func (h *Handler) replaceRelease(c *gin.Context) {
	ctx := c.Request.Context()
	releaseGroupID, err := requireMBID(c.Param("id"))
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	var body updateReleaseBody
	if err := c.ShouldBindBodyWith(&body, binding.JSON); err != nil {
		h.writeAppError(c, apperrors.Wrap(
			apperrors.ErrInvalidInput,
			fmt.Errorf("body invalid: %w", err)),
		)
		return
	}

	newReleaseID, err := requireMBID(body.NewReleaseID)
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	newRelease, err := h.mb.GetReleaseByID(
		ctx, releaseGroupID, newReleaseID,
	)
	if err != nil {
		if apperrors.Is(err, apperrors.ErrNotFound) ||
			apperrors.Is(err, apperrors.ErrInvalidInput) {
			h.writeAppError(c, err)
			return
		}
		h.writeAppError(c, apperrors.Wrap(
			apperrors.ErrMusicBrainzFailed,
			fmt.Errorf("switch release: %w", err),
		))
		return
	}

	stRelease := tasks.FullReleaseFromMB(*newRelease)
	// Capture the outgoing release so its cached files can be dropped below.
	// Best-effort: a lookup miss just skips cleanup, the DB row cascades.
	oldRelease, oldErr := h.releases.GetReleaseOfGroup(ctx, releaseGroupID, false)
	if err := h.releases.ReplaceRelease(ctx,
		releaseGroupID, stRelease); err != nil {
		h.writeAppError(c, err)
		return
	}
	if oldErr == nil && oldRelease.ID != newReleaseID {
		_ = h.releases.DeleteCover(ctx, oldRelease.ID)
		h.removeCoverFiles(oldRelease.ID)
	}
	// The DB link is already remapped; heal tags, covers, and paths in the
	// background so the switch stays fast.
	h.queue.EnqueueRelinkRelease(newReleaseID)

	c.JSON(http.StatusOK, nil)
}

// refreshReleaseGroup re-fetches the group's kept release from
// MusicBrainz and upserts it (group metadata, release, tracks) in one
// synchronous request: the per-group counterpart of the artist
// discography refresh, scoped to the single saved release. A group
// with no saved release answers 404 (the UI hides the button then);
// MusicBrainz failures leave the stored data untouched. File tags are
// not rewritten here — that stays the refresh-tags task.
func (h *Handler) refreshReleaseGroup(c *gin.Context) {
	ctx := c.Request.Context()
	releaseGroupID, err := requireMBID(c.Param("id"))
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	releaseID, err := h.releases.GetReleaseIDOfGroup(ctx, releaseGroupID)
	if err != nil {
		h.writeAppError(c, fmt.Errorf("refresh group=%q: %w", releaseGroupID, err))
		return
	}

	full, err := h.mb.GetReleaseByIDAnyStatus(ctx, releaseGroupID, releaseID)
	if err != nil {
		if apperrors.Is(err, apperrors.ErrNotFound) ||
			apperrors.Is(err, apperrors.ErrInvalidInput) {
			h.writeAppError(c, err)
			return
		}
		h.writeAppError(c, apperrors.Wrap(
			apperrors.ErrMusicBrainzFailed,
			fmt.Errorf("refresh group: %w", err),
		))
		return
	}

	if err := h.releases.SaveReleaseGroup(
		ctx,
		tasks.FullReleaseFromMB(*full),
	); err != nil {
		h.writeAppError(c, err)
		return
	}

	group, err := h.releases.GetReleaseGroup(ctx, releaseGroupID)
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	c.JSON(http.StatusOK, group)
}

// refreshReleaseGroupTagsResponse is the 202 body for a queued tag refresh.
type refreshReleaseGroupTagsResponse struct {
	ReleaseID string `json:"release_id"`
	Files     int    `json:"files"`
}

// refreshReleaseGroupTags queues a background tag/cover/path rewrite for
// every file linked to the group's kept release (202). It reuses the same
// relink task the release switch uses, so the work dedupes while queued and
// survives a restart. A group with no saved release answers 404; a group
// with no linked files answers 202 with zero files and queues nothing. A
// repeat press while the run is queued/running answers 202 with the same
// counts and queues nothing new; progress is observable at
// GET /release-groups/:id/refresh-tags/status.
func (h *Handler) refreshReleaseGroupTags(c *gin.Context) {
	ctx := c.Request.Context()
	releaseGroupID, err := requireMBID(c.Param("id"))
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	releaseID, err := h.releases.GetReleaseIDOfGroup(ctx, releaseGroupID)
	if err != nil {
		h.writeAppError(c, fmt.Errorf("refresh tags group=%q: %w", releaseGroupID, err))
		return
	}

	files, err := h.releases.ListFilesByRelease(ctx, releaseID)
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	queued := false
	if len(files) > 0 {
		_, started := h.queue.BeginRefreshTags(
			tasks.RefreshScopeReleaseGroup, releaseGroupID, map[string]int{releaseID: len(files)})
		if started {
			h.queue.EnqueueRelinkRelease(releaseID)
			queued = true
		}
	}

	h.log.Infof("refresh tags group=%q release=%q files=%d queued=%v",
		releaseGroupID, releaseID, len(files), queued)
	c.JSON(http.StatusAccepted, refreshReleaseGroupTagsResponse{
		ReleaseID: releaseID,
		Files:     len(files),
	})
}

// getReleaseGroupRefreshTagsStatus returns the observable tag-refresh
// lifecycle for a release-group page run (queued/running/done/failed, idle
// when no run has started this session). 404 when the group or its saved
// release does not exist.
func (h *Handler) getReleaseGroupRefreshTagsStatus(c *gin.Context) {
	ctx := c.Request.Context()
	releaseGroupID, err := requireMBID(c.Param("id"))
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	if _, err := h.releases.GetReleaseIDOfGroup(ctx, releaseGroupID); err != nil {
		h.writeAppError(c, fmt.Errorf("refresh tags group=%q: %w", releaseGroupID, err))
		return
	}

	c.JSON(http.StatusOK, h.queue.RefreshTagsStatus(tasks.RefreshScopeReleaseGroup, releaseGroupID))
}

// deleteReleaseGroup deletes a release group and its cached cover files.
// ?permanent=true also tombstones the group so later discography imports
// skip it until the tombstone is removed from /ignored.
func (h *Handler) deleteReleaseGroup(c *gin.Context) {
	ctx := c.Request.Context()
	releaseGroupID, err := requireMBID(c.Param("id"))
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

	// Capture the kept release so its cached files can be dropped below.
	// Best-effort: a lookup miss just skips cleanup, DB rows cascade.
	oldRelease, oldErr := h.releases.GetReleaseOfGroup(ctx, releaseGroupID, false)
	if err := h.releases.DeleteReleaseGroup(ctx, releaseGroupID, permanent != nil && *permanent); err != nil {
		h.writeAppError(c, err)
		return
	}
	if oldErr == nil {
		_ = h.releases.DeleteCover(ctx, oldRelease.ID)
		h.removeCoverFiles(oldRelease.ID)
	}

	c.JSON(http.StatusOK, nil)
}

// setReleaseGroupActive activates or deactivates a release group without
// deleting rows. Deactivated groups stay listed but are excluded from
// linked/total track stats and render as Skipped in the UI.
func (h *Handler) setReleaseGroupActive(c *gin.Context) {
	ctx := c.Request.Context()
	releaseGroupID, err := requireMBID(c.Param("id"))
	if err != nil {
		h.writeAppError(c, err)
		return
	}

	var body setReleaseGroupActiveBody
	if err := c.ShouldBindBodyWith(&body, binding.JSON); err != nil {
		h.writeAppError(c, apperrors.Wrap(
			apperrors.ErrInvalidInput,
			fmt.Errorf("body invalid: %w", err)),
		)
		return
	}
	if body.Active == nil {
		h.writeAppError(c, apperrors.Wrap(
			apperrors.ErrInvalidInput,
			fmt.Errorf("body invalid: 'active' is required"),
		))
		return
	}

	if err := h.releases.SetReleaseGroupActive(ctx, releaseGroupID, *body.Active); err != nil {
		h.writeAppError(c, err)
		return
	}

	c.JSON(http.StatusOK, nil)
}

package server

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/ppablomunoz/coda/internal/artwork"
	apperrors "github.com/ppablomunoz/coda/internal/errors"
	"github.com/ppablomunoz/coda/internal/musicbrainz"
	"github.com/ppablomunoz/coda/internal/store"
	"github.com/ppablomunoz/coda/internal/tasks"
	"github.com/ppablomunoz/coda/internal/utils"
)

type Response[T any] struct {
	Total int `json:"total"`
	Items T   `json:"items"`
}

// musicBrainz is the subset of the MusicBrainz client the handlers call.
// The concrete *musicbrainz.Client is the single shared instance wired in
// main (its rate limiter is per-client).
type musicBrainz interface {
	GetArtistByID(ctx context.Context, id string) (*musicbrainz.Artist, error)
	SearchArtists(ctx context.Context, query string, limit int) ([]musicbrainz.ArtistSearchResult, error)
	BrowseReleasesByGroup(ctx context.Context, groupID string) ([]musicbrainz.ReleaseSummary, error)
	BrowseReleasesByGroupAnyStatus(ctx context.Context, groupID string) ([]musicbrainz.ReleaseSummary, error)
	GetReleaseByID(ctx context.Context, releaseGroupID, releaseID string) (*musicbrainz.Release, error)
	GetReleaseByIDAnyStatus(ctx context.Context, releaseGroupID, releaseID string) (*musicbrainz.Release, error)
	GetReleaseGroupByID(ctx context.Context, id string) (*musicbrainz.ReleaseGroup, error)
}

// artworkFetcher is the subset of the artwork Fetcher the handlers call
// directly (FetchURL) or pass through to tasks cover ensure/refresh.
type artworkFetcher interface {
	Fetch(ctx context.Context, releaseMBID, artist, album string) (*artwork.Result, error)
	FetchArtist(ctx context.Context, artistMBID, artistName string) (*artwork.Result, error)
	FetchURL(ctx context.Context, rawURL string) (*artwork.Result, error)
}

// taskQueue is the subset of the task queue the handlers call to enqueue
// work and read observable task status.
type taskQueue interface {
	EnqueueScan(force bool)
	EnqueueRescanUnlinked()
	EnqueueRefreshArtist(id string) tasks.ArtistImportStatus
	EnqueueEmbedReleaseCover(releaseID string)
	EnqueueClearReleaseCover(releaseID string)
	EnqueueRelinkRelease(releaseID string)
	EnqueuePrefetchCover(releaseID string)
	EnqueuePrefetchArtistCover(artistID string)
	BeginRefreshTags(scope, targetID string, releases map[string]int) (tasks.RefreshTagsStatus, bool)
	RefreshTagsStatus(scope, targetID string) tasks.RefreshTagsStatus
	ArtistImportStatus(id string) tasks.ArtistImportStatus
	ScanStatus() tasks.ScanStatus
	UnlinkedRescanStatus() tasks.UnlinkedRescanStatus
	ForgetArtistImport(id string)
}

var (
	_ musicBrainz    = (*musicbrainz.Client)(nil)
	_ artworkFetcher = (*artwork.Fetcher)(nil)
	_ taskQueue      = (*tasks.Queue)(nil)
)

type Handler struct {
	log      utils.Logger
	st       *store.Store
	mb       musicBrainz
	queue    taskQueue
	art      artworkFetcher // nil disables cover lazy-fetch (cache still serves)
	coverDir string
	// allowedHosts holds extra Host-allowlist names in canonical form.
	allowedHosts map[string]struct{}
	// listenHost is the configured listen host in canonical form (""
	// when unset or a wildcard bind, which adds nothing).
	listenHost string
}

// NewHandler builds the Gin engine with /api/v1 routes and the embedded UI fallback.
func NewHandler(l utils.Logger, st *store.Store, mb musicBrainz, q taskQueue,
	art artworkFetcher, coverDir string, opts Options,
) *gin.Engine {
	l = utils.OrNoop(l)
	allowed := make(map[string]struct{}, len(opts.AllowedHosts))
	for _, raw := range opts.AllowedHosts {
		if v := normalizeAllowlistEntry(raw); v != "" {
			allowed[v] = struct{}{}
		}
	}
	listen := normalizeAllowlistEntry(opts.ListenHost)
	switch listen {
	case "", "0.0.0.0", "::":
		listen = ""
	}
	handler := Handler{
		log:          l,
		st:           st,
		mb:           mb,
		queue:        q,
		art:          art,
		coverDir:     coverDir,
		allowedHosts: allowed,
		listenHost:   listen,
	}

	router := gin.New()
	router.Use(handler.securityHeaders())
	router.Use(handler.hostAllowlist())
	router.Use(handler.apiBodyLimit())
	router.Use(gin.Recovery())

	// No access logging: the API stays silent like the UI serving; the app
	// logs what matters (imports, links, cover fetches) via h.log.
	v1 := router.Group("/api/v1")

	v1.GET("/health", handler.health)
	v1.GET("/stats", handler.libraryStats)
	v1.POST("/scan", handler.postScan)
	v1.GET("/scan/status", handler.getScanStatus)
	v1.POST("/scan/unlinked", handler.postScanUnlinked)
	v1.GET("/scan/unlinked/status", handler.getScanUnlinkedStatus)

	// Local Files
	v1.GET("/files", handler.getLocalFiles)
	v1.GET("/files/stats", handler.stats)
	v1.GET("/files/:id", handler.getLocalFile)
	v1.DELETE("/files/:id", handler.deleteLocalFile)
	v1.GET("/files/:id/suggestions", handler.getFileSuggestions)
	v1.POST("/files/:id/link", handler.link)
	v1.DELETE("/files/:id/link", handler.unlink)
	v1.POST("/files/:id/refresh", handler.refreshLocalFile)
	v1.POST("/files/:id/switch-release", handler.switchFileRelease)

	// Artists
	v1.GET("/artists", handler.getArtists)
	v1.GET("/artists/:id", handler.getArtist)
	v1.DELETE("/artists/:id", handler.deleteArtist)
	v1.GET("/artists/:id/import", handler.getArtistImportStatus)
	v1.POST("/artists", handler.postArtist)
	v1.POST("/artists/:id/refresh", handler.refreshArtist)
	v1.POST("/artists/:id/refresh-tags", handler.refreshArtistTags)
	v1.GET("/artists/:id/refresh-tags/status", handler.getArtistRefreshTagsStatus)
	v1.GET("/artists/:id/cover", handler.getArtistCover)
	v1.GET("/artists/:id/cover/meta", handler.getArtistCoverMeta)
	v1.PUT("/artists/:id/cover", handler.uploadArtistCover)
	v1.POST("/artists/:id/cover/url", handler.uploadArtistCoverURL)
	v1.DELETE("/artists/:id/cover", handler.deleteArtistCover)
	v1.POST("/artists/:id/cover/refresh", handler.refreshArtistCover)

	// MusicBrainz
	v1.GET("/musicbrainz/artists", handler.searchMusicBrainzArtists)

	// Release Groups
	v1.GET("/release-groups", handler.getReleaseGroups)
	v1.POST("/release-groups", handler.postReleaseGroup)
	v1.GET("/release-groups/:id", handler.getReleaseGroup)
	v1.GET("/release-groups/:id/releases", handler.getGroupReleases)
	v1.GET("/release-groups/:id/cover", handler.getReleaseGroupCover)
	v1.DELETE("/release-groups/:id", handler.deleteReleaseGroup)
	v1.PUT("/release-groups/:id/update", handler.replaceRelease)
	v1.POST("/release-groups/:id/refresh-tags", handler.refreshReleaseGroupTags)
	v1.GET("/release-groups/:id/refresh-tags/status", handler.getReleaseGroupRefreshTagsStatus)
	v1.PATCH("/release-groups/:id/active", handler.setReleaseGroupActive)

	// Permanently deleted tombstones
	v1.GET("/ignored", handler.getIgnored)
	v1.DELETE("/ignored/:id", handler.deleteIgnored)

	// Releases
	v1.GET("/releases", handler.getReleases)
	v1.GET("/releases/:id", handler.getRelease)
	v1.GET("/releases/:id/cover", handler.getReleaseCover)
	v1.GET("/releases/:id/cover/meta", handler.getReleaseCoverMeta)
	v1.PUT("/releases/:id/cover", handler.uploadReleaseCover)
	v1.POST("/releases/:id/cover/url", handler.uploadReleaseCoverURL)
	v1.DELETE("/releases/:id/cover", handler.deleteReleaseCover)
	v1.POST("/releases/:id/cover/refresh", handler.refreshReleaseCover)

	// Embedded vanilla static UI (web/static). Catch-all, registered last.
	mountWeb(router)

	return router
}

// health answers liveness with 200 ok.
func (h *Handler) health(c *gin.Context) {
	c.String(http.StatusOK, "ok")
}

// parseLimitAndOffset parses limit (1-100, default 20) and offset (>=0, default 0).
func parseLimitAndOffset(c *gin.Context) (limit int, offset int, err error) {
	limitStr := c.DefaultQuery("limit", "20")
	offsetStr := c.DefaultQuery("offset", "0")

	limit, err = strconv.Atoi(limitStr)
	if err != nil {
		return 0, 0, apperrors.Wrap(
			apperrors.ErrInvalidInput,
			fmt.Errorf("invalid 'limit' parameter: must be an integer"),
		)
	}
	if limit < 1 || limit > 100 {
		return 0, 0, apperrors.Wrap(
			apperrors.ErrInvalidInput,
			fmt.Errorf("'limit' must be between 1 and 100"),
		)
	}

	offset, err = strconv.Atoi(offsetStr)
	if err != nil {
		return 0, 0, apperrors.Wrap(
			apperrors.ErrInvalidInput,
			fmt.Errorf("invalid 'offset' parameter: must be an integer"),
		)
	}
	if offset < 0 {
		return 0, 0, apperrors.Wrap(
			apperrors.ErrInvalidInput,
			fmt.Errorf("'offset' must be non-negative"),
		)
	}

	return limit, offset, nil
}

// hasInclude reports whether an ?include=... comma-separated flag contains name.
func hasInclude(c *gin.Context, name string) bool {
	for value := range strings.SplitSeq(c.Query("include"), ",") {
		if strings.TrimSpace(value) == name {
			return true
		}
	}
	return false
}

// parseOptionalBool parses an optional bool query param, returning nil when blank.
func parseOptionalBool(raw string) (*bool, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	value, err := strconv.ParseBool(raw)
	if err != nil {
		return nil, apperrors.ErrInvalidInput
	}
	return &value, nil
}

// requireMBID validates raw as a MusicBrainz UUID, mapping failures to ErrInvalidID.
func requireMBID(raw string) (string, error) {
	if err := utils.ValidateMBID(raw); err != nil {
		return "", apperrors.ErrInvalidID
	}
	return raw, nil
}

// requireOptionalMBID passes through blank ids and validates non-blank ones as MBIDs.
func requireOptionalMBID(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	return requireMBID(raw)
}

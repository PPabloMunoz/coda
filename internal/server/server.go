package server

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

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

// Per-domain store surfaces, one per handler group. NewHandler assigns the
// single concrete *store.Store to every field; the interfaces keep each
// handler group coupled only to the store methods it actually calls. The
// cover and file interfaces also include the methods of the narrow tasks
// interfaces those handlers pass through to (tasks.SaveCover and friends,
// tasks.LinkFile).
type artistStore interface {
	CreateArtist(ctx context.Context, art store.Artist) error
	DeleteArtist(ctx context.Context, id string, permanent bool) (int64, error)
	GetArtistByID(ctx context.Context, id string) (*store.Artist, error)
	GetArtistTrackStats(ctx context.Context, id string) (*store.ArtistTrackStats, error)
	ListArtists(ctx context.Context, opts store.ArtistListOptions) ([]store.Artist, int, error)
	ListReleaseGroups(ctx context.Context, opts store.ReleaseGroupListOptions) ([]store.ReleaseGroupParams, int, error)
	ListFilesByRelease(ctx context.Context, releaseID string) ([]store.LocalFile, error)
	GetReleaseIDOfGroup(ctx context.Context, groupID string) (string, error)
}

type coverStore interface {
	GetCover(ctx context.Context, releaseID string) (*store.CoverParams, error)
	UpsertCover(ctx context.Context, p store.CoverParams) error
	MarkCoverRemoved(ctx context.Context, releaseID string) error
	DeleteCover(ctx context.Context, releaseID string) error
	GetReleaseCoverMiss(ctx context.Context, releaseID string) (*store.CoverMiss, error)
	UpsertReleaseCoverMiss(ctx context.Context, releaseID string, misses int, checkedAt, retryAfter time.Time) error
	GetArtistCover(ctx context.Context, artistID string) (*store.ArtistCoverParams, error)
	UpsertArtistCover(ctx context.Context, p store.ArtistCoverParams) error
	MarkArtistCoverRemoved(ctx context.Context, artistID string) error
	DeleteArtistCover(ctx context.Context, artistID string) error
	GetArtistCoverMiss(ctx context.Context, artistID string) (*store.CoverMiss, error)
	UpsertArtistCoverMiss(ctx context.Context, artistID string, misses int, checkedAt, retryAfter time.Time) error
	GetArtistByID(ctx context.Context, id string) (*store.Artist, error)
	GetRelease(ctx context.Context, releaseID string, includeFiles bool) (*store.FullReleaseParams, error)
	GetReleaseIDOfGroup(ctx context.Context, groupID string) (string, error)
}

type fileStore interface {
	GetFile(ctx context.Context, id int64, includeTrack bool) (*store.LocalFile, error)
	ListFiles(ctx context.Context, opts store.FileListOptions) ([]store.LocalFile, int, error)
	DeleteFile(ctx context.Context, localFileID int64) error
	Unlink(ctx context.Context, localFileID int64) error
	GetLocalFilesStats(ctx context.Context) (*store.LocalFilesStats, error)
	SuggestTracks(ctx context.Context, opts store.SuggestOptions) (*store.SuggestionResult, error)
	GetRoot(ctx context.Context, id int64) (*store.Root, error)
	GetReleaseIDOfGroup(ctx context.Context, groupID string) (string, error)
	ReleaseHasLinkedFiles(ctx context.Context, releaseID string) (bool, error)
	ReplaceReleaseIfNoLinkedFiles(ctx context.Context, groupID string, p store.FullReleaseParams) error
	GetTrackFullRelease(ctx context.Context, trackID string) (*store.FullReleaseParams, *store.TrackParams, error)
	Link(ctx context.Context, fileID int64, trackID, newPath string, sizeBytes, mtimeNs int64) error
	GetCover(ctx context.Context, releaseID string) (*store.CoverParams, error)
	DeleteCover(ctx context.Context, releaseID string) error
}

type releaseStore interface {
	ListReleaseGroups(ctx context.Context, opts store.ReleaseGroupListOptions) ([]store.ReleaseGroupParams, int, error)
	GetReleaseGroup(ctx context.Context, id string) (*store.ReleaseGroupParams, error)
	DeleteReleaseGroup(ctx context.Context, id string, permanent bool) error
	SaveReleaseGroup(ctx context.Context, p store.FullReleaseParams) error
	ReplaceRelease(ctx context.Context, groupID string, p store.FullReleaseParams) error
	SetReleaseGroupActive(ctx context.Context, id string, active bool) error
	IsIgnored(ctx context.Context, id string) (bool, error)
	AnyArtistInLibrary(ctx context.Context, ids []string) (bool, error)
	GetReleaseIDOfGroup(ctx context.Context, groupID string) (string, error)
	GetReleaseOfGroup(ctx context.Context, groupID string, includeFiles bool) (*store.FullReleaseParams, error)
	GetRelease(ctx context.Context, releaseID string, includeFiles bool) (*store.FullReleaseParams, error)
	ListFilesByRelease(ctx context.Context, releaseID string) ([]store.LocalFile, error)
	DeleteCover(ctx context.Context, releaseID string) error
}

type ignoredStore interface {
	ListIgnored(ctx context.Context, opts store.IgnoredListOptions) ([]store.IgnoredEntry, int, error)
	RemoveIgnored(ctx context.Context, id string) error
}

type statsStore interface {
	GetLibraryStats(ctx context.Context) (*store.LibraryStats, error)
}

var (
	_ artistStore  = (*store.Store)(nil)
	_ coverStore   = (*store.Store)(nil)
	_ fileStore    = (*store.Store)(nil)
	_ releaseStore = (*store.Store)(nil)
	_ ignoredStore = (*store.Store)(nil)
	_ statsStore   = (*store.Store)(nil)
)

type Handler struct {
	log      utils.Logger
	artists  artistStore
	files    fileStore
	covers   coverStore
	releases releaseStore
	ignored  ignoredStore
	// libStats is named apart from the libraryStats/stats handler methods.
	libStats statsStore
	mb       musicBrainz
	queue    taskQueue
	art      artworkFetcher // nil disables cover lazy-fetch (cache still serves)
	coverDir string
	// hostsMu guards allowedHosts, which the settings endpoint swaps live
	// while hostAllowlist reads it on every request.
	hostsMu sync.RWMutex
	// allowedHosts holds extra Host-allowlist names in canonical form.
	allowedHosts map[string]struct{}
	// listenHost is the configured listen host in canonical form (""
	// when unset or a wildcard bind, which adds nothing).
	listenHost string
	// settingsMu serializes settings PUTs (validate/write/apply is one
	// critical section) and guards the running listen snapshot reads.
	settingsMu   sync.Mutex
	settingsPath string
	// runningPort is the port bound at startup; settings edits to port
	// apply on restart only, so handlers compare against this value.
	runningPort     int
	settingsApplier settingsApplier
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
		artists:      st,
		files:        st,
		covers:       st,
		releases:     st,
		ignored:      st,
		libStats:     st,
		mb:           mb,
		queue:        q,
		art:          art,
		coverDir:     coverDir,
		allowedHosts: allowed,
		listenHost:   listen,
		settingsPath: opts.ConfigPath,
		runningPort:  opts.ListenPort,
		// Settings routes register only with a wired applier and a path;
		// otherwise /api/v1/settings falls through to the JSON 404.
		settingsApplier: opts.SettingsApplier,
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
	if handler.settingsApplier != nil && handler.settingsPath != "" {
		v1.GET("/settings", handler.getSettings)
		v1.PUT("/settings", handler.putSettings)
		// The wizard's folder picker; gated with settings because it
		// exposes directory names (see directories.go).
		v1.GET("/fs/browse", handler.browseFolders)
	}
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
	v1.POST("/release-groups/:id/refresh", handler.refreshReleaseGroup)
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

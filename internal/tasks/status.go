package tasks

import "time"

type ArtistImportState string

const (
	ArtistImportIdle    ArtistImportState = "idle"
	ArtistImportQueued  ArtistImportState = "queued"
	ArtistImportRunning ArtistImportState = "running"
	ArtistImportDone    ArtistImportState = "done"
	ArtistImportFailed  ArtistImportState = "failed"
)

type ArtistImportStatus struct {
	ArtistID   string            `json:"artist_id"`
	State      ArtistImportState `json:"state"`
	QueuedAt   *time.Time        `json:"queued_at,omitempty"`
	StartedAt  *time.Time        `json:"started_at,omitempty"`
	FinishedAt *time.Time        `json:"finished_at,omitempty"`
	Error      string            `json:"error,omitempty"`
}

// ScanState is the lifecycle of the library scan. It mirrors the artist
// import states: idle before the first scan, queued while waiting on the
// serial queue, running during the walk/sync/auto-link pass, and done or
// failed once finished.
type ScanState string

const (
	ScanIdle    ScanState = "idle"
	ScanQueued  ScanState = "queued"
	ScanRunning ScanState = "running"
	ScanDone    ScanState = "done"
	ScanFailed  ScanState = "failed"
)

// MaxScanFailedFiles bounds how many failed paths a scan status carries.
// The full count is always in FailedCount; FailedFiles keeps the first N
// paths so the status stays small.
const MaxScanFailedFiles = 50

// ScanStatus is the observable scan lifecycle plus the last run's
// diagnostics. Only terminal states (done/failed) persist across restarts;
// queued/running live in memory. Timestamps describe the current lifecycle;
// counters describe the last completed run (zero when none has completed),
// preserved while a new run is queued/running until it finishes. WalkMs,
// SyncMs, TagReadMs, and AutolinkMs are per-phase timings; TagReads counts
// tag parses and Unchanged counts settled files that skipped the tag read.
type ScanStatus struct {
	State           ScanState  `json:"state"`
	QueuedAt        *time.Time `json:"queued_at,omitempty"`
	StartedAt       *time.Time `json:"started_at,omitempty"`
	FinishedAt      *time.Time `json:"finished_at,omitempty"`
	DurationMs      int64      `json:"duration_ms,omitempty"`
	Found           int        `json:"found"`
	Upserted        int        `json:"upserted"`
	Pruned          int64      `json:"pruned"`
	AutoLinked      int        `json:"autolinked"`
	Moved           int        `json:"moved"`
	SkippedConflict int        `json:"skipped_conflict"`
	FailedCount     int        `json:"failed_count"`
	FailedFiles     []string   `json:"failed_files,omitempty"`
	KeptRoots       []string   `json:"kept_roots,omitempty"`
	IncompleteRoots []string   `json:"incomplete_roots,omitempty"`
	Error           string     `json:"error,omitempty"`
	WalkMs          int64      `json:"walk_ms,omitempty"`
	SyncMs          int64      `json:"sync_ms,omitempty"`
	TagReadMs       int64      `json:"tag_read_ms,omitempty"`
	AutolinkMs      int64      `json:"autolink_ms,omitempty"`
	TagReads        int        `json:"tag_reads,omitempty"`
	Unchanged       int        `json:"unchanged,omitempty"`
}

// Unlinked rescan phases reported in UnlinkedRescanStatus.Phase while the
// pass is running: reading walks the unlinked rows and re-reads changed
// tags; linking retries auto-linking from stored evidence.
const (
	UnlinkedRescanPhaseReading = "reading"
	UnlinkedRescanPhaseLinking = "linking"
)

// UnlinkedRescanStatus is the observable lifecycle of the targeted
// unlinked-files rescan: it re-reads changed tags for unlinked files and
// retries auto-linking without walking the roots. The status is memory-only
// (a user-triggered pass); a restart simply lets the user start it again.
type UnlinkedRescanStatus struct {
	State           ScanState  `json:"state"`
	Phase           string     `json:"phase,omitempty"`
	QueuedAt        *time.Time `json:"queued_at,omitempty"`
	StartedAt       *time.Time `json:"started_at,omitempty"`
	FinishedAt      *time.Time `json:"finished_at,omitempty"`
	DurationMs      int64      `json:"duration_ms,omitempty"`
	Files           int        `json:"files"`
	Total           int        `json:"total"`
	TagReads        int        `json:"tag_reads"`
	Linked          int        `json:"linked"`
	Moved           int        `json:"moved"`
	SkippedConflict int        `json:"skipped_conflict"`
	Missing         int        `json:"missing"`
	FailedCount     int        `json:"failed_count"`
	FailedFiles     []string   `json:"failed_files,omitempty"`
	Error           string     `json:"error,omitempty"`
}

// UnlinkedRescanResult carries the counters a finished unlinked rescan
// reports. Failed lists paths whose tags could not be read; Missing counts
// rows whose path no longer exists (left for a full scan to prune or move).
type UnlinkedRescanResult struct {
	Files           int
	TagReads        int
	Linked          int
	Moved           int
	SkippedConflict int
	Missing         int
	Failed          []string
}

// Refresh scopes for RefreshTagsStatus.Scope: one run per artist page or
// release-group page target.
const (
	RefreshScopeArtist       = "artist"
	RefreshScopeReleaseGroup = "release_group"
)

// RefreshTagsStatus is the observable lifecycle of a tag refresh started
// from an artist or release-group page. One run covers every relink-release
// task the refresh enqueued; the status aggregates their per-release file
// counts and per-file outcomes. Like the unlinked rescan it is memory-only:
// the queued rewrite itself still survives a restart via pending relink
// tasks, but progress reporting starts over from idle. A run that never
// started is reported as idle.
type RefreshTagsStatus struct {
	Scope           string     `json:"scope"`
	TargetID        string     `json:"target_id"`
	State           ScanState  `json:"state"`
	QueuedAt        *time.Time `json:"queued_at,omitempty"`
	StartedAt       *time.Time `json:"started_at,omitempty"`
	FinishedAt      *time.Time `json:"finished_at,omitempty"`
	DurationMs      int64      `json:"duration_ms,omitempty"`
	Releases        int        `json:"releases"`
	ReleasesDone    int        `json:"releases_done"`
	Files           int        `json:"files"`
	Total           int        `json:"total"`
	Relinked        int        `json:"relinked"`
	Moved           int        `json:"moved"`
	SkippedConflict int        `json:"skipped_conflict"`
	FailedCount     int        `json:"failed_count"`
	Error           string     `json:"error,omitempty"`
}

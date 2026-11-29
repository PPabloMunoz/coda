package tasks

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/ppablomunoz/coda/internal/store"
)

// rescanUnlinked re-reads changed tags for every unlinked file under active
// roots and retries auto-linking, without walking the roots. It is the
// targeted counterpart of scanRoots for the unlinked-files page: tag edits
// made outside Coda are picked up without a full-library scan. Files that
// moved or appeared since the last scan still need a full scan, and missing
// rows are counted but left in place for that scan to prune.
//
// Sync uses the scan's settle rule, so unchanged files (same size+mtime with
// stored evidence) skip the tag parse and a repeat run reads nothing; the
// auto-link pass still retries every unlinked row from stored evidence, so
// newly imported tracks link without any tag reads.
func (r *Runner) rescanUnlinked(ctx context.Context) {
	start := time.Now()
	scanStart := time.Now().UTC().Format(time.RFC3339)
	r.queue.markUnlinkedRescanRunning()
	r.log.Info("rescanning unlinked files...")

	rootIDs, _, err := r.st.LoadSyncState(ctx)
	if err != nil {
		r.failUnlinkedRescan(ctx, err, start)
		return
	}
	if len(rootIDs) == 0 {
		r.queue.markUnlinkedRescanDone(UnlinkedRescanResult{}, time.Since(start))
		r.log.Info("rescan unlinked done: no library roots configured")
		return
	}

	total, err := r.st.CountUnlinkedFilesForRescan(ctx)
	if err != nil {
		r.failUnlinkedRescan(ctx, err, start)
		return
	}
	r.queue.setUnlinkedRescanProgress(0, total, UnlinkedRescanPhaseReading)

	const batch = 200
	var afterID int64
	var result UnlinkedRescanResult
	var tagReadMs int64

	for {
		rows, err := r.st.ListUnlinkedFilesForRescan(ctx, afterID, batch)
		if err != nil {
			r.failUnlinkedRescan(ctx, err, start)
			return
		}
		if len(rows) == 0 {
			break
		}
		afterID = rows[len(rows)-1].ID
		result.Files += len(rows)
		r.queue.setUnlinkedRescanProgress(result.Files, total, UnlinkedRescanPhaseReading)

		chunk := make([]store.ScannedFile, 0, len(rows))
		for _, row := range rows {
			fi, err := os.Stat(row.Path)
			if err != nil {
				// Missing path: leave the row alone so a full scan can
				// prune it or pick the file up at its new location.
				result.Missing++
				r.log.Debugf("rescan unlinked file=%d stat %q: %v", row.ID, row.Path, err)
				continue
			}
			chunk = append(chunk, store.ScannedFile{
				LibraryRoot: row.RootPath,
				Path:        row.Path,
				SizeBytes:   fi.Size(),
				MtimeNs:     fi.ModTime().UnixNano(),
				FormatHint:  row.FormatHint,
			})
		}
		if len(chunk) == 0 {
			continue
		}

		stats, err := r.st.SyncFileChunk(ctx, chunk, scanStart, rootIDs)
		if err != nil {
			r.failUnlinkedRescan(ctx, err, start)
			return
		}
		result.TagReads += stats.TagReads
		result.Failed = append(result.Failed, stats.Failed...)
		tagReadMs += stats.TagReadMs
	}

	r.queue.setUnlinkedRescanProgress(result.Files, total, UnlinkedRescanPhaseLinking)
	auto := r.autoLinkUnlinkedMoves(ctx)
	result.Linked = auto.Linked
	result.Moved = auto.Moved
	result.SkippedConflict = auto.SkippedConflict
	if ctx.Err() != nil {
		r.failUnlinkedRescan(ctx, ctx.Err(), start)
		return
	}

	r.queue.markUnlinkedRescanDone(result, time.Since(start))
	r.log.Infof("rescan unlinked done: files=%d tag_reads=%d linked=%d moved=%d skipped=%d missing=%d failed=%d tag_read_ms=%d in %s",
		result.Files, result.TagReads, result.Linked, result.Moved, result.SkippedConflict,
		result.Missing, len(result.Failed), tagReadMs, time.Since(start))
}

// failUnlinkedRescan records a failed targeted rescan. A shutdown interrupt
// leaves the in-memory status running: the process is exiting and a restart
// starts from idle, so the user simply runs the pass again.
func (r *Runner) failUnlinkedRescan(ctx context.Context, err error, start time.Time) {
	if err == nil {
		err = fmt.Errorf("unknown error")
	}
	if ctx.Err() != nil && r.shuttingDown() {
		r.log.Warnf("rescan unlinked interrupted by shutdown, will not resume: %v", err)
		return
	}
	if ctx.Err() != nil {
		err = fmt.Errorf("rescan unlinked canceled: %w", err)
	}
	r.queue.markUnlinkedRescanFailed(err, time.Since(start))
	r.log.Errorf("rescan unlinked failed in %s: %v", time.Since(start), err)
}

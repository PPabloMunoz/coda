package tags

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ppablomunoz/coda/internal/utils"
)

// fileLocks serializes mutating tag operations per cleaned path. The
// scan's auto-link pass and the HTTP handlers can target the same audio
// file concurrently, and taglib / id3v2 must never write one file from
// two goroutines at once. Entries are evicted when the last user of a
// path releases, so the registry does not grow with every distinct file
// ever written; acquisition honors ctx so a canceled caller stops
// waiting instead of stacking behind the holder.
var fileLocks utils.KeyedMutex[string]

// tagLog reports best-effort ownership preservation failures. Tag writes
// are package-level functions with no handler to return warnings through,
// so a failed chown only warns here and the write still commits.
var tagLog = utils.New()

// preserveOwnership copies the original owner onto the temp file. It is a
// variable so tests can stub the platform helper to simulate a chown
// failure without changing file ownership.
var preserveOwnership = copyOwnership

// mutate applies write to a same-directory temporary copy of path and
// renames the copy over path, so a crash or error mid-write leaves the
// original file untouched. The rename is the single atomic commit point;
// everything before it only touches the temp file. Callers serialize on
// the per-path lock, making scan-time and handler-time writes mutually
// exclusive. The replacement keeps the original mode and, on Unix, the
// original uid/gid (best effort: a failed chown warns and the write still
// commits). xattrs/ACLs are not preserved; the new file inherits the
// directory defaults. ctx cancellation aborts before the rename (the
// temp copy is removed and the original survives); the write pass itself
// receives ctx so its TagLib calls can be interrupted too.
func mutate(ctx context.Context, path string, write func(context.Context, string) error) error {
	unlock, err := fileLocks.Lock(ctx, filepath.Clean(path))
	if err != nil {
		return fmt.Errorf("tags: lock %q: %w", path, err)
	}
	defer unlock()

	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("tags: stat %q: %w", path, err)
	}

	dir := filepath.Dir(path)
	src, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("tags: open %q: %w", path, err)
	}

	tmp, err := os.CreateTemp(dir, tempPattern(path))
	if err != nil {
		_ = src.Close()
		return fmt.Errorf("tags: create temp for %q: %w", path, err)
	}
	copyErr := utils.CopyWithContext(ctx, tmp, src)
	closeErr := tmp.Close()
	readErr := src.Close()
	if copyErr != nil || closeErr != nil || readErr != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("tags: copy %q: %w", path, errors.Join(copyErr, closeErr, readErr))
	}
	if err := os.Chmod(tmp.Name(), info.Mode().Perm()); err != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("tags: chmod temp for %q: %w", path, err)
	}
	if err := ctx.Err(); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}

	// Every write, including the second MP3 TXXX pass, happens on the
	// copy; a failure here removes it and the original survives.
	if err := write(ctx, tmp.Name()); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}

	// Best effort: keep the original owner on the replacement inode so
	// a library owned by another user (or Coda running as root) does not
	// silently change hands. A failure only warns; the tag write still
	// commits with the temp's owner.
	if err := preserveOwnership(tmp.Name(), info); err != nil {
		tagLog.Warnf("tags: preserve ownership for %q: %v", path, err)
	}

	// Cancellation before the rename abandons the write cleanly; after
	// it, the file has already committed and the rename is the result.
	if err := ctx.Err(); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	// Experiment: skip fsyncing the temp file before rename to cut NAS
	// round-trips. A crash between write and rename can now leave the
	// renamed file torn, so this is less durable than the old behavior.
	if err := os.Rename(tmp.Name(), path); err != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("tags: replace %q: %w", path, err)
	}
	// Best effort: persist the directory entry itself.
	syncDir(dir)
	return nil
}

// tempPrefix is the hidden temp name prefix used by tempPattern. Crashed
// tag writes can leave these copies behind; the library scan skips them
// and removes stale ones.
const tempPrefix = ".coda-tag-"

// IsTempFile reports whether name (base or full path) is a Coda tag-write
// temp file. It matches the tempPattern prefix, not the random suffix, so
// it also catches leftovers from crashed writes.
func IsTempFile(name string) bool {
	return strings.HasPrefix(filepath.Base(name), tempPrefix)
}

// tempPattern builds a hidden temp name in the same directory that keeps
// the original extension: taglib resolves file type by extension, so a
// bare ".tmp" name would fail to parse.
func tempPattern(path string) string {
	ext := filepath.Ext(path)
	if ext != "" {
		ext = "*" + ext
	}
	return tempPrefix + ext
}

// syncDir flushes a directory entry after a rename. Not every platform
// supports directory fsync; failures are deliberately ignored because the
// rename itself already succeeded.
func syncDir(dir string) {
	d, err := os.Open(dir)
	if err != nil {
		return
	}
	_ = d.Sync()
	_ = d.Close()
}

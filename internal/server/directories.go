package server

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
)

// maxBrowseEntries caps one directory listing: a pathological folder
// (think /usr/bin) must not produce an unbounded response.
const maxBrowseEntries = 500

type browseEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

type browseBookmark struct {
	Label string `json:"label"`
	Path  string `json:"path"`
}

type browseResponse struct {
	Path      string           `json:"path"`
	Parent    string           `json:"parent"`
	Truncated bool             `json:"truncated"`
	Bookmarks []browseBookmark `json:"bookmarks"`
	Entries   []browseEntry    `json:"entries"`
}

// browseFolders lists the subdirectories of ?path= (default: the server
// user's home) for the first-run wizard's folder picker. It serves the
// settings-gated surface: directory names are only exposed to clients
// that could already rewrite config.yaml. Symlinked and hidden
// directories are skipped, mirroring the library scanner, so a selected
// folder is always a real directory the root validation accepts.
func (h *Handler) browseFolders(c *gin.Context) {
	raw := strings.TrimSpace(c.Query("path"))
	home := ""
	if hdir, err := os.UserHomeDir(); err == nil {
		home = hdir
	}
	if raw == "" {
		raw = home
	}
	if raw == "" {
		raw = string(filepath.Separator)
	}

	clean := filepath.Clean(raw)
	if !filepath.IsAbs(clean) {
		h.writeAppError(c, settingsInvalidInput(
			fmt.Sprintf("path %q is invalid: needs to be an absolute path", raw),
			fmt.Errorf("browse path %q is not absolute", raw)))
		return
	}

	info, err := os.Stat(clean)
	if err != nil || !info.IsDir() {
		cause := fmt.Errorf("browse path %q is not a directory", clean)
		if err != nil {
			cause = fmt.Errorf("browse path %q: %w", clean, err)
		}
		h.writeAppError(c, settingsInvalidInput(
			fmt.Sprintf("path %q does not exist or is not a folder", clean),
			cause))
		return
	}
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		clean = resolved
	}

	dirEntries, err := os.ReadDir(clean)
	if err != nil {
		h.writeAppError(c, settingsInvalidInput(
			fmt.Sprintf("folder %q cannot be listed", clean),
			fmt.Errorf("read directory %q: %w", clean, err)))
		return
	}

	entries := []browseEntry{}
	for _, entry := range dirEntries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		child := filepath.Join(clean, name)
		childInfo, err := os.Lstat(child)
		if err != nil || childInfo.Mode()&os.ModeSymlink != 0 || !childInfo.IsDir() {
			continue
		}
		entries = append(entries, browseEntry{Name: name, Path: child})
	}
	slices.SortFunc(entries, func(a, b browseEntry) int {
		if cmp := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.Name, b.Name)
	})

	truncated := false
	if len(entries) > maxBrowseEntries {
		entries = entries[:maxBrowseEntries]
		truncated = true
	}

	parent := filepath.Dir(clean)
	if parent == clean {
		parent = ""
	}

	c.JSON(http.StatusOK, browseResponse{
		Path:      clean,
		Parent:    parent,
		Truncated: truncated,
		Bookmarks: browseBookmarks(home),
		Entries:   entries,
	})
}

func browseBookmarks(home string) []browseBookmark {
	candidates := []browseBookmark{}
	if home != "" {
		candidates = append(candidates, browseBookmark{Label: "Home", Path: home})
		candidates = append(candidates, browseBookmark{
			Label: "Music",
			Path:  filepath.Join(home, "Music"),
		})
	}
	candidates = append(candidates, browseBookmark{Label: "Music (/music)", Path: "/music"})
	candidates = append(candidates, browseBookmark{
		Label: "Filesystem root",
		Path:  string(filepath.Separator),
	})

	out := []browseBookmark{}
	seen := map[string]struct{}{}
	for _, cand := range candidates {
		p := filepath.Clean(cand.Path)
		if _, dup := seen[p]; dup {
			continue
		}
		info, err := os.Stat(p)
		if err != nil || !info.IsDir() {
			continue
		}
		if resolved, err := filepath.EvalSymlinks(p); err == nil {
			p = resolved
		}
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, browseBookmark{Label: cand.Label, Path: p})
	}
	return out
}

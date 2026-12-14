package store

import (
	"database/sql/driver"
	"strings"
	"sync"
	"unicode"

	"golang.org/x/text/unicode/norm"
	"modernc.org/sqlite"
)

// init registers the deterministic unaccent SQLite function for diacritic-insensitive search.
func init() {
	sqlite.MustRegisterDeterministicScalarFunction(
		"unaccent",
		1,
		func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			if len(args) == 0 || args[0] == nil {
				return nil, nil
			}
			value, ok := args[0].(string)
			if !ok {
				return args[0], nil
			}
			return normalizeSearch(value), nil
		},
	)
}

// normalizeCache memoizes normalizeSearch results. The unaccent SQL
// function runs the fold once per row of every search query, and catalog
// titles/names repeat across queries, so caching turns most of those into a
// map lookup. The cache is bounded: at the limit it is cleared wholesale
// rather than evicting entry by entry (search text is cheap to recompute).
var (
	normalizeMu    sync.Mutex
	normalizeCache = make(map[string]string)
)

const normalizeCacheLimit = 262144

// normalizeSearch strips diacritics and lowercases text for SQLite searches.
func normalizeSearch(value string) string {
	normalizeMu.Lock()
	cached, ok := normalizeCache[value]
	normalizeMu.Unlock()
	if ok {
		return cached
	}
	result := foldSearch(value)
	normalizeMu.Lock()
	if len(normalizeCache) >= normalizeCacheLimit {
		clear(normalizeCache)
	}
	normalizeCache[value] = result
	normalizeMu.Unlock()
	return result
}

// foldSearch is the uncached diacritic fold behind normalizeSearch.
func foldSearch(value string) string {
	decomposed := norm.NFD.String(value)
	var result strings.Builder
	result.Grow(len(decomposed))
	for _, r := range decomposed {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		result.WriteRune(r)
	}
	return strings.ToLower(result.String())
}

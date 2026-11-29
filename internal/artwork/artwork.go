package artwork

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"

	apperrors "github.com/ppablomunoz/coda/internal/errors"
	"github.com/ppablomunoz/coda/internal/utils"
)

const (
	// Sources mirror the store CoverSource* values so Fetcher results can be
	// recorded directly. 'upload' is written by the upload handlers, which
	// bypass the fetcher entirely.
	SourceCoverArtArchive = "coverartarchive"
	SourceDeezer          = "deezer"
	SourceiTunes          = "itunes"
	SourceWikimedia       = "wikimedia"
	SourceUpload          = "upload"

	DefaultCAABaseURL     = "https://coverartarchive.org"
	DefaultDeezerBaseURL  = "https://api.deezer.com"
	DefaultiTunesBaseURL  = "https://itunes.apple.com"
	DefaultCommonsBaseURL = "https://commons.wikimedia.org"
	defaultTimeout        = 15 * time.Second
	// DefaultFetchConcurrency bounds concurrent provider chains across the
	// whole process. Imports and scans run through the serial task queue
	// (one fetch at a time there), so 3 leaves headroom for a couple of
	// lazy cover GETs while keeping total outbound pressure and transient
	// download memory bounded.
	DefaultFetchConcurrency = 3
	// DefaultFetchTimeout is the total deadline for one cover fetch
	// (all providers together), so one missing cover cannot hold a request
	// for the sum of every per-request HTTP timeout.
	DefaultFetchTimeout = 20 * time.Second
	// DefaultMaxBytes caps a single cached image at 15MB so a rogue
	// response can't blow up the cache. The upload handlers reuse the
	// same limit so cached bytes never exceed what the fetcher can write.
	DefaultMaxBytes int64 = 15 << 20
)

// Result is one fetched cover image.
type Result struct {
	Bytes []byte
	MIME  string // image/jpeg, image/png or image/webp
	// Source is one of the Source* constants; SourceURL is the URL the bytes
	// were downloaded from (CAA front URL or Deezer CDN URL, '' for uploads).
	Source    string
	SourceURL string
}

type Config struct {
	// UserAgent is required (app name/version + contact), same convention as
	// the MusicBrainz client.
	UserAgent      string
	CAABaseURL     string
	DeezerBaseURL  string
	ITunesBaseURL  string
	CommonsBaseURL string
	Timeout        time.Duration
	MaxBytes       int64
	// Concurrency bounds concurrent provider chains (prefetch + lazy GETs
	// share one Fetcher, so one semaphore). <=0 defaults.
	Concurrency int
	// FetchTimeout is the total deadline for one Fetch/FetchArtist call,
	// covering the whole provider chain. <=0 defaults.
	FetchTimeout time.Duration
	Logger       *utils.Logger // optional; transient failures log at Warn
}

type Fetcher struct {
	caaBase      string
	deezerBase   string
	itunesBase   string
	commonsBase  string
	http         *http.Client
	ua           string
	maxBytes     int64
	fetchTimeout time.Duration
	// sem bounds concurrent provider chains process-wide; every Fetch and
	// FetchArtist holds one slot for its whole chain.
	sem chan struct{}
	log *utils.Logger
}

// errImageTooLarge is a control-flow signal, not an API error: download
// returns it when a provider's image exceeds maxBytes, and Fetch treats it
// like a miss so the next provider is tried. It never escapes Fetch.
var errImageTooLarge = errors.New("artwork: image too large")

// errUnsupportedContent and errEmptyImage stay plain sentinels so both
// download (provider chain, internal errors) and FetchURL (user-supplied
// URL, invalid input) can classify the same bytes with errors.Is without
// nesting AppErrors.
var (
	errUnsupportedContent = errors.New("unsupported content")
	errEmptyImage         = errors.New("empty image")
)

// largeDownloadThreshold is the body size above which downloads serialize
// on largeDownloadSem. Thumbnails (typically well under this, with a known
// length) stay concurrent up to the fetch semaphore; large or unknown-length
// originals take the extra slot so several 15MB bodies can never sit in
// memory together.
const largeDownloadThreshold = 2 << 20

// largeDownloadSem serializes large/unknown-length image downloads
// process-wide. Only the body-read path takes the slot; provider JSON,
// thumbnails, and decode work never wait on it.
var largeDownloadSem = make(chan struct{}, 1)

// providerAttempt renders one provider's outcome for the fetch summary log.
// A miss and an oversized image are control-flow outcomes, not failures, so
// they stay short; everything else carries its full cause via LogDetail.
func providerAttempt(provider string, err error) string {
	switch {
	case apperrors.Is(err, apperrors.ErrNotFound):
		return provider + ": no match"
	case errors.Is(err, errImageTooLarge):
		return provider + ": image too large"
	default:
		return provider + ": " + apperrors.LogDetail(err)
	}
}

// fetchSummary logs one line describing every provider tried. It is a warning
// when the fetch failed (so operators see the attempts without digging through
// interleaved per-provider lines) and debug when all providers simply had no
// art, which is a normal miss.
func (f *Fetcher) fetchSummary(kind, id, artist, album string, attempts []string, started time.Time, failed bool) {
	label := fmt.Sprintf("%q", artist)
	if album != "" {
		label += " - " + fmt.Sprintf("%q", album)
	}
	msg := fmt.Sprintf("artwork: %s %s (%s): %s in %s",
		kind, id, label, strings.Join(attempts, "; "),
		time.Since(started).Round(time.Millisecond))
	if failed {
		f.warnf("%s", msg)
		return
	}
	f.debugf("%s", msg)
}

// MaxCoverURLLen caps a pasted cover URL at 2 KiB: long enough for any real
// image link, short enough to stay far under the JSON body cap.
const MaxCoverURLLen = 2048

// normName lowercases and strips diacritics so "Sofía Cámara" matches
// "Sofia Camara". Same recipe as store.normalizeSearch: text-search
// providers must verify candidate names or a same-name stranger wins.
func normName(s string) string {
	decomposed := norm.NFD.String(strings.TrimSpace(s))
	var b strings.Builder
	b.Grow(len(decomposed))
	for _, r := range decomposed {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		b.WriteRune(r)
	}
	return strings.ToLower(b.String())
}

// New validates config defaults and returns a cover/artist-photo Fetcher.
func New(cfg Config) (*Fetcher, error) {
	if strings.TrimSpace(cfg.UserAgent) == "" {
		return nil, fmt.Errorf("artwork: UserAgent is required (app name/version + contact)")
	}
	if cfg.CAABaseURL == "" {
		cfg.CAABaseURL = DefaultCAABaseURL
	}
	if cfg.DeezerBaseURL == "" {
		cfg.DeezerBaseURL = DefaultDeezerBaseURL
	}
	if cfg.ITunesBaseURL == "" {
		cfg.ITunesBaseURL = DefaultiTunesBaseURL
	}
	if cfg.CommonsBaseURL == "" {
		cfg.CommonsBaseURL = DefaultCommonsBaseURL
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = defaultTimeout
	}
	if cfg.MaxBytes <= 0 {
		cfg.MaxBytes = DefaultMaxBytes
	}
	if cfg.Concurrency <= 0 {
		cfg.Concurrency = DefaultFetchConcurrency
	}
	if cfg.FetchTimeout <= 0 {
		cfg.FetchTimeout = DefaultFetchTimeout
	}
	return &Fetcher{
		caaBase:      strings.TrimRight(cfg.CAABaseURL, "/"),
		deezerBase:   strings.TrimRight(cfg.DeezerBaseURL, "/"),
		itunesBase:   strings.TrimRight(cfg.ITunesBaseURL, "/"),
		commonsBase:  strings.TrimRight(cfg.CommonsBaseURL, "/"),
		http:         &http.Client{Timeout: cfg.Timeout},
		ua:           cfg.UserAgent,
		maxBytes:     cfg.MaxBytes,
		fetchTimeout: cfg.FetchTimeout,
		sem:          make(chan struct{}, cfg.Concurrency),
		log:          cfg.Logger,
	}, nil
}

// Debugf logs at debug level; tasks use it for cache hit/miss lines so
// cache behavior is visible with CODA_DEBUG=1 without a metrics subsystem.
func (f *Fetcher) Debugf(format string, args ...any) {
	f.debugf(format, args...)
}

// acquire holds one provider-chain slot until release is called. It honors
// ctx so a shutting-down request never waits forever for a slot.
func (f *Fetcher) acquire(ctx context.Context) (release func(), err error) {
	select {
	case f.sem <- struct{}{}:
		return func() { <-f.sem }, nil
	case <-ctx.Done():
		return nil, apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("artwork: wait for provider slot: %w", ctx.Err()),
		)
	}
}

// Fetch returns the release cover, trying providers in order (CAA, Deezer,
// then iTunes). It returns ErrNotFound only when no provider has usable art;
// transient upstream failures surface as errors so callers retry later
// instead of caching a miss. Artist/album feed the text-search fallbacks.
func (f *Fetcher) Fetch(ctx context.Context, releaseMBID, artist, album string) (*Result, error) {
	if err := utils.ValidateMBID(releaseMBID); err != nil {
		return nil, apperrors.ErrInvalidID
	}
	ctx, cancel := context.WithTimeout(ctx, f.fetchTimeout)
	defer cancel()
	release, err := f.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	f.debugf("artwork: fetch release %s (in-flight %d/%d)", releaseMBID, len(f.sem), cap(f.sem))
	started := time.Now()
	attempts := make([]string, 0, 3)

	var caaErr, deezerErr, itunesErr error
	if res, err := f.fetchCAA(ctx, releaseMBID); err == nil {
		f.debugf("artwork: fetched release %s from %s", releaseMBID, res.Source)
		return res, nil
	} else if apperrors.Is(err, apperrors.ErrNotFound) {
		f.debugf("artwork: no CAA art for release %s", releaseMBID)
		attempts = append(attempts, providerAttempt("CAA", err))
	} else if errors.Is(err, errImageTooLarge) {
		f.debugf("artwork: CAA art for release %s exceeds size limit, trying fallback", releaseMBID)
		attempts = append(attempts, providerAttempt("CAA", err))
	} else {
		caaErr = err
		attempts = append(attempts, providerAttempt("CAA", err))
		f.warnf("artwork: CAA fetch for release %s failed: %s", releaseMBID, apperrors.LogDetail(err))
	}

	if res, err := f.fetchDeezer(ctx, artist, album); err == nil {
		f.debugf("artwork: fetched release %s from %s", releaseMBID, res.Source)
		return res, nil
	} else if apperrors.Is(err, apperrors.ErrNotFound) {
		f.debugf("artwork: no Deezer art for release %s", releaseMBID)
		attempts = append(attempts, providerAttempt("Deezer", err))
	} else if errors.Is(err, errImageTooLarge) {
		f.debugf("artwork: Deezer art for release %s exceeds size limit, trying fallback", releaseMBID)
		attempts = append(attempts, providerAttempt("Deezer", err))
	} else {
		deezerErr = err
		attempts = append(attempts, providerAttempt("Deezer", err))
		f.warnf("artwork: Deezer fetch for release %s failed: %s", releaseMBID, apperrors.LogDetail(err))
	}

	if res, err := f.fetchiTunes(ctx, artist, album); err == nil {
		f.debugf("artwork: fetched release %s from %s", releaseMBID, res.Source)
		return res, nil
	} else if apperrors.Is(err, apperrors.ErrNotFound) {
		f.debugf("artwork: no iTunes art for release %s", releaseMBID)
		attempts = append(attempts, providerAttempt("iTunes", err))
	} else if errors.Is(err, errImageTooLarge) {
		f.debugf("artwork: iTunes art for release %s exceeds size limit", releaseMBID)
		attempts = append(attempts, providerAttempt("iTunes", err))
	} else {
		itunesErr = err
		attempts = append(attempts, providerAttempt("iTunes", err))
		f.warnf("artwork: iTunes fetch for release %s failed: %s", releaseMBID, apperrors.LogDetail(err))
	}

	// Prefer surfacing a real failure over a miss so callers don't treat an
	// outage as "no art exists". The summary line names every provider tried
	// so an outage is not confused with "nothing matched".
	failed := caaErr != nil || deezerErr != nil || itunesErr != nil
	f.fetchSummary("release", releaseMBID, artist, album, attempts, started, failed)
	switch {
	case caaErr != nil:
		return nil, caaErr
	case deezerErr != nil:
		return nil, deezerErr
	case itunesErr != nil:
		return nil, itunesErr
	}
	return nil, apperrors.ErrNotFound
}

// FetchArtist returns an artist photo, trying Deezer then iTunes then
// Wikimedia Commons. Artist art is display-only (never embedded into files).
// It returns ErrNotFound only when no provider has usable art; transient
// upstream failures surface as errors so callers retry later instead of
// caching a miss.
func (f *Fetcher) FetchArtist(ctx context.Context, artistMBID, artistName string) (*Result, error) {
	if err := utils.ValidateMBID(artistMBID); err != nil {
		return nil, apperrors.ErrInvalidID
	}
	ctx, cancel := context.WithTimeout(ctx, f.fetchTimeout)
	defer cancel()
	release, err := f.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	f.debugf("artwork: fetch artist %s (in-flight %d/%d)", artistMBID, len(f.sem), cap(f.sem))
	started := time.Now()
	attempts := make([]string, 0, 3)

	var deezerErr, itunesErr, wikiErr error
	if res, err := f.fetchDeezerArtist(ctx, artistName); err == nil {
		f.debugf("artwork: fetched artist %s from %s", artistMBID, res.Source)
		return res, nil
	} else if apperrors.Is(err, apperrors.ErrNotFound) {
		f.debugf("artwork: no Deezer photo for artist %s", artistMBID)
		attempts = append(attempts, providerAttempt("Deezer", err))
	} else if errors.Is(err, errImageTooLarge) {
		f.debugf("artwork: Deezer photo for artist %s exceeds size limit, trying fallback", artistMBID)
		attempts = append(attempts, providerAttempt("Deezer", err))
	} else {
		deezerErr = err
		attempts = append(attempts, providerAttempt("Deezer", err))
		f.warnf("artwork: Deezer photo fetch for artist %s failed: %s", artistMBID, apperrors.LogDetail(err))
	}

	if res, err := f.fetchiTunesArtist(ctx, artistName); err == nil {
		f.debugf("artwork: fetched artist %s from %s", artistMBID, res.Source)
		return res, nil
	} else if apperrors.Is(err, apperrors.ErrNotFound) {
		f.debugf("artwork: no iTunes photo for artist %s", artistMBID)
		attempts = append(attempts, providerAttempt("iTunes", err))
	} else if errors.Is(err, errImageTooLarge) {
		f.debugf("artwork: iTunes photo for artist %s exceeds size limit, trying fallback", artistMBID)
		attempts = append(attempts, providerAttempt("iTunes", err))
	} else {
		itunesErr = err
		attempts = append(attempts, providerAttempt("iTunes", err))
		f.warnf("artwork: iTunes photo fetch for artist %s failed: %s", artistMBID, apperrors.LogDetail(err))
	}

	if res, err := f.fetchWikimedia(ctx, artistName); err == nil {
		f.debugf("artwork: fetched artist %s from %s", artistMBID, res.Source)
		return res, nil
	} else if apperrors.Is(err, apperrors.ErrNotFound) {
		f.debugf("artwork: no Wikimedia photo for artist %s", artistMBID)
		attempts = append(attempts, providerAttempt("Wikimedia", err))
	} else if errors.Is(err, errImageTooLarge) {
		f.debugf("artwork: Wikimedia photo for artist %s exceeds size limit", artistMBID)
		attempts = append(attempts, providerAttempt("Wikimedia", err))
	} else {
		wikiErr = err
		attempts = append(attempts, providerAttempt("Wikimedia", err))
		f.warnf("artwork: Wikimedia fetch for artist %s failed: %s", artistMBID, apperrors.LogDetail(err))
	}

	failed := deezerErr != nil || itunesErr != nil || wikiErr != nil
	f.fetchSummary("artist", artistMBID, artistName, "", attempts, started, failed)
	switch {
	case deezerErr != nil:
		return nil, deezerErr
	case itunesErr != nil:
		return nil, itunesErr
	case wikiErr != nil:
		return nil, wikiErr
	}
	return nil, apperrors.ErrNotFound
}

// normalizeResult downscales and recompresses provider bytes into the
// cached form (max 1200px JPEG). A corrupt or absurd image from a
// provider is that provider's failure, so it wraps as an internal error
// and the fetch chain falls through to the next provider instead of
// caching garbage that would then be embedded into the user's files.
func (f *Fetcher) normalizeResult(source, sourceURL string, body []byte) (*Result, error) {
	norm, mime, err := Normalize(body)
	if err != nil {
		return nil, apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("artwork: normalize %s image: %w", source, err),
		)
	}
	f.debugf("artwork: normalized %s %d -> %d bytes", source, len(body), len(norm))
	return &Result{
		Bytes:     norm,
		MIME:      mime,
		Source:    source,
		SourceURL: sourceURL,
	}, nil
}

// download GETs url, capping the body at maxBytes, and sniffs the MIME type
// from magic bytes so an HTML error page never passes as art. Non-200s map
// to ErrNotFound (404) or a wrapped internal error. A declared Content-Length
// over maxBytes fails fast without reading the body, and large or
// unknown-length bodies serialize on largeDownloadSem so several 15MB
// originals can never sit in memory together; thumbnails stay concurrent.
func (f *Fetcher) download(ctx context.Context, url string) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, "", apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("artwork: build request: %w", err),
		)
	}
	req.Header.Set("User-Agent", f.ua)
	req.Header.Set("Accept", "image/*")

	resp, err := f.http.Do(req)
	if err != nil {
		return nil, "", apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("artwork: request: %w", err),
		)
	}
	defer func() { _ = resp.Body.Close() }()

	switch resp.StatusCode {
	case http.StatusOK:
		// keep going
	case http.StatusNotFound:
		return nil, "", apperrors.ErrNotFound
	default:
		return nil, "", apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("artwork: status %d", resp.StatusCode),
		)
	}

	// Fail fast on a declared oversized body without buffering it.
	if resp.ContentLength > f.maxBytes {
		return nil, "", errImageTooLarge
	}

	// Large or unknown-length bodies serialize: only the body-read path
	// takes this slot, so thumbnails stay concurrent.
	large := resp.ContentLength < 0 || resp.ContentLength > largeDownloadThreshold
	if large {
		select {
		case largeDownloadSem <- struct{}{}:
			defer func() { <-largeDownloadSem }()
		case <-ctx.Done():
			return nil, "", apperrors.Wrap(
				apperrors.ErrInternal,
				fmt.Errorf("artwork: wait for download slot: %w", ctx.Err()),
			)
		}
	}

	// Pre-size from a trustworthy Content-Length so ReadAll growth never
	// briefly holds ~2x the body.
	var buf bytes.Buffer
	if resp.ContentLength > 0 && resp.ContentLength <= f.maxBytes {
		buf.Grow(int(resp.ContentLength))
	}
	if _, err := io.Copy(&buf, io.LimitReader(resp.Body, f.maxBytes+1)); err != nil {
		return nil, "", apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("artwork: read body: %w", err),
		)
	}
	body := buf.Bytes()
	f.debugf("artwork: downloaded %d bytes %s", len(body), url)
	if int64(len(body)) > f.maxBytes {
		// Too big for the cache: signal the chain to try the next
		// provider instead of failing the fetch.
		return nil, "", errImageTooLarge
	}
	if len(body) == 0 {
		return nil, "", apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("artwork: %w", errEmptyImage),
		)
	}
	mime := http.DetectContentType(body)
	switch mime {
	case "image/jpeg", "image/png", "image/webp":
		return body, mime, nil
	default:
		return nil, "", apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("artwork: %w %q", errUnsupportedContent, mime),
		)
	}
}

// FetchURL downloads a user-supplied image URL for a manual cover/photo
// upload. It validates the URL (http/https, no embedded credentials),
// reuses the provider download limits (timeout, 15MB cap, magic-byte
// sniffing), and records the URL as the result source. Bad URLs, 404s,
// non-images, and oversized bodies answer INVALID_INPUT; transport failures
// stay internal so they read as server errors, not bad input.
func (f *Fetcher) FetchURL(ctx context.Context, rawURL string) (*Result, error) {
	raw := strings.TrimSpace(rawURL)
	if raw == "" || len(raw) > MaxCoverURLLen {
		return nil, apperrors.Wrap(
			apperrors.ErrInvalidInput,
			fmt.Errorf("artwork: bad cover URL"),
		)
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return nil, apperrors.Wrap(
			apperrors.ErrInvalidInput,
			fmt.Errorf("artwork: bad cover URL"),
		)
	}
	ctx, cancel := context.WithTimeout(ctx, f.fetchTimeout)
	defer cancel()
	release, err := f.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	f.debugf("artwork: fetch URL (in-flight %d/%d)", len(f.sem), cap(f.sem))
	body, _, err := f.download(ctx, raw)
	if err != nil {
		switch {
		case errors.Is(err, errImageTooLarge):
			return nil, apperrors.Wrap(
				apperrors.ErrInvalidInput,
				fmt.Errorf("artwork: cover URL image exceeds size limit"),
			)
		case apperrors.Is(err, apperrors.ErrNotFound):
			return nil, apperrors.Wrap(
				apperrors.ErrInvalidInput,
				fmt.Errorf("artwork: cover URL returned no image"),
			)
		case errors.Is(err, errUnsupportedContent):
			return nil, apperrors.Wrap(
				apperrors.ErrInvalidInput,
				fmt.Errorf("artwork: cover URL is not a JPEG, PNG, or WebP image"),
			)
		case errors.Is(err, errEmptyImage):
			return nil, apperrors.Wrap(
				apperrors.ErrInvalidInput,
				fmt.Errorf("artwork: cover URL returned an empty image"),
			)
		default:
			return nil, err
		}
	}
	f.debugf("artwork: fetched cover from URL %s", raw)
	norm, mime, err := Normalize(body)
	if err != nil {
		return nil, apperrors.Wrap(
			apperrors.ErrInvalidInput,
			fmt.Errorf("artwork: cover URL image is not a usable JPEG, PNG, or WebP image"),
		)
	}
	return &Result{Bytes: norm, MIME: mime, Source: SourceUpload, SourceURL: raw}, nil
}

func (f *Fetcher) warnf(format string, args ...any) {
	if f.log != nil {
		f.log.Warnf(format, args...)
	}
}

func (f *Fetcher) debugf(format string, args ...any) {
	if f.log != nil {
		f.log.Debugf(format, args...)
	}
}

package artwork

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"syscall"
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
	// DefaultFetchConcurrency bounds concurrent cover fetches across the
	// whole process. Each fetch fans out to one goroutine per provider, so
	// this bounds providers too (at most three requests per in-flight
	// fetch). Imports and scans run through the serial task queue
	// (one fetch at a time there), so 3 leaves headroom for a couple of
	// lazy cover GETs while keeping total outbound pressure and transient
	// download memory bounded.
	DefaultFetchConcurrency = 3
	// DefaultFetchTimeout is the total deadline for one cover fetch
	// (all providers together), so one missing cover cannot hold a request
	// for the sum of every per-request HTTP timeout.
	DefaultFetchTimeout = 20 * time.Second
	// DefaultProviderTimeout is the per-provider deadline within one fetch:
	// a provider that exceeds it fails (as a transient error) without
	// holding the whole fetch open until FetchTimeout. It never exceeds
	// the overall fetch deadline.
	DefaultProviderTimeout = 10 * time.Second
	// DefaultMaxBytes caps a single cached image at 15MB so a rogue
	// response can't blow up the cache. The upload handlers reuse the
	// same limit so cached bytes never exceed what the fetcher can write.
	DefaultMaxBytes int64 = 15 << 20
)

// artworkHostSuffixes bounds provider downloads to the fixed CDN/archive
// hosts the providers serve covers from. Exact hosts are seeded per
// Fetcher from these plus the configured provider base hostnames.
var artworkHostSuffixes = []string{
	".archive.org",   // CAA originals and their redirect targets
	".dzcdn.net",     // Deezer CDN
	".mzstatic.com",  // Apple/iTunes CDN
	".wikimedia.org", // Wikimedia upload thumbs
}

var artworkHostsExact = []string{
	"coverartarchive.org",
	"archive.org",
	"upload.wikimedia.org",
}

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
	// covering all providers together. <=0 defaults.
	FetchTimeout time.Duration
	// ProviderTimeout is the deadline for a single provider goroutine
	// within one fetch. <=0 defaults (capped at FetchTimeout).
	ProviderTimeout time.Duration
	Logger          utils.Logger // optional (nil = noop); transient failures log at Warn
	// AllowPrivateHosts disables the SSRF host allowlist and dial-time
	// private-IP filtering. For tests and local provider mirrors only;
	// production wiring never sets it. A loopback/private provider base
	// URL enables it implicitly (see New).
	AllowPrivateHosts bool
}

type Fetcher struct {
	caaBase         string
	deezerBase      string
	itunesBase      string
	commonsBase     string
	http            *http.Client
	ua              string
	maxBytes        int64
	fetchTimeout    time.Duration
	providerTimeout time.Duration
	// sem bounds concurrent cover fetches process-wide; every Fetch and
	// FetchArtist holds one slot for its whole provider fan-out.
	sem chan struct{}
	log utils.Logger
	// allowPrivateHosts disables the SSRF guards (download host
	// allowlist and dial-time private-IP filtering). It is derived in
	// New when a configured provider base points at a loopback/private
	// host (local mirrors, httptest servers); the production defaults
	// are public hosts, so the guards stay on there.
	allowPrivateHosts bool
	// allowedHosts is the exact-match half of the download allowlist:
	// artworkHostsExact plus the configured base hostnames.
	allowedHosts map[string]struct{}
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
	if cfg.ProviderTimeout <= 0 {
		cfg.ProviderTimeout = DefaultProviderTimeout
		if cfg.FetchTimeout < cfg.ProviderTimeout {
			cfg.ProviderTimeout = cfg.FetchTimeout
		}
	}
	allowPrivate := cfg.AllowPrivateHosts ||
		baseHostIsPrivate(cfg.CAABaseURL) ||
		baseHostIsPrivate(cfg.DeezerBaseURL) ||
		baseHostIsPrivate(cfg.ITunesBaseURL) ||
		baseHostIsPrivate(cfg.CommonsBaseURL)
	allowedHosts := make(map[string]struct{}, len(artworkHostsExact)+4)
	for _, host := range artworkHostsExact {
		allowedHosts[host] = struct{}{}
	}
	for _, base := range []string{
		cfg.CAABaseURL,
		cfg.DeezerBaseURL,
		cfg.ITunesBaseURL,
		cfg.CommonsBaseURL,
	} {
		if parsed, err := url.Parse(base); err == nil && parsed.Hostname() != "" {
			allowedHosts[strings.ToLower(parsed.Hostname())] = struct{}{}
		}
	}
	return &Fetcher{
		caaBase:           strings.TrimRight(cfg.CAABaseURL, "/"),
		deezerBase:        strings.TrimRight(cfg.DeezerBaseURL, "/"),
		itunesBase:        strings.TrimRight(cfg.ITunesBaseURL, "/"),
		commonsBase:       strings.TrimRight(cfg.CommonsBaseURL, "/"),
		http:              newGuardedClient(cfg.Timeout, allowPrivate),
		allowPrivateHosts: allowPrivate,
		allowedHosts:      allowedHosts,
		ua:                cfg.UserAgent,
		maxBytes:          cfg.MaxBytes,
		fetchTimeout:      cfg.FetchTimeout,
		providerTimeout:   cfg.ProviderTimeout,
		sem:               make(chan struct{}, cfg.Concurrency),
		log:               utils.OrNoop(cfg.Logger),
	}, nil
}

// blockedIP reports whether ip must never be dialed for a cover fetch:
// private, loopback, link-local (incl. cloud metadata 169.254.0.0/16),
// multicast, and unspecified addresses.
func blockedIP(ip net.IP) bool {
	return ip.IsPrivate() ||
		ip.IsLoopback() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsUnspecified()
}

// baseHostIsPrivate reports whether a configured provider base URL
// points at a loopback/private host (httptest servers, local mirrors).
func baseHostIsPrivate(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := parsed.Hostname()
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && blockedIP(ip)
}

// newGuardedClient builds the fetcher HTTP client. Unless allowPrivate
// is set, its dialer rejects blocked IPs at dial time — after DNS
// resolution, so rebinding and redirects to internal addresses are
// covered too. Redirects are capped at 5 hops.
func newGuardedClient(timeout time.Duration, allowPrivate bool) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if !allowPrivate {
		dialer := &net.Dialer{
			Control: func(_, address string, _ syscall.RawConn) error {
				host, _, err := net.SplitHostPort(address)
				if err != nil {
					return fmt.Errorf("artwork: bad dial address %q", address)
				}
				ip := net.ParseIP(host)
				if ip == nil {
					return fmt.Errorf("artwork: bad dial address %q", address)
				}
				if blockedIP(ip) {
					return fmt.Errorf("artwork: blocked dial to %s", ip)
				}
				return nil
			},
		}
		transport.DialContext = dialer.DialContext
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(_ *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return fmt.Errorf("artwork: too many redirects")
			}
			return nil
		},
	}
}

// allowedArtworkHost reports whether host is an authorized provider
// download target: an exact configured host or a known CDN/archive
// suffix. The leading dot in the suffixes keeps lookalikes such as
// "evilarchive.org" and "archive.org.evil.com" out.
func (f *Fetcher) allowedArtworkHost(host string) bool {
	host = strings.ToLower(host)
	if _, ok := f.allowedHosts[host]; ok {
		return true
	}
	for _, suffix := range artworkHostSuffixes {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return false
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

// providerRun is one provider attempt in a fan-out fetch. Providers are
// listed in preference order; runProviders preserves that order in its
// results regardless of completion order.
type providerRun struct {
	name string
	run  func(ctx context.Context) (*Result, error)
}

// providerOutcome is one finished provider attempt: exactly one of res
// (usable art) or err is meaningful.
type providerOutcome struct {
	res *Result
	err error
}

// runProviders launches one goroutine per provider, waits for every one of
// them to finish, and returns their outcomes in preference (input) order.
// Each goroutine runs under its own ProviderTimeout derived from ctx, so a
// slow provider fails as a transient error instead of holding the fetch
// open until the overall deadline; ctx itself (the FetchTimeout deadline,
// or caller cancellation) still bounds all of them together. Each goroutine
// writes only its own outcome slot, and Wait establishes the happens-before
// edge for reading them afterwards.
func (f *Fetcher) runProviders(ctx context.Context, providers []providerRun) []providerOutcome {
	outcomes := make([]providerOutcome, len(providers))
	var wg sync.WaitGroup
	for i, p := range providers {
		wg.Add(1)
		go func(i int, p providerRun) {
			defer wg.Done()
			pctx := ctx
			if f.providerTimeout > 0 {
				var cancel context.CancelFunc
				pctx, cancel = context.WithTimeout(ctx, f.providerTimeout)
				defer cancel()
			}
			outcomes[i].res, outcomes[i].err = p.run(pctx)
		}(i, p)
	}
	wg.Wait()
	return outcomes
}

// selectProviderOutcome picks the winning outcome in preference order: the
// first provider with usable art wins, even if it finished last. A miss
// (ErrNotFound) or an oversized image simply drops that provider. If no
// provider produced art, the first transient failure in preference order is
// returned so callers retry later instead of caching a miss; only when
// every provider missed is the result ErrNotFound. Attempts are summarized
// in preference order, after all providers have finished.
func (f *Fetcher) selectProviderOutcome(kind, id, artist, album string, providers []providerRun, outcomes []providerOutcome, started time.Time) (*Result, error) {
	attempts := make([]string, 0, len(providers))
	var firstErr error
	for i, out := range outcomes {
		name := providers[i].name
		if out.err == nil {
			f.debugf("artwork: fetched %s %s from %s", kind, id, out.res.Source)
			return out.res, nil
		}
		attempts = append(attempts, providerAttempt(name, out.err))
		switch {
		case apperrors.Is(out.err, apperrors.ErrNotFound):
			f.debugf("artwork: no %s art for %s %s", name, kind, id)
		case errors.Is(out.err, errImageTooLarge):
			f.debugf("artwork: %s art for %s %s exceeds size limit", name, kind, id)
		default:
			if firstErr == nil {
				firstErr = out.err
			}
			f.warnf("artwork: %s fetch for %s %s failed: %s", name, kind, id, apperrors.LogDetail(out.err))
		}
	}
	f.fetchSummary(kind, id, artist, album, attempts, started, firstErr != nil)
	if firstErr != nil {
		return nil, firstErr
	}
	return nil, apperrors.ErrNotFound
}

// Fetch returns the release cover. All providers (CAA, Deezer, iTunes) are
// fetched concurrently — one goroutine each, bounded by ProviderTimeout —
// and the result is selected in that preference order once every provider
// has finished, so CAA art wins even if a fallback happened to answer
// first. It returns ErrNotFound only when no provider has usable art;
// transient upstream failures surface as errors so callers retry later
// instead of caching a miss. Artist/album feed the text-search providers.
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
	providers := []providerRun{
		{"CAA", func(ctx context.Context) (*Result, error) { return f.fetchCAA(ctx, releaseMBID) }},
		{"Deezer", func(ctx context.Context) (*Result, error) { return f.fetchDeezer(ctx, artist, album) }},
		{"iTunes", func(ctx context.Context) (*Result, error) { return f.fetchiTunes(ctx, artist, album) }},
	}
	outcomes := f.runProviders(ctx, providers)
	return f.selectProviderOutcome("release", releaseMBID, artist, album, providers, outcomes, started)
}

// FetchArtist returns an artist photo. All providers (Deezer, iTunes,
// Wikimedia Commons) are fetched concurrently — one goroutine each,
// bounded by ProviderTimeout — and the result is selected in that
// preference order once every provider has finished. Artist art is
// display-only (never embedded into files). It returns ErrNotFound only
// when no provider has usable art; transient upstream failures surface as
// errors so callers retry later instead of caching a miss.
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
	providers := []providerRun{
		{"Deezer", func(ctx context.Context) (*Result, error) { return f.fetchDeezerArtist(ctx, artistName) }},
		{"iTunes", func(ctx context.Context) (*Result, error) { return f.fetchiTunesArtist(ctx, artistName) }},
		{"Wikimedia", func(ctx context.Context) (*Result, error) { return f.fetchWikimedia(ctx, artistName) }},
	}
	outcomes := f.runProviders(ctx, providers)
	return f.selectProviderOutcome("artist", artistMBID, artistName, "", providers, outcomes, started)
}

// normalizeResult downscales and recompresses provider bytes into the
// cached form (max 1200px JPEG). A corrupt or absurd image from a
// provider is that provider's failure, so it wraps as an internal error
// and the fetch chain falls through to the next provider instead of
// caching garbage that would then be embedded into the user's files.
func (f *Fetcher) normalizeResult(ctx context.Context, source, sourceURL string, body []byte) (*Result, error) {
	norm, mime, err := Normalize(ctx, body)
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
//
// Unless allowAnyHost is set, the URL host must be an authorized provider
// host (see allowedArtworkHost): provider URLs arrive in API payloads, so
// they are untrusted input to this request. FetchURL passes allowAnyHost
// for operator-supplied URLs; the dial-time IP filter on the client still
// applies there. allowPrivateHosts (derived from loopback/private base
// URLs) skips the host check for local mirrors and tests.
func (f *Fetcher) download(
	ctx context.Context,
	rawURL string,
	allowAnyHost bool,
) ([]byte, string, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Host == "" ||
		(parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil, "", apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("artwork: bad download url %q", rawURL),
		)
	}
	if !allowAnyHost && !f.allowPrivateHosts &&
		!f.allowedArtworkHost(parsed.Hostname()) {
		return nil, "", apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("artwork: download host %q not allowed", parsed.Hostname()),
		)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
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
	f.debugf("artwork: downloaded %d bytes %s", len(body), rawURL)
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
	body, _, err := f.download(ctx, raw, true)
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
	norm, mime, err := Normalize(ctx, body)
	if err != nil {
		return nil, apperrors.Wrap(
			apperrors.ErrInvalidInput,
			fmt.Errorf("artwork: cover URL image is not a usable JPEG, PNG, or WebP image"),
		)
	}
	return &Result{Bytes: norm, MIME: mime, Source: SourceUpload, SourceURL: raw}, nil
}

func (f *Fetcher) warnf(format string, args ...any) {
	f.log.Warnf(format, args...)
}

func (f *Fetcher) debugf(format string, args ...any) {
	f.log.Debugf(format, args...)
}

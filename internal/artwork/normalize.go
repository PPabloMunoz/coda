package artwork

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/jpeg"
	_ "image/png"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const (
	// MaxCoverDimension is the longest side of a cached cover image.
	// Larger images are downscaled to this size; smaller ones keep
	// their dimensions. 1200px is plenty for the web UI and embedded
	// front covers while keeping caches and audio files small.
	MaxCoverDimension = 1200
	// CoverJPEGQuality is the JPEG quality used when normalizing cached
	// cover art. 85 is visually transparent for photos at display size.
	CoverJPEGQuality = 85

	// maxDecodePixels bounds the decoded pixel count before a full
	// decode, so a crafted small file with huge dimensions cannot blow
	// up memory. 12MP is well above the 1200px cache target (a 1200px
	// image is ~1.4MP) while keeping one RGBA canvas (~48MB at 12MP)
	// survivable on small hosts. Providers are asked for 1200px
	// thumbnails first, so normal covers never approach this cap.
	maxDecodePixels = 12_000_000
	// maxDecodeSide bounds a single image side for the same reason.
	maxDecodeSide = 8_000
)

// decodeSem serializes full image decodes process-wide. The RGBA canvas
// alone is 4 bytes per pixel (plus the decoded source image), so two
// concurrent large decodes can exceed a gigabyte; one at a time keeps
// the peak bounded. Only the full-decode path takes the slot —
// DecodeConfig and already-small JPEGs never wait on it.
var decodeSem = make(chan struct{}, 1)

// Normalize decodes data (JPEG, PNG, or WebP), downscales the longest
// side to MaxCoverDimension, flattens transparency onto white, and
// re-encodes as JPEG. It returns the normalized bytes and their MIME
// type (always image/jpeg). Images that are already small JPEGs are
// returned unchanged so provider art is never recompressed twice —
// SaveCover calls this as a safety net after the fetcher already
// normalized, and uploads funnel through the same path.
//
// A corrupt, unsupported, or absurdly large image is a plain error:
// callers classify it (provider failure vs invalid upload input).
// Waiting for the decode slot honors ctx so a canceled caller does not
// stack behind the in-flight decode.
func Normalize(ctx context.Context, data []byte) ([]byte, string, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, "", fmt.Errorf("artwork: empty image")
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, "", fmt.Errorf("artwork: decode image config: %w", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 ||
		cfg.Width > maxDecodeSide || cfg.Height > maxDecodeSide ||
		int64(cfg.Width)*int64(cfg.Height) > maxDecodePixels {
		return nil, "", fmt.Errorf("artwork: image dimensions %dx%d out of range",
			cfg.Width, cfg.Height)
	}
	// Already a small JPEG: keep the original bytes so a second pass
	// (fetcher normalized, SaveCover nets again) never recompresses.
	if format == "jpeg" && cfg.Width <= MaxCoverDimension && cfg.Height <= MaxCoverDimension {
		return data, "image/jpeg", nil
	}

	// One full decode at a time process-wide: the canvas below is 4
	// bytes/pixel, so concurrent large decodes stack into hundreds of
	// megabytes. The slot is held across decode, canvas, scale, and
	// encode so the peak stays to a single image.
	select {
	case decodeSem <- struct{}{}:
		defer func() { <-decodeSem }()
	case <-ctx.Done():
		return nil, "", fmt.Errorf("artwork: wait for decode slot: %w", ctx.Err())
	}
	if err := ctx.Err(); err != nil {
		return nil, "", fmt.Errorf("artwork: wait for decode slot: %w", err)
	}

	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, "", fmt.Errorf("artwork: decode image: %w", err)
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w != cfg.Width || h != cfg.Height {
		return nil, "", fmt.Errorf("artwork: image config mismatch")
	}

	white := image.NewUniform(image.White)
	if long := max(w, h); long > MaxCoverDimension {
		// Downscale path: draw the source scaled straight onto a
		// target-size white canvas. This never allocates the full-size
		// intermediate that a flatten-then-scale would (4 bytes/pixel
		// at the source size), so a 12MP original peaks at the ~1.4MP
		// target plus the decoded source instead of both. Compositing
		// Over white flattens transparency in the same step: JPEG has
		// no alpha, and scaling a transparent source would otherwise
		// smear undefined RGB from fully transparent pixels.
		nw := max(w*MaxCoverDimension/long, 1)
		nh := max(h*MaxCoverDimension/long, 1)
		dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
		draw.Draw(dst, dst.Bounds(), white, image.Point{}, draw.Src)
		draw.CatmullRom.Scale(dst, dst.Bounds(), src, b, draw.Over, nil)
		var out bytes.Buffer
		if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: CoverJPEGQuality}); err != nil {
			return nil, "", fmt.Errorf("artwork: encode cover: %w", err)
		}
		return out.Bytes(), "image/jpeg", nil
	}

	// Small-image path (no downscale): flatten onto an opaque white canvas
	// first, then encode. These images are at most 1200px on a side, so the
	// single full-size canvas stays small.
	flat := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(flat, flat.Bounds(), white, image.Point{}, draw.Src)
	draw.Draw(flat, flat.Bounds(), src, b.Min, draw.Over)

	var out bytes.Buffer
	if err := jpeg.Encode(&out, flat, &jpeg.Options{Quality: CoverJPEGQuality}); err != nil {
		return nil, "", fmt.Errorf("artwork: encode cover: %w", err)
	}
	return out.Bytes(), "image/jpeg", nil
}

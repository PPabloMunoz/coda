package tags

import (
	"context"
	"fmt"
)

// WriteCover embeds img as the file's front cover (index 0). Standard
// picture frame only, so it stays Navidrome-compatible like LinkKeys.
// The write lands on a temp copy that replaces path atomically.
func WriteCover(ctx context.Context, path string, img []byte) error {
	return mutate(ctx, path, func(ctx context.Context, tmp string) error {
		if err := writeImagePooled(ctx, tmp, img); err != nil {
			return fmt.Errorf("tags: write cover %q: %w", path, err)
		}
		return nil
	})
}

// ClearCover removes the embedded front cover (index 0). The write lands
// on a temp copy that replaces path atomically.
func ClearCover(ctx context.Context, path string) error {
	return mutate(ctx, path, func(ctx context.Context, tmp string) error {
		if err := writeImagePooled(ctx, tmp, nil); err != nil {
			return fmt.Errorf("tags: clear cover %q: %w", path, err)
		}
		return nil
	})
}

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	apperrors "github.com/ppablomunoz/coda/internal/errors"
)

// ListReleaseGroups returns a filtered page of release groups plus the total count.
func (st *Store) ListReleaseGroups(
	ctx context.Context,
	opts ReleaseGroupListOptions,
) ([]ReleaseGroupParams, int, error) {
	conditions := []string{}
	args := []any{}

	if opts.ArtistID != "" {
		filter := `EXISTS (
			SELECT 1 FROM artist_credit_items aci_filter
			WHERE aci_filter.artist_credit_id = rg.artist_credit_id
			  AND aci_filter.artist_id = ?`
		if opts.Primary != nil {
			if *opts.Primary {
				filter += `
			  AND aci_filter.position = 0`
			} else {
				filter += `
			  AND aci_filter.position > 0`
			}
		}
		filter += `)`
		conditions = append(conditions, filter)
		args = append(args, opts.ArtistID)
	}
	if query := strings.TrimSpace(opts.Query); query != "" {
		pattern := likePattern(query)
		conditions = append(conditions, `(unaccent(rg.title) LIKE unaccent(?) ESCAPE '\' OR EXISTS (
			SELECT 1 FROM artist_credit_items aci_query
			JOIN artists a_query ON a_query.id = aci_query.artist_id
			WHERE aci_query.artist_credit_id = rg.artist_credit_id
			  AND (unaccent(a_query.name) LIKE unaccent(?) ESCAPE '\' OR unaccent(aci_query.credited_name) LIKE unaccent(?) ESCAPE '\')))`)
		args = append(args, pattern, pattern, pattern)
	}
	if opts.Type != "" {
		conditions = append(conditions, "rg.type = ?")
		args = append(args, opts.Type)
	}
	if opts.HasRelease != nil {
		if *opts.HasRelease {
			conditions = append(conditions, `EXISTS (
				SELECT 1 FROM releases r_filter
				WHERE r_filter.release_group_id = rg.id)`)
		} else {
			conditions = append(conditions, `NOT EXISTS (
				SELECT 1 FROM releases r_filter
				WHERE r_filter.release_group_id = rg.id)`)
		}
	}

	where := ""
	if len(conditions) > 0 {
		where = " WHERE " + strings.Join(conditions, " AND ")
	}

	var total int
	if err := st.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM release_groups rg"+where,
		args...,
	).Scan(&total); err != nil {
		return nil, 0, apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("count release groups: %w", err),
		)
	}

	dir := orderDirection(opts.Order)
	artistOrder := `unaccent(COALESCE(a0.sort_name, a0.name, aci0.credited_name))`
	typeOrder := `CASE rg.type WHEN 'album' THEN 0 WHEN 'ep' THEN 1 WHEN 'single' THEN 2 ELSE 3 END`
	titleOrder := `unaccent(rg.title)`

	order := ""
	switch opts.Sort {
	case "title":
		order = titleOrder + " " + dir
	case "type":
		order = typeOrder + " " + dir + ", " + titleOrder + " ASC"
	case "created":
		// Recently added first by default (?sort=created&order=desc).
		// rowid follows the direction so groups inserted in the same
		// second stay deterministic both ways.
		order = "rg.created_at " + dir + ", rg.rowid " + dir
	default:
		order = artistOrder + " " + dir + " NULLS LAST, " + typeOrder + " ASC, " + titleOrder + " ASC"
	}

	queryArgs := append(append([]any{}, args...), opts.Limit, opts.Offset)
	rows, err := st.db.QueryContext(ctx, `
		SELECT rg.id, rg.title, rg.type, rg.active, rg.created_at, rg.artist_credit_id
		FROM release_groups rg
		LEFT JOIN artist_credit_items aci0
		  ON aci0.artist_credit_id = rg.artist_credit_id AND aci0.position = 0
		LEFT JOIN artists a0 ON a0.id = aci0.artist_id`+where+`
		ORDER BY `+order+`
		LIMIT ? OFFSET ?`,
		queryArgs...,
	)
	if err != nil {
		return nil, 0, apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("query release groups: %w", err),
		)
	}
	defer func() { _ = rows.Close() }()

	groups := []ReleaseGroupParams{}
	creditIDs := []int64{}
	seen := map[int64]struct{}{}
	for rows.Next() {
		var g ReleaseGroupParams
		var creditID sql.NullInt64
		if err := rows.Scan(&g.ID, &g.Title, &g.Type, &g.Active, &g.CreatedAt, &creditID); err != nil {
			return nil, 0, apperrors.Wrap(
				apperrors.ErrInternal,
				fmt.Errorf("scan release_group: %w", err),
			)
		}
		if creditID.Valid {
			creditIDs = append(creditIDs, creditID.Int64)
			seen[creditID.Int64] = struct{}{}
		} else {
			creditIDs = append(creditIDs, -1)
		}
		groups = append(groups, g)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("reading rows: %w", err),
		)
	}

	if len(seen) > 0 {
		byCredit, err := st.getCreditEntries(ctx, seen)
		if err != nil {
			return nil, 0, err
		}

		for i, id := range creditIDs {
			if id >= 0 {
				groups[i].Credit = byCredit[id]
			}
		}
	}

	if opts.IncludeRelease {
		if err := st.attachReleaseSummaries(ctx, groups); err != nil {
			return nil, 0, err
		}
	}

	return groups, total, nil
}

// attachReleaseSummaries adds the single saved release and its counts to a
// page of release groups in one query, so callers do not need one release
// request per group.
func (st *Store) attachReleaseSummaries(
	ctx context.Context,
	groups []ReleaseGroupParams,
) error {
	if len(groups) == 0 {
		return nil
	}

	ph := placeholders(len(groups))
	args := make([]any, len(groups))
	for i := range groups {
		args[i] = groups[i].ID
	}

	rows, err := st.db.QueryContext(ctx, `
		SELECT r.release_group_id, r.id, r.title, r.date, r.status,
			(SELECT COUNT(*) FROM tracks t WHERE t.release_id = r.id),
			(SELECT COUNT(DISTINCT lf.track_id) FROM local_files lf
			 JOIN tracks t ON t.id = lf.track_id
			 WHERE t.release_id = r.id
			   AND lf.root_id IN (SELECT id FROM roots WHERE active = 1))
		FROM releases r
		WHERE r.release_group_id IN (`+ph+`)`,
		args...,
	)
	if err != nil {
		return apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("query release summaries: %w", err),
		)
	}
	defer func() { _ = rows.Close() }()

	byGroup := make(map[string]*ReleaseSummary, len(groups))
	for rows.Next() {
		var groupID string
		var summary ReleaseSummary
		var date, status sql.NullString

		if err := rows.Scan(
			&groupID,
			&summary.ID,
			&summary.Title,
			&date,
			&status,
			&summary.TrackCount,
			&summary.LinkedFileCount,
		); err != nil {
			return apperrors.Wrap(
				apperrors.ErrInternal,
				fmt.Errorf("scan release summary: %w", err),
			)
		}

		summary.Date = nullString(date)
		summary.Status = nullString(status)

		byGroup[groupID] = &summary
	}
	if err := rows.Err(); err != nil {
		return apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("reading release summaries: %w", err),
		)
	}

	for i := range groups {
		if summary, ok := byGroup[groups[i].ID]; ok {
			groups[i].Release = summary
		}
	}

	return nil
}

// GetReleaseGroup returns a release group by MBID with its artist credits, or ErrNotFound.
func (st *Store) GetReleaseGroup(ctx context.Context, id string) (*ReleaseGroupParams, error) {
	var g ReleaseGroupParams
	var creditID sql.NullInt64
	if err := st.db.QueryRowContext(ctx, `
		SELECT DISTINCT rg.id, rg.title, rg.type, rg.active, rg.created_at, rg.artist_credit_id
		FROM release_groups rg
		LEFT JOIN artist_credit_items aci ON aci.artist_credit_id = rg.artist_credit_id
		WHERE rg.id = ?`, id).Scan(
		&g.ID, &g.Title, &g.Type, &g.Active, &g.CreatedAt, &creditID,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, apperrors.ErrNotFound
		}
		return nil, apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("query release groups: %w", err),
		)
	}

	if creditID.Valid {
		credits, err := st.getCreditEntry(ctx, creditID.Int64)
		if err != nil {
			return nil, err
		}
		g.Credit = credits
	}

	return &g, nil
}

// DeleteReleaseGroup deletes a release group (releases/tracks cascade, files unlink)
// and sweeps orphan credits, returning ErrNotFound when missing.
// When permanent is true the group MBID is tombstoned in ignored so later
// discography imports skip it until the row is removed.
func (st *Store) DeleteReleaseGroup(ctx context.Context, id string, permanent bool) error {
	tx, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		return apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("start tx: %w", err),
		)
	}
	defer func() { _ = tx.Rollback() }()

	var exists bool
	var title string
	if err := tx.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM release_groups WHERE id = ?), COALESCE((SELECT title FROM release_groups WHERE id = ?), '')`, id, id,
	).Scan(&exists, &title); err != nil {
		return apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("check release group: %w", err),
		)
	}
	if !exists {
		return apperrors.ErrNotFound
	}

	if _, err := tx.ExecContext(ctx,
		"DELETE FROM release_urls WHERE release_id IN (SELECT id FROM releases WHERE release_group_id = ?)", id,
	); err != nil {
		return apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("delete release urls: %w", err),
		)
	}

	if _, err := tx.ExecContext(ctx,
		"DELETE FROM release_groups WHERE id = ?", id,
	); err != nil {
		return apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("delete release groups: %w", err),
		)
	}

	if permanent {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO ignored (id, name, type, deleted_at)
			VALUES (?, ?, 'release_group', strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
			ON CONFLICT(id) DO UPDATE SET name=excluded.name, type='release_group', deleted_at=excluded.deleted_at`,
			id, title,
		); err != nil {
			return apperrors.Wrap(
				apperrors.ErrInternal,
				fmt.Errorf("ignore release group: %w", err),
			)
		}
	}

	_, err = tx.ExecContext(ctx, `
		DELETE FROM artist_credits
		WHERE NOT EXISTS (
			SELECT 1 FROM release_groups
			WHERE release_groups.artist_credit_id = artist_credits.id
		)
		AND NOT EXISTS (
			SELECT 1 FROM releases
			WHERE releases.artist_credit_id = artist_credits.id
		)
		AND NOT EXISTS (
			SELECT 1 FROM tracks
			WHERE tracks.artist_credit_id = artist_credits.id
		)`,
	)
	if err != nil {
		return apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("cleanup orphan credits: %w", err),
		)
	}

	if err := tx.Commit(); err != nil {
		return apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("commit delete release group: %w", err),
		)
	}

	return nil
}

// SetReleaseGroupActive toggles a release group without deleting rows.
// Deactivated groups stay in the library but are excluded from linked/total
// track stats; the artist page renders them under a Skipped bucket.
func (st *Store) SetReleaseGroupActive(ctx context.Context, id string, active bool) error {
	value := 0
	if active {
		value = 1
	}
	res, err := st.db.ExecContext(ctx,
		`UPDATE release_groups SET active = ? WHERE id = ?`, value, id,
	)
	if err != nil {
		return apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("update release group active: %w", err),
		)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("rows affected release group active: %w", err),
		)
	}
	if n == 0 {
		return apperrors.ErrNotFound
	}
	return nil
}

// IsIgnored reports whether id has a permanent-deletion tombstone.
func (st *Store) IsIgnored(ctx context.Context, id string) (bool, error) {
	var ignored bool
	if err := st.db.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM ignored WHERE id = ?)`, id,
	).Scan(&ignored); err != nil {
		return false, apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("check ignored: %w", err),
		)
	}
	return ignored, nil
}

// AnyArtistInLibrary reports whether any of ids is an active library member.
func (st *Store) AnyArtistInLibrary(ctx context.Context, ids []string) (bool, error) {
	clean := make([]string, 0, len(ids))
	for _, id := range ids {
		if strings.TrimSpace(id) != "" {
			clean = append(clean, id)
		}
	}
	if len(clean) == 0 {
		return false, nil
	}
	args := make([]any, len(clean))
	for i, id := range clean {
		args[i] = id
	}
	var exists bool
	if err := st.db.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM artists WHERE id IN (`+placeholders(len(clean))+`) AND active = 1 AND in_library = 1)`,
		args...,
	).Scan(&exists); err != nil {
		return false, apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("check artist library: %w", err),
		)
	}
	return exists, nil
}

// SaveReleaseGroup saves a single release group fetched by MBID. A
// permanent-deletion tombstone blocks the insert with ErrForbidden. The
// group is upserted via saveFullReleaseTx, so an existing switched release is
// never overwritten; callers return early when the group already exists.
func (st *Store) SaveReleaseGroup(ctx context.Context, p FullReleaseParams) error {
	tx, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		return apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("start tx: %w", err),
		)
	}
	defer func() { _ = tx.Rollback() }()

	var ignored bool
	if err := tx.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM ignored WHERE id = ? AND type = 'release_group')`, p.Group.ID,
	).Scan(&ignored); err != nil {
		return apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("check ignored group: %w", err),
		)
	}
	if ignored {
		return apperrors.ErrForbidden
	}

	if err := st.saveFullReleaseTx(ctx, tx, p); err != nil {
		return err
	}

	if err := suppressIgnoredCollaboratorsTx(ctx, tx); err != nil {
		return err
	}

	if err := tx.Commit(); err != nil {
		return apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("commit save release group: %w", err),
		)
	}

	return nil
}

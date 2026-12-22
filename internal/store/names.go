package store

import (
	"context"
	"fmt"
	"strings"

	"github.com/yexca/recordtree/internal/domain"
)

// actorFavorite is 1 for an actor a that is a favorite, and otherwise 0.
const actorFavorite = `EXISTS (SELECT 1 FROM actor_favorites af WHERE af.actor_id = a.id)`

// undownloadedRecords counts the distinct records rg of a group with a link left to download.
const undownloadedRecords = `COUNT(DISTINCT CASE WHEN ` + hasUndownloadedLink + ` THEN rg.id END)`

func scanActor(a *domain.ActorSummary) []any {
	return []any{&a.ID, &a.Name, &a.RecordCount, &a.UndownloadedCount, &a.IsFavorite}
}

func scanSource(s *domain.SourceSummary) []any {
	return []any{&s.ID, &s.Name, &s.RecordCount, &s.UndownloadedCount}
}

func invalidActorID() error {
	return &domain.ValidationError{Message: "Actor id must be at least 1."}
}

// SearchActors returns the actors with records whose name contains name, by name.
func (r Reader) SearchActors(ctx context.Context, name string, limit int64) ([]domain.ActorSummary, error) {
	limit, err := NormalizeLimit(limit)
	if err != nil {
		return nil, err
	}
	return selectAll(ctx, r, scanActor, `
		SELECT a.id, a.name, COUNT(DISTINCT rg.id), `+undownloadedRecords+`, `+actorFavorite+`
		FROM actors a
		JOIN record_group_actors rga ON rga.actor_id = a.id
		JOIN record_groups rg ON rg.id = rga.record_group_id
		WHERE rg.is_deleted = 0 AND a.name_normalized LIKE ?
		GROUP BY a.id, a.name
		ORDER BY a.name COLLATE NOCASE, a.id
		LIMIT ?
	`, containing(name), limit)
}

// ActorQuery selects and orders actors for ListActors.
type ActorQuery struct {
	Name string // Part of the actor name.
	// Sort is one of name_asc, name_desc, records_desc, records_asc, id_desc, and id_asc.
	Sort           string
	FavoritesOnly  bool
	FavoritesFirst bool // Favorites come before the rest, each part in the chosen order.
}

// ListActors returns one page of actors, including those without records. Undownloaded counts are
// zero, because they are slow for a whole page: CountActorUndownloaded returns them.
func (r Reader) ListActors(ctx context.Context, query ActorQuery, page, pageSize int64) (domain.ActorPage, error) {
	limit, offset, err := NormalizePage(page, pageSize)
	if err != nil {
		return domain.ActorPage{}, err
	}
	order, err := orderSQL(actorSorts, query.Sort)
	if err != nil {
		return domain.ActorPage{}, err
	}
	pattern := containing(query.Name)
	type totals struct{ all, favorites int64 }
	total, err := selectOne(ctx, r, func(t *totals) []any { return []any{&t.all, &t.favorites} }, `
		SELECT COUNT(*), COALESCE(SUM(`+actorFavorite+`), 0) FROM actors a WHERE a.name_normalized LIKE ?
	`, pattern)
	if err != nil {
		return domain.ActorPage{}, err
	}
	condition, count := "", total.all
	if query.FavoritesOnly {
		condition, count = `AND `+actorFavorite, total.favorites
	} else if query.FavoritesFirst {
		order = `is_favorite DESC, ` + order
	}
	actors, err := selectAll(ctx, r, scanActor, `
		SELECT a.id, a.name, COUNT(rg.id) AS record_count, 0, `+actorFavorite+` AS is_favorite
		FROM actors a
		LEFT JOIN record_group_actors rga ON rga.actor_id = a.id
		LEFT JOIN record_groups rg ON rg.id = rga.record_group_id AND rg.is_deleted = 0
		WHERE a.name_normalized LIKE ? `+condition+`
		GROUP BY a.id, a.name
		ORDER BY `+order+`
		LIMIT ? OFFSET ?
	`, pattern, limit, offset)
	if err != nil {
		return domain.ActorPage{}, err
	}
	return domain.ActorPage{Page: domain.NewPage(actors, page, limit, count), FavoriteTotal: total.favorites}, nil
}

// CountActorUndownloaded returns the number of records with links left to download for each
// positive id, including ids without an actor.
func (r Reader) CountActorUndownloaded(ctx context.Context, actorIDs []int64) (map[int64]int64, error) {
	return r.countUndownloaded(ctx, actorIDs, `record_group_actors`, `actor_id`)
}

// CountPlatformUndownloaded is CountActorUndownloaded for sources.
func (r Reader) CountPlatformUndownloaded(ctx context.Context, sourceIDs []int64) (map[int64]int64, error) {
	return r.countUndownloaded(ctx, sourceIDs, `record_group_sources`, `source_id`)
}

func (r Reader) countUndownloaded(ctx context.Context, ids []int64, table, column string) (map[int64]int64, error) {
	arguments, err := normalizeIDs(ids)
	if err != nil {
		return nil, err
	}
	counts := make(map[int64]int64, len(arguments))
	if len(arguments) == 0 {
		return counts, nil
	}
	for _, id := range arguments {
		counts[id.(int64)] = 0
	}
	type entry struct{ id, count int64 }
	entries, err := selectAll(ctx, r, func(e *entry) []any { return []any{&e.id, &e.count} }, `
		SELECT mapping.`+column+`, COUNT(DISTINCT rg.id)
		FROM `+table+` mapping
		JOIN record_groups rg ON rg.id = mapping.record_group_id
		WHERE mapping.`+column+` IN (?`+strings.Repeat(", ?", len(arguments)-1)+`)
			AND rg.is_deleted = 0
			AND `+hasUndownloadedLink+`
		GROUP BY mapping.`+column, arguments...)
	for _, entry := range entries {
		counts[entry.id] = entry.count
	}
	return counts, err
}

// GetActor returns an actor, also one whose records were all removed, or a NotFoundError.
func (r Reader) GetActor(ctx context.Context, actorID int64) (*domain.ActorSummary, error) {
	if actorID < 1 {
		return nil, invalidActorID()
	}
	actor, err := selectOne(ctx, r, scanActor, `
		SELECT a.id, a.name, COUNT(DISTINCT rg.id), `+undownloadedRecords+`, `+actorFavorite+`
		FROM actors a
		LEFT JOIN record_group_actors rga ON rga.actor_id = a.id
		LEFT JOIN record_groups rg ON rg.id = rga.record_group_id AND rg.is_deleted = 0
		WHERE a.id = ?
		GROUP BY a.id, a.name
	`, actorID)
	if err == nil && actor == nil {
		err = &domain.NotFoundError{Message: fmt.Sprintf("Actor not found: %d", actorID)}
	}
	return actor, err
}

// RequireActor returns a NotFoundError when the actor does not exist.
func (r Reader) RequireActor(ctx context.Context, actorID int64) error {
	if actorID < 1 {
		return invalidActorID()
	}
	count, err := r.selectCount(ctx, `SELECT COUNT(*) FROM actors WHERE id = ?`, actorID)
	if err == nil && count == 0 {
		err = &domain.NotFoundError{Message: fmt.Sprintf("Actor not found: %d", actorID)}
	}
	return err
}

// ListActorRecords returns the newest records of an existing actor.
func (r Reader) ListActorRecords(ctx context.Context, actorID, limit int64) ([]domain.RecordSummary, error) {
	if err := r.RequireActor(ctx, actorID); err != nil {
		return nil, err
	}
	var where conditions
	where.add(`rg.is_deleted = 0`)
	where.add(hasActorID, actorID)
	return r.newestRecords(ctx, where, limit)
}

// SearchPlatforms returns the sources with records whose name contains name, by name.
func (r Reader) SearchPlatforms(ctx context.Context, name string, limit int64) ([]domain.SourceSummary, error) {
	limit, err := NormalizeLimit(limit)
	if err != nil {
		return nil, err
	}
	return selectAll(ctx, r, scanSource, selectSourcesWithRecords+`
			AND s.name_normalized LIKE ?
		GROUP BY s.id, s.name
		ORDER BY s.name COLLATE NOCASE, s.id
		LIMIT ?
	`, containing(name), limit)
}

const selectSourcesWithRecords = `
		SELECT s.id, s.name, COUNT(DISTINCT rg.id), ` + undownloadedRecords + `
		FROM sources s
		JOIN record_group_sources rgs ON rgs.source_id = s.id
		JOIN record_groups rg ON rg.id = rgs.record_group_id
		WHERE rg.is_deleted = 0
`

// ListPlatforms returns one page of the sources whose name contains name, by name. Undownloaded
// counts are zero, because they are slow for a whole page: CountPlatformUndownloaded returns them.
func (r Reader) ListPlatforms(ctx context.Context, name string, page, pageSize int64) (domain.SourcePage, error) {
	limit, offset, err := NormalizePage(page, pageSize)
	if err != nil {
		return domain.SourcePage{}, err
	}
	pattern := containing(name)
	total, err := r.selectCount(ctx, `SELECT COUNT(*) FROM sources WHERE name_normalized LIKE ?`, pattern)
	if err != nil {
		return domain.SourcePage{}, err
	}
	sources, err := selectAll(ctx, r, scanSource, `
		SELECT s.id, s.name, COUNT(rg.id), 0
		FROM sources s
		LEFT JOIN record_group_sources rgs ON rgs.source_id = s.id
		LEFT JOIN record_groups rg ON rg.id = rgs.record_group_id AND rg.is_deleted = 0
		WHERE s.name_normalized LIKE ?
		GROUP BY s.id, s.name
		ORDER BY s.name COLLATE NOCASE, s.id
		LIMIT ? OFFSET ?
	`, pattern, limit, offset)
	if err != nil {
		return domain.SourcePage{}, err
	}
	return domain.NewPage(sources, page, limit, total), nil
}

// GetPlatform returns a source that has records, or a NotFoundError.
func (r Reader) GetPlatform(ctx context.Context, sourceID int64) (*domain.SourceSummary, error) {
	if sourceID < 1 {
		return nil, invalidPlatformID()
	}
	source, err := selectOne(ctx, r, scanSource, selectSourcesWithRecords+`AND s.id = ? GROUP BY s.id, s.name`, sourceID)
	if err == nil && source == nil {
		err = platformNotFound(sourceID)
	}
	return source, err
}

// ListPlatformRecords returns the newest records of an existing source.
func (r Reader) ListPlatformRecords(ctx context.Context, sourceID, limit int64) ([]domain.RecordSummary, error) {
	if sourceID < 1 {
		return nil, invalidPlatformID()
	}
	count, err := r.selectCount(ctx, `SELECT COUNT(*) FROM sources WHERE id = ?`, sourceID)
	if err != nil {
		return nil, err
	}
	if count == 0 {
		return nil, platformNotFound(sourceID)
	}
	var where conditions
	where.add(`rg.is_deleted = 0`)
	where.add(hasSourceID, sourceID)
	return r.newestRecords(ctx, where, limit)
}

func invalidPlatformID() error {
	return &domain.ValidationError{Message: "Platform id must be at least 1."}
}

func platformNotFound(sourceID int64) error {
	return &domain.NotFoundError{Message: fmt.Sprintf("Platform not found: %d", sourceID)}
}

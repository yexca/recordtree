package store

import (
	"context"
	"database/sql"

	"github.com/yexca/recordtree/internal/domain"
)

// GroupMetadata holds the columns of a record group that an import writes from its workbook row.
// Values compare with ==, which tells whether a row changed.
type GroupMetadata struct {
	SourceKey          string
	ActorRaw           string
	DeliveryDate       sql.Null[string]
	Title              string
	EntryDate          sql.Null[string]
	Note               sql.Null[string]
	UploadTitle        string
	DuplicateSearchRaw sql.Null[string]
	SourceName         string
	SizeRaw            sql.Null[string]
	SizeBytes          sql.Null[int64]
}

// NewGroupMetadata returns the values that InsertGroup and UpdateGroup store for a record.
func NewGroupMetadata(record *domain.ImportRecord, sourceKey string) GroupMetadata {
	return GroupMetadata{
		SourceKey:          sourceKey,
		ActorRaw:           record.ActorRaw,
		DeliveryDate:       nullable(record.DeliveryDate),
		Title:              record.Title,
		EntryDate:          nullable(record.EntryDate),
		Note:               nullable(record.Note),
		UploadTitle:        record.UploadTitle,
		DuplicateSearchRaw: nullable(record.DuplicateSearchRaw),
		SourceName:         record.SourceName,
		SizeRaw:            nullable(record.SizeRaw),
		SizeBytes:          nullable(record.SizeBytes),
	}
}

// groupMetadataColumns lists the columns in the order of columns and values.
const groupMetadataColumns = `source_key, actor_raw, delivery_date, title, entry_date, note, upload_title,
	duplicate_search_raw, source_name, size_raw, size_bytes`

func (m *GroupMetadata) columns() []any {
	return []any{
		&m.SourceKey, &m.ActorRaw, &m.DeliveryDate, &m.Title, &m.EntryDate, &m.Note, &m.UploadTitle,
		&m.DuplicateSearchRaw, &m.SourceName, &m.SizeRaw, &m.SizeBytes,
	}
}

func (m *GroupMetadata) values() []any {
	return []any{
		m.SourceKey, m.ActorRaw, m.DeliveryDate, m.Title, m.EntryDate, m.Note, m.UploadTitle,
		m.DuplicateSearchRaw, m.SourceName, m.SizeRaw, m.SizeBytes,
	}
}

// StoredGroup is a record group as an import compares it with a workbook row.
type StoredGroup struct {
	ID        int64
	IsDeleted bool
	GroupMetadata
}

// LinkMetadata holds the columns of a link that an import writes from its workbook row, except
// the URL that identifies it. Values compare with ==, which tells whether a link changed.
type LinkMetadata struct {
	LinkOrder     int64
	FileName      sql.Null[string]
	FileType      sql.Null[string]
	SizeBytes     int64
	FormattedSize sql.Null[string]
}

// NewLinkMetadata returns the values that InsertLink and UpdateLink store for a link.
func NewLinkMetadata(item *domain.LinkItem) LinkMetadata {
	return LinkMetadata{
		LinkOrder:     item.LinkOrder,
		FileName:      nullable(item.FileName),
		FileType:      nullable(item.FileType),
		SizeBytes:     item.SizeBytes,
		FormattedSize: nullable(item.FormattedSize),
	}
}

// StoredLink is a link as an import compares it with a workbook row.
type StoredLink struct {
	ID            int64
	RecordGroupID int64
	MegaURL       string
	IsDeleted     bool
	LinkMetadata
}

func nullable[T any](value *T) sql.Null[T] {
	if value == nil {
		return sql.Null[T]{}
	}
	return sql.Null[T]{V: *value, Valid: true}
}

// ListGroups returns every record group, including deleted ones, by id.
func (r Reader) ListGroups(ctx context.Context) ([]StoredGroup, error) {
	return selectAll(ctx, r, func(g *StoredGroup) []any {
		return append([]any{&g.ID, &g.IsDeleted}, g.columns()...)
	}, `SELECT id, is_deleted, `+groupMetadataColumns+` FROM record_groups ORDER BY id`)
}

// ListActiveGroupIDs returns the ids of the record groups that are not deleted, by id.
func (r Reader) ListActiveGroupIDs(ctx context.Context) ([]int64, error) {
	return selectAll(ctx, r, column[int64], `SELECT id FROM record_groups WHERE is_deleted = 0 ORDER BY id`)
}

// InsertGroup adds a record group and returns its id. The actor and source mappings and the links
// are separate calls. now is the time of the import, as every time argument of this file.
func (tx *Tx) InsertGroup(ctx context.Context, record *domain.ImportRecord, sourceKey, now string) (int64, error) {
	metadata := NewGroupMetadata(record, sourceKey)
	return tx.insert(ctx, `
		INSERT INTO record_groups (`+groupMetadataColumns+`, source_row_number, first_imported_at, last_seen_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, append(metadata.values(), record.SourceRowNumber, now, now, now)...)
}

// UpdateGroup overwrites a record group with a record and restores it when it was deleted.
func (tx *Tx) UpdateGroup(ctx context.Context, groupID int64, record *domain.ImportRecord, sourceKey, now string) error {
	metadata := NewGroupMetadata(record, sourceKey)
	_, err := tx.exec(ctx, `
		UPDATE record_groups
		SET (`+groupMetadataColumns+`) = (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?),
			source_row_number = ?,
			last_seen_at = ?,
			updated_at = ?,
			is_deleted = 0,
			deleted_at = NULL
		WHERE id = ?
	`, append(metadata.values(), record.SourceRowNumber, now, now, groupID)...)
	return err
}

// TouchGroup records that the workbook still lists an unchanged record group.
func (tx *Tx) TouchGroup(ctx context.Context, groupID int64, sourceRowNumber *int64, now string) error {
	_, err := tx.exec(ctx, `UPDATE record_groups SET source_row_number = ?, last_seen_at = ? WHERE id = ?`, sourceRowNumber, now, groupID)
	return err
}

// MarkGroupsDeleted hides record groups and keeps their rows and download history.
func (tx *Tx) MarkGroupsDeleted(ctx context.Context, groupIDs []int64, now string) error {
	return tx.execEach(ctx, `UPDATE record_groups SET is_deleted = 1, deleted_at = ? WHERE id = ?`, groupIDs,
		func(id int64) []any { return []any{now, id} })
}

// ListLinks returns every link, including deleted ones, by id.
func (r Reader) ListLinks(ctx context.Context) ([]StoredLink, error) {
	return selectAll(ctx, r, func(l *StoredLink) []any {
		return []any{
			&l.ID, &l.RecordGroupID, &l.MegaURL, &l.IsDeleted,
			&l.LinkOrder, &l.FileName, &l.FileType, &l.SizeBytes, &l.FormattedSize,
		}
	}, `
		SELECT id, record_group_id, mega_url, is_deleted, link_order, file_name, file_type, size_bytes, formatted_size
		FROM download_links
		ORDER BY id
	`)
}

// ListActiveLinkIDs returns the ids of the links that are not deleted, by id.
func (r Reader) ListActiveLinkIDs(ctx context.Context) ([]int64, error) {
	return selectAll(ctx, r, column[int64], `SELECT id FROM download_links WHERE is_deleted = 0 ORDER BY id`)
}

// InsertLink adds a link with a new URL and returns its id.
func (tx *Tx) InsertLink(ctx context.Context, groupID int64, item *domain.LinkItem, now string) (int64, error) {
	return tx.insert(ctx, `
		INSERT INTO download_links (
			record_group_id, link_order, mega_url, file_name, file_type, size_bytes, formatted_size, first_seen_at, last_seen_at
		)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, groupID, item.LinkOrder, item.MegaURL, item.FileName, item.FileType, item.SizeBytes, item.FormattedSize, now, now)
}

// UpdateLink overwrites everything but the URL of a link, moves it to a record group, and restores
// it when it was deleted.
func (tx *Tx) UpdateLink(ctx context.Context, linkID, groupID int64, item *domain.LinkItem, now string) error {
	_, err := tx.exec(ctx, `
		UPDATE download_links
		SET record_group_id = ?,
			link_order = ?,
			file_name = ?,
			file_type = ?,
			size_bytes = ?,
			formatted_size = ?,
			last_seen_at = ?,
			is_deleted = 0,
			deleted_at = NULL
		WHERE id = ?
	`, groupID, item.LinkOrder, item.FileName, item.FileType, item.SizeBytes, item.FormattedSize, now, linkID)
	return err
}

// TouchLinks records that the workbook still lists unchanged links.
func (tx *Tx) TouchLinks(ctx context.Context, linkIDs []int64, now string) error {
	return tx.execEach(ctx, `UPDATE download_links SET last_seen_at = ? WHERE id = ?`, linkIDs,
		func(id int64) []any { return []any{now, id} })
}

// MarkLinksDeleted hides links and keeps their rows and download history.
func (tx *Tx) MarkLinksDeleted(ctx context.Context, linkIDs []int64, now string) error {
	return tx.execEach(ctx, `UPDATE download_links SET is_deleted = 1, deleted_at = ? WHERE id = ?`, linkIDs,
		func(id int64) []any { return []any{now, id} })
}

// ReplaceActorMapping makes name the actor of a record group and adds the actor when it is new. A
// blank name leaves the group without an actor.
func (tx *Tx) ReplaceActorMapping(ctx context.Context, groupID int64, name string) error {
	return tx.replaceMapping(ctx, groupID, name, `DELETE FROM record_group_actors WHERE record_group_id = ?`, `
		INSERT INTO actors (name, name_normalized)
		VALUES (?, ?)
		ON CONFLICT(name) DO UPDATE SET name_normalized = excluded.name_normalized
		RETURNING id
	`, `INSERT INTO record_group_actors (record_group_id, actor_id) VALUES (?, ?)`)
}

// ReplaceSourceMapping makes name the source of a record group and adds the source when it is new.
// A blank name leaves the group without a source.
func (tx *Tx) ReplaceSourceMapping(ctx context.Context, groupID int64, name string) error {
	return tx.replaceMapping(ctx, groupID, name, `DELETE FROM record_group_sources WHERE record_group_id = ?`, `
		INSERT INTO sources (name, name_normalized)
		VALUES (?, ?)
		ON CONFLICT(name) DO UPDATE SET name_normalized = excluded.name_normalized
		RETURNING id
	`, `INSERT INTO record_group_sources (record_group_id, source_id) VALUES (?, ?)`)
}

func (tx *Tx) replaceMapping(ctx context.Context, groupID int64, name, clear, upsert, connect string) error {
	if _, err := tx.exec(ctx, clear, groupID); err != nil {
		return err
	}
	name = domain.Strip(name)
	if name == "" {
		return nil
	}
	id, err := selectOne(ctx, tx.Reader, column[int64], upsert, name, domain.NormalizeSearchText(name))
	if err != nil {
		return err
	}
	_, err = tx.exec(ctx, connect, groupID, *id)
	return err
}

// RemoveActorMappings leaves record groups without an actor.
func (tx *Tx) RemoveActorMappings(ctx context.Context, groupIDs []int64) error {
	return tx.execEach(ctx, `DELETE FROM record_group_actors WHERE record_group_id = ?`, groupIDs,
		func(id int64) []any { return []any{id} })
}

// RemoveSourceMappings leaves record groups without a source.
func (tx *Tx) RemoveSourceMappings(ctx context.Context, groupIDs []int64) error {
	return tx.execEach(ctx, `DELETE FROM record_group_sources WHERE record_group_id = ?`, groupIDs,
		func(id int64) []any { return []any{id} })
}

// PruneUnusedActors deletes actors without records, except favorites, so those stay reachable.
func (tx *Tx) PruneUnusedActors(ctx context.Context) error {
	_, err := tx.exec(ctx, `
		DELETE FROM actors
		WHERE NOT EXISTS (SELECT 1 FROM record_group_actors rga WHERE rga.actor_id = actors.id)
			AND NOT EXISTS (SELECT 1 FROM actor_favorites af WHERE af.actor_id = actors.id)
	`)
	return err
}

// PruneUnusedSources deletes sources without records.
func (tx *Tx) PruneUnusedSources(ctx context.Context) error {
	_, err := tx.exec(ctx, `
		DELETE FROM sources
		WHERE NOT EXISTS (SELECT 1 FROM record_group_sources rgs WHERE rgs.source_id = sources.id)
	`)
	return err
}

// SetActorFavorite marks an existing actor as a favorite or removes the mark. Call RequireActor
// first for an id that comes from a user.
func (tx *Tx) SetActorFavorite(ctx context.Context, actorID int64, favorite bool) error {
	query := `DELETE FROM actor_favorites WHERE actor_id = ?`
	if favorite {
		query = `INSERT OR IGNORE INTO actor_favorites (actor_id, created_at) VALUES (?, ` + sqlNow + `)`
	}
	_, err := tx.exec(ctx, query, actorID)
	return err
}

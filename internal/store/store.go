// Package store persists imported modlists in a pure-Go SQLite database.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"scrolljack/internal/wabbajack"

	_ "modernc.org/sqlite"
)

var ErrNotFound = errors.New("not found")

type Store struct {
	db *sql.DB
}

func Open(path string) (*Store, error) {
	q := url.Values{}
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "synchronous(NORMAL)")
	q.Add("_pragma", "busy_timeout(10000)")
	db, err := sql.Open("sqlite", "file:"+path+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("opening database: %w", err)
	}
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate() error {
	var v int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		return err
	}
	if v > schemaVersion {
		return fmt.Errorf("database was created by a newer Scrolljack (schema %d)", v)
	}
	if _, err := s.db.Exec(schema); err != nil {
		return fmt.Errorf("creating schema: %w", err)
	}
	for _, c := range addedColumns {
		var n int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`, c.table, c.column).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			if _, err := s.db.Exec(fmt.Sprintf(`ALTER TABLE %s ADD COLUMN %s %s`, c.table, c.column, c.def)); err != nil {
				return fmt.Errorf("upgrading schema: %w", err)
			}
		}
	}
	_, err := s.db.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, schemaVersion))
	return err
}

// Import stores a parsed modlist in a single transaction.
func (s *Store) Import(ctx context.Context, id, sourceName string, ml *wabbajack.Modlist, idx *wabbajack.Index) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var downloadSize, installSize int64
	for _, a := range idx.Archives {
		downloadSize += a.Size
	}
	for _, m := range idx.Mods {
		for _, f := range m.Files {
			installSize += f.Size
		}
	}

	_, err = tx.ExecContext(ctx, `INSERT INTO modlists
		(id, name, author, description, website, readme, image, game_type, version, wabbajack_version, is_nsfw, source_name, download_size, install_size, archive_count, has_source_paths)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1)`,
		id, nonEmpty(ml.Name, sourceName), ml.Author, ml.Description, ml.Website, ml.Readme, ml.Image, ml.GameType,
		ml.Version, ml.WabbajackVersion, ml.IsNSFW, sourceName, downloadSize, installSize, len(idx.Archives))
	if err != nil {
		return fmt.Errorf("saving modlist: %w", err)
	}

	insArchive, err := tx.PrepareContext(ctx, `INSERT INTO archives
		(modlist_id, hash, name, size, kind, title, author, version, description, url, prompt, nexus_game, nexus_mod_id, nexus_file_id, game_file)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`)
	if err != nil {
		return err
	}
	archiveIDs := make(map[string]int64, len(idx.Archives))
	for _, a := range idx.Archives {
		res, err := insArchive.ExecContext(ctx, id, a.Hash, a.Name, a.Size, a.Kind, a.Title, a.Author, a.Version,
			a.Description, a.URL, a.Prompt, a.NexusGame, a.NexusModID, a.NexusFileID, a.GameFile)
		if err != nil {
			return fmt.Errorf("saving archive %s: %w", a.Name, err)
		}
		if n, _ := res.RowsAffected(); n == 1 {
			archiveIDs[a.Hash], _ = res.LastInsertId()
		}
	}

	insMod, err := tx.PrepareContext(ctx, `INSERT INTO mods (modlist_id, name, kind, file_count, total_size) VALUES (?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	insFile, err := tx.PrepareContext(ctx, `INSERT INTO mod_files
		(mod_id, path, type, hash, size, data_id, patch_id, from_hash, archive_hash, archive_path, bsa_files)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	insModArchive, err := tx.PrepareContext(ctx, `INSERT OR IGNORE INTO mod_archives (mod_id, archive_id, position) VALUES (?, ?, ?)`)
	if err != nil {
		return err
	}
	modIDs := make(map[string]int64, len(idx.Mods))
	for _, m := range idx.Mods {
		var size int64
		for _, f := range m.Files {
			size += f.Size
		}
		res, err := insMod.ExecContext(ctx, id, m.Name, m.Kind, len(m.Files), size)
		if err != nil {
			return fmt.Errorf("saving mod %s: %w", m.Name, err)
		}
		modID, _ := res.LastInsertId()
		if m.Kind == wabbajack.KindMod {
			modIDs[strings.ToLower(m.Name)] = modID
		}
		for _, f := range m.Files {
			if _, err := insFile.ExecContext(ctx, modID, f.Path, f.Type, f.Hash, f.Size, f.DataID, f.PatchID,
				f.FromHash, f.ArchiveHash, f.ArchivePath, f.BSAFiles); err != nil {
				return fmt.Errorf("saving files of %s: %w", m.Name, err)
			}
		}
		for i, h := range m.ArchiveHashes {
			if aid, ok := archiveIDs[h]; ok {
				if _, err := insModArchive.ExecContext(ctx, modID, aid, i); err != nil {
					return err
				}
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}

	insProfile, err := tx.PrepareContext(ctx, `INSERT INTO profiles (modlist_id, name) VALUES (?, ?)`)
	if err != nil {
		return err
	}
	insProfileFile, err := tx.PrepareContext(ctx, `INSERT INTO profile_files (profile_id, name, data_id, size) VALUES (?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	insEntry, err := tx.PrepareContext(ctx, `INSERT INTO profile_entries
		(profile_id, position, name, mod_id, separator, enabled, unmanaged, mod_order) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	for _, p := range idx.Profiles {
		res, err := insProfile.ExecContext(ctx, id, p.Name)
		if err != nil {
			return fmt.Errorf("saving profile %s: %w", p.Name, err)
		}
		pid, _ := res.LastInsertId()
		for _, f := range p.Files {
			if _, err := insProfileFile.ExecContext(ctx, pid, f.Name, f.DataID, f.Size); err != nil {
				return err
			}
		}
		for i, e := range p.Entries {
			var modID sql.NullInt64
			if !e.Separator {
				if mid, ok := modIDs[strings.ToLower(e.Name)]; ok {
					modID = sql.NullInt64{Int64: mid, Valid: true}
				}
			}
			if _, err := insEntry.ExecContext(ctx, pid, i, e.Name, modID, e.Separator, e.Enabled, e.Unmanaged, e.ModOrder); err != nil {
				return err
			}
		}
	}

	return tx.Commit()
}

func (s *Store) DeleteModlist(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM modlists WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ModlistIDs returns all stored modlist ids.
func (s *Store) ModlistIDs(ctx context.Context) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM modlists`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids[id] = true
	}
	return ids, rows.Err()
}

func nonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

// HasSourcePaths reports whether mod files of a modlist record the path of
// their source inside the archive (lists imported before v2 don't).
func (s *Store) HasSourcePaths(ctx context.Context, modlistID string) (bool, error) {
	var v bool
	err := s.db.QueryRowContext(ctx, `SELECT has_source_paths FROM modlists WHERE id = ?`, modlistID).Scan(&v)
	return v, notFound(err)
}

// BackfillSourcePaths fills in archive_path for a modlist imported before
// source paths were recorded.
func (s *Store) BackfillSourcePaths(ctx context.Context, modlistID string, idx *wabbajack.Index) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	modIDs := map[string]int64{}
	rows, err := tx.QueryContext(ctx, `SELECT id, kind, name FROM mods WHERE modlist_id = ?`, modlistID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id int64
		var kind, name string
		if err := rows.Scan(&id, &kind, &name); err != nil {
			rows.Close()
			return err
		}
		modIDs[kind+"\x00"+strings.ToLower(name)] = id
	}
	rows.Close()

	update, err := tx.PrepareContext(ctx, `UPDATE mod_files SET archive_path = ? WHERE id = ?`)
	if err != nil {
		return err
	}
	for _, m := range idx.Mods {
		modID, ok := modIDs[m.Kind+"\x00"+strings.ToLower(m.Name)]
		if !ok {
			continue
		}
		fileIDs := map[string]int64{}
		rows, err := tx.QueryContext(ctx, `SELECT id, path FROM mod_files WHERE mod_id = ?`, modID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id int64
			var p string
			if err := rows.Scan(&id, &p); err != nil {
				rows.Close()
				return err
			}
			fileIDs[p] = id
		}
		rows.Close()
		for _, f := range m.Files {
			if id, ok := fileIDs[f.Path]; ok && f.ArchivePath != "" {
				if _, err := update.ExecContext(ctx, f.ArchivePath, id); err != nil {
					return err
				}
			}
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE modlists SET has_source_paths = 1 WHERE id = ?`, modlistID); err != nil {
		return err
	}
	return tx.Commit()
}

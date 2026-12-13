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

// Source is the .wabbajack file a linked modlist is read from in place, and
// the size and modification time it had when it was indexed. Uploaded
// modlists have a zero Source: their file is a copy in the data folder.
type Source struct {
	Path    string
	Size    int64
	ModTime int64 // Unix nanoseconds
}

// Import stores a parsed modlist in a single transaction.
func (s *Store) Import(ctx context.Context, id, sourceName string, src Source, ml *wabbajack.Modlist, idx *wabbajack.Index) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	downloadSize, installSize := sizes(idx)
	_, err = tx.ExecContext(ctx, `INSERT INTO modlists
		(id, name, author, description, website, readme, image, game_type, version, wabbajack_version, is_nsfw, source_name,
		 download_size, install_size, archive_count, index_version, source_path, source_size, source_mtime)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, nonEmpty(ml.Name, sourceName), ml.Author, ml.Description, ml.Website, ml.Readme, ml.Image, ml.GameType,
		ml.Version, ml.WabbajackVersion, ml.IsNSFW, sourceName, downloadSize, installSize, len(idx.Archives), IndexVersion,
		src.Path, src.Size, src.ModTime)
	if err != nil {
		return fmt.Errorf("saving modlist: %w", err)
	}
	if err := insertContents(ctx, tx, id, idx); err != nil {
		return err
	}
	return tx.Commit()
}

// Replace swaps a linked modlist for a new version of its file, keeping its
// id. Mod and file ids change.
func (s *Store) Replace(ctx context.Context, id, sourceName string, src Source, ml *wabbajack.Modlist, idx *wabbajack.Index) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := deleteContents(ctx, tx, id); err != nil {
		return err
	}
	downloadSize, installSize := sizes(idx)
	res, err := tx.ExecContext(ctx, `UPDATE modlists SET name = ?, author = ?, description = ?, website = ?, readme = ?,
		image = ?, game_type = ?, version = ?, wabbajack_version = ?, is_nsfw = ?, source_name = ?, download_size = ?,
		install_size = ?, archive_count = ?, index_version = ?, source_path = ?, source_size = ?, source_mtime = ?
		WHERE id = ?`,
		nonEmpty(ml.Name, sourceName), ml.Author, ml.Description, ml.Website, ml.Readme, ml.Image, ml.GameType,
		ml.Version, ml.WabbajackVersion, ml.IsNSFW, sourceName, downloadSize, installSize, len(idx.Archives), IndexVersion,
		src.Path, src.Size, src.ModTime, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if err := insertContents(ctx, tx, id, idx); err != nil {
		return err
	}
	return tx.Commit()
}

func deleteContents(ctx context.Context, tx *sql.Tx, id string) error {
	for _, table := range []string{"profiles", "mods", "archives"} {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE modlist_id = ?`, id); err != nil {
			return err
		}
	}
	return nil
}

// Reindex replaces everything derived from a modlist's .wabbajack file
// (profiles, mods, files, archives) after the import logic improved. Mod
// and file ids change.
func (s *Store) Reindex(ctx context.Context, id string, idx *wabbajack.Index) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := deleteContents(ctx, tx, id); err != nil {
		return err
	}
	downloadSize, installSize := sizes(idx)
	if _, err := tx.ExecContext(ctx, `UPDATE modlists SET download_size = ?, install_size = ?, archive_count = ?, index_version = ?
		WHERE id = ?`, downloadSize, installSize, len(idx.Archives), IndexVersion, id); err != nil {
		return err
	}
	if err := insertContents(ctx, tx, id, idx); err != nil {
		return err
	}
	return tx.Commit()
}

// IndexVersion returns the version of the import logic that indexed a modlist.
func (s *Store) IndexVersion(ctx context.Context, id string) (int, error) {
	var v int
	err := s.db.QueryRowContext(ctx, `SELECT index_version FROM modlists WHERE id = ?`, id).Scan(&v)
	return v, notFound(err)
}

func sizes(idx *wabbajack.Index) (download, install int64) {
	for _, a := range idx.Archives {
		download += a.Size
	}
	for _, m := range idx.Mods {
		for _, f := range m.Files {
			install += f.Size
		}
	}
	return download, install
}

func insertContents(ctx context.Context, tx *sql.Tx, id string, idx *wabbajack.Index) error {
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
		(mod_id, path, type, hash, size, data_id, patch_id, from_hash, archive_hash, archive_path, detail, bsa_files)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	insModArchive, err := tx.PrepareContext(ctx, `INSERT OR IGNORE INTO mod_archives (mod_id, archive_id, position, files, bytes, patched, home) VALUES (?, ?, ?, ?, ?, ?, ?)`)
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
				f.FromHash, f.ArchiveHash, f.ArchivePath, f.Detail, f.BSAFiles); err != nil {
				return fmt.Errorf("saving files of %s: %w", m.Name, err)
			}
		}
		for i, u := range m.Archives {
			if aid, ok := archiveIDs[u.Hash]; ok {
				if _, err := insModArchive.ExecContext(ctx, modID, aid, i, u.Files, u.Bytes, u.Patched, u.Home); err != nil {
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
	return nil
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

// Source returns where a modlist's .wabbajack file is linked from; a zero
// Source means it is an uploaded copy.
func (s *Store) Source(ctx context.Context, id string) (Source, error) {
	var src Source
	err := s.db.QueryRowContext(ctx, `SELECT source_path, source_size, source_mtime FROM modlists WHERE id = ?`, id).
		Scan(&src.Path, &src.Size, &src.ModTime)
	return src, notFound(err)
}

// Linked is a modlist read in place from its Source.
type Linked struct {
	ID string
	Source
}

// LinkedModlists returns all linked modlists by source path.
func (s *Store) LinkedModlists(ctx context.Context) (map[string]Linked, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, source_path, source_size, source_mtime FROM modlists WHERE source_path != ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Linked{}
	for rows.Next() {
		var l Linked
		if err := rows.Scan(&l.ID, &l.Path, &l.Size, &l.ModTime); err != nil {
			return nil, err
		}
		out[l.Path] = l
	}
	return out, rows.Err()
}

// Folders returns the linked folders in the order they were added.
func (s *Store) Folders(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT path FROM folders ORDER BY rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) AddFolder(ctx context.Context, path string) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO folders (path) VALUES (?)`, path)
	return err
}

func (s *Store) RemoveFolder(ctx context.Context, path string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM folders WHERE path = ?`, path)
	return err
}

func nonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

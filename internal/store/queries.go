package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

type Modlist struct {
	ID               string
	Name             string
	Author           string
	Description      string
	Website          string
	Readme           string
	Image            string
	GameType         string
	Version          string
	WabbajackVersion string
	IsNSFW           bool
	SourceName       string
	DownloadSize     int64
	InstallSize      int64
	ArchiveCount     int
	CreatedAt        string
	SourcePath       string // the linked .wabbajack file; empty for an uploaded copy
}

const modlistCols = `id, name, author, description, website, readme, image, game_type, version, wabbajack_version,
	is_nsfw, source_name, download_size, install_size, archive_count, created_at, source_path`

func scanModlist(sc interface{ Scan(...any) error }) (Modlist, error) {
	var m Modlist
	err := sc.Scan(&m.ID, &m.Name, &m.Author, &m.Description, &m.Website, &m.Readme, &m.Image, &m.GameType,
		&m.Version, &m.WabbajackVersion, &m.IsNSFW, &m.SourceName, &m.DownloadSize, &m.InstallSize,
		&m.ArchiveCount, &m.CreatedAt, &m.SourcePath)
	return m, err
}

func (s *Store) Modlists(ctx context.Context) ([]Modlist, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+modlistCols+` FROM modlists ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Modlist
	for rows.Next() {
		m, err := scanModlist(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) Modlist(ctx context.Context, id string) (Modlist, error) {
	m, err := scanModlist(s.db.QueryRowContext(ctx, `SELECT `+modlistCols+` FROM modlists WHERE id = ?`, id))
	return m, notFound(err)
}

type Profile struct {
	ID        int64
	ModlistID string
	Name      string
}

func (s *Store) Profiles(ctx context.Context, modlistID string) ([]Profile, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, modlist_id, name FROM profiles WHERE modlist_id = ? ORDER BY name COLLATE NOCASE`, modlistID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Profile
	for rows.Next() {
		var p Profile
		if err := rows.Scan(&p.ID, &p.ModlistID, &p.Name); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

type ProfileFile struct {
	ID        int64
	ProfileID int64
	ModlistID string
	Name      string
	DataID    string
	Size      int64
}

func (s *Store) ProfileFiles(ctx context.Context, profileID int64) ([]ProfileFile, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT f.id, f.profile_id, p.modlist_id, f.name, f.data_id, f.size
		FROM profile_files f JOIN profiles p ON p.id = f.profile_id
		WHERE f.profile_id = ? ORDER BY f.name COLLATE NOCASE`, profileID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ProfileFile
	for rows.Next() {
		var f ProfileFile
		if err := rows.Scan(&f.ID, &f.ProfileID, &f.ModlistID, &f.Name, &f.DataID, &f.Size); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Store) ProfileFile(ctx context.Context, id int64) (ProfileFile, error) {
	var f ProfileFile
	err := s.db.QueryRowContext(ctx, `SELECT f.id, f.profile_id, p.modlist_id, f.name, f.data_id, f.size
		FROM profile_files f JOIN profiles p ON p.id = f.profile_id WHERE f.id = ?`, id).
		Scan(&f.ID, &f.ProfileID, &f.ModlistID, &f.Name, &f.DataID, &f.Size)
	return f, notFound(err)
}

// Entry is one line of a profile's mod list, joined with its mod (if any).
type Entry struct {
	Position     int
	Name         string
	ModID        int64 // 0 when the mod has no files in the modlist
	Separator    bool
	Enabled      bool
	Unmanaged    bool
	ModOrder     int
	FileCount    int
	TotalSize    int64
	ArchiveCount int // archives downloaded for this mod
	SharedCount  int // other mods' archives it borrows identical files from
}

// Group is a separator with the mods below it.
type Group struct {
	Name    string
	Mods    []Entry
	Enabled int
}

func (s *Store) ProfileGroups(ctx context.Context, profileID int64) ([]Group, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT e.position, e.name, IFNULL(e.mod_id, 0), e.separator, e.enabled, e.unmanaged, e.mod_order,
			IFNULL(m.file_count, 0), IFNULL(m.total_size, 0),
			(SELECT COUNT(*) FROM mod_archives a WHERE a.mod_id = e.mod_id AND a.home),
			(SELECT COUNT(*) FROM mod_archives a WHERE a.mod_id = e.mod_id AND NOT a.home)
		FROM profile_entries e LEFT JOIN mods m ON m.id = e.mod_id
		WHERE e.profile_id = ? ORDER BY e.position`, profileID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var groups []Group
	for rows.Next() {
		var e Entry
		if err := rows.Scan(&e.Position, &e.Name, &e.ModID, &e.Separator, &e.Enabled, &e.Unmanaged, &e.ModOrder,
			&e.FileCount, &e.TotalSize, &e.ArchiveCount, &e.SharedCount); err != nil {
			return nil, err
		}
		if e.Separator {
			groups = append(groups, Group{Name: e.Name})
			continue
		}
		if len(groups) == 0 {
			groups = append(groups, Group{Name: "Ungrouped"})
		}
		g := &groups[len(groups)-1]
		g.Mods = append(g.Mods, e)
		if e.Enabled {
			g.Enabled++
		}
	}
	return groups, rows.Err()
}

type Mod struct {
	ID           int64
	ModlistID    string
	Name         string
	Kind         string
	FileCount    int
	TotalSize    int64
	ArchiveCount int
	SharedCount  int
}

const modCols = `id, modlist_id, name, kind, file_count, total_size,
	(SELECT COUNT(*) FROM mod_archives a WHERE a.mod_id = mods.id AND a.home),
	(SELECT COUNT(*) FROM mod_archives a WHERE a.mod_id = mods.id AND NOT a.home)`

func (s *Store) Mod(ctx context.Context, id int64) (Mod, error) {
	var m Mod
	err := s.db.QueryRowContext(ctx, `SELECT `+modCols+` FROM mods WHERE id = ?`, id).
		Scan(&m.ID, &m.ModlistID, &m.Name, &m.Kind, &m.FileCount, &m.TotalSize, &m.ArchiveCount, &m.SharedCount)
	return m, notFound(err)
}

// RootFolders lists the folders installed outside of mods\ (Stock Game, tools, ...).
func (s *Store) RootFolders(ctx context.Context, modlistID string) ([]Mod, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+modCols+`
		FROM mods WHERE modlist_id = ? AND kind = 'root' ORDER BY name COLLATE NOCASE`, modlistID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Mod
	for rows.Next() {
		var m Mod
		if err := rows.Scan(&m.ID, &m.ModlistID, &m.Name, &m.Kind, &m.FileCount, &m.TotalSize, &m.ArchiveCount, &m.SharedCount); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

type ModFile struct {
	ID          int64
	ModID       int64
	ModlistID   string
	Path        string
	Type        string
	Hash        string
	Size        int64
	DataID      string
	PatchID     string
	FromHash    string
	ArchiveHash string
	ArchivePath string
	ArchiveName string
	Detail      string
	BSAFiles    int
}

const modFileCols = `f.id, f.mod_id, m.modlist_id, f.path, f.type, f.hash, f.size, f.data_id, f.patch_id, f.from_hash,
	f.archive_hash, f.archive_path, IFNULL(a.name, ''), f.detail, f.bsa_files`

const modFileFrom = ` FROM mod_files f JOIN mods m ON m.id = f.mod_id
	LEFT JOIN archives a ON a.modlist_id = m.modlist_id AND a.hash = f.archive_hash AND f.archive_hash != ''`

func scanModFile(sc interface{ Scan(...any) error }) (ModFile, error) {
	var f ModFile
	err := sc.Scan(&f.ID, &f.ModID, &f.ModlistID, &f.Path, &f.Type, &f.Hash, &f.Size, &f.DataID, &f.PatchID,
		&f.FromHash, &f.ArchiveHash, &f.ArchivePath, &f.ArchiveName, &f.Detail, &f.BSAFiles)
	return f, err
}

func (s *Store) ModFiles(ctx context.Context, modID int64) ([]ModFile, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+modFileCols+modFileFrom+` WHERE f.mod_id = ? ORDER BY f.path COLLATE NOCASE`, modID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ModFile
	for rows.Next() {
		f, err := scanModFile(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Store) ModFile(ctx context.Context, id int64) (ModFile, error) {
	f, err := scanModFile(s.db.QueryRowContext(ctx, `SELECT `+modFileCols+modFileFrom+` WHERE f.id = ?`, id))
	return f, notFound(err)
}

type Archive struct {
	ID          int64
	Hash        string
	Name        string
	Size        int64
	Kind        string
	Title       string
	Author      string
	Version     string
	Description string
	URL         string
	Prompt      string
	NexusGame   string
	NexusModID  int64
	NexusFileID int64
	GameFile    string

	// Set by ModArchives: how the mod uses the archive.
	Home      bool   // downloaded for this mod
	HomeMod   string // the mod it's downloaded for, when not this one
	Files     int    // files of the mod from this archive (incl. inside BSAs)
	Bytes     int64
	Patched   int
	OtherUses []ArchiveUse // other mods that use the archive
}

// ArchiveUse is how one mod uses an archive.
type ArchiveUse struct {
	Mod     string
	Files   int
	Patched int
}

const archiveCols = `a.id, a.hash, a.name, a.size, a.kind, a.title, a.author, a.version,
	a.description, a.url, a.prompt, a.nexus_game, a.nexus_mod_id, a.nexus_file_id, a.game_file`

func scanArchive(sc interface{ Scan(...any) error }, extra ...any) (Archive, error) {
	var a Archive
	dest := append([]any{&a.ID, &a.Hash, &a.Name, &a.Size, &a.Kind, &a.Title, &a.Author, &a.Version,
		&a.Description, &a.URL, &a.Prompt, &a.NexusGame, &a.NexusModID, &a.NexusFileID, &a.GameFile}, extra...)
	err := sc.Scan(dest...)
	return a, err
}

func (s *Store) ModArchives(ctx context.Context, modID int64) ([]Archive, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+archiveCols+`, ma.home, ma.files, ma.bytes, ma.patched,
			IFNULL((SELECT m.name FROM mod_archives h JOIN mods m ON m.id = h.mod_id
				WHERE h.archive_id = a.id AND h.home LIMIT 1), '')
		FROM mod_archives ma JOIN archives a ON a.id = ma.archive_id
		WHERE ma.mod_id = ? ORDER BY NOT ma.home, ma.bytes DESC, ma.position`, modID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Archive
	for rows.Next() {
		var home bool
		var files, patched int
		var bytes int64
		var homeMod string
		a, err := scanArchive(rows, &home, &files, &bytes, &patched, &homeMod)
		if err != nil {
			return nil, err
		}
		a.Home, a.Files, a.Bytes, a.Patched, a.HomeMod = home, files, bytes, patched, homeMod
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()

	others, err := s.db.QueryContext(ctx, `SELECT ma.archive_id, m.name, ma.files, ma.patched
		FROM mod_archives ma JOIN mods m ON m.id = ma.mod_id
		WHERE ma.mod_id != ? AND ma.archive_id IN (SELECT archive_id FROM mod_archives WHERE mod_id = ?)
		ORDER BY ma.bytes DESC`, modID, modID)
	if err != nil {
		return nil, err
	}
	defer others.Close()
	byID := map[int64]*Archive{}
	for i := range out {
		byID[out[i].ID] = &out[i]
	}
	for others.Next() {
		var id int64
		var u ArchiveUse
		if err := others.Scan(&id, &u.Mod, &u.Files, &u.Patched); err != nil {
			return nil, err
		}
		if a := byID[id]; a != nil {
			a.OtherUses = append(a.OtherUses, u)
		}
	}
	return out, others.Err()
}

// ProfileArchives returns the archives downloaded for each mod in a profile,
// by mod id.
func (s *Store) ProfileArchives(ctx context.Context, profileID int64) (map[int64][]Archive, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+archiveCols+`, ma.mod_id
		FROM profile_entries e
		JOIN mod_archives ma ON ma.mod_id = e.mod_id
		JOIN archives a ON a.id = ma.archive_id
		WHERE e.profile_id = ? AND ma.home ORDER BY e.position, ma.position`, profileID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]Archive{}
	for rows.Next() {
		var modID int64
		a, err := scanArchive(rows, &modID)
		if err != nil {
			return nil, err
		}
		out[modID] = append(out[modID], a)
	}
	return out, rows.Err()
}

// FileExists reports whether any mod in the modlist installs a file at the
// given Data-relative path (case-insensitive, '\' or '/' separated).
func (s *Store) FileExists(ctx context.Context, modlistID, path string) (bool, error) {
	path = strings.ReplaceAll(path, "/", `\`)
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM mod_files f JOIN mods m ON m.id = f.mod_id
		WHERE m.modlist_id = ? AND m.kind = 'mod' AND f.path = ? COLLATE NOCASE LIMIT 1`, modlistID, path).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func notFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// FilesElsewhere finds files at the given paths (case-insensitive, '\'
// separated, relative to a mod folder) in the modlist's other mods.
// The result maps the lower-case path to (mod name, hash) pairs.
func (s *Store) FilesElsewhere(ctx context.Context, modlistID string, excludeModID int64, paths []string) (map[string][][2]string, error) {
	out := map[string][][2]string{}
	const chunk = 500
	for start := 0; start < len(paths); start += chunk {
		part := paths[start:min(start+chunk, len(paths))]
		args := []any{modlistID, excludeModID}
		marks := make([]string, len(part))
		for i, p := range part {
			marks[i] = "?"
			args = append(args, strings.ToLower(strings.ReplaceAll(p, "/", `\`)))
		}
		rows, err := s.db.QueryContext(ctx, `SELECT lower(f.path), m.name, f.hash FROM mod_files f JOIN mods m ON m.id = f.mod_id
			WHERE m.modlist_id = ? AND m.id != ? AND m.kind = 'mod' AND lower(f.path) IN (`+strings.Join(marks, ",")+`)
			ORDER BY m.name COLLATE NOCASE`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var p, mod, hash string
			if err := rows.Scan(&p, &mod, &hash); err != nil {
				rows.Close()
				return nil, err
			}
			out[p] = append(out[p], [2]string{mod, hash})
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

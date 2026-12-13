package store

const schemaVersion = 4

// IndexVersion is bumped whenever the import derives new data from the
// .wabbajack file; older modlists are re-indexed from their stored file.
const IndexVersion = 12

const schema = `
CREATE TABLE IF NOT EXISTS modlists (
	id                TEXT PRIMARY KEY,
	name              TEXT NOT NULL,
	author            TEXT NOT NULL DEFAULT '',
	description       TEXT NOT NULL DEFAULT '',
	website           TEXT NOT NULL DEFAULT '',
	readme            TEXT NOT NULL DEFAULT '',
	image             TEXT NOT NULL DEFAULT '',
	game_type         TEXT NOT NULL DEFAULT '',
	version           TEXT NOT NULL DEFAULT '',
	wabbajack_version TEXT NOT NULL DEFAULT '',
	is_nsfw           INTEGER NOT NULL DEFAULT 0,
	source_name       TEXT NOT NULL DEFAULT '',
	download_size     INTEGER NOT NULL DEFAULT 0,
	install_size      INTEGER NOT NULL DEFAULT 0,
	archive_count     INTEGER NOT NULL DEFAULT 0,
	index_version     INTEGER NOT NULL DEFAULT 0,
	source_path       TEXT NOT NULL DEFAULT '',
	source_size       INTEGER NOT NULL DEFAULT 0,
	source_mtime      INTEGER NOT NULL DEFAULT 0,
	created_at        TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);

-- Folders whose .wabbajack files are read in place instead of copied.
CREATE TABLE IF NOT EXISTS folders (
	path TEXT PRIMARY KEY
);

CREATE TABLE IF NOT EXISTS profiles (
	id         INTEGER PRIMARY KEY,
	modlist_id TEXT NOT NULL REFERENCES modlists(id) ON DELETE CASCADE,
	name       TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_profiles_modlist ON profiles(modlist_id);

CREATE TABLE IF NOT EXISTS profile_files (
	id         INTEGER PRIMARY KEY,
	profile_id INTEGER NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
	name       TEXT NOT NULL,
	data_id    TEXT NOT NULL,
	size       INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_profile_files_profile ON profile_files(profile_id);

CREATE TABLE IF NOT EXISTS mods (
	id         INTEGER PRIMARY KEY,
	modlist_id TEXT NOT NULL REFERENCES modlists(id) ON DELETE CASCADE,
	name       TEXT NOT NULL,
	kind       TEXT NOT NULL,
	file_count INTEGER NOT NULL,
	total_size INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_mods_modlist ON mods(modlist_id, kind, name COLLATE NOCASE);

CREATE TABLE IF NOT EXISTS profile_entries (
	profile_id INTEGER NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
	position   INTEGER NOT NULL,
	name       TEXT NOT NULL,
	mod_id     INTEGER REFERENCES mods(id) ON DELETE SET NULL,
	separator  INTEGER NOT NULL,
	enabled    INTEGER NOT NULL,
	unmanaged  INTEGER NOT NULL,
	mod_order  INTEGER NOT NULL,
	PRIMARY KEY (profile_id, position)
) WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS archives (
	id            INTEGER PRIMARY KEY,
	modlist_id    TEXT NOT NULL REFERENCES modlists(id) ON DELETE CASCADE,
	hash          TEXT NOT NULL,
	name          TEXT NOT NULL,
	size          INTEGER NOT NULL,
	kind          TEXT NOT NULL,
	title         TEXT NOT NULL,
	author        TEXT NOT NULL,
	version       TEXT NOT NULL,
	description   TEXT NOT NULL,
	url           TEXT NOT NULL,
	prompt        TEXT NOT NULL,
	nexus_game    TEXT NOT NULL,
	nexus_mod_id  INTEGER NOT NULL,
	nexus_file_id INTEGER NOT NULL,
	game_file     TEXT NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_archives_hash ON archives(modlist_id, hash);

CREATE TABLE IF NOT EXISTS mod_archives (
	mod_id     INTEGER NOT NULL REFERENCES mods(id) ON DELETE CASCADE,
	archive_id INTEGER NOT NULL REFERENCES archives(id) ON DELETE CASCADE,
	position   INTEGER NOT NULL,
	files      INTEGER NOT NULL DEFAULT 0,
	bytes      INTEGER NOT NULL DEFAULT 0,
	patched    INTEGER NOT NULL DEFAULT 0,
	home       INTEGER NOT NULL DEFAULT 1,
	PRIMARY KEY (mod_id, archive_id)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS idx_mod_archives_archive ON mod_archives(archive_id);

CREATE TABLE IF NOT EXISTS mod_files (
	id           INTEGER PRIMARY KEY,
	mod_id       INTEGER NOT NULL REFERENCES mods(id) ON DELETE CASCADE,
	path         TEXT NOT NULL,
	type         TEXT NOT NULL,
	hash         TEXT NOT NULL,
	size         INTEGER NOT NULL,
	data_id      TEXT NOT NULL,
	patch_id     TEXT NOT NULL,
	from_hash    TEXT NOT NULL,
	archive_hash TEXT NOT NULL,
	archive_path TEXT NOT NULL DEFAULT '',
	detail       TEXT NOT NULL DEFAULT '',
	bsa_files    INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_mod_files_mod ON mod_files(mod_id);
`

// Columns added after schema version 1. CREATE TABLE IF NOT EXISTS leaves
// existing tables alone, so they are added explicitly when missing.
var addedColumns = []struct{ table, column, def string }{
	{"modlists", "index_version", "INTEGER NOT NULL DEFAULT 0"},
	{"mod_archives", "files", "INTEGER NOT NULL DEFAULT 0"},
	{"mod_archives", "bytes", "INTEGER NOT NULL DEFAULT 0"},
	{"mod_archives", "home", "INTEGER NOT NULL DEFAULT 1"},
	{"mod_archives", "patched", "INTEGER NOT NULL DEFAULT 0"},
	{"mod_files", "detail", "TEXT NOT NULL DEFAULT ''"},
	{"mod_files", "archive_path", "TEXT NOT NULL DEFAULT ''"},
	{"modlists", "source_path", "TEXT NOT NULL DEFAULT ''"},
	{"modlists", "source_size", "INTEGER NOT NULL DEFAULT 0"},
	{"modlists", "source_mtime", "INTEGER NOT NULL DEFAULT 0"},
}

package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"scrolljack/internal/wabbajack"
)

func testIndex() (*wabbajack.Modlist, *wabbajack.Index) {
	ml := &wabbajack.Modlist{Name: "L"}
	idx := &wabbajack.Index{
		Archives: []wabbajack.ArchiveInfo{{Hash: "A", Name: "a.7z", Kind: "Http"}},
		Mods: []wabbajack.Mod{{Name: "Mod", Kind: wabbajack.KindMod, ArchiveHashes: []string{"A"}, Files: []wabbajack.ModFile{
			{Path: `textures\x.dds`, Type: wabbajack.FromArchive, Hash: "h", ArchiveHash: "A", ArchivePath: `Option B\textures\x.dds`},
		}}},
	}
	return ml, idx
}

// A database created by schema version 1 gains the new columns, and lists
// imported back then get their source paths filled in on demand.
func TestUpgradeAndBackfill(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "library.db")

	v1 := strings.NewReplacer(
		"\thas_source_paths  INTEGER NOT NULL DEFAULT 0,\n", "",
		"\tarchive_path TEXT NOT NULL DEFAULT '',\n", "",
	).Replace(schema)
	if v1 == schema {
		t.Fatal("failed to derive the v1 schema")
	}
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(v1 + `PRAGMA user_version = 1;`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO modlists (id, name) VALUES ('old', 'Old');
		INSERT INTO mods (id, modlist_id, name, kind, file_count, total_size) VALUES (1, 'old', 'Mod', 'mod', 1, 1);
		INSERT INTO mod_files (mod_id, path, type, hash, size, data_id, patch_id, from_hash, archive_hash, bsa_files)
			VALUES (1, 'textures\x.dds', 'FromArchive', 'h', 1, '', '', '', 'A', 0);`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	if ok, err := s.HasSourcePaths(ctx, "old"); err != nil || ok {
		t.Fatalf("old list: has paths %v, err %v", ok, err)
	}
	_, idx := testIndex()
	if err := s.BackfillSourcePaths(ctx, "old", idx); err != nil {
		t.Fatal(err)
	}
	files, err := s.ModFiles(ctx, 1)
	if err != nil || len(files) != 1 || files[0].ArchivePath != `Option B\textures\x.dds` {
		t.Fatalf("files %+v, err %v", files, err)
	}
	if ok, _ := s.HasSourcePaths(ctx, "old"); !ok {
		t.Error("backfilled list should be marked")
	}

	ml, idx := testIndex()
	if err := s.Import(ctx, "new", "src", ml, idx); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.HasSourcePaths(ctx, "new"); !ok {
		t.Error("new imports record source paths")
	}
}

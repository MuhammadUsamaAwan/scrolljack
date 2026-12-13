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
		Archives: []wabbajack.ArchiveInfo{{Hash: "A", Name: "a.7z", Kind: "Http"}, {Hash: "B", Name: "b.7z", Kind: "Http"}},
		Mods: []wabbajack.Mod{
			{Name: "Mod", Kind: wabbajack.KindMod, Archives: []wabbajack.ArchiveUse{
				{Hash: "A", Files: 1, Bytes: 1000, Home: true},
				{Hash: "B", Files: 1, Bytes: 49},
			}, Files: []wabbajack.ModFile{
				{Path: `textures\x.dds`, Type: wabbajack.FromArchive, Hash: "h", Size: 1000, ArchiveHash: "A", ArchivePath: `Option B\textures\x.dds`},
				{Path: `Mod.esp`, Type: wabbajack.FromArchive, Hash: "e", Size: 49, ArchiveHash: "B", ArchivePath: `Other.esp`},
			}},
			{Name: "Other", Kind: wabbajack.KindMod, Archives: []wabbajack.ArchiveUse{{Hash: "B", Files: 10, Bytes: 5000, Home: true}}},
		},
	}
	return ml, idx
}

// A database from schema version 2 gains the new columns, and its lists are
// re-indexed in place.
func TestUpgradeAndReindex(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "library.db")

	v2 := strings.NewReplacer(
		"\tindex_version     INTEGER NOT NULL DEFAULT 0,\n", "\thas_source_paths  INTEGER NOT NULL DEFAULT 0,\n",
		"\tfiles      INTEGER NOT NULL DEFAULT 0,\n", "",
		"\tbytes      INTEGER NOT NULL DEFAULT 0,\n", "",
		"\thome       INTEGER NOT NULL DEFAULT 1,\n", "",
	).Replace(schema)
	if strings.Contains(v2, "index_version") || strings.Contains(v2, "home       INTEGER") {
		t.Fatal("failed to derive the v2 schema")
	}
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(v2 + `PRAGMA user_version = 2;
		INSERT INTO modlists (id, name, has_source_paths) VALUES ('old', 'Old', 1);
		INSERT INTO mods (id, modlist_id, name, kind, file_count, total_size) VALUES (1, 'old', 'Mod', 'mod', 1, 1);`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	if v, err := s.IndexVersion(ctx, "old"); err != nil || v >= IndexVersion {
		t.Fatalf("old list: index version %d, err %v", v, err)
	}
	_, idx := testIndex()
	if err := s.Reindex(ctx, "old", idx); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.IndexVersion(ctx, "old"); v != IndexVersion {
		t.Errorf("index version after reindex = %d", v)
	}
	ml, err := s.Modlist(ctx, "old")
	if err != nil || ml.Name != "Old" || ml.ArchiveCount != 2 {
		t.Errorf("modlist row %+v, err %v (kept, sizes refreshed)", ml, err)
	}

	var modID int64
	s.db.QueryRow(`SELECT id FROM mods WHERE modlist_id = 'old' AND name = 'Mod'`).Scan(&modID)
	mod, err := s.Mod(ctx, modID)
	if err != nil || mod.ArchiveCount != 1 || mod.SharedCount != 1 {
		t.Fatalf("mod %+v, err %v", mod, err)
	}
	archives, err := s.ModArchives(ctx, modID)
	if err != nil || len(archives) != 2 {
		t.Fatalf("archives %+v, err %v", archives, err)
	}
	if a := archives[0]; a.Name != "a.7z" || !a.Home || a.Files != 1 || a.Bytes != 1000 {
		t.Errorf("own archive = %+v", a)
	}
	if b := archives[1]; b.Name != "b.7z" || b.Home || b.HomeMod != "Other" || b.Bytes != 49 {
		t.Errorf("borrowed archive = %+v", b)
	}
	files, err := s.ModFiles(ctx, modID)
	if err != nil || len(files) != 2 {
		t.Fatalf("files %+v, err %v", files, err)
	}

	// Re-indexing again replaces rather than duplicates.
	if err := s.Reindex(ctx, "old", idx); err != nil {
		t.Fatal(err)
	}
	var mods int
	s.db.QueryRow(`SELECT COUNT(*) FROM mods WHERE modlist_id = 'old'`).Scan(&mods)
	if mods != 2 {
		t.Errorf("mods after second reindex = %d", mods)
	}

	ml2, idx2 := testIndex()
	if err := s.Import(ctx, "new", "src", Source{}, ml2, idx2); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.IndexVersion(ctx, "new"); v != IndexVersion {
		t.Errorf("new import index version = %d", v)
	}

	// FilesElsewhere finds a path in the list's other mods, case-insensitively.
	found, err := s.FilesElsewhere(ctx, "new", -1, []string{`TEXTURES/X.DDS`, `missing.esp`})
	if err != nil {
		t.Fatal(err)
	}
	if hits := found[`textures\x.dds`]; len(hits) != 1 || hits[0][0] != "Mod" || hits[0][1] != "h" || len(found) != 1 {
		t.Errorf("found = %v", found)
	}
}

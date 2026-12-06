package wabbajack

import (
	"fmt"
	"strings"
	"testing"
)

func ptr[T any](v T) *T { return &v }

func TestBuildIndex(t *testing.T) {
	ml := &Modlist{
		Name: "Test List",
		Archives: []Archive{
			{Hash: "A1", Name: "Main-1-0.7z", Size: 100, State: &ArchiveState{
				Type: "NexusDownloader, Wabbajack.Lib", GameName: ptr("SkyrimSpecialEdition"), ModID: ptr[int64](12), FileID: ptr[int64](34), Name: ptr("Main Mod")}},
			{Hash: "A2", Name: "textures.zip", Size: 50, State: &ArchiveState{
				Type: "HttpDownloader, Wabbajack.Lib", URL: ptr("https://example.com/textures.zip")}},
			{Hash: "A3", Name: "drive.zip", State: &ArchiveState{Type: "GoogleDriveDownloader, Wabbajack.Lib", ID: ptr("xyz")}},
			{Hash: "A4", Name: "meta-only.zip", Meta: "[General]\ngameName=fallout4\nmodID=77\nfileID=88\n"},
		},
		Directives: []Directive{
			{Type: InlineFile, To: `profiles\Default\modlist.txt`, SourceDataID: ptr("ml-default")},
			{Type: InlineFile, To: `profiles\Default\plugins.txt`, SourceDataID: ptr("plugins-default"), Size: 9},
			{Type: InlineFile, To: `profiles\Default\plugins.txt.backup`, SourceDataID: ptr("ignored")},
			{Type: InlineFile, To: `Profiles\Performance\modlist.txt`, SourceDataID: ptr("ml-perf")},
			{Type: FromArchive, To: `mods\Main Mod\Main.esp`, Hash: "h1", Size: 10, ArchiveHashPath: []string{"A1", "Main.esp"}},
			{Type: InlineFile, To: `mods\Main Mod\meta.ini`, SourceDataID: ptr("meta")},
			// Separators and empty mods only have a meta.ini; they aren't mods.
			{Type: InlineFile, To: `mods\Visuals_separator\meta.ini`, SourceDataID: ptr("meta")},
			{Type: PatchedFromArchive, To: `MODS\main mod\Main.ini`, Hash: "h2", Size: 7, FromHash: ptr("h0"), PatchID: ptr("p1"), ArchiveHashPath: []string{"A1", "Main.ini"}},
			{Type: CreateBSA, To: `mods\Packed\Packed.bsa`, TempID: ptr("T1"), FileStates: []FileState{{Path: "a.dds"}, {Path: "b.dds"}}},
			{Type: FromArchive, To: `TEMP_BSA_FILES\T1\a.dds`, Size: 4, ArchiveHashPath: []string{"A2", "a.dds"}},
			{Type: FromArchive, To: `Stock Game\SKSE\skse.dll`, ArchiveHashPath: []string{"A3", "skse.dll"}},
			{Type: InlineFile, To: `ModOrganizer.ini`, SourceDataID: ptr("mo")},
			// Empty marker file "sourced" from an unrelated archive's empty file.
			{Type: FromArchive, To: `mods\Main Mod\meshes\x.nif.caobad`, Size: 0, ArchiveHashPath: []string{"A2", "empty.txt"}},
			// An archive downloaded only for an empty file still belongs to someone.
			{Type: FromArchive, To: `mods\Main Mod\empty.txt`, Size: 0, ArchiveHashPath: []string{"A4", "empty.txt"}},
			{Type: FromArchive, To: `mods\Main Mod\empty2.txt`, Size: 0, ArchiveHashPath: []string{"A4", "empty.txt"}},
			// A stray empty file elsewhere doesn't make A4 that mod's archive too.
			{Type: FromArchive, To: `mods\Packed\stray.txt`, Size: 0, ArchiveHashPath: []string{"A4", "empty.txt"}},
		},
	}
	files := map[string]string{
		"ml-default": "# comment\n+Main Mod\n-Disabled Mod\n+Packed\n+Visuals_separator\n*DLC: Dawnguard\n",
		"ml-perf":    "+Main Mod\n",
		"meta":       "[General]\ninstallationFile=Main-1-0.7z\n",
	}
	idx, err := BuildIndex(ml, func(id string) ([]byte, error) {
		s, ok := files[id]
		if !ok {
			return nil, fmt.Errorf("missing %s", id)
		}
		return []byte(s), nil
	})
	if err != nil {
		t.Fatal(err)
	}

	if len(idx.Profiles) != 2 || idx.Profiles[0].Name != "Default" || idx.Profiles[1].Name != "Performance" {
		t.Fatalf("profiles = %+v", idx.Profiles)
	}
	def := idx.Profiles[0]
	if len(def.Files) != 2 { // modlist.txt + plugins.txt, backup skipped
		t.Errorf("profile files = %+v", def.Files)
	}
	want := []ProfileEntry{
		{Name: "DLC: Dawnguard", Enabled: true, Unmanaged: true, ModOrder: 1},
		{Name: "Visuals", Separator: true, Enabled: true},
		{Name: "Packed", Enabled: true, ModOrder: 2},
		{Name: "Disabled Mod", Enabled: false, ModOrder: 3},
		{Name: "Main Mod", Enabled: true, ModOrder: 4},
	}
	if fmt.Sprint(def.Entries) != fmt.Sprint(want) {
		t.Errorf("entries\n got %+v\nwant %+v", def.Entries, want)
	}

	mods := map[string]Mod{}
	for _, m := range idx.Mods {
		mods[m.Kind+":"+m.Name] = m
	}
	if _, ok := mods["mod:Visuals_separator"]; ok {
		t.Error("a folder with only meta.ini must not become a mod")
	}
	main := mods["mod:Main Mod"]
	if main.InstalledFrom != "Main-1-0.7z" {
		t.Errorf("InstalledFrom = %q", main.InstalledFrom)
	}
	if len(main.Files) != 5 {
		t.Errorf("Main Mod files = %+v (meta.ini must be skipped, case-insensitive merge)", main.Files)
	}
	// The empty .caobad marker doesn't make A2 one of Main Mod's archives
	// (A2 has real users), but A4 is used for nothing else.
	if len(main.Archives) != 2 || main.Archives[0].Hash != "A1" || main.Archives[0].Files != 2 || !main.Archives[0].Home ||
		main.Archives[1].Hash != "A4" || !main.Archives[1].Home {
		t.Errorf("Main Mod archives = %+v", main.Archives)
	}
	for _, f := range main.Files {
		if f.Path == "Main.ini" && (f.PatchID != "p1" || f.FromHash != "h0") {
			t.Errorf("patched file = %+v", f)
		}
	}
	packed := mods["mod:Packed"]
	if len(packed.Archives) != 1 || packed.Archives[0].Hash != "A2" || len(packed.Files) != 2 || packed.Files[0].BSAFiles != 2 || packed.Files[0].Size != 4 {
		t.Errorf("BSA mod = %+v", packed)
	}
	if _, ok := mods["root:Stock Game"]; !ok {
		t.Errorf("missing Stock Game root folder: %v", mods)
	}
	if _, ok := mods["root:"]; !ok {
		t.Errorf("missing install root folder for ModOrganizer.ini")
	}
	for k := range mods {
		if k == "root:TEMP_BSA_FILES" {
			t.Error("temp BSA files must not be listed")
		}
	}

	arch := map[string]ArchiveInfo{}
	for _, a := range idx.Archives {
		arch[a.Hash] = a
	}
	if a := arch["A1"]; a.Kind != "Nexus" || a.NexusModID != 12 || a.NexusFileID != 34 || a.Title != "Main Mod" {
		t.Errorf("nexus archive = %+v", a)
	}
	if a := arch["A2"]; a.Kind != "Http" || a.URL != "https://example.com/textures.zip" {
		t.Errorf("http archive = %+v", a)
	}
	if a := arch["A3"]; a.URL != "https://drive.google.com/file/d/xyz" {
		t.Errorf("drive archive = %+v", a)
	}
	if a := arch["A4"]; a.Kind != "Nexus" || a.NexusGame != "fallout4" || a.NexusModID != 77 || a.NexusFileID != 88 {
		t.Errorf("meta-only archive = %+v", a)
	}
}

func TestNexusDomain(t *testing.T) {
	for in, want := range map[string]string{
		"SkyrimSpecialEdition": "skyrimspecialedition",
		"FalloutNewVegas":      "newvegas",
		"SkyrimVR":             "skyrimspecialedition",
		"Fallout4":             "fallout4",
	} {
		if got := NexusDomain(in); got != want {
			t.Errorf("NexusDomain(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestEncodeHash(t *testing.T) {
	// xxHash64("") = 0xEF46DB3751D8E999, stored little endian then base64.
	got, err := HashReader(strings.NewReader(""))
	if err != nil || got != "menYUTfbRu8=" {
		t.Errorf("HashReader(\"\") = %q, %v", got, err)
	}
}

func TestPickHomes(t *testing.T) {
	nexus := func(hash, file, title string, mod int64) *ArchiveInfo {
		return &ArchiveInfo{Hash: hash, Name: file, Title: title, Kind: "Nexus", NexusModID: mod}
	}
	archives := map[string]*ArchiveInfo{
		"FYX":    nexus("FYX", "FYX - 3D Solitude SighPost - DockRopes-68048-1-0-5-1679847566.7z", "FYX", 68048),
		"HPP":    nexus("HPP", "High Poly Project-12029-v5-3-1634909383.zip", "High Poly Project", 12029),
		"SQUEAK": nexus("SQUEAK", "Hotfix squeak sounds-81764-1-0-1678829887.7z", "Rally's Display Cases", 81764),
		"ONLY":   nexus("ONLY", "Nordic Stonewalls-57686-3-10-1730737968.zip", "Nordic Stonewalls", 57686),
		"AMF":    nexus("AMF", "Assorted Mesh Fixes-32117-0-126-1736822797.7z", "Assorted mesh fixes", 32117),
		"CLT":    nexus("CLT", "Crash Log Tools-66743-1-0-1-1650374513.7z", "Crash Log Tools", 66743),
		"BERM":   nexus("BERM", "Blended ERM-121336-1-0-2-1744201101.7z", "Blended ERM", 121336),
		"ANIM":   nexus("ANIM", "Abyssal Blade MCO 3-84009-3-0-1684938875.rar", "Abyssal Blade MCO", 84009),
		"DIARY":  nexus("DIARY", "Dear Diary Dark Mode (texts - white color)-60837-1-1-1-1667500000.7z", "Dear Diary Dark Mode", 60837),
	}
	use := func(hash string, files int, bytes int64, patched int, patchedBytes int64) ArchiveUse {
		return ArchiveUse{Hash: hash, Files: files, Bytes: bytes, Patched: patched, PatchedBytes: patchedBytes}
	}
	mods := []*Mod{
		{Name: "FYX - 3D Solitude SighPost", Archives: []ArchiveUse{use("FYX", 4, 421622, 0, 0)}},
		{Name: "High Poly Project", Archives: []ArchiveUse{use("HPP", 30, 51254410, 2, 11185160)}},
		{Name: "Static Mesh Improvement Mod", Archives: []ArchiveUse{use("HPP", 16, 46926272, 0, 0)}},
		{Name: "Hotfix squeak sounds", Archives: []ArchiveUse{use("SQUEAK", 1, 388, 1, 388)}},
		{Name: "Rally's Display Cases", Archives: []ArchiveUse{use("SQUEAK", 1, 380, 0, 0)}},
		// Patcher output: slightly larger patched copies, plus the only user
		// of an archive kept just as a patch base.
		// One archive installed into two folders.
		{Name: "Assorted Mesh Fixes - Parallax", Archives: []ArchiveUse{use("AMF", 372, 84000000, 0, 0)}},
		{Name: "Assorted Mesh Fixes", Archives: []ArchiveUse{use("AMF", 372, 84000000, 0, 0)}},
		// Generic folder names must not match by accident.
		{Name: "tools", Archives: []ArchiveUse{use("CLT", 3, 900000, 3, 900000)}},
		{Name: "plugins", Archives: []ArchiveUse{use("CLT", 29, 800000, 13, 100000)}},
		// A patcher output rebuilding most of an archive loses to a real mod
		// that uses a fair share of it unchanged...
		{Name: "NS - PGPatcher Output - ENB", Archives: []ArchiveUse{use("BERM", 279, 90000000, 239, 80000000)}},
		{Name: "ERM - Enhanced Rocks and Mountains - Complex Material", Archives: []ArchiveUse{use("BERM", 67, 30000000, 0, 0)}},
		// ...but not to a mod borrowing one stray identical file.
		{Name: "Apostasy - NPC Animations", Archives: []ArchiveUse{use("ANIM", 50, 9000000, 30, 6000000)}},
		{Name: "Apostasy - Armor Merge", Archives: []ArchiveUse{use("ANIM", 1, 5000, 0, 0)}},
		// Display variants of one archive: the enabled one wins.
		{Name: "Dear Diary Dark Mode 32x9", Archives: []ArchiveUse{use("DIARY", 357, 23000000, 0, 0)}},
		{Name: "Dear Diary Dark Mode 16x9", Archives: []ArchiveUse{use("DIARY", 357, 23000000, 0, 0)}},
		{Name: "PGPatcher_Output", Archives: []ArchiveUse{use("FYX", 4, 422267, 4, 422267), use("ONLY", 2, 4230540, 2, 4230540)}},
	}
	active := map[*Mod]bool{}
	for _, m := range mods {
		active[m] = m.Name != "Dear Diary Dark Mode 32x9"
	}
	pickHomes(mods, archives, active)
	home := map[string]string{}
	for _, m := range mods {
		for _, u := range m.Archives {
			if u.Home {
				home[u.Hash] = m.Name
			}
		}
	}
	want := map[string]string{
		"FYX":    "FYX - 3D Solitude SighPost",
		"HPP":    "High Poly Project",
		"SQUEAK": "Hotfix squeak sounds",
		"ONLY":   "PGPatcher_Output",
		"AMF":    "Assorted Mesh Fixes",
		"CLT":    "plugins",
		"BERM":   "ERM - Enhanced Rocks and Mountains - Complex Material",
		"ANIM":   "Apostasy - NPC Animations",
		"DIARY":  "Dear Diary Dark Mode 16x9",
	}
	for h, w := range want {
		if home[h] != w {
			t.Errorf("home of %s = %q, want %q", h, home[h], w)
		}
	}
}

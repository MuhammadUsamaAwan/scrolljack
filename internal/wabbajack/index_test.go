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
			{Type: PatchedFromArchive, To: `MODS\main mod\Main.ini`, Hash: "h2", FromHash: ptr("h0"), PatchID: ptr("p1"), ArchiveHashPath: []string{"A1", "Main.ini"}},
			{Type: CreateBSA, To: `mods\Packed\Packed.bsa`, TempID: ptr("T1"), FileStates: []FileState{{Path: "a.dds"}, {Path: "b.dds"}}},
			{Type: FromArchive, To: `TEMP_BSA_FILES\T1\a.dds`, ArchiveHashPath: []string{"A2", "a.dds"}},
			{Type: FromArchive, To: `Stock Game\SKSE\skse.dll`, ArchiveHashPath: []string{"A3", "skse.dll"}},
			{Type: InlineFile, To: `ModOrganizer.ini`, SourceDataID: ptr("mo")},
		},
	}
	files := map[string]string{
		"ml-default": "# comment\n+Main Mod\n-Disabled Mod\n+Packed\n+Visuals_separator\n*DLC: Dawnguard\n",
		"ml-perf":    "+Main Mod\n",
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
	main := mods["mod:Main Mod"]
	if len(main.Files) != 2 {
		t.Errorf("Main Mod files = %+v (meta.ini must be skipped, case-insensitive merge)", main.Files)
	}
	if fmt.Sprint(main.ArchiveHashes) != "[A1]" {
		t.Errorf("Main Mod archives = %v", main.ArchiveHashes)
	}
	for _, f := range main.Files {
		if f.Path == "Main.ini" && (f.PatchID != "p1" || f.FromHash != "h0") {
			t.Errorf("patched file = %+v", f)
		}
	}
	packed := mods["mod:Packed"]
	if fmt.Sprint(packed.ArchiveHashes) != "[A2]" || packed.Files[0].BSAFiles != 2 {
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

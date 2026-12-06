package modcompare

import (
	"archive/zip"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"scrolljack/internal/fomod"
	"scrolljack/internal/wabbajack"
)

func hashOf(s string) string {
	h, _ := wabbajack.HashReader(strings.NewReader(s))
	return h
}

func scan(t *testing.T, files map[string]string, installed []Installed) (*fomod.Config, *fomod.Archive) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "mod.zip")
	f, _ := os.Create(p)
	zw := zip.NewWriter(f)
	for name, data := range files {
		w, _ := zw.Create(name)
		w.Write([]byte(data))
	}
	zw.Close()
	f.Close()
	sizes := map[int64]bool{}
	for _, in := range installed {
		sizes[in.Size] = true
	}
	cfg, ar, err := fomod.Scan(p, sizes)
	if err != nil {
		t.Fatal(err)
	}
	return cfg, ar
}

func own(path, archivePath, content string) Installed {
	return Installed{Path: path, Type: wabbajack.FromArchive, Hash: hashOf(content), Size: int64(len(content)),
		ArchiveName: "Mod.7z", ArchivePath: archivePath, Own: true}
}

// paths returns status -> sorted "path|detail" lines.
func paths(r *Result) map[string][]string {
	out := map[string][]string{}
	for _, s := range r.Sections {
		for _, e := range s.Entries {
			p := e.Path
			if p == "" {
				p = e.ArchivePath
			}
			out[s.Status] = append(out[s.Status], p)
		}
		sort.Strings(out[s.Status])
	}
	return out
}

func TestPlainArchive(t *testing.T) {
	installed := []Installed{
		own(`Plugin.esp`, `Data\Plugin.esp`, "ESP"),
		{Path: `textures\b.dds`, Type: wabbajack.PatchedFromArchive, Hash: "patched", Size: 5, ArchiveName: "Mod.7z", ArchivePath: `Data\textures\b.dds`, Own: true},
		{Path: `meshes\d.nif`, Type: wabbajack.InlineFile, Hash: hashOf("AUTHOR"), Size: 6},
		{Path: `extra.ini`, Type: wabbajack.InlineFile, Hash: hashOf("INI"), Size: 3},
		{Path: `other.esp`, Type: wabbajack.FromArchive, Hash: hashOf("OTHER"), Size: 5, ArchiveName: "Other.zip", ArchivePath: "other.esp"},
		// An empty plugin Wabbajack took from another mod's archive; this
		// archive ships the same bytes.
		{Path: `Empty.esp`, Type: wabbajack.FromArchive, Hash: hashOf("EMPTYPLUGIN"), Size: 11, ArchiveName: "Unrelated.zip", ArchivePath: "x.esp"},
		// Identical copies: Wabbajack recorded dup1 as the source of dup2.
		own(`dup2.dds`, `Data\dup1.dds`, "DUPE"),
	}
	_, ar := scan(t, map[string]string{
		"Data/Plugin.esp":           "ESP",
		"Data/textures/b.dds":       "BBBBB",
		"Data/textures/c.dds":       "CCCC",
		"Data/meshes/d.nif":         "ORIGNL",
		"Data/dup1.dds":             "DUPE",
		"Data/dup2.dds":             "DUPE",
		"Data/Empty.esp":            "EMPTYPLUGIN",
		"Data/readme.html":          "<html></html>",
		"Data/SKSE/Plugins/Mod.log": "log",
		"readme.txt":                "read me",
	}, installed)

	res := Compare(installed, ar, nil)
	got := paths(res)
	want := map[string][]string{
		Deleted:      {`dup1.dds`, `textures\c.dds`},
		NotPackaged:  {`readme.html`, `skse\plugins\Mod.log`},
		Replaced:     {`meshes\d.nif`},
		Modified:     {`textures\b.dds`},
		Added:        {`extra.ini`, `other.esp`},
		Unchanged:    {`Empty.esp`, `Plugin.esp`, `dup2.dds`},
		NotInstalled: {"readme.txt"},
	}
	for status, w := range want {
		if strings.Join(got[status], ",") != strings.Join(w, ",") {
			t.Errorf("%s = %v, want %v", status, got[status], w)
		}
	}
	if res.DataFolder != "Data/" || res.UsedFomod {
		t.Errorf("data folder %q, fomod %v", res.DataFolder, res.UsedFomod)
	}
	for _, s := range res.Sections {
		for _, e := range s.Entries {
			if s.Status == Unchanged && e.Detail != "" && e.Path != "Empty.esp" {
				t.Errorf("unchanged %s should not be flagged: %q", e.Path, e.Detail)
			}
			if s.Status == Replaced && !strings.Contains(e.Detail, "added by the modlist author") {
				t.Errorf("replaced detail = %q", e.Detail)
			}
		}
	}
}

// Without recorded source paths, a single top-level folder is unwrapped like
// Mod Organizer does.
func TestPlainArchiveWithoutSourcePaths(t *testing.T) {
	installed := []Installed{{Path: `a.esp`, Hash: hashOf("A"), Size: 1, ArchiveName: "Mod.7z", Own: true}}
	_, ar := scan(t, map[string]string{"Wrapper/a.esp": "A", "Wrapper/b.esp": "B"}, installed)
	got := paths(Compare(installed, ar, nil))
	if strings.Join(got[Deleted], ",") != `b.esp` {
		t.Errorf("deleted = %v", got[Deleted])
	}
}

func TestFomodArchive(t *testing.T) {
	cfg := `<config><moduleName>M</moduleName><installSteps order="Explicit"><installStep name="S"><optionalFileGroups>
<group name="G" type="SelectExactlyOne"><plugins order="Explicit">
<plugin name="A"><files><folder source="a" destination=""/></files><typeDescriptor><type name="Optional"/></typeDescriptor></plugin>
<plugin name="B"><files><folder source="b" destination=""/></files><typeDescriptor><type name="Optional"/></typeDescriptor></plugin>
</plugins></group></optionalFileGroups></installStep></installSteps></config>`
	installed := []Installed{own(`textures\x.dds`, `Mod\b\textures\x.dds`, "BX")}
	fcfg, ar := scan(t, map[string]string{
		"Mod/fomod/ModuleConfig.xml": cfg,
		"Mod/fomod/images/b.png":     "png",
		"Mod/a/textures/x.dds":       "AX",
		"Mod/b/textures/x.dds":       "BX",
		"Mod/b/textures/y.dds":       "BY", // part of option B, removed by the list author
	}, installed)
	if fcfg == nil {
		t.Fatal("no installer found")
	}
	inst := map[string]fomod.Installed{"textures/x.dds": {Hash: hashOf("BX"), Src: "b/textures/x.dds", Own: true}}
	det := fomod.Detect(fcfg, ar, inst, nil)

	res := Compare(installed, ar, det.Plan)
	got := paths(res)
	if strings.Join(got[Deleted], ",") != `textures\y.dds` {
		t.Errorf("deleted = %v", got[Deleted])
	}
	if strings.Join(got[Unchanged], ",") != `textures\x.dds` {
		t.Errorf("unchanged = %v", got[Unchanged])
	}
	notInstalled := map[string]string{}
	for _, s := range res.Sections {
		if s.Status == NotInstalled {
			for _, e := range s.Entries {
				notInstalled[e.ArchivePath] = e.Detail
			}
		}
	}
	if notInstalled["Mod/a/textures/x.dds"] != "not part of the chosen installer options" ||
		notInstalled["Mod/fomod/ModuleConfig.xml"] != "installer file" || len(notInstalled) != 3 {
		t.Errorf("not installed = %v", notInstalled)
	}
}

func TestMarkMoved(t *testing.T) {
	installed := []Installed{own(`Plugin.esp`, `Plugin.esp`, "ESP")}
	_, ar := scan(t, map[string]string{
		"Plugin.esp":               "ESP",
		"SKSE/Plugins/Mod.json":    "JSON",
		"SKSE/Plugins/Mod.ini":     "INI",
		"textures/really/gone.dds": "GONE",
	}, []Installed{{Size: 4}, {Size: 3}})
	res := Compare(installed, ar, nil)
	if got := len(res.DeletedPaths()); got != 3 {
		t.Fatalf("deleted = %d", got)
	}
	res.MarkMoved(map[string][]Elsewhere{
		"skse/plugins/mod.json": {{Mod: "Mod - Settings", Hash: hashOf("JSON")}},
		"skse/plugins/mod.ini":  {{Mod: "Mod - Settings", Hash: "different"}, {Mod: "Other", Hash: "x"}},
	})
	got := map[string]string{}
	for _, s := range res.Sections {
		for _, e := range s.Entries {
			got[s.Status+" "+e.Path] = e.Detail
		}
	}
	if d := got[`moved skse\plugins\Mod.json`]; d != "moved to Mod - Settings (same file)" {
		t.Errorf("json: %q (%v)", d, got)
	}
	if d := got[`moved skse\plugins\Mod.ini`]; d != "a different version is in Mod - Settings and 1 other mods" {
		t.Errorf("ini: %q", d)
	}
	if _, ok := got[`deleted textures\really\gone.dds`]; !ok {
		t.Errorf("gone.dds should stay deleted: %v", got)
	}
	if res.Sections[0].Status != Deleted || res.Sections[1].Status != Moved {
		t.Errorf("section order: %s, %s", res.Sections[0].Status, res.Sections[1].Status)
	}
}

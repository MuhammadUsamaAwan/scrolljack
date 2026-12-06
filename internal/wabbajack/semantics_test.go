package wabbajack

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
)

// Wabbajack 2.x lists name types "FromArchive, Wabbajack.Lib", and 3.x still
// writes "MergedPatch, Wabbajack.Lib"; both must read as the bare type.
func TestLegacyTypeNames(t *testing.T) {
	p := filepath.Join(t.TempDir(), "legacy.wabbajack")
	f, _ := os.Create(p)
	zw := zip.NewWriter(f)
	w, _ := zw.Create("modlist")
	w.Write([]byte(`{"Name":"Old","GameType":"SkyrimSpecialEdition",
	 "Archives":[{"Hash":"A","Name":"ll.7z","State":{"$type":"LoversLabOAuthDownloader, Wabbajack.Lib","IPS4Url":"https://www.loverslab.com/files/file/1-x/"}},
	             {"Hash":"B","Name":"tes.7z","State":{"$type":"TESAllianceDownloader, Wabbajack.Lib","FullURL":"https://tesalliance.org/x"}},
	             {"Hash":"C","Name":"vp.7z","State":{"$type":"VectorPlexus","IPS4Url":"https://vectorplexus.com/x"}}],
	 "Directives":[{"$type":"FromArchive, Wabbajack.Lib","To":"mods\\M\\a.esp","Hash":"h","Size":3,"ArchiveHashPath":["A","a.esp"]},
	               {"$type":"MergedPatch, Wabbajack.Lib","To":"mods\\Merged\\m.esp","Hash":"m","Size":1,"PatchID":"p"},
	               {"$type":"TransformedTexture, Wabbajack.Lib","To":"mods\\M\\t.dds","Hash":"t","Size":9,"ArchiveHashPath":["A","t.dds"],
	                "ImageState":{"Width":2048,"Height":1024,"Format":"BC7_UNORM","MipLevels":12,"PerceptualHash":"AAAA"}}]}`))
	zw.Close()
	f.Close()

	wf, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer wf.Close()
	ml, err := wf.Modlist()
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{FromArchive, MergedPatch, TransformedTexture} {
		if ml.Directives[i].Type != want {
			t.Errorf("directive %d type = %q, want %q", i, ml.Directives[i].Type, want)
		}
	}
	idx, err := BuildIndex(ml, func(string) ([]byte, error) { return nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	urls := map[string]ArchiveInfo{}
	for _, a := range idx.Archives {
		urls[a.Hash] = a
	}
	if a := urls["A"]; a.Kind != "LoversLab" || a.URL != "https://www.loverslab.com/files/file/1-x/" {
		t.Errorf("LoversLab archive = %+v", a)
	}
	if a := urls["B"]; a.Kind != "TESAlliance" || a.URL != "https://tesalliance.org/x" {
		t.Errorf("TESAlliance archive = %+v", a)
	}
	if a := urls["C"]; a.Kind != "VectorPlexus" || a.URL != "https://vectorplexus.com/x" {
		t.Errorf("VectorPlexus archive = %+v", a)
	}
	for _, m := range idx.Mods {
		for _, f := range m.Files {
			if f.Path == "t.dds" && f.Detail != "BC7 2048×1024, 12 mips" {
				t.Errorf("texture detail = %q", f.Detail)
			}
		}
	}
}

func TestInstallationFile(t *testing.T) {
	for in, want := range map[string]string{
		"[General]\ninstallationFile=Cool Mod-123-1-0.7z\n":                       "Cool Mod-123-1-0.7z",
		"[General]\r\ninstallationFile=C:\\\\Modding\\\\downloads\\\\Mod.zip\r\n": "Mod.zip",
		"[General]\ninstallationFile=\"D:/WJ/downloads/Other Mod.rar\"\n":         "Other Mod.rar",
		"[General]\ninstallationFile=\n":                                          "",
		"[General]\nmodid=5\n":                                                    "",
	} {
		if got := installationFile([]byte(in)); got != want {
			t.Errorf("installationFile(%q) = %q, want %q", in, got, want)
		}
	}
}

// Mod Organizer's record of the installation archive beats every heuristic.
func TestInstalledFromWins(t *testing.T) {
	archives := map[string]*ArchiveInfo{
		"CR": {Hash: "CR", Name: "Custom Races - Patch Collection-91712-1-5-1686514121.zip", Title: "Custom Races - Patch Collection", Kind: "Nexus", NexusModID: 91712},
	}
	npc := &Mod{Name: "Apostasy - NPC Animations", Archives: []ArchiveUse{{Hash: "CR", Files: 12, Bytes: 900000, Patched: 12, PatchedBytes: 900000}}}
	tail := &Mod{Name: "JKJ - Fluffy Tail", InstalledFrom: "custom races - patch collection-91712-1-5-1686514121.zip",
		Archives: []ArchiveUse{{Hash: "CR", Files: 1, Bytes: 3000}}}
	pickHomes([]*Mod{npc, tail}, archives, map[*Mod]bool{npc: true, tail: true})
	if !tail.Archives[0].Home || npc.Archives[0].Home {
		t.Errorf("owner: npc=%v tail=%v", npc.Archives[0].Home, tail.Archives[0].Home)
	}
}

func TestNexusDomainsFromRegistry(t *testing.T) {
	for in, want := range map[string]string{
		"Sims4": "thesims4", "Stalker2": "stalker2heartofchornobyl", "SevenDaysToDie": "7daystodie",
		"DragonAgeOrigins": "dragonage", "VtMB": "vampirebloodlines", "ModdingTools": "site",
		"Cyberpunk2077": "cyberpunk2077", "EnderalSpecialEdition": "enderalspecialedition",
	} {
		if got := NexusDomain(in); got != want {
			t.Errorf("NexusDomain(%q) = %q, want %q", in, got, want)
		}
	}
}

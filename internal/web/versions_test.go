package web

import (
	"testing"

	"scrolljack/internal/store"
)

func TestMarkOlderVersions(t *testing.T) {
	nexus := func(name string, mod, file int64) archiveView {
		return archiveView{Archive: store.Archive{Name: name, Kind: "Nexus", NexusGame: "SkyrimSpecialEdition", NexusModID: mod, NexusFileID: file}}
	}
	as := []archiveView{
		nexus("Assorted Mesh Fixes-32117-0-132-1766431071.7z", 32117, 701007),
		nexus("Assorted Mesh Fixes-32117-0-126-1736822797.7z", 32117, 583110),
		// Same mod page, different file: an update, not a version.
		nexus("Simple Children - Updated Textures-22789-1-1-1549.7z", 22789, 2),
		nexus("Simple Children Main - FOMOD-22789-1-1-0-1549.7z", 22789, 1),
		{Archive: store.Archive{Name: "direct.zip", Kind: "Http"}},
	}
	markOlderVersions(as)
	if as[1].Newer != as[0].Archive.Name || as[0].Newer != "" {
		t.Errorf("AMF: %q / %q", as[0].Newer, as[1].Newer)
	}
	for _, i := range []int{2, 3, 4} {
		if as[i].Newer != "" {
			t.Errorf("%s marked older than %s", as[i].Archive.Name, as[i].Newer)
		}
	}
}

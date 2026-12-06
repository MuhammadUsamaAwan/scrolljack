package web

import (
	"fmt"
	"net/url"
	"strings"

	"scrolljack/internal/store"
	"scrolljack/internal/wabbajack"
)

type link struct {
	Label string
	URL   string
}

// archiveLinks returns the useful download links for an archive.
func archiveLinks(a store.Archive) []link {
	if a.Kind == "Nexus" && a.NexusModID > 0 {
		base := fmt.Sprintf("https://www.nexusmods.com/%s/mods/%d", wabbajack.NexusDomain(a.NexusGame), a.NexusModID)
		links := []link{{"Nexus page", base}, {"Files tab", base + "?tab=files"}}
		if a.NexusFileID > 0 {
			file := fmt.Sprintf("%s?tab=files&file_id=%d", base, a.NexusFileID)
			links = append(links, link{"Manual download", file}, link{"Mod manager download", file + "&nmm=1"})
		}
		return links
	}
	if safeURL(a.URL) {
		label := "Download"
		switch a.Kind {
		case "Manual":
			label = "Download page"
		case "WabbajackCDN":
			label = "Wabbajack CDN"
		case "GoogleDrive":
			label = "Google Drive"
		case "Mega", "MediaFire", "ModDB", "GitHub":
			label = a.Kind
		case "LoversLab", "LoversLabOAuth":
			label = "LoversLab"
		case "VectorPlexus", "VectorPlexusOAuth":
			label = "VectorPlexus"
		case "TESAlliance":
			label = "TES Alliance"
		}
		return []link{{label, a.URL}}
	}
	return nil
}

// safeURL only allows http(s) links into the page.
func safeURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func kindLabel(kind string) string {
	switch kind {
	case "GameFileSource":
		return "Game file"
	case "WabbajackCDN":
		return "Wabbajack CDN"
	case "LoversLab", "LoversLabOAuth":
		return "LoversLab"
	case "VectorPlexus", "VectorPlexusOAuth":
		return "VectorPlexus"
	case "TESAlliance":
		return "TES Alliance"
	case "Bethesda":
		return "Creation Club"
	case "GoogleDrive":
		return "Google Drive"
	}
	return kind
}

func init() {
	funcs["links"] = archiveLinks
	funcs["kindLabel"] = kindLabel
	funcs["safeURL"] = safeURL
}

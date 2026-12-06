package wabbajack

import (
	"bufio"
	"bytes"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Index is the guide-oriented view of a modlist, ready to be stored.
type Index struct {
	Profiles []Profile
	Mods     []Mod
	Archives []ArchiveInfo
}

type Profile struct {
	Name    string
	Files   []ProfileFile
	Entries []ProfileEntry // in Mod Organizer display order (priority ascending)
}

type ProfileFile struct {
	Name   string
	DataID string
	Size   int64
}

type ProfileEntry struct {
	Name      string
	Separator bool
	Enabled   bool
	Unmanaged bool // "*" entries: DLC / Creation Club content managed by the game
	ModOrder  int  // 1-based position among non-separator entries, 0 for separators
}

// Mod is a folder in the install: either mods\<name> (KindMod) or a top level
// folder outside of mods/profiles such as "Stock Game" or "tools" (KindRoot).
type Mod struct {
	Name          string
	Kind          string
	Files         []ModFile
	ArchiveHashes []string
}

const (
	KindMod  = "mod"
	KindRoot = "root"
)

type ModFile struct {
	Path        string // relative to the mod folder, '\' separated as in Wabbajack
	Type        string
	Hash        string
	Size        int64
	DataID      string // inline data entry inside the .wabbajack zip
	PatchID     string // patch entry inside the .wabbajack zip
	FromHash    string // expected hash of the file a patch applies to
	ArchiveHash string // first archive the file comes from, if any
	ArchivePath string // path of the source file inside that archive
	BSAFiles    int    // number of files packed, for CreateBSA
}

type ArchiveInfo struct {
	Hash        string
	Name        string // file name of the download
	Size        int64
	Kind        string // Nexus, Http, GameFileSource, Manual, ...
	Title       string // mod name on the download site
	Author      string
	Version     string
	Description string
	URL         string // best effort download/landing page
	Prompt      string // manual downloader instructions
	NexusGame   string
	NexusModID  int64
	NexusFileID int64
	GameFile    string
}

const (
	modsDir     = "mods"
	profilesDir = "profiles"
	bsaTempDir  = "temp_bsa_files"
)

// DataReader returns the bytes of an inline entry in the .wabbajack archive.
type DataReader func(id string) ([]byte, error)

// BuildIndex derives profiles, mods and archives from the modlist directives.
func BuildIndex(ml *Modlist, read DataReader) (*Index, error) {
	idx := &Index{}

	archives := make(map[string]*ArchiveInfo, len(ml.Archives))
	for i := range ml.Archives {
		info := archiveInfo(&ml.Archives[i])
		idx.Archives = append(idx.Archives, info)
	}
	for i := range idx.Archives {
		archives[idx.Archives[i].Hash] = &idx.Archives[i]
	}

	// Files staged for BSA creation live under TEMP_BSA_FILES\<TempID>\...
	bsaSources := map[string][]string{}
	for i := range ml.Directives {
		d := &ml.Directives[i]
		parts := splitPath(d.To)
		if len(parts) >= 2 && strings.EqualFold(parts[0], bsaTempDir) && len(d.ArchiveHashPath) > 0 {
			key := strings.ToLower(parts[1])
			bsaSources[key] = append(bsaSources[key], d.ArchiveHashPath[0])
		}
	}

	type profileBuild struct {
		files     []ProfileFile
		modlistID string
	}
	profiles := map[string]*profileBuild{}
	var profileOrder []string

	mods := map[string]*Mod{}
	var modOrder []string
	modArchiveSeen := map[*Mod]map[string]bool{}

	getMod := func(name, kind string) *Mod {
		key := kind + "\x00" + strings.ToLower(name)
		m, ok := mods[key]
		if !ok {
			m = &Mod{Name: name, Kind: kind}
			mods[key] = m
			modOrder = append(modOrder, key)
			modArchiveSeen[m] = map[string]bool{}
		}
		return m
	}
	addArchive := func(m *Mod, hash string) {
		if hash == "" || modArchiveSeen[m][hash] {
			return
		}
		if _, ok := archives[hash]; !ok {
			return
		}
		modArchiveSeen[m][hash] = true
		m.ArchiveHashes = append(m.ArchiveHashes, hash)
	}

	for i := range ml.Directives {
		d := &ml.Directives[i]
		parts := splitPath(d.To)
		if len(parts) == 0 {
			continue
		}
		top := strings.ToLower(parts[0])

		switch {
		case top == bsaTempDir:
			continue

		case top == profilesDir && len(parts) >= 3:
			name := parts[1]
			p, ok := profiles[strings.ToLower(name)]
			if !ok {
				p = &profileBuild{}
				profiles[strings.ToLower(name)] = p
				profileOrder = append(profileOrder, name)
			}
			id := deref(d.SourceDataID)
			if id == "" {
				continue
			}
			file := strings.Join(parts[2:], `\`)
			if len(parts) == 3 && strings.EqualFold(file, "modlist.txt") {
				p.modlistID = id
			}
			if isBackup(file) {
				continue
			}
			p.files = append(p.files, ProfileFile{Name: file, DataID: id, Size: d.Size})
			continue

		case top == modsDir && len(parts) >= 3:
			if strings.EqualFold(parts[len(parts)-1], "meta.ini") && len(parts) == 3 {
				continue // Mod Organizer bookkeeping, not part of the mod
			}
			m := getMod(parts[1], KindMod)
			m.Files = append(m.Files, modFile(d, strings.Join(parts[2:], `\`)))
			addFileArchives(m, d, bsaSources, addArchive)

		default:
			name, rest := parts[0], parts[1:]
			if len(parts) == 1 {
				name, rest = "", parts
			}
			m := getMod(name, KindRoot)
			m.Files = append(m.Files, modFile(d, strings.Join(rest, `\`)))
			addFileArchives(m, d, bsaSources, addArchive)
		}
	}

	for _, key := range modOrder {
		m := mods[key]
		sort.Slice(m.Files, func(a, b int) bool {
			return strings.ToLower(m.Files[a].Path) < strings.ToLower(m.Files[b].Path)
		})
		idx.Mods = append(idx.Mods, *m)
	}

	sort.SliceStable(profileOrder, func(a, b int) bool {
		return strings.ToLower(profileOrder[a]) < strings.ToLower(profileOrder[b])
	})
	for _, name := range profileOrder {
		pb := profiles[strings.ToLower(name)]
		p := Profile{Name: name, Files: pb.files}
		sort.Slice(p.Files, func(a, b int) bool { return strings.ToLower(p.Files[a].Name) < strings.ToLower(p.Files[b].Name) })
		if pb.modlistID != "" {
			raw, err := read(pb.modlistID)
			if err != nil {
				return nil, fmt.Errorf("profile %q: reading modlist.txt: %w", name, err)
			}
			p.Entries = ParseModlistTxt(raw)
		}
		idx.Profiles = append(idx.Profiles, p)
	}

	return idx, nil
}

func addFileArchives(m *Mod, d *Directive, bsaSources map[string][]string, add func(*Mod, string)) {
	if len(d.ArchiveHashPath) > 0 {
		add(m, d.ArchiveHashPath[0])
	}
	if d.Type == CreateBSA && d.TempID != nil {
		for _, h := range bsaSources[strings.ToLower(*d.TempID)] {
			add(m, h)
		}
	}
}

func modFile(d *Directive, rel string) ModFile {
	f := ModFile{
		Path:     rel,
		Type:     d.Type,
		Hash:     d.Hash,
		Size:     d.Size,
		DataID:   deref(d.SourceDataID),
		PatchID:  deref(d.PatchID),
		FromHash: deref(d.FromHash),
		BSAFiles: len(d.FileStates),
	}
	if len(d.ArchiveHashPath) > 0 {
		f.ArchiveHash = d.ArchiveHashPath[0]
	}
	if len(d.ArchiveHashPath) > 1 {
		f.ArchivePath = d.ArchiveHashPath[1]
	}
	return f
}

// ParseModlistTxt parses a Mod Organizer modlist.txt. The file lists the
// highest priority mod first, so the result is reversed to match MO2's UI.
func ParseModlistTxt(raw []byte) []ProfileEntry {
	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	var lines []string
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if len(line) < 2 || line[0] == '#' {
			continue
		}
		lines = append(lines, line)
	}

	entries := make([]ProfileEntry, 0, len(lines))
	order := 0
	for i := len(lines) - 1; i >= 0; i-- {
		line := lines[i]
		prefix, name := line[0], line[1:]
		e := ProfileEntry{Name: name, Enabled: prefix == '+' || prefix == '*', Unmanaged: prefix == '*'}
		if prefix != '+' && prefix != '-' && prefix != '*' {
			e = ProfileEntry{Name: line, Enabled: true}
		}
		if strings.HasSuffix(e.Name, "_separator") {
			e.Name = strings.TrimSuffix(e.Name, "_separator")
			e.Separator = true
		} else {
			order++
			e.ModOrder = order
		}
		entries = append(entries, e)
	}
	return entries
}

var metaLine = regexp.MustCompile(`(?mi)^\s*(directURL|url|gameName|modID|fileID)\s*=\s*(.*?)\s*$`)

func archiveInfo(a *Archive) ArchiveInfo {
	info := ArchiveInfo{Hash: a.Hash, Name: a.Name, Size: a.Size}

	meta := map[string]string{}
	for _, m := range metaLine.FindAllStringSubmatch(a.Meta, -1) {
		meta[strings.ToLower(m[1])] = m[2]
	}

	if s := a.State; s != nil {
		info.Kind = downloaderKind(s.Type)
		info.Title = deref(s.Name)
		info.Author = deref(s.Author)
		info.Version = deref(s.Version)
		info.Description = deref(s.Description)
		info.Prompt = deref(s.Prompt)
		info.URL = deref(s.URL)
		info.GameFile = deref(s.GameFile)
		info.NexusGame = deref(s.GameName)
		if s.ModID != nil {
			info.NexusModID = *s.ModID
		}
		if s.FileID != nil {
			info.NexusFileID = *s.FileID
		}
		if info.Kind == "GoogleDrive" && s.ID != nil {
			info.URL = "https://drive.google.com/file/d/" + *s.ID
		}
		if info.Kind == "GameFileSource" && info.NexusGame == "" {
			info.NexusGame = deref(s.Game)
		}
	}

	if info.URL == "" {
		info.URL = firstNonEmpty(meta["directurl"], meta["url"])
	}
	if info.Kind == "" {
		switch {
		case meta["modid"] != "":
			info.Kind = "Nexus"
		case info.URL != "":
			info.Kind = "Http"
		default:
			info.Kind = "Unknown"
		}
	}
	if info.Kind == "Nexus" {
		if info.NexusGame == "" {
			info.NexusGame = meta["gamename"]
		}
		if info.NexusModID == 0 {
			info.NexusModID, _ = strconv.ParseInt(meta["modid"], 10, 64)
		}
		if info.NexusFileID == 0 {
			info.NexusFileID, _ = strconv.ParseInt(meta["fileid"], 10, 64)
		}
	}
	return info
}

// downloaderKind turns "NexusDownloader, Wabbajack.Lib" or
// "WabbajackCDNDownloader+State, Wabbajack.Lib" into "Nexus" / "WabbajackCDN".
func downloaderKind(t string) string {
	t, _, _ = strings.Cut(t, ",")
	t, _, _ = strings.Cut(t, "+")
	t = strings.TrimSpace(t)
	return strings.TrimSuffix(t, "Downloader")
}

// nexusDomains covers Wabbajack game names whose Nexus domain is not simply
// the lowercased name.
var nexusDomains = map[string]string{
	"falloutnewvegas": "newvegas",
	"skyrimvr":        "skyrimspecialedition",
	"fallout4vr":      "fallout4",
	"enderalse":       "enderalspecialedition",
}

// NexusDomain returns the nexusmods.com path segment for a Wabbajack game name.
func NexusDomain(game string) string {
	g := strings.ToLower(strings.ReplaceAll(game, " ", ""))
	if d, ok := nexusDomains[g]; ok {
		return d
	}
	return g
}

func splitPath(p string) []string {
	p = strings.ReplaceAll(p, "/", `\`)
	raw := strings.Split(p, `\`)
	parts := raw[:0]
	for _, s := range raw {
		if s != "" {
			parts = append(parts, s)
		}
	}
	return parts
}

func isBackup(name string) bool {
	l := strings.ToLower(name)
	return strings.Contains(l, "backup") || strings.HasSuffix(l, ".bak") || strings.Contains(l, `\cache\`)
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

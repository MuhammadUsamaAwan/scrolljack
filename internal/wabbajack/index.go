package wabbajack

import (
	"bufio"
	"bytes"
	"fmt"
	"path"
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
	Name     string
	Kind     string
	Files    []ModFile
	Archives []ArchiveUse // in order of first use
	// InstalledFrom is the archive file name Mod Organizer recorded in the
	// mod's meta.ini (installationFile), if any.
	InstalledFrom string
}

// ArchiveUse records how much of a mod comes from one archive, counting
// files packed into generated BSAs.
//
// Wabbajack sources every file by hash from any archive in the list that
// contains those exact bytes, so a mod can draw a few files from archives
// that really belong to other mods (shared empty plugins, textures other
// mods re-ship). Home marks the mod you download the archive for; see
// pickHomes.
type ArchiveUse struct {
	Hash         string
	Files        int
	Bytes        int64
	Patched      int // files the modlist patches from it
	PatchedBytes int64
	Home         bool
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
	Detail      string // e.g. what a transformed texture is converted to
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
	bsaSources := map[string][]bsaSource{}
	for i := range ml.Directives {
		d := &ml.Directives[i]
		parts := splitPath(d.To)
		if len(parts) >= 2 && strings.EqualFold(parts[0], bsaTempDir) {
			src := bsaSource{size: d.Size, patched: d.Type == PatchedFromArchive}
			if len(d.ArchiveHashPath) > 0 {
				src.hash = d.ArchiveHashPath[0]
			}
			key := strings.ToLower(parts[1])
			bsaSources[key] = append(bsaSources[key], src)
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
	installedFrom := map[string]string{} // lower-case mod name -> archive name
	uses := map[*Mod]map[string]int{}    // archive hash -> index in m.Archives

	getMod := func(name, kind string) *Mod {
		key := kind + "\x00" + strings.ToLower(name)
		m, ok := mods[key]
		if !ok {
			m = &Mod{Name: name, Kind: kind}
			mods[key] = m
			modOrder = append(modOrder, key)
			uses[m] = map[string]int{}
		}
		return m
	}
	addArchive := func(m *Mod, hash string, size int64, patched bool) {
		if _, ok := archives[hash]; !ok {
			return
		}
		i, ok := uses[m][hash]
		if !ok {
			i = len(m.Archives)
			uses[m][hash] = i
			m.Archives = append(m.Archives, ArchiveUse{Hash: hash})
		}
		m.Archives[i].Files++
		m.Archives[i].Bytes += size
		if patched {
			m.Archives[i].Patched++
			m.Archives[i].PatchedBytes += size
		}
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
				// Mod Organizer bookkeeping, not part of the mod, but it
				// records which archive the mod was installed from.
				// Applied later, and only to mods with files: separators and
				// empty mods have a meta.ini too.
				if id := deref(d.SourceDataID); id != "" {
					if raw, err := read(id); err == nil {
						installedFrom[strings.ToLower(parts[1])] = installationFile(raw)
					}
				}
				continue
			}
			m := getMod(parts[1], KindMod)
			m.Files = append(m.Files, modFile(d, strings.Join(parts[2:], `\`), bsaSources))
			addFileArchives(m, d, bsaSources, addArchive)

		default:
			name, rest := parts[0], parts[1:]
			if len(parts) == 1 {
				name, rest = "", parts
			}
			m := getMod(name, KindRoot)
			m.Files = append(m.Files, modFile(d, strings.Join(rest, `\`), bsaSources))
			addFileArchives(m, d, bsaSources, addArchive)
		}
	}

	sort.SliceStable(profileOrder, func(a, b int) bool {
		return strings.ToLower(profileOrder[a]) < strings.ToLower(profileOrder[b])
	})
	enabled := map[string]bool{}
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
		for _, e := range p.Entries {
			if e.Enabled && !e.Separator {
				enabled[strings.ToLower(e.Name)] = true
			}
		}
		idx.Profiles = append(idx.Profiles, p)
	}

	// An archive the list downloads only for empty files still has to be
	// downloaded, so give it to the one mod with the most of those files
	// rather than to nobody (or to every mod with a stray empty file).
	used := map[string]bool{}
	for _, key := range modOrder {
		for _, u := range mods[key].Archives {
			used[u.Hash] = true
		}
	}
	type emptyUse struct {
		mod   *Mod
		files int
	}
	emptyOnly := map[string]emptyUse{}
	var emptyOrder []string
	for _, key := range modOrder {
		m := mods[key]
		counts := map[string]int{}
		for _, f := range m.Files {
			if f.Size == 0 && f.ArchiveHash != "" && !used[f.ArchiveHash] {
				counts[f.ArchiveHash]++
			}
		}
		for h, n := range counts {
			cur, ok := emptyOnly[h]
			if !ok {
				emptyOrder = append(emptyOrder, h)
			}
			if !ok || n > cur.files {
				emptyOnly[h] = emptyUse{m, n}
			}
		}
	}
	for _, h := range emptyOrder {
		e := emptyOnly[h]
		for i := 0; i < e.files; i++ {
			addArchive(e.mod, h, 0, false)
		}
	}

	for _, key := range modOrder {
		if m := mods[key]; m.Kind == KindMod {
			m.InstalledFrom = installedFrom[strings.ToLower(m.Name)]
		}
	}

	ordered := make([]*Mod, len(modOrder))
	active := make(map[*Mod]bool, len(modOrder))
	for i, key := range modOrder {
		m := mods[key]
		ordered[i] = m
		active[m] = m.Kind == KindRoot || enabled[strings.ToLower(m.Name)]
	}
	pickHomes(ordered, archives, active)

	for _, key := range modOrder {
		m := mods[key]
		sort.Slice(m.Files, func(a, b int) bool {
			return strings.ToLower(m.Files[a].Path) < strings.ToLower(m.Files[b].Path)
		})
		idx.Mods = append(idx.Mods, *m)
	}

	return idx, nil
}

type bsaSource struct {
	hash    string
	size    int64
	patched bool
}

// addFileArchives records the archives a file comes from. Empty files are
// skipped: every empty file has the same hash, so Wabbajack "sources" them
// from whatever empty file it saw first, in any unrelated archive.
func addFileArchives(m *Mod, d *Directive, bsaSources map[string][]bsaSource, add func(*Mod, string, int64, bool)) {
	if len(d.ArchiveHashPath) > 0 && d.Size > 0 {
		add(m, d.ArchiveHashPath[0], d.Size, d.Type == PatchedFromArchive)
	}
	if d.Type == CreateBSA && d.TempID != nil {
		for _, src := range bsaSources[strings.ToLower(*d.TempID)] {
			if src.hash != "" && src.size > 0 {
				add(m, src.hash, src.size, src.patched)
			}
		}
	}
}

func modFile(d *Directive, rel string, bsaSources map[string][]bsaSource) ModFile {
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
	// Wabbajack doesn't record the size of BSAs it builds; use the size of
	// their contents instead (before compression).
	if d.Type == CreateBSA && f.Size == 0 && d.TempID != nil {
		for _, src := range bsaSources[strings.ToLower(*d.TempID)] {
			f.Size += src.size
		}
	}
	if len(d.ArchiveHashPath) > 0 {
		f.ArchiveHash = d.ArchiveHashPath[0]
	}
	if len(d.ArchiveHashPath) > 1 {
		f.ArchivePath = d.ArchiveHashPath[1]
	}
	if s := d.ImageState; s != nil && d.Type == TransformedTexture {
		f.Detail = fmt.Sprintf("%s %d×%d", strings.TrimSuffix(s.Format, "_UNORM"), s.Width, s.Height)
		if s.MipLevels > 0 {
			f.Detail += fmt.Sprintf(", %d mips", s.MipLevels)
		}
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
		info.URL = firstNonEmpty(deref(s.URL), deref(s.IPS4URL), deref(s.FullURL))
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
// Both the legacy and the short names are valid ("LoversLabOAuthDownloader,
// Wabbajack.Lib" and "LoversLab").
func downloaderKind(t string) string {
	t, _, _ = strings.Cut(t, ",")
	t, _, _ = strings.Cut(t, "+")
	t = strings.TrimSuffix(strings.TrimSpace(t), "Downloader")
	return strings.TrimSuffix(t, "OAuth")
}

var iniInstallationFile = regexp.MustCompile(`(?im)^\s*installationFile\s*=\s*(.*?)\s*$`)

// installationFile returns the archive file name from a Mod Organizer
// meta.ini ("installationFile" may be a full path or just the name).
func installationFile(metaIni []byte) string {
	m := iniInstallationFile.FindSubmatch(metaIni)
	if m == nil {
		return ""
	}
	name := strings.Trim(strings.ReplaceAll(string(m[1]), `\\`, `\`), `"`)
	if name == "" {
		return ""
	}
	return path.Base(strings.ReplaceAll(name, `\`, "/"))
}

// nexusDomains covers the games in Wabbajack's GameRegistry whose Nexus
// domain is not simply the lowercased enum name.
var nexusDomains = map[string]string{
	"falloutnewvegas":  "newvegas",
	"skyrimvr":         "skyrimspecialedition",
	"fallout4vr":       "fallout4",
	"dragonageorigins": "dragonage",
	"sims4":            "thesims4",
	"stalker2":         "stalker2heartofchornobyl",
	"sevendaystodie":   "7daystodie",
	"vtmb":             "vampirebloodlines",
	"vtmb2":            "vtmbloodlines2",
	"moddingtools":     "site",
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

// pickHomes decides, for every archive, which mod it's downloaded for.
//
// The strongest signal is Mod Organizer's own record: the archive named in
// a mod's meta.ini (installationFile) is the one it was installed from.
// Several folders can be installed from one archive, and plenty of mods
// have no such record, so the rules below break ties and fill the gaps.
//
// Bytes alone mislead: patcher outputs (ParallaxGen, Pandora, ...) rebuild
// files from many archives and their patched copies can outweigh the real
// mod, and mods can borrow large identical files from another mod's
// archive. So a mod whose name matches the archive's file name wins, then
// one matching its Nexus title; between equally named mods one enabled in a
// profile wins (variants like "16x9" / "32x9" share one archive); only then
// size, with patched files counting half.
//
// Between equally named mods, one that installs the archive's files as they
// are beats one that mostly patches them (a rebuild such as a ParallaxGen
// output, or files an author merged and edited), as long as it uses a fair
// share of the archive. Game files are exempt: they belong to the game
// folder however much of them a mod rebuilds.
func pickHomes(mods []*Mod, archives map[string]*ArchiveInfo, active map[*Mod]bool) {
	type best struct {
		mod       *Mod
		installed bool
		tier      int
		original  bool
		active    bool
		score     int64
		files     int
	}
	better := func(c, b best) bool {
		if c.installed != b.installed {
			return c.installed
		}
		if c.tier != b.tier {
			return c.tier > b.tier
		}
		if c.original != b.original {
			return c.original
		}
		if c.active != b.active {
			return c.active
		}
		if c.score != b.score {
			return c.score > b.score
		}
		return c.files > b.files
	}
	maxFiles := map[string]int{}
	for _, m := range mods {
		for _, u := range m.Archives {
			maxFiles[u.Hash] = max(maxFiles[u.Hash], u.Files)
		}
	}
	homes := map[string]best{}
	for _, m := range mods {
		for _, u := range m.Archives {
			a := archives[u.Hash]
			original := u.Patched*2 <= u.Files && u.Files*5 >= maxFiles[u.Hash] && (a == nil || a.Kind != "GameFileSource")
			installed := a != nil && m.InstalledFrom != "" && strings.EqualFold(m.InstalledFrom, a.Name)
			c := best{mod: m, installed: installed, tier: nameTier(m.Name, a), original: original, active: active[m], score: u.Bytes - u.PatchedBytes/2, files: u.Files}
			b, ok := homes[u.Hash]
			if !ok || better(c, b) {
				homes[u.Hash] = c
			}
		}
	}
	for _, m := range mods {
		for i := range m.Archives {
			m.Archives[i].Home = homes[m.Archives[i].Hash].mod == m
		}
	}
}

// nameTier rates how well a mod folder name matches an archive: 3 for
// exactly its file name (without the Nexus "-<mod id>-<version>-<time>"
// suffix), 2 for a partial match of it, 1 for a match of its Nexus title,
// 0 otherwise. Exact beats partial when one archive is installed into
// several folders ("Assorted Mesh Fixes" vs "... - Parallax").
func nameTier(mod string, a *ArchiveInfo) int {
	m := alnum(mod)
	if len(m) < 4 || a == nil {
		return 0
	}
	// A partial match must cover at least half of the longer name, so that
	// generic folders ("tools", "plugins") don't match "Crash Log Tools".
	match := func(n string) bool {
		if len(n) < 4 {
			return false
		}
		short, long := m, n
		if len(short) > len(long) {
			short, long = long, short
		}
		return strings.Contains(long, short) && 2*len(short) >= len(long)
	}
	file := strings.ToLower(a.Name)
	if i := strings.LastIndex(file, "."); i > 0 {
		file = file[:i]
	}
	if a.NexusModID > 0 {
		if i := strings.Index(file, fmt.Sprintf("-%d-", a.NexusModID)); i > 0 {
			file = file[:i]
		}
	}
	switch {
	case m == alnum(file):
		return 3
	case match(alnum(file)):
		return 2
	case match(alnum(a.Title)):
		return 1
	}
	return 0
}

func alnum(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

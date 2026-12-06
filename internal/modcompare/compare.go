// Package modcompare compares a mod's archive with the files a modlist
// installs for that mod, to show what the list author deleted, replaced,
// modified or added.
package modcompare

import (
	"path"
	"sort"
	"strings"

	"scrolljack/internal/fomod"
	"scrolljack/internal/wabbajack"
)

// Statuses, in display order.
const (
	Deleted      = "deleted"
	Replaced     = "replaced"
	Modified     = "modified"
	Added        = "added"
	Unchanged    = "unchanged"
	NotInstalled = "not-installed"
)

var sectionInfo = []struct{ status, title, help string }{
	{Deleted, "Deleted", "In the archive and normally installed, but missing from the modlist: the list author removed them."},
	{Replaced, "Replaced", "The modlist has a different file at the same path."},
	{Modified, "Modified", "From this archive, but changed by the modlist."},
	{Added, "Added", "Installed into this mod's folder but not from this archive."},
	{Unchanged, "Unchanged", "Installed exactly as they are in the archive."},
	{NotInstalled, "Not installed by design", "Installer options that weren't chosen and files outside the folder that gets installed."},
}

// Installed is a file the modlist installs into the mod's folder.
type Installed struct {
	Path        string // relative to the mod folder, as in the modlist
	Type        string // Wabbajack directive type
	Hash        string
	Size        int64
	ArchiveName string // archive it comes from, if any
	ArchivePath string // its path inside that archive
	Own         bool   // comes from the archive being compared
}

type Entry struct {
	Path        string // install path, relative to the mod folder ("" if never installed)
	ArchivePath string // path inside the compared archive ("" if not from it)
	Size        int64
	Detail      string
}

type Section struct {
	Status  string
	Title   string
	Help    string
	Entries []Entry
}

type Result struct {
	Sections   []Section // only non-empty ones, in display order
	UsedFomod  bool      // expected files come from the detected installer choices
	DataFolder string    // archive folder that maps to the mod folder, for plain archives
}

// Count returns the number of entries with a status.
func (r *Result) Count(status string) int {
	for _, s := range r.Sections {
		if s.Status == status {
			return len(s.Entries)
		}
	}
	return 0
}

// Compare classifies every installed file and every archive file. plan is
// the FOMOD installer plan (destination -> script-relative source) or nil
// for archives that are installed as a whole.
func Compare(installed []Installed, ar *fomod.Archive, plan map[string]string) *Result {
	res := &Result{UsedFomod: plan != nil}
	out := map[string][]Entry{}

	files := make(map[string]fomod.File, len(ar.Files))
	byHash := map[string]fomod.File{}
	for _, f := range ar.Files {
		files[f.Lower] = f
		if f.Hash != "" {
			byHash[f.Hash] = f
		}
	}
	byDest := make(map[string]*Installed, len(installed))
	handled := map[string]bool{} // archive files accounted for
	for i := range installed {
		in := &installed[i]
		byDest[norm(in.Path)] = in
		if in.Own && in.ArchivePath != "" {
			handled[norm(in.ArchivePath)] = true
		}
	}

	prefix := ""
	if plan == nil {
		prefix = dataFolder(installed, ar)
		if f := files[firstUnder(ar, prefix)]; prefix != "" && len(f.Path) >= len(prefix) && strings.EqualFold(f.Path[:len(prefix)], prefix) {
			res.DataFolder = f.Path[:len(prefix)]
		}
	}

	// 1. Every installed file.
	for i := range installed {
		in := &installed[i]
		e := Entry{Path: in.Path, Size: in.Size}
		if in.Size == 0 && in.Type == wabbajack.FromArchive {
			e.Detail = "empty file"
			out[Unchanged] = append(out[Unchanged], e)
			continue
		}
		if !in.Own {
			// Wabbajack may take a byte-identical copy from another mod's
			// archive; if this archive has the same bytes, nothing changed.
			if af, ok := byHash[in.Hash]; ok && in.ArchiveName != "" {
				e.ArchivePath = af.Path
				e.Detail = "identical to " + af.Path + "; the modlist copies it from " + in.ArchiveName
				out[Unchanged] = append(out[Unchanged], e)
				continue
			}
			e.Detail = origin(in)
			out[Added] = append(out[Added], e)
			continue
		}
		af, inArchive := files[norm(in.ArchivePath)]
		if inArchive {
			e.ArchivePath = af.Path
		}
		switch {
		case in.ArchivePath != "" && !inArchive:
			e.Detail = "from " + in.ArchiveName + ", but not found in the archive you chose (different version?)"
			out[Added] = append(out[Added], e)
		case in.Type == wabbajack.PatchedFromArchive:
			e.Detail = "patched by the modlist"
			out[Modified] = append(out[Modified], e)
		case in.Type == wabbajack.TransformedTexture:
			e.Detail = "texture converted by the modlist"
			out[Modified] = append(out[Modified], e)
		case af.Hash != "" && af.Hash != in.Hash:
			e.Detail = "content differs"
			out[Modified] = append(out[Modified], e)
		default:
			natural, ok := files[prefix+norm(in.Path)]
			if inArchive && plan == nil && af.Lower != natural.Lower && !(ok && natural.Hash == in.Hash) {
				e.Detail = "moved from " + af.Path
			}
			out[Unchanged] = append(out[Unchanged], e)
		}
	}

	// 2. Files the archive would normally install that the modlist lacks.
	expected := map[string]string{} // destination -> archive path (lower)
	if plan != nil {
		for dest, rel := range plan {
			src := rel
			if ar.Root != "" {
				src = ar.Root + "/" + rel
			}
			expected[dest] = src
		}
	} else {
		for _, f := range ar.Files {
			if strings.HasPrefix(f.Lower, prefix) {
				expected[strings.TrimPrefix(f.Lower, prefix)] = f.Lower
			}
		}
	}
	// Judged per destination: an archive may hold identical copies, and
	// Wabbajack records any one of them as the source.
	for _, dest := range sortedKeys(expected) {
		src := expected[dest]
		af, ok := files[src]
		if !ok {
			continue
		}
		handled[src] = true
		in, installedThere := byDest[dest]
		if installedThere && ((in.Own && norm(in.ArchivePath) == src) || (af.Hash != "" && af.Hash == in.Hash)) {
			continue
		}
		e := Entry{Path: displayPath(dest, af.Path), ArchivePath: af.Path, Size: af.Size}
		if installedThere {
			e.Path = in.Path
			e.Detail = "the modlist has " + origin(in)
			out[Replaced] = append(out[Replaced], e)
			continue
		}
		out[Deleted] = append(out[Deleted], e)
	}

	// A replacement is reported once, as Replaced, not again as Added.
	if replaced := out[Replaced]; len(replaced) > 0 {
		skip := make(map[string]bool, len(replaced))
		for _, e := range replaced {
			skip[norm(e.Path)] = true
		}
		kept := out[Added][:0]
		for _, e := range out[Added] {
			if !skip[norm(e.Path)] {
				kept = append(kept, e)
			}
		}
		out[Added] = kept
	}

	// 3. Everything else in the archive was never meant to be installed.
	for _, f := range ar.Files {
		if handled[f.Lower] {
			continue
		}
		e := Entry{ArchivePath: f.Path, Size: f.Size, Detail: "outside the folder that gets installed"}
		if plan != nil {
			e.Detail = "not part of the chosen installer options"
			if rel, ok := ar.Rel(f.Lower); ok && strings.HasPrefix(rel, "fomod/") {
				e.Detail = "installer file"
			}
		}
		out[NotInstalled] = append(out[NotInstalled], e)
	}

	for _, s := range sectionInfo {
		entries := out[s.status]
		if len(entries) == 0 {
			continue
		}
		sort.Slice(entries, func(i, j int) bool {
			a, b := entries[i].Path, entries[j].Path
			if a == b {
				a, b = entries[i].ArchivePath, entries[j].ArchivePath
			}
			return strings.ToLower(a) < strings.ToLower(b)
		})
		res.Sections = append(res.Sections, Section{Status: s.status, Title: s.title, Help: s.help, Entries: entries})
	}
	return res
}

// dataFolder finds the archive folder that corresponds to the mod folder
// (often "", "Data/" or a wrapper folder named after the mod), as lower-case
// with a trailing slash. Wabbajack's recorded source paths tell us directly;
// without them, mimic Mod Organizer: unwrap a single top-level folder.
func dataFolder(installed []Installed, ar *fomod.Archive) string {
	votes := map[string]int{}
	for _, in := range installed {
		if !in.Own || in.ArchivePath == "" {
			continue
		}
		src, dest := norm(in.ArchivePath), norm(in.Path)
		if src == dest {
			votes[""]++
		} else if strings.HasSuffix(src, "/"+dest) {
			votes[src[:len(src)-len(dest)]]++
		}
	}
	best, bestVotes := "", 0
	for p, n := range votes {
		if n > bestVotes || (n == bestVotes && p < best) {
			best, bestVotes = p, n
		}
	}
	if bestVotes > 0 {
		return best
	}

	top := ""
	for _, f := range ar.Files {
		dir, _, nested := strings.Cut(f.Lower, "/")
		if !nested || (top != "" && dir != top) {
			return ""
		}
		top = dir
	}
	if top == "" {
		return ""
	}
	return top + "/"
}

func firstUnder(ar *fomod.Archive, prefix string) string {
	for _, f := range ar.Files {
		if strings.HasPrefix(f.Lower, prefix) {
			return f.Lower
		}
	}
	return ""
}

// origin describes where an installed file that isn't from the compared
// archive comes from.
func origin(in *Installed) string {
	switch in.Type {
	case wabbajack.InlineFile, wabbajack.RemappedInlineFile:
		return "a file added by the modlist author"
	case wabbajack.CreateBSA:
		return "a BSA built by the modlist"
	case wabbajack.MergedPatch:
		return "a merged patch built by the modlist"
	case wabbajack.TransformedTexture:
		return "a converted texture from " + in.ArchiveName
	}
	if in.ArchiveName != "" {
		return "a file from " + in.ArchiveName
	}
	return "a file generated by the modlist"
}

// displayPath shows a lower-case destination with the archive file's
// original-case name, '\' separated like the modlist's own paths.
func displayPath(dest, archivePath string) string {
	if name := path.Base(archivePath); strings.EqualFold(path.Base(dest), name) {
		dest = path.Join(path.Dir(dest), name)
	}
	return strings.ReplaceAll(dest, "/", `\`)
}

func norm(p string) string { return fomod.NormalizeInstalled(p) }

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

package web

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"scrolljack/internal/fomod"
	"scrolljack/internal/modcompare"
	"scrolljack/internal/patch"
	"scrolljack/internal/store"
	"scrolljack/internal/textdiff"
	"scrolljack/internal/wabbajack"
)

const maxDiffSize = 2 << 20

type patchResult struct {
	File        store.ModFile
	Token       string
	Name        string
	SourceOK    bool // uploaded file is the one the patch was made for
	SourceKnown bool
	OutputOK    bool // output matches the hash in the modlist
	OutputSize  int64
	Diff        []textdiff.Hunk
	DiffNote    string
}

// handlePatch applies a PatchedFromArchive patch to a file the user uploads
// and offers the result as a download, with a text diff when possible.
func (s *Server) handlePatch(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	mf, err := s.store.ModFile(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if mf.PatchID == "" {
		s.fail(w, r, errors.New("this file has no patch"))
		return
	}

	src := filepath.Join(s.tmpDir, randomID(8)+".src")
	defer os.Remove(src)
	if _, _, err := receiveUpload(r, src, nil); err != nil {
		s.fail(w, r, err)
		return
	}

	wj, release, err := s.openWabbajack(mf.ModlistID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer release()
	delta, _, err := wj.Entry(mf.PatchID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer delta.Close()

	token := randomID(12)
	out := filepath.Join(s.tmpDir, token+".out")
	res, err := patch.Apply(src, delta, out)
	if err != nil {
		os.Remove(out)
		s.fail(w, r, err)
		return
	}

	name := path.Base(strings.ReplaceAll(mf.Path, `\`, "/"))
	s.registerPatched(token, out, name)

	pr := patchResult{
		File:        mf,
		Token:       token,
		Name:        name,
		SourceKnown: mf.FromHash != "",
		SourceOK:    mf.FromHash == res.SourceHash,
		OutputOK:    mf.Hash == res.OutputHash,
		OutputSize:  res.OutputSize,
	}
	pr.Diff, pr.DiffNote = diffFiles(src, out)
	s.tmpl.fragment(w, "patch_result", pr)
}

func diffFiles(a, b string) ([]textdiff.Hunk, string) {
	ia, errA := os.Stat(a)
	ib, errB := os.Stat(b)
	if errA != nil || errB != nil {
		return nil, ""
	}
	if ia.Size() > maxDiffSize || ib.Size() > maxDiffSize {
		return nil, "Files are too large to show a diff."
	}
	da, _ := os.ReadFile(a)
	db, _ := os.ReadFile(b)
	if !isText(da) || !isText(db) {
		return nil, "Binary file: use a tool like xEdit (plugins) or NifSkope (meshes) to inspect the changes."
	}
	lines, ok := textdiff.Lines(string(da), string(db))
	if !ok {
		return nil, "The files differ too much to show a readable diff."
	}
	hunks := textdiff.Hunks(lines, 3)
	if len(hunks) == 0 || (len(hunks) == 1 && hunks[0].Lines == nil) {
		return nil, "No textual differences."
	}
	return hunks, ""
}

func (s *Server) registerPatched(token, file, name string) {
	s.patchedMu.Lock()
	defer s.patchedMu.Unlock()
	for k, p := range s.patched {
		if time.Since(p.created) > time.Hour {
			os.Remove(p.path)
			delete(s.patched, k)
		}
	}
	s.patched[token] = patchedFile{path: file, name: name, created: time.Now()}
}

func (s *Server) handlePatchedDownload(w http.ResponseWriter, r *http.Request) {
	s.patchedMu.Lock()
	p, ok := s.patched[r.PathValue("token")]
	s.patchedMu.Unlock()
	if !ok {
		http.Error(w, "This patched file has expired. Apply the patch again.", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Disposition", `attachment; filename="`+strings.ReplaceAll(p.name, `"`, "")+`"`)
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeFile(w, r, p.path)
}

type comparePage struct {
	Mod           store.Mod
	Fomod         *fomod.Result // nil when the archive has no installer
	Compare       *modcompare.Result
	UploadName    string
	MatchedName   string // modlist archive the upload matches, if any
	ComparedName  string // modlist archive whose installed files were compared
	ExpectedNames []string
	Elapsed       string
	Error         string
}

// handleCompare compares an uploaded mod archive with the files the modlist
// installs for the mod: what was deleted, replaced, modified or added, and,
// for FOMOD installers, which options were most likely chosen.
func (s *Server) handleCompare(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	mod, err := s.modFromPath(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	start := time.Now()

	tmp := filepath.Join(s.tmpDir, randomID(8)+".archive")
	defer os.Remove(tmp)
	h := wabbajack.Hasher()
	name, _, err := receiveUpload(r, tmp, h)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	uploadHash := wabbajack.EncodeHash(h.Sum64())

	page := comparePage{Mod: mod, UploadName: name}
	archives, err := s.store.ModArchives(ctx, mod.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	names := map[string]string{}
	matched := ""
	for _, a := range archives {
		names[a.Hash] = a.Name
		if a.Hash == uploadHash {
			page.MatchedName, matched = a.Name, a.Hash
		}
		if a.Kind != "GameFileSource" {
			page.ExpectedNames = append(page.ExpectedNames, a.Name)
		}
	}

	// Lists imported by older versions lack data the comparison relies on
	// (such as where each file came from inside its archive).
	if reindexed, err := s.ensureIndexed(ctx, mod.ModlistID); err != nil {
		log.Printf("compare: re-indexing %s: %v", mod.ModlistID, err)
	} else if reindexed {
		s.fail(w, r, errors.New("Scrolljack just updated this modlist's data. Reload the page and try again."))
		return
	}
	files, err := s.store.ModFiles(ctx, mod.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	sizes := make(map[int64]bool, len(files))
	for _, f := range files {
		sizes[f.Size] = true
	}

	cfg, ar, err := fomod.Scan(tmp, sizes)
	if err != nil {
		page.Error = err.Error()
		s.tmpl.fragment(w, "compare_result", page)
		return
	}
	own := ownArchive(files, ar, matched)
	page.ComparedName = names[own]
	isOwn := func(f store.ModFile) bool { return f.ArchiveHash != "" && (own == "" || f.ArchiveHash == own) }

	var plan map[string]string
	if cfg != nil {
		installed := make(map[string]fomod.Installed, len(files))
		for _, f := range files {
			in := fomod.Installed{Hash: f.Hash, Own: isOwn(f)}
			if in.Own && f.ArchivePath != "" {
				in.Src, _ = ar.Rel(f.ArchivePath)
			}
			installed[fomod.NormalizeInstalled(f.Path)] = in
		}
		page.Fomod = fomod.Detect(cfg, ar, installed, s.fileActive(ctx, mod.ModlistID))
		plan = page.Fomod.Plan
	}

	installed := make([]modcompare.Installed, 0, len(files))
	for _, f := range files {
		installed = append(installed, modcompare.Installed{
			Path: f.Path, Type: f.Type, Hash: f.Hash, Size: f.Size, Detail: f.Detail,
			ArchiveName: f.ArchiveName, ArchivePath: f.ArchivePath, Own: isOwn(f),
		})
	}
	page.Compare = modcompare.Compare(installed, ar, plan)

	// A file missing here may have been moved to another mod (a settings or
	// patch folder) rather than deleted.
	if deleted := page.Compare.DeletedPaths(); len(deleted) > 0 {
		found, err := s.store.FilesElsewhere(ctx, mod.ModlistID, mod.ID, deleted)
		if err != nil {
			log.Printf("compare: looking up moved files: %v", err)
		} else {
			elsewhere := make(map[string][]modcompare.Elsewhere, len(found))
			for p, hits := range found {
				key := fomod.NormalizeInstalled(p)
				for _, h := range hits {
					elsewhere[key] = append(elsewhere[key], modcompare.Elsewhere{Mod: h[0], Hash: h[1]})
				}
			}
			page.Compare.MarkMoved(elsewhere)
		}
	}
	page.Elapsed = since(start)
	s.tmpl.fragment(w, "compare_result", page)
}

// Masters shipped with the games; FOMODs often depend on them.
var officialMasters = map[string]bool{
	"skyrim.esm": true, "update.esm": true, "dawnguard.esm": true, "hearthfires.esm": true,
	"dragonborn.esm": true, "fallout4.esm": true, "dlcrobot.esm": true, "dlcworkshop01.esm": true,
	"dlccoast.esm": true, "dlcworkshop02.esm": true, "dlcworkshop03.esm": true, "dlcnukaworld.esm": true,
	"falloutnv.esm": true, "fallout3.esm": true, "oblivion.esm": true, "morrowind.esm": true,
	"starfield.esm": true,
}

func (s *Server) fileActive(ctx context.Context, modlistID string) func(string) bool {
	cache := map[string]bool{}
	return func(file string) bool {
		key := strings.ToLower(strings.ReplaceAll(file, "/", `\`))
		if v, ok := cache[key]; ok {
			return v
		}
		v := officialMasters[key]
		if !v {
			v, _ = s.store.FileExists(ctx, modlistID, key)
		}
		cache[key] = v
		return v
	}
}

// ownArchive picks which of the mod's archives the uploaded one stands for:
// the exact match if there is one, otherwise the archive whose recorded
// source paths best agree with the upload's contents (e.g. a newer version).
// "" means it can't tell, and every archive-sourced file is compared.
func ownArchive(files []store.ModFile, ar *fomod.Archive, matched string) string {
	if matched != "" {
		return matched
	}
	inArchive := make(map[string]bool, len(ar.Paths))
	for _, p := range ar.Paths {
		inArchive[p] = true
	}
	hits := map[string]int{}
	for _, f := range files {
		if f.ArchiveHash == "" {
			continue
		}
		hits[f.ArchiveHash] += 0
		if rel, ok := ar.Rel(f.ArchivePath); ok && inArchive[rel] {
			hits[f.ArchiveHash]++
		}
	}
	best, bestHits := "", 0
	for h, n := range hits {
		if n > bestHits || (n == bestHits && h < best) {
			best, bestHits = h, n
		}
	}
	if bestHits == 0 && len(hits) != 1 {
		return ""
	}
	return best
}

// ensureIndexed re-indexes a modlist imported by an older Scrolljack from
// its stored .wabbajack file, so it gets everything the current import
// derives. It reports whether it did, since mod and file ids change.
func (s *Server) ensureIndexed(ctx context.Context, modlistID string) (bool, error) {
	if v, err := s.store.IndexVersion(ctx, modlistID); err != nil || v >= store.IndexVersion {
		return false, err
	}
	s.importMu.Lock()
	defer s.importMu.Unlock()
	if v, err := s.store.IndexVersion(ctx, modlistID); err != nil || v >= store.IndexVersion {
		return false, err
	}
	start := time.Now()
	f, release, err := s.openWabbajack(modlistID)
	if err != nil {
		return false, err
	}
	defer release()
	ml, err := f.Modlist()
	if err != nil {
		return false, err
	}
	idx, err := wabbajack.BuildIndex(ml, func(id string) ([]byte, error) { return f.ReadEntry(id, 64<<20) })
	if err != nil {
		return false, err
	}
	if err := s.store.Reindex(ctx, modlistID, idx); err != nil {
		return false, err
	}
	log.Printf("re-indexed %s (%s) in %s", ml.Name, modlistID, since(start))
	return true, nil
}

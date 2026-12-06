package web

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"scrolljack/internal/fomod"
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

	wj, err := s.wabbajackFile(mf.ModlistID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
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

type fomodPage struct {
	Mod           store.Mod
	Result        *fomod.Result
	UploadName    string
	MatchedName   string // modlist archive the upload matches, if any
	ExpectedNames []string
	Elapsed       string
	Error         string
}

// handleFomod scans an uploaded mod archive and infers its FOMOD choices
// from the files the modlist installs for this mod.
func (s *Server) handleFomod(w http.ResponseWriter, r *http.Request) {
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

	page := fomodPage{Mod: mod, UploadName: name}
	archives, err := s.store.ModArchives(ctx, mod.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	for _, a := range archives {
		if a.Hash == uploadHash {
			page.MatchedName = a.Name
		}
		if a.Kind != "GameFileSource" {
			page.ExpectedNames = append(page.ExpectedNames, a.Name)
		}
	}

	files, err := s.store.ModFiles(ctx, mod.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	installed := make(map[string]string, len(files))
	sizes := make(map[int64]bool, len(files))
	for _, f := range files {
		installed[fomod.NormalizeInstalled(f.Path)] = f.Hash
		sizes[f.Size] = true
	}

	cfg, ar, err := fomod.Scan(tmp, sizes)
	if err != nil {
		page.Error = err.Error()
		s.tmpl.fragment(w, "fomod_result", page)
		return
	}
	page.Result = fomod.Detect(cfg, ar, installed, s.fileActive(ctx, mod.ModlistID))
	page.Elapsed = since(start)
	s.tmpl.fragment(w, "fomod_result", page)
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

package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"scrolljack/internal/store"
	"scrolljack/internal/wabbajack"
)

func (s *Server) handleLibrary(w http.ResponseWriter, r *http.Request) {
	lists, err := s.store.Modlists(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	folders, err := s.store.Folders(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.tmpl.page(w, "library", map[string]any{"Title": "Library", "Modlists": lists, "Folders": folders,
		"SyncJob": s.syncFolders(r.Context())})
}

// receiveUpload streams the first file part of a multipart request to dst.
// If h is non-nil the content is hashed while it is written.
func receiveUpload(r *http.Request, dst string, h io.Writer) (name string, size int64, err error) {
	mr, err := r.MultipartReader()
	if err != nil {
		return "", 0, fmt.Errorf("expected a file upload: %w", err)
	}
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			return "", 0, errors.New("no file was uploaded")
		}
		if err != nil {
			return "", 0, err
		}
		if part.FileName() == "" {
			part.Close()
			continue
		}
		name = filepath.Base(part.FileName())
		size, err = writeFile(dst, part, h)
		part.Close()
		return name, size, err
	}
}

func writeFile(dst string, src io.Reader, h io.Writer) (int64, error) {
	f, err := os.Create(dst)
	if err != nil {
		return 0, err
	}
	var w io.Writer = f
	if h != nil {
		w = io.MultiWriter(f, h)
	}
	n, err := io.Copy(w, src)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(dst)
	}
	return n, err
}

func (s *Server) handleImport(w http.ResponseWriter, r *http.Request) {
	id := randomID(8)
	part := s.listPath(id) + ".part"
	name, size, err := receiveUpload(r, part, nil)
	if err != nil {
		http.Error(w, "Upload failed: "+err.Error(), http.StatusBadRequest)
		return
	}
	jobID, j := s.jobs.create()
	j.log(fmt.Sprintf("Received %s (%s)", name, humanSize(size)))
	go s.runImport(j, id, part, strings.TrimSuffix(name, filepath.Ext(name)))
	writeJSON(w, map[string]string{"job": jobID})
}

func (s *Server) runImport(j *job, id, part, sourceName string) {
	if !s.importMu.TryLock() {
		j.log("Waiting for another import to finish…")
		s.importMu.Lock()
	}
	defer s.importMu.Unlock()

	start := time.Now()
	fail := func(err error) {
		os.Remove(part)
		log.Printf("import %s: %v", sourceName, err)
		j.finish("", true, fmt.Sprintf("Failed while %v", err))
	}

	ml, idx, err := indexFile(j, part)
	if err != nil {
		fail(err)
		return
	}
	ctx := context.Background()
	if err := s.store.Import(ctx, id, sourceName, store.Source{}, ml, idx); err != nil {
		fail(fmt.Errorf("saving to the library: %w", err))
		return
	}
	if err := os.Rename(part, s.listPath(id)); err != nil {
		s.store.DeleteModlist(ctx, id)
		fail(fmt.Errorf("storing the file: %w", err))
		return
	}
	j.finish(id, false, fmt.Sprintf("Imported %s in %s", ml.Name, since(start)))
}

// indexFile reads and indexes a .wabbajack file, logging progress to j.
func indexFile(j *job, path string) (*wabbajack.Modlist, *wabbajack.Index, error) {
	start := time.Now()
	j.log("Reading modlist definition…")
	f, err := wabbajack.Open(path)
	if err != nil {
		return nil, nil, fmt.Errorf("opening the file: %w", err)
	}
	defer f.Close()
	ml, err := f.Modlist()
	if err != nil {
		return nil, nil, fmt.Errorf("reading the modlist: %w", err)
	}
	j.log(fmt.Sprintf("%s %s by %s: %d archives, %d install directives (%s)",
		ml.Name, ml.Version, nonEmpty(ml.Author, "unknown author"), len(ml.Archives), len(ml.Directives), since(start)))

	t := time.Now()
	idx, err := wabbajack.BuildIndex(ml, func(id string) ([]byte, error) { return f.ReadEntry(id, 64<<20) })
	if err != nil {
		return nil, nil, fmt.Errorf("indexing the modlist: %w", err)
	}
	mods := 0
	for _, m := range idx.Mods {
		if m.Kind == wabbajack.KindMod {
			mods++
		}
	}
	j.log(fmt.Sprintf("Found %s, %s, %s (%s)", countOf(len(idx.Profiles), "profile"), countOf(mods, "mod"),
		countOf(len(idx.Mods)-mods, "other folder"), since(t)))
	j.log("Saving to library…")
	return ml, idx, nil
}

func (s *Server) handleImportEvents(w http.ResponseWriter, r *http.Request) {
	j := s.jobs.get(r.PathValue("job"))
	if j == nil {
		http.NotFound(w, r)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")

	from := 0
	for {
		lines, done, failed, resultID, changed := j.snapshot(from)
		for _, l := range lines {
			data, _ := json.Marshal(l)
			fmt.Fprintf(w, "event: log\ndata: %s\n\n", data)
		}
		from += len(lines)
		if done {
			data, _ := json.Marshal(map[string]any{"id": resultID, "failed": failed})
			fmt.Fprintf(w, "event: done\ndata: %s\n\n", data)
			flusher.Flush()
			return
		}
		flusher.Flush()
		select {
		case <-changed:
		case <-r.Context().Done():
			return
		case <-time.After(15 * time.Second):
			fmt.Fprint(w, ": ping\n\n")
		}
	}
}

type modlistPage struct {
	Title        string
	Modlist      store.Modlist
	Profiles     []store.Profile
	Profile      store.Profile
	ProfileFiles []store.ProfileFile
	Groups       []store.Group
	Roots        []store.Mod
	ModCount     int
	EnabledCount int
	Links        []link
}

func (s *Server) handleModlist(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if s.sourceChanged(ctx, r.PathValue("id")) {
		http.Redirect(w, r, "/", http.StatusSeeOther) // the library refreshes it
		return
	}
	if _, err := s.ensureIndexed(ctx, r.PathValue("id")); err != nil && !isNotFound(err) {
		log.Printf("re-indexing %s: %v", r.PathValue("id"), err)
	}
	ml, err := s.store.Modlist(ctx, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p := modlistPage{Title: ml.Name, Modlist: ml}
	if p.Profiles, err = s.store.Profiles(ctx, ml.ID); err != nil {
		s.fail(w, r, err)
		return
	}
	if len(p.Profiles) > 0 {
		p.Profile = p.Profiles[0]
		if want, err := strconv.ParseInt(r.URL.Query().Get("profile"), 10, 64); err == nil {
			for _, pr := range p.Profiles {
				if pr.ID == want {
					p.Profile = pr
				}
			}
		}
		if p.ProfileFiles, err = s.store.ProfileFiles(ctx, p.Profile.ID); err != nil {
			s.fail(w, r, err)
			return
		}
		if p.Groups, err = s.store.ProfileGroups(ctx, p.Profile.ID); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if p.Roots, err = s.store.RootFolders(ctx, ml.ID); err != nil {
		s.fail(w, r, err)
		return
	}
	for _, g := range p.Groups {
		p.ModCount += len(g.Mods)
		p.EnabledCount += g.Enabled
	}
	if safeURL(ml.Website) {
		p.Links = append(p.Links, link{"Website", ml.Website})
	}
	if safeURL(ml.Readme) {
		p.Links = append(p.Links, link{"Readme", ml.Readme})
	}
	s.tmpl.page(w, "modlist", p)
}

func (s *Server) handleModlistImage(w http.ResponseWriter, r *http.Request) {
	ml, err := s.store.Modlist(r.Context(), r.PathValue("id"))
	if err != nil || ml.Image == "" {
		http.NotFound(w, r)
		return
	}
	f, release, err := s.openWabbajack(ml.ID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	data, err := f.ReadEntry(ml.Image, 32<<20)
	release()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	ct := http.DetectContentType(data)
	if !strings.HasPrefix(ct, "image/") {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "private, max-age=86400")
	w.Write(data)
}

func (s *Server) handleDeleteModlist(w http.ResponseWriter, r *http.Request) {
	ml, err := s.store.Modlist(r.Context(), r.PathValue("id"))
	if err == nil && ml.SourcePath != "" {
		err = fmt.Errorf("%s is read from its folder. Delete or move the file there, or remove the folder from the library.", ml.SourcePath)
	}
	if err == nil {
		err = s.deleteModlist(r.Context(), ml.ID)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleMod(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	mod, err := s.modFromPath(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	archives, err := s.store.ModArchives(ctx, mod.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var own []archiveView
	var shared []store.Archive
	var sharedFiles int
	var sharedBytes int64
	for _, a := range archives {
		if a.Home {
			own = append(own, archiveView{Archive: a})
		} else {
			shared = append(shared, a)
			sharedFiles += a.Files
			sharedBytes += a.Bytes
		}
	}
	markOlderVersions(own)
	s.tmpl.fragment(w, "mod", map[string]any{"Mod": mod, "Archives": own, "Shared": shared,
		"SharedFiles": sharedFiles, "SharedBytes": sharedBytes})
}

const fileListLimit = 2000

func (s *Server) handleModFiles(w http.ResponseWriter, r *http.Request) {
	mod, err := s.modFromPath(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	files, err := s.store.ModFiles(r.Context(), mod.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// Archives the mod borrows identical files from, with the mod each
	// belongs to.
	archives, err := s.store.ModArchives(r.Context(), mod.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	borrowed := map[string]string{}
	for _, a := range archives {
		if !a.Home {
			borrowed[a.Hash] = a.HomeMod
		}
	}
	hidden := 0
	if len(files) > fileListLimit && r.URL.Query().Get("all") == "" {
		hidden = len(files) - fileListLimit
		files = files[:fileListLimit]
	}
	s.tmpl.fragment(w, "files", map[string]any{"Mod": mod, "Files": files, "Hidden": hidden, "Borrowed": borrowed})
}

func (s *Server) modFromPath(r *http.Request) (store.Mod, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return store.Mod{}, store.ErrNotFound
	}
	return s.store.Mod(r.Context(), id)
}

func (s *Server) handleFileDownload(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	mf, err := s.store.ModFile(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	entry := mf.DataID
	name := path.Base(strings.ReplaceAll(mf.Path, `\`, "/"))
	if r.URL.Query().Get("patch") != "" {
		entry, name = mf.PatchID, name+".octodiff"
	}
	if entry == "" {
		http.Error(w, "This file is not stored inside the .wabbajack file.", http.StatusNotFound)
		return
	}
	s.serveEntry(w, r, mf.ModlistID, entry, name)
}

func (s *Server) handleProfileFile(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	pf, err := s.store.ProfileFile(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.serveEntry(w, r, pf.ModlistID, pf.DataID, path.Base(strings.ReplaceAll(pf.Name, `\`, "/")))
}

const maxPreview = 4 << 20

// serveEntry sends an inline data entry. With ?view=1 text files are shown in
// the browser; everything else is downloaded.
func (s *Server) serveEntry(w http.ResponseWriter, r *http.Request, modlistID, entry, name string) {
	f, release, err := s.openWabbajack(modlistID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer release()
	rc, size, err := f.Entry(entry)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer rc.Close()

	if r.URL.Query().Get("view") != "" && size <= maxPreview {
		data, err := io.ReadAll(rc)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if isText(data) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Header().Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": name}))
			w.Write(data)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
		w.Write(data)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	io.Copy(w, rc)
}

func isText(data []byte) bool {
	if !utf8.Valid(data) {
		return false
	}
	for _, b := range data[:min(len(data), 8192)] {
		if b == 0 {
			return false
		}
	}
	return true
}

// fail renders an error appropriate for the request (page or fragment).
func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	status := http.StatusInternalServerError
	msg := err.Error()
	if isNotFound(err) {
		status, msg = http.StatusNotFound, "Not found. It may have been deleted."
	} else {
		log.Printf("%s %s: %v", r.Method, r.URL.Path, err)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if r.Header.Get("X-Requested-With") != "" {
		s.tmpl.fragment(w, "error", msg)
		return
	}
	s.tmpl.page(w, "error", map[string]any{"Title": "Error", "Message": msg})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func since(t time.Time) string {
	d := time.Since(t)
	if d < time.Second {
		return d.Round(time.Millisecond).String()
	}
	return d.Round(100 * time.Millisecond).String()
}

func nonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

func countOf(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}

type archiveView struct {
	store.Archive
	Newer string // name of a newer version of the same file this mod also uses
}

// markOlderVersions flags archives that are older versions of the same
// Nexus file as another archive in the list. Nexus names downloads
// "<name>-<mod id>-<version>-<timestamp>"; the same name and mod id with a
// higher file id is a newer upload. Modlists keep old versions when another
// mod (often a patcher's output) was built from them.
func markOlderVersions(archives []archiveView) {
	key := func(a store.Archive) string {
		if a.Kind != "Nexus" || a.NexusModID == 0 {
			return ""
		}
		name := strings.ToLower(a.Name)
		if i := strings.Index(name, fmt.Sprintf("-%d-", a.NexusModID)); i > 0 {
			name = name[:i]
		}
		return fmt.Sprintf("%s/%d/%s", strings.ToLower(a.NexusGame), a.NexusModID, name)
	}
	newest := map[string]int{}
	for i, a := range archives {
		k := key(a.Archive)
		if k == "" {
			continue
		}
		if j, ok := newest[k]; !ok || a.NexusFileID > archives[j].NexusFileID {
			newest[k] = i
		}
	}
	for i, a := range archives {
		if j, ok := newest[key(a.Archive)]; ok && j != i {
			archives[i].Newer = archives[j].Name
		}
	}
}

package web

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"scrolljack/internal/store"
	"scrolljack/internal/wabbajack"
)

// Linked folders: their .wabbajack files are read in place instead of being
// copied into the library. The library follows the folder: new files are
// imported, changed files (Wabbajack overwrites a list when it updates) are
// re-imported, and lists whose file is gone are removed.

var errSourceChanged = errors.New("This modlist's .wabbajack file has changed or been removed. Go back to the library to refresh it.")

// openWabbajack opens a modlist's .wabbajack file. Call release when done.
func (s *Server) openWabbajack(id string) (f *wabbajack.File, release func(), err error) {
	src, err := s.store.Source(context.Background(), id)
	if err != nil {
		return nil, nil, err
	}
	if src.Path == "" {
		f, err := s.wabbajackFile(id)
		return f, func() {}, err
	}
	// Linked files are opened per use rather than cached: an open handle on
	// Windows would stop Wabbajack from replacing the file on an update.
	if cur, ok := statSource(src.Path); !ok || cur != src {
		return nil, nil, errSourceChanged
	}
	if f, err = wabbajack.Open(src.Path); err != nil {
		return nil, nil, err
	}
	return f, func() { f.Close() }, nil
}

// statSource reports the size and modification time of a .wabbajack file.
func statSource(path string) (store.Source, bool) {
	fi, err := os.Stat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return store.Source{}, false
	}
	return store.Source{Path: path, Size: fi.Size(), ModTime: fi.ModTime().UnixNano()}, true
}

// sourceChanged reports whether a linked modlist's file differs from the
// version in the library and a refresh should be attempted.
func (s *Server) sourceChanged(ctx context.Context, id string) bool {
	src, err := s.store.Source(ctx, id)
	if err != nil || src.Path == "" {
		return false
	}
	cur, ok := statSource(src.Path)
	if !ok {
		// Gone, unless its whole folder is unreachable (an unplugged drive).
		_, err := os.Stat(filepath.Dir(src.Path))
		return err == nil
	}
	return cur != src && !s.failedBefore(cur)
}

type syncPlan struct {
	add    []string       // new files
	update []store.Linked // changed files
	remove []store.Linked // gone files, or their folder was removed
}

func (p syncPlan) empty() bool { return len(p.add)+len(p.update)+len(p.remove) == 0 }

// planSync compares the linked folders with the library. A folder that can't
// be read (an unplugged drive) keeps its lists. Call with syncMu held.
func (s *Server) planSync(ctx context.Context) (syncPlan, error) {
	var plan syncPlan
	folders, err := s.store.Folders(ctx)
	if err != nil {
		return plan, err
	}
	linked, err := s.store.LinkedModlists(ctx)
	if err != nil {
		return plan, err
	}
	listed, readable, seen := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, dir := range folders {
		listed[dir] = true
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		readable[dir] = true
		for _, e := range entries {
			if e.IsDir() || !strings.EqualFold(filepath.Ext(e.Name()), ".wabbajack") {
				continue
			}
			src, ok := statSource(filepath.Join(dir, e.Name()))
			if !ok {
				continue
			}
			seen[src.Path] = true
			l, known := linked[src.Path]
			switch {
			case known && l.Source == src, s.syncFailed[src.Path] == src:
			case known:
				plan.update = append(plan.update, l)
			default:
				plan.add = append(plan.add, src.Path)
			}
		}
	}
	for p, l := range linked {
		dir := filepath.Dir(p)
		if !seen[p] && (readable[dir] || !listed[dir]) {
			plan.remove = append(plan.remove, l)
		}
	}
	return plan, nil
}

// syncFolders starts bringing the library in line with the linked folders.
// It returns the id of the job doing so, or "" when there is nothing to do.
func (s *Server) syncFolders(ctx context.Context) string {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	if j := s.jobs.get(s.syncJob); j != nil && !j.isDone() {
		return s.syncJob
	}
	plan, err := s.planSync(ctx)
	if err != nil {
		log.Printf("checking folders: %v", err)
		return ""
	}
	if plan.empty() {
		return ""
	}
	id, j := s.jobs.create()
	s.syncJob = id
	go s.runSync(j, plan)
	return id
}

func (s *Server) runSync(j *job, plan syncPlan) {
	if !s.importMu.TryLock() {
		j.log("Waiting for another import to finish…")
		s.importMu.Lock()
	}
	defer s.importMu.Unlock()

	ctx := context.Background()
	start := time.Now()
	failed := 0
	for _, l := range plan.remove {
		if err := s.deleteModlist(ctx, l.ID); err != nil && !isNotFound(err) {
			failed++
			j.log(fmt.Sprintf("Failed to remove %s: %v", filepath.Base(l.Path), err))
			continue
		}
		j.log(fmt.Sprintf("Removed %s (no longer in its folder)", filepath.Base(l.Path)))
	}
	for _, p := range plan.add {
		j.log("Found " + p)
		if err := s.importLinked(ctx, j, p, ""); err != nil {
			failed++
		}
	}
	for _, l := range plan.update {
		j.log(fmt.Sprintf("%s has changed, re-importing", l.Path))
		if err := s.importLinked(ctx, j, l.Path, l.ID); err != nil {
			failed++
		}
	}
	done := len(plan.add) + len(plan.update) + len(plan.remove) - failed
	msg := fmt.Sprintf("Library updated from folders in %s", since(start))
	if failed > 0 {
		msg = fmt.Sprintf("Updated %d, failed %d. Fix or remove the failed files to retry.", done, failed)
	}
	j.finish("", failed > 0, msg)
}

// importLinked imports a .wabbajack file in place, as a new modlist or
// replacing the modlist with id existing. A file that fails isn't retried
// until it changes.
func (s *Server) importLinked(ctx context.Context, j *job, path, existing string) error {
	src, ok := statSource(path)
	if !ok {
		j.log(path + " has disappeared")
		return os.ErrNotExist
	}
	name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	ml, idx, err := indexFile(j, path)
	if err == nil {
		if existing == "" {
			err = s.store.Import(ctx, randomID(8), name, src, ml, idx)
		} else {
			err = s.store.Replace(ctx, existing, name, src, ml, idx)
		}
	}
	if err != nil {
		log.Printf("import %s: %v", path, err)
		j.log(fmt.Sprintf("Failed while %v", err))
		s.syncMu.Lock()
		s.syncFailed[path] = src
		s.syncMu.Unlock()
		return err
	}
	j.log(fmt.Sprintf("Imported %s", nonEmpty(ml.Name, name)))
	return nil
}

func (s *Server) failedBefore(src store.Source) bool {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	return s.syncFailed[src.Path] == src
}

// handlePickFolder adds a folder chosen in a native dialog.
func (s *Server) handlePickFolder(w http.ResponseWriter, r *http.Request) {
	if !s.pickMu.TryLock() {
		s.fail(w, r, errors.New("A folder dialog is already open. It may be behind your browser window."))
		return
	}
	dir, err := s.pickFolder(r.Context())
	s.pickMu.Unlock()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if dir == "" { // cancelled
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	s.addFolder(w, r, dir)
}

// handleAddFolder adds a typed folder path, for systems without a dialog.
func (s *Server) handleAddFolder(w http.ResponseWriter, r *http.Request) {
	// Explorer's "Copy as path" wraps the path in quotes.
	s.addFolder(w, r, strings.Trim(strings.TrimSpace(r.FormValue("path")), `"`))
}

func (s *Server) addFolder(w http.ResponseWriter, r *http.Request, dir string) {
	if !filepath.IsAbs(dir) {
		s.fail(w, r, fmt.Errorf("%q is not a full folder path, such as C:\\Wabbajack\\downloaded_mod_lists", dir))
		return
	}
	dir = filepath.Clean(dir)
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		s.fail(w, r, fmt.Errorf("%s is not a folder", dir))
		return
	}
	if err := s.store.AddFolder(r.Context(), dir); err != nil {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther) // the library imports its files
}

func (s *Server) handleRemoveFolder(w http.ResponseWriter, r *http.Request) {
	if err := s.store.RemoveFolder(r.Context(), r.FormValue("path")); err != nil {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther) // the library removes its lists
}

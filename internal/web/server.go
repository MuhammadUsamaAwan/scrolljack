// Package web serves Scrolljack's browser UI on localhost.
package web

import (
	"context"
	"embed"
	"errors"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"scrolljack/internal/store"
	"scrolljack/internal/wabbajack"
)

//go:embed templates static
var assets embed.FS

type Server struct {
	store   *store.Store
	dataDir string
	listDir string
	tmpDir  string
	tmpl    *templates
	jobs    *jobs
	quit    func()

	importMu sync.Mutex // imports write a lot; run one at a time

	syncMu     sync.Mutex
	syncJob    string                  // the running or last folder sync
	syncFailed map[string]store.Source // linked files that failed to import, by path

	pickMu     sync.Mutex // one folder dialog at a time
	pickFolder func(context.Context) (string, error)

	filesMu sync.Mutex
	files   map[string]*wabbajack.File

	patchedMu sync.Mutex
	patched   map[string]patchedFile
}

type patchedFile struct {
	path    string
	name    string
	created time.Time
}

// New prepares the data directory and database.
func New(dataDir string, quit func()) (*Server, error) {
	s := &Server{
		dataDir: dataDir,
		listDir: filepath.Join(dataDir, "lists"),
		tmpDir:  filepath.Join(dataDir, "tmp"),
		jobs:    newJobs(),
		quit:    quit,
		files:   map[string]*wabbajack.File{},
		patched: map[string]patchedFile{},

		syncFailed: map[string]store.Source{},
		pickFolder: pickFolder,
	}
	os.RemoveAll(s.tmpDir) // leftovers from a previous run
	for _, d := range []string{s.listDir, s.tmpDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, err
		}
	}
	st, err := store.Open(filepath.Join(dataDir, "library.db"))
	if err != nil {
		return nil, err
	}
	s.store = st
	if s.tmpl, err = parseTemplates(); err != nil {
		st.Close()
		return nil, err
	}
	s.cleanOrphans()
	return s, nil
}

func (s *Server) Close() {
	s.filesMu.Lock()
	for _, f := range s.files {
		f.Close()
	}
	s.files = map[string]*wabbajack.File{}
	s.filesMu.Unlock()
	s.store.Close()
	os.RemoveAll(s.tmpDir)
}

// cleanOrphans removes stored .wabbajack files whose import never finished.
func (s *Server) cleanOrphans() {
	ids, err := s.store.ModlistIDs(context.Background())
	if err != nil {
		return
	}
	entries, _ := os.ReadDir(s.listDir)
	for _, e := range entries {
		id := strings.TrimSuffix(e.Name(), ".wabbajack")
		if !ids[id] {
			os.Remove(filepath.Join(s.listDir, e.Name()))
		}
	}
}

func (s *Server) Handler(addr string) http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(assets, "static")
	mux.Handle("GET /static/", http.StripPrefix("/static/", cacheFor(http.FileServerFS(static))))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("scrolljack")) })

	mux.HandleFunc("GET /{$}", s.handleLibrary)
	mux.HandleFunc("POST /import", s.handleImport)
	mux.HandleFunc("GET /import/{job}/events", s.handleImportEvents)
	mux.HandleFunc("POST /folders", s.handleAddFolder)
	mux.HandleFunc("POST /folders/pick", s.handlePickFolder)
	mux.HandleFunc("POST /folders/remove", s.handleRemoveFolder)
	mux.HandleFunc("GET /modlists/{id}", s.handleModlist)
	mux.HandleFunc("GET /modlists/{id}/image", s.handleModlistImage)
	mux.HandleFunc("GET /modlists/{id}/guide.md", s.handleExportMarkdown)
	mux.HandleFunc("POST /modlists/{id}/delete", s.handleDeleteModlist)
	mux.HandleFunc("GET /mods/{id}", s.handleMod)
	mux.HandleFunc("GET /mods/{id}/files", s.handleModFiles)
	mux.HandleFunc("POST /mods/{id}/compare", s.handleCompare)
	mux.HandleFunc("GET /files/{id}", s.handleFileDownload)
	mux.HandleFunc("POST /files/{id}/patch", s.handlePatch)
	mux.HandleFunc("GET /patched/{token}", s.handlePatchedDownload)
	mux.HandleFunc("GET /profile-files/{id}", s.handleProfileFile)
	mux.HandleFunc("POST /quit", s.handleQuit)

	return guard(addr, logRequests(mux))
}

// guard protects the local server from other websites: DNS rebinding (Host
// check) and cross-site form posts (Origin / Sec-Fetch-Site check).
func guard(addr string, next http.Handler) http.Handler {
	_, port, _ := net.SplitHostPort(addr)
	allowed := map[string]bool{
		"127.0.0.1:" + port: true,
		"localhost:" + port: true,
		"[::1]:" + port:     true,
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !allowed[r.Host] {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !sameOrigin(r) {
			http.Error(w, "cross-origin request blocked", http.StatusForbidden)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		// same-origin keeps the real Origin on our own form posts (with
		// no-referrer, browsers send "Origin: null") while still sending no
		// referrer to external links.
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("X-Frame-Options", "DENY")
		next.ServeHTTP(w, r)
	})
}

// sameOrigin reports whether a state-changing request comes from our own
// pages. Browsers send Sec-Fetch-Site, which pages can't forge; without it
// (older browsers, scripts like curl) fall back to the Origin header.
func sameOrigin(r *http.Request) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "same-origin", "none":
		return true
	case "":
		origin := r.Header.Get("Origin")
		return origin == "" || origin == "http://"+r.Host
	default: // same-site, cross-site
		return false
	}
}

func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		if d := time.Since(start); d > 500*time.Millisecond {
			log.Printf("%s %s took %s", r.Method, r.URL.Path, d.Round(time.Millisecond))
		}
	})
}

// cacheFor lets browsers keep fingerprinted assets (?v=...) forever; a new
// build changes the fingerprint. Anything else is revalidated every time so
// an upgrade never runs with stale JavaScript or CSS.
func cacheFor(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("v") != "" {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		next.ServeHTTP(w, r)
	})
}

// wabbajackFile returns the cached, opened .wabbajack archive of an uploaded
// modlist. Use openWabbajack, which also handles linked modlists.
func (s *Server) wabbajackFile(id string) (*wabbajack.File, error) {
	s.filesMu.Lock()
	defer s.filesMu.Unlock()
	if f, ok := s.files[id]; ok {
		return f, nil
	}
	f, err := wabbajack.Open(s.listPath(id))
	if err != nil {
		return nil, err
	}
	s.files[id] = f
	return f, nil
}

func (s *Server) closeWabbajackFile(id string) {
	s.filesMu.Lock()
	defer s.filesMu.Unlock()
	if f, ok := s.files[id]; ok {
		f.Close()
		delete(s.files, id)
	}
}

// deleteModlist removes a modlist and, for an uploaded one, its stored copy.
func (s *Server) deleteModlist(ctx context.Context, id string) error {
	if err := s.store.DeleteModlist(ctx, id); err != nil {
		return err
	}
	s.closeWabbajackFile(id)
	if err := os.Remove(s.listPath(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("delete %s: %v", id, err)
	}
	return nil
}

func (s *Server) listPath(id string) string {
	return filepath.Join(s.listDir, filepath.Base(id)+".wabbajack")
}

func (s *Server) handleQuit(w http.ResponseWriter, r *http.Request) {
	s.tmpl.page(w, "bye", map[string]any{"Title": "Stopped"})
	go func() {
		time.Sleep(200 * time.Millisecond)
		s.quit()
	}()
}

func isNotFound(err error) bool {
	return errors.Is(err, store.ErrNotFound) || wabbajack.IsNotFound(err) || errors.Is(err, os.ErrNotExist)
}

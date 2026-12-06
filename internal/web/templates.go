package web

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"path"
	"strings"
	"sync"
	"unicode"

	"scrolljack/internal/wabbajack"
)

type templates struct {
	pages     map[string]*template.Template
	fragments *template.Template
}

var funcs = template.FuncMap{
	"size":        humanSize,
	"title":       pascalToTitle,
	"nexusDomain": wabbajack.NexusDomain,
	"pct":         func(f float64) string { return fmt.Sprintf("%.0f%%", f*100) },
	"plural":      countOf,
	"base":        func(p string) string { return path.Base(strings.ReplaceAll(p, `\`, "/")) },
	"lower":       strings.ToLower,
	"date": func(s string) string {
		if len(s) >= 10 {
			return s[:10]
		}
		return s
	},
	"fileTypeLabel": fileTypeLabel,
	"asset":         assetURL,
}

var (
	assetVersionsOnce sync.Once
	assetVersions     map[string]string
)

// assetURL returns a static file's URL with a content fingerprint.
func assetURL(name string) string {
	assetVersionsOnce.Do(func() {
		assetVersions = map[string]string{}
		entries, _ := fs.ReadDir(assets, "static")
		for _, e := range entries {
			data, err := fs.ReadFile(assets, "static/"+e.Name())
			if err == nil {
				sum := sha256.Sum256(data)
				assetVersions[e.Name()] = hex.EncodeToString(sum[:6])
			}
		}
	})
	return "/static/" + name + "?v=" + assetVersions[name]
}

func parseTemplates() (*templates, error) {
	t := &templates{pages: map[string]*template.Template{}}
	var err error
	t.fragments, err = template.New("").Funcs(funcs).ParseFS(assets, "templates/fragments/*.html")
	if err != nil {
		return nil, err
	}
	pages, err := fs.Glob(assets, "templates/pages/*.html")
	if err != nil {
		return nil, err
	}
	for _, p := range pages {
		tp, err := t.fragments.Clone()
		if err != nil {
			return nil, err
		}
		tp, err = tp.ParseFS(assets, "templates/layout.html", p)
		if err != nil {
			return nil, err
		}
		t.pages[strings.TrimSuffix(path.Base(p), ".html")] = tp
	}
	return t, nil
}

// page renders a full page inside the layout.
func (t *templates) page(w http.ResponseWriter, name string, data any) {
	t.exec(w, t.pages[name], "layout", data)
}

// fragment renders a partial used by in-page requests.
func (t *templates) fragment(w http.ResponseWriter, name string, data any) {
	t.exec(w, t.fragments, name, data)
}

func (t *templates) exec(w http.ResponseWriter, tp *template.Template, name string, data any) {
	var buf bytes.Buffer
	if tp == nil {
		http.Error(w, "unknown template", http.StatusInternalServerError)
		return
	}
	if err := tp.ExecuteTemplate(&buf, name, data); err != nil {
		log.Printf("template %s: %v", name, err)
		http.Error(w, "template error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	buf.WriteTo(w)
}

func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

// pascalToTitle turns "SkyrimSpecialEdition" into "Skyrim Special Edition".
func pascalToTitle(s string) string {
	var b strings.Builder
	rs := []rune(s)
	for i, r := range rs {
		if i > 0 && unicode.IsUpper(r) && (unicode.IsLower(rs[i-1]) || (i+1 < len(rs) && unicode.IsLower(rs[i+1]) && unicode.IsUpper(rs[i-1]))) {
			b.WriteRune(' ')
		}
		b.WriteRune(r)
	}
	return b.String()
}

func fileTypeLabel(t string) string {
	switch t {
	case wabbajack.FromArchive:
		return "from archive"
	case wabbajack.PatchedFromArchive:
		return "patched"
	case wabbajack.InlineFile:
		return "inline"
	case wabbajack.RemappedInlineFile:
		return "remapped inline"
	case wabbajack.CreateBSA:
		return "generated BSA"
	case wabbajack.TransformedTexture:
		return "transformed texture"
	case wabbajack.MergedPatch:
		return "merged patch"
	}
	return t
}

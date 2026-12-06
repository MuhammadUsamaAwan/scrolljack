package web

import (
	"fmt"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"scrolljack/internal/store"
)

// handleExportMarkdown writes a profile as a Markdown install guide.
func (s *Server) handleExportMarkdown(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ml, err := s.store.Modlist(ctx, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	profiles, err := s.store.Profiles(ctx, ml.ID)
	if err != nil || len(profiles) == 0 {
		s.fail(w, r, store.ErrNotFound)
		return
	}
	profile := profiles[0]
	if want, err := strconv.ParseInt(r.URL.Query().Get("profile"), 10, 64); err == nil {
		for _, p := range profiles {
			if p.ID == want {
				profile = p
			}
		}
	}
	groups, err := s.store.ProfileGroups(ctx, profile.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	archives, err := s.store.ProfileArchives(ctx, profile.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}

	var b strings.Builder
	fmt.Fprintf(&b, "# %s", md(ml.Name))
	if ml.Version != "" {
		fmt.Fprintf(&b, " v%s", md(ml.Version))
	}
	b.WriteString("\n\n")
	if ml.Author != "" {
		fmt.Fprintf(&b, "by %s\n\n", md(ml.Author))
	}
	if ml.Description != "" {
		fmt.Fprintf(&b, "%s\n\n", md(ml.Description))
	}
	fmt.Fprintf(&b, "- Game: %s\n- Profile: %s\n- Download size: %s\n- Install size: %s\n",
		pascalToTitle(ml.GameType), md(profile.Name), humanSize(ml.DownloadSize), humanSize(ml.InstallSize))
	if safeURL(ml.Website) {
		fmt.Fprintf(&b, "- Website: <%s>\n", ml.Website)
	}
	if safeURL(ml.Readme) {
		fmt.Fprintf(&b, "- Readme: <%s>\n", ml.Readme)
	}

	for _, g := range groups {
		fmt.Fprintf(&b, "\n## %s\n\n", md(g.Name))
		if len(g.Mods) == 0 {
			b.WriteString("_No mods._\n")
			continue
		}
		for _, m := range g.Mods {
			name := md(m.Name)
			switch {
			case m.Unmanaged:
				name += " _(game content)_"
			case !m.Enabled:
				name = "~~" + name + "~~ _(disabled)_"
			}
			fmt.Fprintf(&b, "%d. **%s**\n", m.ModOrder, name)
			for _, a := range archives[m.ModID] {
				line := md(a.Name)
				if a.Kind == "GameFileSource" {
					line = "game file " + md(a.GameFile)
				}
				for _, l := range archiveLinks(a) {
					line += fmt.Sprintf(" · [%s](%s)", l.Label, l.URL)
				}
				fmt.Fprintf(&b, "   - %s (%s)\n", line, humanSize(a.Size))
			}
		}
	}

	filename := fmt.Sprintf("%s - %s.md", ml.Name, profile.Name)
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filename}))
	w.Write([]byte(b.String()))
}

var mdEscaper = strings.NewReplacer(`\`, `\\`, "*", `\*`, "_", `\_`, "`", "\\`", "[", `\[`, "]", `\]`, "<", "&lt;", "#", `\#`)

func md(s string) string { return mdEscaper.Replace(strings.TrimSpace(s)) }

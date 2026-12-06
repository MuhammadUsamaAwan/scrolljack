package fomod

import (
	"path"
	"sort"
	"strings"
)

// Verdicts for a group's detected choice.
const (
	Certain  = "certain"   // every alternative fits the installed files worse
	NoEffect = "no effect" // the alternatives install exactly the same files
	Unsure   = "unsure"    // another choice fits as well but installs different files
)

// Installed describes one file the modlist installs for the mod, keyed by its
// lower-case '/' path relative to the mod folder.
type Installed struct {
	Hash string
	Src  string // script-relative path of its source in this archive, "" if unknown
	Own  bool   // installed from the archive being analysed
}

type Result struct {
	ModuleName    string
	Steps         []StepResult
	RequiredMatch Evidence
	Conditional   Evidence // over conditional installs active for the detected choices
	Explained     int      // own files the detected choices reproduce
	OwnFiles      int      // installed files that come from this archive
	Missing       int      // own files the detected choices don't produce
	Extra         int      // files the choices would install that the modlist doesn't have
	ArchiveFiles  int
	ModuleDepsMet bool
	Exhaustive    bool // false when a huge installer exhausted the search budget before settling

	// Plan maps each destination the detected choices install to its
	// script-relative source path.
	Plan map[string]string
}

type StepResult struct {
	Name    string
	Visible bool
	Groups  []GroupResult
}

type GroupResult struct {
	Name    string
	Type    string
	Plugins []PluginResult
	Verdict string   // empty when the step is skipped or nothing can be chosen
	Ties    []string // equally good alternatives that install different files
	Same    []string // alternatives that install exactly the same files
}

type PluginResult struct {
	Name        string
	Description string
	Type        string // Required, Optional, Recommended, NotUsable, CouldBeUsable
	Selected    bool
	Evidence    Evidence // the option's own files found installed with the right content
	Note        string
}

// Evidence counts how many expected files are installed with matching content.
type Evidence struct {
	Matched int
	Total   int
}

func (e Evidence) Ratio() float64 {
	if e.Total == 0 {
		return 0
	}
	return float64(e.Matched) / float64(e.Total)
}

// install is one file a script entry places: dest <- src.
type install struct {
	dest, src string
	prio      int
}

type group struct {
	step      int
	def       *Group
	installs  [][]install // per plugin
	setsFlags bool
}

type conditional struct {
	deps  *Condition
	files []install
}

// selection holds the user's picks per group and plugin. Required plugins are
// always installed and NotUsable ones never, regardless of the selection.
type selection [][]bool

func (s selection) clone() selection {
	c := make(selection, len(s))
	for i := range s {
		c[i] = append([]bool(nil), s[i]...)
	}
	return c
}

// outcome is the result of running the installer with a selection.
type outcome struct {
	files       map[string]install
	flags       map[string]string
	visible     []bool     // per step
	types       [][]string // per group and plugin, as evaluated at that step
	picked      [][]bool   // per group and plugin, actually installed
	activeConds []bool
}

type tally struct {
	matched, wrong, absent, missing int
}

type detector struct {
	cfg        *Config
	ar         *Archive
	installed  map[string]Installed
	fileActive func(string) bool
	groups     []group
	stepGroups [][]int
	required   []install
	conds      []conditional
	sims       int
	budget     int
	converged  bool // no single-group change improves the result
}

// Detect infers installer choices by searching for the selection whose
// simulated install best reproduces the files the modlist installs.
func Detect(cfg *Config, ar *Archive, installed map[string]Installed, fileActive func(string) bool) *Result {
	d := &detector{cfg: cfg, ar: ar, installed: installed, fileActive: fileActive}
	d.prepare()

	// Each simulation touches every planned and installed file; keep the
	// total work bounded on huge installers.
	cost := len(installed) + 1
	for _, g := range d.groups {
		for _, ins := range g.installs {
			cost += len(ins)
		}
	}
	d.budget = min(max(40_000_000/cost, 300), 6000)

	sel, o, best := d.optimize(d.defaults())
	_, t := d.score(o)

	res := &Result{
		ModuleName:    strings.TrimSpace(cfg.ModuleName),
		Explained:     t.matched,
		Missing:       t.missing,
		Extra:         t.wrong + t.absent,
		ArchiveFiles:  len(ar.Paths),
		ModuleDepsMet: cfg.ModuleDependencies == nil || d.eval(cfg.ModuleDependencies, o.flags),
		Exhaustive:    d.converged,
		Plan:          make(map[string]string, len(o.files)),
	}
	for dest, in := range o.files {
		res.Plan[dest] = in.src
	}
	for _, in := range installed {
		if in.Own {
			res.OwnFiles++
		}
	}
	res.RequiredMatch = d.evidence(d.required)
	for i, c := range d.conds {
		if o.activeConds[i] {
			e := d.evidence(c.files)
			res.Conditional.Matched += e.Matched
			res.Conditional.Total += e.Total
		}
	}

	for si, step := range cfg.Steps.Steps {
		sr := StepResult{Name: step.Name, Visible: o.visible[si]}
		for _, gi := range d.stepGroups[si] {
			sr.Groups = append(sr.Groups, d.groupResult(gi, sel, o, best))
		}
		res.Steps = append(res.Steps, sr)
	}
	return res
}

func (d *detector) prepare() {
	if d.cfg.RequiredFiles != nil {
		d.required = d.expand(d.cfg.RequiredFiles)
	}
	for si := range d.cfg.Steps.Steps {
		step := &d.cfg.Steps.Steps[si]
		var ids []int
		for gi := range step.Groups.Groups {
			g := group{step: si, def: &step.Groups.Groups[gi]}
			for _, p := range g.def.Plugins.Plugins {
				var ins []install
				if p.Files != nil {
					ins = d.expand(p.Files)
				}
				g.installs = append(g.installs, ins)
				g.setsFlags = g.setsFlags || len(p.Flags) > 0
			}
			ids = append(ids, len(d.groups))
			d.groups = append(d.groups, g)
		}
		d.stepGroups = append(d.stepGroups, ids)
	}
	for _, c := range d.cfg.ConditionalFiles {
		if c.Files != nil {
			d.conds = append(d.conds, conditional{deps: c.Dependencies, files: d.expand(c.Files)})
		}
	}
}

// defaults mirrors what an installer pre-selects: Recommended options, or the
// first usable one where a choice is mandatory.
func (d *detector) defaults() selection {
	sel := make(selection, len(d.groups))
	for gi, g := range d.groups {
		plugins := g.def.Plugins.Plugins
		row := make([]bool, len(plugins))
		first, recommended := -1, -1
		for pi, p := range plugins {
			t := d.pluginType(p, nil)
			if t == "Recommended" {
				if recommended < 0 {
					recommended = pi
				}
				if g.def.Type == "SelectAny" || g.def.Type == "SelectAtLeastOne" {
					row[pi] = true
				}
			}
			if first < 0 && t != "NotUsable" {
				first = pi
			}
		}
		switch g.def.Type {
		case "SelectAny", "SelectAtLeastOne":
			if g.def.Type == "SelectAtLeastOne" && recommended < 0 && first >= 0 {
				row[first] = true
			}
		case "SelectAtMostOne":
			if recommended >= 0 {
				row[recommended] = true
			}
		default:
			if recommended >= 0 {
				row[recommended] = true
			} else if first >= 0 {
				row[first] = true
			}
		}
		sel[gi] = row
	}
	return sel
}

// optimize improves the selection one group at a time (and, when stuck, two
// at a time through flag-setting groups) until nothing scores better. Ties
// keep the current choice, so options without evidence stay at the default.
func (d *detector) optimize(sel selection) (selection, *outcome, int) {
	o := d.simulate(sel)
	best, _ := d.score(o)
	for pass := 0; pass < 12 && d.sims < d.budget; pass++ {
		improved := false
		for gi := range d.groups {
			for _, cand := range d.moves(gi, sel, o) {
				if d.sims >= d.budget {
					return sel, o, best
				}
				co := d.simulate(cand)
				if sc, _ := d.score(co); sc > best {
					sel, o, best, improved = cand, co, sc, true
				}
			}
		}
		if improved {
			continue
		}
		// Pair moves are a best-effort extra; running out of budget during
		// them still leaves a settled single-group result.
		d.converged = true
		if !d.pairPass(&sel, &o, &best) {
			break
		}
		d.converged = false
	}
	return sel, o, best
}

// pairPass tries changing a flag-setting group together with one other
// group, for conditions that only pay off when both change.
func (d *detector) pairPass(sel *selection, o **outcome, best *int) bool {
	for gi, g := range d.groups {
		if !g.setsFlags {
			continue
		}
		for _, a := range d.moves(gi, *sel, *o) {
			if d.sims >= d.budget {
				return false
			}
			ao := d.simulate(a)
			for gj := range d.groups {
				if gj == gi {
					continue
				}
				for _, b := range d.moves(gj, a, ao) {
					if d.sims >= d.budget {
						return false
					}
					bo := d.simulate(b)
					if sc, _ := d.score(bo); sc > *best {
						*sel, *o, *best = b, bo, sc
						return true
					}
				}
			}
		}
	}
	return false
}

// moves lists the selections reachable by changing only group gi.
func (d *detector) moves(gi int, sel selection, o *outcome) []selection {
	g := &d.groups[gi]
	if !o.visible[g.step] || g.def.Type == "SelectAll" {
		return nil
	}
	cur := sel[gi]
	free := func(pi int) bool {
		t := o.types[gi][pi]
		return t != "NotUsable" && t != "Required"
	}
	var out []selection
	with := func(change func([]bool)) {
		n := sel.clone()
		change(n[gi])
		out = append(out, n)
	}
	switch g.def.Type {
	case "SelectAny", "SelectAtLeastOne":
		for pi := range cur {
			if !free(pi) {
				continue
			}
			if g.def.Type == "SelectAtLeastOne" && o.picked[gi][pi] && count(o.picked[gi]) <= 1 {
				continue
			}
			with(func(r []bool) { r[pi] = !r[pi] })
		}
	default: // SelectExactlyOne, SelectAtMostOne
		for pi := range cur {
			if !free(pi) || (cur[pi] && count(cur) == 1) {
				continue
			}
			with(func(r []bool) {
				for j := range r {
					r[j] = j == pi
				}
			})
		}
		if g.def.Type == "SelectAtMostOne" && count(cur) > 0 {
			with(func(r []bool) { clear(r) })
		}
	}
	return out
}

// simulate runs the installer: required files, then each visible step in
// order (evaluating visibility, plugin types and flags as it goes), then the
// conditional installs. Higher priority wins a destination; on equal
// priority the later file wins, as in mod managers.
func (d *detector) simulate(sel selection) *outcome {
	d.sims++
	steps := d.cfg.Steps.Steps
	o := &outcome{
		files:       map[string]install{},
		flags:       map[string]string{},
		visible:     make([]bool, len(steps)),
		types:       make([][]string, len(d.groups)),
		picked:      make([][]bool, len(d.groups)),
		activeConds: make([]bool, len(d.conds)),
	}
	place := func(ins []install) {
		for _, in := range ins {
			if cur, ok := o.files[in.dest]; !ok || in.prio >= cur.prio {
				o.files[in.dest] = in
			}
		}
	}
	place(d.required)
	for si, step := range steps {
		o.visible[si] = step.Visible == nil || d.eval(step.Visible, o.flags)
		for _, gi := range d.stepGroups[si] {
			g := &d.groups[gi]
			plugins := g.def.Plugins.Plugins
			o.types[gi] = make([]string, len(plugins))
			o.picked[gi] = make([]bool, len(plugins))
			for pi, p := range plugins {
				o.types[gi][pi] = d.pluginType(p, o.flags)
			}
			if !o.visible[si] {
				continue
			}
			for pi, p := range plugins {
				t := o.types[gi][pi]
				on := sel[gi][pi] || t == "Required" || g.def.Type == "SelectAll"
				if !on || t == "NotUsable" {
					continue
				}
				o.picked[gi][pi] = true
				place(g.installs[pi])
				for _, f := range p.Flags {
					o.flags[f.Name] = strings.TrimSpace(f.Value)
				}
			}
		}
	}
	for i, c := range d.conds {
		if c.deps == nil || d.eval(c.deps, o.flags) {
			o.activeConds[i] = true
			place(c.files)
		}
	}
	return o
}

// score rewards reproduced files and penalises files installed with the
// wrong content, own files left out, and (mildly) files the modlist doesn't
// have at all, since list authors sometimes delete files after installing.
func (d *detector) score(o *outcome) (int, tally) {
	var t tally
	for dest, in := range o.files {
		inst, ok := d.installed[dest]
		switch {
		case !ok:
			t.absent++
		case d.matches(inst, in.src):
			t.matched++
		case inst.Own:
			t.wrong++
		}
		// A different file from another archive may legitimately overwrite
		// this one inside the mod folder; that's neither good nor bad.
	}
	for dest, inst := range d.installed {
		if !inst.Own {
			continue
		}
		if in, ok := o.files[dest]; !ok || !d.matches(inst, in.src) {
			t.missing++
		}
	}
	return 4*t.matched - 2*t.wrong - t.absent - 2*t.missing, t
}

// matches reports whether installing src reproduces the installed file:
// either Wabbajack recorded src as its source, or the content is identical.
// Wabbajack picks any archive entry with the right hash as the source, so a
// differing recorded path with equal content still counts.
func (d *detector) matches(inst Installed, src string) bool {
	if inst.Src != "" && inst.Src == src {
		return true
	}
	h, ok := d.ar.Hashes[src]
	return ok && h == inst.Hash
}

func (d *detector) evidence(ins []install) Evidence {
	e := Evidence{Total: len(ins)}
	for _, in := range ins {
		if inst, ok := d.installed[in.dest]; ok && d.matches(inst, in.src) {
			e.Matched++
		}
	}
	return e
}

func (d *detector) sameFiles(a, b *outcome) bool {
	if len(a.files) != len(b.files) {
		return false
	}
	for dest, x := range a.files {
		y, ok := b.files[dest]
		if !ok || d.content(x.src) != d.content(y.src) {
			return false
		}
	}
	return true
}

func (d *detector) content(src string) string {
	if h, ok := d.ar.Hashes[src]; ok {
		return h
	}
	return "@" + src
}

func (d *detector) groupResult(gi int, sel selection, o *outcome, best int) GroupResult {
	g := &d.groups[gi]
	gr := GroupResult{Name: g.def.Name, Type: g.def.Type}
	for pi, p := range g.def.Plugins.Plugins {
		pr := PluginResult{
			Name:        p.Name,
			Description: strings.TrimSpace(p.Description),
			Type:        o.types[gi][pi],
			Selected:    o.picked[gi][pi],
			Evidence:    d.evidence(g.installs[pi]),
		}
		switch {
		case len(g.installs[pi]) == 0 && len(p.Flags) == 0:
			pr.Note = "installs nothing"
		case len(g.installs[pi]) == 0:
			pr.Note = "only sets installer flags"
		}
		gr.Plugins = append(gr.Plugins, pr)
	}
	if !o.visible[g.step] {
		return gr
	}

	alts := d.moves(gi, sel, o)
	if len(alts) == 0 {
		return gr
	}
	worse := 0
	for _, alt := range alts {
		ao := d.simulate(alt)
		name := d.describe(gi, o, ao)
		if d.sameFiles(o, ao) {
			gr.Same = append(gr.Same, name)
		} else if sc, _ := d.score(ao); sc >= best {
			gr.Ties = append(gr.Ties, name)
		} else {
			worse++
		}
	}
	switch {
	case len(gr.Ties) > 0:
		gr.Verdict = Unsure
	case worse > 0:
		gr.Verdict = Certain
	default:
		gr.Verdict = NoEffect
	}
	return gr
}

// describe names an alternative relative to the detected choice.
func (d *detector) describe(gi int, cur, alt *outcome) string {
	g := &d.groups[gi]
	plugins := g.def.Plugins.Plugins
	if g.def.Type == "SelectAny" || g.def.Type == "SelectAtLeastOne" {
		for pi := range plugins {
			if alt.picked[gi][pi] && !cur.picked[gi][pi] {
				return "also " + plugins[pi].Name
			}
			if !alt.picked[gi][pi] && cur.picked[gi][pi] {
				return "without " + plugins[pi].Name
			}
		}
	}
	var names []string
	for pi := range plugins {
		if alt.picked[gi][pi] {
			names = append(names, plugins[pi].Name)
		}
	}
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, " + ")
}

// expand resolves <file>/<folder> entries into concrete installs.
func (d *detector) expand(fl *FileList) []install {
	var out []install
	for _, it := range fl.Items {
		src := normalize(it.Source)
		dest := normalize(it.Destination)
		if !it.Folder {
			// destination="" or "textures\" names a folder; the file keeps
			// its name. Some installers read an empty destination as "same
			// as source", so prefer that when the modlist has it.
			rawDest := strings.ReplaceAll(it.Destination, `\`, "/")
			if dest == "" || strings.HasSuffix(rawDest, "/") {
				target := path.Join(dest, path.Base(src))
				if _, ok := d.installed[src]; dest == "" && ok {
					target = src
				}
				dest = target
			}
			out = append(out, install{dest: dest, src: src, prio: it.Priority})
			continue
		}
		prefix := src + "/"
		if src == "" {
			prefix = ""
		}
		for i := sort.SearchStrings(d.ar.Paths, prefix); i < len(d.ar.Paths) && strings.HasPrefix(d.ar.Paths[i], prefix); i++ {
			p := d.ar.Paths[i]
			out = append(out, install{dest: path.Join(dest, strings.TrimPrefix(p, prefix)), src: p, prio: it.Priority})
		}
	}
	return out
}

func (d *detector) pluginType(p Plugin, flags map[string]string) string {
	td := p.TypeDescriptor
	if td == nil {
		return "Optional"
	}
	if td.Type != nil && td.Type.Name != "" {
		return td.Type.Name
	}
	if dt := td.DependencyType; dt != nil {
		for _, pat := range dt.Patterns {
			if pat.Dependencies != nil && pat.Type != nil && d.eval(pat.Dependencies, flags) {
				return pat.Type.Name
			}
		}
		if dt.Default != nil {
			return dt.Default.Name
		}
	}
	return "Optional"
}

func (d *detector) eval(c *Condition, flags map[string]string) bool {
	switch c.XMLName.Local {
	case "flagDependency":
		return flags[c.Flag] == strings.TrimSpace(c.Value)
	case "fileDependency":
		active := d.fileActive != nil && d.fileActive(c.File)
		switch c.State {
		case "Missing":
			return !active
		case "Inactive":
			return false
		default:
			return active
		}
	case "gameDependency", "fommDependency", "foseDependency", "fomodDependency":
		return true
	}
	// Composite: <visible>, <dependencies>, <moduleDependencies>, ...
	if len(c.Children) == 0 {
		return true
	}
	or := strings.EqualFold(c.Operator, "Or")
	for i := range c.Children {
		v := d.eval(&c.Children[i], flags)
		if or && v {
			return true
		}
		if !or && !v {
			return false
		}
	}
	return !or
}

func count(row []bool) int {
	n := 0
	for _, v := range row {
		if v {
			n++
		}
	}
	return n
}

func normalize(p string) string {
	p = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(p), `\`, "/"))
	p = path.Clean("/" + p)
	return strings.TrimPrefix(p, "/")
}

// NormalizeInstalled converts a modlist path ("Textures\\Foo.dds") to the
// key format used by Detect.
func NormalizeInstalled(p string) string { return normalize(p) }

package fomod

import (
	"errors"
	"io"
	"path"
	"sort"
	"strings"

	"scrolljack/internal/archive"
	"scrolljack/internal/wabbajack"
)

var ErrNoFomod = errors.New("this archive has no FOMOD installer (fomod/ModuleConfig.xml not found)")

// Archive is the content of a mod archive relative to its FOMOD root.
type Archive struct {
	Hashes map[string]string // lower-case '/' path -> hash; only for hashed files
	Paths  []string          // every file, lower-case '/' path
}

const maxConfigSize = 16 << 20

// Scan reads a mod archive once: it finds the FOMOD script and hashes every
// file whose size matches one of wantSizes (files of any other size can't be
// identical to an installed file, so hashing them is wasted work).
func Scan(archivePath string, wantSizes map[int64]bool) (*Config, *Archive, error) {
	type file struct {
		path, hash string
	}
	var (
		files      []file
		configRaw  []byte
		configPath string
	)
	err := archive.Walk(archivePath, func(e archive.Entry, open func() (io.ReadCloser, error)) error {
		lower := strings.ToLower(e.Path)
		isConfig := path.Base(lower) == "moduleconfig.xml" && path.Base(path.Dir(lower)) == "fomod"
		if isConfig && (configPath == "" || strings.Count(lower, "/") < strings.Count(configPath, "/")) {
			if e.Size > maxConfigSize {
				return errors.New("ModuleConfig.xml is unreasonably large")
			}
			rc, err := open()
			if err != nil {
				return err
			}
			defer rc.Close()
			configRaw, err = io.ReadAll(rc)
			configPath = lower
			return err
		}
		f := file{path: lower}
		if wantSizes[e.Size] {
			rc, err := open()
			if err != nil {
				return err
			}
			defer rc.Close()
			if f.hash, err = wabbajack.HashReader(rc); err != nil {
				return err
			}
		}
		files = append(files, f)
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	if configPath == "" {
		return nil, nil, ErrNoFomod
	}
	cfg, err := Parse(configRaw)
	if err != nil {
		return nil, nil, err
	}

	// Paths in the script are relative to the folder that contains "fomod".
	root := path.Dir(path.Dir(configPath))
	prefix := ""
	if root != "." {
		prefix = root + "/"
	}
	a := &Archive{Hashes: map[string]string{}}
	for _, f := range files {
		if !strings.HasPrefix(f.path, prefix) {
			continue
		}
		rel := strings.TrimPrefix(f.path, prefix)
		a.Paths = append(a.Paths, rel)
		if f.hash != "" {
			a.Hashes[rel] = f.hash
		}
	}
	sort.Strings(a.Paths)
	return cfg, a, nil
}

// Confidence levels for a plugin decision.
const (
	Certain = "certain" // installed files match this option and no other
	Likely  = "likely"  // most of the option's files are installed
	Guess   = "guess"   // no file evidence; chose the installer default
)

type Result struct {
	ModuleName     string
	Steps          []StepResult
	RequiredMatch  Evidence
	Conditional    Evidence // over conditional installs active for the detected choices
	Explained      int      // installed files reproduced by the detected choices
	InstalledFiles int
	ArchiveFiles   int
	ModuleDepsMet  bool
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
}

type PluginResult struct {
	Name        string
	Description string
	Type        string // Required, Optional, Recommended, NotUsable, CouldBeUsable
	Selected    bool
	Confidence  string // set when Selected
	Evidence    Evidence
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

func (e *Evidence) add(o Evidence) { e.Matched += o.Matched; e.Total += o.Total }

// install is one file a script entry would place: dest <- src.
type install struct{ dest, src string }

type detector struct {
	cfg        *Config
	ar         *Archive
	installed  map[string]string // lower '/' path relative to mod folder -> hash
	fileActive func(string) bool
	flags      map[string]string
	explained  map[string]bool
}

// Detect infers installer choices. installed maps the mod's installed files
// (lower-case, '/' separated, relative to the mod folder) to their hashes.
// fileActive answers fileDependency checks (e.g. "Dawnguard.esm").
func Detect(cfg *Config, ar *Archive, installed map[string]string, fileActive func(string) bool) *Result {
	d := &detector{cfg: cfg, ar: ar, installed: installed, fileActive: fileActive,
		flags: map[string]string{}, explained: map[string]bool{}}
	res := &Result{ModuleName: cfg.ModuleName, InstalledFiles: len(installed), ArchiveFiles: len(ar.Paths)}
	res.ModuleDepsMet = cfg.ModuleDependencies == nil || d.eval(cfg.ModuleDependencies)

	if cfg.RequiredFiles != nil {
		res.RequiredMatch = d.evidence(d.expand(cfg.RequiredFiles), true)
	}

	for _, step := range cfg.Steps.Steps {
		sr := StepResult{Name: step.Name, Visible: step.Visible == nil || d.eval(step.Visible)}
		for _, g := range step.Groups.Groups {
			gr := GroupResult{Name: g.Name, Type: g.Type}
			if sr.Visible {
				gr.Plugins = d.group(g)
			} else {
				for _, p := range g.Plugins.Plugins {
					gr.Plugins = append(gr.Plugins, PluginResult{Name: p.Name, Description: p.Description, Type: d.pluginType(p)})
				}
			}
			sr.Groups = append(sr.Groups, gr)
		}
		res.Steps = append(res.Steps, sr)
	}

	for _, c := range cfg.ConditionalFiles {
		if c.Files != nil && (c.Dependencies == nil || d.eval(c.Dependencies)) {
			res.Conditional.add(d.evidence(d.expand(c.Files), true))
		}
	}
	res.Explained = len(d.explained)
	return res
}

func (d *detector) group(g Group) []PluginResult {
	plugins := g.Plugins.Plugins
	results := make([]PluginResult, len(plugins))
	installs := make([][]install, len(plugins))
	for i, p := range plugins {
		results[i] = PluginResult{Name: p.Name, Description: strings.TrimSpace(p.Description), Type: d.pluginType(p)}
		if p.Files != nil {
			installs[i] = d.expand(p.Files)
		}
	}

	// A file every option installs identically says nothing about which one
	// was picked, so score options on the files that set them apart.
	shared := map[install]int{}
	for i := range installs {
		seen := map[install]bool{}
		for _, in := range installs[i] {
			key := install{in.dest, d.ar.Hashes[in.src]}
			if !seen[key] {
				seen[key] = true
				shared[key]++
			}
		}
	}

	for i, p := range plugins {
		var distinct []install
		for _, in := range installs[i] {
			if shared[install{in.dest, d.ar.Hashes[in.src]}] < len(plugins) || len(plugins) == 1 {
				distinct = append(distinct, in)
			}
		}
		ev := d.evidence(distinct, false)
		ev.add(d.flagEvidence(p))
		results[i].Evidence = ev
		switch {
		case len(installs[i]) == 0 && len(p.Flags) == 0:
			results[i].Note = "installs nothing"
		case len(installs[i]) > 0 && len(distinct) == 0:
			results[i].Note = "identical to the other options"
		case ev.Total == 0:
			results[i].Note = "only sets flags with no detectable effect"
		}
	}

	selected := d.choose(g.Type, results)
	for _, i := range selected {
		results[i].Selected = true
		results[i].Confidence = confidence(results, i)
		for _, f := range plugins[i].Flags {
			d.flags[f.Name] = strings.TrimSpace(f.Value)
		}
		if installs[i] != nil {
			d.evidence(installs[i], true)
		}
	}
	return results
}

// choose picks options according to the group type.
func (d *detector) choose(groupType string, rs []PluginResult) []int {
	var picked []int
	best, bestScore := -1, -1.0
	for i, r := range rs {
		switch r.Type {
		case "NotUsable":
			continue
		case "Required":
			picked = append(picked, i)
			continue
		}
		score := r.Evidence.Ratio()
		if score > bestScore {
			best, bestScore = i, score
		}
	}

	strong := func(r PluginResult) bool { return r.Evidence.Matched > 0 && r.Evidence.Ratio() >= 0.5 }
	contains := func(i int) bool {
		for _, p := range picked {
			if p == i {
				return true
			}
		}
		return false
	}

	switch groupType {
	case "SelectAll":
		picked = picked[:0]
		for i := range rs {
			picked = append(picked, i)
		}
	case "SelectAny", "SelectAtLeastOne":
		for i, r := range rs {
			if r.Type != "NotUsable" && !contains(i) && strong(r) {
				picked = append(picked, i)
			}
		}
		if groupType == "SelectAtLeastOne" && len(picked) == 0 {
			picked = append(picked, d.fallback(rs, best))
		}
	case "SelectAtMostOne":
		if len(picked) == 0 && best >= 0 && strong(rs[best]) {
			picked = append(picked, best)
		}
	default: // SelectExactlyOne
		if len(picked) == 0 {
			if best >= 0 && rs[best].Evidence.Matched > 0 {
				picked = append(picked, best)
			} else {
				picked = append(picked, d.fallback(rs, best))
			}
		}
	}
	sort.Ints(picked)
	return picked
}

// fallback picks the installer's default when there is no evidence:
// a Recommended option, else the first usable one.
func (d *detector) fallback(rs []PluginResult, best int) int {
	for i, r := range rs {
		if r.Type == "Recommended" {
			return i
		}
	}
	for i, r := range rs {
		if r.Type != "NotUsable" {
			return i
		}
	}
	if best < 0 {
		return 0
	}
	return best
}

func confidence(rs []PluginResult, i int) string {
	r := rs[i]
	if r.Evidence.Matched == 0 {
		return Guess
	}
	for j, o := range rs {
		if j != i && o.Evidence.Matched > 0 && o.Evidence.Ratio() >= r.Evidence.Ratio()*0.9 {
			return Likely
		}
	}
	if r.Evidence.Ratio() >= 0.9 {
		return Certain
	}
	return Likely
}

// flagEvidence scores a plugin by the conditional installs its flags would
// switch on or off, given the flags chosen so far.
func (d *detector) flagEvidence(p Plugin) Evidence {
	var ev Evidence
	if len(p.Flags) == 0 || len(d.cfg.ConditionalFiles) == 0 {
		return ev
	}
	with := make(map[string]string, len(d.flags)+len(p.Flags))
	for k, v := range d.flags {
		with[k] = v
	}
	for _, f := range p.Flags {
		with[f.Name] = strings.TrimSpace(f.Value)
	}
	for _, c := range d.cfg.ConditionalFiles {
		if c.Dependencies == nil || c.Files == nil {
			continue
		}
		before := d.evalWith(c.Dependencies, d.flags)
		after := d.evalWith(c.Dependencies, with)
		if before == after {
			continue
		}
		e := d.evidence(d.expand(c.Files), false)
		if !after {
			e.Matched = e.Total - e.Matched
		}
		ev.add(e)
	}
	return ev
}

// expand resolves <file>/<folder> entries into concrete installs.
func (d *detector) expand(fl *FileList) []install {
	var out []install
	for _, it := range fl.Items {
		src := normalize(it.Source)
		dest := normalize(it.Destination)
		if !it.Folder {
			out = append(out, install{dest: dest, src: src})
			continue
		}
		prefix := src + "/"
		if src == "" {
			prefix = ""
		}
		i := sort.SearchStrings(d.ar.Paths, prefix)
		for ; i < len(d.ar.Paths) && strings.HasPrefix(d.ar.Paths[i], prefix); i++ {
			rel := strings.TrimPrefix(d.ar.Paths[i], prefix)
			out = append(out, install{dest: path.Join(dest, rel), src: d.ar.Paths[i]})
		}
	}
	return out
}

// evidence counts installs whose destination holds the source's content.
// With record set, matched destinations are marked as explained.
func (d *detector) evidence(ins []install, record bool) Evidence {
	ev := Evidence{Total: len(ins)}
	for _, in := range ins {
		h, ok := d.ar.Hashes[in.src]
		if ok && d.installed[in.dest] == h {
			ev.Matched++
			if record {
				d.explained[in.dest] = true
			}
		}
	}
	return ev
}

func (d *detector) pluginType(p Plugin) string {
	td := p.TypeDescriptor
	if td == nil {
		return "Optional"
	}
	if td.Type != nil && td.Type.Name != "" {
		return td.Type.Name
	}
	if dt := td.DependencyType; dt != nil {
		for _, pat := range dt.Patterns {
			if pat.Dependencies != nil && pat.Type != nil && d.eval(pat.Dependencies) {
				return pat.Type.Name
			}
		}
		if dt.Default != nil {
			return dt.Default.Name
		}
	}
	return "Optional"
}

func (d *detector) eval(c *Condition) bool { return d.evalWith(c, d.flags) }

func (d *detector) evalWith(c *Condition, flags map[string]string) bool {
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
		v := d.evalWith(&c.Children[i], flags)
		if or && v {
			return true
		}
		if !or && !v {
			return false
		}
	}
	return !or
}

func normalize(p string) string {
	p = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(p), `\`, "/"))
	p = path.Clean("/" + p)
	return strings.TrimPrefix(p, "/")
}

// NormalizeInstalled converts a modlist path ("Textures\\Foo.dds") to the
// key format used by Detect.
func NormalizeInstalled(p string) string { return normalize(p) }

// Package fomod parses FOMOD installer scripts (fomod/ModuleConfig.xml) and
// infers which installer options produced a modlist's installed files.
package fomod

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/net/html/charset"
	"golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"
)

type Config struct {
	ModuleName         string        `xml:"moduleName"`
	ModuleDependencies *Condition    `xml:"moduleDependencies"`
	RequiredFiles      *FileList     `xml:"requiredInstallFiles"`
	Steps              StepList      `xml:"installSteps"`
	ConditionalFiles   []Conditional `xml:"conditionalFileInstalls>patterns>pattern"`
}

type StepList struct {
	Order string `xml:"order,attr"`
	Steps []Step `xml:"installStep"`
}

type Step struct {
	Name    string     `xml:"name,attr"`
	Visible *Condition `xml:"visible"`
	Groups  GroupList  `xml:"optionalFileGroups"`
}

type GroupList struct {
	Order  string  `xml:"order,attr"`
	Groups []Group `xml:"group"`
}

type Group struct {
	Name    string     `xml:"name,attr"`
	Type    string     `xml:"type,attr"`
	Plugins PluginList `xml:"plugins"`
}

type PluginList struct {
	Order   string   `xml:"order,attr"`
	Plugins []Plugin `xml:"plugin"`
}

type Plugin struct {
	Name           string          `xml:"name,attr"`
	Description    string          `xml:"description"`
	Files          *FileList       `xml:"files"`
	Flags          []Flag          `xml:"conditionFlags>flag"`
	TypeDescriptor *TypeDescriptor `xml:"typeDescriptor"`
}

type Flag struct {
	Name  string `xml:"name,attr"`
	Value string `xml:",chardata"`
}

type TypeDescriptor struct {
	Type           *NamedType `xml:"type"`
	DependencyType *struct {
		Default  *NamedType `xml:"defaultType"`
		Patterns []struct {
			Dependencies *Condition `xml:"dependencies"`
			Type         *NamedType `xml:"type"`
		} `xml:"patterns>pattern"`
	} `xml:"dependencyType"`
}

type NamedType struct {
	Name string `xml:"name,attr"`
}

type FileList struct {
	Items []FileItem `xml:",any"`
}

// FileItem is a <file> or <folder> element.
type FileItem struct {
	Folder      bool
	Source      string
	Destination string
	Priority    int
}

func (f *FileItem) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	f.Folder = strings.EqualFold(start.Name.Local, "folder")
	hasDest := false
	for _, a := range start.Attr {
		switch strings.ToLower(a.Name.Local) {
		case "source":
			f.Source = a.Value
		case "destination":
			f.Destination, hasDest = a.Value, true
		case "priority":
			f.Priority, _ = strconv.Atoi(a.Value)
		}
	}
	// Per the FOMOD spec a missing destination means "same as source"; an
	// explicitly empty one means the Data root.
	if !hasDest {
		f.Destination = f.Source
	}
	return d.Skip()
}

type Conditional struct {
	Dependencies *Condition `xml:"dependencies"`
	Files        *FileList  `xml:"files"`
}

// Condition is a composite dependency (or a single leaf when used nested).
type Condition struct {
	XMLName  xml.Name
	Operator string      `xml:"operator,attr"`
	File     string      `xml:"file,attr"`
	State    string      `xml:"state,attr"`
	Flag     string      `xml:"flag,attr"`
	Value    string      `xml:"value,attr"`
	Children []Condition `xml:",any"`
}

// Parse reads a ModuleConfig.xml, handling UTF-8/UTF-16 BOMs and legacy
// encodings declared in the XML header.
func Parse(raw []byte) (*Config, error) {
	var r io.Reader = bytes.NewReader(raw)
	hasBOM := bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) ||
		bytes.HasPrefix(raw, []byte{0xFF, 0xFE}) || bytes.HasPrefix(raw, []byte{0xFE, 0xFF})
	dec := xml.NewDecoder(r)
	if hasBOM {
		utf8 := transform.NewReader(bytes.NewReader(raw), unicode.BOMOverride(unicode.UTF8.NewDecoder()))
		dec = xml.NewDecoder(utf8)
		dec.CharsetReader = func(_ string, in io.Reader) (io.Reader, error) { return in, nil }
	} else {
		// Many scripts declare encoding="UTF-16" but are saved as UTF-8 (or
		// plain ASCII) without a BOM. Real UTF-16 is full of NUL bytes.
		utf8Body := !bytes.Contains(raw, []byte{0})
		dec.CharsetReader = func(label string, in io.Reader) (io.Reader, error) {
			l := strings.ToLower(label)
			if utf8Body && (strings.Contains(l, "utf-16") || strings.Contains(l, "utf16") || l == "unicode" || l == "ucs-2") {
				return in, nil
			}
			return charset.NewReaderLabel(label, in)
		}
	}
	dec.Strict = false

	var cfg Config
	if err := dec.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("parsing ModuleConfig.xml: %w", err)
	}
	cfg.sort()
	return &cfg, nil
}

// sort applies the order attributes the way mod managers do: "Ascending"
// (the default) sorts by name, "Descending" reverses, "Explicit" keeps
// document order.
func (c *Config) sort() {
	sortBy(c.Steps.Order, c.Steps.Steps, func(s Step) string { return s.Name })
	for i := range c.Steps.Steps {
		g := &c.Steps.Steps[i].Groups
		sortBy(g.Order, g.Groups, func(g Group) string { return g.Name })
		for j := range g.Groups {
			p := &g.Groups[j].Plugins
			sortBy(p.Order, p.Plugins, func(p Plugin) string { return p.Name })
		}
	}
}

func sortBy[T any](order string, items []T, key func(T) string) {
	switch strings.ToLower(order) {
	case "explicit":
		return
	case "descending":
		sort.SliceStable(items, func(a, b int) bool { return strings.ToLower(key(items[a])) > strings.ToLower(key(items[b])) })
	default:
		sort.SliceStable(items, func(a, b int) bool { return strings.ToLower(key(items[a])) < strings.ToLower(key(items[b])) })
	}
}

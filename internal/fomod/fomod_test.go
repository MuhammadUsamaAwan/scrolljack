package fomod

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	"scrolljack/internal/wabbajack"
)

const moduleConfig = `<?xml version="1.0" encoding="UTF-16"?>
<config xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">
  <moduleName>Test Mod</moduleName>
  <requiredInstallFiles>
    <file source="core\plugin.esp" destination="plugin.esp"/>
  </requiredInstallFiles>
  <installSteps order="Explicit">
    <installStep name="Textures">
      <optionalFileGroups>
        <group name="Resolution" type="SelectExactlyOne">
          <plugins order="Explicit">
            <plugin name="Option A">
              <description>Sharp</description>
              <files>
                <folder source="opt\a" destination=""/>
                <file source="opt\shared\readme.txt" destination="readme.txt"/>
              </files>
              <typeDescriptor><type name="Recommended"/></typeDescriptor>
            </plugin>
            <plugin name="Option B">
              <files>
                <folder source="opt\b" destination=""/>
                <file source="opt\shared\readme.txt" destination="readme.txt"/>
              </files>
              <typeDescriptor><type name="Optional"/></typeDescriptor>
            </plugin>
          </plugins>
        </group>
      </optionalFileGroups>
    </installStep>
    <installStep name="Patches">
      <optionalFileGroups>
        <group name="Patch" type="SelectExactlyOne">
          <plugins>
            <plugin name="No patch">
              <conditionFlags><flag name="patch">Off</flag></conditionFlags>
              <typeDescriptor><type name="Optional"/></typeDescriptor>
            </plugin>
            <plugin name="Yes patch">
              <conditionFlags><flag name="patch">On</flag></conditionFlags>
              <typeDescriptor><type name="Optional"/></typeDescriptor>
            </plugin>
          </plugins>
        </group>
      </optionalFileGroups>
    </installStep>
    <installStep name="Only without patch">
      <visible><flagDependency flag="patch" value="Off"/></visible>
      <optionalFileGroups>
        <group name="Extra" type="SelectAny">
          <plugins><plugin name="Extra"><files><file source="core\plugin.esp" destination="extra.esp"/></files></plugin></plugins>
        </group>
      </optionalFileGroups>
    </installStep>
  </installSteps>
  <conditionalFileInstalls>
    <patterns>
      <pattern>
        <dependencies operator="And"><flagDependency flag="patch" value="On"/></dependencies>
        <files><file source="patch\flagged.esp" destination="flagged.esp"/></files>
      </pattern>
    </patterns>
  </conditionalFileInstalls>
</config>`

func utf16LE(s string) []byte {
	out := []byte{0xFF, 0xFE}
	for _, u := range utf16.Encode([]rune(s)) {
		out = append(out, byte(u), byte(u>>8))
	}
	return out
}

func hashOf(s string) string {
	h, _ := wabbajack.HashReader(strings.NewReader(s))
	return h
}

func writeZip(t *testing.T, files map[string][]byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "mod.zip")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, data := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		w.Write(data)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
	return p
}

// own builds an Installed entry for a file that came from the analysed archive.
func own(content, src string) Installed {
	return Installed{Hash: hashOf(content), Src: src, Own: true}
}

func sizesOf(contents ...string) map[int64]bool {
	m := map[int64]bool{}
	for _, c := range contents {
		m[int64(len(c))] = true
	}
	return m
}

// verdicts flattens a result to "step/group" -> verdict and selected options.
func choices(res *Result) (map[string]string, map[string]bool) {
	verdict, picked := map[string]string{}, map[string]bool{}
	for _, s := range res.Steps {
		for _, g := range s.Groups {
			verdict[s.Name+"/"+g.Name] = g.Verdict
			for _, p := range g.Plugins {
				if p.Selected {
					picked[s.Name+"/"+p.Name] = true
				}
			}
		}
	}
	return verdict, picked
}

func detectZip(t *testing.T, files map[string][]byte, installed map[string]Installed, sizes map[int64]bool) *Result {
	t.Helper()
	cfg, ar, err := Scan(writeZip(t, files), sizes)
	if err != nil {
		t.Fatal(err)
	}
	return Detect(cfg, ar, installed, nil)
}

func TestDetect(t *testing.T) {
	files := map[string][]byte{
		"Test Mod/fomod/ModuleConfig.xml":       utf16LE(moduleConfig),
		"Test Mod/core/plugin.esp":              []byte("PLUGIN"),
		"Test Mod/opt/a/textures/x.dds":         []byte("AAAA"),
		"Test Mod/opt/b/textures/x.dds":         []byte("BBBB"),
		"Test Mod/opt/shared/readme.txt":        []byte("README"),
		"Test Mod/patch/flagged.esp":            []byte("FLAGGED"),
		"Test Mod/unrelated/huge-file-skip.bin": []byte("not hashed: no installed file has this size"),
	}
	installed := map[string]Installed{
		"plugin.esp":        own("PLUGIN", ""),
		"textures/x.dds":    own("BBBB", ""),
		"readme.txt":        own("README", ""),
		"flagged.esp":       own("FLAGGED", ""),
		"other/unknown.esp": {Hash: "zzz"}, // from another archive: not counted
	}
	cfg, ar, err := Scan(writeZip(t, files), sizesOf("PLUGIN", "BBBB", "FLAGGED"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ModuleName != "Test Mod" || ar.Root != "test mod" {
		t.Fatalf("module %q root %q", cfg.ModuleName, ar.Root)
	}
	if _, ok := ar.Hashes["unrelated/huge-file-skip.bin"]; ok {
		t.Error("file with non-matching size should not be hashed")
	}
	res := Detect(cfg, ar, installed, nil)
	verdict, picked := choices(res)
	if !picked["Textures/Option B"] || picked["Textures/Option A"] || verdict["Textures/Resolution"] != Certain {
		t.Errorf("textures: %v %v", picked, verdict)
	}
	if !picked["Patches/Yes patch"] || picked["Patches/No patch"] || verdict["Patches/Patch"] != Certain {
		t.Errorf("patch: %v %v", picked, verdict)
	}
	if res.Steps[2].Visible {
		t.Error("step 3 should be hidden once the patch flag is On")
	}
	if res.Explained != 4 || res.OwnFiles != 4 || res.Missing != 0 || res.Extra != 0 {
		t.Errorf("explained %d/%d missing %d extra %d", res.Explained, res.OwnFiles, res.Missing, res.Extra)
	}
}

func config(steps, conditional string) []byte {
	return []byte(`<?xml version="1.0"?><config><moduleName>M</moduleName><installSteps order="Explicit">` + steps +
		`</installSteps>` + conditional + `</config>`)
}

func step(name, groups string) string {
	return `<installStep name="` + name + `"><optionalFileGroups order="Explicit">` + groups + `</optionalFileGroups></installStep>`
}

func grp(name, typ, plugins string) string {
	return `<group name="` + name + `" type="` + typ + `"><plugins order="Explicit">` + plugins + `</plugins></group>`
}

func plugin(name, body string) string {
	return `<plugin name="` + name + `"><description/>` + body + `<typeDescriptor><type name="Optional"/></typeDescriptor></plugin>`
}

// Options that ship byte-identical files can't be told apart by content, and
// it doesn't matter: the verdict should say so instead of guessing.
func TestIdenticalOptionsHaveNoEffect(t *testing.T) {
	res := detectZip(t, map[string][]byte{
		"fomod/ModuleConfig.xml": config(step("S", grp("G", "SelectExactlyOne",
			plugin("SE", `<files><folder source="se" destination=""/></files>`)+
				plugin("AE", `<files><folder source="ae" destination=""/></files>`))), ""),
		"se/x.dds": []byte("SAME"),
		"ae/x.dds": []byte("SAME"),
	}, map[string]Installed{"x.dds": own("SAME", "ae/x.dds")}, sizesOf("SAME"))
	verdict, _ := choices(res)
	if verdict["S/G"] != NoEffect || res.Explained != 1 {
		t.Errorf("verdict %v, explained %d", verdict, res.Explained)
	}
}

// A conditional install that needs flags from two different steps can only
// be explained by changing both choices together.
func TestConditionalAcrossSteps(t *testing.T) {
	cond := `<conditionalFileInstalls><patterns><pattern><dependencies operator="And">
		<flagDependency flag="tex" value="hd"/><flagDependency flag="light" value="enb"/></dependencies>
		<files><file source="combo/patch.esp" destination="patch.esp"/></files></pattern></patterns></conditionalFileInstalls>`
	res := detectZip(t, map[string][]byte{
		"fomod/ModuleConfig.xml": config(
			step("Textures", grp("Res", "SelectExactlyOne",
				plugin("SD", `<conditionFlags><flag name="tex">sd</flag></conditionFlags>`)+
					plugin("HD", `<conditionFlags><flag name="tex">hd</flag></conditionFlags>`)))+
				step("Lighting", grp("Light", "SelectExactlyOne",
					plugin("Vanilla", `<conditionFlags><flag name="light">vanilla</flag></conditionFlags>`)+
						plugin("ENB", `<conditionFlags><flag name="light">enb</flag></conditionFlags>`))), cond),
		"combo/patch.esp": []byte("COMBO"),
	}, map[string]Installed{"patch.esp": own("COMBO", "combo/patch.esp")}, sizesOf("COMBO"))
	verdict, picked := choices(res)
	if !picked["Textures/HD"] || !picked["Lighting/ENB"] {
		t.Errorf("picked %v", picked)
	}
	if verdict["Textures/Res"] != Certain || verdict["Lighting/Light"] != Certain {
		t.Errorf("verdict %v", verdict)
	}
}

// A higher-priority option overwrites the base file; the base option must
// not be rejected for "wrong content".
func TestPriorityOverwrite(t *testing.T) {
	res := detectZip(t, map[string][]byte{
		"fomod/ModuleConfig.xml": config(
			step("Base", grp("Main", "SelectExactlyOne",
				plugin("Main", `<files><folder source="base" destination=""/></files>`)+
					plugin("Nothing", ``)))+
				step("Extras", grp("HD", "SelectAny",
					plugin("HD body", `<files><folder source="hd" destination="" priority="5"/></files>`))), ""),
		"base/body.dds": []byte("SDSD"),
		"base/head.dds": []byte("HEAD"),
		"hd/body.dds":   []byte("HDHD"),
	}, map[string]Installed{
		"body.dds": own("HDHD", "hd/body.dds"),
		"head.dds": own("HEAD", "base/head.dds"),
	}, sizesOf("HDHD"))
	_, picked := choices(res)
	if !picked["Base/Main"] || !picked["Extras/HD body"] || res.Explained != 2 || res.Missing != 0 {
		t.Errorf("picked %v explained %d missing %d", picked, res.Explained, res.Missing)
	}
}

// Patched files no longer match the archive by hash, but Wabbajack recorded
// their source path; that alone should identify the option.
func TestPatchedFilesMatchBySourcePath(t *testing.T) {
	res := detectZip(t, map[string][]byte{
		"fomod/ModuleConfig.xml": config(step("S", grp("G", "SelectExactlyOne",
			plugin("One", `<files><file source="one/mod.ini" destination="mod.ini"/></files>`)+
				plugin("Two", `<files><file source="two/mod.ini" destination="mod.ini"/></files>`))), ""),
		"one/mod.ini": []byte("ONE"),
		"two/mod.ini": []byte("TWO"),
	}, map[string]Installed{"mod.ini": {Hash: "patched-content", Src: "two/mod.ini", Own: true}}, nil)
	verdict, picked := choices(res)
	if !picked["S/Two"] || verdict["S/G"] != Certain {
		t.Errorf("picked %v verdict %v", picked, verdict)
	}
}

// Different options with no trace in the modlist: say unsure, not "certain".
func TestUnsureWhenNothingDecides(t *testing.T) {
	res := detectZip(t, map[string][]byte{
		"fomod/ModuleConfig.xml": config(step("S", grp("Colour", "SelectExactlyOne",
			plugin("Red", `<files><file source="red.dds" destination="c.dds"/></files>`)+
				plugin("Blue", `<files><file source="blue.dds" destination="c.dds"/></files>`))), ""),
		"red.dds":  []byte("RED"),
		"blue.dds": []byte("BLU"),
	}, map[string]Installed{}, nil)
	g := res.Steps[0].Groups[0]
	if g.Verdict != Unsure || len(g.Ties) != 1 || g.Ties[0] != "Blue" {
		t.Errorf("group = %+v", g)
	}
}

func TestEmptyFileDestination(t *testing.T) {
	res := detectZip(t, map[string][]byte{
		"fomod/ModuleConfig.xml": config(step("S", grp("G", "SelectAny",
			plugin("Plugin", `<files><file source="opt/plugin.esp" destination=""/><file source="opt/tex.dds" destination="textures/"/></files>`))), ""),
		"opt/plugin.esp": []byte("ESP"),
		"opt/tex.dds":    []byte("TEX"),
	}, map[string]Installed{
		"plugin.esp":       own("ESP", "opt/plugin.esp"),
		"textures/tex.dds": own("TEX", "opt/tex.dds"),
	}, sizesOf("ESP"))
	_, picked := choices(res)
	if !picked["S/Plugin"] || res.Explained != 2 {
		t.Errorf("picked %v explained %d", picked, res.Explained)
	}
}

func TestMislabelledUTF16(t *testing.T) {
	cfg, err := Parse([]byte(`<?xml version="1.0" encoding="UTF-16"?><config><moduleName>Plain</moduleName></config>`))
	if err != nil || cfg.ModuleName != "Plain" {
		t.Fatalf("cfg %+v, err %v", cfg, err)
	}
}

func TestNoFomod(t *testing.T) {
	cfg, ar, err := Scan(writeZip(t, map[string][]byte{"Data/plain.esp": []byte("x")}), nil)
	if err != nil || cfg != nil || len(ar.Files) != 1 || ar.Files[0].Path != "Data/plain.esp" {
		t.Fatalf("cfg %v, files %+v, err %v", cfg, ar, err)
	}
}

func TestStepOrdering(t *testing.T) {
	cfg, err := Parse([]byte(`<config><installSteps><installStep name="b"/><installStep name="A"/></installSteps></config>`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Steps.Steps[0].Name != "A" {
		t.Errorf("default (Ascending) order should sort steps: %+v", cfg.Steps.Steps)
	}
}

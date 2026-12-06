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

func TestDetect(t *testing.T) {
	archive := writeZip(t, map[string][]byte{
		"Test Mod/fomod/ModuleConfig.xml":       utf16LE(moduleConfig),
		"Test Mod/core/plugin.esp":              []byte("PLUGIN"),
		"Test Mod/opt/a/textures/x.dds":         []byte("AAAA"),
		"Test Mod/opt/b/textures/x.dds":         []byte("BBBB"),
		"Test Mod/opt/shared/readme.txt":        []byte("README"),
		"Test Mod/patch/flagged.esp":            []byte("FLAGGED"),
		"Test Mod/unrelated/huge-file-skip.bin": []byte("not hashed: no installed file has this size"),
	})

	installed := map[string]string{
		NormalizeInstalled(`plugin.esp`):        hashOf("PLUGIN"),
		NormalizeInstalled(`Textures\x.dds`):    hashOf("BBBB"),
		NormalizeInstalled(`readme.txt`):        hashOf("README"),
		NormalizeInstalled(`flagged.esp`):       hashOf("FLAGGED"),
		NormalizeInstalled(`other\unknown.esp`): "zzz",
	}
	sizes := map[int64]bool{6: true, 4: true, 7: true}

	cfg, ar, err := Scan(archive, sizes)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ModuleName != "Test Mod" {
		t.Fatalf("module name = %q", cfg.ModuleName)
	}
	if _, ok := ar.Hashes["unrelated/huge-file-skip.bin"]; ok {
		t.Error("file with non-matching size should not be hashed")
	}

	res := Detect(cfg, ar, installed, nil)

	selected := map[string]string{}
	for _, s := range res.Steps {
		for _, g := range s.Groups {
			for _, p := range g.Plugins {
				if p.Selected {
					selected[s.Name+"/"+p.Name] = p.Confidence
				}
			}
		}
	}
	if selected["Textures/Option B"] != Certain || selected["Textures/Option A"] != "" {
		t.Errorf("texture choice = %v", selected)
	}
	if selected["Patches/Yes patch"] == "" || selected["Patches/No patch"] != "" {
		t.Errorf("patch choice = %v", selected)
	}
	if res.Steps[2].Visible {
		t.Error("step 3 should be hidden once the patch flag is On")
	}
	if res.RequiredMatch != (Evidence{1, 1}) {
		t.Errorf("required = %+v", res.RequiredMatch)
	}
	if res.Explained != 4 || res.InstalledFiles != 5 {
		t.Errorf("explained %d of %d", res.Explained, res.InstalledFiles)
	}
}

func TestNoFomod(t *testing.T) {
	archive := writeZip(t, map[string][]byte{"plain/file.esp": []byte("x")})
	if _, _, err := Scan(archive, nil); err != ErrNoFomod {
		t.Fatalf("err = %v, want ErrNoFomod", err)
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

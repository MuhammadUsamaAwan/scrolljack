package web

import (
	"archive/zip"
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"scrolljack/internal/wabbajack"

	"github.com/OctopusDeploy/go-octodiff/pkg/octodiff"
)

func hashOf(b []byte) string {
	h, _ := wabbajack.HashReader(bytes.NewReader(b))
	return h
}

func makeDelta(t *testing.T, from, to []byte) []byte {
	t.Helper()
	var sig bytes.Buffer
	if err := octodiff.NewSignatureBuilder().Build(bytes.NewReader(from), int64(len(from)), &sig); err != nil {
		t.Fatal(err)
	}
	var delta bytes.Buffer
	if err := octodiff.NewDeltaBuilder().Build(bytes.NewReader(to), int64(len(to)), bytes.NewReader(sig.Bytes()),
		int64(sig.Len()), octodiff.NewBinaryDeltaWriter(&delta)); err != nil {
		t.Fatal(err)
	}
	return delta.Bytes()
}

var (
	iniOriginal = []byte("[Display]\nfShadowDistance=3000\nbFull Screen=1\n")
	iniPatched  = []byte("[Display]\nfShadowDistance=8000\nbFull Screen=1\n")
)

// fixture builds a small but realistic .wabbajack file.
func fixture(t *testing.T) string {
	t.Helper()
	modlist := map[string]any{
		"Name": "Fixture List", "Author": "Tester", "Version": "1.2.3", "GameType": "SkyrimSpecialEdition",
		"Description": "A <b>test</b> modlist", "Website": "https://example.com", "Readme": "javascript:alert(1)",
		"Image": "image.png", "WabbajackVersion": "3.7.0.0",
		"Archives": []map[string]any{
			{"Hash": "ARCH1", "Name": "Cool Mod-123-1-0.7z", "Size": 2048, "State": map[string]any{
				"$type": "NexusDownloader, Wabbajack.Lib", "GameName": "SkyrimSpecialEdition", "ModID": 123, "FileID": 456,
				"Name": "Cool Mod", "Author": "Modder", "Version": "1.0"}},
			{"Hash": "ARCH2", "Name": "Skyrim.esm", "Size": 1, "State": map[string]any{
				"$type": "GameFileSourceDownloader, Wabbajack.Lib", "GameFile": "Data\\Skyrim.esm"}},
		},
		"Directives": []map[string]any{
			{"$type": "InlineFile", "To": "profiles\\Main\\modlist.txt", "SourceDataID": "ml-main", "Size": 10},
			{"$type": "InlineFile", "To": "profiles\\Main\\plugins.txt", "SourceDataID": "plugins-main", "Size": 10},
			{"$type": "FromArchive", "To": "mods\\Cool Mod\\CoolMod.esp", "Hash": hashOf([]byte("PLUGIN")), "Size": 6, "ArchiveHashPath": []string{"ARCH1", "CoolMod.esp"}},
			{"$type": "FromArchive", "To": "mods\\Cool Mod\\textures\\cool.dds", "Hash": hashOf([]byte("BBBB")), "Size": 4, "ArchiveHashPath": []string{"ARCH1", "b/textures/cool.dds"}},
			{"$type": "PatchedFromArchive", "To": "mods\\Cool Mod\\SKSE\\cool.ini", "Hash": hashOf(iniPatched), "FromHash": hashOf(iniOriginal),
				"Size": len(iniPatched), "PatchID": "patch-1", "ArchiveHashPath": []string{"ARCH1", "cool.ini"}},
			{"$type": "InlineFile", "To": "mods\\Generated\\notes.txt", "SourceDataID": "notes", "Size": 5},
			{"$type": "FromArchive", "To": "Stock Game\\Skyrim.esm", "Hash": "x", "Size": 1, "ArchiveHashPath": []string{"ARCH2"}},
		},
	}
	files := map[string][]byte{
		"ml-main":      []byte("+Generated\n-Old Mod\n+Cool Mod\n+Core_separator\n"),
		"plugins-main": []byte("*CoolMod.esp\n"),
		"notes":        []byte("hello"),
		"patch-1":      makeDelta(t, iniOriginal, iniPatched),
		"image.png":    {0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0},
	}
	raw, _ := json.Marshal(modlist)
	files["modlist"] = raw

	p := filepath.Join(t.TempDir(), "Fixture.wabbajack")
	f, _ := os.Create(p)
	zw := zip.NewWriter(f)
	for name, data := range files {
		w, _ := zw.Create(name)
		w.Write(data)
	}
	zw.Close()
	f.Close()
	return p
}

func fomodArchive(t *testing.T) string {
	t.Helper()
	cfg := `<config><moduleName>Cool Mod</moduleName>
<requiredInstallFiles><file source="CoolMod.esp" destination="CoolMod.esp"/></requiredInstallFiles>
<installSteps order="Explicit"><installStep name="Look"><optionalFileGroups><group name="Style" type="SelectExactlyOne"><plugins order="Explicit">
<plugin name="Style A"><files><folder source="a" destination=""/></files><typeDescriptor><type name="Optional"/></typeDescriptor></plugin>
<plugin name="Style B"><files><folder source="b" destination=""/></files><typeDescriptor><type name="Optional"/></typeDescriptor></plugin>
</plugins></group></optionalFileGroups></installStep></installSteps></config>`
	p := filepath.Join(t.TempDir(), "Cool Mod-123-1-0.zip")
	f, _ := os.Create(p)
	zw := zip.NewWriter(f)
	for name, data := range map[string]string{
		"fomod/ModuleConfig.xml": cfg, "CoolMod.esp": "PLUGIN", "a/textures/cool.dds": "AAAA", "b/textures/cool.dds": "BBBB",
	} {
		w, _ := zw.Create(name)
		w.Write([]byte(data))
	}
	zw.Close()
	f.Close()
	return p
}

type client struct {
	t    *testing.T
	base string
}

func (c client) do(req *http.Request) (int, string) {
	c.t.Helper()
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(body)
}

func (c client) get(path string) (int, string) {
	req, _ := http.NewRequest("GET", c.base+path, nil)
	return c.do(req)
}

func (c client) upload(path, field, file string) (int, string) {
	c.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	w, _ := mw.CreateFormFile(field, filepath.Base(file))
	data, err := os.ReadFile(file)
	if err != nil {
		c.t.Fatal(err)
	}
	w.Write(data)
	mw.Close()
	req, _ := http.NewRequest("POST", c.base+path, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-Requested-With", "fetch")
	return c.do(req)
}

func mustContain(t *testing.T, what, body string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(body, w) {
			t.Errorf("%s: missing %q", what, w)
		}
	}
}

func firstMatch(t *testing.T, body, pattern string) string {
	t.Helper()
	m := regexp.MustCompile(pattern).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("pattern %q not found", pattern)
	}
	return m[1]
}

func TestEndToEnd(t *testing.T) {
	srv, err := New(t.TempDir(), func() {})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	ts := httptest.NewUnstartedServer(nil)
	ts.Config.Handler = srv.Handler(ts.Listener.Addr().String())
	ts.Start()
	defer ts.Close()
	c := client{t: t, base: ts.URL}

	// Import and follow the job until it is done.
	status, body := c.upload("/import", "file", fixture(t))
	if status != 200 {
		t.Fatalf("import: %d %s", status, body)
	}
	var job struct{ Job string }
	json.Unmarshal([]byte(body), &job)
	res, err := http.Get(ts.URL + "/import/" + job.Job + "/events")
	if err != nil {
		t.Fatal(err)
	}
	var id string
	sc := bufio.NewScanner(res.Body)
	for event := ""; sc.Scan(); {
		line := sc.Text()
		if strings.HasPrefix(line, "event: ") {
			event = strings.TrimPrefix(line, "event: ")
		} else if strings.HasPrefix(line, "data: ") && event == "done" {
			var done struct {
				ID     string
				Failed bool
			}
			json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &done)
			if done.Failed {
				t.Fatal("import failed")
			}
			id = done.ID
			break
		}
	}
	res.Body.Close()
	if id == "" {
		t.Fatal("no import result")
	}

	_, body = c.get("/")
	mustContain(t, "library", body, "Fixture List", "Tester", "Skyrim Special Edition", "/modlists/"+id)

	status, body = c.get("/modlists/" + id)
	if status != 200 {
		t.Fatalf("modlist page: %d", status)
	}
	mustContain(t, "modlist page", body, "Fixture List", "v1.2.3", "Core", "Cool Mod", "Generated", "Old Mod",
		"plugins.txt", "Stock Game", "A &lt;b&gt;test&lt;/b&gt; modlist", "https://example.com")
	if strings.Contains(body, "javascript:") {
		t.Error("unsafe readme URL rendered as a link")
	}
	coolMod := firstMatch(t, body, `data-name="cool mod" data-src="/mods/(\d+)"`)

	status, _ = c.get("/modlists/" + id + "/image")
	if status != 200 {
		t.Errorf("image: %d", status)
	}

	_, body = c.get("/mods/" + coolMod)
	mustContain(t, "mod fragment", body, "Cool Mod-123-1-0.7z", "https://www.nexusmods.com/skyrimspecialedition/mods/123",
		"file_id=456", "Compare with archive", "Modder")

	_, body = c.get("/mods/" + coolMod + "/files")
	mustContain(t, "files", body, `CoolMod.esp`, `textures\cool.dds`, "Apply patch", "patched")
	patchFile := firstMatch(t, body, `action="/files/(\d+)/patch"`)

	// Patch: correct source.
	src := filepath.Join(t.TempDir(), "cool.ini")
	os.WriteFile(src, iniOriginal, 0o644)
	status, body = c.upload("/files/"+patchFile+"/patch", "source", src)
	if status != 200 {
		t.Fatalf("patch: %d %s", status, body)
	}
	mustContain(t, "patch result", body, "matches the modlist exactly", "is the one this patch was made for", "fShadowDistance=8000")
	token := firstMatch(t, body, `href="/patched/([0-9a-f]+)"`)
	_, out := c.get("/patched/" + token)
	if out != string(iniPatched) {
		t.Errorf("patched output = %q", out)
	}

	// Compare with the archive, including FOMOD detection.
	status, body = c.upload("/mods/"+coolMod+"/compare", "archive", fomodArchive(t))
	if status != 200 {
		t.Fatalf("compare: %d %s", status, body)
	}
	mustContain(t, "compare", body, "Installer choices", "Style B", "certain", "not the exact archive",
		"Unchanged", `textures\cool.dds`, "Not installed by design", "not part of the chosen installer options",
		"Added", `SKSE\cool.ini`, "not found in the archive you chose")
	if regexp.MustCompile(`selected[^"]*"><span class="mark">✓</span>\s*<span class="pname">Style A`).MatchString(body) {
		t.Error("Style A should not be selected")
	}

	// Inline file download and profile file view.
	_, body = c.get("/modlists/" + id)
	genMod := firstMatch(t, body, `data-name="generated" data-src="/mods/(\d+)"`)
	_, body = c.get("/mods/" + genMod + "/files")
	inline := firstMatch(t, body, `href="/files/(\d+)"`)
	if _, out := c.get("/files/" + inline); out != "hello" {
		t.Errorf("inline download = %q", out)
	}

	_, body = c.get("/modlists/" + id + "/guide.md")
	mustContain(t, "markdown", body, "# Fixture List v1.2.3", "## Core", "**Cool Mod**", "~~Old Mod~~", "[Manual download]")

	// Cross-site POSTs are refused, however the browser labels them.
	for _, h := range []map[string]string{
		{"Origin": "https://evil.example"},
		{"Origin": "null"}, // sandboxed iframes on other sites
		{"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example"},
		{"Sec-Fetch-Site": "same-site"},
	} {
		req, _ := http.NewRequest("POST", ts.URL+"/modlists/"+id+"/delete", nil)
		for k, v := range h {
			req.Header.Set(k, v)
		}
		if status, _ := c.do(req); status != http.StatusForbidden {
			t.Errorf("delete with %v: %d, want 403", h, status)
		}
	}
	req, _ := http.NewRequest("GET", ts.URL+"/", nil)
	req.Host = "evil.example"
	if status, _ := c.do(req); status != http.StatusForbidden {
		t.Errorf("foreign host: %d", status)
	}

	// Delete removes the record and the stored file. This is what Chrome
	// sends for our own form: same-origin, possibly with Origin "null".
	req, _ = http.NewRequest("POST", ts.URL+"/modlists/"+id+"/delete", nil)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Origin", "null")
	if status, _ := c.do(req); status != 200 { // redirect followed to library
		t.Errorf("delete: %d", status)
	}
	if _, err := os.Stat(srv.listPath(id)); !os.IsNotExist(err) {
		t.Error("stored .wabbajack not removed")
	}
	if status, _ := c.get("/modlists/" + id); status != 404 {
		t.Errorf("deleted modlist: %d", status)
	}
}

func TestImportRejectsGarbage(t *testing.T) {
	srv, err := New(t.TempDir(), func() {})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	ts := httptest.NewUnstartedServer(nil)
	ts.Config.Handler = srv.Handler(ts.Listener.Addr().String())
	ts.Start()
	defer ts.Close()

	bad := filepath.Join(t.TempDir(), "bad.wabbajack")
	os.WriteFile(bad, []byte("not a zip"), 0o644)
	_, body := client{t: t, base: ts.URL}.upload("/import", "file", bad)
	var job struct{ Job string }
	json.Unmarshal([]byte(body), &job)
	res, _ := http.Get(ts.URL + "/import/" + job.Job + "/events")
	all, _ := io.ReadAll(res.Body)
	res.Body.Close()
	mustContain(t, "events", string(all), `"failed":true`, "not a valid .wabbajack file")
	entries, _ := os.ReadDir(srv.listDir)
	if len(entries) != 0 {
		t.Errorf("failed import left files behind: %v", entries)
	}
}

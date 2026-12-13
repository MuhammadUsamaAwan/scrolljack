package web

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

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

// A linked folder's .wabbajack files are read in place, and the library
// follows the folder as files are added, changed, broken and deleted.
func TestLinkedFolder(t *testing.T) {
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

	post := func(path string, form url.Values) int {
		req, _ := http.NewRequest("POST", ts.URL+path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		status, _ := c.do(req)
		return status
	}
	// sync loads the library, follows the folder sync it starts (if any) and
	// returns the library as it is afterwards.
	sync := func() (log string, failed bool, library string) {
		_, body := c.get("/")
		if m := regexp.MustCompile(`data-sync="(\w+)"`).FindStringSubmatch(body); m != nil {
			res, err := http.Get(ts.URL + "/import/" + m[1] + "/events")
			if err != nil {
				t.Fatal(err)
			}
			all, _ := io.ReadAll(res.Body)
			res.Body.Close()
			log, failed = string(all), strings.Contains(string(all), `"failed":true`)
		}
		_, library = c.get("/")
		if strings.Contains(library, "data-sync=") {
			t.Fatal("library still syncing after a sync finished")
		}
		return log, failed, library
	}

	dir := t.TempDir()
	list := filepath.Join(dir, "fixture.wabbajack")
	data, _ := os.ReadFile(fixture(t))
	os.WriteFile(list, data, 0o644)

	if status := post("/folders", url.Values{"path": {"relative/path"}}); status != 500 {
		t.Errorf("relative folder accepted: %d", status)
	}
	srv.pickFolder = func(context.Context) (string, error) { return "", nil }
	if status := post("/folders/pick", nil); status != 200 {
		t.Errorf("cancelled dialog: %d", status)
	}
	if _, body := c.get("/"); strings.Contains(body, "folder-list") {
		t.Error("cancelled dialog added a folder")
	}
	srv.pickFolder = func(context.Context) (string, error) { return dir, nil }
	if status := post("/folders/pick", nil); status != 200 {
		t.Fatalf("pick folder: %d", status)
	}
	// A typed path, quoted as Explorer copies it, is the same folder.
	if status := post("/folders", url.Values{"path": {`"` + dir + `"`}}); status != 200 {
		t.Fatalf("add folder: %d", status)
	}
	log, failed, library := sync()
	if failed {
		t.Fatalf("sync failed: %s", log)
	}
	mustContain(t, "library", library, "Fixture List", "Linked", dir)
	if entries, _ := os.ReadDir(srv.listDir); len(entries) != 0 {
		t.Errorf("linked file was copied: %v", entries)
	}
	id := firstMatch(t, library, `href="/modlists/(\w+)"`)
	_, page := c.get("/modlists/" + id)
	if strings.Contains(page, "/delete") {
		t.Error("linked modlist offers Delete")
	}
	profileFile := firstMatch(t, page, `href="/profile-files/(\d+)`)
	if status, body := c.get("/profile-files/" + profileFile + "?view=1"); status != 200 || !strings.Contains(body, "Cool Mod") {
		t.Errorf("profile file from linked list: %d %s", status, body)
	}

	// Wabbajack overwrites the file on an update: same id, new contents.
	later := time.Now().Add(time.Hour)
	os.Chtimes(list, later, later)
	if status, body := c.get("/profile-files/" + profileFile + "?view=1"); status == 200 {
		t.Errorf("stale data served from a changed file: %s", body)
	}
	if log, failed, _ := sync(); failed || !strings.Contains(log, "has changed") {
		t.Errorf("changed file not re-imported: %s", log)
	}
	if status, _ := c.get("/modlists/" + id); status != 200 {
		t.Errorf("re-imported modlist changed id: %d", status)
	}

	// A broken file fails once and isn't retried until it changes again.
	bad := filepath.Join(dir, "bad.wabbajack")
	os.WriteFile(bad, []byte("not a zip"), 0o644)
	if log, failed, _ := sync(); !failed || !strings.Contains(log, "not a valid .wabbajack file") {
		t.Errorf("broken file: %s", log)
	}
	if log, _, _ := sync(); log != "" {
		t.Errorf("broken file retried: %s", log)
	}
	os.Remove(bad)

	// A deleted file leaves the library.
	os.Remove(list)
	if status, _ := c.get("/modlists/" + id); status != 200 { // redirected to the library
		t.Errorf("deleted file: %d", status)
	}
	if _, _, library := sync(); strings.Contains(library, "Fixture List") {
		t.Error("deleted file still in the library")
	}

	// Removing the folder removes its lists.
	os.WriteFile(list, data, 0o644)
	if _, _, library := sync(); !strings.Contains(library, "Fixture List") {
		t.Fatal("re-added file not imported")
	}
	if status := post("/folders/remove", url.Values{"path": {dir}}); status != 200 {
		t.Fatalf("remove folder: %d", status)
	}
	if _, _, library := sync(); strings.Contains(library, "Fixture List") || strings.Contains(library, "folder-list") {
		t.Error("removed folder's list still in the library")
	}
}

package workbench

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/version"
)

// A plugin's page is served only under its own secret path, only from
// inside the plugin, and with headers that leave it nothing but its own
// files to load.
func TestPluginViewFilesAreServedConfined(t *testing.T) {
	s := &Server{profile: t.TempDir(), token: "test-token-test-token-test-token-0123", origin: "http://localhost:1234"}
	dir := filepath.Join(s.hostPluginDir(), "notes")
	write := func(name, content string) {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(hostbridge.ManifestFile, `{"name":"notes","version":"1","description":"A plugin.","permissions":[],"engines":{"cage":">=0.1.0"},"kind":"host",
		"contributes":{"views":[{"id":"main","title":"Notes","entry":"view/index.html"}]}}`)
	write("view/index.html", "<p>page</p>")
	write("view/app.js", "1")
	write("secret.txt", "outside the page's folder")
	if err := s.setHostPluginAlways("notes", "", true); err == nil {
		t.Fatal("a static page received a Claude tool grant")
	}
	linkErr := os.Symlink(filepath.Join(dir, "secret.txt"), filepath.Join(dir, "view", "link.js"))
	get := func(path string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		s.servePluginView(recorder, httptest.NewRequest("GET", path, nil))
		return recorder
	}
	base := s.hostViewURL("notes", "main")
	if !strings.HasPrefix(base, "/plugin-views/notes/") || !strings.HasSuffix(base, "/main/") {
		t.Fatalf("address %s", base)
	}
	page := get(base)
	policy := page.Header().Get("Content-Security-Policy")
	if page.Code != 200 || page.Body.String() != "<p>page</p>" || !strings.HasPrefix(page.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("page: %d %q %q", page.Code, page.Body, page.Header().Get("Content-Type"))
	}
	for _, want := range []string{"default-src 'none'", "connect-src 'none'", "script-src http://localhost:1234/plugin-views/notes/;", "frame-ancestors http://localhost:1234", "form-action 'none'", "base-uri 'none'", "sandbox allow-scripts"} {
		if !strings.Contains(policy, want) {
			t.Errorf("policy lacks %q: %s", want, policy)
		}
	}
	if page.Header().Get("X-Frame-Options") != "" || page.Header().Get("X-Content-Type-Options") != "nosniff" || page.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("headers %v", page.Header())
	}
	if page.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Error("fonts and module scripts could not be fetched by the page")
	}
	if script := get(base + "app.js"); script.Code != 200 || script.Body.String() != "1" || script.Header().Get("Content-Type") != "text/javascript; charset=utf-8" {
		t.Fatalf("script: %d", script.Code)
	}
	for name, path := range map[string]string{
		"another key":        strings.Replace(base, s.hostViewKey("notes"), strings.Repeat("0", 32), 1),
		"a link out":         base + "link.js",
		"above the folder":   base + "../secret.txt",
		"encoded above":      base + "..%2fsecret.txt",
		"the manifest":       base + "../plugin.json",
		"an unknown page":    strings.Replace(base, "/main/", "/other/", 1),
		"an unknown plugin":  s.hostViewURL("missing", "main"),
		"a folder":           base + "sub/",
		"without the folder": strings.TrimSuffix(base, "/"),
	} {
		if name == "a link out" && linkErr != nil {
			continue
		}
		if response := get(path); response.Code != 404 {
			t.Errorf("%s: %d %q", name, response.Code, response.Body)
		}
	}
	if post := httptest.NewRecorder(); true {
		s.servePluginView(post, httptest.NewRequest("POST", base, nil))
		if post.Code != 404 {
			t.Errorf("POST: %d", post.Code)
		}
	}
	// The desktop window's own process, with a folder of its own, serves the
	// same address: it finds the plugins and the key beside the
	// environment's configuration.
	entry := &Server{profile: t.TempDir(), token: "another-token-another-token-another-0", origin: "http://localhost:4321",
		desktopEntry: true, appUpdateConfigPath: filepath.Join(s.profile, "config.json")}
	shown := httptest.NewRecorder()
	entry.servePluginView(shown, httptest.NewRequest("GET", base, nil))
	if shown.Code != 200 || !strings.Contains(shown.Header().Get("Content-Security-Policy"), "frame-ancestors http://localhost:4321") {
		t.Fatalf("the desktop window's process: %d %s", shown.Code, shown.Header().Get("Content-Security-Policy"))
	}
	if info, err := os.Stat(filepath.Join(s.profile, "plugin-views.key")); err != nil || info.Mode().Perm() != 0o600 && os.PathSeparator == '/' {
		t.Fatalf("key file: %v %v", info, err)
	}
	// Turned off, the plugin's pages are gone and no address is given out.
	s.preferences.HostPluginsOff = "notes"
	if response := get(base); response.Code != http.StatusNotFound {
		t.Errorf("a plugin turned off still served its page: %d", response.Code)
	}
	for _, plugin := range s.hostToolsView().Plugins {
		if plugin.Name == "notes" && (plugin.Contributes == nil || plugin.Contributes.Views[0].URL != "") {
			t.Errorf("address given for a plugin turned off: %+v", plugin.Contributes)
		}
	}
	s.preferences.HostPluginsOff = ""
	for _, enabled := range []bool{false, true} {
		s.preferences.HostTools = enabled
		found := false
		for _, plugin := range s.hostToolsView().Plugins {
			if plugin.Name == "notes" {
				found = plugin.Contributes.Views[0].URL == base
			}
		}
		if !found {
			t.Errorf("static page missing with Claude tools enabled=%t", enabled)
		}
	}
	if linkErr != nil {
		t.Skip("symlink unavailable, the link out of the folder was not checked: " + linkErr.Error())
	}
}

func TestHostPageCanCallItsServerWithoutServingClaude(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is unavailable")
	}
	s := &Server{profile: t.TempDir(), token: randomToken(), ready: true, hostToolsRemoved: true}
	defer s.closeHostTools()
	if err := hostbridge.InstallFromCatalog("clock", s.hostPluginDir()); err != nil {
		t.Fatal(err)
	}
	// The original clock is only for Claude. Adding a bound view gives
	// the workbench a reason to start that same server.
	if err := s.ensureHostTools(); err != nil {
		t.Fatal(err)
	}
	if s.hostToolsView().Plugins[1].Loaded {
		t.Fatal("started a Claude-only plugin with Claude tools off")
	}
	path := filepath.Join(s.hostPluginDir(), "clock", hostbridge.ManifestFile)
	manifest := `{"name":"clock","version":"1","description":"Clock.","permissions":[],"engines":{"cage":">=0.1.0"},"kind":"host",
		"contributes":{"mcpServers":[{"id":"main","command":["python3","server.py"]}],
		"views":[{"id":"time","title":"Time","entry":"view/index.html","server":"main"}]}}`
	if err := os.WriteFile(path, []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	reload := httptest.NewRecorder()
	s.setHostTools(reload, trustedPluginRequest(s, http.MethodPost, "/api/host-tools", `{"reload":true}`))
	if reload.Code != http.StatusOK {
		t.Fatalf("reload: %d %s", reload.Code, reload.Body)
	}
	view := s.hostToolsView()
	if view.Enabled || view.Running || s.hostTools.bridge != nil {
		t.Fatal("starting the page exposed tools to Claude")
	}
	if len(view.Plugins) != 2 || !view.Plugins[1].Loaded || view.Plugins[1].Always || view.Plugins[1].Contributes.Views[0].URL == "" {
		t.Fatalf("clock page unavailable: %+v", view.Plugins)
	}
	call := func(trusted bool) *httptest.ResponseRecorder {
		const body = `{"plugin":"clock","view":"time","method":"tools/call","name":"current_time","arguments":{}}`
		req := trustedPluginRequest(s, http.MethodPost, "/api/host-tools/call", body)
		if !trusted {
			req.Header.Del("Cookie")
		}
		rec := httptest.NewRecorder()
		s.callHostTool(rec, req)
		return rec
	}
	if rec := call(false); rec.Code != http.StatusForbidden {
		t.Fatalf("untrusted call: %d %s", rec.Code, rec.Body)
	}
	if rec := call(true); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"text"`) {
		t.Fatalf("trusted call: %d %s", rec.Code, rec.Body)
	}
	if s.hostToolsView().Plugins[1].Always {
		t.Fatal("using the page granted Claude access")
	}
	if err := os.WriteFile(path, []byte(strings.ReplaceAll(manifest, `"main"`, `"replacement"`)), 0o644); err != nil {
		t.Fatal(err)
	}
	if rec := call(true); rec.Code != http.StatusForbidden {
		t.Fatalf("changed binding reached the old server: %d %s", rec.Code, rec.Body)
	}
	if err := os.WriteFile(path, []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s.setHostPluginOn("clock", false); err != nil {
		t.Fatal(err)
	}
	if rec := call(true); rec.Code != http.StatusForbidden {
		t.Fatalf("disabled plugin: %d %s", rec.Code, rec.Body)
	}
}

// A page's call needs a page of an enabled plugin, a server behind it, and
// a plugin that is running.
func TestPluginViewCallsAreChecked(t *testing.T) {
	s := &Server{profile: t.TempDir(), token: "test-token-test-token-test-token-0123", origin: "http://localhost:1234"}
	dir := filepath.Join(s.hostPluginDir(), "notes")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"name":"notes","version":"1","description":"A plugin.","permissions":[],"engines":{"cage":">=0.1.0"},"kind":"guest",
		"contributes":{"mcpServers":[{"id":"main","command":["x"]}],
		"views":[{"id":"bound","title":"A","entry":"a.html","server":"main"},{"id":"static","title":"B","entry":"b.html"}]}}`
	if err := os.WriteFile(filepath.Join(dir, hostbridge.ManifestFile), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	call := func(body string) (int, string) {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest("POST", "/api/host-tools/call", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		s.callHostTool(recorder, request)
		return recorder.Code, recorder.Body.String()
	}
	for name, c := range map[string]struct {
		body string
		code string
	}{
		"another plugin's page": {`{"plugin":"other","view":"bound","method":"tools/list"}`, "-32002"},
		"an unknown page":       {`{"plugin":"notes","view":"none","method":"tools/list"}`, "-32002"},
		"a page with no server": {`{"plugin":"notes","view":"static","method":"tools/list"}`, "-32003"},
		"a plugin not running":  {`{"plugin":"notes","view":"bound","method":"tools/call","name":"x"}`, "-32003"},
	} {
		if status, body := call(c.body); status < 400 || !strings.Contains(body, c.code) {
			t.Errorf("%s: %d %s", name, status, body)
		}
	}
}

func TestFloatingPluginViewMetadataExposed(t *testing.T) {
	// The view needs the first version that reads presentation, whatever
	// version this checkout builds.
	built := version.Version
	version.Version = "0.2.1"
	t.Cleanup(func() { version.Version = built })
	s := &Server{profile: t.TempDir(), token: "test-token-test-token-test-token-0123", origin: "http://localhost:1234"}
	dir := filepath.Join(s.hostPluginDir(), "hud")
	if err := os.MkdirAll(filepath.Join(dir, "view"), 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"name":"hud","version":"0.2.0","description":"Floating HUD.","permissions":[],"engines":{"cage":">=0.2.1"},"kind":"guest",
		"contributes":{"views":[{"id":"hud","title":"HUD","entry":"view/index.html","presentation":"floating","width":312,"height":264}]}}`
	if err := os.WriteFile(filepath.Join(dir, hostbridge.ManifestFile), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "view", "index.html"), []byte("<p>hud</p>"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, plugin := range s.hostToolsView().Plugins {
		if plugin.Name != "hud" {
			continue
		}
		if plugin.Contributes == nil || len(plugin.Contributes.Views) != 1 {
			t.Fatalf("views: %+v", plugin.Contributes)
		}
		v := plugin.Contributes.Views[0]
		if v.Presentation != hostbridge.ViewPresentationFloating || v.Width != 312 || v.Height != 264 || v.URL == "" {
			t.Fatalf("floating view = %+v", v)
		}
		return
	}
	t.Fatal("hud plugin not found in hostToolsView")
}

// A migration preview or disk backup belongs to the desktop, including
// while the environment is stopped or reconnecting.
func TestHostPageSurvivesEnvironmentStop(t *testing.T) {
	t.Setenv("TEST_PLUGIN_SERVE", "portable")
	s := &Server{profile: t.TempDir(), token: randomToken(), preferences: Preferences{HostTools: true}, hostToolsRemoved: true}
	defer s.closeHostTools()
	dir := filepath.Join(s.hostPluginDir(), "portable")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command, _ := json.Marshal([]string{exe, "portable"})
	manifest := `{"name":"portable","version":"1","description":"Portable.","permissions":[],"engines":{"cage":">=0.1.0"},"kind":"host",
		"contributes":{"mcpServers":[{"id":"main","command":` + string(command) + `}],
		"views":[{"id":"main","title":"Portable","entry":"view/index.html","server":"main"}]}}`
	if err := os.WriteFile(filepath.Join(dir, hostbridge.ManifestFile), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	call := func(trusted bool, want int) string {
		t.Helper()
		req := trustedPluginRequest(s, "POST", "/api/host-tools/call", `{"plugin":"portable","view":"main","method":"tools/call","name":"portable_where","arguments":{"slow":false}}`)
		if !trusted {
			req.Header.Del("Cookie")
		}
		rec := httptest.NewRecorder()
		s.callHostTool(rec, req)
		if rec.Code != want || want == http.StatusOK && !strings.Contains(rec.Body.String(), "portable|") {
			t.Fatalf("page call: %d %s", rec.Code, rec.Body)
		}
		return rec.Body.String()
	}
	call(false, http.StatusForbidden)
	if s.hostToolsView().Plugins[1].Loaded {
		t.Fatal("untrusted page started a process")
	}
	// First use must finish while the installer still holds the VM lock.
	s.op.Lock()
	release := time.AfterFunc(5*time.Second, s.op.Unlock)
	before := call(true, http.StatusOK)
	if !release.Stop() {
		t.Fatal("first page call waited for environment setup")
	}
	s.op.Unlock()
	if view := s.hostToolsView(); view.Running || !view.Plugins[1].Loaded || view.Plugins[1].Always {
		t.Fatalf("offline plugin state: %+v", view)
	}
	// Attach in page-only mode so this test needs no SSH connection.
	s.ready, s.preferences.HostTools = true, false
	if err := s.ensureHostTools(); err != nil {
		t.Fatal(err)
	}
	if call(true, http.StatusOK) != before {
		t.Fatal("attaching restarted the page")
	}
	if err := s.stopEnvironment(); err != nil {
		t.Fatal(err)
	}
	if call(true, http.StatusOK) != before {
		t.Fatal("stopping restarted the page")
	}
	active := s.loadedPlugin("portable")
	disable := httptest.NewRecorder()
	s.setHostTools(disable, trustedPluginRequest(s, "POST", "/api/host-tools", `{"plugin":"portable","on":false}`))
	if disable.Code != http.StatusOK {
		t.Fatal(disable.Body.String())
	}
	call(true, http.StatusForbidden)
	if active.Running() {
		t.Fatal("disabling the plugin left its service running")
	}
}

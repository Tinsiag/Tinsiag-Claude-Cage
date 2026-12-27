package workbench

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/remotehost"
)

func TestServerEntryRequiresControllerConfig(t *testing.T) {
	s := testServer(t)
	s.instanceID = randomToken()
	serveAgentController(t, s)
	if _, err := ServerEntry(filepath.Join(s.profile, "other.json")); err == nil {
		t.Fatal("a different configuration in the same directory got a remote ticket")
	}
	entry, err := ServerEntry(s.configPath)
	if err != nil || entry.InstanceID != s.instanceID || entry.Ticket == "" {
		t.Fatalf("matching configuration could not connect: %v", err)
	}
}

func TestSSHAcceptsRunningHostManifest(t *testing.T) {
	s := testServer(t)
	s.instanceID = randomToken()
	w := httptest.NewRecorder()
	s.remoteManifest(w, httptest.NewRequest("GET", "/api/remote/manifest", nil))
	var m remotehost.ServerManifest
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	// ServerEntry adds the one-time launch ticket after reading the manifest.
	m.Ticket = randomToken()
	if err := remotehost.ValidateManifest(m); err != nil {
		t.Fatalf("%s/%s manifest rejected: %v", m.Platform, m.Runtime, err)
	}
	if m.Platform != runtime.GOOS || m.Runtime != "lima" || m.Capabilities["client_project_share"] {
		t.Fatalf("unexpected running desktop manifest: %+v", m)
	}

	for _, tc := range []struct {
		platform string
		kind     string
		share    bool
	}{
		{"linux", "container", true},
		{"linux", "lima", false},
		{"darwin", "lima", false},
		{"windows", "lima", false},
	} {
		raw, err := json.Marshal(newRemoteEntry(s.instanceID, tc.platform, tc.kind, s.origin))
		if err != nil {
			t.Fatal(err)
		}
		var produced remotehost.ServerManifest
		if err := json.Unmarshal(raw, &produced); err != nil {
			t.Fatal(err)
		}
		produced.Ticket = randomToken()
		if err := remotehost.ValidateManifest(produced); err != nil {
			t.Fatalf("%s/%s manifest rejected: %v", tc.platform, tc.kind, err)
		}
		if produced.Capabilities["client_project_share"] != tc.share {
			t.Fatalf("%s/%s client_project_share = %v, want %v", tc.platform, tc.kind, produced.Capabilities["client_project_share"], tc.share)
		}
	}
}

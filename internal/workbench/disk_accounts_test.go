package workbench

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestRestoreDiskAccountsKeepsDirectoryOwnershipWithoutRoutes(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	raw := []byte(`{"accounts":[{"id":"123456789012345678901234","source":"managed","profile_id":"000000000000000000000001","browser_profile":true,"browser_instance_id":"000000000000000000000002","desktop_instance_id":"000000000000000000000002","proxy_node_id":"private-route"}]}`)
	if err := os.WriteFile(filepath.Join(src, "claude-accounts.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	data, err := DiskAccounts(src)
	if err != nil || bytes.Contains(data, []byte("private-route")) {
		t.Fatalf("archive routing: %v", err)
	}
	if err = RestoreDiskAccounts(dst, data); err != nil {
		t.Fatal(err)
	}
	s := &Server{profile: dst}
	got, err := s.loadClaudeAccounts()
	if err != nil || len(got.Accounts) != 1 || got.Accounts[0].guestID() != "000000000000000000000001" || got.Accounts[0].BrowserInstanceID != "000000000000000000000002" {
		t.Fatalf("bindings changed: %v", err)
	}
	if err = RestoreDiskAccounts(dst, data); err == nil {
		t.Fatal("replaced existing registry")
	}
}

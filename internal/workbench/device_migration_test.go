package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/guestprofile"
	"github.com/Lee-xeo/Claude-Cage/shared/guestidentity"
)

func TestDeviceMigrationProtectsAccountsAndResumesInterruptedRestart(t *testing.T) {
	t.Run("default", func(t *testing.T) {
		s := testServer(t)
		testDeviceMigrationRestart(t, s, s.profile)
	})
	t.Run("moved", func(t *testing.T) {
		s := testServer(t)
		previous, err := cage.GetStorageLocation(s.profile)
		if err != nil {
			t.Fatal(err)
		}
		loc, err := cage.MoveStorage(t.Context(), s.profile, filepath.Join(t.TempDir(), "独立 磁盘"), previous, nil)
		if err != nil {
			t.Fatal(err)
		}
		testDeviceMigrationRestart(t, s, loc.Directory)
	})
}

func testDeviceMigrationRestart(t *testing.T, s *Server, storage string) {
	t.Helper()
	s.ready = true
	profile, err := guestprofile.Create(s.profile, guestprofile.Options{})
	if err != nil {
		t.Fatal(err)
	}
	before, err := guestidentity.New()
	if err != nil {
		t.Fatal(err)
	}
	before.Hostname = profile.Hostname
	target, err := guestidentity.New()
	if err != nil {
		t.Fatal(err)
	}
	input := deviceImport{Device: guestprofile.Migration{Hardware: *target, MachineID: strings.Repeat("a", 32)}, Width: 1600, Height: 900}
	input.Display.Width, input.Display.Height = 1200, 800
	input.Display.WebGL, input.Display.Canvas = "native", "blocked"
	data, _ := json.Marshal(input)
	const endpoint = "/api/environment/device-reset/import?connection=local"
	post := func() Job {
		w := desktopRequestForTest(s, "POST", endpoint, data)
		if w.Code != 200 {
			t.Fatalf("post: %d %s", w.Code, w.Body.String())
		}
		return waitDeviceResetJob(t, s)
	}
	id := before
	writes, stops := 0, 0
	s.deviceReset = deviceResetHooks{
		currentLima: func(context.Context, string) (guestprofile.IdentityInfo, error) {
			return guestprofile.IdentityInfo{Identity: id}, nil
		},
		rotateLima: func(_ context.Context, _ string, next *guestidentity.Identity) (*guestidentity.Identity, bool, error) {
			id = next
			return before, false, nil
		},
		stopEnv: func() error { stops++; return nil },
		startEnv: func(bool) error {
			if stops == 1 {
				return errors.New("interrupted")
			}
			return nil
		},
		runGuestReset: func(_ context.Context, in map[string]any) ([]byte, error) {
			if in["action"] == "verify_migration" {
				return []byte(`{"matches":true}`), nil
			}
			if in["action"] != "migrate" || in["machine_id"] != input.Device.MachineID || in["items"] != nil {
				return nil, errors.New("unexpected guest changes")
			}
			writes++
			return []byte(`{"status":"ok","os_rotated":true}`), nil
		},
	}
	if err := s.saveClaudeAccounts(claudeAccountList{Accounts: []claudeAccount{{ID: strings.Repeat("b", 24), Source: "managed", Label: "Existing", Number: 1}}}); err != nil {
		t.Fatal(err)
	}
	if job := post(); job.Error == "" || writes != 0 || stops != 0 {
		t.Fatal("existing account was not protected")
	}
	if err := s.saveClaudeAccounts(claudeAccountList{Accounts: []claudeAccount{}}); err != nil {
		t.Fatal(err)
	}
	if job := post(); job.Error == "" || writes != 1 || stops != 1 {
		t.Fatalf("failed restart not reported: %+v", job)
	}
	marker := filepath.Join(storage, "state", "pending-device-import.json")
	if _, err := os.Stat(marker); err != nil {
		t.Fatal(err)
	}
	if job := post(); job.Error != "" || writes != 1 || *id != *target {
		t.Fatalf("resume failed: %+v", job)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("pending marker left behind")
	}
	updated, err := guestprofile.Load(s.profile)
	if err != nil || updated.Username != profile.Username || updated.ExtensionSuffix != profile.ExtensionSuffix || updated.DisplayWidth != 1600 || updated.Canvas != "blocked" {
		t.Fatal("migration lost local data or display settings")
	}
}

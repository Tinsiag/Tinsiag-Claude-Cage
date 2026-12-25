//go:build !cage_cloud

package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filippo.io/age"
	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/guestprofile"
	"github.com/Lee-xeo/Claude-Cage/internal/vm"
	"github.com/Lee-xeo/Claude-Cage/shared/guestidentity"
)

type migrationFixture struct{ info vm.IdentityInfo }

func (s migrationFixture) CurrentIdentity(context.Context, string) (vm.IdentityInfo, error) {
	return s.info, nil
}
func (s migrationFixture) Shell(_ context.Context, _ string, options vm.ShellOpts) (int, error) {
	io.WriteString(options.Stdout, strings.Repeat("a", 32)+"\n")
	return 0, nil
}
func TestMigrationSnapshotAndOfflineBackup(t *testing.T) {
	id, err := guestidentity.New()
	if err != nil {
		t.Fatal(err)
	}
	p, err := guestprofile.New(guestprofile.Options{Hostname: id.Hostname})
	if err != nil {
		t.Fatal(err)
	}
	cfg := cage.DefaultConfig()
	cfg.ProxyURL = "socks5://private.example:8888"
	cfg.GuestProfile = p
	var buf bytes.Buffer
	source := migrationFixture{vm.IdentityInfo{Identity: id}}
	if err := migrationSnapshot(source, "current", cfg, &buf); err != nil {
		t.Fatal(err)
	}
	var snapshot struct{ Migration guestprofile.Migration }
	if json.Unmarshal(buf.Bytes(), &snapshot) != nil || snapshot.Migration.Hardware != *id || snapshot.Migration.MachineID != strings.Repeat("a", 32) || strings.Contains(buf.String(), "private.example") {
		t.Fatal("incorrect device snapshot")
	}
	dir := t.TempDir()
	for _, name := range []string{"disk", "basedisk", "proxy.yaml", "lima.yaml", "vz-identifier"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("contents-"+name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	inst := &vm.Instance{Status: vm.Running, Dir: dir}
	buf.Reset()
	const pass = "offline-test"
	if err := diskArchive(&buf, pass, inst, source.info, cfg, nil); err == nil || buf.Len() != 0 {
		t.Fatal("live backup allowed")
	}
	inst.Status = vm.Stopped
	if err := diskArchive(&buf, pass, inst, source.info, cfg, nil); err != nil {
		t.Fatal(err)
	}
	identity, err := age.NewScryptIdentity(pass)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := age.Decrypt(&buf, identity)
	if err != nil {
		t.Fatal(err)
	}
	compressed, err := gzip.NewReader(raw)
	if err != nil {
		t.Fatal(err)
	}
	defer compressed.Close()
	archive := tar.NewReader(compressed)
	got := map[string]string{}
	for {
		h, err := archive.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(archive)
		if err != nil {
			t.Fatal(err)
		}
		got[h.Name] = string(data)
	}
	if _, err := io.Copy(io.Discard, compressed); err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 || strings.Contains(got["device.json"], "private.example") || !strings.Contains(got["device.json"], id.UUID) || got["disk"] != "contents-disk" || got["basedisk"] != "contents-basedisk" || got["vz-identifier"] != "contents-vz-identifier" {
		t.Fatal("archive contents differ from disk backup selection")
	}
}

func TestDiskArchiveRestoresDataAndChecksFinalAuthentication(t *testing.T) {
	id, err := guestidentity.New()
	if err != nil {
		t.Fatal(err)
	}
	p, err := guestprofile.New(guestprofile.Options{Hostname: id.Hostname})
	if err != nil {
		t.Fatal(err)
	}
	const password = "test-backup-only"
	source := t.TempDir()
	disk := append([]byte("start"), make([]byte, 1024*1024)...)
	if err = os.WriteFile(filepath.Join(source, "disk"), disk, 0600); err != nil {
		t.Fatal(err)
	}
	inst := &vm.Instance{Dir: source, Status: vm.Stopped, VMType: "vz", Arch: "aarch64"}
	var archive bytes.Buffer
	if err = diskArchive(&archive, password, inst, vm.IdentityInfo{Identity: id}, cage.Config{GuestProfile: p, Timezone: "Asia/Kuala_Lumpur", ProxyURL: "PRIVATE"}, []byte(`{"accounts":[]}`)); err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	manifest, err := extractDisk(bytes.NewReader(archive.Bytes()), password, dst)
	if err != nil || manifest.Hardware == nil || *manifest.Hardware != *id || manifest.Profile.Username != p.Username || manifest.Arch != inst.Arch || manifest.TimeZone != "Asia/Kuala_Lumpur" || len(manifest.Accounts) == 0 {
		t.Fatalf("manifest: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dst, "disk"))
	if err != nil || !bytes.Equal(got, disk) {
		t.Fatalf("disk: %v", err)
	}
	for _, bad := range []struct {
		password string
		data     []byte
	}{{"bad", archive.Bytes()}, {password, archive.Bytes()[:archive.Len()-1]}} {
		if _, err = extractDisk(bytes.NewReader(bad.data), bad.password, t.TempDir()); err == nil {
			t.Fatal("accepted unauthenticated archive")
		}
	}
}
func TestRestoreRejectsExternalBackingFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "disk")
	header := make([]byte, 120)
	copy(header, "QFI\xfb")
	header[7] = 3
	header[15] = 80
	header[19] = 8
	copy(header[80:], "../other")
	if err := os.WriteFile(path, header, 0600); err != nil {
		t.Fatal(err)
	}
	if checkDiskLinks(path, true) == nil {
		t.Fatal("accepted external file")
	}
	header[15], header[19], header[79] = 0, 0, 4
	if err := os.WriteFile(path, header, 0600); err != nil {
		t.Fatal(err)
	}
	if checkDiskLinks(path, true) == nil {
		t.Fatal("accepted external data")
	}
}

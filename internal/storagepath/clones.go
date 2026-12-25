package storagepath

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// A clone is a peer of all other clones even when created from one of them.
// Short directory names leave room for Lima's Unix sockets. Names are never
// interpreted as paths. Equal names compete for the same atomic publication.
type Clone struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

const CloneRecord = "clone.json"

func NewClone(name string) (Clone, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 32 || strings.IndexFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
		return Clone{}, errors.New("分身名称须为 1 到 32 个可显示字符")
	}
	key := sha256.Sum256([]byte(norm.NFC.String(cases.Fold().String(name))))
	return Clone{ID: hex.EncodeToString(key[:5]), Name: name}, nil
}

func realDirectory(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir() && info.Mode()&(os.ModeSymlink|os.ModeIrregular) == 0
}

func ReadClone(profile string) (Clone, bool) {
	id := filepath.Base(profile)
	parent := filepath.Dir(profile)
	if filepath.Base(parent) != "clones" || len(id) != 10 || strings.Trim(id, "0123456789abcdef") != "" || !realDirectory(parent) || !realDirectory(profile) {
		return Clone{}, false
	}
	path := filepath.Join(profile, CloneRecord)
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() || info.Size() > 1024 {
		return Clone{}, false
	}
	var saved Clone
	b, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(b, &saved) != nil || saved.ID != id {
		return Clone{}, false
	}
	expected, err := NewClone(saved.Name)
	return saved, err == nil && saved == expected
}

func CloneRoot(profile string) string {
	if _, ok := ReadClone(profile); ok {
		return filepath.Dir(filepath.Dir(profile))
	}
	return profile
}

func ListClones(root string) ([]Clone, error) {
	dir := filepath.Join(root, "clones")
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	clones := []Clone{}
	for _, entry := range entries {
		if item, ok := ReadClone(filepath.Join(dir, entry.Name())); ok {
			clones = append(clones, item)
		}
	}
	return clones, nil
}

package workbench

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

// Separate folders connect at the same time. A folder in or around an earlier
// one connects after it, because the later mount covers the earlier one.
func TestProjectFoldersConnectTogetherExceptNestedOnes(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	inner, outer := filepath.Join(root, "a", "inner"), filepath.Join(root, "a")
	other, broken := filepath.Join(root, "b"), filepath.Join(root, "c")
	folders := []string{inner, outer, other, broken, filepath.Join(outer, "second")}

	var mu sync.Mutex
	var finished []string
	together := make(chan struct{})
	waiting := 0
	refused := errors.New("refused")
	result := connectShares(folders, func(path string) error {
		if path == inner || path == other || path == broken {
			mu.Lock()
			if waiting++; waiting == 3 {
				close(together)
			}
			mu.Unlock()
			select {
			case <-together:
			case <-time.After(10 * time.Second):
				t.Errorf("%s was connected alone", path)
			}
		}
		mu.Lock()
		finished = append(finished, path)
		mu.Unlock()
		if path == broken {
			return refused
		}
		return nil
	})
	if len(finished) != len(folders) || !slices.Equal(finished[3:], []string{outer, folders[4]}) {
		t.Fatalf("nested folders lost their order: %v", finished)
	}
	for i, err := range result {
		if (folders[i] == broken) != errors.Is(err, refused) {
			t.Fatalf("%s: got %v", folders[i], err)
		}
	}
}

// The copy of the plugin list made while connecting does not wait again for a
// list that could not be read while the environment was starting.
func TestGuestMarketCopyDoesNotWaitForAnUnreachableList(t *testing.T) {
	s := testServer(t)
	failed := time.Now()
	s.hostMarket.failed = failed
	if len(s.guestMarketCatalogJSON(t.Context())) == 0 {
		t.Fatal("no list for the environment")
	}
	if !s.hostMarket.failed.Equal(failed) {
		t.Fatal("the list was asked for again")
	}
	s.hostMarket.entries = []hostbridge.MarketEntry{{Name: "clock", Version: "1.0.0"}}
	if raw := string(s.guestMarketCatalogJSON(t.Context())); !strings.Contains(raw, `"clock"`) {
		t.Fatalf("a list read earlier was not used: %s", raw)
	}
}

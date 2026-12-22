package appupdate

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/version"
)

func aboutClient(t *testing.T, handle func(*http.Request) (int, any)) *http.Client {
	t.Helper()
	return &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if strings.Contains(r.UserAgent(), "Cage") {
			t.Errorf("product identity in user agent: %q", r.UserAgent())
		}
		status, value := handle(r)
		b, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(b))), ContentLength: int64(len(b)), Request: r}, nil
	})}
}

func TestAboutReleaseIncludesPrereleasesWithoutRequiringPlatformAssets(t *testing.T) {
	for _, current := range []struct{ version, status string }{{"0.1.0", "available"}, {"0.3.0-rc.10", "current"}, {"0.3.0", "ahead"}, {"development", "unknown"}} {
		t.Run(current.version, func(t *testing.T) {
			client := aboutClient(t, func(r *http.Request) (int, any) {
				return 200, []release{{Tag: "v0.2.0"}, {Tag: "v0.3.0-rc.9", Prerelease: true}, {Tag: "v0.3.0-rc.10", Prerelease: true}, {Tag: "v0.4.0", Draft: true}, {Tag: "not-a-version"}}
			})
			got := checkPublishedRelease(context.Background(), client, current.version)
			if got.Status != current.status || got.Version != "0.3.0-rc.10" || !got.Prerelease {
				t.Fatalf("%+v", got)
			}
		})
	}
	if got := checkPublishedRelease(context.Background(), responseClient(`[{"tag_name":"v0.1.0","draft":true}]`, 200), "0.1.0"); got.Status != "missing" {
		t.Fatalf("%+v", got)
	}
}

func TestAboutSourceComparisonDirection(t *testing.T) {
	base, head := strings.Repeat("a", 40), strings.Repeat("b", 40)
	for _, test := range []struct{ relation, status string }{{"ahead", "available"}, {"behind", "ahead"}, {"diverged", "diverged"}, {"identical", "current"}} {
		t.Run(test.relation, func(t *testing.T) {
			client := aboutClient(t, func(r *http.Request) (int, any) {
				switch r.URL.Path {
				case "/repos/" + repository + "/commits/main":
					return 200, map[string]any{"sha": head}
				case "/repos/" + repository + "/compare/" + base + "..." + head:
					return 200, map[string]any{"status": test.relation, "ahead_by": 3, "behind_by": 2}
				default:
					t.Errorf("unexpected request: %s", r.URL)
					return 404, nil
				}
			})
			got := checkSource(context.Background(), client, base, AboutCheck{})
			if got.Status != test.status || got.Commit != head || got.AheadBy != 3 || got.BehindBy != 2 {
				t.Fatalf("%+v", got)
			}
		})
	}
	for _, test := range []struct{ commit, status string }{{head, "current"}, {"", "unknown"}, {"not-a-commit", "unknown"}} {
		calls := 0
		client := aboutClient(t, func(r *http.Request) (int, any) { calls++; return 200, map[string]any{"sha": head} })
		got := checkSource(context.Background(), client, test.commit, AboutCheck{})
		if got.Status != test.status || calls != 1 {
			t.Fatalf("%+v; calls=%d", got, calls)
		}
	}
}

func TestAboutChecksPreservePartialSuccess(t *testing.T) {
	client := aboutClient(t, func(r *http.Request) (int, any) {
		if strings.HasSuffix(r.URL.Path, "/releases") {
			return 200, []release{{Tag: "v0.2.0-beta.1", Prerelease: true}}
		}
		return 503, nil
	})
	got := checkAbout(context.Background(), client, version.Build{Version: "0.1.0"}, AboutCheck{})
	if got.Source.Status != "failed" || got.Source.Error == "" || got.Release.Status != "available" || got.CheckedAt == "" {
		t.Fatalf("%+v", got)
	}
	client = aboutClient(t, func(r *http.Request) (int, any) {
		if strings.HasSuffix(r.URL.Path, "/commits/main") {
			return 200, map[string]any{"sha": strings.Repeat("a", 40)}
		}
		return 429, nil
	})
	got = checkAbout(context.Background(), client, version.Build{Version: "0.1.0"}, AboutCheck{})
	if got.Source.Status != "unknown" || got.Release.Status != "failed" || got.Release.RetryAt == "" {
		t.Fatalf("%+v", got)
	}
}

func TestAboutSharesWorkAcrossWindows(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var checks AboutChecks
		var calls atomic.Int32
		build := version.Build{Commit: strings.Repeat("a", 40), Version: "0.1.0"}
		unblock := make(chan struct{})
		client := aboutClient(t, func(r *http.Request) (int, any) {
			calls.Add(1)
			select {
			case <-r.Context().Done():
				return 503, nil
			case <-unblock:
			}
			if r.URL.String() == releasesURL {
				return 200, []release{{Tag: "v0.1.0"}}
			}
			return 200, map[string]string{"sha": build.Commit}
		})
		first, stop := context.WithCancel(t.Context())
		closed := make(chan struct{})
		go func() { checks.check(first, client, build); close(closed) }()
		synctest.Wait()
		result := make(chan AboutCheck, 1)
		go func() { result <- checks.check(t.Context(), client, build) }()
		synctest.Wait()
		stop()
		<-closed
		close(unblock)
		got := <-result
		if calls.Load() != 2 || got.Release.Status != "current" || got.Source.Status != "current" {
			t.Fatalf("two windows made %d API requests, second result %+v", calls.Load(), got)
		}
	})
}

func TestAboutLastWindowStopsTheRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var checks AboutChecks
		var active atomic.Int32
		client := aboutClient(t, func(r *http.Request) (int, any) {
			active.Add(1)
			defer active.Add(-1)
			<-r.Context().Done()
			return 503, nil
		})
		ctx, stop := context.WithCancel(t.Context())
		go checks.check(ctx, client, version.Build{})
		synctest.Wait()
		if active.Load() != 2 {
			t.Fatalf("checks in progress: %d", active.Load())
		}
		stop()
		synctest.Wait()
		if active.Load() != 0 {
			t.Fatal("checking continued after the last window closed")
		}
		reopened := checks.check(t.Context(), responseClient("[]", 429), version.Build{})
		if reopened.Source.RetryAt == "" || reopened.Release.RetryAt == "" {
			t.Fatalf("new window joined a canceled request: %+v", reopened)
		}
	})
}

func TestAboutRateLimitSurvivesReopenWithoutStaleVersion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var checks AboutChecks
		var calls atomic.Int32
		build := version.Build{Commit: strings.Repeat("a", 40), Version: "0.1.0"}
		limited := false
		client := aboutClient(t, func(r *http.Request) (int, any) {
			calls.Add(1)
			if limited {
				return 429, nil
			}
			if r.URL.String() == releasesURL {
				return 200, []release{{Tag: "v0.1.0"}}
			}
			return 200, map[string]string{"sha": build.Commit}
		})
		success := checks.check(t.Context(), client, build)
		time.Sleep(time.Minute)
		limited = true
		failed := checks.check(t.Context(), client, build)
		time.Sleep(time.Minute)
		reopened := checks.check(t.Context(), client, build)
		if calls.Load() != 4 || reopened != failed || failed.Release.RetryAt == "" {
			t.Fatalf("retry before reset: %d calls: %+v then %+v", calls.Load(), failed, reopened)
		}
		for _, item := range []CheckItem{reopened.Source, reopened.Release} {
			if item.Status != "failed" || item.Version != "" || item.Commit != "" || item.LastSuccessAt != success.CheckedAt {
				t.Fatalf("expected only last success time %s, got %+v", success.CheckedAt, item)
			}
		}
		limited = false
		time.Sleep(4 * time.Minute)
		next := checks.check(t.Context(), client, build)
		if calls.Load() != 6 || next.Release.Status != "current" || next.Source.RetryAt != "" {
			t.Fatalf("manual retry at reset: %d calls: %+v", calls.Load(), next)
		}
	})
}

func TestAboutReusesOnlyIdenticalCommitComparisons(t *testing.T) {
	var checks AboutChecks
	var comparisons, heads, releases atomic.Int32
	build := version.Build{Commit: strings.Repeat("a", 40), Version: "0.1.0"}
	head := strings.Repeat("b", 40)
	client := aboutClient(t, func(r *http.Request) (int, any) {
		switch {
		case r.URL.String() == releasesURL:
			releases.Add(1)
			return 200, []release{{Tag: "v0.1.0"}}
		case strings.Contains(r.URL.Path, "/compare/"):
			return 200, map[string]any{"status": "ahead", "ahead_by": comparisons.Add(1)}
		default:
			heads.Add(1)
			return 200, map[string]string{"sha": head}
		}
	})
	for i, want := range []int{1, 1, 2} {
		if i == 2 {
			head = strings.Repeat("c", 40)
		}
		if got := checks.check(t.Context(), client, build); got.Source.AheadBy != want || got.Source.Commit != head {
			t.Fatalf("check %d: %+v", i, got)
		}
	}
	if comparisons.Load() != 2 || heads.Load() != 3 || releases.Load() != 3 {
		t.Fatalf("compare=%d head=%d release=%d", comparisons.Load(), heads.Load(), releases.Load())
	}
}

func TestAboutMetadataRejectsUntrustedPaths(t *testing.T) {
	for _, path := range []string{"commits/other", "compare/../../main", "compare/" + strings.Repeat("a", 40) + "...main", "issues", "../Other/releases"} {
		u, _ := url.Parse(repositoryAPI + "/" + path)
		if allowedURL(u, false) {
			t.Fatalf("accepted %s", u)
		}
	}
	if got := checkSource(context.Background(), responseClient(`{"sha":"invalid"}`, 200), "", AboutCheck{}); got.Status != "failed" {
		t.Fatalf("%+v", got)
	}
}

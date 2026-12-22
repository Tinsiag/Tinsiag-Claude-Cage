package appupdate

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/mod/semver"

	"github.com/Lee-xeo/Claude-Cage/internal/version"
)

const repositoryAPI = "https://api.github.com/repos/" + repository

// CheckItem keeps independent failures visible without discarding other results.
type CheckItem struct {
	Status        string `json:"status"`
	Version       string `json:"version,omitempty"`
	Commit        string `json:"commit,omitempty"`
	Prerelease    bool   `json:"prerelease,omitempty"`
	AheadBy       int    `json:"aheadBy,omitempty"`
	BehindBy      int    `json:"behindBy,omitempty"`
	Error         string `json:"error,omitempty"`
	RetryAt       string `json:"retryAt,omitempty"`
	LastSuccessAt string `json:"lastSuccessAt,omitempty"`
}

type AboutCheck struct {
	Build     version.Build `json:"build"`
	Source    CheckItem     `json:"source"`
	Release   CheckItem     `json:"release"`
	CheckedAt string        `json:"checkedAt"`
}

// AboutChecks belongs to one local desktop listener. All its windows use the
// same build and update configuration, even when viewing different computers.
// It never supplies candidates, URLs or digests to the installation path.
type AboutChecks struct {
	mu      sync.Mutex
	pending *aboutRequest
	last    AboutCheck
}

type aboutRequest struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	result  AboutCheck
}

func (c *AboutChecks) Check(ctx context.Context, u Updater, configPath string) AboutCheck {
	return c.check(ctx, u.updateClient(configPath), version.CurrentBuild())
}

func (c *AboutChecks) check(ctx context.Context, client *http.Client, b version.Build) AboutCheck {
	if err := ctx.Err(); err != nil {
		item := checkFailure(err)
		return AboutCheck{Build: b, Source: item, Release: item}
	}
	c.mu.Lock()
	previous := c.last
	// All endpoints use GitHub's shared quota. Keep the original sample time,
	// but do not claim an earlier partial success is still current.
	if at := previous.retryAfter(); time.Now().Before(at) {
		c.mu.Unlock()
		item := checkFailure(&retryError{at: at})
		return aboutResult(b, item, item, previous.CheckedAt, previous)
	}
	call := c.pending
	if call == nil {
		shared, cancel := context.WithTimeout(context.WithoutCancel(ctx), 75*time.Second)
		call = &aboutRequest{done: make(chan struct{}), cancel: cancel}
		c.pending = call
		go func() {
			defer cancel()
			call.result = checkAbout(shared, client, b, previous)
			client.CloseIdleConnections()
			c.mu.Lock()
			if c.pending == call {
				c.last, c.pending = call.result, nil
			}
			close(call.done)
			c.mu.Unlock()
		}()
	}
	call.waiters++
	c.mu.Unlock()

	select {
	case <-call.done:
		return call.result
	case <-ctx.Done():
		c.mu.Lock()
		call.waiters--
		if call.waiters == 0 && c.pending == call {
			c.pending = nil
			call.cancel()
		}
		c.mu.Unlock()
		item := checkFailure(ctx.Err())
		return AboutCheck{Build: b, Source: item, Release: item}
	}
}

func (a AboutCheck) retryAfter() time.Time {
	source, _ := time.Parse(time.RFC3339, a.Source.RetryAt)
	release, _ := time.Parse(time.RFC3339, a.Release.RetryAt)
	if source.After(release) {
		return source
	}
	return release
}

func aboutResult(b version.Build, source, release CheckItem, at string, previous AboutCheck) AboutCheck {
	source.LastSuccessAt, release.LastSuccessAt = previous.Source.LastSuccessAt, previous.Release.LastSuccessAt
	if source.Status != "failed" {
		source.LastSuccessAt = at
	}
	if release.Status != "failed" {
		release.LastSuccessAt = at
	}
	return AboutCheck{Build: b, Source: source, Release: release, CheckedAt: at}
}

func checkAbout(ctx context.Context, client *http.Client, b version.Build, previous AboutCheck) AboutCheck {
	var source, release CheckItem
	var wg sync.WaitGroup
	wg.Go(func() { source = checkSource(ctx, client, b.Commit, previous) })
	wg.Go(func() { release = checkPublishedRelease(ctx, client, b.Version) })
	wg.Wait()
	return aboutResult(b, source, release, time.Now().UTC().Format(time.RFC3339), previous)
}

func checkFailure(err error) CheckItem {
	item := CheckItem{Status: "failed", Error: err.Error()}
	var delayed interface{ RetryAt() time.Time }
	if errors.As(err, &delayed) {
		item.RetryAt = delayed.RetryAt().UTC().Format(time.RFC3339)
	}
	return item
}

func metadata(ctx context.Context, client *http.Client, raw string, value any) error {
	resp, err := request(ctx, client, raw)
	if err != nil {
		return err
	}
	b, err := limitedBody(resp, maxMetadata)
	if err != nil {
		return err
	}
	if json.Unmarshal(b, value) != nil {
		return errors.New("更新源返回了无效的信息")
	}
	return nil
}

func validCommit(s string) bool {
	return len(s) == 40 && strings.Trim(s, "0123456789abcdef") == ""
}

func checkSource(ctx context.Context, client *http.Client, current string, previous AboutCheck) CheckItem {
	var latest struct {
		SHA string `json:"sha"`
	}
	if err := metadata(ctx, client, repositoryAPI+"/commits/main", &latest); err != nil {
		return checkFailure(err)
	}
	if !validCommit(latest.SHA) {
		return checkFailure(errors.New("源码更新源未返回有效提交"))
	}
	item := CheckItem{Status: "unknown", Commit: latest.SHA}
	if !validCommit(current) {
		return item
	}
	if current == latest.SHA {
		item.Status = "current"
		return item
	}
	// A comparison between two exact commits cannot change. Resolve main
	// every time and never reuse a failed comparison or a different base.
	if previous.Build.Commit == current && previous.Source.Commit == latest.SHA && previous.Source.Status != "failed" {
		return previous.Source
	}
	var comparison struct {
		Status string `json:"status"`
		Ahead  int    `json:"ahead_by"`
		Behind int    `json:"behind_by"`
	}
	if err := metadata(ctx, client, repositoryAPI+"/compare/"+current+"..."+latest.SHA+"?per_page=1", &comparison); err != nil {
		failure := checkFailure(err)
		failure.Commit = latest.SHA
		return failure
	}
	// GitHub describes the main-branch head relative to the executable's base.
	switch comparison.Status {
	case "ahead":
		item.Status = "available"
	case "behind":
		item.Status = "ahead"
	case "identical":
		item.Status = "current"
	case "diverged":
		item.Status = "diverged"
	default:
		return checkFailure(errors.New("源码更新源未返回有效的提交关系"))
	}
	item.AheadBy, item.BehindBy = comparison.Ahead, comparison.Behind
	return item
}

func checkPublishedRelease(ctx context.Context, client *http.Client, current string) CheckItem {
	var releases []release
	if err := metadata(ctx, client, releasesURL, &releases); err != nil {
		return checkFailure(err)
	}
	item := CheckItem{Status: "missing"}
	for _, r := range releases {
		if r.Draft || !semver.IsValid(r.Tag) || semver.Canonical(r.Tag) != r.Tag {
			continue
		}
		if item.Version != "" && semver.Compare(r.Tag, "v"+item.Version) <= 0 {
			continue
		}
		item.Version, item.Prerelease = strings.TrimPrefix(r.Tag, "v"), r.Prerelease || semver.Prerelease(r.Tag) != ""
	}
	if item.Version == "" {
		return item
	}
	item.Status = "unknown"
	if tag := "v" + current; semver.IsValid(tag) && semver.Canonical(tag) == tag {
		switch semver.Compare("v"+item.Version, tag) {
		case 1:
			item.Status = "available"
		case 0:
			item.Status = "current"
		case -1:
			item.Status = "ahead"
		}
	}
	return item
}

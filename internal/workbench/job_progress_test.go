package workbench

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestJobProgressMovesThroughUsualParts(t *testing.T) {
	now := time.Now()
	p := newJobProgress([]jobPart{{"", 1000}, {"停止", 4000}, {"复制", 10000}, {"启动", 5000}}, now)
	last := 0
	expect := func(low, high int) {
		t.Helper()
		got := p.position(now)
		if got < last || got < low || got > high {
			t.Fatalf("at %d%%, want %d to %d and at least %d", got, low, high, last)
		}
		last = got
	}
	expect(1, 1)
	p.enter("停止", unmeasured, now)
	expect(5, 5)
	now = now.Add(2 * time.Second)
	expect(14, 14)
	// A part that takes longer than usual never claims to be done.
	now = now.Add(time.Hour)
	expect(24, 25)
	p.enter("复制", 0.5, now)
	expect(50, 50)
	p.enter("复制", 0.4, now) // never moves back
	expect(50, 50)
	p.enter("从未见过", unmeasured, now)
	expect(50, 50)
	p.enter("停止", unmeasured, now) // repeated
	expect(50, 50)
	p.enter("启动", unmeasured, now)
	expect(75, 75)
	now = now.Add(time.Hour)
	expect(99, 99)

	unknown := newJobProgress(nil, now)
	unknown.enter("任意", 0.5, now)
	if got := unknown.position(now.Add(time.Minute)); got != 0 {
		t.Fatalf("a job with unknown times is at %d%%", got)
	}
	var none *jobProgress
	none.enter("任意", unmeasured, now)
	if none.position(now) != 0 || none.finished(now) != nil {
		t.Fatal("a job without progress reports some")
	}
}

func TestLearnedPartsFollowRecentRuns(t *testing.T) {
	usual := []jobPart{{"", 500}, {"停止", 3000}, {"验证", 1000}, {"启动", 40000}, {"检查", 10000}}
	quick := learnedParts(usual, []jobPart{{"", 100}, {"验证", 4000}, {"检查", 6000}, {"重试", 900}})
	want := []jobPart{{"", 300}, {"停止", 1500}, {"验证", 4000}, {"启动", 20000}, {"检查", 8000}, {"重试", 900}}
	if !slices.Equal(quick, want) {
		t.Fatalf("got %v, want %v", quick, want)
	}
	for range 8 {
		quick = learnedParts(quick, []jobPart{{"", 100}, {"验证", 4000}, {"检查", 6000}})
	}
	if names := partNames(quick); names != "/验证/检查" {
		t.Fatalf("skipped parts stay: %q", names)
	}
	if again := learnedParts(quick, usual); partNames(again) != "/停止/验证/启动/检查" || again[3].MS != 40000 {
		t.Fatalf("a full run was not learned: %v", again)
	}
}

func partNames(parts []jobPart) string {
	var names []string
	for _, part := range parts {
		names = append(names, part.Name)
	}
	return strings.Join(names, "/")
}

func TestJobTimesSurviveRestartAndBadFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "job-times.json")
	times := loadJobTimes(path)
	times.learn("project", []jobPart{{"", 200}, {"正在连接", 1800}})
	if got := loadJobTimes(path).usual("project"); partNames(got) != "/正在连接" || got[1].MS != 1800 {
		t.Fatalf("not saved: %v", got)
	}
	for _, bad := range []string{"", "{", `[]`, `{"project":[]}`, `{"project":[{"name":"x","ms":-5}]}`} {
		if err := os.WriteFile(path, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := loadJobTimes(path).usual("project"); got != nil {
			t.Fatalf("%q gave %v", bad, got)
		}
	}
}

func TestJobReportsAndLearnsPercent(t *testing.T) {
	var operation sync.Mutex
	m := &jobManager{times: loadJobTimes(filepath.Join(t.TempDir(), "job-times.json"))}
	t.Cleanup(m.close)
	run := func(kind string, work func(*jobExecution) error) Job {
		t.Helper()
		if _, err := m.submit(&operation, kind, 0, nil, nil, func() error { return work(m.execution()) }); err != nil {
			t.Fatal(err)
		}
		return awaitJobIdle(t, m)
	}
	work := func(seen *[]int) func(*jobExecution) error {
		return func(e *jobExecution) error {
			e.settingsSaved()
			e.message("正在连接")
			time.Sleep(700 * time.Millisecond)
			e.amount("正在复制", 1<<30, 2<<30)
			if message := m.snapshot().Message; message != "设置已保存，正在复制 · 1.0 / 2.0 GiB" {
				return errors.New(message)
			}
			*seen = append(*seen, m.snapshot().Percent)
			time.Sleep(700 * time.Millisecond)
			return nil
		}
	}
	var first, second []int
	if job := run("example", work(&first)); job.Error != "" || job.Percent != 0 {
		t.Fatalf("finished job: %+v", job)
	}
	if first[0] != 0 {
		t.Fatalf("an unknown job is at %d%%", first[0])
	}
	run("example", func(*jobExecution) error { return errors.New("failed") })
	run("example", func(e *jobExecution) error {
		e.setSetupProgress(&SetupProgress{Phase: "image"})
		time.Sleep(shortestTimedJob + 50*time.Millisecond)
		return nil
	})
	if names := partNames(m.times.usual("example")); names != "/正在连接/正在复制" {
		t.Fatalf("learned from a failure or an installation: %q", names)
	}
	run("example", work(&second))
	if second[0] < 60 || second[0] > 90 {
		t.Fatalf("half of the second part is at %d%%", second[0])
	}
}

func TestLogLinesAndStepsMoveJob(t *testing.T) {
	var operation sync.Mutex
	m := &jobManager{}
	t.Cleanup(m.close)
	seen := make([]int, 0, 2)
	if _, err := m.submit(&operation, "start", 0, nil, nil, func() error {
		fmt.Fprintln(m.execution(), "  Resources: CPUs: 4, Memory: 8 GiB, Disk: 24 GiB")
		seen = append(seen, m.snapshot().Percent)
		fmt.Fprintln(m.execution(), "Cage local services are ready. External networking requires workbench verification.")
		seen = append(seen, m.snapshot().Percent)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	awaitJobIdle(t, m)
	if !slices.Equal(seen, []int{42, 61}) {
		t.Fatalf("log lines moved the bar to %v", seen)
	}
}

// A reworded message would silently stop moving the bar.
func TestUsualJobPartsExistInController(t *testing.T) {
	var source strings.Builder
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range append(files, "../cli/commands.go", "../../cmd/cage/main.go") {
		if strings.HasSuffix(name, "_test.go") || name == "job_progress.go" || name == "host_cli_progress.go" {
			continue
		}
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		source.Write(data)
	}
	kinds := []string{"start", "rebuild", "stop", "settings", "restore", "resources", "safety", "network-recovery", "proxy", "proxy-update", "proxy-network",
		"environment-update", "environment-tools", "storage", environmentExportJob, environmentImportJob}
	for _, kind := range kinds {
		parts := usualJobParts(kind)
		if len(parts) < 2 || parts[0].Name != "" {
			t.Errorf("%s: %v", kind, parts)
		}
		for _, part := range parts[min(1, len(parts)):] {
			if part.MS <= 0 || !strings.Contains(source.String(), `"`+part.Name) {
				t.Errorf("%s: the controller does not report %q for %d ms", kind, part.Name, part.MS)
			}
		}
	}
}

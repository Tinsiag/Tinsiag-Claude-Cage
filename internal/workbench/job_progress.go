package workbench

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
)

// A job reports the part it works on, and only a few parts know how much of
// them is done. The usual time of every part turns that into one position on
// a progress bar. Times come from earlier runs on this computer; before the
// first one, usualJobParts has them for common jobs. Any other job has no
// percentage until it has succeeded once.

// jobPart is a part of a job, named by its message, and the time it takes.
type jobPart struct {
	Name string `json:"name"`
	MS   int64  `json:"ms"`
}

const (
	unmeasured = -1.0

	// A job this short ends before anyone reads a progress bar.
	shortestTimedJob = time.Second
	// A part that later runs skip fades out below this.
	shortestJobPart = 200
	maxJobParts     = 60
)

// jobProgress follows one run. The manager's lock guards it.
type jobProgress struct {
	usual   []jobPart
	at      int       // the current part in usual
	entered time.Time // when that part began
	share   float64   // how much of it is done, or unmeasured
	percent int       // never moves back

	run      []jobPart // the parts of this run
	runSince time.Time // when the last of them began
	untimed  bool      // this run says nothing about the next one
}

func newJobProgress(usual []jobPart, now time.Time) *jobProgress {
	return &jobProgress{usual: usual, entered: now, share: unmeasured, run: []jobPart{{}}, runSince: now}
}

// enter records the part that the job works on now. A part that usual does
// not hold, or that it only holds earlier, leaves the position alone: the bar
// waits for the next known part.
func (p *jobProgress) enter(name string, share float64, now time.Time) {
	if p == nil {
		return
	}
	last := &p.run[len(p.run)-1]
	if name != last.Name {
		last.MS = now.Sub(p.runSince).Milliseconds()
		p.run, p.runSince = append(p.run, jobPart{Name: name}), now
		later := p.usual[min(p.at+1, len(p.usual)):]
		if next := slices.IndexFunc(later, func(part jobPart) bool { return part.Name == name }); next >= 0 {
			p.at, p.entered = p.at+1+next, now
		}
	}
	if p.at < len(p.usual) && p.usual[p.at].Name == name {
		p.share = share
	}
}

// position is the percentage from 1 to 99, or 0 if it is unknown.
func (p *jobProgress) position(now time.Time) int {
	if p == nil {
		return 0
	}
	var before, total int64
	for i, part := range p.usual {
		if i < p.at {
			before += part.MS
		}
		total += part.MS
	}
	if total <= 0 {
		return 0
	}
	part, share := p.usual[p.at], p.share
	if share < 0 {
		share = usualShare(now.Sub(p.entered), time.Duration(part.MS)*time.Millisecond)
	}
	percent := int(100 * (float64(before) + float64(part.MS)*share) / float64(total))
	p.percent = max(p.percent, min(99, max(1, percent)))
	return p.percent
}

// usualShare moves evenly for the usual time. A part that takes longer slows
// down before its end instead of claiming to be done.
func usualShare(elapsed, usual time.Duration) float64 {
	if usual <= 0 {
		return 1
	}
	x := max(0, float64(elapsed)/float64(usual))
	if x <= 1 {
		return 0.9 * x
	}
	return 1 - 0.1*math.Exp(1-x)
}

// finished returns the parts of a run whose times are worth keeping.
func (p *jobProgress) finished(now time.Time) []jobPart {
	if p == nil || p.untimed || len(p.run) > maxJobParts {
		return nil
	}
	run := slices.Clone(p.run)
	run[len(run)-1].MS = now.Sub(p.runSince).Milliseconds()
	var total int64
	for _, part := range run {
		total += part.MS
	}
	if total < shortestTimedJob.Milliseconds() {
		return nil
	}
	return run
}

// learnedParts combines the usual parts with those of a new run. The same kind
// of job can skip parts, such as a start of an environment that is already
// up, so a skipped part fades instead of going at once.
func learnedParts(usual, run []jobPart) []jobPart {
	var parts []jobPart
	next := 0
	for _, old := range usual {
		i := slices.IndexFunc(run[next:], func(part jobPart) bool { return part.Name == old.Name })
		if i < 0 {
			if old.MS /= 2; old.MS >= shortestJobPart {
				parts = append(parts, old)
			}
			continue
		}
		parts = append(parts, run[next:next+i+1]...)
		next += i + 1
		// A time that is too short makes the bar stand still, one that is too
		// long only lets it skip ahead.
		if last := &parts[len(parts)-1]; last.MS < old.MS {
			last.MS = (last.MS + old.MS) / 2
		}
	}
	parts = append(parts, run[next:]...)
	return parts[:min(len(parts), maxJobParts)]
}

// jobTimes keeps the learned parts in the profile. A nil value learns nothing.
type jobTimes struct {
	path string
	mu   sync.Mutex
	jobs map[string][]jobPart
}

// loadJobTimes starts anew without a readable file. It only moves the bar.
func loadJobTimes(path string) *jobTimes {
	t := &jobTimes{path: path, jobs: map[string][]jobPart{}}
	data, err := os.ReadFile(path)
	if err != nil {
		return t
	}
	var jobs map[string][]jobPart
	if json.Unmarshal(data, &jobs) != nil {
		return t
	}
	for kind, parts := range jobs {
		if len(parts) > 0 && len(parts) <= maxJobParts && !slices.ContainsFunc(parts, func(part jobPart) bool { return part.MS < 0 || part.MS > 24*time.Hour.Milliseconds() }) {
			t.jobs[kind] = parts
		}
	}
	return t
}

func (t *jobTimes) usual(kind string) []jobPart {
	if t != nil {
		t.mu.Lock()
		defer t.mu.Unlock()
		if parts := t.jobs[kind]; parts != nil {
			return parts
		}
	}
	return usualJobParts(kind)
}

func (t *jobTimes) learn(kind string, run []jobPart) {
	if t == nil || run == nil {
		return
	}
	parts := learnedParts(t.usual(kind), run)
	t.mu.Lock()
	defer t.mu.Unlock()
	t.jobs[kind] = parts
	if err := writePrivate(t.path, t.jobs); err != nil {
		diagnostics.Log("warn", "task", "job times not saved: "+err.Error())
	}
}

// usualStart is the time of an ordinary start, which cliStartSteps divides.
const usualStart = 60 * time.Second

// startParts are the parts of a start from the given message on.
func startParts(from string) []jobPart {
	var parts []jobPart
	for i, step := range cliStartSteps {
		name := step.message + step.log
		if parts == nil && name != from {
			continue
		}
		next := 100.0
		if i+1 < len(cliStartSteps) {
			next = cliStartSteps[i+1].at
		}
		parts = append(parts, jobPart{name, int64((next - step.at) / 100 * float64(usualStart.Milliseconds()))})
	}
	return parts
}

const (
	stoppingPart = "正在停止 Cage 环境…"
	checkingPart = "正在检查代理出口和环境隔离…"
	applyingPart = "正在应用内置代理节点…"

	restartingPart = "正在重启浏览器与编辑器组件，工作台终端保持运行…"
)

// usualJobParts are the times before the first run on this computer. Parts
// that measure themselves only need a plausible weight.
func usualJobParts(kind string) []jobPart {
	parts := func(first []jobPart, rest ...jobPart) []jobPart { return append(first, rest...) }
	begin := func(more ...jobPart) []jobPart { return append([]jobPart{{"", 500}}, more...) }
	switch kind {
	case "start", "rebuild":
		return startParts("")
	case "stop":
		return begin(jobPart{stoppingPart, 3000})
	case "settings", "restore":
		return parts(begin(jobPart{"正在验证新出口，现有环境保持运行…", 4000}, jobPart{stoppingPart, 3000}, jobPart{"正在重新连接客机…", 1000}), startParts("正在验证代理出口…")...)
	case "resources":
		return parts(begin(jobPart{stoppingPart, 3000}), startParts("正在验证代理出口…")...)
	case "safety":
		return parts(begin(), startParts(checkingPart)...)
	case "network-recovery":
		return parts(begin(jobPart{"正在重新检查环境与出口，通过后自动恢复联网…", 500}), startParts(checkingPart)...)
	case "proxy", "proxy-update":
		return parts(begin(jobPart{"正在下载节点订阅…", 3000}, jobPart{"正在验证节点配置…", 1000}, jobPart{applyingPart, 3000}), startParts(checkingPart)...)
	case "proxy-network":
		return parts(begin(jobPart{"正在识别物理网卡并重新绑定代理…", 1000}, jobPart{applyingPart, 3000}), startParts(checkingPart)...)
	case "environment-update":
		return parts(begin(jobPart{restartingPart, 25000}), startParts(checkingPart)...)
	case "environment-tools":
		return parts(begin(jobPart{"正在更新 Firefox、编辑器和开发工具，工作台终端与磁盘保持运行…", 90000}, jobPart{restartingPart, 25000}), startParts(checkingPart)...)
	case "storage":
		return begin(jobPart{stoppingPart, 3000}, jobPart{"正在检查环境存储…", 2000}, jobPart{"正在迁移环境数据", 120000})
	case environmentExportJob:
		return append(parts(begin(jobPart{stoppingPart, 3000}, jobPart{"正在写入导出包", 60000}), startParts("正在验证代理出口…")...), jobPart{"正在校验导出包", 30000})
	case environmentImportJob:
		return parts(begin(jobPart{"正在解包并校验", 90000}, jobPart{stoppingPart, 3000}, jobPart{"正在切换环境…", 2000}), startParts("正在验证代理出口…")...)
	}
	return nil
}

// jobLogPart returns the part that a line of the job log begins.
func jobLogPart(line string) string {
	for _, step := range cliStartSteps {
		if step.log != "" && strings.HasPrefix(line, step.log) {
			return step.log
		}
	}
	return ""
}

// amount reports a part that knows how many bytes of it are done.
func (e *jobExecution) amount(part string, done, total int64) {
	message := fmt.Sprintf("%s · %.1f / %.1f GiB", part, float64(done)/(1<<30), float64(total)/(1<<30))
	e.report(part, message, min(1, float64(done)/float64(max(total, 1))))
}

package workbench

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode"
)

func TestCLIProgressFollowsStartSteps(t *testing.T) {
	now := time.Now()
	p := &cliProgress{started: now, entered: now}
	last, log := -1, ""
	for i, step := range cliStartSteps {
		message := step.message
		if step.log != "" {
			log += step.log + "\n"
		}
		if got := p.percent(message, log, now); got != int(step.at) || got <= last {
			t.Fatalf("step %d starts at %d%%, after %d%%", i, got, last)
		}
		now = now.Add(10 * time.Minute)
		last = p.percent(message, log, now)
		limit := 99
		if i+1 < len(cliStartSteps) {
			limit = int(cliStartSteps[i+1].at) - 1
		}
		// A long step may reach the next position; then the next one starts there.
		if last > limit+1 || last < int(step.at) {
			t.Fatalf("step %d waits at %d%%, limit %d%%", i, last, limit)
		}
		last = min(last, limit)
	}
	if got := p.percent("正在检查代理出口和环境隔离…", log, now); got < last {
		t.Fatalf("a repeated check moved the bar back to %d%%", got)
	}
}

// The bar matches the controller's own words. A reworded step would silently
// stop moving it.
func TestCLIProgressStepsExistInController(t *testing.T) {
	var source strings.Builder
	for _, name := range []string{"runtime.go", "safety.go", "../cli/commands.go", "../../cmd/cage/main.go"} {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		source.Write(data)
	}
	for _, step := range cliStartSteps[1:] {
		if text := step.message + step.log; !strings.Contains(source.String(), `"`+text) {
			t.Errorf("the controller no longer reports %q", text)
		}
		for language, messages := range cliLanguages {
			if step.message != "" && messages[step.message] == "" {
				t.Errorf("%s has no text for %q", language, step.message)
			}
		}
	}
}

func TestCLIProgressLineFitsTerminal(t *testing.T) {
	escape := regexp.MustCompile("\x1b\\[[0-9;]*[A-Za-z]")
	cells := func(s string) (n int) {
		for _, r := range s {
			n++
			if unicode.Is(unicode.Han, r) || strings.ContainsRune("…；、。", r) {
				n++
			}
		}
		return n
	}
	for _, messages := range []cliMessages{nil, cliLanguages["ru"]} {
		p := &cliProgress{messages: messages}
		for _, step := range cliStartSteps {
			label := p.label(step.message)
			for columns := 5; columns <= 160; columns++ {
				line := cliProgressLine(columns, 99, 125*time.Second, label)
				text := escape.ReplaceAllString(strings.TrimPrefix(line, "\r"), "")
				if cells(text) >= columns || !strings.Contains(text, "99%") || !strings.HasPrefix(line, "\r") {
					t.Fatalf("%d columns: %q", columns, text)
				}
				if columns == 160 && !strings.HasSuffix(text, label) {
					t.Fatalf("wide terminal shortened %q", text)
				}
			}
		}
	}
	if got := (&cliProgress{messages: cliLanguages["ru"]}).label("未翻译的步骤"); got != "" {
		t.Fatalf("untranslated label shown: %q", got)
	}
}

const progressConsoleHelper = "CAGE_TEST_PROGRESS_CONSOLE"

// Run a cold start against a controller in a real terminal.
func TestHostCLIStartShowsProgressInTerminal(t *testing.T) {
	if os.Getenv(progressConsoleHelper) == "1" {
		startWithProgress(t)
		return
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestHostCLIStartShowsProgressInTerminal$")
	cmd.Env = append(os.Environ(), progressConsoleHelper+"=1", "TERM=xterm-256color")
	terminal, err := startTerminal(cmd, 100, 24)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = terminal.Kill(); _ = terminal.Close() })
	output := make(chan string, 1)
	go func() { b, _ := io.ReadAll(terminal); output <- string(b) }()
	select {
	case text := <-output:
		if err := terminal.Wait(); err != nil {
			t.Fatalf("start failed: %v\n%q", err, text)
		}
		at := 0
		for _, want := range []string{"正在启动 Cage 环境…", "正在验证代理出口…", "正在启动本机环境与共享文件…", "正在通过固定检测通道检查代理与 DNS…", "Cage 后台服务和本机环境已就绪。"} {
			next := strings.Index(text[at:], want)
			if next < 0 {
				t.Fatalf("missing %q after byte %d in %q", want, at, text)
			}
			at += next + len(want)
		}
		if !regexp.MustCompile(`8\d%`).MatchString(text) {
			t.Fatalf("no percentage for the network check in %q", text)
		}
		if testing.Verbose() {
			t.Logf("%q", text)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("start did not finish")
	}
}

func startWithProgress(t *testing.T) {
	s := agentTestController(t)
	setHostCLILanguage(t, s, "zh-CN")
	if err := writePrivate(filepath.Join(s.profile, "initialization.json"), initializationRecord{Version: 1, Completed: true}); err != nil {
		t.Fatal(err)
	}
	s.deviceReset.startEnv = func(bool) error {
		for _, step := range cliStartSteps[1:9] {
			if step.message != "" {
				s.setMessage(step.message)
			} else {
				fmt.Fprintln(s.jobs.execution(), step.log)
			}
			time.Sleep(450 * time.Millisecond)
		}
		markTestVMRunning(t, s)
		s.mu.Lock()
		s.ready = true
		s.mu.Unlock()
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if code, err := HostCLI(ctx, s.configPath, "start", nil, os.Stdin, os.Stdout, os.Stderr); code != 0 || err != nil {
		t.Fatalf("start: %d %v", code, err)
	}
}

package hostbridge

import (
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// Read the scheduler's view from a child of the selected shell, as a
// renderer would see it. Both request modes must apply the same policy.
func TestHostCommandsYieldToInteractiveWork(t *testing.T) {
	dir := t.TempDir()
	jobs := NewJobs()
	t.Cleanup(jobs.Close)
	command := Command{Dirs: func() []string { return []string{dir} }, Jobs: jobs}
	probe := commandInput{Shell: "sh"}
	switch runtime.GOOS {
	case "darwin":
		probe.Command = `/bin/sh -c 'ps -o pri= -p $$; :'; :`
	case "linux":
		probe.Command = `/bin/sh -c 'ps -o ni= -p $$; :'; :`
	case "windows":
		probe.Shell = "powershell"
		probe.Command = `powershell.exe -NoProfile -NonInteractive -Command '[System.Diagnostics.Process]::GetCurrentProcess().PriorityClass'`
	default:
		t.Skip("No desktop host scheduler on this platform")
	}
	for _, background := range []bool{false, true} {
		probe.Background = background
		out, err := command.run(t.Context(), probe)
		if err == nil && background {
			out, err = jobs.read(t.Context(), jobInput{Job: out.Job, Wait: 15})
		}
		if err != nil || out.ExitCode != 0 || out.Running {
			t.Fatalf("priority probe: %+v, %v", out, err)
		}
		value := strings.TrimSpace(out.Output)
		if runtime.GOOS == "windows" {
			if value != "BelowNormal" {
				t.Errorf("background=%t: child priority class %q", background, value)
			}
			continue
		}
		priority, err := strconv.Atoi(value)
		if err != nil || (runtime.GOOS == "darwin" && priority > 20) || (runtime.GOOS == "linux" && priority <= 0) {
			t.Errorf("background=%t: child scheduling priority %q", background, value)
		}
	}
}

package workbench

import (
	"fmt"
	"math"
	"os"
	"strings"
	"time"

	"golang.org/x/term"
	"golang.org/x/text/width"
)

// cliStartStep is a point the controller reports while it starts the
// environment, either as the job message or as a line of the job log.
type cliStartStep struct {
	message string
	log     string
	at      float64       // percentage shown when the step begins
	usual   time.Duration // how fast the bar moves within the step
}

// The controller reports steps, not a percentage. The positions follow the
// step times of an ordinary start, about 45 seconds in all.
var cliStartSteps = []cliStartStep{
	{at: 0, usual: 3 * time.Second},
	{message: "正在验证代理出口…", at: 4, usual: 4 * time.Second},
	{message: "正在启动本机环境与共享文件…", at: 13, usual: 13 * time.Second},
	{log: "  Resources: CPUs: ", at: 42, usual: 9 * time.Second},
	{log: "Cage local services are ready.", at: 61, usual: 2 * time.Second},
	{message: "正在检查代理出口和环境隔离…", at: 62, usual: 2 * time.Second},
	{message: "正在验证离线约束、共享文件与系统配置…", at: 63, usual: 9 * time.Second},
	{message: "正在通过固定检测通道检查代理与 DNS…", at: 80, usual: 6 * time.Second},
	{message: "正在读取隔离浏览器的实际配置…", at: 90, usual: 4 * time.Second},
	{message: "正在演练代理失败；现有代理进程保持运行…", at: 96, usual: time.Second},
	{message: "正在核对静态 IP 或动态地区范围…", at: 98, usual: time.Second},
}

// cliProgress redraws one line on an interactive terminal while a start or
// rebuild runs. A nil value draws nothing, so pipes and logs stay unchanged.
type cliProgress struct {
	out      *os.File
	messages cliMessages
	restore  func()
	started  time.Time
	entered  time.Time
	step     int
}

func newCLIProgress(out *os.File, messages cliMessages) *cliProgress {
	if out == nil || !term.IsTerminal(int(out.Fd())) {
		return nil
	}
	restore, err := cliProgressConsole(out)
	if err != nil {
		return nil
	}
	now := time.Now()
	return &cliProgress{out: out, messages: messages, restore: restore, started: now, entered: now}
}

func (p *cliProgress) show(job Job) {
	if p == nil {
		return
	}
	now := time.Now()
	message := strings.TrimPrefix(job.Message, "设置已保存，")
	percent := p.percent(message, job.Log, now)
	if job.Percent > 0 {
		percent = job.Percent // The controller also knows the earlier runs.
	}
	columns, _, err := term.GetSize(int(p.out.Fd()))
	if err != nil {
		columns = 80
	}
	_, _ = p.out.WriteString(cliProgressLine(columns, percent, now.Sub(p.started), p.label(message)))
}

// close removes the line, so what follows starts on a clean one.
func (p *cliProgress) close() {
	if p == nil {
		return
	}
	_, _ = p.out.WriteString("\r\x1b[K")
	p.restore()
}

// percent only moves forward: a repeated check reports earlier steps again.
// Within a step it approaches the next one without passing it.
func (p *cliProgress) percent(message, log string, now time.Time) int {
	for i := p.step + 1; i < len(cliStartSteps); i++ {
		s := cliStartSteps[i]
		if s.message != "" && s.message == message || s.log != "" && strings.Contains(log, s.log) {
			p.step, p.entered = i, now
		}
	}
	step, next := cliStartSteps[p.step], 100.0
	if p.step+1 < len(cliStartSteps) {
		next = cliStartSteps[p.step+1].at
	}
	done := 1 - math.Exp(-float64(now.Sub(p.entered))/float64(step.usual))
	return min(99, int(step.at+(next-step.at)*done))
}

// label omits a step the selected language has no words for.
func (p *cliProgress) label(message string) string {
	text := p.messages.text(message)
	if p.messages != nil && text == message {
		return ""
	}
	return strings.Join(strings.Fields(HostCLIDiagnostic(text)), " ")
}

// cliProgressLine fits the terminal width: a wrapped line could not be
// redrawn. The bar is colored spaces, because consoles with a Chinese font
// can draw block characters two cells wide.
func cliProgressLine(columns, percent int, elapsed time.Duration, label string) string {
	if columns < 24 {
		return fmt.Sprintf("\r%3d%%\x1b[K", percent)
	}
	bar := min(24, columns/3)
	filled := bar * percent / 100
	seconds := int(elapsed.Seconds())
	status := fmt.Sprintf(" %3d%%  %d:%02d", percent, seconds/60, seconds%60)
	if label = cliFit(label, columns-1-bar-len(status)-2); label != "" {
		status += "  " + label
	}
	return "\r\x1b[42m" + strings.Repeat(" ", filled) + "\x1b[100m" + strings.Repeat(" ", bar-filled) + "\x1b[0m" + status + "\x1b[K"
}

// cliFit shortens text to a number of terminal cells. Characters whose width
// depends on the font count as two.
func cliFit(text string, cells int) string {
	size := func(r rune) int {
		switch width.LookupRune(r).Kind() {
		case width.EastAsianWide, width.EastAsianFullwidth, width.EastAsianAmbiguous:
			return 2
		}
		return 1
	}
	used, cut := 0, 0
	for i, r := range text {
		if used+2 <= cells {
			cut = i // The ellipsis still fits here.
		}
		if used += size(r); used > cells {
			if cut == 0 {
				return ""
			}
			return text[:cut] + "…"
		}
	}
	return text
}

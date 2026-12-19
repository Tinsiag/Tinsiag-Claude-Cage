package workbench

import (
	"encoding/json"
	"math"
	"regexp"
	"slices"
	"strconv"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

// pointerPlugins are the plugins whose tools use the desktop-control
// conventions read here: positions are pixels of the display's latest full
// screenshot, and that screenshot says which area of the desktop it covers.
var pointerPlugins = []string{"desktop-control"}

// companionPointer is what the companion may know of a pointer or keyboard
// call: these fields are picked one by one out of the arguments and nothing
// else leaves this file. Text being typed, keys and window names never do.
type companionPointer struct {
	Action  string `json:"action"` // move, click, down, up, drag, scroll, type, key
	Display int    `json:"display"`
	// Space names the coordinates: pixels of the display's latest full
	// screenshot, which Shot maps to the desktop. The companion converts.
	Space  string       `json:"space,omitempty"`
	X      *float64     `json:"x,omitempty"`
	Y      *float64     `json:"y,omitempty"`
	ToX    *float64     `json:"to_x,omitempty"`
	ToY    *float64     `json:"to_y,omitempty"`
	Button string       `json:"button,omitempty"`
	Count  int          `json:"count,omitempty"`
	Down   int          `json:"down,omitempty"`
	Right  int          `json:"right,omitempty"`
	Shot   *pointerShot `json:"shot,omitempty"`
}

// pointerShot is what a full screenshot covered: the picture's size, and the
// area of the desktop in physical pixels.
type pointerShot struct {
	Width  int `json:"width"`
	Height int `json:"height"`
	X      int `json:"x"`
	Y      int `json:"y"`
	Wide   int `json:"wide"`
	High   int `json:"high"`
}

var pointerShotText = regexp.MustCompile(`^Display (\d{1,2}): (\d{1,5})x(\d{1,5}) pixels, showing the area of (\d{1,5})x(\d{1,5}) at \((-?\d{1,6}), (-?\d{1,6})\) in desktop coordinates\.`)

// readPointerShot recognizes the answer to a full screenshot. A region or
// window picture says something else: it changes no coordinates.
func readPointerShot(result *mcp.CallToolResult) (display int, shot pointerShot, ok bool) {
	if result == nil || result.IsError {
		return 0, shot, false
	}
	for _, content := range result.Content {
		text, isText := content.(*mcp.TextContent)
		if !isText {
			continue
		}
		match := pointerShotText.FindStringSubmatch(text.Text)
		if match == nil {
			continue
		}
		numbers := make([]int, len(match)-1)
		for i := range numbers {
			numbers[i], _ = strconv.Atoi(match[i+1])
		}
		shot = pointerShot{Width: numbers[1], Height: numbers[2], Wide: numbers[3], High: numbers[4], X: numbers[5], Y: numbers[6]}
		return numbers[0], shot, shot.Width > 0 && shot.Height > 0 && shot.Wide > 0 && shot.High > 0
	}
	return 0, shot, false
}

var pointerActions = map[string]string{
	"move_pointer": "move", "click": "click", "mouse_down": "down", "mouse_up": "up",
	"drag": "drag", "scroll": "scroll", "type_text": "type", "press_key": "key",
}

// readPointer reduces a call's arguments. Arguments the plugin would refuse
// give nil: there is then no place to show.
func readPointer(tool, arguments string) *companionPointer {
	action, ok := pointerActions[tool]
	if !ok {
		return nil
	}
	if action == "type" || action == "key" {
		return &companionPointer{Action: action} // where and what is typed stays out
	}
	var in struct {
		Display *float64 `json:"display"`
		X       *float64 `json:"x"`
		Y       *float64 `json:"y"`
		FromX   *float64 `json:"from_x"`
		FromY   *float64 `json:"from_y"`
		ToX     *float64 `json:"to_x"`
		ToY     *float64 `json:"to_y"`
		Button  *string  `json:"button"`
		Count   *float64 `json:"count"`
		Down    *float64 `json:"down"`
		Right   *float64 `json:"right"`
	}
	if arguments != "" && json.Unmarshal([]byte(arguments), &in) != nil {
		return nil
	}
	whole := func(value *float64, missing, low, high int) (int, bool) {
		if value == nil {
			return missing, true
		}
		return int(*value), *value == math.Trunc(*value) && *value >= float64(low) && *value <= float64(high)
	}
	out := &companionPointer{Action: action, Button: "left"}
	if in.Button != nil {
		out.Button = *in.Button
	}
	var display, count, down, right bool
	out.Display, display = whole(in.Display, 0, 0, 63)
	out.Count, count = whole(in.Count, 1, 1, 3)
	out.Down, down = whole(in.Down, 0, -100, 100)
	out.Right, right = whole(in.Right, 0, -100, 100)
	if !display || !count || !down || !right || !slices.Contains([]string{"left", "right", "middle"}, out.Button) {
		return nil
	}
	if action != "click" {
		out.Count = 0
	}
	if action != "scroll" {
		out.Down, out.Right = 0, 0
	}
	if action == "move" || action == "scroll" {
		out.Button = ""
	}
	switch action {
	case "down", "up":
		return out // at the pointer, wherever it is
	case "drag":
		out.X, out.Y, out.ToX, out.ToY = in.FromX, in.FromY, in.ToX, in.ToY
		if out.ToX == nil || out.ToY == nil {
			return nil
		}
	default:
		out.X, out.Y = in.X, in.Y
	}
	if out.X == nil || out.Y == nil {
		return nil
	}
	for _, value := range []*float64{out.X, out.Y, out.ToX, out.ToY} {
		if value != nil && (*value < 0 || *value > 1<<15) {
			return nil
		}
	}
	out.Space = "screenshot"
	return out
}

// pointerOf gives the pointer part of a call's event, and keeps the latest
// full screenshot of each display as the plugin does.
func (h *companionHub) pointerOf(call hostbridge.CallEvent) *companionPointer {
	if call.FromView || !slices.Contains(pointerPlugins, call.Plugin) {
		return nil
	}
	if call.Tool == "screenshot" {
		if display, shot, ok := readPointerShot(call.Result); ok && call.Phase == hostbridge.CallCompleted {
			h.mu.Lock()
			if h.shots == nil {
				h.shots = map[int]pointerShot{}
			}
			h.shots[display] = shot
			h.mu.Unlock()
		}
		return nil
	}
	switch call.Phase {
	case hostbridge.CallStarted, hostbridge.CallCompleted, hostbridge.CallFailed, hostbridge.CallTimedOut, hostbridge.CallCancelled:
	default:
		return nil // not acting: nothing to point at
	}
	pointer := readPointer(call.Tool, call.Arguments)
	if pointer != nil && pointer.Space != "" {
		h.mu.Lock()
		if shot, ok := h.shots[pointer.Display]; ok {
			pointer.Shot = &shot
		}
		h.mu.Unlock()
	}
	return pointer
}

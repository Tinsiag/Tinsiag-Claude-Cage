package workbench

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/mobilelink"
	"github.com/google/uuid"
)

// A phone can replace its relay room while its WebView and the original
// Desktop window stay alive. Only a frame read may reconnect these two.
func TestMobileDesktopResume(t *testing.T) {
	for _, scenario := range []string{"reconnected", "idle view", "closed", "other window", "no window", "window gone", "locked", "offline", "old guest", "still starting", "different phone"} {
		t.Run(scenario, func(t *testing.T) {
			s, _ := grantedToolUpdateServer(t)
			var visible atomic.Bool
			s.desktopDisplayUpdate = func(show bool) error { visible.Store(show); return nil }
			epoch, lock := context.WithCancel(t.Context())
			defer lock()
			room, disconnect := context.WithCancel(t.Context())
			defer disconnect()
			phone := &phoneSlot{roomCtx: room, roomProof: "first", record: phoneRecord{Seed: []byte("one")}}
			s.phones.slots = []*phoneSlot{phone, {roomCtx: t.Context(), roomProof: "other", record: phoneRecord{Seed: []byte("two")}}}
			id := uuid.NewString()
			window := strings.Repeat("a", 64)
			opens, frames := 0, 0
			s.browserControl = browserClientForTest(t, s, browserTransport(func(r *http.Request) (*http.Response, error) {
				var in map[string]any
				if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
					t.Error(err)
				}
				status := 200
				body := fmt.Sprintf(`{"id":%q}`, id)
				switch r.URL.Path {
				case "/phone-desktop/open":
					opens++
					if opens > 1 {
						if in["width"] != float64(390) || in["height"] != float64(680) || in["quality"] != "smooth" || in["pixel_ratio"] != 1.5 || in["text"] != nil || in["focus"] != nil {
							t.Errorf("wrong restored viewport: %v", in)
						}
						if scenario == "no window" {
							status = 412
						}
					}
				case "/phone-desktop/frame":
					frames++
					if in["track_window"] != true {
						t.Error("host did not request window tracking")
					}
					if scenario == "idle view" && frames == 2 {
						status = 410
						break
					}
					ref := window
					if scenario == "old guest" {
						ref = ""
					}
					if opens > 1 {
						if in["expected_window"] != window || in["after"] != nil {
							t.Errorf("unguarded resumed read: %v", in)
						}
						if scenario == "window gone" {
							status = 410
							break
						}
						if scenario == "other window" {
							ref = strings.Repeat("b", 64)
						}
						if scenario == "still starting" && frames == 2 {
							status = 409
							break
						}
					}
					body = fmt.Sprintf(`{"id":%q,"width":390,"height":680,"quality":"smooth","requested_pixel_ratio":1.5,"image":"cGl4ZWxz","document":"generation-%d","window_ref":%q}`, id, opens, ref)
				case "/phone-desktop/close":
				default:
					t.Errorf("replayed input or unexpected guest call: %s", r.URL.Path)
				}
				return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
			}))
			request := func(proof, op, body string, want int) string {
				t.Helper()
				method := http.MethodPost
				if op == "frame" {
					method = http.MethodGet
					op += "?after=1234567890abcdef1234567890abcdef"
				}
				r := httptest.NewRequest(method, "/api/mobile/desktop/"+id+"/"+op, strings.NewReader(body))
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set(mobilelink.PhoneRoomHeader, proof)
				r.SetPathValue("id", id)
				r = r.WithContext(context.WithValue(r.Context(), accountEpochKey{}, epoch))
				w := httptest.NewRecorder()
				if op == "upload" {
					s.serveMobileDesktopUpload(w, r)
				} else {
					s.phoneSurfaceRequest(phoneDesktop, w, r)
				}
				if w.Code != want {
					t.Fatalf("%s %s returned %d, want %d: %s", proof, op, w.Code, want, w.Body.String())
				}
				if want != 200 && strings.Contains(w.Body.String(), "cGl4ZWxz") {
					t.Fatal("returned unverified pixels")
				}
				return w.Body.String()
			}
			request("first", "open", fmt.Sprintf(`{"id":%q,"width":390,"height":640,"expected_window":"override"}`, id), 400)
			request("first", "open", fmt.Sprintf(`{"id":%q,"width":390,"height":640}`, id), 200)
			first := request("first", "frame", "", 200)
			if scenario == "different phone" {
				request("other", "frame", "", 410)
				request("other", "upload", `{"op":"start","size":12}`, 410)
			}
			if scenario == "idle view" {
				request("first", "frame", "", 425)
			} else {
				disconnect()
			}
			s.phones.mu.Lock()
			phone.roomCtx = t.Context()
			phone.roomProof = "next"
			s.phones.mu.Unlock()
			request("other", "frame", "", 410)
			request("next", "action", `{"type":"text","text":"never resend","focus":"old","document":"old"}`, 410)
			held := func() bool {
				s.desktopViews.mu.Lock()
				defer s.desktopViews.mu.Unlock()
				return s.desktopViews.viewers != 0
			}
			if held() {
				t.Fatal("disconnected display still held")
			}
			switch scenario {
			case "closed":
				request("next", "close", "{}", 200)
				request("next", "frame", "", 410)
			case "locked":
				lock()
				epoch = t.Context()
				request("next", "frame", "", 410)
			case "offline":
				s.mu.Lock()
				s.networkPaused = true
				s.mu.Unlock()
				request("next", "frame", "", 409)
			case "old guest":
				request("next", "frame", "", 410)
			case "other window", "no window", "window gone":
				if notice := request("next", "frame", "", 410); !strings.Contains(notice, "原来的 Claude Desktop 窗口") {
					t.Fatalf("missing original window notice: %s", notice)
				}
				request("next", "frame", "", 410)
				if opens != 2 || held() {
					t.Fatal("should try the view once and release it")
				}
				return
			default:
				if scenario == "still starting" {
					request("next", "frame", "", 425)
					request("next", "action", `{"type":"key","key":"Enter","focus":"old","document":"old"}`, 410)
					request("next", "upload", `{"op":"start","size":12}`, 410)
				}
				restored := request("next", "frame", "", 200)
				if !strings.Contains(restored, "generation-2") || strings.Contains(first+restored, "window_ref") || !visible.Load() || opens != 2 {
					t.Fatalf("bad restored frame: %s", restored)
				}
				request("next", "close", "{}", 200)
				request("next", "frame", "", 410)
				return
			}
			if opens != 1 || held() {
				t.Fatal("revived a closed or unauthorized view")
			}
		})
	}
}

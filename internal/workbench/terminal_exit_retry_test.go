package workbench

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
)

func TestTerminalRetryNeedsFreshEgressCountersAndRetainsDNS(t *testing.T) {
	for _, tc := range []struct {
		name            string
		reason          string
		attempts        int
		wantIP, wantDNS bool
	}{
		{"sampling timeout", "tls_timeout", 2, true, true},
		{"retry has no fresh counter", "timeout", 2, false, true},
		{"DNS was unanswered", "timeout", 2, true, false},
		{"legacy 503", "", 1, false, true},
		{"node refused", "proxy_connect", 1, false, true},
		{"no time left", "timeout", 1, false, true},
		{"new check superseded retry", "timeout", 2, false, true},
		{"typed node timeout", "proxy_connect", 2, true, true},
		{"typed nonretryable", "timeout", 1, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := testServer(t)
			ctx := t.Context()
			if tc.name == "no time left" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, time.Second)
				defer cancel()
			}
			state := cage.GateStatus{Mode: cage.GateChecking, RunID: "run", Epoch: 7, CheckID: "check"}
			calls := 0
			s.safetyProbeControl = func(_ context.Context, command string) ([]byte, error) {
				calls++
				stage := "network"
				if calls == 2 {
					stage = "terminal-egress"
				}
				encoded := base64.StdEncoding.EncodeToString([]byte(fmt.Sprintf(`{"stage":"%s"}`, stage)))
				if !strings.Contains(command, encoded) {
					t.Fatalf("attempt %d missing stage %q", calls, stage)
				}
				v := guestObservation{Egress: networkObservation{Status: http.StatusServiceUnavailable, Reason: tc.reason}}
				if calls == 1 {
					state.Counters.ProbeTCP++
					if tc.wantDNS {
						v.DNS.Status = 200
						state.Counters.ProbeDNS++
					}
					if tc.name == "typed node timeout" {
						v.Egress.Retryable = boolp(true)
					}
					if tc.name == "typed nonretryable" {
						v.Egress.Retryable = boolp(false)
					}
				} else {
					v.Egress = networkObservation{Status: 200, IP: "8.8.8.8"}
					if tc.name != "retry has no fresh counter" {
						state.Counters.ProbeTCP++
					}
					if tc.name == "new check superseded retry" {
						state.Epoch++
						state.CheckID = "next"
					}
				}
				return json.Marshal(v)
			}
			result, err := s.terminalNetworkObservation(ctx, state, func(context.Context) (cage.GateStatus, error) { return state, nil })
			if calls != tc.attempts {
				t.Fatalf("attempts=%d want %d", calls, tc.attempts)
			}
			if tc.name == "new check superseded retry" {
				if err == nil {
					t.Fatal("accepted a sample from a newer gate")
				}
				return
			}
			if err != nil || result.err != nil || result.proxyVerified != tc.wantIP || result.dnsObserved != tc.wantDNS {
				t.Fatalf("proxy=%t DNS=%t errors=%v/%v", result.proxyVerified, result.dnsObserved, err, result.err)
			}
			if !tc.wantDNS && !strings.Contains(result.dnsFailureEvidence(), "终端已取得出口 IP。DNS 检测通道没有返回响应") {
				t.Fatalf("missing failure stage: %s", result.dnsFailureEvidence())
			}
		})
	}
}

// The guest asks for the exit and the resolver at the same time, and reports
// each answer under its own name.
func TestTerminalNetworkStageAsksForBothAtOnce(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		if python, err = exec.LookPath("python"); err != nil {
			t.Skip("python unavailable")
		}
	}
	// Windows has a python3 that only opens the Microsoft Store.
	if err := exec.Command(python, "-c", "").Run(); err != nil {
		t.Skip("python does not run here")
	}
	var arrived sync.WaitGroup
	arrived.Add(2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		arrived.Done()
		arrived.Wait() // neither answer is sent before both requests are here
		if r.URL.Path == "/dns" {
			w.WriteHeader(503)
			_, _ = fmt.Fprint(w, `{"error":"dns_unavailable"}`)
			return
		}
		_, _ = fmt.Fprint(w, `{"ip":"8.8.8.8"}`)
	}))
	defer server.Close()
	// A command line on Windows is too short for the probe.
	script := filepath.Join(t.TempDir(), "probe.py")
	if err := os.WriteFile(script, []byte(strings.ReplaceAll(guestSafetyProbe, "http://198.18.0.254", server.URL)), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	data, err := exec.CommandContext(ctx, python, script, base64.StdEncoding.EncodeToString([]byte(`{"stage":"network"}`))).Output()
	if err != nil {
		t.Fatal(err, string(data))
	}
	var result guestObservation
	if err = json.Unmarshal(data, &result); err != nil || result.Egress.Status != 200 || result.Egress.IP != "8.8.8.8" || result.DNS.Status != 503 {
		t.Fatalf("answers were lost or swapped: %s error=%v", data, err)
	}
}

// Exercise the actual Python decoder and the extra /egress-only entry.
// A gate can log a node timeout and preserve its distinct proxy_connect
// reason. The retry bit must make it all the way back to the controller.
func TestTerminalEgressOnlyCarriesGateSamplingTimeout(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/egress" {
			t.Errorf("unexpected second request %s", r.URL.Path)
		}
		w.WriteHeader(503)
		_, _ = fmt.Fprint(w, `{"error":"proxy_unavailable","reason":"proxy_connect","retryable":true}`)
	}))
	defer server.Close()
	script := strings.ReplaceAll(guestSafetyProbe, "http://198.18.0.254", server.URL)
	stage := base64.StdEncoding.EncodeToString([]byte(`{"stage":"terminal-egress"}`))
	data, err := exec.CommandContext(t.Context(), python, "-c", script, stage).CombinedOutput()
	if err != nil {
		t.Fatal(err, string(data))
	}
	var result guestObservation
	if err = json.Unmarshal(data, &result); err != nil || result.Egress.Reason != "proxy_connect" || !result.Egress.retryableExitSample() {
		t.Fatalf("guest lost gate evidence: %s error=%v", data, err)
	}
}

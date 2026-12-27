package workbench

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

func TestColdRouteWarmupRequiresFreshFullCheck(t *testing.T) {
	for _, scenario := range []string{"cold", "target timeout", "paused", "route changed", "already open", "unobserved closure"} {
		t.Run(scenario, func(t *testing.T) {
			s, gate := grantedToolUpdateServer(t)
			if scenario != "already open" && scenario != "unobserved closure" {
				gate.Close("network changed")
			}
			previous := gate.Status()
			if scenario == "unobserved closure" {
				gate.Close("network changed before the next status poll")
			}
			client, err := s.gateClient()
			if err != nil {
				t.Fatal(err)
			}
			checking, err := client.BeginCheck(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			var calls atomic.Int32
			serveDelayCore(t, s.profile, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.URL.Path != "/proxies/"+managedproxy.Group+"/delay" || r.URL.Query().Get("url") != proxyDelayPrimaryURL || r.URL.Query().Get("timeout") != "20000" {
					t.Errorf("unexpected warm-up request: %s", r.URL)
				}
				switch scenario {
				case "target timeout":
					w.WriteHeader(http.StatusGatewayTimeout)
					return
				case "paused":
					if err := s.pauseNetworkNow("user pause"); err != nil {
						t.Error(err)
					}
				case "route changed":
					cfg, err := loadConfig(s.configPath)
					if err != nil {
						t.Error(err)
						return
					}
					cfg.ProxyRevision = "new-route"
					if err := gate.SyncProxyRevision(cfg); err != nil {
						t.Error(err)
					}
				}
				_, _ = fmt.Fprint(w, `{"delay":1}`)
			})
			reached, err := s.warmColdRoute(t.Context(), client, &previous, checking)
			if want := scenario != "target timeout"; reached != want {
				t.Fatalf("route reached = %v, want %v", reached, want)
			}
			wantCalls := int32(1)
			if scenario == "already open" {
				wantCalls = 0
			}
			if got := calls.Load(); got != wantCalls {
				t.Fatalf("warm-up calls = %d, want %d", got, wantCalls)
			}
			if scenario == "paused" || scenario == "route changed" {
				if !errors.Is(err, cage.ErrObservationSuperseded) || gate.Status().Mode != cage.GateClosed {
					t.Fatalf("superseded warm-up: error=%v gate=%s", err, gate.Status().Mode)
				}
			} else if err != nil || gate.Status().Mode != cage.GateChecking {
				t.Fatalf("expected the ordinary full check to remain pending: error=%v gate=%s", err, gate.Status().Mode)
			}
		})
	}
}

func TestExitProbeTimeoutKeepsExistingLeaseWithoutRenewing(t *testing.T) {
	s, gate := grantedToolUpdateServer(t)
	s.setJobForTest(Job{})
	s.safety.VerifiedAt = time.Now().Add(-time.Minute)
	before := gate.Status()
	verified := s.safety.VerifiedAt
	for i := 0; i < 2; i++ {
		s.monitorSafetyWithProbe(func(context.Context, cage.Config) (string, error) {
			return "", cage.ErrExitProbeTimeout
		})
		after := gate.Status()
		if after.Mode != cage.GateOpen || after.Until != before.Until || !s.safety.VerifiedAt.Equal(verified) {
			t.Fatalf("timeout changed the existing lease: before=%+v after=%+v", before, after)
		}
	}
	client, err := s.gateClient()
	if err != nil {
		t.Fatal(err)
	}
	// Windows can grant and renew within the same wall-clock tick.
	// Advance past the grant tick before requiring a later deadline.
	for !time.Now().Add(cage.GateLease).After(before.Until) {
		time.Sleep(time.Millisecond)
	}
	s.finishSafetyMonitor(context.Background(), client, gate.Status(), "8.8.8.8", "")
	if !gate.Status().Until.After(before.Until) || s.safety.monitorError != "" {
		t.Fatalf("successful observation did not renew and clear the retry notice: before=%+v after=%+v monitorError=%q", before, gate.Status(), s.safety.monitorError)
	}
	s.safety.VerifiedAt = time.Now().Add(-time.Minute)
	gate.Close("检查或监测授权已到期")
	s.monitorSafetyWithProbe(func(context.Context, cage.Config) (string, error) {
		t.Fatal("expired gate must not probe or reopen")
		return "", nil
	})
	if gate.Status().Mode != cage.GateClosed || s.recovery.RunID == "" {
		t.Fatal("expired lease did not remain closed and schedule recovery")
	}
}

func TestMonitorLocationFailureSchedulesRecoveryButViolationDoesNot(t *testing.T) {
	for _, policy := range []cage.ExitPolicy{
		{Mode: "static", IP: "8.8.8.8"},
		{Mode: "dynamic", Scope: "any"},
		{Mode: "dynamic", Scope: "country", CountryCode: "US"},
	} {
		for _, condition := range []string{"location unavailable", "outside country", "mainland location", "mainland range", "user paused"} {
			if condition == "outside country" && (policy.Mode == "static" || policy.Scope == "any") {
				continue
			}
			t.Run(policy.Mode+"/"+policy.Scope+"/"+condition, func(t *testing.T) {
				s := testServer(t)
				proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method != http.MethodConnect {
						t.Error("location bypassed proxy tunnel")
					}
					w.WriteHeader(http.StatusServiceUnavailable)
				}))
				defer proxy.Close()
				cfg, _ := loadConfig(s.configPath)
				cfg.ProxyURL = proxy.URL
				cfg.ExitPolicy = policy
				if err := writePrivate(s.configPath, cfg); err != nil {
					t.Fatal(err)
				}
				gate, err := cage.NewEgressGate(cfg)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(s.instanceDir(), 0700); err != nil {
					t.Fatal(err)
				}
				stop, err := cage.StartGateControl(s.configPath, s.instanceDir(), gate)
				if err != nil {
					t.Fatal(err)
				}
				defer stop()
				if err := gate.BeginCheck(); err != nil {
					t.Fatal(err)
				}
				state := gate.Status()
				report := cage.SafetyReport{Policy: cage.SafetyPolicyVersion, ID: "location-monitor", RunID: state.RunID, CheckID: state.CheckID, Configuration: state.Configuration, CreatedAt: time.Now()}
				for _, id := range []string{"egress_policy", "proxy_transport", "dns_transport", "guest_settings", "browser_settings", "filesystem_boundary", "management_boundary", "fail_closed", "udp_policy", "ipv6_policy", "exit_consistency"} {
					report.Checks = append(report.Checks, cage.SafetyCheck{ID: id, Title: id, Critical: true, State: cage.CheckPassed, Evidence: "isolated fixture", CheckedAt: report.CreatedAt})
				}
				if err := gate.Grant(report); err != nil {
					t.Fatal(err)
				}
				s.ready = true
				s.safety.VerifiedAt = time.Now().Add(-time.Minute)
				if condition == "mainland location" {
					s.locations = map[string]Location{"8.8.8.8": {IP: "8.8.8.8", CountryCode: "CN", CheckedAt: time.Now()}}
				}
				if condition == "outside country" {
					s.locations = map[string]Location{"8.8.8.8": {IP: "8.8.8.8", CountryCode: "JP", CheckedAt: time.Now()}}
				}
				if condition == "user paused" {
					if err := s.pauseNetworkNow("user pause"); err != nil {
						t.Fatal(err)
					}
				}
				s.monitorSafetyWithProbe(func(context.Context, cage.Config) (string, error) {
					if condition == "user paused" {
						t.Fatal("monitor probed while paused")
					}
					if condition == "mainland range" {
						return "223.5.5.5", nil
					}
					return "8.8.8.8", nil
				})
				if gate.Status().Mode != cage.GateClosed {
					t.Fatal("unverified or paused network stayed open")
				}
				if (s.recovery.RunID != "") != (condition == "location unavailable") {
					t.Fatalf("incorrect recovery admission for %s: %+v", condition, s.recovery)
				}
			})
		}
	}
}

func TestNetworkRecoveryAdmissionRequiresObservedPressureToDefer(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		name    string
		status  cage.ResourceStatus
		wantJob bool
	}{
		{"memory target could not be applied", cage.ResourceStatus{ObservedAt: now, Error: "内存目标未能应用，保持当前配置"}, true},
		{"failed sample retains stale guest pressure", cage.ResourceStatus{ObservedAt: now.Add(-time.Minute), Error: "资源采样暂时不可用，已暂停内存回收", Pressure: true}, true},
		{"current guest pressure", cage.ResourceStatus{ObservedAt: now, Pressure: true}, false},
		{"current host pressure", cage.ResourceStatus{HostPressure: true}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, gate := failedMonitoringServer(t)
			s.recovery.Next = time.Now().Add(-time.Second)
			tc.status.Version, tc.status.UpdatedAt = 1, time.Now()
			if err := writePrivate(filepath.Join(s.instanceDir(), "cage-resources.json"), tc.status); err != nil {
				t.Fatal(err)
			}
			// Inspect actual job admission before allowing the queued worker to run.
			s.op.Lock()
			s.recoverNetwork()
			job := s.jobs.snapshot()
			s.jobs.cancelRunning()
			s.op.Unlock()
			s.jobs.close()
			if (job.Running && job.Kind == "network-recovery") != tc.wantJob || gate.Status().Mode != cage.GateClosed {
				t.Fatalf("job = %+v, want admitted = %v while gate remains closed", job, tc.wantJob)
			}
		})
	}
}

// A pressure signal that never clears, as the Windows free-memory ratio does
// with a running VM, postpones a recheck for a bounded time only.
func TestNetworkRecoveryPressureDeferralIsBounded(t *testing.T) {
	s, gate := failedMonitoringServer(t)
	s.recovery.Next = time.Now().Add(-time.Second)
	status := cage.ResourceStatus{Version: 1, UpdatedAt: time.Now(), HostPressure: true}
	if err := writePrivate(filepath.Join(s.instanceDir(), "cage-resources.json"), status); err != nil {
		t.Fatal(err)
	}
	admitted := func() bool {
		s.op.Lock()
		defer s.op.Unlock()
		s.recoverNetwork()
		job := s.jobs.snapshot()
		if job.Running {
			s.jobs.cancelRunning()
		}
		return job.Running && job.Kind == "network-recovery"
	}
	if admitted() || s.recovery.pressureSince.IsZero() {
		t.Fatalf("fresh pressure must postpone the recheck: %+v", s.recovery)
	}
	// Later ticks keep the first postponement time.
	first := s.recovery.pressureSince
	if admitted() || !s.recovery.pressureSince.Equal(first) {
		t.Fatalf("pressure within the limit must keep postponing from the first tick: %+v", s.recovery)
	}
	s.mu.Lock()
	s.recovery.pressureSince = time.Now().Add(-networkRecoveryPressureLimit)
	s.mu.Unlock()
	if !admitted() || gate.Status().Mode != cage.GateClosed {
		t.Fatal("pressure past the limit must no longer postpone the recheck, and admission alone must not open the gate")
	}
	s.jobs.close()
}

// #1951: a due recheck runs under host pressure only when the latest probe
// itself shows a calm guest. Missing or older evidence keeps the bounded wait.
func TestNetworkRecoveryHostPressureNeedsCurrentCalmGuestToProceed(t *testing.T) {
	calm := &cage.ResourceSample{Total: 8 << 30, Available: 6 << 30}
	for _, tc := range []struct {
		name     string
		observed time.Duration // relative to UpdatedAt
		guest    *cage.ResourceSample
		pressure bool
		next     time.Duration
		wantJob  bool
	}{
		{"calm guest", 0, calm, false, -time.Second, true},
		{"calm guest before the retry is due", 0, calm, false, time.Minute, false},
		{"guest pressure", 0, calm, true, -time.Second, false},
		{"latest probe failed after a calm sample", -3 * time.Second, calm, false, -time.Second, false},
		{"latest probe failed after a pressured sample", -time.Minute, calm, true, -time.Second, false},
		{"sample newer than the status", 3 * time.Second, calm, false, -time.Second, false},
		{"no guest reading", 0, nil, false, -time.Second, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, gate := failedMonitoringServer(t)
			now := time.Now()
			s.recovery.Next = now.Add(tc.next)
			status := cage.ResourceStatus{Version: 1, UpdatedAt: now, ObservedAt: now.Add(tc.observed), Guest: tc.guest, Pressure: tc.pressure, HostPressure: true}
			if err := writePrivate(filepath.Join(s.instanceDir(), "cage-resources.json"), status); err != nil {
				t.Fatal(err)
			}
			s.op.Lock()
			s.recoverNetwork()
			job := s.jobs.snapshot()
			mode := gate.Status().Mode
			s.jobs.cancelRunning()
			s.op.Unlock()
			s.jobs.close()
			if (job.Running && job.Kind == "network-recovery") != tc.wantJob || mode != cage.GateClosed {
				t.Fatalf("job = %+v gate = %s, want admitted = %v while gate remains closed", job, mode, tc.wantJob)
			}
		})
	}
}

func failedMonitoringServer(t *testing.T) (*Server, *cage.EgressGate) {
	s, gate := grantedToolUpdateServer(t)
	s.setJobForTest(Job{})
	client, err := s.gateClient()
	if err != nil {
		t.Fatal(err)
	}
	s.finishSafetyObservation(context.Background(), client, gate.Status(), "", "guest observation timed out", true, "")
	if gate.Status().Mode != cage.GateClosed || s.recovery.RunID == "" {
		t.Fatal("temporary failure did not revoke and schedule")
	}
	return s, gate
}

func writeResourcePressure(t *testing.T, s *Server, guestPressure, hostPressure bool) {
	t.Helper()
	now := time.Now()
	available := uint64(6 << 30)
	if guestPressure {
		available = 200 << 20
	}
	status := cage.ResourceStatus{
		Version: 1, UpdatedAt: now, ObservedAt: now,
		Pressure: guestPressure, HostPressure: hostPressure,
		Guest: &cage.ResourceSample{Total: 8 << 30, Available: available, SwapTotal: 1900 << 20, SwapFree: 20 << 20, Stall: 2, IOStall300: 50},
	}
	if err := writePrivate(filepath.Join(s.instanceDir(), "cage-resources.json"), status); err != nil {
		t.Fatal(err)
	}
}

func TestNetworkRecoveryProceedsWhenGuestPressureClears(t *testing.T) {
	s, gate := failedMonitoringServer(t)
	writeResourcePressure(t, s, true, false)
	s.recovery.Next = time.Now().Add(-time.Second)
	s.op.Lock()
	s.recoverNetwork()
	if s.jobs.snapshot().Running || !strings.Contains(s.networkRecoveryMessageLocked(time.Now()), "客机内存") {
		s.op.Unlock()
		t.Fatalf("pressured guest admitted a recheck or hid the wait: job=%+v message=%s", s.jobs.snapshot(), s.networkRecoveryMessageLocked(time.Now()))
	}
	writeResourcePressure(t, s, false, false)
	s.recoverNetwork()
	job := s.jobs.snapshot()
	if job.Running {
		s.jobs.cancelRunning()
	}
	s.op.Unlock()
	s.jobs.close()
	if !job.Running || job.Kind != "network-recovery" || gate.Status().Mode != cage.GateClosed {
		t.Fatalf("calm guest did not admit the recheck: %+v gate=%s", job, gate.Status().Mode)
	}
}

func TestNetworkRecoveryAdvancesBackoffAfterGuestPressureClears(t *testing.T) {
	s, gate := failedMonitoringServer(t)
	writeResourcePressure(t, s, true, false)
	expected := s.recovery
	err := s.runNetworkRecovery(expected, func() error { return errors.New("browser settings could not be read") })
	if err == nil || !s.recovery.pressureBackoff || !s.recovery.pressureGuest || !s.recovery.Next.After(time.Now().Add(20*time.Second)) {
		t.Fatalf("failed check under guest pressure did not keep a backoff: %v %+v", err, s.recovery)
	}
	s.op.Lock()
	s.recoverNetwork()
	if s.jobs.snapshot().Running || !strings.Contains(s.networkRecoveryMessageLocked(time.Now()), "客机内存") {
		s.op.Unlock()
		t.Fatalf("backoff under pressure ran early or hid the wait: %+v %s", s.jobs.snapshot(), s.networkRecoveryMessageLocked(time.Now()))
	}
	writeResourcePressure(t, s, false, true)
	s.recoverNetwork()
	if s.jobs.snapshot().Running || !strings.Contains(s.networkRecoveryMessageLocked(time.Now()), "主机内存") {
		s.op.Unlock()
		t.Fatalf("host pressure was ignored: job=%+v message=%s", s.jobs.snapshot(), s.networkRecoveryMessageLocked(time.Now()))
	}
	writeResourcePressure(t, s, false, false)
	s.recoverNetwork()
	job := s.jobs.snapshot()
	if job.Running {
		s.jobs.cancelRunning()
	}
	s.op.Unlock()
	s.jobs.close()
	if !job.Running || job.Kind != "network-recovery" || gate.Status().Mode != cage.GateClosed {
		t.Fatalf("cleared pressure did not advance the pending recheck: %+v", job)
	}
}

func TestNetworkRecoveryDoesNotTreatStaleSampleAsPressureCleared(t *testing.T) {
	s, gate := failedMonitoringServer(t)
	writeResourcePressure(t, s, true, false)
	err := s.runNetworkRecovery(s.recovery, func() error { return errors.New("browser settings could not be read") })
	if err == nil || !s.recovery.pressureBackoff || !s.recovery.Next.After(time.Now().Add(20*time.Second)) {
		t.Fatalf("fresh pressure did not schedule a backoff: %v %+v", err, s.recovery)
	}
	now := time.Now()
	stale := cage.ResourceStatus{
		Version: 1, UpdatedAt: now, ObservedAt: now.Add(-time.Minute),
		Pressure: false, HostPressure: false,
		Guest: &cage.ResourceSample{Total: 8 << 30, Available: 6 << 30},
	}
	if err := writePrivate(filepath.Join(s.instanceDir(), "cage-resources.json"), stale); err != nil {
		t.Fatal(err)
	}
	next := s.recovery.Next
	s.op.Lock()
	s.recoverNetwork()
	running := s.jobs.snapshot().Running
	kept := s.recovery.Next.Equal(next)
	s.op.Unlock()
	s.jobs.close()
	if running || !kept || gate.Status().Mode != cage.GateClosed {
		t.Fatalf("stale sample was treated as recovered pressure: running=%v next=%s gate=%s", running, s.recovery.Next, gate.Status().Mode)
	}
}

func TestNetworkRecoveryKeepsBackoffWhenGuestIsCalm(t *testing.T) {
	s, _ := failedMonitoringServer(t)
	writeResourcePressure(t, s, false, false)
	err := s.runNetworkRecovery(s.recovery, func() error { return errors.New("browser settings could not be read") })
	if err == nil || s.recovery.pressureBackoff || !s.recovery.Next.After(time.Now().Add(20*time.Second)) {
		t.Fatalf("calm failure changed backoff: %v %+v", err, s.recovery)
	}
	next := s.recovery.Next
	s.op.Lock()
	s.recoverNetwork()
	running := s.jobs.snapshot().Running
	kept := s.recovery.Next.Equal(next)
	s.op.Unlock()
	s.jobs.close()
	if running || !kept {
		t.Fatalf("calm backoff was skipped: running=%v next=%s", running, s.recovery.Next)
	}
}

func stubRecheckExitIP(t *testing.T, probe func(context.Context, cage.Config) (string, error)) {
	t.Helper()
	original := recheckExitIP
	recheckExitIP = probe
	t.Cleanup(func() { recheckExitIP = original })
}

// While the node is unreachable, a due recheck only records its failure. The
// job it used to start held the lifecycle lock through every probe timeout.
func TestUnreachableRouteReschedulesRecheckWithoutJob(t *testing.T) {
	for _, tc := range []struct {
		name             string
		routeAnswers     bool
		exitErr          error
		wantJob, applied bool
	}{
		{name: "node unreachable", exitErr: cage.ErrProxyConnectFailed, applied: true},
		{name: "route answers", routeAnswers: true, wantJob: true},
		{name: "only the warm-up target is blocked", wantJob: true},
		{name: "probe cancelled", exitErr: context.Canceled, wantJob: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, gate := failedMonitoringServer(t)
			serveDelayCore(t, s.profile, func(w http.ResponseWriter, r *http.Request) {
				if !tc.routeAnswers {
					w.WriteHeader(http.StatusGatewayTimeout)
					return
				}
				_, _ = fmt.Fprint(w, `{"delay":1}`)
			})
			stubRecheckExitIP(t, func(context.Context, cage.Config) (string, error) {
				if tc.routeAnswers {
					t.Error("a reachable route was probed again")
				}
				s.mu.Lock()
				message := s.networkRecoveryMessageLocked(time.Now())
				s.mu.Unlock()
				if !strings.Contains(message, "正在执行自动完整重检") {
					t.Errorf("probe is not reported: %s", message)
				}
				return "8.8.8.8", tc.exitErr
			})
			if route := s.observeRecoveryRoute(t.Context()); route != (recoveryRoute{}) {
				t.Fatalf("probed before the retry was due: %+v", route)
			}
			s.recovery.Next = time.Now().Add(-time.Second)
			before := s.recovery
			epoch := gate.Status().Epoch
			route := s.observeRecoveryRoute(t.Context())
			s.op.Lock()
			s.recoverNetworkVia(route)
			job := s.jobs.snapshot()
			s.jobs.cancelRunning()
			recovery := s.recovery
			s.op.Unlock()
			s.jobs.close()
			if (job.Running && job.Kind == "network-recovery") != tc.wantJob {
				t.Fatalf("job = %+v, want admitted = %v", job, tc.wantJob)
			}
			if gate.Status().Mode != cage.GateClosed {
				t.Fatal("gate opened without a full check")
			}
			if !tc.applied {
				return
			}
			if recovery.Attempts != before.Attempts+1 || !recovery.Next.After(time.Now().Add(20*time.Second)) || recovery.Epoch != epoch || gate.Status().Epoch != epoch {
				t.Fatalf("failure did not keep the backoff: before=%+v after=%+v", before, recovery)
			}
			s.mu.Lock()
			view := s.interruptionStatusLocked(time.Now())
			s.mu.Unlock()
			if view == nil || view.LastCheckedAt == nil || view.LastError == "" || view.Next == nil {
				t.Fatalf("failed recheck is not shown: %+v", view)
			}
		})
	}
}

// A retry replaced while its route was probed must not inherit the failure.
func TestUnreachableRouteDoesNotApplyToNewerRetry(t *testing.T) {
	s, gate := failedMonitoringServer(t)
	s.recovery.Next = time.Now().Add(-time.Second)
	route := recoveryRoute{recovery: s.recovery, err: cage.ErrProxyConnectFailed}
	gate.Close("运行监测未能续期")
	s.scheduleNetworkRecovery(gate.Status())
	s.recovery.Next = time.Now().Add(-time.Second)
	s.op.Lock()
	s.recoverNetworkVia(route)
	job := s.jobs.snapshot()
	s.jobs.cancelRunning()
	attempts := s.recovery.Attempts
	s.op.Unlock()
	s.jobs.close()
	if !job.Running || job.Kind != "network-recovery" || attempts != 0 {
		t.Fatalf("stale probe postponed the newer retry: job=%+v attempts=%d", job, attempts)
	}
}

// probeBoundExit samples the exit of a retry that waits for its bound address.
// A second probe would double the requests and announce a check that is not due.
func TestRouteProbeLeavesBoundExitWaitAlone(t *testing.T) {
	s, _ := failedMonitoringServer(t)
	probes := 0
	stubRecheckExitIP(t, func(context.Context, cage.Config) (string, error) {
		probes++
		return "", cage.ErrProxyConnectFailed
	})
	s.recovery.Next = time.Now().Add(-time.Second)
	s.recovery.staticExit = waitForBoundIP
	if route := s.observeRecoveryRoute(t.Context()); route != (recoveryRoute{}) || probes != 0 {
		t.Fatalf("probed while waiting for the bound address: %+v, %d probes", route, probes)
	}
	// Once the address is back, an unreachable node still ends the attempt early.
	s.recovery.staticExit = boundIPObserved
	if route := s.observeRecoveryRoute(t.Context()); route.err == nil || probes != 1 {
		t.Fatalf("due full recheck was not probed: %+v, %d probes", route, probes)
	}
}

func TestUnreachableRouteEndsCheckOnlyWhenExitFails(t *testing.T) {
	s, _ := grantedToolUpdateServer(t)
	cfg, err := loadConfig(s.configPath)
	if err != nil {
		t.Fatal(err)
	}
	stubRecheckExitIP(t, func(context.Context, cage.Config) (string, error) { return "8.8.8.8", nil })
	if evidence, err := s.unreachableRoute(t.Context(), cfg); evidence != "" || err != nil {
		t.Fatalf("reachable exit ended the check: %q %v", evidence, err)
	}
	stubRecheckExitIP(t, func(context.Context, cage.Config) (string, error) { return "", cage.ErrProxyConnectFailed })
	if evidence, err := s.unreachableRoute(t.Context(), cfg); evidence == "" || err != nil {
		t.Fatalf("unreachable exit has no evidence: %q %v", evidence, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if evidence, err := s.unreachableRoute(ctx, cfg); evidence != "" || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled check reported the node: %q %v", evidence, err)
	}
}

func TestNetworkRecoveryDoesNotReusePriorGrant(t *testing.T) {
	s, gate := failedMonitoringServer(t)
	expected := s.recovery
	called := false
	err := s.runNetworkRecovery(expected, func() error {
		called = true
		if gate.Status().Mode != cage.GateClosed {
			t.Fatal("opened before full check")
		}
		return errors.New("new full check failed")
	})
	if !called || err == nil || gate.Status().Mode != cage.GateClosed || s.recovery.Attempts != 1 || !s.recovery.Next.After(time.Now().Add(20*time.Second)) {
		t.Fatal("failed check did not remain closed with backoff", err, s.recovery)
	}
}

func TestNetworkRecoveryHonorsInterveningChanges(t *testing.T) {
	for _, change := range []string{"pause", "configuration", "new-check", "stop"} {
		t.Run(change, func(t *testing.T) {
			s, gate := failedMonitoringServer(t)
			expected := s.recovery
			switch change {
			case "pause":
				if err := s.pauseNetworkNow("user pause"); err != nil {
					t.Fatal(err)
				}
			case "configuration":
				cfg, _ := loadConfig(s.configPath)
				cfg.Timezone = "Asia/Tokyo"
				if err := writePrivate(s.configPath, cfg); err != nil {
					t.Fatal(err)
				}
			case "new-check":
				if err := gate.BeginCheck(); err != nil {
					t.Fatal(err)
				}
			case "stop":
				s.closing = true
			}
			err := s.runNetworkRecovery(expected, func() error { t.Fatal("stale recovery ran"); return nil })
			if !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			if s.recovery.RunID != "" {
				t.Fatal("stale recovery retained")
			}
		})
	}
}

func TestObsoleteNetworkRecoveryLeavesNewerRetryScheduled(t *testing.T) {
	for _, change := range []string{"reclosed", "resumed"} {
		t.Run(change, func(t *testing.T) {
			s, gate := failedMonitoringServer(t)
			expected := s.recovery
			switch change {
			case "reclosed":
				gate.Close("运行监测未能续期")
			case "resumed":
				s.mu.Lock()
				s.safety.pauseVersion++
				s.mu.Unlock()
			}
			s.scheduleNetworkRecovery(gate.Status())
			newer := s.recovery
			if newer.RunID == "" || newer == expected {
				t.Fatal("newer retry was not scheduled", newer)
			}
			err := s.runNetworkRecovery(expected, func() error { t.Fatal("obsolete recovery ran"); return nil })
			if !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			if s.recovery != newer {
				t.Fatal("obsolete recovery dropped the newer retry", s.recovery)
			}
		})
	}
}

func TestNetworkRecoverySuccessfulFullCheckClearsRetry(t *testing.T) {
	s, gate := failedMonitoringServer(t)
	expected := s.recovery
	err := s.runNetworkRecovery(expected, func() error {
		if err := gate.BeginCheck(); err != nil {
			return err
		}
		state := gate.Status()
		report := *state.Report
		report.CheckID = state.CheckID
		report.ID = "fresh-recovery"
		report.CreatedAt = time.Now()
		for i := range report.Checks {
			report.Checks[i].CheckedAt = report.CreatedAt
		}
		return gate.Grant(report)
	})
	if err != nil || gate.Status().Mode != cage.GateOpen || s.recovery.RunID != "" {
		t.Fatal(err, gate.Status().Mode, s.recovery)
	}
}

func TestConfigurationMismatchDoesNotScheduleRecovery(t *testing.T) {
	s, gate := grantedToolUpdateServer(t)
	s.setJobForTest(Job{})
	state := gate.Status()
	cfg, _ := loadConfig(s.configPath)
	cfg.Timezone = "Asia/Tokyo"
	if err := writePrivate(s.configPath, cfg); err != nil {
		t.Fatal(err)
	}
	client, _ := s.gateClient()
	s.finishSafetyObservation(context.Background(), client, state, "", "guest observation timed out", true, "")
	if s.recovery.RunID != "" || gate.Status().Mode != cage.GateClosed {
		t.Fatal("configuration change got transient recovery")
	}
}

func appliedProxyHealthServer(t *testing.T) (*Server, *cage.EgressGate) {
	t.Helper()
	s, gate := grantedToolUpdateServer(t)
	s.setJobForTest(Job{})
	p, err := managedproxy.Load(s.profile)
	if err != nil {
		t.Fatal(err)
	}
	p.Sources = []managedproxy.Source{{
		ID:   "src-1",
		Name: "Fixture",
		Nodes: []managedproxy.Node{{
			ID:     "node-1",
			Name:   "Exit",
			Type:   "socks5",
			Config: map[string]any{"name": "node-1", "type": "socks5", "server": "203.0.113.10", "port": 1080},
		}},
	}}
	p.Selected = "node-1"
	p.Revision = "rev-1"
	if err := p.Save(s.profile); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadConfig(s.configPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ProxyURL = p.Endpoint()
	cfg.ProxyRevision = p.Revision
	if err := writePrivate(s.configPath, cfg); err != nil {
		t.Fatal(err)
	}
	// Replace the gate with one matching the applied proxy configuration.
	newGate, err := cage.NewEgressGate(cfg)
	if err != nil {
		t.Fatal(err)
	}
	stop, err := cage.StartGateControl(s.configPath, s.instanceDir(), newGate)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	if err := newGate.BeginCheck(); err != nil {
		t.Fatal(err)
	}
	grantTestGate(t, newGate)
	s.publishGate(newGate.Status())
	_ = gate
	return s, newGate
}

func TestProxyHealthRecoverySchedulesFullRecheckAfterCoreRecovers(t *testing.T) {
	s, gate := appliedProxyHealthServer(t)
	unhealthy := func(context.Context, string, managedproxy.Store) string { return "readiness.configs.timeout" }
	healthy := func(context.Context, string, managedproxy.Store) string { return "" }

	// Step 1: Transient proxy health failure closes the gate without scheduling recovery yet.
	s.checkProxyHealthWith(unhealthy)
	closed := gate.Status()
	if closed.Mode != cage.GateClosed || closed.Reason != proxyNotReadyReason {
		t.Fatalf("expected closed gate with proxy reason, got %+v", closed)
	}
	if s.recovery.RunID != "" {
		t.Fatalf("recovery scheduled while proxy core is still unhealthy: %+v", s.recovery)
	}

	// Step 2: Core recovers -> schedules full recheck (15s wait) while keeping gate closed.
	s.checkProxyHealthWith(healthy)
	if gate.Status().Mode != cage.GateClosed {
		t.Fatalf("healthy proxy reopened gate directly without full recheck: %+v", gate.Status())
	}
	first := s.recovery
	if first.RunID != closed.RunID || first.Epoch != closed.Epoch || first.Configuration != closed.Configuration || first.Attempts != 0 {
		t.Fatalf("unexpected scheduled recovery: %+v (gate=%+v)", first, closed)
	}
	if !first.Next.After(time.Now().Add(10 * time.Second)) {
		t.Fatalf("recovery did not preserve 15s wait: %+v", first)
	}

	// Step 3: Repeated healthy ticks do not overwrite the existing schedule or backoff.
	s.mu.Lock()
	s.recovery.Attempts = 2
	s.recovery.Next = time.Now().Add(45 * time.Second)
	backedOff := s.recovery
	s.mu.Unlock()
	s.checkProxyHealthWith(healthy)
	if s.recovery != backedOff {
		t.Fatalf("repeated healthy tick reset backoff: got %+v, want %+v", s.recovery, backedOff)
	}

	// A second readiness failure freezes this attempt without replacing its closure.
	s.checkProxyHealthWith(unhealthy)
	if s.recovery.Epoch != first.Epoch || gate.Status().Epoch != first.Epoch || s.recovery.Attempts != backedOff.Attempts {
		t.Fatalf("second proxy failure lost the pending recovery: recovery=%+v gate=%+v", s.recovery, gate.Status())
	}

	// Step 5: Core recovers again and full check passes -> gate opens and recovery clears.
	s.checkProxyHealthWith(healthy)
	expected := s.recovery
	if expected.Epoch != gate.Status().Epoch || expected.Next.After(time.Now()) || expected.Attempts != backedOff.Attempts {
		t.Fatalf("healthy edge did not expedite the existing recovery: %+v (gate=%+v)", expected, gate.Status())
	}
	err := s.runNetworkRecovery(expected, func() error {
		if err := gate.BeginCheck(); err != nil {
			return err
		}
		state := gate.Status()
		report := *state.Report
		report.CheckID = state.CheckID
		report.ID = "proxy-health-recovered"
		report.CreatedAt = time.Now()
		for i := range report.Checks {
			report.Checks[i].CheckedAt = report.CreatedAt
		}
		return gate.Grant(report)
	})
	if err != nil || gate.Status().Mode != cage.GateOpen || s.recovery.RunID != "" {
		t.Fatalf("full recovery failed: err=%v gate=%+v recovery=%+v", err, gate.Status(), s.recovery)
	}
}

func TestProxyHealthRecoveryRespectsPauseConfigReportAndReason(t *testing.T) {
	unhealthy := func(context.Context, string, managedproxy.Store) string { return "readiness.configs" }
	healthy := func(context.Context, string, managedproxy.Store) string { return "" }

	for _, tc := range []string{"manual-pause", "config-changed", "other-close-reason", "no-prior-report"} {
		t.Run(tc, func(t *testing.T) {
			s, gate := appliedProxyHealthServer(t)
			switch tc {
			case "manual-pause":
				s.checkProxyHealthWith(unhealthy)
				if err := s.pauseNetworkNow("用户暂停外网"); err != nil {
					t.Fatal(err)
				}
			case "config-changed":
				s.checkProxyHealthWith(unhealthy)
				cfg, _ := loadConfig(s.configPath)
				cfg.Timezone = "Asia/Tokyo"
				if err := writePrivate(s.configPath, cfg); err != nil {
					t.Fatal(err)
				}
			case "other-close-reason":
				gate.Close("出口位于不允许的地区")
				s.publishGate(gate.Status())
				s.checkProxyHealthWith(unhealthy)
			case "no-prior-report":
				cfg, _ := loadConfig(s.configPath)
				freshGate, err := cage.NewEgressGate(cfg)
				if err != nil {
					t.Fatal(err)
				}
				stop, err := cage.StartGateControl(s.configPath, s.instanceDir(), freshGate)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(stop)
				freshGate.Close(proxyNotReadyReason)
				s.publishGate(freshGate.Status())
				gate = freshGate
			}
			s.checkProxyHealthWith(healthy)
			if s.recovery.RunID != "" {
				t.Fatalf("%s unexpectedly scheduled recovery: %+v", tc, s.recovery)
			}
			if gate.Status().Mode != cage.GateClosed {
				t.Fatalf("%s unexpectedly opened gate: %+v", tc, gate.Status())
			}
		})
	}
}

func TestCoreReadinessDuringExitRecoveryExpeditesOnlyOnce(t *testing.T) {
	s, gate := appliedProxyHealthServer(t)
	down := func(context.Context, string, managedproxy.Store) string { return "readiness.configs.timeout" }
	up := func(context.Context, string, managedproxy.Store) string { return "" }
	gate.Close("宿主出口采样失败")
	closed := gate.Status()
	s.publishGate(closed)
	s.scheduleNetworkRecovery(closed)
	s.recovery.Attempts = 3
	s.recovery.Next = time.Now().Add(2 * time.Minute)
	prior := s.recovery
	s.checkProxyHealthWith(up)
	if s.recovery != prior {
		t.Fatal("steady readiness expedited a sample failure")
	}
	s.checkProxyHealthWith(down)
	s.checkProxyHealthWith(down)
	if gate.Status().Epoch != closed.Epoch || s.recovery.Attempts != prior.Attempts || s.recovery.Next != prior.Next {
		t.Fatalf("unavailable core replaced the closed gate or its backoff: %+v", s.recovery)
	}
	// A due retry must still wait until the core can serve it.
	s.recovery.Next = time.Now().Add(-time.Second)
	s.recoverNetwork()
	if s.jobs.snapshot().Running {
		t.Fatal("full recheck admitted while core unavailable")
	}
	s.recovery.Next = prior.Next
	s.checkProxyHealthWith(up)
	first := s.recovery
	if first.Next.After(time.Now()) || first.Attempts != prior.Attempts || gate.Status().Mode != cage.GateClosed {
		t.Fatalf("recovery was not expedited in place: %+v", first)
	}
	// Keep the next failed full check's regular backoff, even across a second flap.
	if err := s.runNetworkRecovery(first, func() error { return errors.New("dns unavailable") }); err == nil {
		t.Fatal("expected failed full check")
	}
	later := s.recovery
	s.checkProxyHealthWith(down)
	s.checkProxyHealthWith(up)
	if s.recovery != later || later.Attempts != 4 || time.Until(later.Next) < 3*time.Minute {
		t.Fatalf("second edge restarted or shortened backoff: %+v vs %+v", s.recovery, later)
	}
}

func TestSupersededRecheckCannotAdoptAnotherClosure(t *testing.T) {
	s, g := failedMonitoringServer(t)
	expected := s.recovery
	err := s.runNetworkRecovery(expected, func() error {
		g.Close("new policy failure")
		return cage.ErrObservationSuperseded
	})
	if !errors.Is(err, cage.ErrObservationSuperseded) || s.recovery.RunID != "" || g.Status().Reason != "new policy failure" {
		t.Fatal("obsolete check scheduled recovery for another closure", err)
	}
}

// #1410: the failed probe's retry delay and the memory-pressure wait overlap.
// Otherwise an already backed-off client can spend ten minutes without a check.
func TestNetworkRecoveryPressureIncludesFailedAttemptBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &Server{profile: t.TempDir(), ready: true}
		s.recovery = networkRecovery{RunID: "pressure", Attempts: 5}
		writeResourcePressure(t, s, true, false)
		_ = s.finishNetworkRecovery(s.recovery, errors.New("browser unavailable"))
		s.op.Lock()
		defer func() { s.jobs.cancelRunning(); s.op.Unlock(); s.jobs.close() }()
		time.Sleep(networkRecoveryPressureLimit - time.Second)
		writeResourcePressure(t, s, true, false)
		s.recoverNetwork()
		if s.jobs.snapshot().Running {
			t.Fatal("retried during the normal failure backoff")
		}
		time.Sleep(time.Second)
		s.recoverNetwork()
		if job := s.jobs.snapshot(); !job.Running || job.Kind != "network-recovery" {
			t.Fatalf("no recheck after %v under continuous guest memory pressure", networkRecoveryPressureLimit)
		}
	})
}

// #1951: the first failed check retries after 30 seconds. Host pressure beside
// a calm guest neither extends nor shortens that delay.
func TestNetworkRecoveryBackoffAfterFailureUnderHostPressure(t *testing.T) {
	type reading struct{ guest, host, probeFailed bool }
	type step struct {
		at time.Duration // since the failed check
		reading
		wantJob bool
	}
	hostOnly := reading{host: true}
	both := reading{guest: true, host: true}
	unknown := reading{host: true, probeFailed: true}
	for _, tc := range []struct {
		name    string
		failed  reading
		message string
		steps   []step
	}{
		{"host pressure stays", hostOnly, "30 秒", []step{
			{29 * time.Second, hostOnly, false}, {30 * time.Second, hostOnly, true}}},
		{"host pressure clears early", hostOnly, "30 秒", []step{
			{10 * time.Second, reading{}, false}, {30 * time.Second, reading{}, true}}},
		{"guest pressure follows", hostOnly, "30 秒", []step{
			{30 * time.Second, both, false}, {networkRecoveryPressureLimit - time.Second, both, false}, {networkRecoveryPressureLimit, both, true}}},
		{"guest pressure eases to host only", both, "客机和主机内存", []step{
			{10 * time.Second, hostOnly, false}, {30 * time.Second, hostOnly, true}}},
		{"guest probe keeps failing", unknown, "主机内存", []step{
			{30 * time.Second, unknown, false}, {networkRecoveryPressureLimit - time.Second, unknown, false}, {networkRecoveryPressureLimit, unknown, true}}},
		{"guest probe recovers", unknown, "主机内存", []step{
			{30 * time.Second, unknown, false}, {35 * time.Second, hostOnly, true}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := &Server{profile: t.TempDir(), ready: true}
				s.recovery = networkRecovery{RunID: "pressure"}
				s.safety.Gate = &cage.GateStatus{RunID: "pressure", Mode: cage.GateClosed}
				observe := func(r reading) {
					writeResourcePressure(t, s, r.guest, r.host)
					if !r.probeFailed {
						return
					}
					status, err := cage.ReadResourceStatus(s.instanceDir())
					if err != nil {
						t.Fatal(err)
					}
					status.ObservedAt = status.UpdatedAt.Add(-3 * time.Second)
					if err := writePrivate(filepath.Join(s.instanceDir(), "cage-resources.json"), status); err != nil {
						t.Fatal(err)
					}
				}
				observe(tc.failed)
				failedAt := time.Now()
				_ = s.finishNetworkRecovery(s.recovery, errors.New("browser unavailable"))
				if message := s.networkRecoveryMessageLocked(failedAt); !strings.Contains(message, tc.message) {
					t.Fatalf("wait message = %q, want %q", message, tc.message)
				}
				s.op.Lock()
				defer func() { s.jobs.cancelRunning(); s.op.Unlock(); s.jobs.close() }()
				for _, step := range tc.steps {
					time.Sleep(time.Until(failedAt.Add(step.at)))
					observe(step.reading)
					s.recoverNetwork()
					if job := s.jobs.snapshot(); (job.Running && job.Kind == "network-recovery") != step.wantJob {
						t.Fatalf("%v after the failure: job = %+v, want admitted = %v; recovery = %+v", step.at, job, step.wantJob, s.recovery)
					}
				}
			})
		})
	}
}

func staticDriftServer(t *testing.T, source string) (*Server, *cage.EgressGate) {
	t.Helper()
	s := testServer(t)
	cfg, err := loadConfig(s.configPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ExitPolicy = cage.ExitPolicy{Mode: "static", IP: "8.8.8.8"}.Normalized()
	if err := writePrivate(s.configPath, cfg); err != nil {
		t.Fatal(err)
	}
	gate, err := cage.NewEgressGate(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(s.instanceDir(), 0700); err != nil {
		t.Fatal(err)
	}
	stop, err := cage.StartGateControl(s.configPath, s.instanceDir(), gate)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	if err := gate.BeginCheck(); err != nil {
		t.Fatal(err)
	}
	grantTestGate(t, gate)
	s.ready = true
	open := gate.Status()
	s.publishGate(open)
	s.safety.VerifiedAt = time.Now().Add(-time.Minute)
	if source == "settings" {
		if err := s.finishLocationProbe(t.Context(), &open, cfg, Location{IP: "8.8.4.4", CountryCode: "US"}, nil); err != nil {
			t.Fatal(err)
		}
	} else {
		s.monitorSafetyWithProbe(func(context.Context, cage.Config) (string, error) { return "8.8.4.4", nil })
	}
	if gate.Status().Mode != cage.GateClosed || s.recovery.RunID == "" {
		t.Fatalf("%s drift left gate %q (%s), recovery pending = %v", source, gate.Status().Mode, gate.Status().Reason, s.recovery.RunID != "")
	}
	return s, gate
}

func TestStaticExitMustReturnBeforeAFullRecoveryCheck(t *testing.T) {
	for _, source := range []string{"monitor", "settings"} {
		t.Run(source, func(t *testing.T) {
			s, gate := staticDriftServer(t, source)
			s.monitorSafetyWithProbe(func(context.Context, cage.Config) (string, error) {
				t.Fatal("probed before the retry time")
				return "", nil
			})
			for _, ip := range []string{"8.8.4.4", "", "8.8.8.8"} {
				s.recovery.Next = time.Now().Add(-time.Second)
				calls := 0
				s.monitorSafetyWithProbe(func(_ context.Context, cfg cage.Config) (string, error) {
					calls++
					if cfg.ExitPolicy.IP != "8.8.8.8" || gate.Status().Mode != cage.GateClosed {
						t.Fatal("rule changed or gate opened for preflight")
					}
					if ip == "" {
						return "", context.DeadlineExceeded
					}
					return ip, nil
				})
				if calls != 1 || gate.Status().Mode != cage.GateClosed {
					t.Fatalf("sample %q: calls %d, mode %s", ip, calls, gate.Status().Mode)
				}
				if ip != "8.8.8.8" && !s.recovery.Next.After(time.Now()) {
					t.Fatalf("no backoff after %q", ip)
				}
			}
			expected := s.recovery
			if time.Now().Before(expected.Next) {
				t.Fatal("original IP returned but no full check due")
			}
			called := false
			err := s.runNetworkRecovery(expected, func() error {
				called = true
				if gate.Status().Mode != cage.GateClosed {
					t.Fatal("sample alone granted access")
				}
				if err := gate.BeginCheck(); err != nil {
					return err
				}
				grantTestGate(t, gate)
				s.publishGate(gate.Status())
				return nil
			})
			if err != nil || !called || s.recovery.RunID != "" || gate.Status().Mode != cage.GateOpen {
				t.Fatalf("recovery failed: %v, called %v", err, called)
			}
		})
	}
}

func TestStaticExitRetryDoesNotRaceUserChanges(t *testing.T) {
	for _, change := range []string{"pause", "stop", "node", "new check"} {
		t.Run(change, func(t *testing.T) {
			s, gate := staticDriftServer(t, "monitor")
			s.recovery.Next = time.Now().Add(-time.Second)
			s.op.Lock()
			s.recoverNetwork()
			job := s.jobs.snapshot()
			s.op.Unlock()
			if job.Running {
				t.Fatal("queued a full check before probing the bound address")
			}
			old := s.recovery
			s.monitorSafetyWithProbe(func(_ context.Context, cfg cage.Config) (string, error) {
				switch change {
				case "pause":
					if err := s.pauseNetworkNow("manual pause"); err != nil {
						t.Fatal(err)
					}
				case "stop":
					s.beginClose()
				case "node":
					cfg.ProxyRevision = "different-node"
					if err := writePrivate(s.configPath, cfg); err != nil {
						t.Fatal(err)
					}
				case "new check":
					if err := gate.BeginCheck(); err != nil {
						t.Fatal(err)
					}
					gate.Close("other check failed")
					s.scheduleNetworkRecovery(gate.Status())
				}
				return "8.8.8.8", nil
			})
			if gate.Status().Mode != cage.GateClosed || s.recovery == old {
				t.Fatalf("%s left the old retry active: %+v", change, s.recovery)
			}
			if change == "new check" {
				if s.recovery.Epoch != gate.Status().Epoch {
					t.Fatal("newer retry was lost")
				}
			} else if s.recovery.RunID != "" {
				t.Fatalf("%s did not cancel recovery", change)
			}
		})
	}
}

func TestManualStaticDriftFailureKeepsRecoveryClosedAndScheduled(t *testing.T) {
	s, gate := staticDriftServer(t, "monitor")
	client, err := s.gateClient()
	if err != nil {
		t.Fatal(err)
	}
	owned, err := client.BeginCheck(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	s.publishGate(owned)
	report := *owned.Report
	report.CheckID, report.CreatedAt = owned.CheckID, time.Now()
	cfg, _ := loadConfig(s.configPath)
	for i, check := range report.Checks {
		report.Checks[i].CheckedAt = report.CreatedAt
		if check.ID == "exit_consistency" {
			report.Checks[i].State, report.Checks[i].Evidence = cfg.ExitPolicy.Evaluate("8.8.4.4", nil)
		}
	}
	s.publishReport(report)
	rejected := report.Authorizes(owned.RunID, owned.Configuration, time.Now())
	if rejected == nil {
		t.Fatal("ten checks must not suffice")
	}
	if s.finishSafetyCheck(client, owned, false, rejected) == nil {
		t.Fatal("missing deviation failure")
	}
	if gate.Status().Mode != cage.GateClosed || s.recovery.Epoch != gate.Status().Epoch || s.recovery.Next.Before(time.Now()) {
		t.Fatalf("failed manual check lost the static retry: %+v", s.recovery)
	}
	s.recovery.Next = time.Now().Add(-time.Second)
	calls := 0
	s.monitorSafetyWithProbe(func(context.Context, cage.Config) (string, error) { calls++; return "8.8.4.4", nil })
	if calls != 1 || gate.Status().Mode != cage.GateClosed {
		t.Fatal("manual failure did not resume sampling under a closed gate")
	}
}

func TestStaticExitFailedFullCheckRequiresFreshBoundSample(t *testing.T) {
	s, gate := staticDriftServer(t, "monitor")
	s.recovery.Next = time.Now().Add(-time.Second)
	s.monitorSafetyWithProbe(func(context.Context, cage.Config) (string, error) { return "8.8.8.8", nil })
	failed := errors.New("联网检查未通过：浏览器时区与语言未通过。外网保持关闭。")
	err := s.runNetworkRecovery(s.recovery, func() error {
		if err := gate.BeginCheck(); err != nil {
			return err
		}
		gate.Close(failed.Error())
		s.publishGate(gate.Status())
		return failed
	})
	if !errors.Is(err, failed) || gate.Status().Mode != cage.GateClosed || !s.recovery.Next.After(time.Now()) {
		t.Fatalf("failed full check did not stay closed and back off: %v", err)
	}
	s.recovery.Next = time.Now().Add(-time.Second)
	s.monitorSafetyWithProbe(func(context.Context, cage.Config) (string, error) { return "", context.DeadlineExceeded })
	view := s.interruptionStatusLocked(time.Now())
	if view == nil || view.LastProbeAt == nil || !strings.Contains(view.LastProbe, "无法检测") || !strings.Contains(view.LastError, "浏览器时区与语言") || view.Wait != "static_ip" || view.Next == nil || !view.Next.After(time.Now()) {
		t.Fatalf("missing probe or full-check failure: %+v", view)
	}
	s.recovery.Next = time.Now().Add(-time.Second)
	s.monitorSafetyWithProbe(func(context.Context, cage.Config) (string, error) { return "8.8.4.4", nil })
	view = s.interruptionStatusLocked(time.Now())
	if view == nil || !strings.Contains(view.LastProbe, "偏离") || view.Next == nil || !view.Next.After(time.Now()) || gate.Status().Mode != cage.GateClosed {
		t.Fatalf("second drift was missed: %+v", view)
	}
}

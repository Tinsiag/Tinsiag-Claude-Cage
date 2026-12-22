package desktopclient

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// A launcher that starts a replacement while a handed-off service exits keeps
// the profile lock. The timeout must name that, not report a stuck service.
func TestHandedOffControllerExitTimeoutNamesReplacement(t *testing.T) {
	previous := controllerExitPolls
	controllerExitPolls = 2
	defer func() { controllerExitPolls = previous }()
	for _, kind := range []string{"replacement", "same"} {
		t.Run(kind, func(t *testing.T) {
			profile := t.TempDir()
			lock, err := OpenControllerLock(profile, os.O_CREATE|os.O_RDWR)
			if err != nil {
				t.Fatal(err)
			}
			defer lock.Close()
			if err := LockController(lock); err != nil {
				t.Fatal(err)
			}
			defer UnlockController(lock)
			old := ControlFile{Port: 40000, Token: RandomToken(), PID: 4242}
			current := old
			if kind == "replacement" {
				current = ControlFile{Port: 40001, Token: RandomToken(), PID: 4343}
			}
			if err := WritePrivate(filepath.Join(profile, "control.json"), current); err != nil {
				t.Fatal(err)
			}
			c := &Controller{Profile: profile, Record: old, Launch: LaunchResponse{DesktopGateway: true}}
			err = c.WaitForExit()
			if err == nil {
				t.Fatal("held lock reported as released")
			}
			replaced := strings.Contains(err.Error(), "又启动了新的桌面连接服务（进程 4343，原进程 4242）")
			if (kind == "replacement") != replaced || !strings.Contains(err.Error(), "桌面连接服务") {
				t.Fatalf("exit timeout does not identify the service state: %v", err)
			}
		})
	}
}

// Two windows can both see a free profile before the child publishes its
// listener. If the first start fails, the second must be able to take over.
func TestGatewayLaunchWaitsForInFlightStart(t *testing.T) {
	profile := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		failed := errors.New("start interrupted")
		var starting atomic.Bool
		launch := func() {
			_, err := WorkloadLauncher(nil, nil, nil).DesktopLaunch(profile, true, DesktopOptions{}, func() error {
				if starting.Swap(true) {
					t.Error("started two gateways concurrently")
				}
				defer starting.Store(false)
				time.Sleep(time.Second)
				return failed
			})
			if !errors.Is(err, failed) {
				t.Errorf("could not start after interruption: %v", err)
			}
		}
		var windows sync.WaitGroup
		windows.Go(launch)
		windows.Go(launch)
		windows.Wait()
	})
}

func TestGatewayRetiresIfWindowDiesBeforeRegistration(t *testing.T) {
	child := exec.Command(os.Args[0], "-test.run=^$")
	if err := child.Run(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CAGE_DESKTOP_OWNER_PID", strconv.Itoa(child.Process.Pid))
	synctest.Test(t, func(t *testing.T) {
		done := make(chan struct{})
		s := Endpoint{State: &State{}, Shutdown: func() { close(done) }}
		s.TrackInitialWindow()
		go s.WatchDesktopOwners(done)
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			close(done)
			t.Error("gateway outlived its only window")
		}
	})
}

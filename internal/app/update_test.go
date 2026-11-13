package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/muhammetsafak/TokenMetrics/internal/collector"
	"github.com/muhammetsafak/TokenMetrics/internal/model"
	"github.com/muhammetsafak/TokenMetrics/internal/notify"
	"github.com/muhammetsafak/TokenMetrics/internal/store"
	"github.com/muhammetsafak/TokenMetrics/internal/update"
)

const testTarget = "/apps/TokenMetrics"

func testRelease(t *testing.T, tag string) update.Release {
	t.Helper()
	v, err := update.ParseVersion(tag)
	if err != nil {
		t.Fatal(err)
	}
	return update.Release{Tag: tag, Version: v, URL: ReleasePagePrefix + "tag/" + tag}
}

// fakeUpdateClient serves a fixed release list through the real selection
// rules (update.Latest), so "skipped" and "beta" behave as in production, and
// counts what the application asks of the network.
type fakeUpdateClient struct {
	t        *testing.T
	mu       sync.Mutex
	releases []update.Release
	checkErr error
	dlErr    error
	checks   atomic.Int32
	dls      atomic.Int32
	skipArgs []string // the skipped argument of each check
	betaArgs []bool
}

func (c *fakeUpdateClient) Check(_ context.Context, current string, beta bool, skipped string) (update.Release, bool, error) {
	c.checks.Add(1)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.skipArgs = append(c.skipArgs, skipped)
	c.betaArgs = append(c.betaArgs, beta)
	if c.checkErr != nil {
		return update.Release{}, false, c.checkErr
	}
	return update.Latest(c.releases, current, beta, skipped)
}

func (c *fakeUpdateClient) Download(_ context.Context, _ update.Release, _, _, dir string) (*update.Downloaded, error) {
	c.dls.Add(1)
	c.mu.Lock()
	err := c.dlErr
	c.mu.Unlock()
	if err != nil {
		return nil, err
	}
	p := filepath.Join(dir, "archive.zip")
	if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
		c.t.Error(err)
	}
	return &update.Downloaded{Path: p}, nil
}

func (c *fakeUpdateClient) setDownloadErr(err error) {
	c.mu.Lock()
	c.dlErr = err
	c.mu.Unlock()
}

func (c *fakeUpdateClient) setReleases(r ...update.Release) {
	c.mu.Lock()
	c.releases = r
	c.mu.Unlock()
}

// fakeOps records the platform operations of an installation.
type fakeOps struct {
	mu       sync.Mutex
	status   update.InstallStatus
	extracts int
	applies  []string
	cleanups []string
	applyErr error
}

func (o *fakeOps) ops() UpdateOps {
	return UpdateOps{
		ResolveTarget: func() (string, error) { return testTarget, nil },
		CanInstall: func(string) update.InstallStatus {
			o.mu.Lock()
			defer o.mu.Unlock()
			return o.status
		},
		Extract: func(archive, dest string, _ update.Limits) error {
			o.mu.Lock()
			o.extracts++
			o.mu.Unlock()
			return os.MkdirAll(dest, 0o700)
		},
		Apply: func(_ string, target string) error {
			o.mu.Lock()
			defer o.mu.Unlock()
			if o.applyErr != nil {
				return o.applyErr
			}
			o.applies = append(o.applies, target)
			return nil
		},
		CleanupOld: func(target string) error {
			o.mu.Lock()
			defer o.mu.Unlock()
			o.cleanups = append(o.cleanups, target)
			return nil
		},
	}
}

func (o *fakeOps) applied() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.applies...)
}

// updateEnv is a service wired to the fakes.
type updateEnv struct {
	svc    *Service
	st     *store.Store
	client *fakeUpdateClient
	ops    *fakeOps
	notif  *fakeNotifier
	clock  *atomic.Int64 // unix seconds

	mu       sync.Mutex
	statuses []UpdateStatusDTO
}

func (e *updateEnv) states() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]string, len(e.statuses))
	for i, s := range e.statuses {
		out[i] = s.State
	}
	return out
}

func (e *updateEnv) now() time.Time { return time.Unix(e.clock.Load(), 0) }

func newUpdateEnv(t *testing.T, version string, mode string, releases ...update.Release) *updateEnv {
	t.Helper()
	e := &updateEnv{
		st:     openStore(t),
		client: &fakeUpdateClient{t: t, releases: releases},
		ops:    &fakeOps{},
		notif:  &fakeNotifier{},
		clock:  &atomic.Int64{},
	}
	e.clock.Store(testNow.Unix())
	reg := collector.NewRegistry()
	svc, err := New(Config{
		Store: e.st, DeviceID: "dev", Registry: reg,
		Now: e.now, Location: testLoc,
		Update: UpdateConfig{
			Version: version, Client: e.client, Ops: e.ops.ops(),
			GOOS: "linux", GOARCH: "amd64", TempDir: t.TempDir(),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	e.svc = svc
	svc.SetUpdateNotifier(e.notif)
	svc.SetUpdateObserver(func(s UpdateStatusDTO) {
		e.mu.Lock()
		e.statuses = append(e.statuses, s)
		e.mu.Unlock()
	})
	t.Cleanup(svc.waitUpdates)
	if mode != "" {
		if _, err := svc.SetUpdateSettings(context.Background(), UpdateSettingsDTO{Mode: mode}); err != nil {
			t.Fatal(err)
		}
		e.mu.Lock()
		e.statuses = nil
		e.mu.Unlock()
	}
	return e
}

func (e *updateEnv) waitState(t *testing.T, want string) UpdateStatusDTO {
	t.Helper()
	var got UpdateStatusDTO
	waitUntil(t, "update state "+want, func() bool {
		got = e.svc.upd.status()
		return got.State == want
	})
	return got
}

func TestUpdateDefaultSettings(t *testing.T) {
	e := newUpdateEnv(t, "v1.0.0", "")
	got, err := e.svc.UpdateSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode != UpdateModeAsk || got.Beta || got.SkippedVersion != "" || got.LastCheckMs != 0 {
		t.Errorf("defaults = %+v, want ask, stable, nothing skipped, never checked", got)
	}
}

func TestSetUpdateSettingsValidates(t *testing.T) {
	ctx := context.Background()
	e := newUpdateEnv(t, "v1.0.0", "")
	if _, err := e.svc.SetUpdateSettings(ctx, UpdateSettingsDTO{Mode: "sometimes"}); err == nil {
		t.Error("an unknown mode was accepted")
	}
	if _, err := e.svc.SetUpdateSettings(ctx, UpdateSettingsDTO{Mode: UpdateModeAsk, SkippedVersion: "not-a-version"}); err == nil {
		t.Error("an invalid skipped version was accepted")
	}
	// Nothing was saved by the refused calls.
	got, _ := e.svc.UpdateSettings(ctx)
	if got.Mode != UpdateModeAsk || got.SkippedVersion != "" {
		t.Errorf("settings changed by a refused call: %+v", got)
	}

	got, err := e.svc.SetUpdateSettings(ctx, UpdateSettingsDTO{Mode: UpdateModeAuto, Beta: true, SkippedVersion: " v1.5.0 ", LastCheckMs: 5})
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode != UpdateModeAuto || !got.Beta || got.SkippedVersion != "v1.5.0" || got.LastCheckMs != 0 {
		t.Errorf("saved = %+v (last check is read only)", got)
	}
	var raw updateStored
	if found, err := e.st.GetSetting(ctx, SettingUpdate, &raw); err != nil || !found || raw.Mode != UpdateModeAuto {
		t.Errorf("stored value = %+v, %v, %v", raw, found, err)
	}
}

// TestUpdateOffStopsEveryAutomaticCheck: with the mode "off" the application
// never reaches the network on its own - not at startup, not on the timer, not
// after a settings change. (A check the user asks for is the other test.)
func TestUpdateOffStopsEveryAutomaticCheck(t *testing.T) {
	ctx := context.Background()
	e := newUpdateEnv(t, "v1.0.0", UpdateModeOff, testRelease(t, "v1.1.0"))

	// The scheduled check itself refuses.
	e.svc.runScheduledUpdateCheck(ctx)
	if n := e.client.checks.Load(); n != 0 {
		t.Fatalf("a scheduled check made %d requests with the updates off", n)
	}
	if _, on, err := e.svc.upd.nextCheckDelay(ctx, true); err != nil || on {
		t.Errorf("nextCheckDelay (startup) = on %v, err %v; want no schedule", on, err)
	}
	if _, on, err := e.svc.upd.nextCheckDelay(ctx, false); err != nil || on {
		t.Errorf("nextCheckDelay (later round) = on %v, err %v; want no schedule", on, err)
	}

	// The real loop: a timer that fires the moment it is armed would run a
	// check at once; with "off" it is never armed, so nothing runs.
	var armed atomic.Int32
	startBg(t, e.svc, BackgroundConfig{
		Scheduler: fastBg().Scheduler,
		UpdateAfter: func(time.Duration) <-chan time.Time {
			armed.Add(1)
			ch := make(chan time.Time, 1)
			ch <- time.Now()
			return ch
		},
	})
	stays(t, "update timer armed with the updates off", 150*time.Millisecond, func() bool { return armed.Load() > 0 })
	if n := e.client.checks.Load(); n != 0 {
		t.Fatalf("the background loop made %d requests with the updates off", n)
	}

	// Staying "off" after a settings change keeps it quiet, and nothing was
	// downloaded or installed either.
	if _, err := e.svc.SetUpdateSettings(ctx, UpdateSettingsDTO{Mode: UpdateModeOff, Beta: true}); err != nil {
		t.Fatal(err)
	}
	stays(t, "request after a settings change with the updates off", 150*time.Millisecond, func() bool {
		return e.client.checks.Load() > 0 || e.client.dls.Load() > 0 || armed.Load() > 0
	})
}

// TestUpdateOffAllowsUserRequestedCheck: "off" stops only the automatic
// checks; the user's explicit CheckForUpdates still runs (PRD, user decision
// 2026-11-13), without a notification.
func TestUpdateOffAllowsUserRequestedCheck(t *testing.T) {
	ctx := context.Background()
	e := newUpdateEnv(t, "v1.0.0", UpdateModeOff, testRelease(t, "v1.1.0"))

	st, err := e.svc.CheckForUpdates(ctx)
	if err != nil || st.State != UpdateStateAvailable || st.LatestVersion != "v1.1.0" {
		t.Fatalf("CheckForUpdates = %+v, %v", st, err)
	}
	if n := e.client.checks.Load(); n != 1 {
		t.Errorf("requests = %d, want 1", n)
	}
	if got := e.notif.messages(); len(got) != 0 {
		t.Errorf("a user requested check notified: %+v", got)
	}
	// It does not start anything else on its own: nothing was downloaded.
	e.svc.waitUpdates()
	if e.client.dls.Load() != 0 {
		t.Error("a user requested check in off mode downloaded something")
	}
	// ... and the scheduled path stays quiet afterwards.
	e.svc.runScheduledUpdateCheck(ctx)
	if n := e.client.checks.Load(); n != 1 {
		t.Errorf("a scheduled check ran after the manual one: %d requests", n)
	}
}

// TestUpdateTimerArmedBeforeOffDoesNotFire: a timer that was armed while the
// updates were on is dropped when they are switched off.
func TestUpdateTimerArmedBeforeOffDoesNotFire(t *testing.T) {
	ctx := context.Background()
	e := newUpdateEnv(t, "v1.0.0", UpdateModeAsk, testRelease(t, "v1.1.0"))
	armed := make(chan chan time.Time, 4)
	startBg(t, e.svc, BackgroundConfig{
		Scheduler: fastBg().Scheduler,
		UpdateAfter: func(time.Duration) <-chan time.Time {
			ch := make(chan time.Time, 1)
			armed <- ch
			return ch
		},
	})
	var old chan time.Time
	select {
	case old = <-armed:
	case <-time.After(5 * time.Second):
		t.Fatal("no timer")
	}
	if _, err := e.svc.SetUpdateSettings(ctx, UpdateSettingsDTO{Mode: UpdateModeOff}); err != nil {
		t.Fatal(err)
	}
	// Let the loop see the change, then fire the old timer.
	stays(t, "timer re-armed with the updates off", 100*time.Millisecond, func() bool { return len(armed) > 0 })
	old <- time.Now()
	stays(t, "check from a timer armed before off", 150*time.Millisecond, func() bool { return e.client.checks.Load() > 0 })
}

// blockingNotifier holds Notify until released.
type blockingNotifier struct {
	in      chan struct{}
	release chan struct{}
	calls   atomic.Int32
}

func (n *blockingNotifier) Notify(context.Context, notify.Message) error {
	n.calls.Add(1)
	n.in <- struct{}{}
	<-n.release
	return nil
}

// TestStopWaitsForUpdateDelivery: Stop waits for an update notification that
// is being delivered (the notifier is closed right after it), and none starts
// after it.
func TestStopWaitsForUpdateDelivery(t *testing.T) {
	ctx := context.Background()
	e := newUpdateEnv(t, "v1.0.0", UpdateModeAsk, testRelease(t, "v1.1.0"))
	bn := &blockingNotifier{in: make(chan struct{}, 1), release: make(chan struct{})}
	b := NewBackground(e.svc, BackgroundConfig{Notifier: bn, Scheduler: fastBg().Scheduler, StopTimeout: 10 * time.Second})
	if err := b.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Stop)

	done := make(chan struct{})
	go func() { e.svc.runScheduledUpdateCheck(ctx); close(done) }()
	<-bn.in // Notify is running

	stopped := make(chan struct{})
	go func() { b.Stop(); close(stopped) }()
	select {
	case <-stopped:
		t.Fatal("Stop returned while a notification was being delivered")
	case <-time.After(150 * time.Millisecond):
	}
	close(bn.release)
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("Stop did not return after the delivery ended")
	}
	<-done

	// Later deliveries find no notifier.
	e.client.setReleases(testRelease(t, "v1.2.0"))
	e.svc.runScheduledUpdateCheck(ctx)
	if n := bn.calls.Load(); n != 1 {
		t.Errorf("Notify calls = %d, want 1", n)
	}
}

// TestStopBoundedByStopTimeoutWithBlockedNotification: a notification that
// never returns (macOS permission dialog that is not answered) must not hold
// the shutdown beyond StopTimeout.
func TestStopBoundedByStopTimeoutWithBlockedNotification(t *testing.T) {
	ctx := context.Background()
	const stopTimeout = 300 * time.Millisecond
	e := newUpdateEnv(t, "v1.0.0", UpdateModeAsk, testRelease(t, "v1.1.0"))
	bn := &blockingNotifier{in: make(chan struct{}, 1), release: make(chan struct{})}
	b := NewBackground(e.svc, BackgroundConfig{Notifier: bn, Scheduler: fastBg().Scheduler, StopTimeout: stopTimeout})
	if err := b.Start(ctx); err != nil {
		t.Fatal(err)
	}
	released := false
	release := func() {
		if !released {
			released = true
			close(bn.release)
		}
	}
	t.Cleanup(func() { release(); b.Stop() })

	go e.svc.runScheduledUpdateCheck(ctx)
	<-bn.in // Notify is running and stays blocked

	start := time.Now()
	stopped := make(chan struct{})
	go func() { b.Stop(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(stopTimeout + 2*time.Second):
		t.Fatalf("Stop still blocked %v after the call, StopTimeout is %v", time.Since(start), stopTimeout)
	}
	if took := time.Since(start); took < stopTimeout-50*time.Millisecond {
		t.Errorf("Stop returned after %v, before the blocked delivery was given StopTimeout", took)
	}
	release()
}

// TestShutdownNeverWaitsLongerThanStopTimeoutForNotifications: a notification
// that never returns (the macOS permission dialog) must not hold the shutdown
// (Background.Stop, then Service.Close, which is what a quit and
// RestartToUpdate run through) beyond StopTimeout, on either path that sends
// one: budget and update. The notifier is not closed next to the stuck
// delivery.
func TestShutdownNeverWaitsLongerThanStopTimeoutForNotifications(t *testing.T) {
	const stopTimeout = 300 * time.Millisecond
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, e *updateEnv)
	}{
		{"budget", func(t *testing.T, e *updateEnv) {
			tokenBudget(t, e.st, store.BudgetPeriodDaily, 1)
			insert(t, e.st, rec("a", testNow.Add(-time.Hour), model.SourceClaudeCode, "anthropic", "claude-sonnet-4-5", "p", "s", 300, 300, 0))
		}},
		{"update available", func(t *testing.T, e *updateEnv) {
			go e.svc.runScheduledUpdateCheck(context.Background())
		}},
		{"update installed", func(t *testing.T, e *updateEnv) {
			if _, err := e.svc.SetUpdateSettings(context.Background(), UpdateSettingsDTO{Mode: UpdateModeAuto}); err != nil {
				t.Fatal(err)
			}
			go e.svc.runScheduledUpdateCheck(context.Background())
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			e := newUpdateEnv(t, "v1.0.0", UpdateModeAsk, testRelease(t, "v1.1.0"))
			bn := &blockingNotifier{in: make(chan struct{}, 4), release: make(chan struct{})}
			var closed atomic.Int32
			b := NewBackground(e.svc, BackgroundConfig{
				Notifier: bn, CloseNotifier: func() { closed.Add(1) },
				Scheduler: fastBg().Scheduler, StopTimeout: stopTimeout,
				// A far away timer: the update path is driven by hand.
				UpdateAfter: func(time.Duration) <-chan time.Time { return make(chan time.Time) },
			})
			tc.setup(t, e)
			if err := b.Start(ctx); err != nil {
				t.Fatal(err)
			}
			released := false
			release := func() {
				if !released {
					released = true
					close(bn.release)
				}
			}
			t.Cleanup(func() { release(); b.Stop() })

			select {
			case <-bn.in: // a delivery is running and stays stuck
			case <-time.After(5 * time.Second):
				t.Fatal("no notification was delivered")
			}
			if tc.name == "update installed" {
				e.waitState(t, UpdateStateInstalled)
				// The restart path does not depend on the notification either.
				if _, err := e.svc.PrepareRestart(); err != nil {
					t.Fatalf("PrepareRestart with a stuck notification: %v", err)
				}
			}

			start := time.Now()
			finished := make(chan struct{})
			go func() {
				b.Stop()
				_ = e.svc.Close() // what app.shutdown runs after Stop
				close(finished)
			}()
			select {
			case <-finished:
			case <-time.After(stopTimeout + 2*time.Second):
				t.Fatalf("shutdown still blocked %v after it began; StopTimeout is %v", time.Since(start), stopTimeout)
			}
			if took := time.Since(start); took > stopTimeout+time.Second {
				t.Errorf("shutdown took %v, want at most about %v", took, stopTimeout)
			}
			if closed.Load() != 0 {
				t.Error("the notifier was closed next to a stuck delivery")
			}
			release()
		})
	}
}

func TestUpdateDevBuild(t *testing.T) {
	ctx := context.Background()
	e := newUpdateEnv(t, "dev", UpdateModeAuto, testRelease(t, "v9.0.0"))

	st, err := e.svc.UpdateStatus(ctx)
	if err != nil || st.State != UpdateStateDevBuild {
		t.Fatalf("status = %+v, %v; want dev_build", st, err)
	}
	st, err = e.svc.CheckForUpdates(ctx)
	if err != nil || st.State != UpdateStateDevBuild {
		t.Fatalf("manual check = %+v, %v; want dev_build", st, err)
	}
	e.svc.runScheduledUpdateCheck(ctx)
	if n := e.client.checks.Load(); n != 0 {
		t.Errorf("a development build made %d requests", n)
	}
	if _, on, _ := e.svc.upd.nextCheckDelay(ctx, true); on {
		t.Error("a development build has a check schedule")
	}
	if err := e.svc.InstallUpdate(ctx); err == nil {
		t.Error("InstallUpdate worked without an available release")
	}
}

func TestUpdateAskModeNotifiesOncePerRelease(t *testing.T) {
	ctx := context.Background()
	e := newUpdateEnv(t, "v1.0.0", UpdateModeAsk, testRelease(t, "v1.1.0"), testRelease(t, "v0.9.0"))

	e.svc.runScheduledUpdateCheck(ctx)
	st := e.svc.upd.status()
	if st.State != UpdateStateAvailable || st.LatestVersion != "v1.1.0" || st.CurrentVersion != "v1.0.0" {
		t.Fatalf("status = %+v", st)
	}
	if st.ReleaseURL != ReleasePagePrefix+"tag/v1.1.0" || st.NotInstallable != "" {
		t.Errorf("release url / installable = %q / %q", st.ReleaseURL, st.NotInstallable)
	}
	if st.LastCheckMs != testNow.Truncate(time.Second).UnixMilli() {
		t.Errorf("LastCheckMs = %d", st.LastCheckMs)
	}
	e.svc.runScheduledUpdateCheck(ctx)
	e.svc.runScheduledUpdateCheck(ctx)

	if n := e.client.dls.Load(); n != 0 {
		t.Errorf("ask mode downloaded %d times", n)
	}
	if got := e.notif.messages(); len(got) != 1 || !strings.Contains(got[0].Body, "v1.1.0") {
		t.Fatalf("notifications = %+v, want exactly one for v1.1.0", got)
	}
	if want := []string{"checking", "available", "checking", "available", "checking", "available"}; strings.Join(e.states(), ",") != strings.Join(want, ",") {
		t.Errorf("states = %v, want %v", e.states(), want)
	}

	// A newer release is a new notification.
	e.client.setReleases(testRelease(t, "v1.2.0"), testRelease(t, "v1.1.0"))
	e.svc.runScheduledUpdateCheck(ctx)
	if got := e.notif.messages(); len(got) != 2 || !strings.Contains(got[1].Body, "v1.2.0") {
		t.Errorf("notifications = %+v, want a second one for v1.2.0", got)
	}
}

func TestUpdateFailedNotificationIsRetried(t *testing.T) {
	ctx := context.Background()
	e := newUpdateEnv(t, "v1.0.0", UpdateModeAsk, testRelease(t, "v1.1.0"))
	e.notif.setFail(errors.New("no notification service"))
	e.svc.runScheduledUpdateCheck(ctx)
	e.notif.setFail(nil)
	e.svc.runScheduledUpdateCheck(ctx)
	if got := e.notif.messages(); len(got) != 1 {
		t.Errorf("notifications = %d, want 1 (the first delivery failed, so it was retried)", len(got))
	}
}

func TestUpdateAutoModeInstalls(t *testing.T) {
	ctx := context.Background()
	e := newUpdateEnv(t, "v1.0.0", UpdateModeAuto, testRelease(t, "v1.1.0"))

	e.svc.runScheduledUpdateCheck(ctx)
	st := e.waitState(t, UpdateStateInstalled)
	e.svc.waitUpdates()

	if st.LatestVersion != "v1.1.0" || st.Error != "" {
		t.Errorf("status = %+v", st)
	}
	if got := e.ops.applied(); len(got) != 1 || got[0] != testTarget {
		t.Errorf("applied to %v, want exactly [%s]", got, testTarget)
	}
	if e.client.dls.Load() != 1 || e.ops.extracts != 1 {
		t.Errorf("downloads %d, extractions %d; want 1 and 1", e.client.dls.Load(), e.ops.extracts)
	}
	got := e.notif.messages()
	if len(got) != 1 || !strings.Contains(got[0].Body, "v1.1.0") || !strings.Contains(got[0].Body, "yeniden başlat") {
		t.Errorf("notifications = %+v, want one 'ready after restart' message", got)
	}
	// The install runs on its own goroutine, so "downloading" may be
	// overtaken by "installed"; the order of the ends is fixed.
	if states := e.states(); len(states) < 2 || states[0] != "checking" || states[len(states)-1] != "installed" {
		t.Errorf("states = %v, want checking ... installed", states)
	}
	if target, err := e.svc.PrepareRestart(); err != nil || target != testTarget {
		t.Errorf("PrepareRestart = %q, %v", target, err)
	}

	// An installed update waits for the restart: no more requests, no repeat.
	checks := e.client.checks.Load()
	e.svc.runScheduledUpdateCheck(ctx)
	if _, err := e.svc.CheckForUpdates(ctx); err != nil || e.client.checks.Load() != checks {
		t.Errorf("a check ran while the update waits for its restart")
	}
	if e.svc.upd.status().State != UpdateStateInstalled {
		t.Errorf("state left installed: %+v", e.svc.upd.status())
	}
}

func TestUpdateAutoFallsBackToAskWhenNotInstallable(t *testing.T) {
	for _, tc := range []struct {
		status update.InstallStatus
		reason string
	}{
		{update.InstallManaged, UpdateManaged},
		{update.InstallNotWritable, UpdateNotWritable},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			ctx := context.Background()
			e := newUpdateEnv(t, "v1.0.0", UpdateModeAuto, testRelease(t, "v1.1.0"))
			e.ops.status = tc.status

			e.svc.runScheduledUpdateCheck(ctx)
			st := e.svc.upd.status()
			if st.State != UpdateStateAvailable || st.NotInstallable != tc.reason {
				t.Fatalf("status = %+v, want available / %s", st, tc.reason)
			}
			e.svc.waitUpdates()
			if e.client.dls.Load() != 0 || len(e.ops.applied()) != 0 {
				t.Error("auto mode installed something that cannot be installed")
			}
			if got := e.notif.messages(); len(got) != 1 || !strings.Contains(got[0].Title, "Güncelleme var") {
				t.Errorf("notifications = %+v, want the ask-mode one", got)
			}
			if err := e.svc.InstallUpdate(ctx); err == nil {
				t.Error("InstallUpdate went ahead on a target that cannot be installed")
			}
			if e.svc.upd.status().State != UpdateStateAvailable {
				t.Error("a refused install changed the state")
			}
			// The release page stays reachable.
			if _, err := e.svc.ReleasePageURL(); err != nil {
				t.Errorf("ReleasePageURL: %v", err)
			}
		})
	}
}

func TestUpdateSwitchToAutoInstallsAvailable(t *testing.T) {
	ctx := context.Background()
	e := newUpdateEnv(t, "v1.0.0", UpdateModeAsk, testRelease(t, "v1.1.0"))
	e.svc.runScheduledUpdateCheck(ctx)
	if e.svc.upd.status().State != UpdateStateAvailable {
		t.Fatal("not available")
	}
	if _, err := e.svc.SetUpdateSettings(ctx, UpdateSettingsDTO{Mode: UpdateModeAuto}); err != nil {
		t.Fatal(err)
	}
	e.waitState(t, UpdateStateInstalled)
	if got := e.ops.applied(); len(got) != 1 {
		t.Errorf("applied %v", got)
	}
}

func TestInstallUpdateManualAndRetry(t *testing.T) {
	ctx := context.Background()
	e := newUpdateEnv(t, "v1.0.0", UpdateModeAsk, testRelease(t, "v1.1.0"))
	if err := e.svc.InstallUpdate(ctx); err == nil {
		t.Fatal("InstallUpdate without an available release")
	}
	e.svc.runScheduledUpdateCheck(ctx)

	e.client.setDownloadErr(update.ErrChecksum)
	if err := e.svc.InstallUpdate(ctx); err != nil {
		t.Fatal(err)
	}
	st := e.waitState(t, UpdateStateError)
	if !strings.Contains(st.Error, "SHA-256") || st.LatestVersion != "v1.1.0" {
		t.Errorf("status after a checksum failure = %+v", st)
	}
	if len(e.ops.applied()) != 0 {
		t.Error("applied despite the failed download")
	}

	// The release is kept, so it can be tried again.
	e.client.setDownloadErr(nil)
	if err := e.svc.InstallUpdate(ctx); err != nil {
		t.Fatal(err)
	}
	e.waitState(t, UpdateStateInstalled)
	// A manual install does not send the "ready" notification (the user is
	// looking at the window); only the one for the available release exists.
	if got := e.notif.messages(); len(got) != 1 {
		t.Errorf("notifications = %+v", got)
	}
	if err := e.svc.InstallUpdate(ctx); err == nil {
		t.Error("InstallUpdate worked on an installed update")
	}
}

func TestInstallUpdateApplyFailureKeepsTargetReason(t *testing.T) {
	ctx := context.Background()
	e := newUpdateEnv(t, "v1.0.0", UpdateModeAsk, testRelease(t, "v1.1.0"))
	e.svc.runScheduledUpdateCheck(ctx)
	e.ops.mu.Lock()
	e.ops.applyErr = update.ErrNotWritable
	e.ops.mu.Unlock()
	if err := e.svc.InstallUpdate(ctx); err != nil {
		t.Fatal(err)
	}
	st := e.waitState(t, UpdateStateError)
	if st.NotInstallable != UpdateNotWritable || st.Error == "" {
		t.Errorf("status = %+v", st)
	}
	if _, err := e.svc.PrepareRestart(); err == nil {
		t.Error("PrepareRestart worked without an installed update")
	}
}

func TestSkipUpdate(t *testing.T) {
	ctx := context.Background()
	e := newUpdateEnv(t, "v1.0.0", UpdateModeAsk, testRelease(t, "v1.1.0"))
	e.svc.runScheduledUpdateCheck(ctx)
	if len(e.notif.messages()) != 1 {
		t.Fatal("no notification for the first check")
	}

	if err := e.svc.SkipUpdate(ctx, "garbage"); err == nil {
		t.Error("an invalid version was skipped")
	}
	if err := e.svc.SkipUpdate(ctx, "v1.1.0"); err != nil {
		t.Fatal(err)
	}
	if st := e.svc.upd.status(); st.State != UpdateStateIdle || st.LatestVersion != "" {
		t.Errorf("status after skip = %+v", st)
	}
	if got, _ := e.svc.UpdateSettings(ctx); got.SkippedVersion != "v1.1.0" {
		t.Errorf("SkippedVersion = %q", got.SkippedVersion)
	}

	// The same release is not offered again by the scheduled check...
	e.svc.runScheduledUpdateCheck(ctx)
	if st := e.svc.upd.status(); st.State != UpdateStateUpToDate {
		t.Errorf("scheduled check after skip = %+v, want up_to_date", st)
	}
	if len(e.notif.messages()) != 1 {
		t.Errorf("notifications = %+v", e.notif.messages())
	}
	if last := e.client.skipArgs[len(e.client.skipArgs)-1]; last != "v1.1.0" {
		t.Errorf("scheduled check asked with skipped %q", last)
	}

	// ... but a newer one is, and so is the skipped one on a manual check.
	e.client.setReleases(testRelease(t, "v1.2.0"), testRelease(t, "v1.1.0"))
	e.svc.runScheduledUpdateCheck(ctx)
	if st := e.svc.upd.status(); st.LatestVersion != "v1.2.0" {
		t.Errorf("a newer release was hidden by the skip: %+v", st)
	}
	e.client.setReleases(testRelease(t, "v1.1.0"))
	st, _ := e.svc.CheckForUpdates(ctx)
	if st.State != UpdateStateAvailable || st.LatestVersion != "v1.1.0" {
		t.Errorf("manual check = %+v, want the skipped release listed", st)
	}
	if len(e.notif.messages()) != 2 {
		t.Errorf("a manual check sent a notification: %+v", e.notif.messages())
	}
}

func TestUpdateCheckErrorAndRetry(t *testing.T) {
	ctx := context.Background()
	e := newUpdateEnv(t, "v1.0.0", UpdateModeAsk, testRelease(t, "v1.1.0"))
	e.client.checkErr = &update.StatusError{StatusCode: 403}
	e.svc.runScheduledUpdateCheck(ctx)
	st := e.svc.upd.status()
	if st.State != UpdateStateError || !strings.Contains(st.Error, "istek sınırı") {
		t.Fatalf("status = %+v", st)
	}
	if st.LastCheckMs != 0 {
		t.Error("a failed check counted as the last check")
	}
	if d, on, err := e.svc.upd.nextCheckDelay(ctx, false); err != nil || !on || d != UpdateRetryDelay {
		t.Errorf("delay after a failed check = %v, %v, %v; want %v", d, on, err, UpdateRetryDelay)
	}

	e.client.checkErr = nil
	e.svc.runScheduledUpdateCheck(ctx)
	if st := e.svc.upd.status(); st.State != UpdateStateAvailable || st.Error != "" {
		t.Errorf("status after recovery = %+v", st)
	}
	if d, _, _ := e.svc.upd.nextCheckDelay(ctx, false); d != UpdateCheckInterval {
		t.Errorf("delay after a good check = %v, want %v", d, UpdateCheckInterval)
	}
}

func TestUpdateNextCheckDelay(t *testing.T) {
	ctx := context.Background()
	e := newUpdateEnv(t, "v1.0.0", UpdateModeAsk)
	setLast := func(ago time.Duration) {
		t.Helper()
		last := ""
		if ago != 0 {
			last = e.now().Add(-ago).UTC().Format(time.RFC3339)
		}
		if _, err := e.svc.upd.modify(ctx, func(s *updateStored) { s.LastCheck = last }); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name    string
		ago     time.Duration
		startup bool
		want    time.Duration
	}{
		{"never checked, startup", 0, true, UpdateStartupDelay},
		{"checked 25h ago, startup", 25 * time.Hour, true, UpdateStartupDelay},
		{"checked exactly 24h ago, startup", 24 * time.Hour, true, UpdateStartupDelay},
		{"checked 1h ago, startup: skipped", time.Hour, true, 23 * time.Hour},
		{"checked a minute ago, startup: skipped", time.Minute, true, 24*time.Hour - time.Minute},
		{"checked 1h ago, later round", time.Hour, false, 23 * time.Hour},
		{"never checked, later round", 0, false, UpdateCheckInterval},
	} {
		setLast(tc.ago)
		got, on, err := e.svc.upd.nextCheckDelay(ctx, tc.startup)
		if err != nil || !on || got != tc.want {
			t.Errorf("%s: delay = %v, on %v, err %v; want %v", tc.name, got, on, err, tc.want)
		}
	}
}

// TestUpdateTimerThroughBackground drives the real loop with a fake timer:
// nothing runs before the timer fires, a fresh last check skips the startup
// check, and a settings change re-arms the timer.
func TestUpdateTimerThroughBackground(t *testing.T) {
	ctx := context.Background()
	e := newUpdateEnv(t, "v1.0.0", UpdateModeAsk, testRelease(t, "v1.1.0"))

	type timer struct {
		d  time.Duration
		ch chan time.Time
	}
	timers := make(chan timer, 10)
	after := func(d time.Duration) <-chan time.Time {
		ch := make(chan time.Time, 1)
		timers <- timer{d, ch}
		return ch
	}
	next := func() timer {
		t.Helper()
		select {
		case tm := <-timers:
			return tm
		case <-time.After(5 * time.Second):
			t.Fatal("the update timer was not armed")
			return timer{}
		}
	}

	var got []UpdateStatusDTO
	var gmu sync.Mutex
	startBg(t, e.svc, BackgroundConfig{
		Notifier:    e.notif,
		Scheduler:   fastBg().Scheduler,
		UpdateAfter: after,
		OnUpdateStatus: func(s UpdateStatusDTO) {
			gmu.Lock()
			got = append(got, s)
			gmu.Unlock()
		},
	})

	// Never checked: 30 seconds after startup.
	first := next()
	if first.d != UpdateStartupDelay {
		t.Fatalf("first timer = %v, want %v", first.d, UpdateStartupDelay)
	}
	if e.client.checks.Load() != 0 {
		t.Fatal("checked before the timer fired")
	}
	first.ch <- e.now()
	second := next()
	if second.d != UpdateCheckInterval {
		t.Errorf("timer after a check = %v, want %v", second.d, UpdateCheckInterval)
	}
	if e.client.checks.Load() != 1 || e.svc.upd.status().State != UpdateStateAvailable {
		t.Errorf("checks = %d, state %s", e.client.checks.Load(), e.svc.upd.status().State)
	}
	waitUntil(t, "update:status callback", func() bool { gmu.Lock(); defer gmu.Unlock(); return len(got) >= 2 })
	if len(e.notif.messages()) != 1 {
		t.Errorf("notifications = %+v", e.notif.messages())
	}

	// A change of the settings re-evaluates: the last check is fresh, so the
	// next one stays 24 hours away instead of 30 seconds.
	if _, err := e.svc.SetUpdateSettings(ctx, UpdateSettingsDTO{Mode: UpdateModeAsk, SkippedVersion: ""}); err != nil {
		t.Fatal(err)
	}
	rearmed := next()
	if rearmed.d != UpdateCheckInterval {
		t.Errorf("re-armed timer = %v, want %v (the last check is fresh)", rearmed.d, UpdateCheckInterval)
	}
	if e.client.checks.Load() != 1 {
		t.Error("a settings change triggered a check")
	}

	// Another channel invalidates the last check: soon.
	if _, err := e.svc.SetUpdateSettings(ctx, UpdateSettingsDTO{Mode: UpdateModeAsk, Beta: true}); err != nil {
		t.Fatal(err)
	}
	if soon := next(); soon.d != UpdateStartupDelay {
		t.Errorf("timer after a channel change = %v, want %v", soon.d, UpdateStartupDelay)
	}
	if st := e.svc.upd.status(); st.State != UpdateStateIdle {
		t.Errorf("state after a channel change = %s, want idle (the old channel's result is stale)", st.State)
	}

	// Off: no timer at all.
	if _, err := e.svc.SetUpdateSettings(ctx, UpdateSettingsDTO{Mode: UpdateModeOff, Beta: true}); err != nil {
		t.Fatal(err)
	}
	stays(t, "a timer armed with the updates off", 150*time.Millisecond, func() bool { return len(timers) > 0 })
}

func TestUpdateStartupCheckSkippedWhenFresh(t *testing.T) {
	ctx := context.Background()
	e := newUpdateEnv(t, "v1.0.0", UpdateModeAsk, testRelease(t, "v1.1.0"))
	if _, err := e.svc.upd.modify(ctx, func(s *updateStored) {
		s.LastCheck = e.now().Add(-2 * time.Hour).UTC().Format(time.RFC3339)
	}); err != nil {
		t.Fatal(err)
	}
	durations := make(chan time.Duration, 4)
	startBg(t, e.svc, BackgroundConfig{
		Scheduler: fastBg().Scheduler,
		UpdateAfter: func(d time.Duration) <-chan time.Time {
			durations <- d
			return make(chan time.Time) // never fires
		},
	})
	select {
	case d := <-durations:
		if d != 22*time.Hour {
			t.Errorf("first timer = %v, want 22h (the check of 2h ago is still fresh)", d)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no timer")
	}
	if e.client.checks.Load() != 0 {
		t.Error("the startup check ran although the last one is fresh")
	}
}

func TestReleasePageURL(t *testing.T) {
	good := []string{
		ReleasePagePrefix + "tag/v1.2.3",
		ReleasePagePrefix,
		ReleasePagePrefix + "tag/v1.2.3-rc.1",
	}
	bad := []string{
		"",
		"http://github.com/muhammetsafak/TokenMetrics/releases/tag/v1",
		"https://evil.example/muhammetsafak/TokenMetrics/releases/tag/v1",
		"https://github.com.evil.example/muhammetsafak/TokenMetrics/releases/tag/v1",
		"https://github.com@evil.example/muhammetsafak/TokenMetrics/releases/tag/v1",
		"https://user:pw@github.com/muhammetsafak/TokenMetrics/releases/tag/v1",
		"https://github.com:444/muhammetsafak/TokenMetrics/releases/tag/v1",
		"https://github.com/muhammetsafak/TokenMetrics/releases/../../evil/repo",
		"https://github.com/muhammetsafak/TokenMetrics/releases/%2e%2e/%2e%2e/evil",
		"https://github.com/muhammetsafak/TokenMetrics/releases/tag/v1\\..\\x",
		"https://github.com/muhammetsafak/TokenMetrics/issues/1",
		"https://github.com/muhammetsafak/TokenMetricsX/releases/tag/v1",
		"https://github.com/other/TokenMetrics/releases/tag/v1",
		"javascript:alert(1)",
		"file:///etc/passwd",
		ReleasePagePrefix + "tag/v1 x",
	}
	for _, u := range good {
		if !validReleaseURL(u) {
			t.Errorf("validReleaseURL(%q) = false", u)
		}
	}
	for _, u := range bad {
		if validReleaseURL(u) {
			t.Errorf("validReleaseURL(%q) = true", u)
		}
	}

	ctx := context.Background()
	e := newUpdateEnv(t, "v1.0.0", UpdateModeAsk)
	if _, err := e.svc.ReleasePageURL(); err == nil {
		t.Error("ReleasePageURL answered with no release")
	}
	evil := testRelease(t, "v1.1.0")
	evil.URL = "https://evil.example/phish"
	e.client.setReleases(evil)
	e.svc.runScheduledUpdateCheck(ctx)
	if e.svc.upd.status().State != UpdateStateAvailable {
		t.Fatal("not available")
	}
	if u, err := e.svc.ReleasePageURL(); err == nil {
		t.Errorf("ReleasePageURL returned %q for a foreign address", u)
	}
	e.client.setReleases(testRelease(t, "v1.1.0"))
	if _, err := e.svc.CheckForUpdates(ctx); err != nil {
		t.Fatal(err)
	}
	if u, err := e.svc.ReleasePageURL(); err != nil || u != ReleasePagePrefix+"tag/v1.1.0" {
		t.Errorf("ReleasePageURL = %q, %v", u, err)
	}
}

func TestCleanupUpdateLeftovers(t *testing.T) {
	e := newUpdateEnv(t, "v1.0.0", "")
	if err := e.svc.CleanupUpdateLeftovers(); err != nil {
		t.Fatal(err)
	}
	if len(e.ops.cleanups) != 1 || e.ops.cleanups[0] != testTarget {
		t.Errorf("cleanups = %v", e.ops.cleanups)
	}
}

func TestUpdateErrorText(t *testing.T) {
	offline := &url.Error{
		Op: "Get", URL: "https://api.github.com/repos/muhammetsafak/TokenMetrics/releases?per_page=20",
		Err: &net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{Err: "no such host", Name: "api.github.com"}},
	}
	// A refused redirect or host comes wrapped in a *url.Error, which is a
	// net.Error too; it must keep its own text and not read as "offline".
	for _, tc := range []struct {
		err  error
		want string
	}{
		{&url.Error{Op: "Get", URL: "https://api.github.com/x", Err: update.ErrHostNotAllowed}, "İzin verilmeyen"},
		{&url.Error{Op: "Get", URL: "https://api.github.com/x", Err: update.ErrTooManyRedirects}, "İzin verilmeyen"},
		{&url.Error{Op: "Get", URL: "http://api.github.com/x", Err: update.ErrInsecureURL}, "İzin verilmeyen"},
		{fmt.Errorf("download: %w", &url.Error{Op: "Get", URL: "https://x", Err: update.ErrHostNotAllowed}), "İzin verilmeyen"},
	} {
		if got := updateErrorText(tc.err); !strings.Contains(got, tc.want) || strings.Contains(got, "internet") {
			t.Errorf("updateErrorText(%v) = %q, want the redirect text", tc.err, got)
		}
	}
	for _, err := range []error{
		update.ErrChecksum, update.ErrChecksumMissing, update.ErrNoAsset, update.ErrNoChecksums, update.ErrSizeMismatch,
		update.ErrTooLarge, update.ErrHostNotAllowed, update.ErrUnsafePath, update.ErrNoPayload, update.ErrSignature,
		update.ErrManagedInstall, update.ErrNotWritable, update.ErrNotInstallable, context.Canceled, context.DeadlineExceeded,
		&update.StatusError{StatusCode: 500}, offline, fmt.Errorf("wrapped: %w", offline),
		errors.New("open /Users/someone/secret: permission denied"),
	} {
		got := updateErrorText(err)
		if got == "" || strings.Contains(got, "update:") || strings.Contains(got, "https://") ||
			strings.Contains(got, "/Users/") || strings.Contains(got, "dial tcp") {
			t.Errorf("updateErrorText(%v) = %q", err, got)
		}
	}
	if got := updateErrorText(offline); !strings.Contains(got, "internet bağlantınızı") {
		t.Errorf("offline error text = %q, want the connection hint", got)
	}
	// A context deadline is a timeout of our own, not "offline".
	if got := updateErrorText(context.DeadlineExceeded); !strings.Contains(got, "zamanında") {
		t.Errorf("deadline text = %q", got)
	}
}

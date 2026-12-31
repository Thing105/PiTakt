package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDebianVersionOrdering(t *testing.T) {
	for _, trial := range []struct {
		left, right string
		want        int
	}{
		{"1:1.0", "2.0", 1},
		{"1.0~rc1", "1.0", -1},
		{"1.0-2", "1.0-10", -1},
		{"1.01-0", "1.1", 0},
		{"1.0-2+deb13u1", "1.0-2", 1},
		{"1.0a", "1.0+", -1},
		{"1.0-beta-2", "1.0-beta-1", 1},
	} {
		if got := compareDebianVersions(trial.left, trial.right); got != trial.want {
			t.Errorf("%s versus %s: got %d, want %d", trial.left, trial.right, got, trial.want)
		}
	}
}

func TestAPTUpdatesCountInstalledArchitectureOnceAndSkipHeldPackages(t *testing.T) {
	path := t.TempDir()
	status := filepath.Join(path, "status")
	if err := os.WriteFile(status, []byte(`Package: example
Status: install ok installed
Architecture: arm64
Version: 1.0

Package: held
Status: hold ok installed
Architecture: arm64
Version: 1.0
`), 0600); err != nil {
		t.Fatal(err)
	}
	index := []byte(`Package: example
Architecture: armhf
Version: 3.0

Package: example
Architecture: all
Version: 2.0

Package: held
Architecture: arm64
Version: 2.0
`)
	for _, name := range []string{"main_Packages", "updates_Packages"} {
		if err := os.WriteFile(filepath.Join(path, name), index, 0600); err != nil {
			t.Fatal(err)
		}
	}
	count, err := countAPTUpdates(context.Background(), status, path)
	if err != nil || count != 1 {
		t.Fatalf("got %d updates, error %v", count, err)
	}
}

func TestPackageUpdateScanFollowsLiveDemand(t *testing.T) {
	app := &application{updateRequests: make(chan struct{}, 1)}
	ctx, cancel := context.WithCancel(context.Background())
	calls := make(chan struct{}, 1)
	release := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		app.checkUpdates(ctx, func(ctx context.Context, _, _ string) (int, error) {
			select {
			case calls <- struct{}{}:
			case <-ctx.Done():
				return 0, ctx.Err()
			}
			select {
			case <-release:
				return 3, nil
			case <-ctx.Done():
				return 0, ctx.Err()
			}
		})
	}()
	defer func() {
		cancel()
		<-done
	}()

	select {
	case <-calls:
		t.Fatal("package scan started without a live request")
	case <-time.After(25 * time.Millisecond):
	}
	if app.requestUpdates() != nil {
		t.Fatal("expected an empty cache on the first request")
	}
	waitForScan := func() {
		t.Helper()
		select {
		case <-calls:
		case <-time.After(time.Second):
			t.Fatal("live request did not trigger a scan")
		}
	}
	waitForScan()
	for range 10 {
		app.requestUpdates()
	}
	close(release)
	deadline := time.Now().Add(time.Second)
	for app.updates.Load() == nil && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := app.requestUpdates(); got == nil || got.Count != 3 || got.State != "ready" {
		t.Fatalf("unexpected cached result: %+v", got)
	}
	select {
	case <-calls:
		t.Fatal("live requests duplicated a scan before its cache expired")
	case <-time.After(25 * time.Millisecond):
	}

	stale := &packageUpdates{Checked: time.Now().Add(-time.Hour).Unix()}
	app.updates.Store(stale)
	if app.requestUpdates() != stale {
		t.Fatal("expected the previous result while a scan was pending")
	}
	waitForScan()
}

func TestPackageUpdateRefreshBoundary(t *testing.T) {
	now := time.Unix(4000, 0)
	if (&packageUpdates{Checked: 401}).needsRefresh(now) || !(&packageUpdates{Checked: 400}).needsRefresh(now) {
		t.Fatal("package update cache should expire after one hour")
	}
}

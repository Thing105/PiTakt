package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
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

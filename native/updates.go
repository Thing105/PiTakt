package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type packageUpdates struct {
	Count   int    `json:"count"`
	Checked int64  `json:"checked"`
	State   string `json:"state"`
}

func (u *packageUpdates) needsRefresh(now time.Time) bool {
	return u == nil || now.Unix()-u.Checked >= int64(time.Hour/time.Second)
}

func (app *application) requestUpdates() *packageUpdates {
	current := app.updates.Load()
	if current.needsRefresh(time.Now()) {
		select {
		case app.updateRequests <- struct{}{}:
		default:
		}
	}
	return current
}

func (app *application) checkUpdates(ctx context.Context, count func(context.Context, string, string) (int, error)) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-app.updateRequests:
		}
		if ctx.Err() != nil || !app.updates.Load().needsRefresh(time.Now()) {
			continue
		}
		check, cancel := context.WithTimeout(ctx, 25*time.Second)
		available, err := count(check, "/var/lib/dpkg/status", "/var/lib/apt/lists")
		cancel()
		result := packageUpdates{Count: available, Checked: time.Now().Unix(), State: "ready"}
		if errors.Is(err, os.ErrNotExist) {
			result.State = "unsupported"
		} else if err != nil {
			result.State = "unavailable"
		}
		app.updates.Store(&result)
	}
}

type packageRecord struct {
	name, architecture, version, status string
	newer                               bool
}

func scanPackages(ctx context.Context, input io.Reader, interested func([]byte) bool, visit func(packageRecord)) error {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 16*1024), 256*1024)
	var record packageRecord
	for scanner.Scan() {
		line := scanner.Bytes()
		switch {
		case len(line) == 0:
			if record.name != "" && record.version != "" && record.architecture != "" {
				visit(record)
			}
			record = packageRecord{}
			if err := ctx.Err(); err != nil {
				return err
			}
		case bytes.HasPrefix(line, []byte("Package: ")):
			name := line[len("Package: "):]
			if interested == nil || interested(name) {
				record.name = string(name)
			}
		case record.name != "":
			switch {
			case bytes.HasPrefix(line, []byte("Architecture: ")):
				record.architecture = string(line[len("Architecture: "):])
			case bytes.HasPrefix(line, []byte("Version: ")):
				record.version = string(line[len("Version: "):])
			case bytes.HasPrefix(line, []byte("Status: ")):
				record.status = string(line[len("Status: "):])
			}
		}
	}
	if record.name != "" && record.version != "" && record.architecture != "" {
		visit(record)
	}
	return scanner.Err()
}

func readPackageIndex(ctx context.Context, path string, scan func(io.Reader) error) error {
	if strings.HasSuffix(path, "_Packages") {
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		defer file.Close()
		return scan(file)
	}
	cmd := exec.CommandContext(ctx, "/usr/lib/apt/apt-helper", "cat-file", path)
	output, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	err = scan(output)
	if err != nil {
		output.Close()
	}
	return errors.Join(err, cmd.Wait())
}

func countAPTUpdates(ctx context.Context, statusPath, listsPath string) (int, error) {
	status, err := os.Open(statusPath)
	if err != nil {
		return 0, err
	}
	defer status.Close()
	installed := make(map[string][]packageRecord)
	if err := scanPackages(ctx, status, nil, func(record packageRecord) {
		if record.status == "install ok installed" {
			installed[record.name] = append(installed[record.name], record)
		}
	}); err != nil {
		return 0, err
	}
	indexes, err := os.ReadDir(listsPath)
	if err != nil {
		return 0, err
	}
	count, scanned := 0, false
	for _, file := range indexes {
		name := file.Name()
		uncompressed := strings.TrimSuffix(name, filepath.Ext(name))
		if !file.Type().IsRegular() || !(strings.HasSuffix(name, "_Packages") || strings.HasSuffix(uncompressed, "_Packages")) {
			continue
		}
		err := readPackageIndex(ctx, filepath.Join(listsPath, name), func(input io.Reader) error {
			return scanPackages(ctx, input, func(name []byte) bool { return installed[string(name)] != nil }, func(candidate packageRecord) {
				packages := installed[candidate.name]
				for i, current := range packages {
					if !current.newer && (candidate.architecture == current.architecture || candidate.architecture == "all") &&
						compareDebianVersions(candidate.version, current.version) > 0 {
						packages[i].newer = true
						count++
					}
				}
			})
		})
		if err != nil {
			return 0, err
		}
		scanned = true
	}
	if !scanned {
		return 0, errors.New("no local APT package indexes")
	}
	return count, nil
}

// Debian compares the epoch numerically, then alternating non-digit and digit
// runs in the upstream version and revision. Tilde sorts before any character.
func compareDebianVersions(a, b string) int {
	parts := func(value string) (epoch, version, revision string) {
		epoch, version, ok := strings.Cut(value, ":")
		if !ok {
			epoch, version = "", value
		}
		if last := strings.LastIndexByte(version, '-'); last >= 0 {
			version, revision = version[:last], version[last+1:]
		}
		return epoch, version, revision
	}
	ae, av, ar := parts(a)
	be, bv, br := parts(b)
	if order := compareDigits(ae, be); order != 0 {
		return order
	}
	if order := compareVersionPart(av, bv); order != 0 {
		return order
	}
	return compareVersionPart(ar, br)
}

func compareDigits(a, b string) int {
	a, b = strings.TrimLeft(a, "0"), strings.TrimLeft(b, "0")
	if order := cmp.Compare(len(a), len(b)); order != 0 {
		return order
	}
	return strings.Compare(a, b)
}

func compareVersionPart(a, b string) int {
	digit := func(c byte) bool { return c >= '0' && c <= '9' }
	order := func(s string) int {
		if s == "" || digit(s[0]) {
			return 0
		}
		c := s[0]
		if c == '~' {
			return -1
		}
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' {
			return int(c)
		}
		return int(c) + 256
	}
	digits := func(s string) int {
		i := 0
		for i < len(s) && digit(s[i]) {
			i++
		}
		return i
	}
	for len(a) > 0 || len(b) > 0 {
		for left, right := order(a), order(b); left != 0 || right != 0; left, right = order(a), order(b) {
			if left != right {
				return cmp.Compare(left, right)
			}
			a, b = a[1:], b[1:]
		}
		i, j := digits(a), digits(b)
		if result := compareDigits(a[:i], b[:j]); result != 0 {
			return result
		}
		a, b = a[i:], b[j:]
	}
	return 0
}

package main

import (
	"crypto/pbkdf2"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

type settings struct {
	Host           string
	LANHost        string `toml:"lan_host"`
	LANName        string `toml:"lan_name"`
	LANTLSCert     string `toml:"lan_tls_cert"`
	LANTLSKey      string `toml:"lan_tls_key"`
	LANTLSPort     int    `toml:"lan_tls_port"`
	LANCACert      string `toml:"lan_ca_cert"`
	Port           int
	Secure         bool `toml:"secure_cookie"`
	Mount          string
	Interval       int
	SessionMinutes int `toml:"session_minutes"`
	Top            int
	Services       []string
	ShowGPU        bool   `toml:"show_gpu"`
	ShowGRAM       bool   `toml:"show_gram"`
	ExtremaRange   string `toml:"extrema_range"`
	Modules        struct{ Processes, Threads, Services, Network, Firmware bool }
	History        struct {
		Enabled, Cores bool
		Interval, Days int
		Fields         []string
	}
	Ntfy  ntfySettings
	Rules map[string]rule
}

type ntfySettings struct {
	Enabled, Automatic, Recovery bool
	Server, Topic                string
	Priority, Retries            int
}

type rule struct {
	Enabled                                   bool
	Threshold, Duration, Cooldown, Hysteresis int
}

type credentials struct {
	Username       string `toml:"username"`
	Hash           string `toml:"hash"`
	Token          string `toml:"token"`
	InstallationID string `toml:"installation_id,omitempty"`
}

const systemFieldCount = 7

var fields = []string{"cpu", "temperature", "ram", "swap", "disk", "download", "upload", "gpu", "gram"}
var topicPattern = regexp.MustCompile("^[A-Za-z0-9_-]{1,64}$")
var tokenPattern = regexp.MustCompile("^[A-Za-z0-9._~-]{0,256}$")
var unitPattern = regexp.MustCompile("^[A-Za-z0-9_][A-Za-z0-9_@.:-]{0,180}[.]service$")
var usernamePattern = regexp.MustCompile("^[A-Za-z0-9_.-]{1,64}$")
var installationIDPattern = regexp.MustCompile("^[0-9a-f]{32}$")

func validUsername(value string) bool    { return usernamePattern.MatchString(value) }
func validNewPassword(value string) bool { return len(value) >= 12 && len(value) <= 256 }

func decode(path string, target any) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.Size() > 64*1024 || !info.Mode().IsRegular() {
		return errors.New("invalid local configuration file")
	}
	_, err = toml.NewDecoder(io.LimitReader(file, 64*1024)).Decode(target)
	return err
}

func loadSettings(dir string) (settings, credentials, error) {
	var c settings
	var auth credentials
	c.Host, c.Port, c.Mount, c.Interval, c.SessionMinutes, c.Top = "127.0.0.1", 8765, "/", 5, 60, 5
	c.Modules.Processes, c.Modules.Network, c.Modules.Services, c.Modules.Firmware = true, true, true, true
	c.History.Interval, c.History.Days, c.History.Fields = 60, 7, fields[:systemFieldCount]
	c.History.Cores = true
	c.Ntfy.Server, c.Ntfy.Priority, c.Ntfy.Retries, c.Ntfy.Recovery = "https://ntfy.sh", 3, 2, true
	c.Rules = map[string]rule{}
	if decode(filepath.Join(dir, "config.toml"), &c) != nil ||
		decode(filepath.Join(dir, "credentials.toml"), &auth) != nil {
		return c, auth, errors.New("cannot read settings or credentials")
	}
	if err := loadDashboardSettings(dir, &c); err != nil {
		return c, auth, err
	}
	if ip := net.ParseIP(c.Host); ip == nil || !ip.IsLoopback() {
		return c, auth, errors.New("host must be a loopback address")
	}
	if err := validateLAN(c); err != nil {
		return c, auth, err
	}
	if c.Port < 1 || c.Port > 65535 || c.Interval < 1 || c.Interval > 300 ||
		c.SessionMinutes < 1 || c.SessionMinutes > 1440 || c.Top < 1 || c.Top > 50 ||
		!filepath.IsAbs(c.Mount) || len(c.Services) > 32 {
		return c, auth, errors.New("invalid server or sampling settings")
	}
	for _, unit := range c.Services {
		if !validWatchedUnit(unit) {
			return c, auth, errors.New("invalid service name")
		}
	}
	if c.History.Enabled {
		seen := map[string]bool{}
		if c.History.Interval < max(c.Interval, 5) || c.History.Interval > 86400 ||
			c.History.Days < 1 || c.History.Days > 365 || len(c.History.Fields) == 0 && !c.History.Cores ||
			len(c.History.Fields) > len(fields) {
			return c, auth, errors.New("invalid history settings")
		}
		for _, field := range c.History.Fields {
			if !slices.Contains(fields, field) || seen[field] {
				return c, auth, errors.New("invalid history metric")
			}
			seen[field] = true
		}
	}
	if c.Ntfy.Enabled {
		if err := c.Ntfy.validate(auth.Token); err != nil {
			return c, auth, err
		}
	}
	salt, sum := splitHash(auth.Hash)
	if strings.TrimSpace(auth.Username) == "" || len(salt) != 16 || len(sum) != 32 {
		return c, auth, errors.New("invalid account configuration")
	}
	if c.ExtremaRange != "" && !validExtremaRange(c.ExtremaRange) {
		return c, auth, errors.New("invalid min and max range")
	}
	return c, auth, nil
}

func (n ntfySettings) validate(token string) error {
	u, err := url.Parse(n.Server)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
		(n.Enabled || n.Topic != "") && !topicPattern.MatchString(n.Topic) ||
		!tokenPattern.MatchString(token) || n.Priority < 1 || n.Priority > 5 || n.Retries < 0 || n.Retries > 3 {
		return errors.New("invalid ntfy settings")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && token == "" &&
		(u.Hostname() == "127.0.0.1" || u.Hostname() == "::1")) {
		return errors.New("ntfy requires HTTPS outside unauthenticated loopback tests")
	}
	return nil
}

func splitHash(encoded string) (salt, digest []byte) {
	s, d, ok := strings.Cut(encoded, "$")
	if !ok {
		return nil, nil
	}
	salt, _ = hex.DecodeString(s)
	digest, _ = hex.DecodeString(d)
	return
}

func matchesPassword(password, encoded string) bool {
	salt, expected := splitHash(encoded)
	if len(password) < 12 || len(password) > 1024 || len(salt) != 16 || len(expected) != 32 {
		return false
	}
	sum, err := pbkdf2.Key(sha256.New, password, salt, 600000, 32)
	return err == nil && subtle.ConstantTimeCompare(sum, expected) == 1
}

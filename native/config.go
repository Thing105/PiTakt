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
	Port           int
	Secure         bool `toml:"secure_cookie"`
	Mount          string
	Interval       int
	SessionMinutes int `toml:"session_minutes"`
	Top            int
	Services       []string
	Modules        struct{ Processes, Threads, Services, Network, Firmware bool }
	History        struct {
		Enabled        bool
		Interval, Days int
		Fields         []string
	}
	Ntfy struct {
		Enabled, Automatic, Recovery bool
		Server, Topic                string
		Priority, Retries            int
	}
	Rules map[string]rule
}

type rule struct {
	Enabled                                   bool
	Threshold, Duration, Cooldown, Hysteresis int
}

type credentials struct {
	Username string `toml:"username"`
	Hash     string `toml:"hash"`
	Token    string `toml:"token"`
}

var fields = []string{"cpu", "temperature", "ram", "swap", "disk", "download", "upload"}
var topicPattern = regexp.MustCompile("^[A-Za-z0-9_-]{1,64}$")
var tokenPattern = regexp.MustCompile("^[A-Za-z0-9._~-]{0,256}$")
var unitPattern = regexp.MustCompile("^[A-Za-z0-9_][A-Za-z0-9_@.:-]{0,180}[.]service$")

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
	c.History.Interval, c.History.Days, c.History.Fields = 60, 7, fields[:5]
	c.Ntfy.Server, c.Ntfy.Priority, c.Ntfy.Retries, c.Ntfy.Recovery = "https://ntfy.sh", 3, 2, true
	c.Rules = map[string]rule{}
	if decode(filepath.Join(dir, "config.toml"), &c) != nil ||
		decode(filepath.Join(dir, "credentials.toml"), &auth) != nil {
		return c, auth, errors.New("cannot read settings or credentials")
	}
	if ip := net.ParseIP(c.Host); ip == nil || !ip.IsLoopback() {
		return c, auth, errors.New("the prototype requires a loopback listener")
	}
	if c.Port < 1 || c.Port > 65535 || c.Interval < 1 || c.Interval > 300 ||
		c.SessionMinutes < 1 || c.SessionMinutes > 1440 || c.Top < 1 || c.Top > 50 ||
		!filepath.IsAbs(c.Mount) || len(c.Services) > 32 {
		return c, auth, errors.New("invalid server or sampling settings")
	}
	for _, unit := range c.Services {
		if !unitPattern.MatchString(unit) {
			return c, auth, errors.New("invalid service name")
		}
	}
	if c.History.Enabled {
		seen := map[string]bool{}
		if c.History.Interval < max(c.Interval, 10) || c.History.Interval > 86400 ||
			c.History.Days < 1 || c.History.Days > 365 || len(c.History.Fields) == 0 ||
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
		u, err := url.Parse(c.Ntfy.Server)
		if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
			!topicPattern.MatchString(c.Ntfy.Topic) || !tokenPattern.MatchString(auth.Token) ||
			c.Ntfy.Priority < 1 || c.Ntfy.Priority > 5 || c.Ntfy.Retries < 0 || c.Ntfy.Retries > 3 {
			return c, auth, errors.New("invalid ntfy settings")
		}
		if u.Scheme != "https" && !(u.Scheme == "http" && auth.Token == "" &&
			(u.Hostname() == "127.0.0.1" || u.Hostname() == "::1")) {
			return c, auth, errors.New("ntfy requires HTTPS outside unauthenticated loopback tests")
		}
	}
	salt, sum := splitHash(auth.Hash)
	if strings.TrimSpace(auth.Username) == "" || len(salt) != 16 || len(sum) != 32 {
		return c, auth, errors.New("invalid account configuration")
	}
	return c, auth, nil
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

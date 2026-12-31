package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"
)

const rememberLifetime = 30 * 24 * time.Hour
const rememberedFile = "remembered-sessions.json"
const sessionLimit = 32

type rememberedSession struct {
	Expiry time.Time `json:"expiry"`
	TLS    bool      `json:"tls"`
}

type rememberedSessions struct {
	Account  string                       `json:"account"`
	Sessions map[string]rememberedSession `json:"sessions"`
}

func digest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func (app *application) cookieScopeID() string {
	if installationIDPattern.MatchString(app.auth.InstallationID) {
		return app.auth.InstallationID
	}
	salt, _ := splitHash(app.auth.Hash)
	return hex.EncodeToString(salt)
}

func (app *application) rememberedAccount() string {
	return digest(app.auth.Username + "\x00" + app.auth.Hash + "\x00" + app.cookieScopeID())
}

func (app *application) loadRemembered() {
	file, err := os.Open(filepath.Join(app.dir, rememberedFile))
	if err != nil {
		return
	}
	defer file.Close()
	var stored rememberedSessions
	decoder := json.NewDecoder(io.LimitReader(file, 8192))
	if decoder.Decode(&stored) != nil || len(stored.Sessions) > sessionLimit ||
		stored.Account != app.rememberedAccount() {
		return
	}
	now := time.Now()
	for id, entry := range stored.Sessions {
		if _, err := hex.DecodeString(id); err == nil && len(id) == 64 &&
			entry.Expiry.After(now) && !entry.Expiry.After(now.Add(rememberLifetime)) &&
			(entry.TLS || app.c.Secure) {
			app.sessions[id] = session{expiry: entry.Expiry, window: now, tls: entry.TLS, remembered: true}
		}
	}
}

func (app *application) saveRemembered(next map[string]session) error {
	stored := rememberedSessions{Account: app.rememberedAccount(), Sessions: make(map[string]rememberedSession)}
	for id, entry := range next {
		if entry.remembered {
			stored.Sessions[id] = rememberedSession{Expiry: entry.expiry, TLS: entry.tls}
		}
	}
	path := filepath.Join(app.dir, rememberedFile)
	if len(stored.Sessions) == 0 {
		if err := os.Remove(path); !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	return savePrivateJSON(path, stored)
}

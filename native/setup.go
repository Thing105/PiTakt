package main

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/BurntSushi/toml"
)

const initialConfig = `host = "127.0.0.1"
port = 8765

[history]
enabled = false

[ntfy]
enabled = false
`

func initialize(dir string, out io.Writer) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errors.New("use a data directory accessible only to your account")
	}
	secret := filepath.Join(dir, "credentials.toml")
	if _, err := os.Lstat(secret); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return err
		}
		return errors.New("PiTakt is already initialized in this directory")
	}
	if err := writeNew(filepath.Join(dir, "config.toml"), func(w io.Writer) error {
		_, err := io.WriteString(w, initialConfig)
		return err
	}); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}

	random := make([]byte, 18)
	salt := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		return err
	}
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	password := base64.RawURLEncoding.EncodeToString(random)
	hash, err := pbkdf2.Key(sha256.New, password, salt, 600000, 32)
	if err != nil {
		return err
	}
	auth := credentials{Username: "admin", Hash: hex.EncodeToString(salt) + "$" + hex.EncodeToString(hash)}
	if err := writeNew(secret, func(w io.Writer) error {
		return toml.NewEncoder(w).Encode(auth)
	}); err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "PiTakt is ready. Save this password now.\n\nUsername: %s\nPassword: %s\n", auth.Username, password)
	return err
}

func writeNew(path string, write func(io.Writer) error) error {
	// Publish only a complete file and never replace an existing one.
	file, err := os.CreateTemp(filepath.Dir(path), ".pitakt-init-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if err := write(file); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Link(file.Name(), path)
}

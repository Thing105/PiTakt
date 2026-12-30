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
	"net"
	"os"
	"path/filepath"
	"strconv"

	"github.com/BurntSushi/toml"
)

const initialConfig = `[history]
enabled = false

[ntfy]
enabled = false
`

func initialize(dir string, out io.Writer, lan settings) error {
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
	configPath := filepath.Join(dir, "config.toml")
	if lan.Port == 0 {
		lan.Port = 8765
	}
	if lan.Port < 1 || lan.Port > 65535 {
		return errors.New("port must be between 1 and 65535")
	}
	config := fmt.Sprintf("host = %q\nport = %d\n\n%s", "127.0.0.1", lan.Port, initialConfig)
	var fingerprint string
	if lan.LANHost != "" || lan.LANName != "" {
		if _, err := os.Lstat(configPath); !errors.Is(err, os.ErrNotExist) {
			return errors.New("LAN setup flags require a new configuration directory")
		}
		lan.LANTLSCert, lan.LANTLSKey, lan.LANCACert = setupLeafCert, setupLeafKey, setupCACert
		if err := validateLAN(lan); err != nil {
			return err
		}
		fingerprint, err = generateLANCredentials(dir, lan)
		if err != nil {
			return err
		}
		config = fmt.Sprintf("lan_host = %q\nlan_name = %q\nlan_tls_port = %d\nlan_tls_cert = %q\nlan_tls_key = %q\nlan_ca_cert = %q\n",
			lan.LANHost, lan.LANName, lan.LANTLSPort, lan.LANTLSCert, lan.LANTLSKey, lan.LANCACert) + config
	}
	if err := writeNew(configPath, func(w io.Writer) error {
		_, err := io.WriteString(w, config)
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
	if err == nil && fingerprint != "" {
		_, err = fmt.Fprintf(out, "\nPublic LAN CA: %s\nSHA-256: %s\n", filepath.Join(dir, setupCACert), fingerprint)
	}
	return err
}

func installationInfo(dir string, out io.Writer) error {
	c, _, err := loadSettings(dir)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Local dashboard: http://%s/monitor\n", net.JoinHostPort(c.Host, strconv.Itoa(c.Port)))
	if c.LANHost != "" {
		host := c.LANName
		if host == "" {
			host = c.LANHost
		}
		if c.LANTLSCert == "" || c.LANTLSPort != 0 {
			fmt.Fprintf(out, "LAN setup page: http://%s/monitor\n", net.JoinHostPort(host, strconv.Itoa(c.Port)))
		}
		if c.LANTLSCert != "" {
			port := c.LANTLSPort
			if port == 0 {
				port = c.Port
			}
			fmt.Fprintf(out, "HTTPS dashboard: https://%s/monitor\n", net.JoinHostPort(host, strconv.Itoa(port)))
		}
		if c.LANCACert != "" {
			tlsConfig, err := loadLANTLS(c, dir)
			if err != nil {
				return err
			}
			enrollment, err := loadLANEnrollment(c, dir, tlsConfig)
			if err != nil {
				return err
			}
			fmt.Fprintf(out, "Public CA SHA-256: %s\n", enrollment.Fingerprint)
			fmt.Fprintln(out, "Compare this fingerprint on the setup page before installing the CA on another device.")
		}
	}
	_, err = fmt.Fprint(out, "Next: sign in, then open Settings for history or Alerts for ntfy.\n")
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

package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const setupCACert = "lan-ca.cer"
const setupLeafCert = "lan-cert.pem"
const setupLeafKey = "lan-key.pem"

func certificateFingerprint(data []byte) string {
	sum := sha256.Sum256(data)
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

func generateLANCredentials(dir string, c settings) (string, error) {
	newCertificate := func(years int) (*x509.Certificate, *ecdsa.PrivateKey, error) {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil, nil, err
		}
		limit := new(big.Int).Lsh(big.NewInt(1), 128)
		serial, err := rand.Int(rand.Reader, limit)
		if err != nil {
			return nil, nil, err
		}
		serial.Add(serial, big.NewInt(1))
		now := time.Now()
		return &x509.Certificate{SerialNumber: serial, NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(years, 0, 0)}, key, nil
	}
	root, rootKey, err := newCertificate(2)
	if err != nil {
		return "", err
	}
	ip := net.ParseIP(c.LANHost).To4()
	root.Subject = pkix.Name{CommonName: "PiTakt LAN"}
	root.IsCA, root.BasicConstraintsValid, root.MaxPathLenZero = true, true, true
	root.KeyUsage = x509.KeyUsageCertSign | x509.KeyUsageCRLSign
	root.PermittedDNSDomainsCritical = true
	root.PermittedIPRanges = []*net.IPNet{{IP: ip, Mask: net.CIDRMask(32, 32)}}
	if c.LANName != "" {
		root.PermittedDNSDomains = []string{c.LANName}
	}
	ca, err := x509.CreateCertificate(rand.Reader, root, root, &rootKey.PublicKey, rootKey)
	if err != nil {
		return "", err
	}
	authority, err := x509.ParseCertificate(ca)
	if err != nil {
		return "", err
	}
	leaf, leafKey, err := newCertificate(1)
	if err != nil {
		return "", err
	}
	leaf.Subject = pkix.Name{CommonName: c.LANHost}
	leaf.IPAddresses = []net.IP{ip}
	if c.LANName != "" {
		leaf.Subject.CommonName = c.LANName
		leaf.DNSNames = []string{c.LANName}
	}
	leaf.KeyUsage = x509.KeyUsageDigitalSignature
	leaf.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
	certificate, err := x509.CreateCertificate(rand.Reader, leaf, authority, &leafKey.PublicKey, rootKey)
	if err != nil {
		return "", err
	}
	key, err := x509.MarshalPKCS8PrivateKey(leafKey)
	if err != nil {
		return "", err
	}
	var published []string
	for _, file := range []struct {
		name string
		data []byte
	}{
		{setupCACert, ca},
		{setupLeafCert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certificate})},
		{setupLeafKey, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key})},
	} {
		path := filepath.Join(dir, file.name)
		if err := writeNew(path, func(w io.Writer) error {
			_, err := w.Write(file.data)
			return err
		}); err != nil {
			for _, name := range published {
				os.Remove(name)
			}
			return "", err
		}
		published = append(published, path)
	}
	return certificateFingerprint(ca), nil
}

type lanEnrollment struct {
	certificate []byte
	Name        string `json:"name"`
	Fingerprint string `json:"fingerprint"`
	Expires     string `json:"expires"`
	URL         string `json:"url"`
}

func loadLANEnrollment(c settings, dir string, config *tls.Config) (*lanEnrollment, error) {
	if c.LANCACert == "" {
		return nil, nil
	}
	file, err := os.Open(configFilePath(dir, c.LANCACert))
	if err != nil {
		return nil, errors.New("could not open the public LAN CA certificate")
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, 8192))
	if err != nil {
		return nil, errors.New("could not read the public LAN CA certificate")
	}
	root, err := x509.ParseCertificate(data)
	if err != nil || !root.IsCA {
		return nil, errors.New("lan_ca_cert must be a DER CA certificate")
	}
	host := c.LANName
	if host == "" {
		host = c.LANHost
	}
	roots := x509.NewCertPool()
	roots.AddCert(root)
	intermediates := x509.NewCertPool()
	for _, contents := range config.Certificates[0].Certificate[1:] {
		if cert, err := x509.ParseCertificate(contents); err == nil {
			intermediates.AddCert(cert)
		}
	}
	leaf, err := x509.ParseCertificate(config.Certificates[0].Certificate[0])
	if err != nil {
		return nil, errors.New("could not parse the LAN server certificate")
	}
	verifyAt := time.Now()
	if verifyAt.After(leaf.NotAfter) {
		verifyAt = leaf.NotAfter.Add(-time.Second)
	}
	options := x509.VerifyOptions{DNSName: host, Roots: roots, Intermediates: intermediates, CurrentTime: verifyAt}
	if _, err := leaf.Verify(options); err != nil {
		return nil, errors.New("the public LAN CA certificate does not verify the configured HTTPS server")
	}
	port := c.LANTLSPort
	if port == 0 {
		port = c.Port
	}
	target := url.URL{Scheme: "https", Host: net.JoinHostPort(host, strconv.Itoa(port)), Path: "/monitor"}
	return &lanEnrollment{certificate: data, Name: root.Subject.CommonName,
		Fingerprint: certificateFingerprint(data), Expires: leaf.NotAfter.Format(time.DateOnly), URL: target.String()}, nil
}

func (app *application) loginOptions(w http.ResponseWriter, r *http.Request) {
	jsonResponse(w, 200, object{"certificate": app.enrollment, "remember": r.TLS != nil || app.c.Secure})
}

func (app *application) downloadCA(w http.ResponseWriter, _ *http.Request) {
	if app.enrollment == nil {
		reject(w, 404)
		return
	}
	w.Header().Set("Content-Type", "application/x-x509-ca-cert")
	w.Header().Set("Content-Disposition", `attachment; filename="PiTakt-LAN-CA.cer"`)
	_, _ = w.Write(app.enrollment.certificate)
}

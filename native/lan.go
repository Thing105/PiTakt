package main

import (
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"path/filepath"
	"regexp"
	"strings"
)

var lanDNSName = regexp.MustCompile(`(?i)^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+$`)

func validateLAN(c settings) error {
	if (c.LANTLSCert == "") != (c.LANTLSKey == "") {
		return errors.New("lan_tls_cert and lan_tls_key must be configured together")
	}
	if c.LANCACert != "" && c.LANTLSCert == "" {
		return errors.New("lan_ca_cert requires a LAN TLS certificate")
	}
	if c.LANTLSPort != 0 && (c.LANTLSCert == "" || c.LANTLSPort < 1 || c.LANTLSPort > 65535 || c.LANTLSPort == c.Port) {
		return errors.New("lan_tls_port requires a certificate and a port distinct from port")
	}
	if c.LANHost == "" && c.LANName == "" && c.LANTLSCert == "" {
		return nil
	}
	ip, err := netip.ParseAddr(c.LANHost)
	if err != nil || !ip.Is4() || !ip.IsPrivate() {
		return errors.New("lan_host must be a private IPv4 address")
	}
	if c.LANName != "" && (len(c.LANName) > 253 || !lanDNSName.MatchString(c.LANName) ||
		net.ParseIP(c.LANName) != nil || c.LANTLSCert == "" && !strings.HasSuffix(strings.ToLower(c.LANName), ".local")) {
		return errors.New("lan_name must be a DNS hostname with TLS or a .local hostname with HTTP")
	}
	if c.Secure && (c.LANTLSCert == "" || c.LANTLSPort != 0) {
		return errors.New("the HTTP LAN listener requires secure_cookie = false")
	}
	return nil
}

func loadLANTLS(c settings, dir string) (*tls.Config, error) {
	if c.LANTLSCert == "" {
		return nil, nil
	}
	certificate, err := tls.LoadX509KeyPair(configFilePath(dir, c.LANTLSCert), configFilePath(dir, c.LANTLSKey))
	if err != nil {
		return nil, errors.New("could not load the LAN TLS certificate and private key")
	}
	return &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{certificate}}, nil
}

func configFilePath(dir, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(dir, path)
}
func lanPrefix(address netip.Addr) (netip.Prefix, error) {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return netip.Prefix{}, err
	}
	for _, present := range addrs {
		prefix, err := netip.ParsePrefix(present.String())
		if err == nil && prefix.Addr() == address {
			return prefix.Masked(), nil
		}
	}
	return netip.Prefix{}, errors.New("lan_host is not assigned to a local interface")
}

func lanHandler(ip, name, port string, subnet netip.Prefix, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		peer, err := netip.ParseAddrPort(r.RemoteAddr)
		if err != nil || !peer.Addr().Unmap().IsPrivate() || !subnet.Contains(peer.Addr().Unmap()) {
			jsonResponse(w, http.StatusForbidden, object{"error": http.StatusForbidden,
				"message": "Connect from the same local IPv4 subnet as the PiTakt server."})
			return
		}
		host, requestPort, err := net.SplitHostPort(r.Host)
		if err != nil {
			// A bare allowed host can use the listener's port. A malformed
			// authority still fails the exact hostname or IPv4 check below.
			host, requestPort = r.Host, port
		}
		host = strings.TrimSuffix(host, ".")
		if requestPort != port || !(host == ip || name != "" && strings.EqualFold(host, name)) {
			scheme, canonicalHost := "http", ip
			if r.TLS != nil {
				scheme = "https"
			}
			if name != "" {
				canonicalHost = name
			}
			jsonResponse(w, http.StatusMisdirectedRequest, object{
				"error":   http.StatusMisdirectedRequest,
				"message": "Connect using the configured PiTakt address and port.",
				"url":     scheme + "://" + net.JoinHostPort(canonicalHost, port) + "/monitor",
			})
			return
		}
		next.ServeHTTP(w, r)
	})
}

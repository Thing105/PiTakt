package main

import (
	"errors"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"strings"
)

var localName = regexp.MustCompile(`(?i)^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.local$`)

func validateLAN(c settings) error {
	if c.LANHost == "" && c.LANName == "" {
		return nil
	}
	ip, err := netip.ParseAddr(c.LANHost)
	if err != nil || !ip.Is4() || !ip.IsPrivate() {
		return errors.New("lan_host must be a private IPv4 address")
	}
	if c.LANName != "" && !localName.MatchString(c.LANName) {
		return errors.New("lan_name must be a .local hostname")
	}
	if c.Secure {
		return errors.New("the HTTP LAN listener requires secure_cookie = false")
	}
	return nil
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
			reject(w, http.StatusForbidden)
			return
		}
		host, requestPort, err := net.SplitHostPort(r.Host)
		if err != nil && port == "80" {
			host, requestPort = r.Host, "80"
		}
		host = strings.TrimSuffix(host, ".")
		if requestPort != port || !(host == ip || name != "" && strings.EqualFold(host, name)) {
			reject(w, http.StatusMisdirectedRequest)
			return
		}
		next.ServeHTTP(w, r)
	})
}

package main

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLANInitCreatesVerifiedCertificateAndPublicDownload(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "profile")
	var output bytes.Buffer
	if err := initialize(dir, &output, settings{LANHost: "192.168.10.2", LANName: "pi.local", LANTLSPort: 8766}); err != nil {
		t.Fatal(err)
	}
	c, _, err := loadSettings(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !c.History.Enabled || !c.History.Cores || len(c.History.Fields) != systemFieldCount ||
		c.ShowGPU || c.ShowGRAM {
		t.Fatal("fresh setup did not enable only the default system and core metrics")
	}
	config, err := loadLANTLS(c, dir)
	if err != nil {
		t.Fatal(err)
	}
	enrollment, err := loadLANEnrollment(c, dir, config)
	if err != nil || enrollment.URL != "https://pi.local:8766/monitor" ||
		!strings.Contains(output.String(), "SHA-256: "+enrollment.Fingerprint) {
		t.Fatal("setup did not publish verifiable certificate details")
	}
	root, err := x509.ParseCertificate(enrollment.certificate)
	if err != nil || len(root.SubjectKeyId) == 0 || !bytes.Equal(config.Certificates[0].Leaf.AuthorityKeyId, root.SubjectKeyId) {
		t.Fatal("certificate chain is missing its issuer key identifier")
	}
	if info, err := os.Stat(filepath.Join(dir, setupLeafKey)); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("LAN private key is not private")
	}
	app := &application{enrollment: enrollment}
	response := httptest.NewRecorder()
	app.handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/lan-ca.cer", nil))
	if response.Code != 200 || !bytes.Equal(response.Body.Bytes(), enrollment.certificate) {
		t.Fatal("enrollment did not return the public CA certificate")
	}
}

func TestRememberedLoginSurvivesRestartAndIsRevokedOnLogout(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "profile")
	var output bytes.Buffer
	if err := initialize(dir, &output, settings{}); err != nil {
		t.Fatal(err)
	}
	c, auth, err := loadSettings(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, password, _ := strings.Cut(output.String(), "Password: ")
	newApp := func() *application {
		app := &application{c: c, auth: auth, dir: dir, sessions: make(map[string]session)}
		app.loadRemembered()
		return app
	}
	send := func(app *application, path string, body map[string]string, secure bool, cookie *http.Cookie) *httptest.ResponseRecorder {
		data, _ := json.Marshal(body)
		request := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(data))
		request.Header.Set("X-PiTakt", "1")
		request.Header.Set("Content-Type", "application/json")
		if secure {
			request.TLS = &tls.ConnectionState{}
		}
		if cookie != nil {
			request.AddCookie(cookie)
		}
		response := httptest.NewRecorder()
		app.handler().ServeHTTP(response, request)
		return response
	}
	login := map[string]string{"username": auth.Username, "password": strings.TrimSpace(password), "remember": "on"}
	if w := send(newApp(), "/api/login", login, false, nil); w.Code != 400 {
		t.Fatalf("remembered HTTP login returned %d", w.Code)
	}
	response := send(newApp(), "/api/login", login, true, nil)
	if response.Code != 200 {
		t.Fatalf("HTTPS login returned %d", response.Code)
	}
	cookie := response.Result().Cookies()[0]
	if cookie.MaxAge != int(rememberLifetime.Seconds()) || !cookie.Secure || !cookie.HttpOnly {
		t.Fatal("persistent cookie does not have the requested lifetime and security properties")
	}
	stored, err := os.ReadFile(filepath.Join(dir, rememberedFile))
	if err != nil || bytes.Contains(stored, []byte(cookie.Value)) {
		t.Fatal("the session was not saved as a digest")
	}
	request := httptest.NewRequest(http.MethodGet, "/api/settings", nil)
	request.TLS = &tls.ConnectionState{}
	request.AddCookie(cookie)
	if !newApp().authorize(httptest.NewRecorder(), request) {
		t.Fatal("restart did not restore the HTTPS session")
	}
	if w := send(newApp(), "/api/logout", map[string]string{}, true, cookie); w.Code != 200 {
		t.Fatalf("logout returned %d", w.Code)
	}
	if newApp().authorize(httptest.NewRecorder(), request) {
		t.Fatal("logout did not revoke the persistent session")
	}
	delete(login, "remember")
	response = send(newApp(), "/api/login", login, true, nil)
	if response.Code != 200 || response.Result().Cookies()[0].MaxAge != 0 {
		t.Fatal("unchecked sign-in did not issue a browser-session cookie")
	}
}

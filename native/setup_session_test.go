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
	"time"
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
		app.cookieScope = "-" + app.cookieScopeID()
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
	if cookie.MaxAge != rememberCookieMaxAge || !cookie.Secure || !cookie.HttpOnly {
		t.Fatal("persistent cookie does not have the requested lifetime and security properties")
	}
	if cookie.Name != "__Host-"+cookieName+"-"+auth.InstallationID {
		t.Fatal("cookie was not scoped to the installation")
	}
	stored, err := os.ReadFile(filepath.Join(dir, rememberedFile))
	if err != nil || bytes.Contains(stored, []byte(cookie.Value)) {
		t.Fatal("the session was not saved as a digest")
	}
	var persisted rememberedSessions
	if err := json.Unmarshal(stored, &persisted); err != nil {
		t.Fatal(err)
	}
	key := digest(cookie.Value)
	entry, ok := persisted.Sessions[key]
	if !ok || !entry.Expiry.IsZero() || entry.Issued.IsZero() {
		t.Fatal("remembered session has an expiration or missing issuance time")
	}
	entry.Issued = time.Now().AddDate(-3, 0, 0)
	persisted.Sessions[key] = entry
	if err := savePrivateJSON(filepath.Join(dir, rememberedFile), persisted); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodGet, "/api/settings", nil)
	request.TLS = &tls.ConnectionState{}
	request.AddCookie(cookie)
	restarted := newApp()
	if !restarted.authorize(httptest.NewRecorder(), request) {
		t.Fatal("restart did not restore the HTTPS session")
	}
	request.URL.Path = "/api/live"
	firstLive := httptest.NewRecorder()
	if !restarted.authorize(firstLive, request) {
		t.Fatal("remembered session could not open live data")
	}
	renewed := firstLive.Result().Cookies()
	if len(renewed) != 1 || renewed[0].Value != cookie.Value || renewed[0].MaxAge != rememberCookieMaxAge {
		t.Fatal("live request did not renew the browser cookie")
	}
	secondLive := httptest.NewRecorder()
	if !restarted.authorize(secondLive, request) || len(secondLive.Result().Cookies()) != 0 {
		t.Fatal("the cookie was renewed again before the renewal interval")
	}
	fresh := newApp()
	fresh.cookieScope = "-11111111111111111111111111111111"
	stale := httptest.NewRecorder()
	if fresh.authorize(stale, request) || stale.Code != 401 {
		t.Fatal("another installation accepted the old cookie")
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

func TestLegacyRememberedExpiryUpgrade(t *testing.T) {
	app := &application{dir: t.TempDir(), sessions: make(map[string]session)}
	now := time.Now()
	active, expired := digest("active"), digest("expired")
	path := filepath.Join(app.dir, rememberedFile)
	err := savePrivateJSON(path, rememberedSessions{Account: app.rememberedAccount(), Sessions: map[string]rememberedSession{
		active: {Expiry: now.Add(time.Hour), TLS: true}, expired: {Expiry: now.Add(-time.Hour), TLS: true},
	}})
	if err != nil {
		t.Fatal(err)
	}
	app.loadRemembered()
	if got, ok := app.sessions[active]; !ok || !got.expiry.IsZero() || len(app.sessions) != 1 {
		t.Fatal("expected only the active legacy session to migrate")
	}
	var persisted rememberedSessions
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(body, &persisted); err != nil {
		t.Fatal(err)
	}
	if entry, ok := persisted.Sessions[active]; !ok || !entry.Expiry.IsZero() || len(persisted.Sessions) != 1 {
		t.Fatal("migrated session was not saved without expiry")
	}
}

func TestCustomSetupAndUsernameChange(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "profile")
	var output bytes.Buffer
	const password = "test password for account setup"
	if err := initializeAccount(dir, &output, settings{}, setupAccount{"operator", password}); err != nil {
		t.Fatal(err)
	}
	c, auth, err := loadSettings(dir)
	if err != nil || auth.Username != "operator" || !matchesPassword(password, auth.Hash) ||
		strings.Contains(output.String(), password) || !installationIDPattern.MatchString(auth.InstallationID) {
		t.Fatal("custom account setup failed")
	}
	app := &application{c: c, auth: auth, dir: dir, sessions: make(map[string]session)}
	app.cookieScope = "-" + app.cookieScopeID()
	login := httptest.NewRequest(http.MethodPost, "/api/login",
		strings.NewReader(`{"username":"operator","password":"`+password+`","remember":"on"}`))
	login.Header.Set("X-PiTakt", "1")
	login.Header.Set("Content-Type", "application/json")
	login.TLS = &tls.ConnectionState{}
	w := httptest.NewRecorder()
	app.handler().ServeHTTP(w, login)
	if w.Code != 200 {
		t.Fatalf("login returned %d", w.Code)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/password",
		strings.NewReader(`{"username":"admin","current":"`+password+`"}`))
	request.Header.Set("X-PiTakt", "1")
	request.Header.Set("Content-Type", "application/json")
	request.TLS = login.TLS
	request.AddCookie(w.Result().Cookies()[0])
	w = httptest.NewRecorder()
	app.handler().ServeHTTP(w, request)
	_, updated, err := loadSettings(dir)
	if w.Code != 200 || err != nil || updated.Username != "admin" || updated.Hash != auth.Hash ||
		updated.InstallationID != auth.InstallationID || app.authorize(httptest.NewRecorder(), request) {
		t.Fatal("changing the username did not preserve the password and revoke the session")
	}
}

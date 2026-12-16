package main

import (
	"database/sql"
	"encoding/json"
	"html/template"
	_ "modernc.org/sqlite"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func testApp(t *testing.T) *App {
	t.Helper()
	db, e := sql.Open("sqlite", ":memory:")
	if e != nil {
		t.Fatal(e)
	}
	a := &App{db: db, cfg: Config{AdminPassword: "test-initial-password", SecureCookies: false}, sessions: map[string]session{}, attempts: map[string][]time.Time{}}
	if e = a.init(); e != nil {
		t.Fatal(e)
	}
	a.tpl = templateMust()
	return a
}
func templateMust() *template.Template {
	return template.Must(template.New("admin").Parse(adminTemplate))
}
func TestValidate(t *testing.T) {
	if validate(RSVP{Name: "A", Contact: "x", Attending: false, GuestCount: 1}) == nil {
		t.Fatal("expected declined count error")
	}
	if validate(RSVP{Name: "A", Contact: "x", Attending: true, GuestCount: 0}) == nil {
		t.Fatal("expected attending count error")
	}
	if validate(RSVP{Name: "A", Contact: "x", Attending: true, GuestCount: 2}) != nil {
		t.Fatal("valid rejected")
	}
}
func TestRSVPAndStatsPersistent(t *testing.T) {
	a := testApp(t)
	req := httptest.NewRequest("POST", "/api/rsvp", strings.NewReader(`{"name":"Landon","contact":"email","attending":true,"guest_count":2,"additional_guests":"Sam","notes":"Hi"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	a.rsvp(w, req)
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	vr := httptest.NewRequest("POST", "/api/visit", strings.NewReader(`{"visitor_id":"browser-opaque-123456"}`))
	a.visit(httptest.NewRecorder(), vr)
	s, e := a.stats()
	if e != nil || s.Responses != 1 || s.AttendingGuests != 2 || s.UniqueBrowsers != 1 || s.Pageviews != 1 {
		t.Fatalf("stats %#v %v", s, e)
	}
	var name string
	a.db.QueryRow("select name from rsvps").Scan(&name)
	if name != "Landon" {
		t.Fatal(name)
	}
}
func TestOrigin(t *testing.T) {
	a := testApp(t)
	a.cfg.AllowedOrigins = []string{"https://example.test"}
	r := httptest.NewRequest("OPTIONS", "/api/rsvp", nil)
	r.Header.Set("Origin", "https://evil.test")
	w := httptest.NewRecorder()
	a.security(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})).ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatalf("got %d", w.Code)
	}
}
func TestPasswordChange(t *testing.T) {
	a := testApp(t)
	h, _ := hashPassword("old-password-123")
	a.db.Exec("update admin set password_hash=? where id=1", h)
	sid := "s"
	otherSID := "other"
	a.sessions[sid] = session{time.Now().Add(time.Hour), "csrf"}
	a.sessions[otherSID] = session{time.Now().Add(time.Hour), "other-csrf"}
	r := httptest.NewRequest("POST", "/admin/password", strings.NewReader(url.Values{"csrf": {"csrf"}, "current_password": {"old-password-123"}, "new_password": {"new-password-456"}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.AddCookie(&http.Cookie{Name: "admin_session", Value: sid})
	w := httptest.NewRecorder()
	a.password(w, r)
	if w.Code != 303 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	var nh string
	a.db.QueryRow("select password_hash from admin where id=1").Scan(&nh)
	if !verifyPassword("new-password-456", nh) {
		t.Fatal("password not changed")
	}
	if _, ok := a.sessions[sid]; ok {
		t.Fatal("current session was not invalidated")
	}
	if _, ok := a.sessions[otherSID]; ok {
		t.Fatal("other session was not invalidated")
	}
	_ = json.Valid
}

func TestPersistentSQLiteAcrossReopen(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rsvp.sqlite")
	cfg := Config{DBPath: path, AdminPassword: "initial-password-123", SecureCookies: false}
	a, err := newApp(cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.db.Exec("INSERT INTO rsvps(name,contact,attending,guest_count,additional_guests,notes,created_at) VALUES(?,?,?,?,?,?,?)", "Persisted", "contact", 1, 1, "", "", time.Now().UTC().Format(time.RFC3339))
	if err != nil {
		t.Fatal(err)
	}
	a.db.Close()
	b, err := newApp(Config{DBPath: path, SecureCookies: false})
	if err != nil {
		t.Fatal(err)
	}
	defer b.db.Close()
	var name string
	if err := b.db.QueryRow("SELECT name FROM rsvps").Scan(&name); err != nil {
		t.Fatal(err)
	}
	if name != "Persisted" {
		t.Fatalf("got %q", name)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

func TestFreshDatabaseRequiresLongInitialPasswordButRestartDoesNot(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rsvp.sqlite")
	if _, err := newApp(Config{DBPath: path, AdminPassword: "short", SecureCookies: false}); err == nil {
		t.Fatal("expected short initial password to be rejected")
	}
	a, err := newApp(Config{DBPath: path, AdminPassword: "initial-password-123", SecureCookies: false})
	if err != nil {
		t.Fatal(err)
	}
	a.db.Close()
	b, err := newApp(Config{DBPath: path, SecureCookies: false})
	if err != nil {
		t.Fatalf("restart without initial password failed: %v", err)
	}
	b.db.Close()
}

func TestLoginThrottleUsesRemoteHostNotSourcePort(t *testing.T) {
	a := testApp(t)
	h, _ := hashPassword("correct-password-123")
	if _, err := a.db.Exec("UPDATE admin SET password_hash=? WHERE id=1", h); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 8; i++ {
		r := httptest.NewRequest("POST", "/admin/login", strings.NewReader("password=wrong"))
		r.RemoteAddr = "192.0.2.10:" + strconv.Itoa(10000+i)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		a.login(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: got status %d", i+1, w.Code)
		}
	}
	r := httptest.NewRequest("POST", "/admin/login", strings.NewReader("password=wrong"))
	r.RemoteAddr = "192.0.2.10:20000"
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	a.login(w, r)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("different source port bypassed throttle: got %d", w.Code)
	}
}

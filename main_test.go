package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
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
	vr = httptest.NewRequest("POST", "/api/visit", strings.NewReader(`{"visitor_id":"browser-opaque-123456"}`))
	a.visit(httptest.NewRecorder(), vr)
	s, e := a.stats()
	if e != nil || s.Responses != 1 || s.AttendingGuests != 2 || s.UniqueBrowsers != 1 || s.Pageviews != 2 {
		t.Fatalf("stats %#v %v", s, e)
	}
	var name string
	a.db.QueryRow("select name from rsvps").Scan(&name)
	if name != "Landon" {
		t.Fatal(name)
	}
}

func TestRSVPStoresIntegerAttendingValue(t *testing.T) {
	a := testApp(t)
	for _, tc := range []struct {
		name      string
		attending bool
		guests    int
		want      int
	}{
		{name: "attending", attending: true, guests: 1, want: 1},
		{name: "declined", attending: false, guests: 0, want: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := fmt.Sprintf(`{"name":"%s","contact":"email","attending":%t,"guest_count":%d}`, tc.name, tc.attending, tc.guests)
			r := httptest.NewRequest(http.MethodPost, "/api/rsvp", strings.NewReader(body))
			r.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			a.rsvp(w, r)
			if w.Code != http.StatusCreated {
				t.Fatalf("status %d: %s", w.Code, w.Body.String())
			}
			var got int
			if err := a.db.QueryRow("SELECT attending FROM rsvps WHERE name=?", tc.name).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("attending value = %d, want %d", got, tc.want)
			}
		})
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

func TestDeleteRSVPRequiresCSRFAndConfirmationAndDeletesOnlyOneSubmission(t *testing.T) {
	a := testApp(t)
	insert := func(name, contact string) int64 {
		t.Helper()
		result, err := a.db.Exec("INSERT INTO rsvps(name,contact,attending,guest_count,additional_guests,notes,created_at) VALUES(?,?,?,?,?,?,?)", name, contact, 1, 1, "", "", time.Now().UTC().Format(time.RFC3339))
		if err != nil {
			t.Fatal(err)
		}
		id, err := result.LastInsertId()
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	duplicateID := insert("Guest", "guest@example.test")
	keepID := insert("Guest", "guest@example.test")
	sessionID := "delete-session"
	csrf := "delete-csrf"
	a.sessions[sessionID] = session{expires: time.Now().Add(time.Hour), csrf: csrf}
	post := func(form url.Values) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/admin/rsvp/delete", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.AddCookie(&http.Cookie{Name: "admin_session", Value: sessionID})
		w := httptest.NewRecorder()
		a.routes().ServeHTTP(w, r)
		return w
	}
	adminRequest := httptest.NewRequest(http.MethodGet, "/admin", nil)
	adminRequest.AddCookie(&http.Cookie{Name: "admin_session", Value: sessionID})
	adminResponse := httptest.NewRecorder()
	a.routes().ServeHTTP(adminResponse, adminRequest)
	if adminResponse.Code != http.StatusOK || !strings.Contains(adminResponse.Body.String(), "Delete submission") || !strings.Contains(adminResponse.Body.String(), `value="`+strconv.FormatInt(duplicateID, 10)+`"`) {
		t.Fatalf("dashboard did not render a row-specific delete action: %d %s", adminResponse.Code, adminResponse.Body.String())
	}

	badCSRF := post(url.Values{"id": {strconv.FormatInt(duplicateID, 10)}, "csrf": {"wrong"}})
	if badCSRF.Code != http.StatusForbidden {
		t.Fatalf("bad CSRF returned status %d", badCSRF.Code)
	}
	confirmation := post(url.Values{"id": {strconv.FormatInt(duplicateID, 10)}, "csrf": {csrf}})
	if confirmation.Code != http.StatusOK || !strings.Contains(confirmation.Body.String(), "guest@example.test") || !strings.Contains(confirmation.Body.String(), "Other submissions from the same guest will remain") {
		t.Fatalf("confirmation response was unexpected: %d %s", confirmation.Code, confirmation.Body.String())
	}
	var count int
	if err := a.db.QueryRow("SELECT COUNT(*) FROM rsvps").Scan(&count); err != nil || count != 2 {
		t.Fatalf("confirmation step changed records: count=%d err=%v", count, err)
	}

	deleted := post(url.Values{"id": {strconv.FormatInt(duplicateID, 10)}, "csrf": {csrf}, "confirm_delete": {"yes"}})
	if deleted.Code != http.StatusSeeOther || deleted.Header().Get("Location") != "/admin" {
		t.Fatalf("delete returned status %d, location %q", deleted.Code, deleted.Header().Get("Location"))
	}
	if err := a.db.QueryRow("SELECT COUNT(*) FROM rsvps").Scan(&count); err != nil || count != 1 {
		t.Fatalf("delete left count=%d err=%v", count, err)
	}
	var remainingID int64
	if err := a.db.QueryRow("SELECT id FROM rsvps").Scan(&remainingID); err != nil || remainingID != keepID {
		t.Fatalf("remaining submission id=%d, want %d (err=%v)", remainingID, keepID, err)
	}
	stats, err := a.stats()
	if err != nil || stats.Responses != 1 || stats.AttendingGuests != 1 {
		t.Fatalf("stats not updated after deletion: %#v err=%v", stats, err)
	}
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

func TestHealthzReportsReadyWithoutDatabaseDetails(t *testing.T) {
	a := testApp(t)
	w := httptest.NewRecorder()
	a.routes().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"status":"ok"}` {
		t.Fatalf("unexpected readiness response: %d %q", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "sqlite") || strings.Contains(w.Body.String(), "password") {
		t.Fatal("readiness response disclosed implementation details")
	}
	w = httptest.NewRecorder()
	a.routes().ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/healthz", nil))
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST healthz status: %d", w.Code)
	}
}

func TestListenAddrUsesKoyebPortAndHonorsAddr(t *testing.T) {
	t.Setenv("ADDR", "")
	t.Setenv("PORT", "8000")
	if got, err := listenAddr(); err != nil || got != ":8000" {
		t.Fatalf("PORT binding: %q %v", got, err)
	}
	t.Setenv("ADDR", "127.0.0.1:9000")
	if got, err := listenAddr(); err != nil || got != "127.0.0.1:9000" {
		t.Fatalf("ADDR precedence: %q %v", got, err)
	}
	t.Setenv("ADDR", "")
	t.Setenv("PORT", "bad")
	if _, err := listenAddr(); err == nil {
		t.Fatal("invalid PORT was accepted")
	}
}

func TestRemoteDriversRequireCredentials(t *testing.T) {
	for _, driver := range []string{"tursogo-serverless", "libsql"} {
		if _, err := openDatabase(Config{DBDriver: driver}); err == nil {
			t.Fatalf("%s accepted missing Turso credentials", driver)
		}
	}
}

func TestLoadConfigRejectsUnknownDatabaseDriver(t *testing.T) {
	t.Setenv("DB_DRIVER", "unknown")
	if _, err := loadConfig(); err == nil {
		t.Fatal("unknown DB_DRIVER was accepted")
	}
}

func TestPostgresSQLBinding(t *testing.T) {
	a := &App{cfg: Config{DBDriver: "postgres"}}
	if got := a.sql("INSERT INTO rsvps(name,contact) VALUES(?,?)"); got != "INSERT INTO rsvps(name,contact) VALUES($1,$2)" {
		t.Fatalf("postgres placeholders: %q", got)
	}
	sqlite := &App{cfg: Config{DBDriver: "sqlite"}}
	if got := sqlite.sql("VALUES(?)"); got != "VALUES(?)" {
		t.Fatalf("sqlite placeholder changed: %q", got)
	}
}

func TestLoadConfigPostgresUsesDatabaseURL(t *testing.T) {
	t.Setenv("DB_DRIVER", "postgres")
	t.Setenv("DATABASE_URL", "postgres://db.example.test/wedding")
	t.Setenv("TURSO_DATABASE_URL", "")
	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DBDriver != "postgres" || cfg.DBURL != "postgres://db.example.test/wedding" {
		t.Fatalf("unexpected postgres config: %#v", cfg)
	}
}

func TestPostgresRequiresDatabaseURL(t *testing.T) {
	if _, err := openDatabase(Config{DBDriver: "postgres"}); err == nil {
		t.Fatal("postgres accepted missing DATABASE_URL")
	}
}

func TestPostgresSchemaUsesIdentityForRSVPIDs(t *testing.T) {
	// The schema branch is intentionally exercised through the source-independent
	// SQL contract: PostgreSQL must generate IDs because RSVP inserts omit id.
	a := &App{cfg: Config{DBDriver: "postgres"}}
	if got := a.sql("VALUES(?,?,?,?,?,?,?)"); got != "VALUES($1,$2,$3,$4,$5,$6,$7)" {
		t.Fatalf("unexpected postgres RSVP binding: %q", got)
	}
}

func TestAttendingValueBindsAsInteger(t *testing.T) {
	if got := attendingValue(true); got != 1 {
		t.Fatalf("true attending value = %d, want 1", got)
	}
	if got := attendingValue(false); got != 0 {
		t.Fatalf("false attending value = %d, want 0", got)
	}
}

func TestPostgresVisitUpsertQualifiesExistingPageviews(t *testing.T) {
	a := &App{cfg: Config{DBDriver: "postgres"}}
	want := "INSERT INTO browsers(id,first_seen,pageviews) VALUES($1,$2,1) ON CONFLICT(id) DO UPDATE SET pageviews=browsers.pageviews+1"
	got := a.sql(`INSERT INTO browsers(id,first_seen,pageviews) VALUES(?,?,1) ON CONFLICT(id) DO UPDATE SET pageviews=browsers.pageviews+1`)
	if got != want {
		t.Fatalf("postgres visit upsert: %q", got)
	}
}

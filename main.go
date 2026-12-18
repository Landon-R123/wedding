package main

import (
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	_ "github.com/tursodatabase/libsql-client-go/libsql"
	"golang.org/x/crypto/argon2"
	_ "modernc.org/sqlite"
	turso "turso.tech/database/tursogo-serverless"
)

type Config struct {
	DBPath, DBDriver, DBURL, DBToken, AdminPassword string
	AllowedOrigins                                  []string
	SecureCookies                                   bool
}
type App struct {
	db       *sql.DB
	cfg      Config
	sessions map[string]session
	mu       sync.Mutex
	attempts map[string][]time.Time
	tpl      *template.Template
}
type session struct {
	expires time.Time
	csrf    string
}
type RSVP struct {
	ID               int64  `json:"-"`
	Name             string `json:"name"`
	Contact          string `json:"contact"`
	Attending        bool   `json:"attending"`
	GuestCount       int    `json:"guest_count"`
	AdditionalGuests string `json:"additional_guests"`
	Notes            string `json:"notes"`
}
type Stats struct{ Responses, AttendingResponses, DeclinedResponses, AttendingGuests, UniqueBrowsers, Pageviews int }
type adminPage struct {
	Stats Stats
	RSVPs []RSVP
	CSRF  string
}

func main() {
	cfg, err := loadConfig()
	if err != nil {
		log.Fatal(err)
	}
	app, err := newApp(cfg)
	if err != nil {
		log.Fatal(err)
	}
	defer app.db.Close()
	addr, err := listenAddr()
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("RSVP backend listening on %s", addr)
	log.Fatal(http.ListenAndServe(addr, app.routes()))
}
func loadConfig() (Config, error) {
	p := os.Getenv("ADMIN_INITIAL_PASSWORD")
	origins := []string{}
	for _, s := range strings.Split(os.Getenv("ALLOWED_ORIGINS"), ",") {
		s = strings.TrimSpace(s)
		if s != "" {
			u, e := url.Parse(s)
			if e != nil || u.Scheme == "" || u.Host == "" || u.Scheme != "https" {
				return Config{}, fmt.Errorf("ALLOWED_ORIGINS must contain HTTPS origins: %q", s)
			}
			origins = append(origins, s)
		}
	}
	driver := env("DB_DRIVER", "sqlite")
	if driver != "sqlite" && driver != "tursogo-serverless" && driver != "libsql" && driver != "postgres" {
		return Config{}, fmt.Errorf("DB_DRIVER must be sqlite, tursogo-serverless, libsql, or postgres")
	}
	dbURL := os.Getenv("TURSO_DATABASE_URL")
	if driver == "postgres" {
		dbURL = os.Getenv("DATABASE_URL")
	}
	return Config{DBPath: env("DB_PATH", "wedding.sqlite"), DBDriver: driver, DBURL: dbURL, DBToken: os.Getenv("TURSO_AUTH_TOKEN"), AdminPassword: p, AllowedOrigins: origins, SecureCookies: env("COOKIE_SECURE", "true") != "false"}, nil
}
func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}
func listenAddr() (string, error) {
	if addr := os.Getenv("ADDR"); addr != "" {
		return addr, nil
	}
	if p := os.Getenv("PORT"); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return "", fmt.Errorf("PORT must be a TCP port from 1 to 65535")
		}
		return ":" + p, nil
	}
	return ":8080", nil
}
func mustRandom() string {
	b := make([]byte, 32)
	if _, e := rand.Read(b); e != nil {
		panic(e)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}
func newApp(c Config) (*App, error) {
	db, e := openDatabase(c)
	if e != nil {
		return nil, e
	}
	db.SetMaxOpenConns(1)
	a := &App{db: db, cfg: c, sessions: map[string]session{}, attempts: map[string][]time.Time{}}
	if e = a.init(); e != nil {
		db.Close()
		return nil, e
	}
	a.tpl = template.Must(template.New("admin").Parse(adminTemplate))
	return a, nil
}
func openDatabase(c Config) (*sql.DB, error) {
	driver := c.DBDriver
	if driver == "" {
		driver = "sqlite"
	}
	switch driver {
	case "sqlite":
		return sql.Open("sqlite", c.DBPath)
	case "postgres":
		if c.DBURL == "" {
			return nil, errors.New("DATABASE_URL is required for postgres")
		}
		return sql.Open("pgx", c.DBURL)
	case "tursogo-serverless":
		if c.DBURL == "" || c.DBToken == "" {
			return nil, errors.New("TURSO_DATABASE_URL and TURSO_AUTH_TOKEN are required for tursogo-serverless")
		}
		return sql.OpenDB(turso.NewConnector(c.DBURL, c.DBToken)), nil
	case "libsql":
		if c.DBURL == "" || c.DBToken == "" {
			return nil, errors.New("TURSO_DATABASE_URL and TURSO_AUTH_TOKEN are required for libsql")
		}
		u, err := url.Parse(c.DBURL)
		if err != nil || u.Scheme == "" || u.Host == "" {
			return nil, errors.New("TURSO_DATABASE_URL must be a valid remote database URL")
		}
		q := u.Query()
		q.Set("authToken", c.DBToken)
		u.RawQuery = q.Encode()
		return sql.Open("libsql", u.String())
	default:
		return nil, fmt.Errorf("unsupported database driver %q", driver)
	}
}
func (a *App) sql(query string) string {
	if a.cfg.DBDriver != "postgres" {
		return query
	}
	var b strings.Builder
	n := 0
	for _, r := range query {
		if r == '?' {
			n++
			b.WriteString(fmt.Sprintf("$%d", n))
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func attendingValue(attending bool) int {
	if attending {
		return 1
	}
	return 0
}

func (a *App) init() error {
	statements := []string{
		`CREATE TABLE IF NOT EXISTS rsvps(id INTEGER PRIMARY KEY, name TEXT NOT NULL, contact TEXT NOT NULL, attending INTEGER NOT NULL, guest_count INTEGER NOT NULL, additional_guests TEXT NOT NULL, notes TEXT NOT NULL, created_at TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS browsers(id TEXT PRIMARY KEY, first_seen TEXT NOT NULL, pageviews INTEGER NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS admin(id INTEGER PRIMARY KEY CHECK(id=1), password_hash TEXT NOT NULL)`,
	}
	if a.cfg.DBDriver == "postgres" {
		statements[0] = `CREATE TABLE IF NOT EXISTS rsvps(id BIGINT GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY, name TEXT NOT NULL, contact TEXT NOT NULL, attending INTEGER NOT NULL, guest_count INTEGER NOT NULL, additional_guests TEXT NOT NULL, notes TEXT NOT NULL, created_at TEXT NOT NULL)`
	}
	if a.cfg.DBDriver == "" || a.cfg.DBDriver == "sqlite" {
		if _, e := a.db.Exec("PRAGMA journal_mode=WAL"); e != nil {
			return e
		}
	}
	for _, statement := range statements {
		if _, e := a.db.Exec(statement); e != nil {
			return e
		}
	}
	var n int
	e := a.db.QueryRow("SELECT COUNT(*) FROM admin").Scan(&n)
	if e != nil {
		return e
	}
	if n == 0 {
		if len(a.cfg.AdminPassword) < 12 {
			return errors.New("ADMIN_INITIAL_PASSWORD must be at least 12 characters when creating the admin account")
		}
		h, e := hashPassword(a.cfg.AdminPassword)
		if e != nil {
			return e
		}
		_, e = a.db.Exec(a.sql("INSERT INTO admin(id,password_hash) VALUES(1,?)"), h)
		return e
	}
	return nil
}
func hashPassword(p string) (string, error) {
	salt := make([]byte, 16)
	if _, e := rand.Read(salt); e != nil {
		return "", e
	}
	sum := argon2.IDKey([]byte(p), salt, 1, 64*1024, 4, 32)
	return "argon2id$" + base64.RawStdEncoding.EncodeToString(salt) + "$" + base64.RawStdEncoding.EncodeToString(sum), nil
}
func verifyPassword(p, h string) bool {
	x := strings.Split(h, "$")
	if len(x) != 3 {
		return false
	}
	s, e := base64.RawStdEncoding.DecodeString(x[1])
	if e != nil {
		return false
	}
	want, e := base64.RawStdEncoding.DecodeString(x[2])
	if e != nil {
		return false
	}
	got := argon2.IDKey([]byte(p), s, 1, 64*1024, 4, 32)
	return subtle.ConstantTimeCompare(got, want) == 1
}
func (a *App) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", a.healthz)
	mux.HandleFunc("/api/rsvp", a.rsvp)
	mux.HandleFunc("/api/visit", a.visit)
	mux.HandleFunc("/admin", a.admin)
	mux.HandleFunc("/admin/login", a.login)
	mux.HandleFunc("/admin/logout", a.logout)
	mux.HandleFunc("/admin/password", a.password)
	mux.HandleFunc("/admin/rsvp/delete", a.deleteRSVP)
	return a.security(mux)
}
func (a *App) healthz(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		jsonErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if err := a.db.Ping(); err != nil {
		jsonErr(w, http.StatusServiceUnavailable, "not ready")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}
func (a *App) security(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/admin" || strings.HasPrefix(r.URL.Path, "/admin/") {
			w.Header().Set("Cache-Control", "no-store")
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'")
		if r.Method == "OPTIONS" {
			a.cors(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			a.cors(w, r)
		}
		next.ServeHTTP(w, r)
	})
}
func (a *App) cors(w http.ResponseWriter, r *http.Request) {
	o := r.Header.Get("Origin")
	if o == "" {
		return
	}
	for _, allowed := range a.cfg.AllowedOrigins {
		if o == allowed {
			w.Header().Set("Access-Control-Allow-Origin", o)
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
			return
		}
	}
	if r.Method == "OPTIONS" {
		w.WriteHeader(http.StatusForbidden)
	}
}
func jsonErr(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
func (a *App) rsvp(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		jsonErr(w, 405, "method not allowed")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	var v RSVP
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if e := d.Decode(&v); e != nil {
		jsonErr(w, 400, "Please send valid RSVP JSON.")
		return
	}
	if e := validate(v); e != nil {
		jsonErr(w, 400, e.Error())
		return
	}
	_, e := a.db.Exec(a.sql("INSERT INTO rsvps(name,contact,attending,guest_count,additional_guests,notes,created_at) VALUES(?,?,?,?,?,?,?)"), v.Name, v.Contact, attendingValue(v.Attending), v.GuestCount, v.AdditionalGuests, v.Notes, time.Now().UTC().Format(time.RFC3339))
	if e != nil {
		jsonErr(w, 500, "We couldn't save your RSVP. Please try again.")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(201)
	json.NewEncoder(w).Encode(map[string]string{"message": "RSVP received—thank you!"})
}
func validVisitorID(id string) bool {
	if len(id) < 16 || len(id) > 128 {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

func remoteIP(remoteAddr string) string {
	if host, _, err := net.SplitHostPort(remoteAddr); err == nil {
		return host
	}
	// httptest requests and a few non-TCP servers may provide a host without a
	// port. Keep the value opaque rather than trusting proxy headers.
	return remoteAddr
}

func validate(v RSVP) error {
	if strings.TrimSpace(v.Name) == "" || len(v.Name) > 120 {
		return errors.New("Please provide your name (120 characters or fewer).")
	}
	if strings.TrimSpace(v.Contact) == "" || len(v.Contact) > 240 {
		return errors.New("Please provide contact information (240 characters or fewer).")
	}
	if v.GuestCount < 0 || v.GuestCount > 20 {
		return errors.New("Guest count must be between 0 and 20.")
	}
	if !v.Attending && v.GuestCount != 0 {
		return errors.New("Guest count must be 0 when not attending.")
	}
	if v.Attending && v.GuestCount < 1 {
		return errors.New("Guest count must include the person replying.")
	}
	if len(v.AdditionalGuests) > 1000 || len(v.Notes) > 2000 {
		return errors.New("Additional guests or notes are too long.")
	}
	return nil
}
func (a *App) visit(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		jsonErr(w, 405, "method not allowed")
		return
	}
	id := ""
	r.Body = http.MaxBytesReader(w, r.Body, 2<<10)
	var body struct {
		VisitorID string `json:"visitor_id"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	id = strings.TrimSpace(body.VisitorID)
	if !validVisitorID(id) {
		jsonErr(w, 400, "visitor_id must be an opaque 16–128 character browser identifier.")
		return
	}
	_, e := a.db.Exec(a.sql(`INSERT INTO browsers(id,first_seen,pageviews) VALUES(?,?,1) ON CONFLICT(id) DO UPDATE SET pageviews=browsers.pageviews+1`), id, time.Now().UTC().Format(time.RFC3339))
	if e != nil {
		jsonErr(w, 500, "We couldn't record this visit.")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"message": "Visit recorded"})
}
func (a *App) login(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		if r.Method == "GET" {
			http.Redirect(w, r, "/admin", 303)
		} else {
			jsonErr(w, 405, "method not allowed")
		}
		return
	}
	ip := remoteIP(r.RemoteAddr)
	a.mu.Lock()
	now := time.Now()
	recent := []time.Time{}
	for _, t := range a.attempts[ip] {
		if now.Sub(t) < 15*time.Minute {
			recent = append(recent, t)
		}
	}
	if len(recent) >= 8 {
		a.mu.Unlock()
		jsonErr(w, 429, "Too many login attempts. Please wait 15 minutes.")
		return
	}
	if len(recent) == 0 {
		delete(a.attempts, ip)
	}
	// Keep at most the throttling window's attempts for each address and
	// discard stale address entries so this process-local map stays bounded.
	if len(recent) < 8 {
		recent = append(recent, now)
	}
	a.attempts[ip] = recent
	if len(a.attempts) > 10000 {
		for k, ts := range a.attempts {
			if len(ts) == 0 || now.Sub(ts[len(ts)-1]) >= 15*time.Minute {
				delete(a.attempts, k)
			}
		}
		for len(a.attempts) > 10000 {
			for k := range a.attempts {
				delete(a.attempts, k)
				break
			}
		}
	}
	a.mu.Unlock()
	if e := r.ParseForm(); e != nil {
		jsonErr(w, 400, "Invalid login.")
		return
	}
	var h string
	if e := a.db.QueryRow("SELECT password_hash FROM admin WHERE id=1").Scan(&h); e != nil || !verifyPassword(r.FormValue("password"), h) {
		jsonErr(w, 401, "Incorrect password.")
		return
	}
	sid := mustRandom()
	csrf := mustRandom()
	a.mu.Lock()
	a.sessions[sid] = session{time.Now().Add(12 * time.Hour), csrf}
	a.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: "admin_session", Value: sid, Path: "/admin", HttpOnly: true, Secure: a.cfg.SecureCookies, SameSite: http.SameSiteStrictMode, MaxAge: 43200})
	http.Redirect(w, r, "/admin", 303)
}
func (a *App) auth(r *http.Request) (session, bool) {
	c, e := r.Cookie("admin_session")
	if e != nil {
		return session{}, false
	}
	a.mu.Lock()
	s, ok := a.sessions[c.Value]
	a.mu.Unlock()
	return s, ok && time.Now().Before(s.expires)
}
func (a *App) admin(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		jsonErr(w, 405, "method not allowed")
		return
	}
	s, ok := a.auth(r)
	if !ok {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, loginPage)
		return
	}
	st, e := a.stats()
	if e != nil {
		http.Error(w, "Could not load dashboard", http.StatusInternalServerError)
		return
	}
	rows, e := a.db.Query("SELECT id,name,contact,attending,guest_count,additional_guests,notes FROM rsvps ORDER BY id DESC")
	if e != nil {
		http.Error(w, "Could not load dashboard", http.StatusInternalServerError)
		return
	}
	defer rows.Close()
	var rs []RSVP
	for rows.Next() {
		var v RSVP
		var at int
		if e := rows.Scan(&v.ID, &v.Name, &v.Contact, &at, &v.GuestCount, &v.AdditionalGuests, &v.Notes); e != nil {
			http.Error(w, "Could not load dashboard", http.StatusInternalServerError)
			return
		}
		v.Attending = at != 0
		rs = append(rs, v)
	}
	if e := rows.Err(); e != nil {
		http.Error(w, "Could not load dashboard", http.StatusInternalServerError)
		return
	}
	a.tpl.Execute(w, adminPage{st, rs, s.csrf})
}
func (a *App) deleteRSVP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		jsonErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	s, ok := a.auth(r)
	if !ok {
		http.Redirect(w, r, "/admin", http.StatusSeeOther)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid deletion request", http.StatusBadRequest)
		return
	}
	if subtle.ConstantTimeCompare([]byte(s.csrf), []byte(r.FormValue("csrf"))) != 1 {
		http.Error(w, "CSRF validation failed", http.StatusForbidden)
		return
	}
	id, err := strconv.ParseInt(strings.TrimSpace(r.FormValue("id")), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "Invalid RSVP ID", http.StatusBadRequest)
		return
	}
	if r.FormValue("confirm_delete") != "yes" {
		var target struct {
			ID      int64
			Name    string
			Contact string
			CSRF    string
		}
		target.CSRF = s.csrf
		err := a.db.QueryRow(a.sql("SELECT id,name,contact FROM rsvps WHERE id=?"), id).Scan(&target.ID, &target.Name, &target.Contact)
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			http.Error(w, "Could not load RSVP", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := deleteConfirmTpl.Execute(w, target); err != nil {
			http.Error(w, "Could not render confirmation", http.StatusInternalServerError)
		}
		return
	}
	result, err := a.db.Exec(a.sql("DELETE FROM rsvps WHERE id=?"), id)
	if err != nil {
		http.Error(w, "Could not delete RSVP", http.StatusInternalServerError)
		return
	}
	count, err := result.RowsAffected()
	if err != nil {
		http.Error(w, "Could not confirm RSVP deletion", http.StatusInternalServerError)
		return
	}
	if count == 0 {
		http.NotFound(w, r)
		return
	}
	http.Redirect(w, r, "/admin", http.StatusSeeOther)
}

func (a *App) stats() (Stats, error) {
	var s Stats
	e := a.db.QueryRow("SELECT COUNT(*),COALESCE(SUM(attending),0),COALESCE(SUM(CASE WHEN attending=0 THEN 1 ELSE 0 END),0),COALESCE(SUM(CASE WHEN attending=1 THEN guest_count ELSE 0 END),0) FROM rsvps").Scan(&s.Responses, &s.AttendingResponses, &s.DeclinedResponses, &s.AttendingGuests)
	if e != nil {
		return s, e
	}
	e = a.db.QueryRow("SELECT COUNT(*),COALESCE(SUM(pageviews),0) FROM browsers").Scan(&s.UniqueBrowsers, &s.Pageviews)
	return s, e
}
func (a *App) logout(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		jsonErr(w, 405, "method not allowed")
		return
	}
	if s, ok := a.auth(r); ok && subtle.ConstantTimeCompare([]byte(s.csrf), []byte(r.FormValue("csrf"))) == 1 {
		if c, e := r.Cookie("admin_session"); e == nil {
			a.mu.Lock()
			delete(a.sessions, c.Value)
			a.mu.Unlock()
		}
		http.SetCookie(w, &http.Cookie{Name: "admin_session", Value: "", Path: "/admin", MaxAge: -1, HttpOnly: true, Secure: a.cfg.SecureCookies, SameSite: http.SameSiteStrictMode})
	}
	http.Redirect(w, r, "/admin", 303)
}
func (a *App) password(w http.ResponseWriter, r *http.Request) {
	s, ok := a.auth(r)
	if !ok {
		http.Redirect(w, r, "/admin", 303)
		return
	}
	if r.Method != "POST" {
		jsonErr(w, 405, "method not allowed")
		return
	}
	r.ParseForm()
	if subtle.ConstantTimeCompare([]byte(s.csrf), []byte(r.FormValue("csrf"))) != 1 {
		http.Error(w, "CSRF validation failed", 403)
		return
	}
	old, newp := r.FormValue("current_password"), r.FormValue("new_password")
	var h string
	if e := a.db.QueryRow("SELECT password_hash FROM admin WHERE id=1").Scan(&h); e != nil {
		http.Error(w, "Could not change password", http.StatusInternalServerError)
		return
	}
	if !verifyPassword(old, h) || len(newp) < 12 {
		http.Error(w, "Current password is incorrect or new password is too short (minimum 12 characters).", 400)
		return
	}
	nh, e := hashPassword(newp)
	if e != nil {
		http.Error(w, "Could not change password", 500)
		return
	}
	if _, e = a.db.Exec(a.sql("UPDATE admin SET password_hash=? WHERE id=1"), nh); e != nil {
		http.Error(w, "Could not change password", 500)
		return
	}
	a.mu.Lock()
	a.sessions = map[string]session{}
	a.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: "admin_session", Value: "", Path: "/admin", MaxAge: -1, HttpOnly: true, Secure: a.cfg.SecureCookies, SameSite: http.SameSiteStrictMode})
	http.Redirect(w, r, "/admin", 303)
}

const loginPage = `<!doctype html><meta name="viewport" content="width=device-width"><title>Admin login</title><h1>Wedding RSVP admin</h1><form method="post" action="/admin/login"><label>Password <input type="password" name="password" required></label><button>Log in</button></form>`
const deleteConfirmTemplate = `<!doctype html><meta name="viewport" content="width=device-width"><title>Confirm RSVP deletion</title><style>body{font:16px system-ui;margin:1rem;max-width:40rem}button{padding:.6rem 1rem}</style><main><h1>Delete this RSVP submission?</h1><p>This permanently removes only the submission from <strong>{{.Name}}</strong> ({{.Contact}}). Other submissions from the same guest will remain.</p><form method="post" action="/admin/rsvp/delete"><input type="hidden" name="csrf" value="{{.CSRF}}"><input type="hidden" name="id" value="{{.ID}}"><input type="hidden" name="confirm_delete" value="yes"><button type="submit">Confirm deletion</button></form><p><a href="/admin">Cancel</a></p></main>`

var deleteConfirmTpl = template.Must(template.New("delete-confirm").Parse(deleteConfirmTemplate))

const adminTemplate = `<!doctype html><meta name="viewport" content="width=device-width"><title>RSVP dashboard</title><style>body{font:16px system-ui;margin:1rem;max-width:1100px}table{border-collapse:collapse;width:100%;display:block;overflow:auto}td,th{border:1px solid #ddd;padding:.5rem;text-align:left;vertical-align:top}td{white-space:pre-wrap}section{display:flex;gap:.7rem;flex-wrap:wrap}article{border:1px solid #ddd;padding:.7rem}form{margin-top:1.5rem;display:grid;gap:.5rem;max-width:30rem}button{padding:.5rem 1rem}</style><h1>Wedding RSVP dashboard</h1><section><article><b>{{.Stats.Responses}}</b><br>responses</article><article><b>{{.Stats.AttendingResponses}}</b><br>attending</article><article><b>{{.Stats.AttendingGuests}}</b><br>attending guests</article><article><b>{{.Stats.DeclinedResponses}}</b><br>declined</article><article><b>{{.Stats.UniqueBrowsers}}</b><br>unique browsers</article><article><b>{{.Stats.Pageviews}}</b><br>pageviews</article></section><form method="post" action="/admin/logout"><input type="hidden" name="csrf" value="{{.CSRF}}"><button>Log out</button></form><h2>Submissions</h2><p>Delete a duplicate by removing only that one submission. Each deletion requires confirmation.</p><table><tr><th>Name</th><th>Contact</th><th>Attending</th><th>Guests</th><th>Additional guests</th><th>Notes</th><th>Actions</th></tr>{{range .RSVPs}}<tr><td>{{.Name}}</td><td>{{.Contact}}</td><td>{{if .Attending}}Yes{{else}}No{{end}}</td><td>{{.GuestCount}}</td><td>{{.AdditionalGuests}}</td><td>{{.Notes}}</td><td><form method="post" action="/admin/rsvp/delete"><input type="hidden" name="csrf" value="{{$.CSRF}}"><input type="hidden" name="id" value="{{.ID}}"><button type="submit">Delete submission</button></form></td></tr>{{else}}<tr><td colspan="7">No submissions yet.</td></tr>{{end}}</table><h2>Change password</h2><form method="post" action="/admin/password"><input type="hidden" name="csrf" value="{{.CSRF}}"><label>Current password <input type="password" name="current_password" required></label><label>New password <input type="password" name="new_password" minlength="12" required></label><button>Change password</button></form>`

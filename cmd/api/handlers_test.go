package main

// Handler tests: the real router against a real database. They need a
// migrated development database and are skipped without one:
//
//	TEST_DB_DSN=postgres://renewablebuddy:renewablebuddy@localhost:5433/renewablebuddy?sslmode=disable go test ./cmd/api
//
// Each test makes its own users (handlertest-*@renewablebuddy.test) and
// deletes them, with their projects, afterwards.

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TarekDTM/RenewableBuddyServer/internal/data"
	"github.com/TarekDTM/RenewableBuddyServer/internal/jsonlogger"
	"github.com/TarekDTM/RenewableBuddyServer/internal/mailer"
	"github.com/TarekDTM/RenewableBuddyServer/internal/pvgis"
	_ "github.com/lib/pq"
)

const trustedOrigin = "http://localhost:3000"

type testEnv struct {
	t   *testing.T
	srv *httptest.Server
	app *application
}

// The router registers expvar metrics, which can only happen once per
// process, so every test shares one server and database connection.
var (
	sharedOnce sync.Once
	sharedApp  *application
	sharedSrv  *httptest.Server
	sharedErr  error
)

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	dsn := os.Getenv("TEST_DB_DSN")
	if dsn == "" {
		t.Skip("TEST_DB_DSN not set; handler tests need a migrated database")
	}
	sharedOnce.Do(func() {
		db, err := sql.Open("postgres", dsn)
		if err != nil {
			sharedErr = err
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := db.PingContext(ctx); err != nil {
			sharedErr = fmt.Errorf("TEST_DB_DSN unreachable: %w", err)
			return
		}
		var cfg config
		cfg.env = "test"
		cfg.cors.trustedOrigins = []string{trustedOrigin}
		cfg.frontendURL = trustedOrigin
		sharedApp = &application{
			config: cfg,
			logger: jsonlogger.New(io.Discard, jsonlogger.LevelFatal),
			models: data.NewModels(db),
			// Unreachable on purpose: emails are sent in the background and
			// their failure is only logged.
			mailer: mailer.New("127.0.0.1", 1, "", "", "test <test@renewablebuddy.test>"),
			pvgis:  pvgis.New("http://127.0.0.1:1"),
		}
		sharedSrv = httptest.NewServer(sharedApp.routes())
	})
	if sharedErr != nil {
		t.Fatal(sharedErr)
	}
	t.Cleanup(sharedApp.wg.Wait)
	return &testEnv{t: t, srv: sharedSrv, app: sharedApp}
}

var userSeq atomic.Int64

// user creates an activated account and removes it after the test.
func (e *testEnv) user() (email, password string) {
	e.t.Helper()
	email = fmt.Sprintf("handlertest-%d-%d@renewablebuddy.test", time.Now().UnixNano(), userSeq.Add(1))
	password = "Test-pass-2026!"
	u := &data.User{Name: "Handler Test", Email: email, Activated: true}
	if err := u.Password.Set(password); err != nil {
		e.t.Fatal(err)
	}
	if err := e.app.models.Users.Insert(context.Background(), u); err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() {
		_ = e.app.models.Admin.DeleteUser(context.Background(), u.ID)
	})
	return email, password
}

// client is a browser-like client with its own cookie jar.
func (e *testEnv) client() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar}
}

type response struct {
	status int
	header http.Header
	body   map[string]any
}

func (e *testEnv) do(c *http.Client, method, path string, body any, headers map[string]string) response {
	e.t.Helper()
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, e.srv.URL+path, rdr)
	if err != nil {
		e.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if c == nil {
		c = http.DefaultClient
	}
	res, err := c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	out := response{status: res.StatusCode, header: res.Header}
	raw, _ := io.ReadAll(res.Body)
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out.body)
	}
	return out
}

func (e *testEnv) want(r response, status int, what string) {
	e.t.Helper()
	if r.status != status {
		e.t.Fatalf("%s: status %d, want %d (body %v)", what, r.status, status, r.body)
	}
}

func code(r response) string {
	s, _ := r.body["code"].(string)
	return s
}

func fieldCode(r response, field string) string {
	fields, _ := r.body["fields"].(map[string]any)
	f, _ := fields[field].(map[string]any)
	s, _ := f["code"].(string)
	return s
}

func TestBearerSignIn(t *testing.T) {
	e := newTestEnv(t)
	email, password := e.user()

	r := e.do(nil, "POST", "/v1/tokens/authentication", map[string]any{"email": email, "password": "wrong-password-1"}, nil)
	e.want(r, 401, "wrong password")
	if code(r) != "invalid_credentials" {
		t.Errorf("code = %q, want invalid_credentials", code(r))
	}

	r = e.do(nil, "POST", "/v1/tokens/authentication", map[string]any{"email": email, "password": password}, nil)
	e.want(r, 201, "sign in")
	token, _ := r.body["data"].(map[string]any)["token"].(string)
	if token == "" {
		t.Fatal("no token in the response")
	}
	auth := map[string]string{"Authorization": "Bearer " + token}
	e.want(e.do(nil, "GET", "/v1/users/me", nil, auth), 200, "me with the token")
	e.want(e.do(nil, "DELETE", "/v1/tokens/authentication", nil, auth), 200, "sign out")
	r = e.do(nil, "GET", "/v1/users/me", nil, auth)
	e.want(r, 401, "me after signing out")
	if code(r) != "invalid_token" {
		t.Errorf("code = %q, want invalid_token", code(r))
	}
}

func TestCookieSession(t *testing.T) {
	e := newTestEnv(t)
	email, password := e.user()
	c := e.client()
	origin := map[string]string{"Origin": trustedOrigin}

	r := e.do(c, "POST", "/v1/tokens/authentication", map[string]any{"email": email, "password": password, "session": "cookie"}, origin)
	e.want(r, 201, "cookie sign in")
	if _, ok := r.body["data"].(map[string]any)["token"]; ok {
		t.Error("a cookie sign-in must not return the token")
	}
	setCookie := r.header.Get("Set-Cookie")
	for _, part := range []string{sessionCookie + "=", "HttpOnly", "SameSite=Strict"} {
		if !strings.Contains(setCookie, part) {
			t.Errorf("Set-Cookie %q lacks %q", setCookie, part)
		}
	}

	e.want(e.do(c, "GET", "/v1/users/me", nil, nil), 200, "me with the cookie")

	quote := map[string]any{"flat_rate": "2", "kwh": []string{"10"}}
	e.want(e.do(c, "POST", "/v1/tariff-quote", quote, origin), 200, "write from a trusted origin")
	r = e.do(c, "POST", "/v1/tariff-quote", quote, map[string]string{"Origin": "https://evil.example"})
	e.want(r, 403, "write from another origin")
	e.want(e.do(c, "POST", "/v1/tariff-quote", quote, nil), 403, "write without an Origin")

	e.want(e.do(c, "DELETE", "/v1/tokens/authentication", nil, origin), 200, "sign out")
	e.want(e.do(c, "GET", "/v1/users/me", nil, nil), 401, "me after signing out")
}

func TestStaleCookieDoesNotBlockSignIn(t *testing.T) {
	e := newTestEnv(t)
	email, password := e.user()
	stale := map[string]string{"Cookie": sessionCookie + "=AAAAAAAAAAAAAAAAAAAAAAAAAA"}
	r := e.do(nil, "POST", "/v1/tokens/authentication", map[string]any{"email": email, "password": password}, stale)
	e.want(r, 201, "sign in with a stale cookie")
	if !strings.Contains(r.header.Get("Set-Cookie"), "Max-Age=0") {
		t.Error("the stale cookie should be cleared")
	}
}

func TestValidationCodes(t *testing.T) {
	e := newTestEnv(t)
	r := e.do(nil, "POST", "/v1/users", map[string]any{"name": "", "email": "not-an-email", "password": "short"}, nil)
	e.want(r, 422, "invalid sign-up")
	if code(r) != "validation_failed" {
		t.Errorf("code = %q", code(r))
	}
	for field, want := range map[string]string{"name": "required", "email": "invalid_email", "password": "too_short"} {
		if got := fieldCode(r, field); got != want {
			t.Errorf("%s: code %q, want %q", field, got, want)
		}
	}
	params := r.body["fields"].(map[string]any)["password"].(map[string]any)["params"].(map[string]any)
	if params["min"] != 8.0 {
		t.Errorf("password params = %v, want min 8", params)
	}

	email, _ := e.user()
	r = e.do(nil, "POST", "/v1/users", map[string]any{"name": "Dup", "email": email, "password": "Another-pass-1"}, nil)
	e.want(r, 422, "duplicate email")
	if fieldCode(r, "email") != "email_taken" {
		t.Errorf("email code = %q, want email_taken", fieldCode(r, "email"))
	}
}

func TestProjectsAreOwnerOnly(t *testing.T) {
	e := newTestEnv(t)
	signIn := func(email, password string) map[string]string {
		r := e.do(nil, "POST", "/v1/tokens/authentication", map[string]any{"email": email, "password": password}, nil)
		e.want(r, 201, "sign in")
		return map[string]string{"Authorization": "Bearer " + r.body["data"].(map[string]any)["token"].(string)}
	}
	alice, bob := signIn(e.user()), signIn(e.user())

	r := e.do(nil, "POST", "/v1/projects", map[string]any{"title": "No tariff", "site_type": "residential", "monthly_bill": "500"}, alice)
	e.want(r, 422, "project without a tariff")
	if fieldCode(r, "tariff_scheme_id") != "tariff_required" && fieldCode(r, "flat_electricity_rate") != "tariff_required" {
		t.Errorf("fields = %v, want tariff_required", r.body["fields"])
	}

	r = e.do(nil, "POST", "/v1/projects", map[string]any{"title": "Alice's roof", "site_type": "residential",
		"monthly_bill": "500", "flat_electricity_rate": "1.5"}, alice)
	e.want(r, 201, "create project")
	id := int64(r.body["data"].(map[string]any)["id"].(float64))
	path := fmt.Sprintf("/v1/projects/%d", id)
	e.want(e.do(nil, "GET", path, nil, alice), 200, "owner reads the project")
	e.want(e.do(nil, "GET", path, nil, bob), 404, "someone else reads the project")
	e.want(e.do(nil, "DELETE", path, nil, bob), 404, "someone else deletes the project")
	e.want(e.do(nil, "DELETE", path, nil, alice), 200, "owner deletes the project")
}

func TestTariffQuote(t *testing.T) {
	e := newTestEnv(t)
	r := e.do(nil, "POST", "/v1/tariff-quote", map[string]any{"flat_rate": "2", "kwh": []string{"10"}}, nil)
	e.want(r, 401, "quote without signing in")

	email, password := e.user()
	r = e.do(nil, "POST", "/v1/tokens/authentication", map[string]any{"email": email, "password": password}, nil)
	auth := map[string]string{"Authorization": "Bearer " + r.body["data"].(map[string]any)["token"].(string)}

	scheme := map[string]any{
		"stamp_per_kwh":  "0.1",
		"zero_month_fee": "5",
		"groups": []map[string]any{
			{"group_no": 1, "from_kwh": "0", "to_kwh": "100", "monthly_fee": "1",
				"tiers": []map[string]any{{"tier_no": 1, "from_kwh": "0", "to_kwh": nil, "rate_per_kwh": "1"}}},
			{"group_no": 2, "from_kwh": "100", "to_kwh": nil, "monthly_fee": "10",
				"tiers": []map[string]any{{"tier_no": 1, "from_kwh": "0", "to_kwh": nil, "rate_per_kwh": "2"}}},
		},
	}
	r = e.do(nil, "POST", "/v1/tariff-quote", map[string]any{"scheme": scheme, "kwh": []string{"0", "50", "200"}, "bills": []string{"56"}}, auth)
	e.want(r, 200, "quote unsaved rates")
	d := r.body["data"].(map[string]any)
	quotes := d["quotes"].([]any)
	wantCost := []string{"5", "56", "430"} // zero fee; 50 + 1 + 5 stamp; 400 + 10 + 20 stamp
	for i, q := range quotes {
		if got := q.(map[string]any)["cost"]; got != wantCost[i] {
			t.Errorf("quote %d cost = %v, want %s", i, got, wantCost[i])
		}
	}
	if kwh := d["bills"].([]any)[0].(map[string]any)["kwh"]; kwh != "50" {
		t.Errorf("kWh for a 56 bill = %v, want 50", kwh)
	}

	r = e.do(nil, "POST", "/v1/tariff-quote", map[string]any{"flat_rate": "2", "scheme_id": 1, "kwh": []string{"1"}}, auth)
	e.want(r, 422, "two tariffs at once")
	if fieldCode(r, "tariff") != "one_of" {
		t.Errorf("tariff code = %q, want one_of", fieldCode(r, "tariff"))
	}
}

func TestAdminNeedsPermission(t *testing.T) {
	e := newTestEnv(t)
	email, password := e.user()
	r := e.do(nil, "POST", "/v1/tokens/authentication", map[string]any{"email": email, "password": password}, nil)
	auth := map[string]string{"Authorization": "Bearer " + r.body["data"].(map[string]any)["token"].(string)}
	r = e.do(nil, "GET", "/v1/admin/stats", nil, auth)
	e.want(r, 403, "admin stats as a normal user")
	if code(r) != "not_permitted" {
		t.Errorf("code = %q, want not_permitted", code(r))
	}
	e.want(e.do(nil, "GET", "/v1/admin/stats", nil, nil), 401, "admin stats signed out")
}

func TestReadOnlyAccount(t *testing.T) {
	e := newTestEnv(t)
	email, password := e.user()
	r := e.do(nil, "POST", "/v1/tokens/authentication", map[string]any{"email": email, "password": password}, nil)
	e.want(r, 201, "sign in")
	auth := map[string]string{"Authorization": "Bearer " + r.body["data"].(map[string]any)["token"].(string)}

	// A project made before the account became read-only.
	r = e.do(nil, "POST", "/v1/projects", map[string]any{"title": "Demo roof", "site_type": "residential",
		"monthly_bill": "500", "flat_electricity_rate": "1.5"}, auth)
	e.want(r, 201, "create project while writable")
	path := fmt.Sprintf("/v1/projects/%d", int64(r.body["data"].(map[string]any)["id"].(float64)))

	if _, err := e.app.models.Users.DB.Exec(`UPDATE users SET read_only = true WHERE email = $1`, email); err != nil {
		t.Fatal(err)
	}

	r = e.do(nil, "GET", "/v1/users/me", nil, auth)
	e.want(r, 200, "read the account")
	if ro, _ := r.body["user"].(map[string]any)["read_only"].(bool); !ro {
		t.Errorf("users/me read_only = %v, want true", r.body["user"])
	}
	e.want(e.do(nil, "GET", path, nil, auth), 200, "read a project")
	for _, c := range []struct{ method, path string }{
		{"POST", "/v1/projects"},
		{"PATCH", path},
		{"DELETE", path},
	} {
		r = e.do(nil, c.method, c.path, map[string]any{"title": "Changed"}, auth)
		e.want(r, 403, c.method+" "+c.path+" as read-only")
		if code(r) != "read_only_account" {
			t.Errorf("%s %s: code = %q, want read_only_account", c.method, c.path, code(r))
		}
	}
	e.want(e.do(nil, "DELETE", "/v1/tokens/authentication", nil, auth), 200, "sign out as read-only")
}

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// client talks to the Renewable Buddy API. It paces requests to stay
// under the API's per-IP rate limit (4 rps by default) and retries 429s.
type client struct {
	base  string
	token string
	http  *http.Client
	gap   time.Duration
	last  time.Time
	// activateInDB, when set, activates new accounts directly in the
	// database instead of through the email in Mailpit (-mailpit none).
	activateInDB func(email string) error
}

func newClient(base string) *client {
	return &client{
		base: strings.TrimRight(base, "/"),
		http: &http.Client{Timeout: 30 * time.Second},
		gap:  280 * time.Millisecond,
	}
}

// do sends a request. body may be nil, raw []byte (sent as is) or a value
// to encode as JSON. If out is non-nil and the status is 2xx, the response
// is decoded into it. It returns the status and the raw response body.
func (c *client) do(method, path string, headers map[string]string, body, out any) (int, string, error) {
	var payload []byte
	switch b := body.(type) {
	case nil:
	case []byte:
		payload = b
	default:
		var err error
		if payload, err = json.Marshal(b); err != nil {
			return 0, "", err
		}
	}

	for attempt := 0; ; attempt++ {
		if wait := time.Until(c.last.Add(c.gap)); wait > 0 {
			time.Sleep(wait)
		}
		c.last = time.Now()

		req, err := http.NewRequest(method, c.base+path, bytes.NewReader(payload))
		if err != nil {
			return 0, "", err
		}
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if c.token != "" {
			req.Header.Set("Authorization", "Bearer "+c.token)
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		res, err := c.http.Do(req)
		if err != nil {
			return 0, "", err
		}
		raw, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil {
			return 0, "", err
		}
		if res.StatusCode == http.StatusTooManyRequests && attempt < 10 {
			time.Sleep(time.Second)
			continue
		}
		if out != nil && res.StatusCode >= 200 && res.StatusCode < 300 {
			if err := json.Unmarshal(raw, out); err != nil {
				return res.StatusCode, string(raw), fmt.Errorf("decoding %s %s: %w", method, path, err)
			}
		}
		return res.StatusCode, string(raw), nil
	}
}

// must sends a request that has to succeed with the given status.
func (c *client) must(want int, method, path string, body, out any) error {
	status, raw, err := c.do(method, path, nil, body, out)
	if err != nil {
		return err
	}
	if status != want {
		return fmt.Errorf("%s %s: status %d, want %d: %s", method, path, status, want, strings.TrimSpace(raw))
	}
	return nil
}

// ---------------------------------------------------------------- types

// money is a decimal the API sends as a JSON string.
type money float64

func (m *money) UnmarshalJSON(b []byte) error {
	f, err := strconv.ParseFloat(strings.Trim(string(b), `"`), 64)
	*m = money(f)
	return err
}

func (m *money) ptr() *float64 {
	if m == nil {
		return nil
	}
	f := float64(*m)
	return &f
}

type project struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
}

type device struct {
	ID         int64      `json:"id"`
	DeviceUID  string     `json:"device_uid"`
	IsActive   bool       `json:"is_active"`
	LastSeenAt *time.Time `json:"last_seen_at"`
	Capacity   *float64   `json:"battery_capacity_kwh"`
}

type point struct {
	Bucket  time.Time `json:"bucket"`
	PV      *float64  `json:"pv_watts"`
	Load    *float64  `json:"load_watts"`
	Grid    *float64  `json:"grid_watts"`
	SOC     *float64  `json:"battery_soc_pct"`
	Samples int64     `json:"samples"`
}

type latestReading struct {
	DeviceID int64 `json:"device_id"`
	reading
	Stored *float64 `json:"battery_stored_kwh"`
}

type savingsMonth struct {
	Month       string   `json:"month"`
	Hours       int64    `json:"hours_with_data"`
	PV          *float64 `json:"pv_kwh"`
	Load        *float64 `json:"load_kwh"`
	Import      *float64 `json:"grid_import_kwh"`
	Export      *float64 `json:"grid_export_kwh"`
	CostWithout *money   `json:"cost_without_solar"`
	CostWith    *money   `json:"cost_with_solar"`
	Savings     *money   `json:"savings"`
}

type savingsReport struct {
	Currency string         `json:"currency"`
	Tariff   map[string]any `json:"tariff"`
	Months   []savingsMonth `json:"months"`
	Total    savingsMonth   `json:"total"`
	Warning  string         `json:"warning"`
}

type tariffScheme struct {
	ID    int64            `json:"id"`
	Title string           `json:"title"`
	Tiers []map[string]any `json:"tiers"`
}

// ---------------------------------------------------------------- account

var tokenPattern = regexp.MustCompile(`token=([A-Z0-9]{26})`)

// signIn signs in, creating and activating the account first when it
// doesn't exist yet. Activation reads the email from Mailpit.
func (c *client) signIn(email, password, mailpit string) error {
	login := func() (int, error) {
		var out struct {
			Data struct {
				Token string `json:"token"`
			} `json:"data"`
		}
		status, _, err := c.do("POST", "/tokens/authentication", nil,
			map[string]string{"email": email, "password": password}, &out)
		if status == http.StatusCreated {
			c.token = out.Data.Token
		}
		return status, err
	}

	status, err := login()
	if err != nil {
		return err
	}
	if status == http.StatusUnauthorized {
		created, raw, err := c.do("POST", "/users", nil,
			map[string]string{"name": accountName(email), "email": email, "password": password}, nil)
		if err != nil {
			return err
		}
		if created != http.StatusAccepted {
			return fmt.Errorf("signing in as %s failed, and creating the account returned %d: %s"+
				" (wrong -password for an existing account?)", email, created, strings.TrimSpace(raw))
		}
		if err := c.activate(email, mailpit, time.Time{}); err != nil {
			return err
		}
		if status, err = login(); err != nil {
			return err
		}
	}
	if status != http.StatusCreated {
		return fmt.Errorf("signing in as %s: status %d", email, status)
	}

	var me struct {
		User struct {
			Activated bool `json:"activated"`
		} `json:"user"`
	}
	if err := c.must(200, "GET", "/users/me", nil, &me); err != nil {
		return err
	}
	if !me.User.Activated {
		sent := time.Now().Add(-2 * time.Second)
		if err := c.must(202, "POST", "/tokens/activation", map[string]string{"email": email}, nil); err != nil {
			return err
		}
		return c.activate(email, mailpit, sent)
	}
	return nil
}

// activate finds the newest activation email for email in Mailpit (sent
// after since) and submits its token.
func (c *client) activate(email, mailpit string, since time.Time) error {
	if mailpit == "none" {
		if c.activateInDB == nil {
			return fmt.Errorf("-mailpit none needs the database (-db) to activate %s", email)
		}
		return c.activateInDB(email)
	}
	if mailpit == "" {
		return errors.New("the account needs activating but -mailpit is empty")
	}
	mp := &http.Client{Timeout: 10 * time.Second}
	getJSON := func(u string, out any) error {
		res, err := mp.Get(u)
		if err != nil {
			return fmt.Errorf("reading Mailpit (%s): %w", mailpit, err)
		}
		defer res.Body.Close()
		return json.NewDecoder(res.Body).Decode(out)
	}

	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		var search struct {
			Messages []struct {
				ID      string    `json:"ID"`
				Created time.Time `json:"Created"`
			} `json:"messages"`
		}
		q := url.QueryEscape(`to:"` + email + `"`)
		if err := getJSON(strings.TrimRight(mailpit, "/")+"/api/v1/search?query="+q, &search); err != nil {
			return err
		}
		for _, m := range search.Messages { // newest first
			if m.Created.Before(since) {
				break
			}
			var msg struct {
				Text string `json:"Text"`
			}
			if err := getJSON(strings.TrimRight(mailpit, "/")+"/api/v1/message/"+m.ID, &msg); err != nil {
				return err
			}
			if match := tokenPattern.FindStringSubmatch(msg.Text); match != nil && strings.Contains(msg.Text, "activate") {
				return c.must(200, "PUT", "/users/activated", map[string]string{"token": match[1]}, nil)
			}
		}
		time.Sleep(time.Second)
	}
	return fmt.Errorf("no activation email for %s arrived in Mailpit", email)
}

// ---------------------------------------------------------------- resources

type projectOptions struct {
	flatRate  *float64
	schemeID  *int64
	systemKWp float64 // installed panels; 0 = the usual 4 kWp
}

func (c *client) createProject(title string, opt projectOptions) (project, error) {
	body := map[string]any{
		"title": title, "site_type": "residential", "monthly_bill": "900",
		"latitude": siteLat, "longitude": siteLon,
	}
	kwp := opt.systemKWp
	if kwp == 0 {
		kwp = batterySite.KWp
	}
	body["system_kwp"] = strconv.FormatFloat(kwp, 'f', -1, 64)
	if opt.flatRate != nil {
		body["flat_electricity_rate"] = strconv.FormatFloat(*opt.flatRate, 'f', -1, 64)
	}
	if opt.schemeID != nil {
		body["tariff_scheme_id"] = *opt.schemeID
	}
	var out struct {
		Data project `json:"data"`
	}
	err := c.must(201, "POST", "/projects", body, &out)
	return out.Data, err
}

func (c *client) projects() ([]project, error) {
	var out struct {
		Data []project `json:"data"`
	}
	err := c.must(200, "GET", "/projects?page_size=100", nil, &out)
	return out.Data, err
}

func (c *client) deleteProject(id int64) error {
	return c.must(200, "DELETE", fmt.Sprintf("/projects/%d", id), nil, nil)
}

// createDevice registers a device and returns it with its key.
func (c *client) createDevice(projectID int64, uid, name string) (device, string, error) {
	var out struct {
		Data   device `json:"data"`
		APIKey string `json:"api_key"`
	}
	err := c.must(201, "POST", fmt.Sprintf("/projects/%d/devices", projectID),
		map[string]string{"device_uid": uid, "name": name}, &out)
	return out.Data, out.APIKey, err
}

func (c *client) devices(projectID int64) ([]device, error) {
	var out struct {
		Data []device `json:"data"`
	}
	err := c.must(200, "GET", fmt.Sprintf("/projects/%d/devices", projectID), nil, &out)
	return out.Data, err
}

// upload sends readings as one request with a device key.
func (c *client) upload(key string, body any) (status int, stored, skipped int64, raw string, err error) {
	headers := map[string]string{}
	if key != "" {
		headers["X-Device-Key"] = key
	}
	var out struct {
		Stored  int64 `json:"stored"`
		Skipped int64 `json:"skipped"`
	}
	status, raw, err = c.do("POST", "/telemetry", headers, body, &out)
	return status, out.Stored, out.Skipped, raw, err
}

func (c *client) series(projectID int64, resolution string, from, to time.Time) ([]point, error) {
	var out struct {
		Data []point `json:"data"`
	}
	path := fmt.Sprintf("/projects/%d/telemetry?resolution=%s&from=%s&to=%s", projectID, resolution,
		url.QueryEscape(from.UTC().Format(time.RFC3339)), url.QueryEscape(to.UTC().Format(time.RFC3339)))
	err := c.must(200, "GET", path, nil, &out)
	return out.Data, err
}

func (c *client) latest(projectID int64) ([]latestReading, error) {
	var out struct {
		Data []latestReading `json:"data"`
	}
	err := c.must(200, "GET", fmt.Sprintf("/projects/%d/telemetry/latest", projectID), nil, &out)
	return out.Data, err
}

func (c *client) savings(projectID int64, from, to string, tz *time.Location) (savingsReport, error) {
	var out struct {
		Data savingsReport `json:"data"`
	}
	path := fmt.Sprintf("/projects/%d/savings?from=%s&to=%s&tz=%s", projectID, from, to, url.QueryEscape(tz.String()))
	err := c.must(200, "GET", path, nil, &out)
	return out.Data, err
}

func (c *client) tariffSchemes() ([]tariffScheme, error) {
	var out struct {
		Data []tariffScheme `json:"data"`
	}
	err := c.must(200, "GET", "/tariff-schemes", nil, &out)
	return out.Data, err
}

// accountName is the display name for an account the simulator creates.
func accountName(email string) string {
	if email == demoEmail {
		return "Demo User"
	}
	return "Device Simulator"
}

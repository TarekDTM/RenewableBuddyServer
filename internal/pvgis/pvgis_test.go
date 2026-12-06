package pvgis

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

// testdata/cairo.json is a real PVcalc response for 30.04, 31.24.
func TestFetchParsesRealResponse(t *testing.T) {
	body, err := os.ReadFile("testdata/cairo.json")
	if err != nil {
		t.Fatal(err)
	}
	var query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/PVcalc" {
			t.Errorf("path %q", r.URL.Path)
		}
		query = r.URL.RawQuery
		w.Write(body)
	}))
	defer srv.Close()

	e, err := New(srv.URL).Fetch(context.Background(), 30.04, 31.24)
	if err != nil {
		t.Fatal(err)
	}
	want := "lat=30.04&lon=31.24&loss=14&optimalangles=1&outputformat=json&peakpower=1"
	if query != want {
		t.Errorf("query %q, want %q", query, want)
	}
	if e.AnnualKWhPerKWp != 1819.73 || e.DailyKWhPerKWp != 4.99 || e.PeakSunHours != 6.58 {
		t.Errorf("totals: %+v", e)
	}
	if e.SlopeDeg != 28 || e.AzimuthDeg != 3 || e.SystemLossPct != 14 {
		t.Errorf("mounting: slope %v azimuth %v loss %v", e.SlopeDeg, e.AzimuthDeg, e.SystemLossPct)
	}
	if len(e.Months) != 12 || e.Months[0].Month != 1 || e.Months[0].DailyKWhPerKWp != 4.19 ||
		e.Months[11].DailyKWhPerKWp != 4.15 || e.Months[7].DailyKWhPerKWp != 5.42 {
		t.Errorf("months: %+v", e.Months)
	}
	if e.Source != "PVGIS 5.3, PVGIS-SARAH3 satellite data 2005–2023" {
		t.Errorf("source %q", e.Source)
	}
}

func TestFetchLocationRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"message":"Location over the sea. Please, select another location","status":400}`))
	}))
	defer srv.Close()

	_, err := New(srv.URL).Fetch(context.Background(), 33.5, -40)
	var le *LocationError
	if !errors.As(err, &le) || le.Message != "Location over the sea. Please, select another location" {
		t.Fatalf("got %v", err)
	}
}

func TestFetchUnavailable(t *testing.T) {
	cases := map[string]http.HandlerFunc{
		"server error": func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusInternalServerError) },
		"bad 400":      func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusBadRequest) },
		"not json":     func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("<html>")) },
		"no months":    func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"outputs":{}}`)) },
	}
	for name, h := range cases {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(h)
			defer srv.Close()
			if _, err := New(srv.URL).Fetch(context.Background(), 30, 31); !errors.Is(err, ErrUnavailable) {
				t.Fatalf("got %v, want ErrUnavailable", err)
			}
		})
	}
}

func TestFetchUnreachable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	srv.Close() // nothing listening any more
	if _, err := New(srv.URL).Fetch(context.Background(), 30, 31); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("got %v, want ErrUnavailable", err)
	}
}

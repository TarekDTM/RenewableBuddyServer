package main

import (
	"net/http/httptest"
	"testing"
)

func TestClientIP(t *testing.T) {
	proxies, err := parseTrustedProxies("10.0.0.0/8, 127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name, remote, xff, realIP string
		want                      string
	}{
		{"direct client", "203.0.113.7:5000", "", "", "203.0.113.7"},
		{"spoofed header from untrusted peer is ignored", "203.0.113.7:5000", "1.2.3.4", "5.6.7.8", "203.0.113.7"},
		{"trusted proxy", "10.0.0.2:4000", "198.51.100.9", "", "198.51.100.9"},
		{"client prepends a fake hop", "10.0.0.2:4000", "1.2.3.4, 198.51.100.9", "", "198.51.100.9"},
		{"chain of trusted proxies", "127.0.0.1:4000", "198.51.100.9, 10.1.1.1", "", "198.51.100.9"},
		{"X-Real-IP from trusted proxy", "10.0.0.2:4000", "", "198.51.100.10", "198.51.100.10"},
		{"garbage header falls back to peer", "10.0.0.2:4000", "not-an-ip", "", "10.0.0.2"},
		{"IPv6 client", "[2001:db8::1]:5000", "", "", "2001:db8::1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/", nil)
			r.RemoteAddr = tt.remote
			if tt.xff != "" {
				r.Header.Set("X-Forwarded-For", tt.xff)
			}
			if tt.realIP != "" {
				r.Header.Set("X-Real-IP", tt.realIP)
			}
			if got := proxies.clientIP(r); got != tt.want {
				t.Errorf("got %s, want %s", got, tt.want)
			}
		})
	}

	none, _ := parseTrustedProxies("")
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "127.0.0.1:1"
	r.Header.Set("X-Forwarded-For", "9.9.9.9")
	if got := none.clientIP(r); got != "127.0.0.1" {
		t.Errorf("with no trusted proxies: got %s", got)
	}

	if _, err := parseTrustedProxies("10.0.0.0/8 nope"); err == nil {
		t.Error("expected an error for an invalid entry")
	}
}

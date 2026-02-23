package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

// TestLoginAndSessionFlow validates the complete login flow using a mock
// mykid.no server. It ensures:
// - Cookie jar propagates PHP session from login page to POST
// - MYKIDUID cookie is sent for all paths (not just /forside/*)
// - checkSession returns true after login (POST with CSRF)
// - doPost includes _csrf_token in form body
// - All AJAX endpoints use POST (mykid.no rejects GET with CSRF error)
func TestLoginAndSessionFlow(t *testing.T) {
	const (
		loginCSRF  = "login-csrf-abc123"
		appCSRF    = "app-csrf-xyz789"
		sessionID  = "mock-session-42"
		testPhone  = "12345678"
		testPass   = "testpass"
	)

	mux := http.NewServeMux()

	// Login page: returns CSRF input + sets PHP session cookie
	mux.HandleFunc("/nb/logg_inn", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "PHPSESSID", Value: "php123", Path: "/"})
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprintf(w, `<html><body><form><input name="_csrf_token" value="%s"></form></body></html>`, loginCSRF)
	})

	// Login POST: validates CSRF + credentials, returns MYKIDUID
	// NOTE: intentionally does NOT set Path on MYKIDUID cookie,
	// which triggers the default-path bug that this test guards against.
	mux.HandleFunc("/forside/forside/login", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			http.Error(w, "method not allowed", 405)
			return
		}
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", 400)
			return
		}
		if r.Form.Get("_csrf_token") != loginCSRF {
			t.Errorf("login missing CSRF: got %q", r.Form.Get("_csrf_token"))
			http.Error(w, "bad csrf", 403)
			return
		}
		if r.Form.Get("m") != testPhone || r.Form.Get("p") != testPass {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]string{"status": "error", "message": "bad credentials"})
			return
		}
		// No Path set — mimics real mykid.no behavior
		http.SetCookie(w, &http.Cookie{Name: "MYKIDUID", Value: sessionID})
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	})

	// Main page: returns CSRF meta tag (requires MYKIDUID)
	mux.HandleFunc("/foreldre", func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie("MYKIDUID")
		if err != nil || c.Value != sessionID {
			http.Redirect(w, r, "/nb/logg_inn", 302)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprintf(w, `<html><head><meta name="_csrf_token" content="%s"></head></html>`, appCSRF)
	})

	// AJAX endpoint (checkSession): requires POST + MYKIDUID + CSRF
	mux.HandleFunc("/_ajax/infobus/get_topics", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			w.WriteHeader(403)
			w.Write([]byte("CSRF Feil"))
			return
		}
		c, err := r.Cookie("MYKIDUID")
		if err != nil || c.Value != sessionID {
			w.WriteHeader(403)
			return
		}
		if err := r.ParseForm(); err != nil || r.Form.Get("_csrf_token") != appCSRF {
			w.WriteHeader(403)
			w.Write([]byte("CSRF Feil"))
			return
		}
		w.Write([]byte("[]"))
	})

	// AJAX POST endpoint: requires MYKIDUID + CSRF in form body
	mux.HandleFunc("/_ajax/calendar/fetch_calendar_week", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			w.WriteHeader(403)
			w.Write([]byte("CSRF Feil"))
			return
		}
		c, err := r.Cookie("MYKIDUID")
		if err != nil || c.Value != sessionID {
			w.WriteHeader(403)
			return
		}
		if err := r.ParseForm(); err != nil || r.Form.Get("_csrf_token") != appCSRF {
			w.WriteHeader(403)
			w.Write([]byte("CSRF Feil"))
			return
		}
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte(`<div class="weekplan_parents"><div class="weekday"><h4>Mandag 23.02.2026</h4></div></div>`))
	})

	// AJAX POST endpoint: requires MYKIDUID + CSRF in form body
	mux.HandleFunc("/_ajax/kindergarten/barnehage_show", func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie("MYKIDUID")
		if err != nil || c.Value != sessionID {
			w.WriteHeader(403)
			return
		}
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", 400)
			return
		}
		if r.Form.Get("_csrf_token") != appCSRF {
			t.Errorf("POST missing CSRF: got %q, want %q", r.Form.Get("_csrf_token"), appCSRF)
		}
		w.Write([]byte(`<span class="kid_name">TestBarn</span><div class="memberof">TestAvd</div>`))
	})

	ts := httptest.NewServer(mux)
	defer ts.Close()

	// Override env for NewMykidServer
	t.Setenv("MYKID_URL", ts.URL)
	t.Setenv("MYKID_PHONE", testPhone)
	t.Setenv("MYKID_PASSWORD", testPass)
	os.Unsetenv("MYKID_SESSION_COOKIE")

	ms, err := NewMykidServer()
	if err != nil {
		t.Fatalf("NewMykidServer: %v", err)
	}

	// Login
	if err := ms.ensureSession(); err != nil {
		t.Fatalf("ensureSession: %v", err)
	}

	if ms.sessionCookie != sessionID {
		t.Errorf("sessionCookie = %q, want %q", ms.sessionCookie, sessionID)
	}
	if ms.csrfToken != appCSRF {
		t.Errorf("csrfToken = %q, want %q", ms.csrfToken, appCSRF)
	}

	// checkSession must return true — proves POST+CSRF+MYKIDUID works for /_ajax/*
	if !ms.checkSession() {
		t.Fatal("checkSession returned false after login — POST with CSRF not working")
	}

	// doPost calendar: proves all AJAX endpoints work via POST
	data, err := ms.doPost("/_ajax/calendar/fetch_calendar_week", nil)
	if err != nil {
		t.Fatalf("doPost calendar failed: %v", err)
	}
	if len(data) == 0 {
		t.Error("doPost calendar returned empty data")
	}

	// doPost kindergarten: proves CSRF is included in form body
	data, err = ms.doPost("/_ajax/kindergarten/barnehage_show", nil)
	if err != nil {
		t.Fatalf("doPost kindergarten failed: %v", err)
	}
	if len(data) == 0 {
		t.Error("doPost returned empty data")
	}
}

// TestSessionReuse validates that checkSession prevents unnecessary re-login.
func TestSessionReuse(t *testing.T) {
	loginCount := 0

	mux := http.NewServeMux()
	mux.HandleFunc("/nb/logg_inn", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`<input name="_csrf_token" value="csrf1">`))
	})
	mux.HandleFunc("/forside/forside/login", func(w http.ResponseWriter, r *http.Request) {
		loginCount++
		http.SetCookie(w, &http.Cookie{Name: "MYKIDUID", Value: "sess1"})
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"status":"ok"}`))
	})
	mux.HandleFunc("/foreldre", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`<meta name="_csrf_token" content="appcsrf">`))
	})
	mux.HandleFunc("/_ajax/infobus/get_topics", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			w.WriteHeader(403)
			return
		}
		c, _ := r.Cookie("MYKIDUID")
		if c != nil && c.Value == "sess1" {
			w.Write([]byte("[]"))
			return
		}
		w.WriteHeader(403)
	})
	mux.HandleFunc("/_ajax/calendar/fetch_calendar_week", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			w.WriteHeader(403)
			return
		}
		w.Write([]byte(`<div class="weekplan_parents"></div>`))
	})

	ts := httptest.NewServer(mux)
	defer ts.Close()

	t.Setenv("MYKID_URL", ts.URL)
	t.Setenv("MYKID_PHONE", "12345678")
	t.Setenv("MYKID_PASSWORD", "pass")
	os.Unsetenv("MYKID_SESSION_COOKIE")

	ms, err := NewMykidServer()
	if err != nil {
		t.Fatal(err)
	}

	// First call: should login
	if _, err := ms.doPost("/_ajax/calendar/fetch_calendar_week", nil); err != nil {
		t.Fatalf("first doPost: %v", err)
	}
	if loginCount != 1 {
		t.Fatalf("expected 1 login, got %d", loginCount)
	}

	// Second call: should reuse session, not re-login
	if _, err := ms.doPost("/_ajax/calendar/fetch_calendar_week", nil); err != nil {
		t.Fatalf("second doPost: %v", err)
	}
	if loginCount != 1 {
		t.Errorf("expected 1 login (session reuse), got %d — checkSession failing to detect valid session", loginCount)
	}
}

// TestPreloadedSessionCookie validates that MYKID_SESSION_COOKIE env var
// is loaded into the jar with root path.
func TestPreloadedSessionCookie(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/_ajax/infobus/get_topics", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			w.WriteHeader(403)
			return
		}
		c, err := r.Cookie("MYKIDUID")
		if err != nil || c.Value != "preloaded-sess" {
			w.WriteHeader(403)
			return
		}
		w.Write([]byte("[]"))
	})
	mux.HandleFunc("/foreldre", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`<meta name="_csrf_token" content="csrf123">`))
	})

	ts := httptest.NewServer(mux)
	defer ts.Close()

	t.Setenv("MYKID_URL", ts.URL)
	t.Setenv("MYKID_PHONE", "12345678")
	t.Setenv("MYKID_PASSWORD", "pass")
	t.Setenv("MYKID_SESSION_COOKIE", "preloaded-sess")

	ms, err := NewMykidServer()
	if err != nil {
		t.Fatal(err)
	}

	// Need CSRF for checkSession (it sends POST with _csrf_token)
	ms.csrfToken = "csrf123"

	// checkSession should work with preloaded cookie
	if !ms.checkSession() {
		t.Error("checkSession failed with preloaded session cookie — jar not initialized from MYKID_SESSION_COOKIE")
	}
}

// TestAuthMiddleware validates the auth middleware allows health checks
// and rejects unauthenticated requests.
func TestAuthMiddleware(t *testing.T) {
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok"))
	})
	handler := authMiddleware("secret-token", inner)

	tests := []struct {
		name   string
		path   string
		auth   string
		status int
	}{
		{"health no auth", "/health", "", 200},
		{"no auth", "/sse", "", 401},
		{"bad token", "/sse", "Bearer wrong", 401},
		{"valid token", "/sse", "Bearer secret-token", 200},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", tt.path, nil)
			if tt.auth != "" {
				req.Header.Set("Authorization", tt.auth)
			}
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			if w.Code != tt.status {
				t.Errorf("status = %d, want %d", w.Code, tt.status)
			}
		})
	}
}

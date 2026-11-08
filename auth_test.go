package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// fakeMykid accepts session "good" and returns 302 to login for anything else.
type fakeMykid struct {
	logins, calls atomic.Int32
	loginOK       bool
	loginBody     string
}

func (f *fakeMykid) server(t *testing.T) *httptest.Server {
	mux := http.NewServeMux()
	authed := func(r *http.Request) bool {
		c, err := r.Cookie("MYKIDUID")
		return err == nil && c.Value == "good"
	}
	mux.HandleFunc("/nb/logg_inn", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`<input name="_csrf_token" value="l">`))
	})
	mux.HandleFunc("/forside/forside/login", func(w http.ResponseWriter, r *http.Request) {
		f.logins.Add(1)
		if !f.loginOK {
			w.Write([]byte(f.loginBody))
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "MYKIDUID", Value: "good"})
		w.Write([]byte(`{"status":"ok"}`))
	})
	mux.HandleFunc("/foreldre", func(w http.ResponseWriter, r *http.Request) {
		if !authed(r) {
			http.Redirect(w, r, "/nb/logg_inn", http.StatusFound)
			return
		}
		w.Write([]byte(`<meta name="_csrf_token" content="app">`))
	})
	mux.HandleFunc("/_ajax/x", func(w http.ResponseWriter, r *http.Request) {
		f.calls.Add(1)
		if !authed(r) {
			http.Redirect(w, r, "/nb/logg_inn", http.StatusFound)
			return
		}
		w.Write([]byte("ok"))
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts
}

func newTestServer(t *testing.T, url, cookie string) *MykidServer {
	t.Setenv("MYKID_URL", url)
	t.Setenv("MYKID_PHONE", "1")
	t.Setenv("MYKID_PASSWORD", "secret-pw")
	t.Setenv("MYKID_SESSION_COOKIE", cookie)
	t.Setenv("NTFY_TOPIC", "")
	ms, err := NewMykidServer()
	if err != nil {
		t.Fatal(err)
	}
	return ms
}

func TestSeededCookieReusedWithoutLogin(t *testing.T) {
	f := &fakeMykid{loginOK: true}
	ms := newTestServer(t, f.server(t).URL, "good")
	for i := 0; i < 2; i++ {
		if _, err := ms.doPost("/_ajax/x", nil); err != nil {
			t.Fatal(err)
		}
	}
	if n := f.logins.Load(); n != 0 {
		t.Errorf("logins = %d, want 0", n)
	}
	if n := f.calls.Load(); n != 2 {
		t.Errorf("upstream calls = %d, want 2 (no per-call session check)", n)
	}
}

func TestStaleSessionReloginOnce(t *testing.T) {
	f := &fakeMykid{loginOK: true}
	ms := newTestServer(t, f.server(t).URL, "good")
	if _, err := ms.doPost("/_ajax/x", nil); err != nil {
		t.Fatal(err)
	}
	ms.httpClient.Jar.SetCookies(mustURL(ms.mykidURL), []*http.Cookie{{Name: "MYKIDUID", Value: "expired", Path: "/"}})
	data, err := ms.doPost("/_ajax/x", nil)
	if err != nil || string(data) != "ok" {
		t.Fatalf("retry: %q %v", data, err)
	}
	if n := f.logins.Load(); n != 1 {
		t.Errorf("logins = %d, want 1", n)
	}
}

func TestSeededStaleCookieFallsBackToLogin(t *testing.T) {
	f := &fakeMykid{loginOK: true}
	ms := newTestServer(t, f.server(t).URL, "expired")
	if _, err := ms.doPost("/_ajax/x", nil); err != nil {
		t.Fatal(err)
	}
	if n := f.logins.Load(); n != 1 {
		t.Errorf("logins = %d, want 1", n)
	}
}

func TestFailedLoginBacksOffAndHidesBody(t *testing.T) {
	f := &fakeMykid{loginBody: "<html>secret-upstream-body</html>"}
	ms := newTestServer(t, f.server(t).URL, "")
	_, err := ms.doPost("/_ajax/x", nil)
	if err == nil || !strings.HasPrefix(err.Error(), "Innlogging mot MyKid feilet (prøver igjen om 15 min)") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "secret") {
		t.Errorf("error leaks upstream body or password: %v", err)
	}
	for i := 0; i < 3; i++ {
		if _, err := ms.doPost("/_ajax/x", nil); err == nil {
			t.Fatal("expected backoff error")
		}
	}
	if n := f.logins.Load(); n != 1 {
		t.Errorf("logins during backoff = %d, want 1", n)
	}
	if n := f.calls.Load(); n != 0 {
		t.Errorf("upstream calls during backoff = %d, want 0", n)
	}

	f.loginOK = true
	ms.loginFailedAt = time.Now().Add(-loginBackoff - time.Second)
	if _, err := ms.doPost("/_ajax/x", nil); err != nil {
		t.Fatalf("after backoff: %v", err)
	}
}

func mustURL(s string) *url.URL {
	u, _ := url.Parse(s)
	return u
}

package deezer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/greed/cadence/internal/httpx"
	"github.com/greed/cadence/internal/source"
)

const (
	testEmail = "dj@example.com"
	testPass  = "pa:ss,word"
)

func loginServer(t *testing.T, refuse bool) *int32 {
	t.Helper()
	var loginHits int32
	mux := http.NewServeMux()
	mux.HandleFunc("/gw", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("method") == "user.getArl" {
			if c, err := r.Cookie("sid"); err != nil || c.Value != "authed" {
				io.WriteString(w, `{"error":["not authenticated"]}`)
				return
			}
			io.WriteString(w, `{"error":[],"results":"GOOD"}`)
			return
		}
		arl := ""
		if c, err := r.Cookie("arl"); err == nil {
			arl = c.Value
		}
		uid, lt := 0, ""
		if arl == "GOOD" {
			uid, lt = 123, "lt"
		}
		if _, err := r.Cookie("sid"); err != nil {
			http.SetCookie(w, &http.Cookie{Name: "sid", Value: "s1", Path: "/"})
		}
		fmt.Fprintf(w, `{"error":[],"results":{"checkForm":"cf","USER":{"USER_ID":%d,"OPTIONS":{"license_token":%q}}}}`, uid, lt)
	})
	mux.HandleFunc("/auth", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&loginHits, 1)
		q := r.URL.Query()
		pw := md5hex(testPass)
		wantHash := md5hex(deezerAppID + testEmail + pw + deezerAppSecret)
		ok := !refuse && q.Get("app_id") == deezerAppID && q.Get("login") == testEmail &&
			q.Get("password") == pw && q.Get("hash") == wantHash
		if !ok {
			io.WriteString(w, `{"error":{"type":"DataException","message":"wrong credentials"}}`)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "sid", Value: "authed", Path: "/"})
		io.WriteString(w, `{"access_token":"tok","expire":0,"expires":0}`)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "sid", Value: "anon", Path: "/"})
		io.WriteString(w, "ok")
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	oldGW, oldAuth, oldHome := gwBase, userAuthURL, deezerHome
	gwBase, userAuthURL, deezerHome = srv.URL+"/gw", srv.URL+"/auth", srv.URL+"/"
	t.Cleanup(func() { gwBase, userAuthURL, deezerHome = oldGW, oldAuth, oldHome })
	return &loginHits
}

func loginDeezer(t *testing.T) *Deezer {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	client, err := httpx.New(Name, "", log)
	if err != nil {
		t.Fatal(err)
	}
	return &Deezer{http: client, now: time.Now, log: log.With("source", Name)}
}

func TestLoginMintsAnARLFromCredentials(t *testing.T) {
	loginServer(t, false)
	d := loginDeezer(t)
	arl, err := d.login(context.Background(), Login{Email: testEmail, Password: testPass})
	if err != nil {
		t.Fatalf("login failed: %v", err)
	}
	if arl != "GOOD" {
		t.Fatalf("arl = %q, want the freshly minted arl", arl)
	}
}

func TestLoginRefusedSurfacesAClearError(t *testing.T) {
	loginServer(t, true)
	d := loginDeezer(t)
	_, err := d.login(context.Background(), Login{Email: testEmail, Password: testPass})
	var f *source.Failure
	if !errors.As(err, &f) || f.Message != "login refused" || f.Cause != errLoginRefused.Error() {
		t.Fatalf("err = %v, want a clear login-refused failure", err)
	}
}

func TestLoginReturnsNoARLWhenTheGatewayResultIsEmpty(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/auth", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "sid", Value: "authed", Path: "/"})
		io.WriteString(w, `{"access_token":"tok"}`)
	})
	mux.HandleFunc("/gw", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"error":[],"results":""}`)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	oldGW, oldAuth, oldHome := gwBase, userAuthURL, deezerHome
	gwBase, userAuthURL, deezerHome = srv.URL+"/gw", srv.URL+"/auth", srv.URL+"/"
	t.Cleanup(func() { gwBase, userAuthURL, deezerHome = oldGW, oldAuth, oldHome })

	d := loginDeezer(t)
	_, err := d.login(context.Background(), Login{Email: testEmail, Password: testPass})
	var f *source.Failure
	if !errors.As(err, &f) || f.Cause != errLoginNoARL.Error() {
		t.Fatalf("err = %v, want a login-returned-no-arl failure", err)
	}
}

func TestLoginScrubsCredentialsFromTransportErrors(t *testing.T) {
	home := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "ok")
	}))
	t.Cleanup(home.Close)
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := dead.URL
	dead.Close()

	oldAuth, oldHome := userAuthURL, deezerHome
	userAuthURL, deezerHome = deadURL+"/auth", home.URL+"/"
	t.Cleanup(func() { userAuthURL, deezerHome = oldAuth, oldHome })

	d := loginDeezer(t)
	_, err := d.login(context.Background(), Login{Email: testEmail, Password: testPass})
	if err == nil {
		t.Fatal("want a transport error when the login endpoint is unreachable")
	}
	if msg := err.Error(); strings.Contains(msg, testEmail) || strings.Contains(msg, md5hex(testPass)) {
		t.Fatalf("login error leaked a credential: %q", msg)
	}
}

func TestARejectedAccountWithCredentialsSelfHeals(t *testing.T) {
	loginServer(t, false)
	d := loginDeezer(t)
	a := &account{number: 1, login: &Login{Email: testEmail, Password: testPass}}
	s, err := d.session(context.Background(), a)
	if err != nil {
		t.Fatalf("session failed to self-heal: %v", err)
	}
	if s.licenseToken != "lt" {
		t.Fatalf("licenseToken = %q, want the one from the fresh session", s.licenseToken)
	}
	if a.currentARL() != "GOOD" {
		t.Fatalf("account arl = %q, want the freshly minted one", a.currentARL())
	}
}

func TestRefreshBacksOffBeforeTryingToLoginAgain(t *testing.T) {
	hits := loginServer(t, true)
	d := loginDeezer(t)
	now := time.Unix(1000, 0)
	d.now = func() time.Time { return now }
	a := &account{number: 1, login: &Login{Email: testEmail, Password: testPass}}

	a.mu.Lock()
	if d.refreshLocked(context.Background(), a) {
		t.Fatal("a refused login must report failure")
	}
	if d.refreshLocked(context.Background(), a) {
		t.Fatal("a second attempt inside the backoff window must not report success")
	}
	a.mu.Unlock()
	if got := atomic.LoadInt32(hits); got != 1 {
		t.Fatalf("login was attempted %d times, want 1 inside the backoff window", got)
	}

	now = now.Add(refreshInterval)
	a.mu.Lock()
	d.refreshLocked(context.Background(), a)
	a.mu.Unlock()
	if got := atomic.LoadInt32(hits); got != 2 {
		t.Fatalf("login was attempted %d times, want another after the backoff expired", got)
	}
}

func TestSetARLsReplacesStaticAccountsButKeepsLogins(t *testing.T) {
	p := newAccountPool([]string{"old"}, RotationFailover)
	p.addLogins([]Login{{Email: testEmail, Password: testPass}})
	if n, ok := p.setARLs([]string{"fresh", "second"}); !ok || n != 2 {
		t.Fatalf("setARLs added %d ok=%v, want 2 true", n, ok)
	}
	if len(p.accounts) != 3 {
		t.Fatalf("pool has %d accounts, want two ARLs plus the login", len(p.accounts))
	}
	logins, arls := 0, map[string]bool{}
	for _, a := range p.accounts {
		if a.login != nil {
			logins++
		} else {
			arls[a.currentARL()] = true
		}
	}
	if logins != 1 || arls["old"] || !arls["fresh"] || !arls["second"] {
		t.Fatalf("want the login kept and the old ARL replaced, got logins=%d arls=%v", logins, arls)
	}
}

func TestSetARLsRefusesToEmptyThePool(t *testing.T) {
	p := newAccountPool([]string{"a"}, RotationFailover)
	if n, ok := p.setARLs(nil); ok || n != 0 {
		t.Fatalf("setARLs(nil) on a login-less pool must refuse, got n=%d ok=%v", n, ok)
	}
	if len(p.accounts) != 1 || p.accounts[0].currentARL() != "a" {
		t.Fatal("a refused setARLs must leave the pool unchanged")
	}
	p.addLogins([]Login{{Email: testEmail, Password: testPass}})
	if _, ok := p.setARLs(nil); !ok {
		t.Fatal("clearing static ARLs is allowed when a login account remains")
	}
	if len(p.accounts) != 1 || p.accounts[0].login == nil {
		t.Fatal("the login account must survive clearing the static ARLs")
	}
}

func TestAnAccountNeverPrintsItsPassword(t *testing.T) {
	a := &account{number: 1, login: &Login{Email: testEmail, Password: "CANARY-PW-LEAK"}}
	a.setARL("CANARY-ARL-LEAK")
	for _, s := range []string{fmt.Sprint(a), fmt.Sprintf("%v", a), fmt.Sprintf("%+v", a), a.String()} {
		if strings.Contains(s, "CANARY") {
			t.Fatalf("formatted account leaked a secret: %q", s)
		}
	}
}

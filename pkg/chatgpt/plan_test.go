// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package chatgpt

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

type testTransport func(*http.Request) (*http.Response, error)

func (f testTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// CFG-45c, CFG-45d. Keep the production endpoint checks and route the
// package's HTTP traffic to a local server only after authorization.
func planServer(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	t.Setenv("LOCALAPPDATA", t.TempDir())
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	target, _ := url.Parse(srv.URL)
	old := client
	t.Cleanup(func() { client = old })
	c := *old
	c.Transport = testTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "auth.openai.com" && r.URL.Host != "api.openai.com" {
			return nil, errors.New("unexpected remote host")
		}
		local := r.Clone(r.Context())
		local.URL.Host, local.URL.Scheme = target.Host, target.Scheme
		return srv.Client().Transport.RoundTrip(local)
	})
	client = &c
}

// CFG-45c: exercise the browser callback, PKCE exchange and ID token
// verification together, without contacting OpenAI or using a real grant.
func TestPlanLogin(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	enc := base64.RawURLEncoding.EncodeToString
	for _, mode := range []string{"success", "wrong nonce", "keys unavailable"} {
		t.Run(mode, func(t *testing.T) {
			request := make(chan url.Values, 1)
			planServer(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/.well-known/jwks.json":
					if mode == "keys unavailable" {
						w.WriteHeader(503)
						return
					}
					json.NewEncoder(w).Encode(map[string]any{"keys": []any{map[string]string{
						"kty": "RSA", "kid": "test", "alg": "RS256", "use": "sig", "n": enc(key.N.Bytes()), "e": enc(big.NewInt(int64(key.E)).Bytes()),
					}}})
				case "/api/accounts/oauth/token":
					q := <-request
					hash := sha256.Sum256([]byte(r.FormValue("code_verifier")))
					if r.Method != "POST" || r.FormValue("grant_type") != "authorization_code" || r.FormValue("client_id") != "issued" || r.FormValue("code") != "example" || r.FormValue("redirect_uri") != q.Get("redirect_uri") || enc(hash[:]) != q.Get("code_challenge") {
						t.Error("bad PKCE exchange")
					}
					nonce := q.Get("nonce")
					if mode == "wrong nonce" {
						nonce = "wrong"
					}
					id := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
						"iss": issuer, "aud": "issued", "sub": "test-user", "email": "test@example.invalid", "nonce": nonce, "exp": time.Now().Add(time.Hour).Unix(),
					})
					id.Header["kid"] = "test"
					signed, err := id.SignedString(key)
					if err != nil {
						t.Error(err)
						w.WriteHeader(500)
						return
					}
					json.NewEncoder(w).Encode(map[string]any{"id_token": signed, "access_token": "access", "refresh_token": "refresh", "token_type": "Bearer", "expires_in": 3600, "scope": scope})
				case "/api/accounts/oauth/revoke":
					if r.Method != "POST" || r.FormValue("client_id") != "issued" || r.FormValue("token") != "refresh" || r.FormValue("token_type_hint") != "refresh_token" {
						t.Error("incorrect revocation")
					}
				default:
					t.Errorf("unexpected endpoint %s", r.URL.Path)
					w.WriteHeader(404)
				}
			})
			err := Login(t.Context(), func(raw string) error {
				u, err := url.Parse(raw)
				if err != nil {
					return err
				}
				q := u.Query()
				request <- q
				callback := q.Get("redirect_uri") + "?" + url.Values{"state": {q.Get("state")}, "code": {"example"}, "client_id": {"issued"}}.Encode()
				res, err := http.Get(callback)
				if err != nil {
					return err
				}
				res.Body.Close()
				if res.StatusCode != 200 {
					return errors.New("callback failed")
				}
				return nil
			})
			email, ok := Status()
			if mode != "success" {
				if err == nil || ok {
					t.Fatal("accepted unverified credentials")
				}
				return
			}
			if err != nil || !ok || email != "test@example.invalid" {
				t.Fatalf("login failed: %v", err)
			}
			if err := Disconnect(t.Context()); err != nil {
				t.Fatal(err)
			}
			a, err := load()
			if err != nil || a.Host == "" || a.Access != "" || a.Refresh != "" || a.Email != "" || a.Subject != "" {
				t.Fatal("sign-out did not clear the account")
			}
		})
	}
}

func TestLoginTimeout(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	err := Login(ctx, func(string) error {
		if Disconnect(t.Context()) == nil || Login(t.Context(), nil) == nil {
			t.Fatal("concurrent sign-in allowed")
		}
		return nil
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	browserErr := errors.New("could not open browser")
	if err := Login(t.Context(), func(string) error { return browserErr }); !errors.Is(err, browserErr) {
		t.Fatal(err)
	}
}

func TestPlanSession(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	old := client
	t.Cleanup(func() { client = old })
	refreshes, revocations := 0, 0
	client = &http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
		var body string
		switch r.URL.String() {
		case issuer + "/api/accounts/oauth/token":
			refreshes++
			if r.FormValue("grant_type") != "refresh_token" || r.FormValue("refresh_token") != "old" || r.FormValue("resource") != Base {
				t.Fatal("incorrect refresh request")
			}
			body = `{"access_token":"new","refresh_token":"rotated","token_type":"Bearer","expires_in":3600}`
		case Base + "/models":
			if r.Header.Get("Authorization") != "Bearer new" {
				t.Fatal("stale session")
			}
			body = `{"models":[{"slug":"second","visibility":"list"},{"slug":"hidden","visibility":"hide"},{"slug":"first","visibility":"list"}]}`
		case issuer + "/api/accounts/oauth/revoke":
			revocations++
			if r.FormValue("token") != "rotated" {
				t.Fatal("stale refresh token")
			}
		default:
			t.Fatal("unexpected endpoint")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	if err := save(account{Client: "test", Refresh: "old", Access: "expired", Email: "fake@example.invalid", Scope: scope}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		models, err := Models(t.Context())
		if err != nil || strings.Join(models, ",") != "second,first" {
			t.Fatalf("models %v err %v", models, err)
		}
	}
	if email, ok := Status(); !ok || email != "fake@example.invalid" || refreshes != 1 {
		t.Fatal("refresh failed")
	}
	if err := Disconnect(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, ok := Status(); ok || revocations != 1 {
		t.Fatal("disconnect failed")
	}
	if _, err := Models(t.Context()); err == nil {
		t.Fatal("disconnected session still authenticated")
	}
}

func TestLoginDeclined(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	err := Login(t.Context(), func(raw string) error {
		u, err := url.Parse(raw)
		if err != nil {
			return err
		}
		q := u.Query()
		if u.Host != "auth.openai.com" || q.Get("client_id") != registration || q.Get("state") == "" || q.Get("nonce") == "" || q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" {
			t.Fatal("invalid registration parameters")
		}
		callback, err := url.Parse(q.Get("redirect_uri"))
		if err != nil || callback.Hostname() != "127.0.0.1" || callback.Path != "/auth/callback" {
			t.Fatal("invalid callback URL")
		}
		for _, tc := range []struct {
			state string
			want  int
		}{{"wrong", http.StatusNotFound}, {q.Get("state"), http.StatusOK}} {
			callback.RawQuery = url.Values{"state": {tc.state}, "error": {"access_denied"}}.Encode()
			res, err := client.Get(callback.String())
			if err != nil {
				return err
			}
			res.Body.Close()
			if res.StatusCode != tc.want {
				t.Fatalf("unexpected callback status %d", res.StatusCode)
			}
		}
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "declined") {
		t.Fatalf("expected denial, got %v", err)
	}
	if _, ok := Status(); ok {
		t.Fatal("declined login stored a session")
	}
}

func TestCallback(t *testing.T) {
	q := url.Values{"state": {"valid"}, "code": {"example"}, "client_id": {"issued"}}
	if _, err := validate(q, "valid", ""); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ state, client string }{{"bad", ""}, {"valid", "other"}} {
		if _, err := validate(q, test.state, test.client); err == nil {
			t.Fatal("accepted invalid callback")
		}
	}
	q.Del("client_id")
	if _, err := validate(q, "valid", ""); err == nil {
		t.Fatal("no registration")
	}
	if _, err := validate(q, "valid", "issued"); err != nil {
		t.Fatal(err)
	}
	q.Set("error", "access_denied")
	if _, err := validate(q, "valid", "issued"); err == nil {
		t.Fatal("ignored denial")
	}
}

// CFG-45d: a failed or filtered catalog must never select a default.
func TestPlanModelFacts(t *testing.T) {
	clearCatalog()
	t.Cleanup(clearCatalog)
	planServer(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"models":[
			{"slug":"astra","visibility":"list","context_window":272000,"max_context_window":872000,"input_modalities":["text","image"],"supported_reasoning_levels":[{"effort":"high"}],"supports_parallel_tool_calls":true,"supports_search_tool":false},
			{"slug":"astra","visibility":"list"},
			{"slug":"sol","visibility":"list","context_window":500000},
			{"slug":"hidden","visibility":"hide","context_window":999999},
			{"slug":" ","visibility":"list"}]}`)
	})
	if err := save(account{Access: "test", Expires: float64(time.Now().Add(time.Hour).Unix())}); err != nil {
		t.Fatal(err)
	}
	Prime(t.Context())
	Prime(t.Context())
	m := Lookup("astra")
	if m.ContextWindow != 272000 || m.MaxContextWindow != 872000 || len(m.InputModalities) != 2 || len(m.Reasoning) != 1 || m.Reasoning[0].Effort != "high" || m.Parallel == nil || !*m.Parallel || m.Search == nil || *m.Search {
		t.Fatalf("incomplete metadata: %+v", m)
	}
	if Lookup("sol").ContextWindow != 500000 || Lookup("hidden").ContextWindow != 0 {
		t.Fatal("model metadata leaked across entries")
	}
	ids, err := Models(t.Context())
	if err != nil || strings.Join(ids, ",") != "astra,sol" {
		t.Fatalf("unexpected models %v %v", ids, err)
	}
	if err := Disconnect(t.Context()); err != nil {
		t.Fatal(err)
	}
	Prime(t.Context())
	if Lookup("astra").ContextWindow != 0 {
		t.Fatal("catalog survived disconnect")
	}
}

func TestModelCatalog(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     int
		body, want string
	}{
		{"visible only", 200, `{"models":[{"slug":"z","visibility":"list"},{"slug":"a","visibility":"hide"},{"visibility":"list"},{"slug":"b","visibility":"list"}]}`, "z,b"},
		{"denied", 403, "", ""},
		{"malformed", 200, "{", ""},
		{"empty", 200, `{"models":[]}`, ""},
		{"hidden", 200, `{"models":[{"slug":"internal","visibility":"hide"}]}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			planServer(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer test" {
					t.Error("invalid model list request")
				}
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			})
			if err := save(account{Access: "test", Expires: float64(time.Now().Add(time.Hour).Unix())}); err != nil {
				t.Fatal(err)
			}
			models, err := Models(t.Context())
			if (err != nil) != (tc.want == "") || strings.Join(models, ",") != tc.want {
				t.Fatalf("models %v error %v", models, err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if _, err := Models(ctx); !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		})
	}
}

// CFG-45c: reject partial grants without overwriting the saved session.
func TestPlanRefreshFailures(t *testing.T) {
	const prefix = `{"access_token":"replacement","token_type":"Bearer","expires_in":3600,"scope":"`
	for _, tc := range []struct {
		name         string
		status       int
		body, reason string
	}{
		{"rejected", 401, "", "HTTP 401"},
		{"malformed", 200, "{", "invalid ChatGPT token"},
		{"no invoke", 200, prefix + `chatgpt.tokens.use.direct"}`, "not granted"},
		{"no sharing", 200, prefix + `resource.invoke"}`, "not granted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			planServer(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			})
			a := account{Access: "expired", Refresh: "old", Scope: scope}
			if err := save(a); err != nil {
				t.Fatal(err)
			}
			r, _ := http.NewRequest("GET", Base+"/models", nil)
			if err := Authorize(r); err == nil || !strings.Contains(err.Error(), tc.reason) || r.Header.Get("Authorization") != "" {
				t.Fatalf("refresh result %v", err)
			}
			if tc.status == 401 && Disconnect(t.Context()) == nil {
				t.Fatal("ignored failed revocation")
			}
			got, err := load()
			if err != nil || got != a {
				t.Fatal("lost saved session")
			}
		})
	}
}

func TestNoConfigDirectory(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		t.Skip("platform config directory lookup differs")
	}
	for _, name := range []string{"LOCALAPPDATA", "APPDATA", "HOME", "USERPROFILE", "XDG_CONFIG_HOME"} {
		t.Setenv(name, "")
	}
	if _, err := load(); err == nil {
		t.Fatal("read a session without a config directory")
	}
	if err := save(account{}); err == nil {
		t.Fatal("saved a session without a config directory")
	}
}

func assertSaveGuardRefused(t *testing.T, contextLabel string) {
	t.Helper()
	err := save(account{Access: "never-written"})
	if err == nil || !strings.Contains(err.Error(), "refusing to write real user config") {
		t.Fatalf("expected test write guard error (%s), got %v", contextLabel, err)
	}
}

func TestSaveRefusesRealPlanDirInTests(t *testing.T) {
	t.Run("startup candidate dirs and empty LOCALAPPDATA fallback", func(t *testing.T) {
		if len(realPlanDirs) == 0 {
			t.Skip("no startup plan directory")
		}
		for _, dir := range realPlanDirs {
			t.Setenv("LOCALAPPDATA", filepath.Dir(dir))
			assertSaveGuardRefused(t, dir)
		}
		if _, err := os.UserConfigDir(); err == nil {
			t.Setenv("LOCALAPPDATA", "")
			assertSaveGuardRefused(t, "UserConfigDir fallback")
		}
	})

	t.Run("distinct LOCALAPPDATA and UserConfigDir both guarded on fallback", func(t *testing.T) {
		fakeHome := t.TempDir()
		fakeLocal := t.TempDir()
		t.Setenv("HOME", fakeHome)
		t.Setenv("USERPROFILE", fakeHome)
		t.Setenv("APPDATA", filepath.Join(fakeHome, "AppData", "Roaming"))
		t.Setenv("XDG_CONFIG_HOME", filepath.Join(fakeHome, ".config"))

		userCfg, err := os.UserConfigDir()
		if err != nil {
			t.Fatalf("os.UserConfigDir: %v", err)
		}
		if dedup := collectPlanDirs(fakeLocal, fakeLocal); len(dedup) != 1 {
			t.Fatalf("expected duplicate candidates to collapse to 1, got %v", dedup)
		}
		dirs := collectPlanDirs(userCfg, fakeLocal)
		if len(dirs) != 2 {
			t.Fatalf("expected 2 distinct plan dirs, got %v", dirs)
		}

		saved := realPlanDirs
		realPlanDirs = dirs
		t.Cleanup(func() { realPlanDirs = saved })

		t.Setenv("LOCALAPPDATA", fakeLocal)
		assertSaveGuardRefused(t, "LOCALAPPDATA")

		// Clearing LOCALAPPDATA falls back to os.UserConfigDir() (APPDATA on Windows).
		t.Setenv("LOCALAPPDATA", "")
		assertSaveGuardRefused(t, "UserConfigDir fallback")
		if _, statErr := os.Stat(filepath.Join(userCfg, "BlitzPlan", "session.bin")); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("fallback session file must not be created, stat err=%v", statErr)
		}
	})
}

// CFG-45c: a redirect must not forward a refresh token, including to a
// different path at the same origin. Failed renewals preserve the grant.
func TestRefreshRedirectAndCancellation(t *testing.T) {
	planServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/accounts/oauth/token" {
			t.Error("followed token redirect")
		}
		http.Redirect(w, r, "/unexpected", http.StatusTemporaryRedirect)
	})
	if err := save(account{Refresh: "stored"}); err != nil {
		t.Fatal(err)
	}
	r, _ := http.NewRequest("GET", Base+"/models", nil)
	if err := Authorize(r); err == nil || !strings.Contains(err.Error(), "HTTP 307") {
		t.Fatalf("redirect result %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Authorize(r.WithContext(ctx)); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled refresh result %v", err)
	}
	if a, err := load(); err != nil || a.Refresh != "stored" || r.Header.Get("Authorization") != "" {
		t.Fatal("failed refresh changed credentials")
	}
}

func TestUnavailableSession(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	if err := save(account{Access: "expired", Expires: 1}); err != nil {
		t.Fatal(err)
	}
	if _, ok := Status(); ok {
		t.Fatal("expired session reported valid")
	}
	r, _ := http.NewRequest("GET", Base+"/models", nil)
	if err := Authorize(r); err == nil || r.Header.Get("Authorization") != "" {
		t.Fatal("used expired token")
	}
	p, _ := path()
	if err := os.WriteFile(p, []byte("not a session"), 0600); err != nil {
		t.Fatal(err)
	}
	if Authorize(r) == nil || Disconnect(t.Context()) == nil || Login(t.Context(), nil) == nil {
		t.Fatal("ignored damaged session")
	}
	// A directory in place of the session file is unreadable on all platforms.
	root := t.TempDir()
	t.Setenv("LOCALAPPDATA", root)
	if err := os.MkdirAll(filepath.Join(root, "BlitzPlan", "session.bin"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := load(); err == nil {
		t.Fatal("ignored unreadable storage")
	}
}

func TestCredentials(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	if err := save(account{Access: "mock", Expires: float64(time.Now().Add(time.Hour).Unix())}); err != nil {
		t.Fatal(err)
	}
	p, _ := path()
	if _, err := os.Stat(p); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method, uri, host string
		allowed           bool
	}{
		{"POST", Base + "/responses", "", true},
		{"GET", Base + "/models?after=a%2Fb#list", "", true},
		{"POST", Base + "/responses?x=1#fragment", "", true},
		{"GET", Base + "/responses", "", false},
		{"POST", Base + "/models", "", false},
		{"POST", "https://other.invalid/v1/responses", "", false},
		{"POST", "http://api.openai.com/v1/responses", "", false},
		{"POST", "https://api.openai.com:8443/v1/responses", "", false},
		{"POST", "https://user@api.openai.com/v1/responses", "", false},
		{"POST", Base + "/responses", "other.invalid", false},
		{"GET", "https://api.openai.com/v1%2Fmodels", "", false},
		{"POST", Base + "/files", "", false},
	} {
		req, _ := http.NewRequest(tc.method, tc.uri, nil)
		req.Host = tc.host
		req.Header = nil
		err := Authorize(req)
		if tc.allowed {
			if err != nil || req.Header.Get("Authorization") != "Bearer mock" {
				t.Fatal(err)
			}
		} else if err == nil || req.Header.Get("Authorization") != "" {
			t.Fatal("unexpected credential disclosure")
		}
	}
}

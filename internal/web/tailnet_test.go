package web

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/scheff-of-staff/scheff-writer/internal/store"
)

// The front network in these tests: Serve's connections arrive at the
// writer's address on it (10.9.0.2) from its gateway (10.9.0.1). A
// container on the other network sits at 172.18.0.5.
const (
	testLogin   = "operator@example.com"
	testProxy   = "10.9.0.1"
	testFront   = "10.9.0.0/29"
	frontLocal  = "10.9.0.2"
	otherLocal  = "172.18.0.3"
	otherSender = "172.18.0.5"
)

func newTailnetEnv(t *testing.T) *env {
	t.Helper()
	root := t.TempDir()
	st := store.New(root)
	if err := st.Create("my-piece", "My Piece"); err != nil {
		t.Fatal(err)
	}
	h, err := New(Config{
		Store: st, Token: testToken,
		APIToken: "api-token-0123456789abcdef",
		Tailnet:  TailnetConfig{Login: testLogin, Proxy: testProxy, Network: testFront},
	})
	if err != nil {
		t.Fatal(err)
	}
	return &env{t: t, root: root, st: st, h: h}
}

// viaServe builds a request as Tailscale Serve hands it on: from the
// front network's gateway to the writer's address on that network,
// carrying the login header.
func viaServe(method, target, login string) *http.Request {
	return fromTo(method, target, login, testProxy, frontLocal)
}

func fromTo(method, target, login, remote, local string) *http.Request {
	req := httptest.NewRequest(method, target, nil)
	req.RemoteAddr = remote + ":51234"
	req = req.WithContext(context.WithValue(req.Context(), http.LocalAddrContextKey,
		&net.TCPAddr{IP: net.ParseIP(local), Port: 8445}))
	if login != "" {
		req.Header.Set("Tailscale-User-Login", login)
	}
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	return req
}

func serve(h http.Handler, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func updateVia(req *http.Request, body string) *http.Request {
	req.Body = io.NopCloser(strings.NewReader(url.Values{"slug": {"my-piece"}, "body": {body}, "quiet": {"1"}, "source": {"auto"}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return req
}

func TestTailnetConfigChecks(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  TailnetConfig
		ok   bool
	}{
		{"off", TailnetConfig{}, true},
		{"on", TailnetConfig{Login: testLogin, Proxy: testProxy, Network: testFront}, true},
		{"no proxy", TailnetConfig{Login: testLogin, Network: testFront}, false},
		{"no network", TailnetConfig{Login: testLogin, Proxy: testProxy}, false},
		{"bad proxy", TailnetConfig{Login: testLogin, Proxy: "gateway", Network: testFront}, false},
		{"bad network", TailnetConfig{Login: testLogin, Proxy: testProxy, Network: "10.9.0.0"}, false},
		{"proxy outside network", TailnetConfig{Login: testLogin, Proxy: "10.9.1.1", Network: testFront}, false},
		// A host may always pass its front network; the login turns it on.
		{"proxy and network without a login", TailnetConfig{Proxy: testProxy, Network: testFront}, true},
		{"login with spaces", TailnetConfig{Login: "a b@example.com", Proxy: testProxy, Network: testFront}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := New(Config{Store: store.New(t.TempDir()), Token: testToken, Tailnet: tc.cfg})
			if (err == nil) != tc.ok {
				t.Fatalf("err = %v, want ok=%v", err, tc.ok)
			}
		})
	}
}

func TestTailnetLoginOpensPages(t *testing.T) {
	e := newTailnetEnv(t)
	for _, login := range []string{testLogin, "Operator@Example.COM", "=?utf-8?q?operator=40example.com?="} {
		rec := serve(e.h, viaServe("GET", "/", login))
		if rec.Code != http.StatusOK {
			t.Fatalf("login %q: status %d, want 200", login, rec.Code)
		}
		if len(rec.Result().Cookies()) != 0 {
			t.Fatalf("login %q: a cookie was set; the tailnet identity needs none", login)
		}
	}
}

func TestTailnetLoginActs(t *testing.T) {
	e := newTailnetEnv(t)
	rec := serve(e.h, updateVia(viaServe("POST", "/api/update-project", testLogin), "# My Piece\n\nNew words."))
	if rec.Code != http.StatusOK || !strings.Contains(e.file("04_Projects/my-piece.md"), "New words.") {
		t.Fatalf("save via tailnet login: %d %s", rec.Code, rec.Body.String())
	}
}

func TestTailnetLoginRefused(t *testing.T) {
	e := newTailnetEnv(t)
	for _, tc := range []struct {
		name string
		req  *http.Request
	}{
		{"no header", viaServe("GET", "/", "")},
		{"someone else's login", viaServe("GET", "/", "guest@example.com")},
		{"a longer login", viaServe("GET", "/", testLogin+".evil")},
		// Another container on the stack's network can reach the writer
		// and set any header it likes: only Serve's path counts.
		{"from another container", fromTo("GET", "/", testLogin, otherSender, otherLocal)},
		{"gateway address, other network", fromTo("GET", "/", testLogin, testProxy, otherLocal)},
		{"front network, not the gateway", fromTo("GET", "/", testLogin, "10.9.0.3", frontLocal)},
		{"no local address", func() *http.Request {
			r := httptest.NewRequest("GET", "/", nil)
			r.RemoteAddr = testProxy + ":51234"
			r.Header.Set("Tailscale-User-Login", testLogin)
			return r
		}()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := serve(e.h, tc.req)
			if rec.Code != http.StatusSeeOther || !strings.HasPrefix(rec.Header().Get("Location"), "/login") {
				t.Fatalf("status %d %q, want the sign-in page", rec.Code, rec.Header().Get("Location"))
			}
		})
	}
}

func TestTailnetOffIgnoresHeader(t *testing.T) {
	e := newEnv(t) // no tailnet config
	rec := serve(e.h, viaServe("GET", "/", testLogin))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status %d, want the sign-in page", rec.Code)
	}
}

func TestTailnetLoginCrossSiteWriteBlocked(t *testing.T) {
	e := newTailnetEnv(t)
	req := updateVia(viaServe("POST", "/api/update-project", testLogin), "hijacked")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec := serve(e.h, req)
	if rec.Code != http.StatusForbidden || strings.Contains(e.file("04_Projects/my-piece.md"), "hijacked") {
		t.Fatalf("cross-site write with the tailnet login: %d", rec.Code)
	}
}

// The API token stays the only way into /api/v1/: the login opens
// pages, not the API.
func TestTailnetLoginDoesNotOpenAPI(t *testing.T) {
	e := newTailnetEnv(t)
	req := viaServe("POST", chatPath, testLogin)
	req.Body = io.NopCloser(strings.NewReader(`{"message":"hi"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := serve(e.h, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401", rec.Code)
	}
}

func TestTailnetLoginSkipsSignInPage(t *testing.T) {
	e := newTailnetEnv(t)
	rec := serve(e.h, viaServe("GET", "/login?next=/voice", testLogin))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/voice" {
		t.Fatalf("status %d %q, want a redirect to /voice", rec.Code, rec.Header().Get("Location"))
	}
}

package server

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

const testToken = "correct horse battery staple"

// newAuthApp builds the app with authentication enabled and no upstreams;
// every endpoint these tests touch is local.
func newAuthApp(t *testing.T) *httptest.Server {
	t.Helper()
	app, err := New(Config{DataDir: t.TempDir(), AuthToken: testToken})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(app)
	t.Cleanup(srv.Close)
	return srv
}

// authDo sends a request without following redirects and returns the response
// and its body. bearer and cookies are optional.
func authDo(t *testing.T, srv *httptest.Server, method, path, bearer string, cookies []*http.Cookie, form url.Values) (*http.Response, string) {
	t.Helper()
	client := &http.Client{
		Transport: srv.Client().Transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(t.Context(), method, srv.URL+path, body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("HX-Request", "true")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, string(b)
}

// login signs in and returns the session cookie.
func login(t *testing.T, srv *httptest.Server) *http.Cookie {
	t.Helper()
	resp, body := authDo(t, srv, http.MethodPost, "/login", "", nil, url.Values{"token": {testToken}})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("login: HTTP %d\n%s", resp.StatusCode, body)
	}
	for _, c := range resp.Cookies() {
		if c.Name == sessionCookie {
			return c
		}
	}
	t.Fatalf("login set no %s cookie", sessionCookie)
	return nil
}

func TestAuthGateRequiresCredentials(t *testing.T) {
	srv := newAuthApp(t)
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/"},
		{http.MethodGet, "/static/css/app.css"},
		{http.MethodGet, "/tiles/osm/0/0/0.png"},
		{http.MethodGet, "/geocode?field=from&q=Hbf"},
		{http.MethodGet, "/settings"},
		{http.MethodGet, "/login/"},
		{http.MethodGet, "/static/icons/..%2Fcss/app.css"},
		{http.MethodGet, "/static/icons/../css/app.css"},
		{http.MethodGet, "/static/icons//icon-192.png"},
		{http.MethodPost, "/settings/reset"},
		{http.MethodPost, "/logout"},
	} {
		resp, body := authDo(t, srv, tc.method, tc.path, "", nil, nil)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s %s: HTTP %d, want 401", tc.method, tc.path, resp.StatusCode)
		}
		if got := resp.Header.Get("WWW-Authenticate"); got != "Bearer" {
			t.Errorf("%s %s: WWW-Authenticate = %q", tc.method, tc.path, got)
		}
		if strings.Contains(body, testToken) {
			t.Errorf("%s %s: response leaks the token", tc.method, tc.path)
		}
		if !strings.Contains(body, `href="/login"`) {
			t.Errorf("%s %s: 401 page has no link to /login", tc.method, tc.path)
		}
		// htmx fragment requests are sent to /login so the tab gets back a
		// sign-in form instead of a toast over a dead page.
		if got := resp.Header.Get("HX-Redirect"); got != "/login" {
			t.Errorf("%s %s: HX-Redirect = %q, want /login", tc.method, tc.path, got)
		}
	}
}

func TestAuthGatePageRequestHasNoHXRedirect(t *testing.T) {
	srv := newAuthApp(t)
	client := &http.Client{Transport: srv.Client().Transport}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("plain GET /: HTTP %d, want 401", resp.StatusCode)
	}
	if got := resp.Header.Get("HX-Redirect"); got != "" {
		t.Errorf("plain GET /: HX-Redirect = %q, want none", got)
	}
}

func TestAuthExemptPaths(t *testing.T) {
	srv := newAuthApp(t)
	// /sw.js only answers when the embedded worker built; a 401 would mean
	// the gate blocked it.
	for _, path := range []string{"/healthz", "/manifest.webmanifest", "/sw.js", "/offline", "/static/icons/icon-192.png", "/static/screenshots/desktop.png"} {
		resp, body := authDo(t, srv, http.MethodGet, path, "", nil, nil)
		if resp.StatusCode == http.StatusUnauthorized {
			t.Errorf("GET %s: 401, exempt path must answer without a cookie", path)
		}
		if resp.StatusCode != http.StatusOK {
			t.Errorf("GET %s: HTTP %d\n%s", path, resp.StatusCode, body)
		}
	}
	resp, body := authDo(t, srv, http.MethodGet, "/login", "", nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `name="token"`) {
		t.Errorf("GET /login: HTTP %d, form missing\n%s", resp.StatusCode, body)
	}
}

func TestAuthBearerToken(t *testing.T) {
	srv := newAuthApp(t)
	resp, body := authDo(t, srv, http.MethodGet, "/", testToken, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bearer token: HTTP %d\n%s", resp.StatusCode, body)
	}
	if strings.Contains(body, testToken) {
		t.Error("page boot JSON leaks the token")
	}
	resp, body = authDo(t, srv, http.MethodGet, "/history", testToken, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bearer token on /history: HTTP %d\n%s", resp.StatusCode, body)
	}
	for _, bad := range []string{"wrong token", testToken + "x", "Bearer", ""} {
		// An empty bearer is the no-credentials case; the other values must
		// all be refused.
		resp, _ := authDo(t, srv, http.MethodGet, "/", bad, nil, nil)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("bearer %q: HTTP %d, want 401", bad, resp.StatusCode)
		}
	}
	// Other schemes are not accepted.
	resp, _ = authDo(t, srv, http.MethodGet, "/", "", nil, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("no bearer: HTTP %d, want 401", resp.StatusCode)
	}
}

func TestAuthLoginCookie(t *testing.T) {
	srv := newAuthApp(t)

	// A wrong token is refused, names no token and sets no cookie.
	resp, body := authDo(t, srv, http.MethodPost, "/login", "", nil, url.Values{"token": {"wrong"}})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("wrong token: HTTP %d, want 401", resp.StatusCode)
	}
	if len(resp.Cookies()) != 0 {
		t.Errorf("wrong token set cookies: %v", resp.Cookies())
	}
	if !strings.Contains(body, "Wrong access token") || strings.Contains(body, testToken) {
		t.Errorf("wrong token response:\n%s", body)
	}

	// A padded token pasted into the form signs in like a padded env token.
	resp, body = authDo(t, srv, http.MethodPost, "/login", "", nil, url.Values{"token": {"  " + testToken + "\n"}})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("padded form token: HTTP %d\n%s", resp.StatusCode, body)
	}

	cookie := login(t, srv)
	if !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteStrictMode {
		t.Errorf("cookie flags: HttpOnly=%t Secure=%t SameSite=%v", cookie.HttpOnly, cookie.Secure, cookie.SameSite)
	}
	if cookie.MaxAge <= 0 || cookie.MaxAge > int(sessionMaxAge/time.Second) {
		t.Errorf("cookie MaxAge = %d, want a positive bounded lifetime", cookie.MaxAge)
	}
	if cookie.Value == testToken || cookie.Value == "" {
		t.Errorf("cookie value %q must be derived from the token, not the token", cookie.Value)
	}

	// The cookie opens protected pages, static files and htmx fragments.
	resp, body = authDo(t, srv, http.MethodGet, "/", "", []*http.Cookie{cookie}, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `data-ride="idle"`) {
		t.Fatalf("GET / with cookie: HTTP %d\n%s", resp.StatusCode, body)
	}
	if !strings.Contains(body, `action="/logout"`) {
		t.Error("settings dialog has no sign-out form while auth is on")
	}
	if strings.Contains(body, testToken) {
		t.Error("page boot JSON leaks the token")
	}
	resp, _ = authDo(t, srv, http.MethodGet, "/static/css/app.css", "", []*http.Cookie{cookie}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Errorf("static file with cookie: HTTP %d", resp.StatusCode)
	}
	resp, _ = authDo(t, srv, http.MethodGet, "/settings", "", []*http.Cookie{cookie}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Errorf("htmx fragment with cookie: HTTP %d", resp.StatusCode)
	}

	// A cookie forged from another token is refused.
	forged := &http.Cookie{
		Name: sessionCookie, Value: issueSession("another token", time.Now()),
		HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode,
	}
	resp, _ = authDo(t, srv, http.MethodGet, "/", "", []*http.Cookie{forged}, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("forged cookie: HTTP %d, want 401", resp.StatusCode)
	}

	// A correctly signed cookie that is past its lifetime is refused, and a
	// cookie dated in the far future too.
	for _, when := range []time.Time{time.Now().Add(-sessionMaxAge - time.Hour), time.Now().Add(sessionSkew + time.Hour)} {
		stale := &http.Cookie{
			Name: sessionCookie, Value: issueSession(testToken, when),
			HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode,
		}
		resp, _ = authDo(t, srv, http.MethodGet, "/", "", []*http.Cookie{stale}, nil)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("cookie issued at %v: HTTP %d, want 401", when, resp.StatusCode)
		}
	}

	// An authenticated visit to /login goes on to the app.
	resp, _ = authDo(t, srv, http.MethodGet, "/login", "", []*http.Cookie{cookie}, nil)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/" {
		t.Errorf("GET /login with cookie: HTTP %d, Location %q", resp.StatusCode, resp.Header.Get("Location"))
	}

	// Logout clears the cookie and drops the cached app shell.
	resp, _ = authDo(t, srv, http.MethodPost, "/logout", "", []*http.Cookie{cookie}, nil)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/login" {
		t.Errorf("logout: HTTP %d, Location %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	if got := resp.Header.Get("Clear-Site-Data"); got != `"cache", "storage"` {
		t.Errorf("logout Clear-Site-Data = %q, want \"cache\", \"storage\"", got)
	}
	cleared := false
	for _, c := range resp.Cookies() {
		if c.Name == sessionCookie && c.MaxAge < 0 {
			cleared = true
		}
	}
	if !cleared {
		t.Errorf("logout did not clear the session cookie: %v", resp.Cookies())
	}
}

func TestAuthLoginIsRateLimited(t *testing.T) {
	srv := newAuthApp(t)
	for i := 0; i < loginBurst; i++ {
		resp, body := authDo(t, srv, http.MethodPost, "/login", "", nil, url.Values{"token": {"guess"}})
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("attempt %d: HTTP %d, want 401\n%s", i+1, resp.StatusCode, body)
		}
	}
	resp, body := authDo(t, srv, http.MethodPost, "/login", "", nil, url.Values{"token": {"guess"}})
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("attempt past the burst: HTTP %d, want 429\n%s", resp.StatusCode, body)
	}
	if len(resp.Cookies()) != 0 {
		t.Errorf("rate-limited sign-in set cookies: %v", resp.Cookies())
	}
	// The right token still signs in while the guessing bucket is empty, so
	// a flood of wrong guesses cannot lock the owner out.
	resp, body = authDo(t, srv, http.MethodPost, "/login", "", nil, url.Values{"token": {testToken}})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("correct token while limited: HTTP %d\n%s", resp.StatusCode, body)
	}
}

// secureCookie builds a test session cookie with the real attributes.
func secureCookie(value string) *http.Cookie {
	return &http.Cookie{
		Name: sessionCookie, Value: value,
		HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode,
	}
}

func TestAuthCookieGuessingIsRateLimited(t *testing.T) {
	srv := newAuthApp(t)
	forged := secureCookie(issueSession("wrong token", time.Now()))
	for i := 0; i < loginBurst; i++ {
		resp, body := authDo(t, srv, http.MethodGet, "/", "", []*http.Cookie{forged}, nil)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("forged cookie %d: HTTP %d, want 401\n%s", i+1, resp.StatusCode, body)
		}
	}
	resp, body := authDo(t, srv, http.MethodGet, "/", "", []*http.Cookie{forged}, nil)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("forged cookie past the burst: HTTP %d, want 429\n%s", resp.StatusCode, body)
	}
	// A valid session still works while the bucket is empty.
	valid := secureCookie(issueSession(testToken, time.Now()))
	if resp, body := authDo(t, srv, http.MethodGet, "/", "", []*http.Cookie{valid}, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("valid cookie while limited: HTTP %d\n%s", resp.StatusCode, body)
	}
}

func TestAuthLoginPageForgedCookieIsRateLimited(t *testing.T) {
	srv := newAuthApp(t)
	forged := secureCookie(issueSession("wrong token", time.Now()))
	for i := 0; i < loginBurst; i++ {
		resp, body := authDo(t, srv, http.MethodGet, "/login", "", []*http.Cookie{forged}, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("forged cookie %d: HTTP %d, want the form\n%s", i+1, resp.StatusCode, body)
		}
	}
	resp, body := authDo(t, srv, http.MethodGet, "/login", "", []*http.Cookie{forged}, nil)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("forged cookie past the burst: HTTP %d, want 429\n%s", resp.StatusCode, body)
	}
	// The owner with a valid cookie still gets through.
	valid := secureCookie(issueSession(testToken, time.Now()))
	resp, body = authDo(t, srv, http.MethodGet, "/login", "", []*http.Cookie{valid}, nil)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/" {
		t.Fatalf("valid cookie on /login while limited: HTTP %d, Location %q\n%s", resp.StatusCode, resp.Header.Get("Location"), body)
	}
}

// TestAuthLoginPageBearerIsNotAnOracle checks that the exempt login page
// never compares a bearer token, so it cannot be used to guess one.
func TestAuthLoginPageBearerIsNotAnOracle(t *testing.T) {
	srv := newAuthApp(t)
	for _, bearer := range []string{"wrong token", testToken} {
		resp, body := authDo(t, srv, http.MethodGet, "/login", bearer, nil, nil)
		if resp.StatusCode != http.StatusOK || !strings.Contains(body, `name="token"`) {
			t.Errorf("GET /login with bearer %q: HTTP %d, want the form\n%s", bearer, resp.StatusCode, body)
		}
		if got := resp.Header.Get("HX-Redirect"); got != "" {
			t.Errorf("GET /login with bearer %q: HX-Redirect = %q", bearer, got)
		}
	}
}

// spoofLogin posts one sign-in attempt with the given X-Forwarded-For value
// and returns the status.
func spoofLogin(t *testing.T, srv *httptest.Server, token, forwardedFor string) int {
	t.Helper()
	client := &http.Client{
		Transport: srv.Client().Transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/login",
		strings.NewReader(url.Values{"token": {token}}.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-Forwarded-For", forwardedFor)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode
}

func TestAuthLoginLimitIgnoresForwardedFor(t *testing.T) {
	srv := newAuthApp(t)
	// A direct LAN client rotates X-Forwarded-For to dodge a per-address
	// limit. The limiter keys on the TCP peer, so the rotation buys nothing.
	for i := 0; i < loginBurst; i++ {
		if code := spoofLogin(t, srv, "guess", fmt.Sprintf("10.0.0.%d", i+1)); code != http.StatusUnauthorized {
			t.Fatalf("spoofed attempt %d: HTTP %d, want 401", i+1, code)
		}
	}
	if code := spoofLogin(t, srv, "guess", "10.0.0.99"); code != http.StatusTooManyRequests {
		t.Fatalf("spoofed attempt past the burst: HTTP %d, want 429", code)
	}
}

func TestAuthBearerGuessingIsRateLimited(t *testing.T) {
	srv := newAuthApp(t)
	for i := 0; i < loginBurst; i++ {
		resp, body := authDo(t, srv, http.MethodGet, "/", fmt.Sprintf("wrong-%d", i), nil, nil)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("bearer guess %d: HTTP %d, want 401\n%s", i+1, resp.StatusCode, body)
		}
	}
	resp, body := authDo(t, srv, http.MethodGet, "/", "another-wrong", nil, nil)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("bearer guess past the burst: HTTP %d, want 429\n%s", resp.StatusCode, body)
	}
	if got := resp.Header.Get("Retry-After"); got != "60" {
		t.Errorf("rate-limited bearer Retry-After = %q, want 60", got)
	}
	// The real token still works while the guessing bucket is empty.
	resp, body = authDo(t, srv, http.MethodGet, "/", testToken, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("valid bearer while limited: HTTP %d\n%s", resp.StatusCode, body)
	}
}

func TestAuthWithoutTokenIsUnchanged(t *testing.T) {
	srv, _ := newTestApp(t)
	resp, body := authDo(t, srv, http.MethodGet, "/", "", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / without auth token: HTTP %d\n%s", resp.StatusCode, body)
	}
	if strings.Contains(body, `action="/logout"`) {
		t.Error("sign-out form rendered while auth is off")
	}
	resp, _ = authDo(t, srv, http.MethodGet, "/login", "", nil, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("GET /login without auth token: HTTP %d, want 404", resp.StatusCode)
	}
}

func TestSameOriginGuardRunsBeforeAuth(t *testing.T) {
	srv := newAuthApp(t)
	client := &http.Client{Transport: srv.Client().Transport}
	body := strings.NewReader(url.Values{"riderKg": {"75"}}.Encode())
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/settings", body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("cross-site POST without cookie: HTTP %d, want 403 from the origin guard", resp.StatusCode)
	}

	// The same holds with a valid cookie: the guard still answers first.
	cookie := login(t, srv)
	body = strings.NewReader(url.Values{"riderKg": {"75"}}.Encode())
	req, err = http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/settings", body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	req.AddCookie(cookie)
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("cross-site POST with cookie: HTTP %d, want 403 from the origin guard", resp.StatusCode)
	}
}

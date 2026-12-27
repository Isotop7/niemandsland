package server

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"html/template"
	"net"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"niemandsland/web"
)

const (
	// sessionCookie holds the session value. It is HttpOnly, Secure and
	// SameSite=Strict; the browser sends it with htmx POSTs and the
	// EventSource on its own, so no client code changes.
	sessionCookie = "nl_session"
	// sessionLabel prefixes the HMAC message. Keying the HMAC with the shared
	// secret means a cookie is valid exactly for the token it was issued for
	// and survives a restart without server-side session state.
	sessionLabel = "niemandsland session v1"
	// sessionMaxAge bounds how long a session cookie stays valid, so a
	// leaked cookie is not a permanent credential. Rotating the token
	// invalidates every cookie at once.
	sessionMaxAge = 30 * 24 * time.Hour
	// sessionSkew tolerates a cookie that looks issued slightly in the future
	// (host clock jump) without accepting arbitrary future dates.
	sessionSkew = 5 * time.Minute
)

// Sign-in attempts are capped per client address, so a reachable app is not
// an oracle for guessing the token online. A person signing in once or twice
// never hits it.
const (
	loginPerMinute = 10
	loginBurst     = 5
)

var loginTpl = template.Must(template.ParseFS(web.FS, "templates/login.gohtml"))

type loginPageData struct {
	Message string
}

// authExempt lists the paths that answer without a token so the app shell
// and the health check keep working: /login is the way in, /healthz for
// probes, the PWA files the browser fetches without the app's credentials
// (manifest, service worker, offline page) and the icons and screenshots the
// manifest points at, so the install prompt still shows them.
func authExempt(p string) bool {
	switch p {
	case "/healthz", "/login", "/manifest.webmanifest", "/sw.js", "/offline":
		return true
	}
	// Only clean paths inside the two PWA asset directories are exempt. A
	// path that is not its own canonical form ("..", "//", a decoded %2F
	// separator) stays gated, so a crafted path cannot step from an exempt
	// directory into another /static/ file through the prefix check.
	if p != path.Clean(p) {
		return false
	}
	return strings.HasPrefix(p, "/static/icons/") || strings.HasPrefix(p, "/static/screenshots/")
}

// sessionMAC authenticates a session issue time under the shared secret.
// Binding the timestamp into the HMAC is what lets a cookie expire.
func sessionMAC(token, issued string) string {
	mac := hmac.New(sha256.New, []byte(token))
	_, _ = mac.Write([]byte(sessionLabel + " " + issued))
	return hex.EncodeToString(mac.Sum(nil))
}

// issueSession returns the cookie value for a sign-in at now: the issue time
// in seconds and its HMAC under the token, joined by a dot.
func issueSession(token string, now time.Time) string {
	issued := strconv.FormatInt(now.Unix(), 10)
	return issued + "." + sessionMAC(token, issued)
}

// validSession reports whether value carries a well-formed, unexpired HMAC
// for this server's token.
func validSession(token, value string, now time.Time) bool {
	if token == "" {
		return false
	}
	issued, mac, ok := strings.Cut(value, ".")
	if !ok {
		return false
	}
	sec, err := strconv.ParseInt(issued, 10, 64)
	if err != nil {
		return false
	}
	at := time.Unix(sec, 0)
	if now.Sub(at) > sessionMaxAge || at.Sub(now) > sessionSkew {
		return false
	}
	return tokenEqual(sessionMAC(token, issued), mac)
}

// authGate requires the shared secret on every non-exempt request: either
// the bearer token or the session cookie from /login. With no token
// configured it passes straight through, so localhost use is unchanged.
// It runs inside sameOriginOnly, so a foreign Host or cross-site write is
// refused before authentication is considered. A failed bearer token counts
// against the sign-in limiter, so guessing it through the header is capped
// like guessing it on the form.
func (s *Server) authGate(next http.Handler) http.Handler {
	if s.cfg.AuthToken == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if authExempt(r.URL.Path) || s.authorized(r) {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("WWW-Authenticate", "Bearer")
		if presentedCredential(r) && s.loginLimit != nil && !s.loginLimit.allow(peerIP(r), time.Now()) {
			w.Header().Set("Retry-After", "60")
			writeErrorPageWithLink(w, http.StatusTooManyRequests, "Too many failed sign-in attempts. Try again in a minute.", "/login", "Sign in")
			return
		}
		if r.Header.Get("HX-Request") != "" {
			// htmx follows HX-Redirect on any response, so a fragment
			// request whose session lapsed lands on the sign-in page
			// instead of a toast over a dead page.
			w.Header().Set("HX-Redirect", "/login")
		}
		writeErrorPageWithLink(w, http.StatusUnauthorized, "Authentication required.", "/login", "Sign in with the access token")
	})
}

// peerIP returns the TCP peer address without its port. The sign-in limiter
// keys on it rather than on X-Forwarded-For: a direct client on the LAN can
// rotate that header to dodge the limit. Behind a reverse proxy all clients
// share the proxy's bucket, which 10 attempts a minute still affords.
func peerIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// presentedCredential reports whether the request offers a credential at
// all: a bearer header or a session cookie. A failed bearer token and a
// forged or stale cookie are both guesses at the secret, so both charge the
// sign-in limiter; a request with neither is anonymous and does not.
func presentedCredential(r *http.Request) bool {
	if bearerToken(r) != "" {
		return true
	}
	_, err := r.Cookie(sessionCookie)
	return err == nil
}

// authorized reports whether the request carries the bearer token or a valid
// session cookie. Both comparisons run in constant time.
func (s *Server) authorized(r *http.Request) bool {
	if s.cfg.AuthToken == "" {
		return true
	}
	if token := bearerToken(r); tokenEqual(s.cfg.AuthToken, token) {
		return true
	}
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return false
	}
	return validSession(s.cfg.AuthToken, c.Value, time.Now())
}

// tokenEqual compares two secrets in constant time. Both sides are hashed
// first, so the comparison takes the same time whatever the input lengths
// are and the secret's length does not leak. An empty entry never matches,
// so a blank Authorization header cannot authenticate.
func tokenEqual(want, got string) bool {
	if want == "" || got == "" {
		return false
	}
	wantSum := sha256.Sum256([]byte(want))
	gotSum := sha256.Sum256([]byte(got))
	return subtle.ConstantTimeCompare(wantSum[:], gotSum[:]) == 1
}

// bearerToken extracts the credential from an Authorization header. The
// scheme is case-insensitive; anything other than Bearer yields empty.
func bearerToken(r *http.Request) string {
	scheme, value, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return strings.TrimSpace(value)
}

// handleLoginPage shows the sign-in form. It only redirects on a valid
// session cookie; a presented but invalid cookie or bearer charges the
// limiter, so the exempt page cannot be used as an unthrottled guessing
// oracle and never compares tokens unthrottled.
func (s *Server) handleLoginPage(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil && validSession(s.cfg.AuthToken, c.Value, time.Now()) {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if presentedCredential(r) && s.loginLimit != nil && !s.loginLimit.allow(peerIP(r), time.Now()) {
		s.renderLogin(w, http.StatusTooManyRequests, "Too many sign-in attempts. Try again in a minute.")
		return
	}
	s.renderLogin(w, http.StatusOK, "")
}

func (s *Server) handleLoginSubmit(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	if err := r.ParseForm(); err != nil {
		s.renderLogin(w, http.StatusBadRequest, "The form could not be read.")
		return
	}
	// Check the token before the limiter so failed attempts drain the bucket
	// but a correct token still signs in while the bucket is empty.
	if tokenEqual(s.cfg.AuthToken, strings.TrimSpace(r.PostFormValue("token"))) {
		http.SetCookie(w, &http.Cookie{
			Name:     sessionCookie,
			Value:    issueSession(s.cfg.AuthToken, time.Now()),
			Path:     "/",
			MaxAge:   int(sessionMaxAge / time.Second),
			HttpOnly: true,
			Secure:   true,
			SameSite: http.SameSiteStrictMode,
		})
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if s.loginLimit != nil && !s.loginLimit.allow(peerIP(r), time.Now()) {
		s.renderLogin(w, http.StatusTooManyRequests, "Too many sign-in attempts. Try again in a minute.")
		return
	}
	s.renderLogin(w, http.StatusUnauthorized, "Wrong access token.")
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	// Drop cached copies of signed-in pages: "cache" clears the HTTP cache
	// and "storage" the Cache Storage entry the service worker wrote, so a
	// signed-in page cannot reappear offline after the cookie is gone.
	w.Header().Set("Clear-Site-Data", `"cache", "storage"`)
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
	})
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// renderLogin answers with the self-contained login page. Like the error
// page it loads no assets, so it renders even when the static files are
// behind the same gate.
func (s *Server) renderLogin(w http.ResponseWriter, status int, message string) {
	var buf bytes.Buffer
	if err := loginTpl.ExecuteTemplate(&buf, "login_page", loginPageData{Message: message}); err != nil {
		s.log.Printf("render login page: %v", err)
		http.Error(w, "login page unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if _, err := buf.WriteTo(w); err != nil {
		s.log.Printf("write login page: %v", err)
	}
}

package server

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"html/template"
	"net/http"
	"strings"
	"time"

	"niemandsland/web"
)

const (
	// sessionCookie holds the session value. It is HttpOnly, Secure and
	// SameSite=Strict; the browser sends it with htmx POSTs and the
	// EventSource on its own, so no client code changes.
	sessionCookie = "nl_session"
	// sessionLabel is the HMAC message. Keying the HMAC with the shared
	// secret means a cookie is valid exactly for the token it was issued
	// for and survives a restart without server-side session state.
	sessionLabel = "niemandsland session v1"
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
// probes, and the three PWA shell files so the manifest, the service worker
// and the offline page load before sign-in.
func authExempt(path string) bool {
	switch path {
	case "/healthz", "/login", "/manifest.webmanifest", "/sw.js", "/offline":
		return true
	}
	return false
}

// sessionValue derives the cookie value from the shared secret.
func sessionValue(token string) string {
	mac := hmac.New(sha256.New, []byte(token))
	_, _ = mac.Write([]byte(sessionLabel))
	return hex.EncodeToString(mac.Sum(nil))
}

// authGate requires the shared secret on every non-exempt request: either
// the bearer token or the session cookie from /login. With no token
// configured it passes straight through, so localhost use is unchanged.
// It runs inside sameOriginOnly, so a foreign Host or cross-site write is
// refused before authentication is considered.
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
		writeErrorPage(w, http.StatusUnauthorized, "Authentication required. Sign in at /login with the access token.")
	})
}

// authorized reports whether the request carries the bearer token or a valid
// session cookie. Both comparisons are constant time.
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
	return subtle.ConstantTimeCompare([]byte(s.session), []byte(c.Value)) == 1
}

// tokenEqual compares two secrets in constant time. An empty entry never
// matches, so a blank Authorization header cannot authenticate.
func tokenEqual(want, got string) bool {
	if want == "" || got == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(want), []byte(got)) == 1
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

func (s *Server) handleLoginPage(w http.ResponseWriter, r *http.Request) {
	if s.authorized(r) {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	s.renderLogin(w, http.StatusOK, "")
}

func (s *Server) handleLoginSubmit(w http.ResponseWriter, r *http.Request) {
	if s.loginLimit != nil && !s.loginLimit.allow(clientIP(r), time.Now()) {
		s.renderLogin(w, http.StatusTooManyRequests, "Too many sign-in attempts. Try again in a minute.")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	if err := r.ParseForm(); err != nil {
		s.renderLogin(w, http.StatusBadRequest, "The form could not be read.")
		return
	}
	if !tokenEqual(s.cfg.AuthToken, r.PostFormValue("token")) {
		s.renderLogin(w, http.StatusUnauthorized, "Wrong access token.")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    s.session,
		Path:     "/",
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
	})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	// Drop the service worker's cached pages too: the sign-in cookie is
	// gone, so a cached signed-in page must not reappear on the device.
	w.Header().Set("Clear-Site-Data", `"cache"`)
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

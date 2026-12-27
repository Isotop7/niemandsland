package server

import (
	"bytes"
	"html/template"
	"log"
	"net/http"

	"niemandsland/web"
)

var errorPageTpl = template.Must(template.ParseFS(web.FS, "templates/error.gohtml"))

type errorPageData struct {
	Status     int
	StatusText string
	Message    string
	LinkURL    string
	LinkText   string
}

// writeErrorPage answers with a self-contained HTML error page. Guard
// refusals run before routing, so the page must not load assets the same
// guard would refuse.
func writeErrorPage(w http.ResponseWriter, status int, message string) {
	writeErrorPageWithLink(w, status, message, "", "")
}

// writeErrorPageWithLink adds one optional link, e.g. to /login on a 401,
// so a browser with no address bar can still reach the sign-in form.
func writeErrorPageWithLink(w http.ResponseWriter, status int, message, linkURL, linkText string) {
	var buf bytes.Buffer
	if err := errorPageTpl.ExecuteTemplate(&buf, "error_page", errorPageData{
		Status:     status,
		StatusText: http.StatusText(status),
		Message:    message,
		LinkURL:    linkURL,
		LinkText:   linkText,
	}); err != nil {
		log.Printf("render error page: %v", err)
		http.Error(w, message, status)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if _, err := buf.WriteTo(w); err != nil {
		log.Printf("write error page: %v", err)
	}
}

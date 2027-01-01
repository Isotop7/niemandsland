// Package dreeve is a client for the Dreeve HTTP API v1. Dreeve is a
// self-hosted activity dashboard; this client uploads FIT files and queries
// import status. The API key travels only in the Authorization header and
// never appears in an error string.
package dreeve

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// UserAgent identifies this client to the Dreeve instance.
const UserAgent = "niemandsland/0.1 (bike trainer controller)"

// Client is a Dreeve API v1 client.
type Client struct {
	BaseURL string
	APIKey  string
	Client  *http.Client
}

// WithBaseURL returns a copy of the client bound to a different base URL.
// The API key and HTTP client are shared.
func (c *Client) WithBaseURL(baseURL string) *Client {
	return &Client{BaseURL: baseURL, APIKey: c.APIKey, Client: c.Client}
}

// Status is the reply of GET /api/v1/status.
type Status struct {
	App       string `json:"app"`
	Version   string `json:"version"`
	CanUpload bool   `json:"canUpload"`
}

// ImportStatus is one entry of GET /api/v1/file-imports.
type ImportStatus struct {
	Filename     string `json:"filename"`
	Status       string `json:"status"` // queued, success, skipped, failed
	ActivityID   int    `json:"activityId"`
	ErrorMessage string `json:"errorMessage"`
}

// Error is a Dreeve API error response. The API key is never part of it.
type Error struct {
	Code    string `json:"error"`
	Message string `json:"message"`
}

func (e *Error) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return "dreeve: " + e.Code
}

// Status queries GET /api/v1/status to validate the URL and key and to learn
// whether the instance accepts file uploads.
func (c *Client) Status(ctx context.Context) (*Status, error) {
	body, err := c.get(ctx, "/api/v1/status")
	if err != nil {
		return nil, err
	}
	var st Status
	if err := json.Unmarshal(body, &st); err != nil {
		return nil, fmt.Errorf("dreeve returned an unreadable status response")
	}
	return &st, nil
}

// Upload posts a FIT file to POST /api/v1/activity/upload. The filename is
// sent as the multipart field name; Dreeve deduplicates on it. A 202 means
// the file was queued for import. Documented error codes are mapped to
// errors carrying Dreeve's message.
func (c *Client) Upload(ctx context.Context, filename string, fit []byte) error {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	part, err := w.CreateFormFile("file", filename)
	if err != nil {
		return fmt.Errorf("create upload form: %w", err)
	}
	if _, err := part.Write(fit); err != nil {
		return fmt.Errorf("write upload form: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("close upload form: %w", err)
	}

	u, err := c.url("/api/v1/activity/upload")
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, &buf)
	if err != nil {
		return fmt.Errorf("invalid request: %w", err)
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", UserAgent)
	c.authorize(req)

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return fmt.Errorf("could not reach dreeve: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("could not read the dreeve response: %w", err)
	}
	if resp.StatusCode == http.StatusAccepted {
		return nil
	}
	return parseError(resp.StatusCode, body)
}

// ImportStatus queries GET /api/v1/file-imports?filters[filename]=… for the
// import outcome of one uploaded file.
func (c *Client) ImportStatus(ctx context.Context, filename string) (*ImportStatus, error) {
	q := url.Values{}
	q.Set("filters[filename]", filename)
	body, err := c.get(ctx, "/api/v1/file-imports?"+q.Encode())
	if err != nil {
		return nil, err
	}
	var entries []ImportStatus
	if err := json.Unmarshal(body, &entries); err != nil {
		// Dreeve may wrap the list in an object; try that shape too.
		var wrapped struct {
			Items []ImportStatus `json:"items"`
			Data  []ImportStatus `json:"data"`
		}
		if err2 := json.Unmarshal(body, &wrapped); err2 != nil {
			return nil, fmt.Errorf("dreeve returned an unreadable import-status response: %w", err2)
		}
		entries = wrapped.Items
		if len(entries) == 0 {
			entries = wrapped.Data
		}
		if len(entries) == 0 {
			return nil, fmt.Errorf("dreeve returned an unrecognized import-status shape")
		}
	}
	for i := range entries {
		if entries[i].Filename == filename {
			return &entries[i], nil
		}
	}
	return nil, fmt.Errorf("no import status found for %s", filename)
}

func (c *Client) get(ctx context.Context, path string) ([]byte, error) {
	u, err := c.url(path)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, fmt.Errorf("invalid request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", UserAgent)
	c.authorize(req)

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("could not reach dreeve: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("could not read the dreeve response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, parseError(resp.StatusCode, body)
	}
	return body, nil
}

func (c *Client) url(path string) (string, error) {
	base := strings.TrimRight(c.BaseURL, "/")
	if base == "" {
		return "", fmt.Errorf("dreeve URL is not configured")
	}
	u, err := url.Parse(base + path)
	if err != nil {
		return "", fmt.Errorf("invalid dreeve URL: %w", err)
	}
	return u.String(), nil
}

func (c *Client) authorize(req *http.Request) {
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
}

var (
	sharedClientOnce sync.Once
	sharedClient     *http.Client
)

// httpClient returns the injected client or a process-wide shared client.
// A new client per request would build a new connection pool for every
// call; sharing one Transport keeps the pool alive and bounded.
func (c *Client) httpClient() *http.Client {
	if c.Client != nil {
		return c.Client
	}
	sharedClientOnce.Do(func() {
		sharedClient = &http.Client{
			Timeout: 30 * time.Second,
			Transport: &http.Transport{
				MaxIdleConns:        4,
				MaxIdleConnsPerHost: 2,
				IdleConnTimeout:     60 * time.Second,
			},
		}
	})
	return sharedClient
}

// parseError maps a non-success Dreeve response to an error carrying the
// documented error code and message. The API key never appears in it.
func parseError(status int, body []byte) error {
	var apiErr Error
	if err := json.Unmarshal(body, &apiErr); err == nil && apiErr.Code != "" {
		return &Error{Code: apiErr.Code, Message: apiErr.Message}
	}
	msg := strings.TrimSpace(string(body))
	if i := strings.IndexAny(msg, "<{"); i >= 0 {
		msg = strings.TrimSpace(msg[:i])
	}
	if len(msg) > 200 || msg == "" {
		return fmt.Errorf("dreeve returned HTTP %d", status)
	}
	return fmt.Errorf("dreeve: %s", msg)
}

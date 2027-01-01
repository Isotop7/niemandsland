package dreeve

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/status" {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		if r.Header.Get("Authorization") != "Bearer drv_testkey123" {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(Error{Code: "invalid_token", Message: "Invalid API token"})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"app":"dreeve","version":"v5.2.3","canUpload":true}`))
	}))
	defer srv.Close()

	c := &Client{BaseURL: srv.URL, APIKey: "drv_testkey123", Client: srv.Client()}
	st, err := c.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.App != "dreeve" || st.Version != "v5.2.3" || !st.CanUpload {
		t.Errorf("status = %+v", st)
	}
}

func TestStatusUnauthorized(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(Error{Code: "invalid_token", Message: "Invalid API token"})
	}))
	defer srv.Close()

	c := &Client{BaseURL: srv.URL, APIKey: "wrong", Client: srv.Client()}
	_, err := c.Status(context.Background())
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "Invalid API token") {
		t.Errorf("error = %q", err.Error())
	}
	// The API key must never leak into an error string.
	if strings.Contains(err.Error(), "wrong") {
		t.Errorf("error leaks the API key: %q", err.Error())
	}
}

func TestStatusCanUploadFalse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"app":"dreeve","version":"v5.2.3","canUpload":false}`))
	}))
	defer srv.Close()

	c := &Client{BaseURL: srv.URL, APIKey: "drv_test", Client: srv.Client()}
	st, err := c.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.CanUpload {
		t.Error("canUpload should be false")
	}
}

func TestUploadAccepted(t *testing.T) {
	var gotAuth, gotContentType string
	var gotFilename string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/activity/upload" {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		gotAuth = r.Header.Get("Authorization")
		gotContentType = r.Header.Get("Content-Type")
		//nolint:gosec // Test server parsing a small test fixture.
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		file, header, err := r.FormFile("file")
		if err != nil {
			http.Error(w, "missing file", http.StatusBadRequest)
			return
		}
		defer func() { _ = file.Close() }()
		gotFilename = header.Filename
		_, _ = io.ReadAll(file)
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "queued", "message": "File queued for import."})
	}))
	defer srv.Close()

	c := &Client{BaseURL: srv.URL, APIKey: "drv_testkey", Client: srv.Client()}
	err := c.Upload(context.Background(), "ride-001.fit", []byte("fake-fit-data"))
	if err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Bearer drv_testkey" {
		t.Errorf("Authorization = %q", gotAuth)
	}
	if !strings.Contains(gotContentType, "multipart/form-data") {
		t.Errorf("Content-Type = %q", gotContentType)
	}
	if gotFilename != "ride-001.fit" {
		t.Errorf("filename = %q", gotFilename)
	}
}

func TestUploadErrors(t *testing.T) {
	tests := []struct {
		name      string
		status    int
		body      string
		wantInErr string
	}{
		{"missing_file", 400, `{"error":"missing_file","message":"No file provided"}`, "No file provided"},
		{"invalid_token", 401, `{"error":"invalid_token","message":"Invalid API token"}`, "Invalid API token"},
		{"import_mode_not_files", 409, `{"error":"import_mode_not_files","message":"Instance does not accept file uploads"}`, "Instance does not accept file uploads"},
		{"file_too_large", 413, `{"error":"file_too_large","message":"File exceeds size limit"}`, "File exceeds size limit"},
		{"unsupported_media_type", 415, `{"error":"unsupported_media_type","message":"Unsupported media type"}`, "Unsupported media type"},
		{"unsupported_file_type", 422, `{"error":"unsupported_file_type","message":"Unsupported file type"}`, "Unsupported file type"},
		{"internal_error", 500, `{"error":"internal_error","message":"Internal server error"}`, "Internal server error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer srv.Close()

			c := &Client{BaseURL: srv.URL, APIKey: "drv_secret", Client: srv.Client()}
			err := c.Upload(context.Background(), "ride.fit", []byte("data"))
			if err == nil {
				t.Fatal("expected error")
			}
			if !strings.Contains(err.Error(), tt.wantInErr) {
				t.Errorf("error = %q, want substring %q", err.Error(), tt.wantInErr)
			}
			if strings.Contains(err.Error(), "drv_secret") {
				t.Errorf("error leaks the API key: %q", err.Error())
			}
		})
	}
}

func TestImportStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/file-imports" {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		if got := r.URL.Query().Get("filters[filename]"); got != "ride-001.fit" {
			t.Errorf("filters[filename] = %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[
			{"filename":"other.fit","status":"success","activityId":42},
			{"filename":"ride-001.fit","status":"success","activityId":43,"errorMessage":""}
		]`))
	}))
	defer srv.Close()

	c := &Client{BaseURL: srv.URL, APIKey: "drv_test", Client: srv.Client()}
	st, err := c.ImportStatus(context.Background(), "ride-001.fit")
	if err != nil {
		t.Fatal(err)
	}
	if st.Status != "success" || st.ActivityID != 43 {
		t.Errorf("import status = %+v", st)
	}
}

func TestImportStatusNotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	c := &Client{BaseURL: srv.URL, APIKey: "drv_test", Client: srv.Client()}
	_, err := c.ImportStatus(context.Background(), "missing.fit")
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "no import status") {
		t.Errorf("error = %q", err.Error())
	}
}

func TestImportStatusSkipped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[
			{"filename":"ride-001.fit","status":"skipped","errorMessage":"Skipped, activity was already imported"}
		]`))
	}))
	defer srv.Close()

	c := &Client{BaseURL: srv.URL, APIKey: "drv_test", Client: srv.Client()}
	st, err := c.ImportStatus(context.Background(), "ride-001.fit")
	if err != nil {
		t.Fatal(err)
	}
	if st.Status != "skipped" {
		t.Errorf("status = %q", st.Status)
	}
	if !strings.Contains(st.ErrorMessage, "already imported") {
		t.Errorf("errorMessage = %q", st.ErrorMessage)
	}
}

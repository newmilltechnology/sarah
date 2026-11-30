//go:build !assembly || m_stafftime

package coreclient

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The payroll download reads the CSV and the server's headers, keeps only
// a payroll-shaped file name, and turns not_ready into a NotReadyError.
func TestExportPayroll(t *testing.T) {
	name := `attachment; filename="payroll-2026-11-15-to-2026-11-28.csv"`
	notReady := false
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost || r.URL.Path != "/v1/stafftime/exports" || r.Header.Get("Authorization") != "Bearer SYNTH-token" ||
			string(b) != `{"period_start":"2026-11-15"}` {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if notReady {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":"not_ready","user_ids":["SYNTH-u1"]}`))
			return
		}
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", name)
		w.Header().Set("X-Export-Id", "SYNTH-x1")
		w.Header().Set("X-Export-Sha256", "abc")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("payroll_ref\r\nSYNTH-1\r\n"))
	}))
	defer srv.Close()
	c := &Client{baseURL: srv.URL, hc: srv.Client(), token: "SYNTH-token"}
	f, err := c.ExportPayroll(context.Background(), "2026-11-15")
	if err != nil || f.ID != "SYNTH-x1" || f.SHA256 != "abc" || f.Filename != "payroll-2026-11-15-to-2026-11-28.csv" || string(f.Data) != "payroll_ref\r\nSYNTH-1\r\n" {
		t.Fatalf("export = %+v, %v", f, err)
	}
	name = `attachment; filename="../../evil.exe"`
	if f, err := c.ExportPayroll(context.Background(), "2026-11-15"); err != nil || f.Filename != "payroll.csv" {
		t.Fatalf("odd name kept: %q %v", f.Filename, err)
	}
	notReady = true
	_, err = c.ExportPayroll(context.Background(), "2026-11-15")
	var nr *NotReadyError
	var api *APIError
	if !errors.As(err, &nr) || len(nr.UserIDs) != 1 || nr.UserIDs[0] != "SYNTH-u1" || !errors.As(err, &api) || api.Status != http.StatusConflict {
		t.Fatalf("not ready = %v", err)
	}
	c.token = ""
	if _, err := c.ExportPayroll(context.Background(), "2026-11-15"); !errors.Is(err, ErrNotSignedIn) {
		t.Fatalf("signed out = %v", err)
	}
}

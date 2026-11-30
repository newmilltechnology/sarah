//go:build !assembly || m_estimates

package coreclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
)

func estimatesServer(token string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/login" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(loginResponse{Token: token})
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/customers/c1/estimates":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid","reason":"delivery"}`))
		case "GET /v1/estimates/due":
			_, _ = w.Write([]byte(`[{"appointment_id":"a1","client_id":"c1","service_on":"2026-12-01","due_by":"2026-11-23","overdue":true}]`))
		case "GET /v1/estimates/e1/page":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<p>SYNTH</p>"))
		case "GET /v1/superbills/s1/page":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not_found"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

func TestEstimatesCalls(t *testing.T) {
	const token = "SYNTH-token-748"
	c, _ := newClientForServer(t, estimatesServer(token))
	ctx := context.Background()
	if _, err := c.EstimatesDue(ctx); !errors.Is(err, ErrNotSignedIn) {
		t.Fatal("a call before sign-in was sent")
	}
	if _, err := c.Login(ctx, testTenant, testEmail, "SYNTH-pass-748"); err != nil {
		t.Fatal("Login failed")
	}
	due, err := c.EstimatesDue(ctx)
	if err != nil || len(due) != 1 || !due[0].Overdue || due[0].ClientID != "c1" {
		t.Fatalf("due %+v %v", due, err)
	}
	_, err = c.IssueEstimate(ctx, "c1", NewEstimate{Delivery: "pigeon"})
	var re *ReasonError
	var api *APIError
	if !errors.As(err, &re) || re.Reason != "delivery" || !errors.As(err, &api) || api.Status != http.StatusBadRequest {
		t.Fatalf("reason lost: %v", err)
	}
	page, err := c.EstimatePage(ctx, "e1")
	if err != nil || string(page) != "<p>SYNTH</p>" {
		t.Fatalf("page %q %v", page, err)
	}
	if _, err := c.SuperbillPage(ctx, "s1"); !errors.As(err, &api) || api.Status != http.StatusNotFound || errors.As(err, &re) {
		t.Fatalf("missing page: %v", err)
	}
}

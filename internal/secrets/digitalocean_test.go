package secrets

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDOProviderReadsValueField(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/v2/security/secrets/vaultrun/DB_PASSWORD", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("region") != "nyc3" {
			t.Errorf("region: %q", r.URL.RawQuery)
		}
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("auth: %q", r.Header.Get("Authorization"))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"values": map[string]string{"value": "hunter2"},
		})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	p := NewDOProvider(DOConfig{Token: "tok", Region: "nyc3", Prefix: "vaultrun/"})
	p.client = srv.Client()
	p.base = srv.URL
	val, err := p.GetSecret(context.Background(), "DB_PASSWORD")
	if err != nil {
		t.Fatal(err)
	}
	if val != "hunter2" {
		t.Fatalf("got %q", val)
	}
}

func TestDOProviderNotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)
	p := NewDOProvider(DOConfig{Token: "tok", Region: "nyc3"})
	p.client = srv.Client()
	p.base = srv.URL
	_, err := p.GetSecret(context.Background(), "MISSING")
	if !IsNotFound(err) {
		t.Fatalf("want not found, got %v", err)
	}
}

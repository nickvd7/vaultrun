package handlers

import "testing"

func TestHostAllowed(t *testing.T) {
	allowed := []string{"api.example.com", "*.cdn.example.com", "1.1.1.0/24"}
	if !hostAllowed("api.example.com", allowed) {
		t.Fatal("exact host")
	}
	if !hostAllowed("img.cdn.example.com", allowed) {
		t.Fatal("wildcard")
	}
	if hostAllowed("evil.example.com", allowed) {
		t.Fatal("other host")
	}
	if hostAllowed("api.example.com", nil) {
		t.Fatal("empty allowlist must deny")
	}
	if !hostAllowed("1.1.1.8", allowed) {
		t.Fatal("cidr")
	}
}

package handlers

import (
	"strings"
	"testing"
)

func TestDecodeCreateSessionRejectsUnknownFields(t *testing.T) {
	var req createSessionRequest
	err := decodeCreateSession(strings.NewReader(`{"mode":"steps"}`), &req)
	if err == nil {
		t.Fatal("want error for unknown field mode, got nil")
	}
	if !strings.Contains(err.Error(), "steps_only") {
		t.Errorf("error should hint steps_only:true, got %q", err.Error())
	}
}

func TestDecodeCreateSessionRejectsOtherUnknownField(t *testing.T) {
	var req createSessionRequest
	err := decodeCreateSession(strings.NewReader(`{"bogus":true}`), &req)
	if err == nil {
		t.Fatal("want error for unknown field bogus, got nil")
	}
	if !strings.Contains(err.Error(), "bogus") {
		t.Errorf("error should name field, got %q", err.Error())
	}
}

func TestDecodeCreateSessionAcceptsStepsOnly(t *testing.T) {
	var req createSessionRequest
	err := decodeCreateSession(strings.NewReader(`{"steps_only":true,"name":"claim 1"}`), &req)
	if err != nil {
		t.Fatalf("valid body: %v", err)
	}
	if !req.StepsOnly || req.Name == nil || *req.Name != "claim 1" {
		t.Fatalf("unexpected decode: %+v", req)
	}
}

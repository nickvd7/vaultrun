//go:build integration

package handlers_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"
)

func TestExportCaseAndSimulateReportsAPolicyChange(t *testing.T) {
	truncateAll(t)
	r := newTestRouter(testDB)
	sid := seedFeatureSession(t, "master", nil, false)
	if _, err := testDB.Exec(`
		INSERT INTO runs (id, session_id, command, args, working_dir, status, timeout_seconds)
		VALUES ($1, $2, 'curl', '{https://example.test}', '/workspace', 'completed', 30)`,
		uuid.New(), sid); err != nil {
		t.Fatal(err)
	}

	w := rec(r, "POST", "/api/v1/sessions/"+sid.String()+"/export-case", `{"save":true,"name":"fetch"}`, masterHdr())
	if w.Code != http.StatusOK {
		t.Fatalf("export: %d %s", w.Code, w.Body)
	}
	var saved struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil || saved.ID == "" {
		t.Fatalf("saved case: %s %v", w.Body, err)
	}

	w = rec(r, "GET", "/api/v1/regression-cases", "", masterHdr())
	if w.Code != http.StatusOK {
		t.Fatalf("list: %d %s", w.Code, w.Body)
	}

	w = rec(r, "POST", "/api/v1/policies/simulate", `{}`, masterHdr())
	if w.Code != http.StatusOK {
		t.Fatalf("simulate: %d %s", w.Code, w.Body)
	}
	var got struct {
		Checked int `json:"checked"`
		Changed int `json:"changed"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	// AllowAll is the test policy, so a recorded command stays allowed.
	if got.Checked != 1 || got.Changed != 0 {
		t.Fatalf("simulate: %+v", got)
	}
}

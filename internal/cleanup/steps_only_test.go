package cleanup

import (
	"testing"
	"time"

	"github.com/nickvd7/vaultrun/internal/models"
)

func TestIdleCleanupLeavesStepsOnlySessions(t *testing.T) {
	now := time.Now()
	old := now.Add(-90 * 24 * time.Hour)
	if !shouldStop(&models.Session{UpdatedAt: old}, now) {
		t.Fatal("an idle sandbox session must stop")
	}
	if shouldStop(&models.Session{UpdatedAt: old, StepsOnly: true}, now) {
		t.Fatal("a steps-only session must stay open")
	}
}

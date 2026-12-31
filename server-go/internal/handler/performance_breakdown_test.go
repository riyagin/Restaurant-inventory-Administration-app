package handler

import (
	"testing"

	"inventory-app/server-go/internal/db"
)

func TestBuildScoreBreakdown(t *testing.T) {
	viols := []*db.ListViolationsForEmployeePeriodRow{
		{Points: 60, StillApplies: false}, // absence penalty on a day now present
		{Points: 50, StillApplies: true},
		{Points: 5, StillApplies: true},
	}
	b := buildScoreBreakdown(0, viols, nil)
	if b.TotalPoints != 115 || b.ComputedScore != 0 {
		t.Fatalf("total/computed = %d/%d, want 115/0", b.TotalPoints, b.ComputedScore)
	}
	if b.StaleCount != 1 || b.StalePoints != 60 || b.ScoreIfFixed != 45 {
		t.Fatalf("stale = %d/%d → %d, want 1/60 → 45", b.StaleCount, b.StalePoints, b.ScoreIfFixed)
	}
	if b.StoredMismatch {
		t.Fatal("stored 0 matches computed 0")
	}

	// A stored 0 with no deductions left is a stale materialized score.
	if b := buildScoreBreakdown(0, nil, nil); !b.StoredMismatch || b.ComputedScore != 100 {
		t.Fatalf("empty list: mismatch=%v computed=%d", b.StoredMismatch, b.ComputedScore)
	}

	// An override explains a stored score the points do not.
	ov := &db.PerformanceScoreOverride{Score: 0, Note: "historis"}
	if b := buildScoreBreakdown(0, nil, ov); b.StoredMismatch || b.OverrideScore == nil {
		t.Fatalf("override: mismatch=%v", b.StoredMismatch)
	}
}

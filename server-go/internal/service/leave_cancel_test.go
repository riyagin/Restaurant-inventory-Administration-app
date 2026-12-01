package service

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"inventory-app/server-go/internal/db"
)

func TestDefaultCancelFrom(t *testing.T) {
	req := func(start, end string) *db.LeaveRequest {
		return &db.LeaveRequest{
			StartDate: pgtype.Date{Time: d(start), Valid: true},
			EndDate:   pgtype.Date{Time: d(end), Valid: true},
		}
	}
	today := d("2026-12-10")
	cases := []struct {
		name, start, end, want string
	}{
		{"not started yet", "2026-12-12", "2026-12-14", "2026-12-12"},
		{"starts today — today is given back too", "2026-12-10", "2026-12-11", "2026-12-10"},
		{"in progress — from today", "2026-12-08", "2026-12-12", "2026-12-10"},
		{"ends today — today is given back", "2026-12-08", "2026-12-10", "2026-12-10"},
		{"already over — whole leave (backdated)", "2026-12-01", "2026-12-03", "2026-12-01"},
	}
	for _, c := range cases {
		if got := DefaultCancelFrom(req(c.start, c.end), today).Format("2006-01-02"); got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
}

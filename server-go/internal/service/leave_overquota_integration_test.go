package service_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"inventory-app/server-go/internal/db"
	"inventory-app/server-go/internal/service"
	"inventory-app/server-go/internal/testutil"
)

// HR corrections over the allowance and the "Tukar Libur" flag, against real
// rows inside a rolled-back transaction. November 2026 allowance set to 1:
//
//	Mon 2nd  cuti, approved after the day      → fits, Tukar Libur
//	Tue 3rd  Alpha → cuti                      → refused, then saved over the allowance (over by 1)
//	         released again                    → refunded, flag cleared
//	Thu 5th  non-quota leave, historical entry → not Tukar Libur
//	Wed 4th  over the allowance, payroll closed → refused even when allowed
func TestApproveLeaveOverQuotaAndLeaveSwap(t *testing.T) {
	pool := testutil.OpenDB(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) // nothing here is ever committed
	q := db.New(tx)

	// The column comes from migration 100; DDL is transactional, so this is
	// rolled back too on a database not migrated yet.
	if _, err := tx.Exec(ctx, `ALTER TABLE attendance_records ADD COLUMN IF NOT EXISTS is_leave_swap BOOLEAN NOT NULL DEFAULT false`); err != nil {
		t.Fatal(err)
	}

	var branchID, positionID, quotaType, otherType uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT id FROM branches LIMIT 1`).Scan(&branchID); err != nil {
		t.Skipf("no branch: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM positions LIMIT 1`).Scan(&positionID); err != nil {
		t.Skipf("no position: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM leave_types WHERE uses_quota LIMIT 1`).Scan(&quotaType); err != nil {
		t.Skipf("no quota leave type: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT id FROM leave_types WHERE NOT uses_quota LIMIT 1`).Scan(&otherType); err != nil {
		t.Skipf("no non-quota leave type: %v", err)
	}
	var empID uuid.UUID
	if err := tx.QueryRow(ctx, `
		INSERT INTO employees (employee_code, full_name, join_date, position_id, branch_id)
		VALUES ($1, 'Uji Tukar Libur', '2026-01-01', $2, $3) RETURNING id`,
		"TST-SWAP-"+uuid.NewString()[:8], positionID, branchID).Scan(&empID); err != nil {
		t.Fatalf("employee: %v", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO leave_monthly_quotas (employee_id, month, quota_days) VALUES ($1, '2026-11-01', 1)`, empID); err != nil {
		t.Fatalf("quota: %v", err)
	}
	// Whatever the dev data holds for November, its payroll starts open here.
	if _, err := tx.Exec(ctx, `
		INSERT INTO payroll_periods (period_month, start_date, end_date, status)
		VALUES ('2026-11-01', '2026-11-01', '2026-11-30', 'open')
		ON CONFLICT (period_month) DO UPDATE SET status = 'open'`); err != nil {
		t.Fatalf("payroll period: %v", err)
	}
	absent := func(dates ...string) {
		t.Helper()
		for _, date := range dates {
			if _, err := tx.Exec(ctx, `INSERT INTO attendance_records (employee_id, date, status) VALUES ($1, $2, 'absent')`, empID, date); err != nil {
				t.Fatalf("attendance %s: %v", date, err)
			}
		}
	}
	// Only the 2nd is Alpha at first: other Alpha days would draw on the
	// allowance (in date order) before the leave approved over the 2nd.
	absent("2026-11-02")

	emp := pgtype.UUID{Bytes: empID, Valid: true}
	day := func(s string) time.Time { d, _ := time.Parse("2006-01-02", s); return d }
	newReq := func(typeID uuid.UUID, date string) *db.LeaveRequest {
		t.Helper()
		d := pgtype.Date{Time: day(date), Valid: true}
		req, err := q.CreateLeaveRequest(ctx, &db.CreateLeaveRequestParams{
			EmployeeID: emp, LeaveTypeID: pgtype.UUID{Bytes: typeID, Valid: true},
			StartDate: d, EndDate: d, DayCount: 1, IsBackdated: true,
		})
		if err != nil {
			t.Fatalf("leave request %s: %v", date, err)
		}
		return req
	}
	leaveType := func(id uuid.UUID) *db.LeaveType {
		t.Helper()
		lt, err := q.GetLeaveTypeByID(ctx, pgtype.UUID{Bytes: id, Valid: true})
		if err != nil {
			t.Fatal(err)
		}
		return lt
	}
	dayState := func(date string) (status string, swap bool) {
		t.Helper()
		if err := tx.QueryRow(ctx, `SELECT status, is_leave_swap FROM attendance_records WHERE employee_id = $1 AND date = $2`,
			empID, date).Scan(&status, &swap); err != nil {
			t.Fatalf("read %s: %v", date, err)
		}
		return
	}
	novBalance := func() service.MonthlyLeaveBalance {
		t.Helper()
		months, err := service.MonthlyLeaveBalances(ctx, q, emp, 2026, day("2026-12-30"))
		if err != nil {
			t.Fatal(err)
		}
		return months[10]
	}
	cuti, other := leaveType(quotaType), leaveType(otherType)
	note := pgtype.Text{String: "uji", Valid: true}

	// 1. Fits the allowance; approved after the day → Tukar Libur.
	if _, err := service.ApproveLeave(ctx, q, newReq(quotaType, "2026-11-02"), cuti, pgtype.UUID{}, note); err != nil {
		t.Fatalf("approve 2nd: %v", err)
	}
	if st, swap := dayState("2026-11-02"); st != "leave" || !swap {
		t.Fatalf("2nd: status %s swap %v, want leave / true", st, swap)
	}
	// The other days turn up as Alpha afterwards; the allowance is already
	// used, so they are unpaid and draw nothing.
	absent("2026-11-03", "2026-11-04", "2026-11-05")

	// 2. Allowance used up: refused by default, overridable while payroll is open.
	req3 := newReq(quotaType, "2026-11-03")
	_, err = service.ApproveLeave(ctx, q, req3, cuti, pgtype.UUID{}, note)
	var qe *service.QuotaExceededError
	if !errors.As(err, &qe) || !qe.Overridable || len(qe.Shortfalls) != 1 || qe.Shortfalls[0].OverDays != 1 {
		t.Fatalf("3rd without override: err %v (%+v), want overridable shortfall of 1", err, qe)
	}
	res, err := service.ApproveLeaveWith(ctx, q, req3, cuti, pgtype.UUID{}, note, service.ApproveOptions{AllowOverQuota: true})
	if err != nil {
		t.Fatalf("3rd with override: %v", err)
	}
	if len(res.OverQuota) != 1 || res.OverQuota[0].OverDays != 1 || res.CoveredDays != 1 {
		t.Fatalf("3rd result: %+v, want 1 day covered, over by 1", res)
	}
	if st, swap := dayState("2026-11-03"); st != "leave" || !swap {
		t.Fatalf("3rd: status %s swap %v, want leave / true", st, swap)
	}
	if b := novBalance(); b.UnusedDays != 0 || b.OverdrawnDays != 1 {
		t.Fatalf("balance after override: unused %d overdrawn %d, want 0 / 1", b.UnusedDays, b.OverdrawnDays)
	}

	// 3. Giving the day back refunds it and clears the flag.
	approved3, err := q.GetLeaveRequestByID(ctx, req3.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.ReleaseLeaveDay(ctx, q, approved3, cuti, day("2026-11-03"), day("2026-12-30")); err != nil {
		t.Fatalf("release 3rd: %v", err)
	}
	if st, swap := dayState("2026-11-03"); st == "leave" || swap {
		t.Fatalf("3rd released: status %s swap %v, want not leave / false", st, swap)
	}
	if b := novBalance(); b.OverdrawnDays != 0 {
		t.Fatalf("balance after release: overdrawn %d, want 0", b.OverdrawnDays)
	}

	// 4. Historical backfill writes leave without the Tukar Libur mark.
	if _, err := service.ApproveLeaveWith(ctx, q, newReq(otherType, "2026-11-05"), other, pgtype.UUID{}, note,
		service.ApproveOptions{Historical: true}); err != nil {
		t.Fatalf("historical 5th: %v", err)
	}
	if st, swap := dayState("2026-11-05"); st != "leave" || swap {
		t.Fatalf("5th: status %s swap %v, want leave / false", st, swap)
	}

	// 5. Once the period's payroll is closed the allowance can no longer be overdrawn.
	if _, err := tx.Exec(ctx, `UPDATE payroll_periods SET status = 'closed' WHERE period_month = '2026-11-01'`); err != nil {
		t.Fatal(err)
	}
	_, err = service.ApproveLeaveWith(ctx, q, newReq(quotaType, "2026-11-04"), cuti, pgtype.UUID{}, note, service.ApproveOptions{AllowOverQuota: true})
	if !errors.As(err, &qe) || qe.Overridable || !qe.Shortfalls[0].PayrollClosed {
		t.Fatalf("4th with payroll closed: err %v, want non-overridable quota error", err)
	}
}

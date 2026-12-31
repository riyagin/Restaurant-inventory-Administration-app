package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"inventory-app/server-go/internal/db"
)

// Ubah Status Kehadiran (migration 101): set a day's attendance status by hand,
// for the days that carry no data to correct — nothing punched, or a day
// reconciled Alpa that should not have been. The request lives in
// attendance_status_requests; this file holds the rules and the write, shared
// by the direct (superuser) path, the single approval and the bulk approval.
//
// Kinds:
//
//	present   Hadir             — manual check-in (+ optional check-out)
//	late      Terlambat         — the same; only the label differs. Lateness is
//	                              derived from the shift by ComputeAnomalies, so a
//	                              "late" time inside the grace window is on time
//	no_punch  Hadir Tanpa Absen — present with no times (is_no_punch)
//	absent    Alpa              — absent, both slots cleared
//	shift     Atur Shift        — the roster cell only; status and times stay
//
// Any kind may carry a shift: the shift the day should have been rostered on
// (a past day's roster is otherwise read-only, and a day without one is never
// judged late). It is written to shift_assignments before the day is rebuilt,
// so lateness is measured against it.
//
// Times are written with source 'manual' (a cleared slot is 'manual' with a
// NULL time), which RebuildDay never replaces, so a later punch import or
// rebuild cannot undo the change. A blank check-out on a present day is left
// to the punch log ('' source), the same as Data Historis' "device" mode.

const (
	StatusChangePresent = "present"
	StatusChangeLate    = "late"
	StatusChangeNoPunch = "no_punch"
	StatusChangeAbsent  = "absent"
	StatusChangeShift   = "shift"
)

// StatusChangeLabels names each kind in the UI vocabulary.
var StatusChangeLabels = map[string]string{
	StatusChangePresent: "Hadir",
	StatusChangeLate:    "Terlambat",
	StatusChangeNoPunch: "Hadir Tanpa Absen",
	StatusChangeAbsent:  "Alpa",
	StatusChangeShift:   "Atur Shift",
}

// StatusChange is what a request asks the day to become.
type StatusChange struct {
	Kind     string
	CheckIn  *time.Time // present / late only (required there)
	CheckOut *time.Time // present / late only (optional)
	// The day's rostered shift to set (required for "shift", optional for the
	// rest; invalid = leave the roster as it is).
	ShiftID pgtype.UUID
}

// ErrStatusChangeBlocked is a day the change cannot be applied to; the wrapped
// text is the Indonesian reason shown to the user.
type ErrStatusChangeBlocked struct{ Reason string }

func (e *ErrStatusChangeBlocked) Error() string { return e.Reason }

func blocked(reason string) error { return &ErrStatusChangeBlocked{Reason: reason} }

// ValidStatusChangeKind reports whether kind is one of the status-change kinds.
func ValidStatusChangeKind(kind string) bool {
	_, ok := StatusChangeLabels[kind]
	return ok
}

// StatusChangeTimes turns HH:MM (WIB) inputs into the instants written for a
// present / late change on date. A check-out at or before the check-in on the
// clock is the next day (a shift past midnight). Blank check-out = none.
func StatusChangeTimes(date time.Time, in, out string) (*time.Time, *time.Time, error) {
	inMin, ok := parseHHMM(in)
	if !ok {
		return nil, nil, blocked("jam masuk wajib diisi (HH:MM)")
	}
	ci := WIBWallClock(date, inMin)
	if out == "" {
		return &ci, nil, nil
	}
	outMin, ok := parseHHMM(out)
	if !ok {
		return nil, nil, blocked("format jam pulang tidak valid (HH:MM)")
	}
	co := WIBWallClock(date, outMin)
	if !co.After(ci) {
		co = co.AddDate(0, 0, 1)
	}
	return &ci, &co, nil
}

// StatusChangeBlockedReason checks whether the employee's day may take a status
// change at all, and returns the record as it stands (nil = none yet). The
// rules: not in the future, not before the join date, and not a day another
// correction owns — leave (change it through Koreksi Kehadiran's leave
// actions, which keep the allowance right), a half day or a served shift
// (cancel those first; their figures are measured from the old times).
func StatusChangeBlockedReason(ctx context.Context, q *db.Queries, conn db.DBTX, emp pgtype.UUID, date time.Time) (*db.AttendanceRecord, error) {
	date = dateOnly(date)
	if date.After(TodayWIB()) {
		return nil, blocked("tanggal belum terjadi — status hanya dapat diubah untuk hari ini atau sebelumnya")
	}
	e, err := q.GetEmployeeByID(ctx, emp)
	if err != nil {
		return nil, err
	}
	if e.JoinDate.Valid && date.Before(dateOnly(e.JoinDate.Time)) {
		return nil, blocked("tanggal sebelum karyawan bergabung")
	}
	if e.Status != "active" {
		if !e.ResignDate.Valid {
			return nil, blocked("karyawan sudah tidak aktif")
		}
		if date.After(dateOnly(e.ResignDate.Time)) {
			return nil, blocked("tanggal setelah karyawan keluar")
		}
	}

	pgDate := pgtype.Date{Time: date, Valid: true}
	rec, err := q.GetAttendanceRecordByEmployeeDate(ctx, &db.GetAttendanceRecordByEmployeeDateParams{EmployeeID: emp, Date: pgDate})
	if errors.Is(err, pgx.ErrNoRows) {
		rec, err = nil, nil
	}
	if err != nil {
		return nil, err
	}
	if rec != nil {
		switch {
		case rec.Status == "leave":
			return rec, blocked("hari ini tercatat libur — ubah lewat Koreksi Kehadiran → Batalkan Libur (Masuk Kerja)")
		case rec.IsHalfDay:
			return rec, blocked("hari ini berisi koreksi setengah hari — batalkan dulu di Koreksi Kehadiran")
		case rec.ServedShiftID.Valid:
			return rec, blocked("hari ini berisi koreksi ganti shift — batalkan dulu di Koreksi Kehadiran")
		}
	}
	// An approved leave covering the day with no record written yet (today).
	var onLeave bool
	if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM leave_requests
		WHERE employee_id = $1 AND status = 'approved' AND $2::date BETWEEN start_date AND end_date)`,
		emp, pgDate).Scan(&onLeave); err != nil {
		return rec, err
	}
	if onLeave {
		return rec, blocked("ada pengajuan libur yang disetujui di tanggal ini — ubah lewat Koreksi Kehadiran")
	}
	return rec, nil
}

// ValidateStatusChangeShift applies the roster's rules to a shift set after the
// fact (handler/shift_assignments.go resolveEntry): the shift must be an active
// one of the employee's branch, and a delivery-only shift needs DO staff.
// Leave days never get this far (StatusChangeBlockedReason). Returns the
// shift's label, "Pagi (P)".
func ValidateStatusChangeShift(ctx context.Context, conn db.DBTX, emp, shiftID pgtype.UUID) (string, error) {
	var empBranch, shiftBranch pgtype.UUID
	var deliveryStaff, active, deliveryOnly bool
	var name, code string
	if err := conn.QueryRow(ctx, `SELECT branch_id, is_delivery_staff FROM employees WHERE id = $1`, emp).
		Scan(&empBranch, &deliveryStaff); err != nil {
		return "", err
	}
	err := conn.QueryRow(ctx, `SELECT branch_id, name, code, is_active, delivery_only FROM shift_definitions WHERE id = $1`,
		shiftID).Scan(&shiftBranch, &name, &code, &active, &deliveryOnly)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", blocked("shift tidak ditemukan")
	}
	if err != nil {
		return "", err
	}
	label := fmt.Sprintf("%s (%s)", name, code)
	switch {
	case shiftBranch != empBranch:
		return "", blocked("shift " + label + " bukan milik cabang karyawan")
	case !active:
		return "", blocked("shift " + label + " sudah tidak aktif")
	case deliveryOnly && !deliveryStaff:
		return "", blocked("shift " + label + " khusus staf delivery order")
	}
	return label, nil
}

// ApplyStatusChange writes the change onto the day and re-judges it (anomalies,
// permits, violations, monthly score). The caller owns the transaction and has
// already passed StatusChangeBlockedReason inside it. note is stored on the
// record.
//
// userID is recorded as the roster cell's updated_by when a shift is set.
func ApplyStatusChange(ctx context.Context, tx pgx.Tx, qtx *db.Queries, emp pgtype.UUID, date time.Time, c StatusChange, note string, userID pgtype.UUID) (*db.AttendanceRecord, error) {
	date = dateOnly(date)
	if _, err := StatusChangeBlockedReason(ctx, qtx, tx, emp, date); err != nil {
		return nil, err
	}
	pgDate := pgtype.Date{Time: date, Valid: true}
	if c.Kind == StatusChangeShift && !c.ShiftID.Valid {
		return nil, blocked("pilih shift untuk hari ini")
	}
	if c.ShiftID.Valid {
		if _, err := ValidateStatusChangeShift(ctx, tx, emp, c.ShiftID); err != nil {
			return nil, err
		}
		// The division override of an existing cell is kept.
		if _, err := tx.Exec(ctx, `
			INSERT INTO shift_assignments (employee_id, date, shift_id, updated_by)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (employee_id, date) DO UPDATE
			SET shift_id = EXCLUDED.shift_id, updated_by = EXCLUDED.updated_by, updated_at = now()`,
			emp, pgDate, c.ShiftID, userID); err != nil {
			return nil, err
		}
		// An open change request for the cell is no longer the question.
		if _, err := tx.Exec(ctx, `UPDATE shift_change_requests
			SET status = 'superseded', decided_by = $3, decided_at = now(),
			    decision_note = 'Digantikan oleh Ubah Status Kehadiran'
			WHERE employee_id = $1 AND date = $2 AND status = 'pending'`, emp, pgDate, userID); err != nil {
			return nil, err
		}
	}
	if c.Kind == StatusChangeShift {
		// Roster only: re-judge the day as it stands (nothing to write when the
		// day has neither a record nor punches).
		sched := ScheduleForEmployee(ctx, qtx, emp, date)
		_, rec, err := RebuildDay(ctx, qtx, emp, date, sched, RebuildOptions{Note: note})
		if err != nil || rec == nil {
			return rec, err
		}
		return rec, DeleteAutoViolationsForRecord(ctx, qtx, rec)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO attendance_records (id, employee_id, date, status)
		VALUES (gen_random_uuid(), $1, $2, 'absent')
		ON CONFLICT (employee_id, date) DO NOTHING`, emp, pgDate); err != nil {
		return nil, err
	}

	var (
		status        string
		inT, outT     *time.Time
		inSrc, outSrc string
	)
	switch c.Kind {
	case StatusChangePresent, StatusChangeLate:
		if c.CheckIn == nil {
			return nil, blocked("jam masuk wajib diisi")
		}
		status = "present"
		inT, inSrc = c.CheckIn, "manual"
		if c.CheckOut != nil {
			outT, outSrc = c.CheckOut, "manual"
		} // else: '' — the punch log decides
	case StatusChangeNoPunch:
		status, inSrc, outSrc = "present", "manual", "manual"
	case StatusChangeAbsent:
		status, inSrc, outSrc = "absent", "manual", "manual"
	default:
		return nil, blocked("jenis perubahan status tidak valid")
	}
	src := func(s string) pgtype.Text { return pgtype.Text{String: s, Valid: s != ""} }
	if _, err := tx.Exec(ctx, `UPDATE attendance_records
		SET status = $3, check_in = $4, check_in_source = $5, check_out = $6, check_out_source = $7,
		    is_backfill = false
		WHERE employee_id = $1 AND date = $2`,
		emp, pgDate, status, tsOrNull(inT), src(inSrc), tsOrNull(outT), src(outSrc)); err != nil {
		return nil, err
	}

	sched := ScheduleForEmployee(ctx, qtx, emp, date)
	_, rec, err := RebuildDay(ctx, qtx, emp, date, sched, RebuildOptions{Note: note})
	if err != nil {
		return nil, err
	}
	if rec == nil {
		return nil, fmt.Errorf("status change: day %s not written", date.Format("2006-01-02"))
	}
	// RebuildDay turns an absent day with a punch present; an explicit Alpa
	// clears both slots, so the status it asked for holds.
	if err := DeleteAutoViolationsForRecord(ctx, qtx, rec); err != nil {
		return nil, err
	}
	return rec, nil
}

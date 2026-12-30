package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"inventory-app/server-go/internal/db"
)

// Fine control in Data Historis: a superuser sets the check-in / check-out time
// of a past day by hand. Unlike the Hadir/Alpa brushes this reaches days with
// real data too (a wrong machine punch, a punch the device never sent), so it
// is the one place a punched day can be rewritten — superuser only, with a
// note, logged per day, and previewed with the rest of the month.
//
// A slot is set with source 'manual', which RebuildDay never replaces, so the
// edit survives every later rebuild (permits, re-evaluation). "Kosongkan" is a
// manual slot with no time — a bogus punch stays gone. "Kembali ke mesin"
// drops the manual mark and re-derives the slot from the punch log. The day is
// then rebuilt (present when a time exists, anomalies, permits, served shift)
// and the month re-evaluated like any other backfill save.

// Slot modes for a time change.
const (
	BackfillTimeKeep   = "keep"   // leave the slot as it is
	BackfillTimeSet    = "set"    // set to the given HH:MM (WIB)
	BackfillTimeClear  = "clear"  // no time, and keep it that way
	BackfillTimeDevice = "device" // back to what the punch log says
)

type BackfillTimeChange struct {
	EmployeeID   string `json:"employee_id"`
	Date         string `json:"date"`
	CheckInMode  string `json:"check_in_mode"`
	CheckIn      string `json:"check_in"` // HH:MM, for mode "set"
	CheckOutMode string `json:"check_out_mode"`
	CheckOut     string `json:"check_out"` // HH:MM; earlier than the check-in = the next day
	Note         string `json:"note"`
}

type parsedTime struct {
	emp             pgtype.UUID
	date            time.Time
	inMode, outMode string
	inMin, outMin   int
	note            string
}

const backfillMaxTimes = 1000

func parseHHMM(s string) (int, bool) {
	t, err := time.Parse("15:04", strings.TrimSpace(s))
	if err != nil {
		return 0, false
	}
	return t.Hour()*60 + t.Minute(), true
}

func parseBackfillTimes(in BackfillInput, month time.Time) ([]parsedTime, error) {
	if len(in.Times) > backfillMaxTimes {
		return nil, fmt.Errorf("%w: maksimal %d perubahan jam per penyimpanan", ErrInvalidBackfill, backfillMaxTimes)
	}
	painted := map[string]bool{}
	for _, d := range in.Days {
		painted[strings.ToLower(strings.TrimSpace(d.EmployeeID))+"|"+strings.TrimSpace(d.Date)] = true
	}
	seen := map[string]bool{}
	out := make([]parsedTime, 0, len(in.Times))
	for _, c := range in.Times {
		id, err := uuid.Parse(strings.TrimSpace(c.EmployeeID))
		if err != nil {
			return nil, fmt.Errorf("%w: karyawan tidak valid", ErrInvalidBackfill)
		}
		d, err := time.Parse("2006-01-02", strings.TrimSpace(c.Date))
		if err != nil {
			return nil, fmt.Errorf("%w: tanggal %q tidak valid", ErrInvalidBackfill, c.Date)
		}
		if MonthStart(d) != month {
			return nil, fmt.Errorf("%w: tanggal %s di luar bulan %s", ErrInvalidBackfill, c.Date, month.Format("2006-01"))
		}
		key := id.String() + "|" + d.Format("2006-01-02")
		if seen[key] {
			return nil, fmt.Errorf("%w: jam %s diubah dua kali", ErrInvalidBackfill, c.Date)
		}
		seen[key] = true
		if painted[key] {
			return nil, fmt.Errorf("%w: tanggal %s diisi status sekaligus diubah jamnya — pilih salah satu", ErrInvalidBackfill, c.Date)
		}
		p := parsedTime{emp: pgtype.UUID{Bytes: id, Valid: true}, date: d, note: strings.TrimSpace(c.Note)}
		slot := func(mode, hhmm, label string) (string, int, error) {
			if mode == "" {
				mode = BackfillTimeKeep
			}
			switch mode {
			case BackfillTimeKeep, BackfillTimeClear, BackfillTimeDevice:
				return mode, 0, nil
			case BackfillTimeSet:
				m, ok := parseHHMM(hhmm)
				if !ok {
					return "", 0, fmt.Errorf("%w: %s %s harus berformat JJ:MM", ErrInvalidBackfill, label, c.Date)
				}
				return mode, m, nil
			}
			return "", 0, fmt.Errorf("%w: pilihan %s %q tidak dikenal", ErrInvalidBackfill, label, mode)
		}
		if p.inMode, p.inMin, err = slot(c.CheckInMode, c.CheckIn, "jam masuk"); err != nil {
			return nil, err
		}
		if p.outMode, p.outMin, err = slot(c.CheckOutMode, c.CheckOut, "jam pulang"); err != nil {
			return nil, err
		}
		if p.inMode == BackfillTimeKeep && p.outMode == BackfillTimeKeep {
			return nil, fmt.Errorf("%w: tidak ada jam yang diubah pada %s", ErrInvalidBackfill, c.Date)
		}
		if p.note == "" {
			return nil, fmt.Errorf("%w: alasan perubahan jam %s wajib diisi", ErrInvalidBackfill, c.Date)
		}
		out = append(out, p)
	}
	return out, nil
}

// backfillTimeLockedReason is why a day's times cannot be set, or "".
func backfillTimeLockedReason(kind string) string {
	switch kind {
	case BackfillFuture, BackfillBeforeJoin:
		return backfillLockedReason(kind)
	case BackfillLeave:
		return "tercatat libur — batalkan liburnya dulu di Koreksi Kehadiran (Batalkan Libur / Masuk Kerja)"
	}
	return ""
}

func fmtWIBClock(t *time.Time) string {
	if t == nil {
		return "—"
	}
	return t.In(WIB).Format("15:04")
}

// applyBackfillTime writes one day's time change and rebuilds the day. It
// returns a skip reason, or "" when written.
func applyBackfillTime(ctx context.Context, tx pgx.Tx, qtx *db.Queries, p parsedTime, userID pgtype.UUID, username string) (string, error) {
	pgDate := pgtype.Date{Time: p.date, Valid: true}
	rec, err := qtx.GetAttendanceRecordByEmployeeDate(ctx, &db.GetAttendanceRecordByEmployeeDateParams{EmployeeID: p.emp, Date: pgDate})
	if errors.Is(err, pgx.ErrNoRows) {
		if _, err := tx.Exec(ctx, `INSERT INTO attendance_records (id, employee_id, date, status) VALUES (gen_random_uuid(), $1, $2, 'absent')`,
			p.emp, pgDate); err != nil {
			return "", err
		}
		rec, err = qtx.GetAttendanceRecordByEmployeeDate(ctx, &db.GetAttendanceRecordByEmployeeDateParams{EmployeeID: p.emp, Date: pgDate})
	}
	if err != nil {
		return "", err
	}
	if rec.IsHalfDay {
		return "koreksi setengah hari — batalkan dulu di Koreksi Kehadiran, lalu ubah jamnya", nil
	}
	before := StateFromRecord(rec)

	// The slots as they will be written (nil time + "" source = derive from punches).
	inT, inSrc := before.CheckIn, before.CheckInSource
	outT, outSrc := before.CheckOut, before.CheckOutSource
	switch p.inMode {
	case BackfillTimeSet:
		t := WIBWallClock(p.date, p.inMin)
		inT, inSrc = &t, "manual"
	case BackfillTimeClear:
		inT, inSrc = nil, "manual"
	case BackfillTimeDevice:
		inT, inSrc = nil, ""
	}
	switch p.outMode {
	case BackfillTimeSet:
		t := WIBWallClock(p.date, p.outMin)
		// Earlier than the check-in on the clock: a shift past midnight.
		ref := inT
		if ref != nil && !t.After(*ref) {
			t = t.AddDate(0, 0, 1)
		}
		outT, outSrc = &t, "manual"
	case BackfillTimeClear:
		outT, outSrc = nil, "manual"
	case BackfillTimeDevice:
		outT, outSrc = nil, ""
	}
	src := func(s string) pgtype.Text { return pgtype.Text{String: s, Valid: s != ""} }
	ts := func(t *time.Time) pgtype.Timestamptz {
		if t == nil {
			return pgtype.Timestamptz{}
		}
		return pgtype.Timestamptz{Time: *t, Valid: true}
	}
	if _, err := tx.Exec(ctx, `UPDATE attendance_records
		SET check_in = $2, check_in_source = $3, check_out = $4, check_out_source = $5
		WHERE id = $1`, rec.ID, ts(inT), src(inSrc), ts(outT), src(outSrc)); err != nil {
		return "", err
	}

	sched := ScheduleForEmployee(ctx, qtx, p.emp, p.date)
	after, _, err := RebuildDay(ctx, qtx, p.emp, p.date, sched,
		RebuildOptions{Note: "Data historis — jam diubah superuser: " + p.note})
	if err != nil {
		return "", err
	}
	if after != nil && after.CheckIn != nil && after.CheckOut != nil && !after.CheckOut.After(*after.CheckIn) {
		return "", fmt.Errorf("%w: jam pulang %s harus setelah jam masuk", ErrInvalidBackfill, p.date.Format("2006-01-02"))
	}

	inAfter, outAfter := (*time.Time)(nil), (*time.Time)(nil)
	if after != nil {
		inAfter, outAfter = after.CheckIn, after.CheckOut
	}
	_ = LogActivity(ctx, qtx, LogParams{
		UserID:     uuid.UUID(userID.Bytes),
		Username:   username,
		Action:     "UPDATE",
		EntityType: "hr_attendance_correction",
		EntityID:   rec.ID.Bytes,
		Description: fmt.Sprintf("Data historis %s: jam masuk %s → %s, jam pulang %s → %s (superuser): %s",
			p.date.Format("2006-01-02"), fmtWIBClock(before.CheckIn), fmtWIBClock(inAfter),
			fmtWIBClock(before.CheckOut), fmtWIBClock(outAfter), p.note),
	})
	return "", nil
}

// ── Day detail (what the time editor shows) ──────────────────────────────────

type BackfillPunchView struct {
	At     string `json:"at"` // RFC3339
	Source string `json:"source"`
	Hint   string `json:"hint"`
}

type BackfillDayDetail struct {
	EmployeeID        pgtype.UUID         `json:"employee_id"`
	FullName          string              `json:"full_name"`
	Date              string              `json:"date"`
	Kind              string              `json:"kind"`
	Editable          bool                `json:"editable"` // times can be set
	LockedReason      string              `json:"locked_reason,omitempty"`
	Status            string              `json:"status"`
	CheckIn           *string             `json:"check_in"`
	CheckInSource     string              `json:"check_in_source"`
	CheckOut          *string             `json:"check_out"`
	CheckOutSource    string              `json:"check_out_source"`
	IsLate            bool                `json:"is_late"`
	LateMinutes       int32               `json:"late_minutes"`
	IsEarlyLeave      bool                `json:"is_early_leave"`
	EarlyLeaveMinutes int32               `json:"early_leave_minutes"`
	IsMissingCheckin  bool                `json:"is_missing_checkin"`
	IsMissingCheckout bool                `json:"is_missing_checkout"`
	IsHalfDay         bool                `json:"is_half_day"`
	Note              string              `json:"note"`
	ShiftStart        string              `json:"shift_start"` // HH:MM ("" = no shift)
	ShiftEnd          string              `json:"shift_end"`
	NoShift           bool                `json:"no_shift"`
	Punches           []BackfillPunchView `json:"punches"`
}

// LoadBackfillDay returns one employee-day for the time editor.
func LoadBackfillDay(ctx context.Context, conn db.DBTX, q *db.Queries, emp pgtype.UUID, date time.Time) (*BackfillDayDetail, error) {
	grid, err := LoadBackfillMonth(ctx, conn, q, MonthStart(date), BackfillFilter{EmployeeIDs: []pgtype.UUID{emp}})
	if err != nil {
		return nil, err
	}
	if len(grid.Employees) == 0 {
		return nil, fmt.Errorf("%w: karyawan tidak ditemukan atau tidak aktif", ErrInvalidBackfill)
	}
	e := grid.Employees[0]
	out := &BackfillDayDetail{EmployeeID: emp, FullName: e.Name, Date: date.Format("2006-01-02"),
		Kind: e.Days[date.Day()-1], Punches: []BackfillPunchView{}}
	out.LockedReason = backfillTimeLockedReason(out.Kind)
	out.Editable = out.LockedReason == ""

	sched := ScheduleForEmployee(ctx, q, emp, date)
	out.NoShift = sched.NoShift
	if !sched.NoShift {
		hm := func(m int) string { return fmt.Sprintf("%02d:%02d", (m/60)%24, m%60) }
		out.ShiftStart, out.ShiftEnd = hm(sched.WorkStartMinutes), hm(sched.WorkEndMinutes)
	}

	pgDate := pgtype.Date{Time: date, Valid: true}
	rec, err := q.GetAttendanceRecordByEmployeeDate(ctx, &db.GetAttendanceRecordByEmployeeDateParams{EmployeeID: emp, Date: pgDate})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	if err == nil {
		s := StateFromRecord(rec)
		rfc := func(t *time.Time) *string {
			if t == nil {
				return nil
			}
			v := t.Format(time.RFC3339)
			return &v
		}
		out.Status = rec.Status
		out.CheckIn, out.CheckInSource = rfc(s.CheckIn), s.CheckInSource
		out.CheckOut, out.CheckOutSource = rfc(s.CheckOut), s.CheckOutSource
		out.IsLate, out.LateMinutes = rec.IsLate, rec.LateMinutes
		out.IsEarlyLeave, out.EarlyLeaveMinutes = rec.IsEarlyLeave, rec.EarlyLeaveMinutes
		out.IsMissingCheckin, out.IsMissingCheckout = rec.IsMissingCheckin, rec.IsMissingCheckout
		out.IsHalfDay = rec.IsHalfDay
		out.Note = rec.Note.String
		if rec.IsHalfDay && out.Editable {
			out.Editable = false
			out.LockedReason = "koreksi setengah hari — batalkan dulu di Koreksi Kehadiran, lalu ubah jamnya"
		}
	}
	punches, err := q.ListPunchesForWorkDay(ctx, &db.ListPunchesForWorkDayParams{EmployeeID: emp, WorkDate: pgDate})
	if err != nil {
		return nil, err
	}
	for _, p := range punches {
		out.Punches = append(out.Punches, BackfillPunchView{At: p.PunchedAt.Time.Format(time.RFC3339), Source: p.Source, Hint: p.DirectionHint.String})
	}
	return out, nil
}

package service

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"inventory-app/server-go/internal/db"
)

// Historical backfill ("Data Historis", superuser only, migration 096).
//
// The attendance system started after employees did. Every past scheduled day
// without a punch was reconciled as 'absent' (Alpha), which cost points (scores
// stuck at 0, grades at the bottom tier) and pay. A superuser records here what
// actually happened, one month at a time:
//
//   - a day: Hadir (present without punch times, attendance_records.is_backfill),
//     Alpa (a confirmed absence), Libur (a one-day leave request of a chosen
//     type, approved through the normal ApproveLeave so the monthly allowance
//     and Alpha rules hold), or Otomatis (remove the backfilled day; the next
//     re-evaluation treats it like any other day without a record);
//   - a month's score: an override that RecomputeScore writes instead of
//     100 − points, for a month where only the final result is known.
//
// Only days with no punch, no leave and no manual correction can be changed:
// real data always wins over backfilled data. After the writes the whole month
// is re-evaluated (ReevaluateRange), exactly like the "Evaluasi" button.

// Day kinds shown on the grid.
const (
	BackfillFuture       = "future"           // today or later: not historical
	BackfillBeforeJoin   = "before_join"      // before the join date: never an absence
	BackfillClosed       = "closed"           // the branch was closed (branch_closures)
	BackfillEmpty        = "empty"            // no record yet (editable)
	BackfillPunch        = "punch"            // has punches: real data
	BackfillManual       = "manual"           // present without punches, set by a correction
	BackfillLeave        = "leave"            // approved leave
	BackfillAbsent       = "absent"           // Alpha from the reconcile job (editable)
	BackfillPresentSet   = "backfill_present" // backfilled present (editable)
	BackfillAbsentSet    = "backfill_absent"  // backfilled absence (editable)
	backfillNote         = "Data historis (diisi superuser)"
	backfillMaxDays      = 5000
	backfillMaxOverrides = 1000
	BackfillSetPresent   = "present"
	BackfillSetAbsent    = "absent"
	BackfillSetLeave     = "leave"
	BackfillSetClear     = "clear"
)

// ErrInvalidBackfill wraps every validation failure of a submitted backfill.
var ErrInvalidBackfill = errors.New("data historis tidak valid")

// BackfillDayState is what the grid needs to know about one stored day.
type BackfillDayState struct {
	Exists     bool
	Status     string
	IsBackfill bool
	HasPunch   bool
}

// BackfillKind classifies one employee-day for the grid and for the apply
// check. Real data comes first: a punch, a leave or a correction is locked.
// A public holiday is an ordinary day; a day the branch was closed is locked.
func BackfillKind(d BackfillDayState, date, joinDate, today time.Time, closed bool) string {
	switch {
	case !date.Before(today):
		return BackfillFuture
	case date.Before(joinDate):
		return BackfillBeforeJoin
	case !d.Exists && closed:
		return BackfillClosed
	case !d.Exists:
		return BackfillEmpty
	case d.HasPunch:
		return BackfillPunch
	case d.Status == "leave":
		return BackfillLeave
	case d.Status == "closed" || d.Status == "holiday":
		return BackfillClosed
	case d.IsBackfill && d.Status == "present":
		return BackfillPresentSet
	case d.IsBackfill && d.Status == "absent":
		return BackfillAbsentSet
	case d.Status == "absent":
		return BackfillAbsent
	default:
		return BackfillManual
	}
}

// BackfillEditable reports whether a superuser may change a day of this kind.
func BackfillEditable(kind string) bool {
	switch kind {
	case BackfillEmpty, BackfillAbsent, BackfillPresentSet, BackfillAbsentSet:
		return true
	}
	return false
}

func backfillLockedReason(kind string) string {
	switch kind {
	case BackfillFuture:
		return "hari ini atau setelahnya — bukan data historis"
	case BackfillBeforeJoin:
		return "sebelum tanggal masuk karyawan"
	case BackfillClosed:
		return "cabang tutup"
	case BackfillPunch:
		return "sudah ada absen (data asli)"
	case BackfillLeave:
		return "sudah tercatat libur"
	case BackfillManual:
		return "sudah dikoreksi manual"
	}
	return "tidak dapat diubah"
}

// ── Month grid ───────────────────────────────────────────────────────────────

type BackfillDayInfo struct {
	Date    string `json:"date"`
	Holiday string `json:"holiday,omitempty"` // public holiday name
}

type BackfillOverride struct {
	Score int    `json:"score"`
	Note  string `json:"note"`
	SetBy string `json:"set_by"`
	SetAt string `json:"set_at"`
}

type BackfillEmployee struct {
	ID         pgtype.UUID       `json:"id"`
	Code       string            `json:"employee_code"`
	Name       string            `json:"full_name"`
	BranchID   pgtype.UUID       `json:"branch_id"`
	BranchName string            `json:"branch_name"`
	JoinDate   string            `json:"join_date"`
	Score      int               `json:"score"`  // stored score (override included)
	Points     int               `json:"points"` // violation points this month
	Grade      string            `json:"grade"`
	Override   *BackfillOverride `json:"override"`
	Days       []string          `json:"days"` // kind per day of the month, in order
}

type BackfillLeaveType struct {
	ID        pgtype.UUID `json:"id"`
	Name      string      `json:"name"`
	UsesQuota bool        `json:"uses_quota"`
}

type BackfillPayrollPeriod struct {
	Month     string `json:"month"`
	StartDate string `json:"start_date"`
	EndDate   string `json:"end_date"`
	Status    string `json:"status"` // open | closed | paid
	Lines     int    `json:"lines"`
}

type BackfillMonth struct {
	Month          string                  `json:"month"`
	Today          string                  `json:"today"`
	Days           []BackfillDayInfo       `json:"days"`
	Employees      []BackfillEmployee      `json:"employees"`
	LeaveTypes     []BackfillLeaveType     `json:"leave_types"`
	PayrollPeriods []BackfillPayrollPeriod `json:"payroll_periods"`
}

// BackfillFilter narrows the grid. EmployeeIDs (used by apply) wins over the rest.
type BackfillFilter struct {
	BranchID    pgtype.UUID
	Search      string
	EmployeeIDs []pgtype.UUID
}

// ParseBackfillMonth reads "YYYY-MM" as the first of the month and refuses a
// month that has not started.
func ParseBackfillMonth(s string) (time.Time, error) {
	m, err := time.Parse("2006-01", strings.TrimSpace(s))
	if err != nil {
		return time.Time{}, fmt.Errorf("%w: format bulan harus YYYY-MM", ErrInvalidBackfill)
	}
	if m.After(MonthStart(TodayWIB())) {
		return time.Time{}, fmt.Errorf("%w: bulan %s belum dimulai", ErrInvalidBackfill, s)
	}
	return m, nil
}

// LoadBackfillMonth builds the grid for a month: active employees with every
// day classified, the stored score and any override.
func LoadBackfillMonth(ctx context.Context, conn db.DBTX, q *db.Queries, month time.Time, f BackfillFilter) (*BackfillMonth, error) {
	from := MonthStart(month)
	to := from.AddDate(0, 1, -1)
	today := TodayWIB()
	pgFrom, pgTo := pgtype.Date{Time: from, Valid: true}, pgtype.Date{Time: to, Valid: true}

	out := &BackfillMonth{
		Month: from.Format("2006-01"), Today: today.Format("2006-01-02"),
		Days: []BackfillDayInfo{}, Employees: []BackfillEmployee{},
		LeaveTypes: []BackfillLeaveType{}, PayrollPeriods: []BackfillPayrollPeriod{},
	}

	holidays := map[string]string{}
	hrows, err := conn.Query(ctx, `SELECT date, name FROM public_holidays WHERE date >= $1 AND date <= $2`, pgFrom, pgTo)
	if err != nil {
		return nil, err
	}
	for hrows.Next() {
		var d pgtype.Date
		var name string
		if err := hrows.Scan(&d, &name); err != nil {
			hrows.Close()
			return nil, err
		}
		holidays[d.Time.Format("2006-01-02")] = name
	}
	hrows.Close()
	if err := hrows.Err(); err != nil {
		return nil, err
	}
	var dates []time.Time
	for d := from; !d.After(to); d = d.AddDate(0, 0, 1) {
		dates = append(dates, d)
		out.Days = append(out.Days, BackfillDayInfo{Date: d.Format("2006-01-02"), Holiday: holidays[d.Format("2006-01-02")]})
	}

	// The score labelled month (and its override) covers the points period —
	// the payroll cut-off window — so its points are summed over that window.
	pFrom, pTo, err := PointPeriodRangeFor(ctx, q, from)
	if err != nil {
		return nil, err
	}
	args := []any{pgFrom, pgtype.Date{Time: pFrom, Valid: true}, pgtype.Date{Time: pTo, Valid: true}}
	conds := []string{"e.status = 'active'"}
	if len(f.EmployeeIDs) > 0 {
		args = append(args, f.EmployeeIDs)
		conds = append(conds, fmt.Sprintf("e.id = ANY($%d)", len(args)))
	} else {
		if f.BranchID.Valid {
			args = append(args, f.BranchID)
			conds = append(conds, fmt.Sprintf("e.branch_id = $%d", len(args)))
		}
		if s := strings.TrimSpace(f.Search); s != "" {
			args = append(args, "%"+strings.ToLower(s)+"%")
			conds = append(conds, fmt.Sprintf("(lower(e.full_name) LIKE $%d OR lower(e.employee_code) LIKE $%d)", len(args), len(args)))
		}
	}
	erows, err := conn.Query(ctx, `
		SELECT e.id, e.employee_code, e.full_name, e.branch_id, COALESCE(b.name, ''), e.join_date,
		       COALESCE(s.score, 100),
		       COALESCE((SELECT SUM(v.points) FROM performance_violations v
		                 WHERE v.employee_id = e.id AND v.date >= $2 AND v.date < $3), 0)::int,
		       o.score, o.note, COALESCE(u.username, ''), o.set_at
		FROM employees e
		LEFT JOIN branches b ON b.id = e.branch_id
		LEFT JOIN performance_scores s ON s.employee_id = e.id AND s.period_month = $1
		LEFT JOIN performance_score_overrides o ON o.employee_id = e.id AND o.period_month = $1
		LEFT JOIN users u ON u.id = o.set_by
		WHERE `+strings.Join(conds, " AND ")+`
		ORDER BY COALESCE(b.name, ''), e.full_name`, args...)
	if err != nil {
		return nil, err
	}
	idx := map[[16]byte]int{}
	joins := map[[16]byte]time.Time{}
	var ids []pgtype.UUID
	for erows.Next() {
		var e BackfillEmployee
		var join pgtype.Date
		var score, points int32
		var oScore pgtype.Int4
		var oNote pgtype.Text
		var oBy string
		var oAt pgtype.Timestamptz
		if err := erows.Scan(&e.ID, &e.Code, &e.Name, &e.BranchID, &e.BranchName, &join, &score, &points,
			&oScore, &oNote, &oBy, &oAt); err != nil {
			erows.Close()
			return nil, err
		}
		e.Score, e.Points = int(score), int(points)
		e.JoinDate = join.Time.Format("2006-01-02")
		if oScore.Valid {
			e.Override = &BackfillOverride{Score: int(oScore.Int32), Note: oNote.String, SetBy: oBy}
			if oAt.Valid {
				e.Override.SetAt = oAt.Time.Format(time.RFC3339)
			}
		}
		idx[e.ID.Bytes] = len(out.Employees)
		joins[e.ID.Bytes] = join.Time
		ids = append(ids, e.ID)
		out.Employees = append(out.Employees, e)
	}
	erows.Close()
	if err := erows.Err(); err != nil {
		return nil, err
	}

	states := map[[16]byte]map[string]BackfillDayState{}
	if len(ids) > 0 {
		rrows, err := conn.Query(ctx, `
			SELECT ar.employee_id, ar.date, ar.status, ar.is_backfill,
			       (ar.check_in IS NOT NULL OR ar.check_out IS NOT NULL OR EXISTS (
			          SELECT 1 FROM attendance_punches p WHERE p.employee_id = ar.employee_id AND p.work_date = ar.date))
			FROM attendance_records ar
			WHERE ar.date >= $1 AND ar.date <= $2 AND ar.employee_id = ANY($3)`, pgFrom, pgTo, ids)
		if err != nil {
			return nil, err
		}
		for rrows.Next() {
			var emp pgtype.UUID
			var d pgtype.Date
			st := BackfillDayState{Exists: true}
			if err := rrows.Scan(&emp, &d, &st.Status, &st.IsBackfill, &st.HasPunch); err != nil {
				rrows.Close()
				return nil, err
			}
			m := states[emp.Bytes]
			if m == nil {
				m = map[string]BackfillDayState{}
				states[emp.Bytes] = m
			}
			m[d.Time.Format("2006-01-02")] = st
		}
		rrows.Close()
		if err := rrows.Err(); err != nil {
			return nil, err
		}
	}

	// Days each branch was closed (branch NULL = every branch).
	closures, err := q.ListBranchClosuresInRange(ctx, &db.ListBranchClosuresInRangeParams{FromDate: pgFrom, ToDate: pgTo})
	if err != nil {
		return nil, err
	}
	closedAll := map[string]bool{}
	closedBranch := map[[16]byte]map[string]bool{}
	for _, c := range closures {
		key := c.Date.Time.Format("2006-01-02")
		if !c.BranchID.Valid {
			closedAll[key] = true
			continue
		}
		if closedBranch[c.BranchID.Bytes] == nil {
			closedBranch[c.BranchID.Bytes] = map[string]bool{}
		}
		closedBranch[c.BranchID.Bytes][key] = true
	}

	scale, err := LoadGradeScale(ctx, q)
	if err != nil {
		return nil, err
	}
	for id, i := range idx {
		e := &out.Employees[i]
		e.Days = make([]string, len(dates))
		for j, d := range dates {
			key := d.Format("2006-01-02")
			closed := closedAll[key] || (e.BranchID.Valid && closedBranch[e.BranchID.Bytes][key])
			e.Days[j] = BackfillKind(states[id][key], d, joins[id], today, closed)
		}
		if t := scale.Resolve(pgtype.Int4{Int32: int32(e.Score), Valid: true}); t != nil {
			e.Grade = t.Label
		}
	}

	lts, err := q.ListActiveLeaveTypes(ctx)
	if err != nil {
		return nil, err
	}
	for _, lt := range lts {
		out.LeaveTypes = append(out.LeaveTypes, BackfillLeaveType{ID: lt.ID, Name: lt.Name, UsesQuota: lt.UsesQuota})
	}

	prows, err := conn.Query(ctx, `
		SELECT pp.period_month, pp.start_date, pp.end_date, pp.status,
		       (SELECT count(*) FROM payroll_lines pl WHERE pl.payroll_period_id = pp.id)::int
		FROM payroll_periods pp
		WHERE pp.start_date <= $2 AND pp.end_date >= $1
		ORDER BY pp.start_date`, pgFrom, pgTo)
	if err != nil {
		return nil, err
	}
	defer prows.Close()
	for prows.Next() {
		var pm, ps, pe pgtype.Date
		var p BackfillPayrollPeriod
		var lines int32
		if err := prows.Scan(&pm, &ps, &pe, &p.Status, &lines); err != nil {
			return nil, err
		}
		p.Month, p.StartDate, p.EndDate, p.Lines = pm.Time.Format("2006-01"), ps.Time.Format("2006-01-02"), pe.Time.Format("2006-01-02"), int(lines)
		out.PayrollPeriods = append(out.PayrollPeriods, p)
	}
	return out, prows.Err()
}

// ── Apply / preview ──────────────────────────────────────────────────────────

type BackfillDayChange struct {
	EmployeeID string `json:"employee_id"`
	Date       string `json:"date"`
	Set        string `json:"set"` // present | absent | leave | clear
}

type BackfillOverrideChange struct {
	EmployeeID string `json:"employee_id"`
	Score      *int   `json:"score"` // null = remove the override
	Note       string `json:"note"`
}

type BackfillInput struct {
	Month       string                   `json:"month"`
	Days        []BackfillDayChange      `json:"days"`
	Overrides   []BackfillOverrideChange `json:"overrides"`
	LeaveTypeID string                   `json:"leave_type_id"` // required when a day is set to leave
	// Times: check-in / check-out set by hand (fine control, backfill_times.go).
	Times []BackfillTimeChange `json:"times"`
	// Username is who is saving, for the per-day log lines — set by the server.
	Username string `json:"-"`
}

type BackfillSkip struct {
	EmployeeID string `json:"employee_id"`
	FullName   string `json:"full_name"`
	Date       string `json:"date,omitempty"`
	Set        string `json:"set"`
	Reason     string `json:"reason"`
}

type BackfillScoreChange struct {
	EmployeeID   pgtype.UUID `json:"employee_id"`
	EmployeeCode string      `json:"employee_code"`
	FullName     string      `json:"full_name"`
	BranchName   string      `json:"branch_name"`
	ScoreBefore  int         `json:"score_before"`
	ScoreAfter   int         `json:"score_after"`
	GradeBefore  string      `json:"grade_before"`
	GradeAfter   string      `json:"grade_after"`
	Touched      bool        `json:"touched"` // false = only re-evaluated with the month
}

type BackfillResult struct {
	Month            string                  `json:"month"`
	Present          int                     `json:"present"`
	Absent           int                     `json:"absent"`
	Leave            int                     `json:"leave"`
	Cleared          int                     `json:"cleared"`
	Times            int                     `json:"times"` // days whose check-in/out was set by hand
	Unchanged        int                     `json:"unchanged"`
	OverridesSet     int                     `json:"overrides_set"`
	OverridesCleared int                     `json:"overrides_cleared"`
	Skipped          []BackfillSkip          `json:"skipped"`
	Employees        []BackfillScoreChange   `json:"employees"`
	PayrollPeriods   []BackfillPayrollPeriod `json:"payroll_periods"`
	Applied          bool                    `json:"applied"`
}

type parsedDay struct {
	emp  pgtype.UUID
	date time.Time
	set  string
}

type parsedOverride struct {
	emp   pgtype.UUID
	score *int
	note  string
}

func parseBackfillInput(in BackfillInput) (time.Time, []parsedDay, []parsedOverride, error) {
	month, err := ParseBackfillMonth(in.Month)
	if err != nil {
		return time.Time{}, nil, nil, err
	}
	if len(in.Days) == 0 && len(in.Overrides) == 0 && len(in.Times) == 0 {
		return time.Time{}, nil, nil, fmt.Errorf("%w: tidak ada perubahan", ErrInvalidBackfill)
	}
	if len(in.Days) > backfillMaxDays {
		return time.Time{}, nil, nil, fmt.Errorf("%w: maksimal %d hari per penyimpanan", ErrInvalidBackfill, backfillMaxDays)
	}
	if len(in.Overrides) > backfillMaxOverrides {
		return time.Time{}, nil, nil, fmt.Errorf("%w: maksimal %d skor per penyimpanan", ErrInvalidBackfill, backfillMaxOverrides)
	}
	parseEmp := func(s string) (pgtype.UUID, error) {
		id, err := uuid.Parse(strings.TrimSpace(s))
		if err != nil {
			return pgtype.UUID{}, fmt.Errorf("%w: karyawan tidak valid", ErrInvalidBackfill)
		}
		return pgtype.UUID{Bytes: id, Valid: true}, nil
	}

	// Last entry per employee-day wins.
	byKey := map[string]parsedDay{}
	var order []string
	for _, c := range in.Days {
		emp, err := parseEmp(c.EmployeeID)
		if err != nil {
			return time.Time{}, nil, nil, err
		}
		d, err := time.Parse("2006-01-02", strings.TrimSpace(c.Date))
		if err != nil {
			return time.Time{}, nil, nil, fmt.Errorf("%w: tanggal %q tidak valid", ErrInvalidBackfill, c.Date)
		}
		if MonthStart(d) != month {
			return time.Time{}, nil, nil, fmt.Errorf("%w: tanggal %s di luar bulan %s", ErrInvalidBackfill, c.Date, month.Format("2006-01"))
		}
		switch c.Set {
		case BackfillSetPresent, BackfillSetAbsent, BackfillSetLeave, BackfillSetClear:
		default:
			return time.Time{}, nil, nil, fmt.Errorf("%w: isian %q tidak dikenal", ErrInvalidBackfill, c.Set)
		}
		key := fmt.Sprintf("%x|%s", emp.Bytes, d.Format("2006-01-02"))
		if _, ok := byKey[key]; !ok {
			order = append(order, key)
		}
		byKey[key] = parsedDay{emp: emp, date: d, set: c.Set}
	}
	days := make([]parsedDay, 0, len(order))
	for _, k := range order {
		days = append(days, byKey[k])
	}
	// Per employee in date order, so leave allowance is drawn chronologically.
	sort.SliceStable(days, func(i, j int) bool {
		if days[i].emp.Bytes != days[j].emp.Bytes {
			return fmt.Sprintf("%x", days[i].emp.Bytes) < fmt.Sprintf("%x", days[j].emp.Bytes)
		}
		return days[i].date.Before(days[j].date)
	})

	var ovs []parsedOverride
	seen := map[[16]byte]int{}
	if len(in.Overrides) > 0 && !month.Before(MonthStart(TodayWIB())) {
		return time.Time{}, nil, nil, fmt.Errorf("%w: skor bulan berjalan tidak dapat ditetapkan — isi kehadirannya saja", ErrInvalidBackfill)
	}
	for _, o := range in.Overrides {
		emp, err := parseEmp(o.EmployeeID)
		if err != nil {
			return time.Time{}, nil, nil, err
		}
		po := parsedOverride{emp: emp, score: o.Score, note: strings.TrimSpace(o.Note)}
		if o.Score != nil {
			if *o.Score < 0 || *o.Score > 100 {
				return time.Time{}, nil, nil, fmt.Errorf("%w: skor harus 0–100", ErrInvalidBackfill)
			}
			if po.note == "" {
				return time.Time{}, nil, nil, fmt.Errorf("%w: alasan / sumber data skor wajib diisi", ErrInvalidBackfill)
			}
		}
		if i, ok := seen[emp.Bytes]; ok {
			ovs[i] = po
			continue
		}
		seen[emp.Bytes] = len(ovs)
		ovs = append(ovs, po)
	}
	return month, days, ovs, nil
}

// RunBackfill validates and writes a backfill for one month, re-evaluates it,
// and reports every score that moved. With commit=false it is a dry run: the
// same work inside a transaction that is always rolled back, so the preview is
// exactly what "Simpan" will do.
func RunBackfill(ctx context.Context, pool *pgxpool.Pool, in BackfillInput, userID pgtype.UUID, username string, commit bool) (*BackfillResult, error) {
	month, _, _, err := parseBackfillInput(in)
	if err != nil {
		return nil, err // refuse bad input before opening a transaction
	}
	if _, err := parseBackfillTimes(in, month); err != nil {
		return nil, err
	}
	in.Username = username
	tx, err := pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	qtx := db.New(pool).WithTx(tx)

	res, err := RunBackfillTx(ctx, tx, qtx, in, userID)
	if err != nil || !commit {
		return res, err
	}
	_ = LogActivity(ctx, qtx, LogParams{
		UserID:     uuid.UUID(userID.Bytes),
		Username:   username,
		Action:     "UPDATE",
		EntityType: "attendance_backfill",
		Description: fmt.Sprintf("Data historis %s: %d hadir, %d alpa, %d libur, %d dikembalikan otomatis, %d jam diubah, %d skor ditetapkan, %d skor dihapus, %d dilewati",
			res.Month, res.Present, res.Absent, res.Leave, res.Cleared, res.Times, res.OverridesSet, res.OverridesCleared, len(res.Skipped)),
	})
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	res.Applied = true
	return res, nil
}

// RunBackfillTx does the work of RunBackfill on a transaction the caller owns
// (and commits or rolls back).
func RunBackfillTx(ctx context.Context, tx pgx.Tx, qtx *db.Queries, in BackfillInput, userID pgtype.UUID) (*BackfillResult, error) {
	month, days, ovs, err := parseBackfillInput(in)
	if err != nil {
		return nil, err
	}
	times, err := parseBackfillTimes(in, month)
	if err != nil {
		return nil, err
	}

	var leaveType *db.LeaveType
	for _, d := range days {
		if d.set != BackfillSetLeave {
			continue
		}
		id, perr := uuid.Parse(strings.TrimSpace(in.LeaveTypeID))
		if perr != nil {
			return nil, fmt.Errorf("%w: pilih jenis libur untuk hari Libur", ErrInvalidBackfill)
		}
		lt, lerr := qtx.GetLeaveTypeByID(ctx, pgtype.UUID{Bytes: id, Valid: true})
		if errors.Is(lerr, pgx.ErrNoRows) || (lerr == nil && !lt.IsActive) {
			return nil, fmt.Errorf("%w: jenis libur tidak ditemukan atau tidak aktif", ErrInvalidBackfill)
		}
		if lerr != nil {
			return nil, lerr
		}
		leaveType = lt
		break
	}

	// Who is involved, and the grid as it stands for them.
	involved := map[[16]byte]pgtype.UUID{}
	for _, d := range days {
		involved[d.emp.Bytes] = d.emp
	}
	for _, o := range ovs {
		involved[o.emp.Bytes] = o.emp
	}
	for _, t := range times {
		involved[t.emp.Bytes] = t.emp
	}
	ids := make([]pgtype.UUID, 0, len(involved))
	for _, id := range involved {
		ids = append(ids, id)
	}
	grid, err := LoadBackfillMonth(ctx, tx, qtx, month, BackfillFilter{EmployeeIDs: ids})
	if err != nil {
		return nil, err
	}
	emps := map[[16]byte]*BackfillEmployee{}
	for i := range grid.Employees {
		emps[grid.Employees[i].ID.Bytes] = &grid.Employees[i]
	}

	scoresBefore, err := monthScores(ctx, tx, month)
	if err != nil {
		return nil, err
	}

	res := &BackfillResult{Month: month.Format("2006-01"), Skipped: []BackfillSkip{},
		Employees: []BackfillScoreChange{}, PayrollPeriods: grid.PayrollPeriods}
	skip := func(emp pgtype.UUID, date, set, reason string) {
		name := ""
		if e := emps[emp.Bytes]; e != nil {
			name = e.Name
		}
		res.Skipped = append(res.Skipped, BackfillSkip{EmployeeID: uuid.UUID(emp.Bytes).String(), FullName: name, Date: date, Set: set, Reason: reason})
	}

	daysWritten := false
	for _, d := range days {
		dateStr := d.date.Format("2006-01-02")
		e := emps[d.emp.Bytes]
		if e == nil {
			skip(d.emp, dateStr, d.set, "karyawan tidak ditemukan atau tidak aktif")
			continue
		}
		kind := e.Days[d.date.Day()-1]
		if !BackfillEditable(kind) {
			skip(d.emp, dateStr, d.set, backfillLockedReason(kind))
			continue
		}
		pgDate := pgtype.Date{Time: d.date, Valid: true}
		switch d.set {
		case BackfillSetPresent, BackfillSetAbsent:
			if (d.set == BackfillSetPresent && kind == BackfillPresentSet) ||
				(d.set == BackfillSetAbsent && (kind == BackfillAbsentSet || kind == BackfillAbsent)) {
				res.Unchanged++
				continue
			}
			if err := writeBackfillDay(ctx, tx, d.emp, pgDate, d.set); err != nil {
				return nil, err
			}
			if d.set == BackfillSetPresent {
				res.Present++
			} else {
				res.Absent++
			}
		case BackfillSetClear:
			if kind != BackfillPresentSet && kind != BackfillAbsentSet {
				res.Unchanged++
				continue
			}
			if err := clearBackfillDay(ctx, tx, qtx, d.emp, pgDate); err != nil {
				return nil, err
			}
			res.Cleared++
		case BackfillSetLeave:
			reason, err := backfillLeaveDay(ctx, qtx, d.emp, d.date, leaveType, userID)
			if err != nil {
				return nil, err
			}
			if reason != "" {
				skip(d.emp, dateStr, d.set, reason)
				continue
			}
			res.Leave++
		}
		daysWritten = true
	}

	for _, t := range times {
		dateStr := t.date.Format("2006-01-02")
		e := emps[t.emp.Bytes]
		if e == nil {
			skip(t.emp, dateStr, "time", "karyawan tidak ditemukan atau tidak aktif")
			continue
		}
		if reason := backfillTimeLockedReason(e.Days[t.date.Day()-1]); reason != "" {
			skip(t.emp, dateStr, "time", reason)
			continue
		}
		reason, err := applyBackfillTime(ctx, tx, qtx, t, userID, in.Username)
		if err != nil {
			return nil, err
		}
		if reason != "" {
			skip(t.emp, dateStr, "time", reason)
			continue
		}
		res.Times++
		daysWritten = true
	}

	for _, o := range ovs {
		if emps[o.emp.Bytes] == nil {
			skip(o.emp, "", "score", "karyawan tidak ditemukan atau tidak aktif")
			continue
		}
		pm := pgtype.Date{Time: month, Valid: true}
		if o.score == nil {
			if err := qtx.DeletePerformanceScoreOverride(ctx, &db.DeletePerformanceScoreOverrideParams{EmployeeID: o.emp, PeriodMonth: pm}); err != nil {
				return nil, err
			}
			res.OverridesCleared++
			continue
		}
		if err := qtx.UpsertPerformanceScoreOverride(ctx, &db.UpsertPerformanceScoreOverrideParams{
			EmployeeID: o.emp, PeriodMonth: pm, Score: int32(*o.score), Note: o.note, SetBy: userID,
		}); err != nil {
			return nil, err
		}
		res.OverridesSet++
	}

	if daysWritten {
		if from, to, ok := EvaluationRange(month); ok {
			if err := ReevaluateRange(ctx, qtx, from, to); err != nil {
				return nil, err
			}
		}
	}
	for _, o := range ovs {
		if emps[o.emp.Bytes] == nil {
			continue
		}
		if err := RecomputeScore(ctx, qtx, o.emp, month); err != nil {
			return nil, err
		}
	}

	scoresAfter, err := monthScores(ctx, tx, month)
	if err != nil {
		return nil, err
	}
	if err := fillScoreChanges(ctx, tx, qtx, res, involved, scoresBefore, scoresAfter); err != nil {
		return nil, err
	}
	return res, nil
}

// writeBackfillDay stores a historical present / absent day. The WHERE on the
// conflict branch re-checks, at write time, that the stored row is still one a
// backfill may replace (no punch times, absent or already backfilled).
func writeBackfillDay(ctx context.Context, tx pgx.Tx, emp pgtype.UUID, date pgtype.Date, status string) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO attendance_records (id, employee_id, date, status, is_backfill, note)
		VALUES (gen_random_uuid(), $1, $2, $3, true, $4)
		ON CONFLICT (employee_id, date) DO UPDATE SET
		    status = EXCLUDED.status, is_backfill = true, note = EXCLUDED.note,
		    is_late = false, late_minutes = 0, is_early_leave = false, early_leave_minutes = 0,
		    is_missing_checkout = false, is_missing_checkin = false, is_no_punch = false,
		    is_half_day = false, half_day_lost_minutes = 0, half_day_type = NULL,
		    is_leave_punch = false, excused_by = NULL, review_resolved = false
		WHERE attendance_records.check_in IS NULL AND attendance_records.check_out IS NULL
		  AND (attendance_records.status = 'absent' OR attendance_records.is_backfill)`,
		emp, date, status, backfillNote)
	return err
}

// clearBackfillDay removes a backfilled day so re-evaluation judges it like any
// day without a record. A row a manual violation still points at is turned
// back into a plain absence instead of being deleted.
func clearBackfillDay(ctx context.Context, tx pgx.Tx, qtx *db.Queries, emp pgtype.UUID, date pgtype.Date) error {
	rec, err := qtx.GetAttendanceRecordByEmployeeDate(ctx, &db.GetAttendanceRecordByEmployeeDateParams{EmployeeID: emp, Date: date})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := qtx.DeleteAutoViolationsByRecord(ctx, rec.ID); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `
		DELETE FROM attendance_records ar
		WHERE ar.id = $1 AND ar.is_backfill AND ar.check_in IS NULL AND ar.check_out IS NULL
		  AND NOT EXISTS (SELECT 1 FROM performance_violations v WHERE v.attendance_record_id = ar.id)`, rec.ID)
	if err != nil || tag.RowsAffected() > 0 {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE attendance_records SET status = 'absent', is_backfill = false, note = NULL
		WHERE id = $1 AND is_backfill AND check_in IS NULL AND check_out IS NULL`, rec.ID)
	return err
}

// backfillLeaveDay records one day of leave the normal way: a backdated
// request approved at once through ApproveLeave (allowance and Alpha checks
// included). It returns a skip reason, or "" when the day was recorded.
func backfillLeaveDay(ctx context.Context, qtx *db.Queries, emp pgtype.UUID, date time.Time, lt *db.LeaveType, userID pgtype.UUID) (string, error) {
	pgDate := pgtype.Date{Time: date, Valid: true}
	reason := ""
	err := qtx.Savepoint(ctx, func(sq *db.Queries) error {
		overlaps, err := sq.ListOverlappingRequests(ctx, &db.ListOverlappingRequestsParams{EmployeeID: emp, StartDate: pgDate, EndDate: pgDate})
		if err != nil {
			return err
		}
		if len(overlaps) > 0 {
			reason = "sudah ada pengajuan libur aktif di tanggal ini"
			return errBackfillSkip
		}
		count, err := ComputeLeaveDayCount(ctx, sq, branchForEmployee(ctx, sq, emp), date, date)
		if err != nil {
			return err
		}
		if count <= 0 {
			reason = "bukan hari kerja"
			return errBackfillSkip
		}
		req, err := sq.CreateLeaveRequest(ctx, &db.CreateLeaveRequestParams{
			EmployeeID: emp, LeaveTypeID: lt.ID, StartDate: pgDate, EndDate: pgDate,
			DayCount: int32(count), Reason: pgtype.Text{String: backfillNote, Valid: true},
			CreatedBy: userID, IsBackdated: true,
		})
		if err != nil {
			return err
		}
		_, err = ApproveLeaveWith(ctx, sq, req, lt, userID, pgtype.Text{String: "Data historis — disetujui superuser", Valid: true}, ApproveOptions{Historical: true})
		if errors.Is(err, ErrQuotaExceeded) {
			reason = err.Error()
			return errBackfillSkip
		}
		return err
	})
	if errors.Is(err, errBackfillSkip) {
		return reason, nil
	}
	return "", err
}

var errBackfillSkip = errors.New("backfill skip")

func fillScoreChanges(ctx context.Context, tx pgx.Tx, qtx *db.Queries, res *BackfillResult, touched map[[16]byte]pgtype.UUID,
	before, after map[[16]byte]int) error {
	scale, err := LoadGradeScale(ctx, qtx)
	if err != nil {
		return err
	}
	grade := func(s int) string {
		if t := scale.Resolve(pgtype.Int4{Int32: int32(s), Valid: true}); t != nil {
			return t.Label
		}
		return ""
	}
	score := func(m map[[16]byte]int, id [16]byte) int {
		if s, ok := m[id]; ok {
			return s
		}
		return 100
	}
	ids := map[[16]byte]bool{}
	for id := range touched {
		ids[id] = true
	}
	for id := range after {
		if score(before, id) != after[id] {
			ids[id] = true
		}
	}
	for id := range ids {
		c := BackfillScoreChange{EmployeeID: pgtype.UUID{Bytes: id, Valid: true}}
		if err := tx.QueryRow(ctx, `SELECT e.employee_code, e.full_name, COALESCE(b.name, '')
			FROM employees e LEFT JOIN branches b ON b.id = e.branch_id WHERE e.id = $1`, c.EmployeeID).
			Scan(&c.EmployeeCode, &c.FullName, &c.BranchName); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			return err
		}
		_, c.Touched = touched[id]
		c.ScoreBefore, c.ScoreAfter = score(before, id), score(after, id)
		c.GradeBefore, c.GradeAfter = grade(c.ScoreBefore), grade(c.ScoreAfter)
		res.Employees = append(res.Employees, c)
	}
	sort.Slice(res.Employees, func(i, j int) bool {
		a, b := res.Employees[i], res.Employees[j]
		if a.Touched != b.Touched {
			return a.Touched
		}
		return a.FullName < b.FullName
	})
	return nil
}

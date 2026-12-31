package service

import (
	"context"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Who is expected at work on a day, and whether they have turned up — the
// roster view behind the kiosk's "Kehadiran Hari Ini" grouping and the web
// "Per Shift / Divisi" view. Unlike the attendance list it starts from the
// roster, not from attendance_records, so someone who has not punched yet is a
// row ("belum datang") instead of being absent from the list.

// Arrival states, in the order an HR user wants to read them.
const (
	ArrivalNotArrived = "not_arrived" // rostered, shift has started, no check-in
	ArrivalUpcoming   = "upcoming"    // rostered, shift has not started yet
	ArrivalArrived    = "arrived"     // checked in
	ArrivalLeave      = "leave"       // approved leave (libur) for the day
	ArrivalClosed     = "closed"      // branch closed that day (branch_closures), no check-in
	ArrivalNoShift    = "no_shift"    // not rostered and not checked in
)

// ArrivalState classifies one employee's day. shiftStart is the first
// segment's start on the day's date in WIB (nil = not rostered); now is the
// current instant. A past date never reads "upcoming". A public holiday is a
// normal work day; only a closed branch excuses the day.
func ArrivalState(checkedIn bool, status string, onLeave, closed bool, shiftStart *time.Time, now time.Time) string {
	switch {
	case checkedIn:
		return ArrivalArrived
	case onLeave || status == "leave":
		return ArrivalLeave
	case closed || status == "closed" || status == "holiday":
		return ArrivalClosed
	case shiftStart == nil:
		return ArrivalNoShift
	case now.Before(*shiftStart):
		return ArrivalUpcoming
	default:
		return ArrivalNotArrived
	}
}

// ShiftStartOn puts a shift's TIME start on date (a WIB business date).
func ShiftStartOn(date time.Time, start pgtype.Time) *time.Time {
	if !start.Valid {
		return nil
	}
	us := start.Microseconds
	t := time.Date(date.Year(), date.Month(), date.Day(), 0, 0, 0, 0, WIB).Add(time.Duration(us) * time.Microsecond)
	return &t
}

// FormatClock renders a TIME as "HH:MM"; "" when NULL.
func FormatClock(t pgtype.Time) string {
	if !t.Valid {
		return ""
	}
	m := t.Microseconds / 60_000_000
	return time.Date(0, 1, 1, int(m/60), int(m%60), 0, 0, time.UTC).Format("15:04")
}

// RosterShift is the shift an employee is rostered on for the day.
type RosterShift struct {
	ID    string `json:"id"`
	Code  string `json:"code"`
	Name  string `json:"name"`
	Start string `json:"start"` // "07:00" — first segment
	End   string `json:"end"`   // "15:00" — last segment
	Color string `json:"color"`
}

// RosterDivision is the division the day counts towards: the assignment's
// override, else the employee's home division.
type RosterDivision struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type RosterEntry struct {
	EmployeeID     string          `json:"employee_id"`
	EmployeeCode   string          `json:"employee_code"`
	FullName       string          `json:"full_name"`
	BranchID       string          `json:"branch_id"`
	BranchName     string          `json:"branch_name"`
	FacePhotoPath  *string         `json:"face_photo_path"`
	Shift          *RosterShift    `json:"shift"`
	Division       *RosterDivision `json:"division"`
	Status         *string         `json:"status"` // attendance_records.status, nil = no record
	CheckIn        *time.Time      `json:"check_in"`
	CheckOut       *time.Time      `json:"check_out"`
	CheckInSource  *string         `json:"check_in_source"`
	CheckOutSource *string         `json:"check_out_source"`
	IsLate         bool            `json:"is_late"`
	LateMinutes    int             `json:"late_minutes"`
	IsEarlyLeave   bool            `json:"is_early_leave"`
	LeaveTypeName  *string         `json:"leave_type_name"`
	Arrival        string          `json:"arrival"`
	// Minutes since the shift started, for a not_arrived row; 0 otherwise.
	MinutesOverdue int `json:"minutes_overdue"`
}

// RosterDayJoins is the FROM tail both roster queries share: for employee e on
// date $date it joins the day's assignment, shift, division and record, plus
// the approved leave covering the day. Callers bind the date as named.
const RosterDayJoins = `
LEFT JOIN shift_assignments sa ON sa.employee_id = e.id AND sa.date = $date
LEFT JOIN attendance_records ar ON ar.employee_id = e.id AND ar.date = $date
LEFT JOIN shift_definitions sd ON sd.id = COALESCE(ar.served_shift_id, sa.shift_id)
LEFT JOIN divisions dv ON dv.id = COALESCE(sa.division_id, e.division_id)
LEFT JOIN LATERAL (
  SELECT lt.name FROM leave_requests lr JOIN leave_types lt ON lt.id = lr.leave_type_id
  WHERE lr.employee_id = e.id AND lr.status = 'approved'
    AND lr.start_date <= $date AND lr.end_date >= $date
  LIMIT 1) lv ON true`

// ClosedOnDateSQL is true when employee e's branch is closed on $date (its own
// closure or a company-wide one). Bind $date as for RosterDayJoins.
const ClosedOnDateSQL = `EXISTS (SELECT 1 FROM branch_closures bc
  WHERE bc.date = $date AND (bc.branch_id IS NULL OR bc.branch_id = e.branch_id))`

// LoadRoster returns every active employee (of branchID, or all branches when
// branchID is invalid) for date, with the day's shift, division, record and
// arrival state.
func LoadRoster(ctx context.Context, pool *pgxpool.Pool, branchID pgtype.UUID, date, now time.Time) ([]RosterEntry, error) {
	pgDate := pgtype.Date{Time: date, Valid: true}

	rows, err := pool.Query(ctx, `
SELECT e.id::text, e.employee_code, e.full_name, e.branch_id::text, b.name,
       (SELECT fp.photo_path FROM employee_face_photos fp WHERE fp.employee_id = e.id
        ORDER BY fp.captured_at DESC, fp.created_at DESC LIMIT 1),
       sd.id::text, sd.code, sd.name, sd.start1, COALESCE(sd.end2, sd.end1), sd.color,
       dv.id::text, dv.name,
       ar.status, ar.check_in, ar.check_out, ar.check_in_source, ar.check_out_source,
       COALESCE(ar.is_late, false), COALESCE(ar.late_minutes, 0), COALESCE(ar.is_early_leave, false),
       lv.name, `+bindDate(ClosedOnDateSQL, "$1")+`
FROM employees e
JOIN branches b ON b.id = e.branch_id`+bindDate(RosterDayJoins, "$1")+`
WHERE e.status = 'active' AND ($2::uuid IS NULL OR e.branch_id = $2)
ORDER BY b.name, e.full_name`, pgDate, branchID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []RosterEntry{}
	for rows.Next() {
		var (
			x                                RosterEntry
			face                             pgtype.Text
			shID, shCode, shName, shColor    pgtype.Text
			shStart, shEnd                   pgtype.Time
			dvID, dvName                     pgtype.Text
			status, inSrc, outSrc, leaveName pgtype.Text
			checkIn, checkOut                pgtype.Timestamptz
			lateMin                          int32
			closed                           bool
		)
		if err := rows.Scan(&x.EmployeeID, &x.EmployeeCode, &x.FullName, &x.BranchID, &x.BranchName, &face,
			&shID, &shCode, &shName, &shStart, &shEnd, &shColor, &dvID, &dvName,
			&status, &checkIn, &checkOut, &inSrc, &outSrc,
			&x.IsLate, &lateMin, &x.IsEarlyLeave, &leaveName, &closed); err != nil {
			return nil, err
		}
		x.LateMinutes = int(lateMin)
		x.FacePhotoPath = textOrNil(face)
		if shID.Valid {
			x.Shift = &RosterShift{ID: shID.String, Code: shCode.String, Name: shName.String,
				Start: FormatClock(shStart), End: FormatClock(shEnd), Color: shColor.String}
		}
		if dvID.Valid {
			x.Division = &RosterDivision{ID: dvID.String, Name: dvName.String}
		}
		x.Status = textOrNil(status)
		x.CheckInSource, x.CheckOutSource = textOrNil(inSrc), textOrNil(outSrc)
		x.LeaveTypeName = textOrNil(leaveName)
		if checkIn.Valid {
			t := checkIn.Time
			x.CheckIn = &t
		}
		if checkOut.Valid {
			t := checkOut.Time
			x.CheckOut = &t
		}
		var start *time.Time
		if x.Shift != nil {
			start = ShiftStartOn(date, shStart)
		}
		// present without a punch (Dinas Luar, a manual "hadir") has arrived too.
		x.Arrival = ArrivalState(x.CheckIn != nil || status.String == "present", status.String, leaveName.Valid, closed, start, now)
		if x.Arrival == ArrivalNotArrived {
			x.MinutesOverdue = int(now.Sub(*start).Minutes())
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// bindDate substitutes the $date placeholder in RosterDayJoins with the
// caller's positional parameter.
func bindDate(sql, param string) string { return strings.ReplaceAll(sql, "$date", param) }

// BindRosterDate is bindDate for callers outside the package.
func BindRosterDate(sql, param string) string { return bindDate(sql, param) }

func textOrNil(t pgtype.Text) *string {
	if !t.Valid {
		return nil
	}
	s := t.String
	return &s
}

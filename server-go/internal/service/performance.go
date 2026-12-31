package service

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"inventory-app/server-go/internal/db"
)

// Performance scoring engine. The pure selection/score helpers are DB-free and
// unit-tested; the Evaluate* / Recompute* functions walk the DB and are shared by
// the nightly reconciliation tick, the manual backfill endpoint, and the
// attendance manual-correction re-evaluation.

// ── Pure helpers (DB-free, testable) ─────────────────────────────────────────

// ThresholdPolicy is the minimal view of a threshold-based policy (late /
// early_leave) used by the pure selection logic.
type ThresholdPolicy struct {
	ID        pgtype.UUID
	Threshold int // threshold_minutes
	Points    int
}

// selectHighestThreshold returns the policy with the highest threshold that is
// still <= minutes, or (nil, false) when none match. Only ONE policy is ever
// returned — e.g. with a >=15 (2pt) and a >=60 (5pt) policy, a 70-minute late
// selects only the 5pt policy, not both.
func selectHighestThreshold(minutes int, policies []ThresholdPolicy) (ThresholdPolicy, bool) {
	var best ThresholdPolicy
	found := false
	for _, p := range policies {
		if p.Threshold <= minutes {
			if !found || p.Threshold > best.Threshold {
				best = p
				found = true
			}
		}
	}
	return best, found
}

// SelectLatePolicy picks the single applicable late policy for a record that is
// `lateMinutes` minutes late, using the highest-matching-threshold rule.
func SelectLatePolicy(lateMinutes int, policies []ThresholdPolicy) (ThresholdPolicy, bool) {
	return selectHighestThreshold(lateMinutes, policies)
}

// SelectEarlyLeavePolicy picks the single applicable early-leave policy for a
// record that left `earlyLeaveMinutes` early, using the highest-matching-threshold
// rule.
func SelectEarlyLeavePolicy(earlyLeaveMinutes int, policies []ThresholdPolicy) (ThresholdPolicy, bool) {
	return selectHighestThreshold(earlyLeaveMinutes, policies)
}

// ComputeScore returns the materialized monthly score: max(0, 100 - totalPoints).
func ComputeScore(totalPoints int) int {
	score := 100 - totalPoints
	if score < 0 {
		return 0
	}
	return score
}

// MonthlyCapReached reports whether a policy capped at maxOccurrences (NULL =
// unlimited, modelled as a non-valid pgtype.Int4 by the caller) has already been
// applied `existing` times this month and may not be applied again.
func MonthlyCapReached(maxOccurrences *int, existing int) bool {
	if maxOccurrences == nil {
		return false // unlimited
	}
	return existing >= *maxOccurrences
}

// LeaveViolationRule names the performance rule a day of approved leave falls
// under, or "" when it carries no points: sick leave without a doctor's note →
// 'sick_no_note'; unpaid leave outside the days-off allowance → 'unpaid_leave'.
func LeaveViolationRule(isPaid, usesQuota, requiresDoctorNote, hasDoctorNote bool) string {
	if requiresDoctorNote && !hasDoctorNote {
		return "sick_no_note"
	}
	if !isPaid && !usesQuota {
		return "unpaid_leave"
	}
	return ""
}

// ── DB-touching engine ───────────────────────────────────────────────────────

// firstOfMonth returns the first day (UTC, time-zeroed) of the month containing d.
func firstOfMonth(d time.Time) time.Time {
	return time.Date(d.Year(), d.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// ── Points period ────────────────────────────────────────────────────────────
//
// The performance score follows the payroll cut-off C (Kebijakan HRD: 26 → 25):
// the score labelled M covers C+1 of M-1 to C of M — the same window as the
// payroll period's pay cuts and the leave allowance, so every figure on a
// payroll line is judged over one window and the score is final when payroll
// runs. Cut-off 0 = calendar month. performance_scores.period_month and
// performance_score_overrides.period_month hold the label (first of M).

// PointPeriod returns the label and the dates [from, to) of the points period
// that d falls in.
func PointPeriod(d time.Time, cutoff int) (label, from, to time.Time) {
	label = LeavePeriodOf(dateOnlyUTC(d), cutoff)
	from, to = LeavePeriodRange(label, cutoff)
	return label, from, to
}

// PointPeriodRange returns the dates [from, to) of the points period labelled month.
func PointPeriodRange(month time.Time, cutoff int) (time.Time, time.Time) {
	return LeavePeriodRange(month, cutoff)
}

// PointPeriodRangeFor is PointPeriodRange with the configured cut-off.
func PointPeriodRangeFor(ctx context.Context, q *db.Queries, month time.Time) (time.Time, time.Time, error) {
	cutoff, err := LeaveCutoffDay(ctx, q)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	from, to := PointPeriodRange(month, cutoff)
	return from, to, nil
}

// evalSettings are the settings one evaluation pass needs, read once.
type evalSettings struct {
	graceDays int // absence grace per points period (hr_settings)
	cutoff    int // payroll cut-off day the points period follows
	batch     BatchAttendance
}

func loadEvalSettings(ctx context.Context, qtx *db.Queries) (evalSettings, error) {
	cutoff, err := LeaveCutoffDay(ctx, qtx)
	if err != nil {
		return evalSettings{}, err
	}
	batch, err := LoadBatchAttendance(ctx, qtx)
	if err != nil {
		return evalSettings{}, err
	}
	return evalSettings{graceDays: AbsenceGraceDays(ctx, qtx), cutoff: cutoff, batch: batch}, nil
}

// thresholdPoliciesFromRows converts active threshold policy rows into the pure
// ThresholdPolicy slice used by the selection helpers.
func thresholdPoliciesFromRows(rows []*db.PerformancePolicy) []ThresholdPolicy {
	out := make([]ThresholdPolicy, 0, len(rows))
	for _, p := range rows {
		thr := 0
		if p.ThresholdMinutes.Valid {
			thr = int(p.ThresholdMinutes.Int32)
		}
		out = append(out, ThresholdPolicy{ID: p.ID, Threshold: thr, Points: int(p.Points)})
	}
	return out
}

// maxOccPtr converts a nullable max_occurrences_per_month column into the *int the
// pure cap predicate expects (nil = unlimited).
func maxOccPtr(v pgtype.Int4) *int {
	if !v.Valid {
		return nil
	}
	n := int(v.Int32)
	return &n
}

// applyAutoViolation inserts one auto violation for a record/policy if the
// per-period cap (max_occurrences_per_month, counted over the points period)
// allows it. Insert is idempotent via the UNIQUE(policy_id,
// attendance_record_id) constraint (ON CONFLICT DO NOTHING).
func applyAutoViolation(ctx context.Context, qtx *db.Queries, es evalSettings, rec *db.AttendanceRecord, policyID pgtype.UUID, points int, maxOcc pgtype.Int4) error {
	if cap := maxOccPtr(maxOcc); cap != nil {
		_, from, to := PointPeriod(rec.Date.Time, es.cutoff)
		count, err := qtx.CountPolicyOccurrencesInPeriod(ctx, &db.CountPolicyOccurrencesInPeriodParams{
			PolicyID:   policyID,
			EmployeeID: rec.EmployeeID,
			FromDate:   pgtype.Date{Time: from, Valid: true},
			ToDate:     pgtype.Date{Time: to, Valid: true},
		})
		if err != nil {
			return err
		}
		// Subtract any existing violation for THIS record/policy so an idempotent
		// re-run does not falsely count itself toward the cap.
		// (ON CONFLICT DO NOTHING already makes the insert a no-op if it exists.)
		if MonthlyCapReached(cap, int(count)) {
			return nil
		}
	}

	return qtx.InsertAutoViolation(ctx, &db.InsertAutoViolationParams{
		EmployeeID:         rec.EmployeeID,
		PolicyID:           policyID,
		AttendanceRecordID: rec.ID,
		Date:               rec.Date,
		Points:             int32(points),
		Note:               pgtype.Text{},
	})
}

// AbsenceGraceDays returns the configured monthly absence grace (hr_settings).
// Each month the first `grace` unexcused-absence days carry no performance
// violation; only absences beyond the grace lower the score. Missing settings
// (or a read error) fall back to 0 so behaviour degrades to "penalize every
// absence" rather than silently skipping all of them.
func AbsenceGraceDays(ctx context.Context, q *db.Queries) int {
	s, err := q.GetHRSettings(ctx)
	if err != nil || s == nil {
		return 0
	}
	if s.AbsenceGraceDays < 0 {
		return 0
	}
	return int(s.AbsenceGraceDays)
}

// evaluateRecord matches one finalized attendance record against all active
// policies and inserts the resulting auto violations. It does NOT recompute the
// score; callers batch that per employee+month.
//
// es.graceDays is the absence grace: an 'absent' record only produces an
// absent_no_leave violation once the employee already has that many earlier
// absent days in the same points period.
func evaluateRecord(ctx context.Context, qtx *db.Queries, rec *db.AttendanceRecord, es evalSettings) error {
	// A batch branch's day not yet covered by a fingerprint import has no data
	// to judge; it is evaluated when the import arrives (ApplyBatchImport).
	if es.batch.Pending(rec.EmployeeID, rec.Date.Time) {
		return nil
	}

	// half_day — a manual correction reclassifies a partial day. Its own policy
	// applies INSTEAD of the late / early_leave rules (those are skipped below), so
	// the day is not penalized twice. The policy is chosen by the half-day type:
	// 'late' (late arrival) → 'half_day_late', 'early' (early departure) →
	// 'half_day_early'. First active matching policy applies (no threshold), like
	// missing_checkout.
	if rec.IsHalfDay {
		halfDayType := "late"
		if rec.HalfDayType.Valid && rec.HalfDayType.String != "" {
			halfDayType = rec.HalfDayType.String
		}
		rows, err := qtx.ListActivePerformancePoliciesByRule(ctx, "half_day_"+halfDayType)
		if err != nil {
			return err
		}
		if len(rows) > 0 {
			p := rows[0]
			if err := applyAutoViolation(ctx, qtx, es, rec, p.ID, int(p.Points), p.MaxOccurrencesPerMonth); err != nil {
				return err
			}
		}
	}

	// late (skipped for half-day records — replaced by the half_day rule above)
	if !rec.IsHalfDay && rec.IsLate && rec.LateMinutes > 0 {
		rows, err := qtx.ListActivePerformancePoliciesByRule(ctx, "late")
		if err != nil {
			return err
		}
		if pol, ok := SelectLatePolicy(int(rec.LateMinutes), thresholdPoliciesFromRows(rows)); ok {
			max := maxOccForPolicy(rows, pol.ID)
			if err := applyAutoViolation(ctx, qtx, es, rec, pol.ID, pol.Points, max); err != nil {
				return err
			}
		}
	}

	// early_leave (skipped for half-day records)
	if !rec.IsHalfDay && rec.IsEarlyLeave && rec.EarlyLeaveMinutes > 0 {
		rows, err := qtx.ListActivePerformancePoliciesByRule(ctx, "early_leave")
		if err != nil {
			return err
		}
		if pol, ok := SelectEarlyLeavePolicy(int(rec.EarlyLeaveMinutes), thresholdPoliciesFromRows(rows)); ok {
			max := maxOccForPolicy(rows, pol.ID)
			if err := applyAutoViolation(ctx, qtx, es, rec, pol.ID, pol.Points, max); err != nil {
				return err
			}
		}
	}

	// missing_checkout — first active policy applies (no threshold).
	if rec.IsMissingCheckout {
		rows, err := qtx.ListActivePerformancePoliciesByRule(ctx, "missing_checkout")
		if err != nil {
			return err
		}
		if len(rows) > 0 {
			p := rows[0]
			if err := applyAutoViolation(ctx, qtx, es, rec, p.ID, int(p.Points), p.MaxOccurrencesPerMonth); err != nil {
				return err
			}
		}
	}

	// missing_checkin — only an evening punch (check-out without a check-in). First
	// active policy applies (no threshold), mirroring missing_checkout.
	if rec.IsMissingCheckin {
		rows, err := qtx.ListActivePerformancePoliciesByRule(ctx, "missing_checkin")
		if err != nil {
			return err
		}
		if len(rows) > 0 {
			p := rows[0]
			if err := applyAutoViolation(ctx, qtx, es, rec, p.ID, int(p.Points), p.MaxOccurrencesPerMonth); err != nil {
				return err
			}
		}
	}

	// no_punch — present but no punches at all (forgot to check in and out). First
	// active policy applies (no threshold).
	if rec.IsNoPunch {
		rows, err := qtx.ListActivePerformancePoliciesByRule(ctx, "no_punch")
		if err != nil {
			return err
		}
		if len(rows) > 0 {
			p := rows[0]
			if err := applyAutoViolation(ctx, qtx, es, rec, p.ID, int(p.Points), p.MaxOccurrencesPerMonth); err != nil {
				return err
			}
		}
	}

	// Leave days. Days off drawn from the monthly allowance and paid/normative
	// leave carry no points (Ketentuan Tambahan 7). Kebijakan HRD penalises two
	// kinds of leave day: 'unpaid_leave' — Izin Satu Hari, a day off outside the
	// employee's days-off plan — and 'sick_no_note' — sick leave without a
	// doctor's note. First active policy of each rule applies, per day.
	if rec.Status == "leave" {
		lv, err := qtx.GetApprovedLeaveOnDate(ctx, &db.GetApprovedLeaveOnDateParams{
			EmployeeID: rec.EmployeeID,
			Day:        rec.Date,
		})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err == nil && lv != nil {
			rule := LeaveViolationRule(lv.IsPaid, lv.UsesQuota, lv.RequiresDoctorNote, lv.HasDoctorNote)
			if rule != "" {
				rows, err := qtx.ListActivePerformancePoliciesByRule(ctx, rule)
				if err != nil {
					return err
				}
				if len(rows) > 0 {
					p := rows[0]
					if err := applyAutoViolation(ctx, qtx, es, rec, p.ID, int(p.Points), p.MaxOccurrencesPerMonth); err != nil {
						return err
					}
				}
			}
		}
	}

	// absent_no_leave — status 'absent' (a 'leave' status carries no violation).
	// Grace: the first `graceDays` absent days of each points period are free;
	// this record only produces a violation once at least `graceDays` earlier
	// absent days already exist in the same period.
	if rec.Status == "absent" {
		rows, err := qtx.ListActivePerformancePoliciesByRule(ctx, "absent_no_leave")
		if err != nil {
			return err
		}
		if len(rows) > 0 {
			_, periodStart, _ := PointPeriod(rec.Date.Time, es.cutoff)
			priorAbsent, err := qtx.CountAbsentDaysBeforeInPeriod(ctx, &db.CountAbsentDaysBeforeInPeriodParams{
				EmployeeID:  rec.EmployeeID,
				PeriodStart: pgtype.Date{Time: periodStart, Valid: true},
				BeforeDate:  rec.Date,
			})
			if err != nil {
				return err
			}
			if int(priorAbsent) >= es.graceDays {
				p := rows[0]
				if err := applyAutoViolation(ctx, qtx, es, rec, p.ID, int(p.Points), p.MaxOccurrencesPerMonth); err != nil {
					return err
				}
			}
		}

		// consecutive_absent — extra penalty for being absent several scheduled work
		// days in a row. Each active policy fires ONCE, on the day the streak first
		// reaches its threshold day-count (threshold_minutes reused as days, default
		// 2). Multiple policies allow escalating thresholds (e.g. a 2-day and a 5-day
		// rule). The insert is idempotent per (policy, record).
		consecPolicies, err := qtx.ListActivePerformancePoliciesByRule(ctx, "consecutive_absent")
		if err != nil {
			return err
		}
		if len(consecPolicies) > 0 {
			streak, err := qtx.CountConsecutiveAbsentDays(ctx, &db.CountConsecutiveAbsentDaysParams{
				EmployeeID: rec.EmployeeID,
				Date:       rec.Date,
			})
			if err != nil {
				return err
			}
			for _, p := range consecPolicies {
				days := 2
				if p.ThresholdMinutes.Valid && p.ThresholdMinutes.Int32 > 0 {
					days = int(p.ThresholdMinutes.Int32)
				}
				if int(streak) == days {
					if err := applyAutoViolation(ctx, qtx, es, rec, p.ID, int(p.Points), p.MaxOccurrencesPerMonth); err != nil {
						return err
					}
				}
			}
		}
	}

	return nil
}

// maxOccForPolicy finds the max_occurrences column for a policy id within a row
// set (used after the pure selection picked one of them).
func maxOccForPolicy(rows []*db.PerformancePolicy, id pgtype.UUID) pgtype.Int4 {
	for _, p := range rows {
		if p.ID == id {
			return p.MaxOccurrencesPerMonth
		}
	}
	return pgtype.Int4{}
}

// EvaluateDay evaluates every finalized attendance record on `date`, inserting
// auto violations and recomputing each affected employee's points-period score.
func EvaluateDay(ctx context.Context, qtx *db.Queries, date time.Time) error {
	dateOnly := time.Date(date.Year(), date.Month(), date.Day(), 0, 0, 0, 0, time.UTC)
	pgDate := pgtype.Date{Time: dateOnly, Valid: true}

	recs, err := qtx.ListAttendanceRecordsForDate(ctx, pgDate)
	if err != nil {
		return err
	}

	es, err := loadEvalSettings(ctx, qtx)
	if err != nil {
		return err
	}

	affected := map[[16]byte]pgtype.UUID{}
	for _, rec := range recs {
		if err := evaluateRecord(ctx, qtx, rec, es); err != nil {
			return err
		}
		affected[rec.EmployeeID.Bytes] = rec.EmployeeID
	}

	for _, empID := range affected {
		if err := RecomputeScore(ctx, qtx, empID, dateOnly); err != nil {
			return err
		}
	}
	return nil
}

// EvaluateRange runs EvaluateDay for each day in [from, to] inclusive. Used by the
// manual backfill endpoint.
func EvaluateRange(ctx context.Context, qtx *db.Queries, from, to time.Time) error {
	d := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, time.UTC)
	end := time.Date(to.Year(), to.Month(), to.Day(), 0, 0, 0, 0, time.UTC)
	for !d.After(end) {
		if err := EvaluateDay(ctx, qtx, d); err != nil {
			return err
		}
		d = d.AddDate(0, 0, 1)
	}
	return nil
}

// RecomputeScore sums the employee's violation points in the points period
// that `day` falls in and upserts performance_scores = max(0, 100 - sum) under
// that period's label. `day` may be any date of the period — a period label
// (first of M) is itself inside period M, so passing a label works too.
func RecomputeScore(ctx context.Context, qtx *db.Queries, employeeID pgtype.UUID, day time.Time) error {
	cutoff, err := LeaveCutoffDay(ctx, qtx)
	if err != nil {
		return err
	}
	label, from, to := PointPeriod(day, cutoff)
	monthStart := pgtype.Date{Time: label, Valid: true}

	total, err := qtx.SumViolationPointsInPeriod(ctx, &db.SumViolationPointsInPeriodParams{
		EmployeeID: employeeID,
		FromDate:   pgtype.Date{Time: from, Valid: true},
		ToDate:     pgtype.Date{Time: to, Valid: true},
	})
	if err != nil {
		return err
	}
	score := int32(ComputeScore(int(total)))

	// A superuser's historical override (migration 096) wins over the points:
	// the month predates the system, so its violations are not the record.
	ov, err := qtx.GetPerformanceScoreOverride(ctx, &db.GetPerformanceScoreOverrideParams{
		EmployeeID: employeeID, PeriodMonth: monthStart,
	})
	switch {
	case err == nil:
		score = ov.Score
	case !errors.Is(err, pgx.ErrNoRows):
		return err
	}

	_, err = qtx.UpsertPerformanceScore(ctx, &db.UpsertPerformanceScoreParams{
		EmployeeID:  employeeID,
		PeriodMonth: monthStart,
		Score:       score,
	})
	return err
}

// DeleteAutoViolationsForRecord deletes the auto violations of a single
// attendance record and re-evaluates that record, then recomputes the employee's
// points-period score. Called after a manual attendance correction (prompt 04 PUT).
func DeleteAutoViolationsForRecord(ctx context.Context, qtx *db.Queries, rec *db.AttendanceRecord) error {
	if err := qtx.DeleteAutoViolationsByRecord(ctx, rec.ID); err != nil {
		return err
	}
	es, err := loadEvalSettings(ctx, qtx)
	if err != nil {
		return err
	}
	if err := evaluateRecord(ctx, qtx, rec, es); err != nil {
		return err
	}
	return RecomputeScore(ctx, qtx, rec.EmployeeID, rec.Date.Time)
}

// RefreshPeriodScores re-evaluates the points period labelled month from the
// current attendance (never past yesterday) so every score of the pay period
// is recomputed from scratch: stale penalties go, late-arriving punches and
// corrections count. Payroll runs it before freezing grades, so a line never
// grades on a score that only drifted out of date.
func RefreshPeriodScores(ctx context.Context, qtx *db.Queries, month time.Time) error {
	from, to, ok, err := EvaluationPeriodRange(ctx, qtx, month)
	if err != nil || !ok {
		return err
	}
	return ReevaluateRange(ctx, qtx, from, to)
}

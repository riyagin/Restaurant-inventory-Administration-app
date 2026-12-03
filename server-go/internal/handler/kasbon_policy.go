package handler

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"inventory-app/server-go/internal/db"
	"inventory-app/server-go/internal/policy"
	"inventory-app/server-go/internal/policy/catalog"
	"inventory-app/server-go/internal/service"
)

// policyRefusal answers a policy refusal with 422; false when err is some
// other error (the caller then answers 500).
func policyRefusal(w http.ResponseWriter, err error) bool {
	return respondPolicyRefusal(w, err)
}

// kasbonFacts gathers what Kebijakan Kasbon judges. excludeID is the kasbon
// being edited (zero UUID on create).
func (h *KasbonHandler) kasbonFacts(r *http.Request, emp *db.GetEmployeeByIDRow, excludeID pgtype.UUID,
	requestDate time.Time, amount int64, installments []service.InstallmentInput) (catalog.KasbonRequestFacts, error) {
	ctx := r.Context()
	if !excludeID.Valid {
		excludeID = pgtype.UUID{Valid: true}
	}
	open, err := h.queries.CountOpenKasbonsForEmployee(ctx, &db.CountOpenKasbonsForEmployeeParams{
		EmployeeID: emp.ID, ExcludeID: excludeID,
	})
	if err != nil {
		return catalog.KasbonRequestFacts{}, err
	}
	score, err := service.CurrentMonthScore(ctx, h.queries, emp.ID, requestDate)
	if err != nil {
		return catalog.KasbonRequestFacts{}, err
	}
	return catalog.KasbonRequestFacts{
		RequestDate:    requestDate,
		Amount:         amount,
		EmploymentType: emp.EmploymentType,
		OpenKasbons:    int(open),
		Score:          score,
		Installments:   kasbonInstallmentFacts(installments),
	}, nil
}

func kasbonInstallmentFacts(in []service.InstallmentInput) []catalog.KasbonInstallment {
	out := make([]catalog.KasbonInstallment, len(in))
	for i, ins := range in {
		out[i] = catalog.KasbonInstallment{DueMonth: ins.DueMonth, Amount: ins.Amount}
	}
	return out
}

// checkKasbonPolicy runs Kebijakan Kasbon (policy kasbon.request) for a
// request and returns the approval track and the score it was judged on. A
// refusal is a *policy.RefusalError (errors.Is(err, policy.ErrRefused)).
func (h *KasbonHandler) checkKasbonPolicy(r *http.Request, emp *db.GetEmployeeByIDRow, excludeID pgtype.UUID,
	requestDate time.Time, amount int64, installments []service.InstallmentInput) (string, int, error) {
	facts, err := h.kasbonFacts(r, emp, excludeID, requestDate, amount, installments)
	if err != nil {
		return "", 0, err
	}
	d, err := catalog.KasbonRequest.Evaluate(r.Context(), h.queries, facts)
	if err != nil {
		return "", 0, err
	}
	if err := d.Err(); err != nil {
		return "", facts.Score, err
	}
	return d.Outcome, facts.Score, nil
}

// Eligibility — GET /api/hr/kasbons/eligibility?employee_id=
// Previews Kebijakan Kasbon for the form: whether the employee may file
// today, the track, the warnings (rules in 'warn' mode) and the policy as
// configured, so the form can show its limits.
func (h *KasbonHandler) Eligibility(w http.ResponseWriter, r *http.Request) {
	empID, err := parseUUID(strings.TrimSpace(r.URL.Query().Get("employee_id")))
	if err != nil {
		respondError(w, http.StatusBadRequest, "karyawan tidak valid")
		return
	}
	pgEmpID := pgtype.UUID{Bytes: empID, Valid: true}
	if !requireEmployeeInScope(w, r, h.queries, pgEmpID) {
		return
	}
	ctx := r.Context()
	emp, err := h.queries.GetEmployeeByID(ctx, pgEmpID)
	if err != nil {
		respondError(w, http.StatusNotFound, "karyawan tidak ditemukan")
		return
	}
	today := service.TodayWIB()
	facts, err := h.kasbonFacts(r, emp, pgtype.UUID{}, today, 0, nil)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal memeriksa kebijakan kasbon")
		return
	}
	d, err := catalog.KasbonRequest.Evaluate(ctx, h.queries, facts)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal memuat kebijakan kasbon")
		return
	}
	view, err := policy.GetView(ctx, h.queries, catalog.KasbonRequest.Code())
	if err != nil {
		respondError(w, http.StatusInternalServerError, "gagal memuat kebijakan kasbon")
		return
	}
	reason := ""
	if err := d.Err(); err != nil {
		var re *policy.RefusalError
		if !errors.As(err, &re) {
			respondError(w, http.StatusInternalServerError, "gagal memeriksa kebijakan kasbon")
			return
		}
		reason = re.Error()
	}
	respondJSON(w, http.StatusOK, map[string]any{
		"eligible":        d.Allowed(),
		"reason":          reason,
		"violations":      d.Violations,
		"warnings":        d.Warnings,
		"score":           facts.Score,
		"track":           d.Outcome,
		"employment_type": emp.EmploymentType,
		"request_date":    today.Format("2006-01-02"),
		"policy":          view,
	})
}

// buildInstallments validates the split (or builds a single default installment in
// resolution_month) against the total and the resolution window.
func buildInstallments(total int64, requestDate, resolutionMonth time.Time, raw []kasbonInstallmentInput) ([]service.InstallmentInput, error) {
	if len(raw) == 0 {
		return []service.InstallmentInput{{DueMonth: resolutionMonth, Amount: total}}, nil
	}
	out := make([]service.InstallmentInput, 0, len(raw))
	for _, r := range raw {
		dm, err := parseMonth(r.DueMonth)
		if err != nil {
			return nil, errors.New("format bulan cicilan tidak valid")
		}
		out = append(out, service.InstallmentInput{DueMonth: dm, Amount: r.Amount})
	}
	if err := service.ValidateInstallmentSplit(total, requestDate, out); err != nil {
		return nil, err
	}
	return out, nil
}

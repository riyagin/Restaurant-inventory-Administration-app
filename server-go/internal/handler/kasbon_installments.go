package handler

import (
	"errors"
	"time"

	"inventory-app/server-go/internal/service"
)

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

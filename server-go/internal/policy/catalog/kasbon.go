// Package catalog holds the business policies, one file per policy. Each file
// declares the facts the policy judges, its parameters and its rules, and
// registers itself with policy.Register.
//
// Keep this package free of internal/service and internal/handler imports:
// services must be able to check a policy inside their own transactions, so
// the dependency runs service → catalog, never back. Compute what a rule
// needs (scores, counts) before calling Evaluate and pass it in the facts.
package catalog

import (
	"fmt"
	"time"

	"inventory-app/server-go/internal/policy"
)

// Kasbon approval tracks, stored on kasbons.approval_track.
const (
	KasbonTrackPriority   = "priority"   // score ≥ priority_score: approval eased
	KasbonTrackEvaluation = "evaluation" // below it: pending evaluation
)

// KasbonInstallment is one planned salary deduction.
type KasbonInstallment struct {
	DueMonth time.Time
	Amount   int64
}

// KasbonRequestFacts is everything Kebijakan Kasbon judges.
type KasbonRequestFacts struct {
	RequestDate    time.Time
	Amount         int64  // 0 = not known yet (eligibility preview)
	EmploymentType string // employees.employment_type
	OpenKasbons    int    // other pending/approved/processed kasbons
	Score          int    // this month's performance score (100 until evaluated)
	Installments   []KasbonInstallment
}

// KasbonRequest — Kebijakan Kasbon (HRD-AA-001), checked when a kasbon is
// created or edited, previewed by GET /api/hr/kasbons/eligibility, and its
// installments rule re-checked when an approver changes the split.
var KasbonRequest = policy.Register(policy.Def[KasbonRequestFacts]{
	Code:           "kasbon.request",
	Category:       "hr",
	Name:           "Kebijakan Kasbon",
	Description:    "Syarat pengajuan kasbon karyawan (HRD-AA-001): status karyawan, kasbon berjalan, nominal, cicilan, dan nilai poin bulan berjalan.",
	Version:        1,
	RefusalMessage: "pengajuan kasbon tidak memenuhi kebijakan",
	Params: []policy.ParamDef{
		{Key: "window_start_day", Label: "Pengajuan dari tanggal", Unit: "tgl", Kind: policy.KindNumber, Default: 10, Min: 1, Max: 31},
		{Key: "window_end_day", Label: "Pengajuan sampai tanggal", Unit: "tgl", Kind: policy.KindNumber, Default: 20, Min: 1, Max: 31},
		{Key: "max_amount", Label: "Nominal maksimal", Hint: "0 = tanpa batas.", Kind: policy.KindMoney, Default: 500_000, Min: 0},
		{Key: "max_installments", Label: "Maksimal cicilan", Hint: "Cicilan pertama selalu pada bulan pengajuan.", Unit: "kali potong gaji", Kind: policy.KindNumber, Default: 2, Min: 1, Max: 12},
		{Key: "min_score", Label: "Poin minimum", Hint: "Di bawah ini pengajuan ditolak.", Unit: "poin", Kind: policy.KindNumber, Default: 70, Min: 0, Max: 100},
		{Key: "priority_score", Label: "Poin prioritas", Hint: "Mulai poin ini: jalur prioritas. Di bawahnya: menunggu evaluasi.", Unit: "poin", Kind: policy.KindNumber, Default: 90, Min: 0, Max: 100},
	},
	Validate: func(p policy.Params) string {
		if p.Int("window_start_day") > p.Int("window_end_day") {
			return "tanggal awal pengajuan kasbon harus ≤ tanggal akhir"
		}
		if p.Int("min_score") > p.Int("priority_score") {
			return "poin minimum kasbon harus ≤ poin prioritas"
		}
		return ""
	},
	Rules: []policy.Rule[KasbonRequestFacts]{
		{
			Code: "request_window", Name: "Periode pengajuan",
			Description: "Kasbon diajukan antara tanggal awal dan akhir setiap bulan.",
			DefaultMode: policy.ModeWarn, // guidance only since Nov 2026
			Check: func(f KasbonRequestFacts, p policy.Params) string {
				a, b := p.Int("window_start_day"), p.Int("window_end_day")
				if d := int64(f.RequestDate.Day()); d < a || d > b {
					return fmt.Sprintf("pengajuan hanya dibuka tanggal %d–%d setiap bulan", a, b)
				}
				return ""
			},
		},
		{
			Code: "permanent_only", Name: "Hanya karyawan tetap",
			Description: "Kasbon hanya untuk karyawan tetap (PKWTT); kontrak dan masa percobaan tidak.",
			DefaultMode: policy.ModeEnforce,
			Check: func(f KasbonRequestFacts, _ policy.Params) string {
				if f.EmploymentType != "permanent" {
					return "kasbon hanya untuk karyawan tetap (PKWTT)"
				}
				return ""
			},
		},
		{
			Code: "no_open_kasbon", Name: "Tidak ada kasbon berjalan",
			Description: "Karyawan tidak boleh punya kasbon lain yang menunggu, disetujui atau belum lunas.",
			DefaultMode: policy.ModeEnforce,
			Check: func(f KasbonRequestFacts, _ policy.Params) string {
				if f.OpenKasbons > 0 {
					return "karyawan masih memiliki kasbon yang belum lunas atau belum diputuskan"
				}
				return ""
			},
		},
		{
			Code: "max_amount", Name: "Nominal maksimal",
			Description: "Nominal per pengajuan tidak melebihi batas.",
			DefaultMode: policy.ModeEnforce,
			Check: func(f KasbonRequestFacts, p policy.Params) string {
				if max := p.Int("max_amount"); max > 0 && f.Amount > max {
					return fmt.Sprintf("nominal maksimal Rp%s per pengajuan", rupiah(max))
				}
				return ""
			},
		},
		{
			Code: "installments", Name: "Cicilan",
			Description: "Paling banyak N kali potong gaji, dimulai pada bulan pengajuan dan selesai dalam N bulan.",
			DefaultMode: policy.ModeEnforce,
			Check:       checkKasbonInstallments,
		},
		{
			Code: "min_score", Name: "Nilai poin minimum",
			Description: "Nilai poin bulan berjalan harus mencapai poin minimum.",
			DefaultMode: policy.ModeEnforce,
			Check: func(f KasbonRequestFacts, p policy.Params) string {
				if min := p.Int("min_score"); int64(f.Score) < min {
					return fmt.Sprintf("nilai poin bulan ini %d (di bawah %d) — tidak disetujui", f.Score, min)
				}
				return ""
			},
		},
	},
	Outcome: func(f KasbonRequestFacts, p policy.Params) string {
		if int64(f.Score) >= p.Int("priority_score") {
			return KasbonTrackPriority
		}
		return KasbonTrackEvaluation
	},
})

// KasbonInstallmentsRule is the rule re-checked when an approver changes the
// split: policy.Only(KasbonInstallmentsRule).
const KasbonInstallmentsRule = "installments"

func checkKasbonInstallments(f KasbonRequestFacts, p policy.Params) string {
	max := int(p.Int("max_installments"))
	if len(f.Installments) > max {
		return fmt.Sprintf("cicilan maksimal %d kali pemotongan gaji", max)
	}
	reqMonth := firstOfMonth(f.RequestDate)
	startsInRequestMonth := false
	for _, ins := range f.Installments {
		diff := monthsBetween(reqMonth, firstOfMonth(ins.DueMonth))
		if diff < 0 || diff >= max {
			return fmt.Sprintf("pemotongan cicilan dimulai pada bulan pengajuan dan selesai dalam %d bulan", max)
		}
		if diff == 0 {
			startsInRequestMonth = true
		}
	}
	if len(f.Installments) > 0 && !startsInRequestMonth {
		return "pemotongan cicilan pertama harus pada bulan pengajuan"
	}
	return ""
}

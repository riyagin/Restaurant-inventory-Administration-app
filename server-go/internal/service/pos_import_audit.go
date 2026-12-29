package service

import (
	"math"
	"sort"
)

// POS import audit — compares what a POS file said with what the operator
// confirmed, so a manager can check an import was keyed in correctly.
//
// Every amount on the import screen is editable, and the platform commission
// (GoFood, ShopeeFood, …) is driven by a hand-typed "actually received" figure.
// The comparison therefore has three columns per line: the file's figure, the
// figure the commission alone would produce ("expected"), and what was saved.
// Only saved ≠ expected is a manual edit; a difference the commission explains
// is not.
//
// "Expected" mirrors the client's arithmetic in SalesImport.jsx
// (handleApplyCommission) step for step, including JS Math.round, so an
// untouched import compares equal. If that screen's arithmetic changes, this
// must change with it — TestPOSAudit_* pins the cases.

// POSAuditParsed is the slice of a parse result kept for the audit: the
// aggregates only. Transaction rows are the bulk of a parse and are not needed.
type POSAuditParsed struct {
	Filename   string           `json:"filename"`
	Date       string           `json:"date"`
	Dates      []POSDateSummary `json:"dates"`
	Categories []POSCategory    `json:"categories"`
	Payments   []POSPayment     `json:"payments"`
	Total      float64          `json:"total"`
	TotalGross float64          `json:"totalGross"`
	TotalDisc  float64          `json:"totalDisc"`
	TotalBiaya float64          `json:"totalBiaya"`
}

// AuditSnapshot extracts the audited aggregates from a parse result.
func (r *POSParseResult) AuditSnapshot() POSAuditParsed {
	return POSAuditParsed{
		Filename:   r.Filename,
		Date:       r.Date,
		Dates:      r.Dates,
		Categories: r.Categories,
		Payments:   r.Payments,
		Total:      r.Total,
		TotalGross: r.TotalGross,
		TotalDisc:  r.TotalDisc,
		TotalBiaya: r.TotalBiaya,
	}
}

// POSAuditLine is one confirmed line, summed over the file's dates.
type POSAuditLine struct {
	Label     string `json:"label"`
	AccountID string `json:"account_id"`
	Amount    int64  `json:"amount"`
}

// POSCommissionInput is one commission row as the operator entered it.
// PosAmount is the cash figure the commission was measured against at the
// moment "Terapkan Komisi" was pressed — normally the file's net for that
// payment, but different if the cash line had already been edited.
type POSCommissionInput struct {
	PaymentLabel string `json:"payment_label"`
	PosAmount    int64  `json:"pos_amount"`
	RealAmount   int64  `json:"real_amount"`
}

// POSAuditSubmitted is what a confirm saved, kept with the batch so the record
// survives the imports being deleted.
type POSAuditSubmitted struct {
	Dates       []string             `json:"dates"`
	Revenue     []POSAuditLine       `json:"revenue"`
	Cash        []POSAuditLine       `json:"cash"`
	Discount    []POSAuditLine       `json:"discount"`
	Expense     []POSAuditLine       `json:"expense"`
	Commissions []POSCommissionInput `json:"commissions"`
}

// POSAuditRow is one compared line.
type POSAuditRow struct {
	Section       string `json:"section"` // revenue | cash | discount | expense
	Label         string `json:"label"`
	AccountID     string `json:"account_id"`
	FileAmount    int64  `json:"file_amount"`
	CommissionCut int64  `json:"commission_cut"` // file − expected, explained by commission
	Expected      int64  `json:"expected"`
	Saved         int64  `json:"saved"`
	Diff          int64  `json:"diff"` // saved − expected: the manual edit
	Edited        bool   `json:"edited"`
}

// POSAuditCommission is one commission row with what it did.
type POSAuditCommission struct {
	PaymentLabel string  `json:"payment_label"`
	FileAmount   int64   `json:"file_amount"` // the payment's net in the file
	PosAmount    int64   `json:"pos_amount"`  // the base the commission was measured against
	RealAmount   int64   `json:"real_amount"` // typed by the operator: actually received
	Commission   int64   `json:"commission"`
	Percent      float64 `json:"percent"`
	// BaseEdited: the cash line had been changed before the commission was
	// applied, so the commission was measured against an edited figure.
	BaseEdited bool `json:"base_edited"`
}

// POSAudit is the full comparison for one uploaded file.
type POSAudit struct {
	FileDates   []string             `json:"file_dates"`
	SavedDates  []string             `json:"saved_dates"`
	DateChanged bool                 `json:"date_changed"`
	Rows        []POSAuditRow        `json:"rows"`
	Commissions []POSAuditCommission `json:"commissions"`
	EditedCount int                  `json:"edited_count"`
}

// jsRound is JavaScript's Math.round: half rounds towards +∞.
func jsRound(x float64) int64 { return int64(math.Floor(x + 0.5)) }

// auditTolerance absorbs float noise. A one-rupiah edit is not worth flagging.
const auditTolerance = 1

// SummarizePOSSubmission sums a confirm's per-date lines by label, which undoes
// the client's split of a multi-day file across dates.
func SummarizePOSSubmission(dates []string, revenue, cash, discount, expense [][]POSAuditLine, commissions []POSCommissionInput) POSAuditSubmitted {
	sum := func(groups [][]POSAuditLine) []POSAuditLine {
		idx := map[string]int{}
		out := []POSAuditLine{}
		for _, g := range groups {
			for _, l := range g {
				if i, ok := idx[l.Label]; ok {
					out[i].Amount += l.Amount
					out[i].AccountID = l.AccountID
					continue
				}
				idx[l.Label] = len(out)
				out = append(out, l)
			}
		}
		return out
	}
	if commissions == nil {
		commissions = []POSCommissionInput{}
	}
	return POSAuditSubmitted{
		Dates:       dates,
		Revenue:     sum(revenue),
		Cash:        sum(cash),
		Discount:    sum(discount),
		Expense:     sum(expense),
		Commissions: commissions,
	}
}

// ComparePOSImport builds the audit from the parsed file and what was saved.
func ComparePOSImport(p POSAuditParsed, s POSAuditSubmitted) POSAudit {
	a := POSAudit{Rows: []POSAuditRow{}, Commissions: []POSAuditCommission{}}

	// Dates. A single-day file's date is an editable field on the screen.
	if len(p.Dates) > 0 {
		for _, d := range p.Dates {
			a.FileDates = append(a.FileDates, d.Date)
		}
	} else if p.Date != "" {
		a.FileDates = []string{p.Date}
	}
	a.SavedDates = append([]string{}, s.Dates...)
	sort.Strings(a.SavedDates)
	fd := append([]string{}, a.FileDates...)
	sort.Strings(fd)
	a.DateChanged = len(fd) != len(a.SavedDates)
	for i := 0; !a.DateChanged && i < len(fd); i++ {
		a.DateChanged = fd[i] != a.SavedDates[i]
	}

	filePayNet := map[string]int64{}
	for _, pay := range p.Payments {
		filePayNet[pay.Name] = jsRound(pay.Net)
	}

	// Commission rows, as handleApplyCommission reads them.
	type comm struct {
		real int64
		pct  float64
	}
	commByLabel := map[string]comm{}
	for _, c := range s.Commissions {
		base := c.PosAmount
		cm := base - c.RealAmount
		row := POSAuditCommission{
			PaymentLabel: c.PaymentLabel,
			FileAmount:   filePayNet[c.PaymentLabel],
			PosAmount:    base,
			RealAmount:   c.RealAmount,
		}
		row.BaseEdited = absDiff(base, row.FileAmount) > auditTolerance
		if cm > 0 && base > 0 {
			pct := float64(cm) / float64(base)
			commByLabel[c.PaymentLabel] = comm{real: c.RealAmount, pct: pct}
			row.Commission = cm
			row.Percent = math.Round(pct*10000) / 100
		}
		a.Commissions = append(a.Commissions, row)
	}

	add := func(section, label string, file, expected int64, saved POSAuditLine, tol int64) {
		r := POSAuditRow{
			Section:       section,
			Label:         label,
			AccountID:     saved.AccountID,
			FileAmount:    file,
			CommissionCut: file - expected,
			Expected:      expected,
			Saved:         saved.Amount,
			Diff:          saved.Amount - expected,
		}
		r.Edited = absDiff(r.Saved, r.Expected) > tol
		if r.Edited {
			a.EditedCount++
		}
		a.Rows = append(a.Rows, r)
	}
	byLabel := func(lines []POSAuditLine) map[string]POSAuditLine {
		m := map[string]POSAuditLine{}
		for _, l := range lines {
			m[l.Label] = l
		}
		return m
	}

	// Revenue per category: net, less the commission share of each payment
	// that category was paid with.
	savedRev := byLabel(s.Revenue)
	seen := map[string]bool{}
	for _, c := range p.Categories {
		seen[c.Name] = true
		net := jsRound(c.Net)
		expected := net
		cut := 0.0
		for _, bp := range c.ByPayment {
			if cm, ok := commByLabel[bp.Payment]; ok {
				cut += (bp.Gross - bp.Disc) * cm.pct
			}
		}
		if cut > 0 {
			expected = jsRound(float64(net) - cut)
		}
		add("revenue", c.Name, net, expected, savedRev[c.Name], auditTolerance)
	}
	for _, l := range s.Revenue {
		if !seen[l.Label] {
			add("revenue", l.Label, 0, 0, l, auditTolerance)
		}
	}

	// Cash per payment method: the file's net, or the amount actually received
	// when a commission was applied to it.
	savedCash := byLabel(s.Cash)
	seen = map[string]bool{}
	for _, pay := range p.Payments {
		seen[pay.Name] = true
		net := jsRound(pay.Net)
		expected := net
		if cm, ok := commByLabel[pay.Name]; ok {
			expected = cm.real
		}
		add("cash", pay.Name, net, expected, savedCash[pay.Name], auditTolerance)
	}
	for _, l := range s.Cash {
		if !seen[l.Label] {
			add("cash", l.Label, 0, 0, l, auditTolerance)
		}
	}

	// Discount: compared as one total. The screen re-splits it by division,
	// rounding each share, so a rupiah per share is not an edit. Saved
	// discount lines are negative.
	var discSaved int64
	accts := ""
	for _, l := range s.Discount {
		discSaved += absInt64(l.Amount)
		if accts == "" {
			accts = l.AccountID
		}
	}
	discTol := int64(len(s.Discount))
	if discTol < auditTolerance {
		discTol = auditTolerance
	}
	if fileDisc := jsRound(p.TotalDisc); fileDisc != 0 || discSaved != 0 {
		add("discount", "Diskon", fileDisc, fileDisc, POSAuditLine{AccountID: accts, Amount: discSaved}, discTol)
	}

	// Delivery fee ("Biaya Tambahan").
	var biayaSaved int64
	accts = ""
	for _, l := range s.Expense {
		biayaSaved += l.Amount
		if accts == "" {
			accts = l.AccountID
		}
	}
	if fileBiaya := jsRound(p.TotalBiaya); fileBiaya != 0 || biayaSaved != 0 {
		add("expense", "Biaya Tambahan", fileBiaya, fileBiaya, POSAuditLine{AccountID: accts, Amount: biayaSaved}, auditTolerance)
	}

	if a.DateChanged {
		a.EditedCount++
	}
	return a
}

func absInt64(x int64) int64 {
	if x < 0 {
		return -x
	}
	return x
}

func absDiff(a, b int64) int64 { return absInt64(a - b) }

package service

import "testing"

func row(a POSAudit, section, label string) POSAuditRow {
	for _, r := range a.Rows {
		if r.Section == section && r.Label == label {
			return r
		}
	}
	return POSAuditRow{Section: "missing"}
}

// An untouched import with an uneven commission percentage must compare
// equal: "expected" has to round exactly as the import screen does.
func TestPOSAudit_UntouchedWithCommissionIsClean(t *testing.T) {
	p := POSAuditParsed{
		Date: "2026-06-01",
		Categories: []POSCategory{
			{Name: "Food", Net: 123457, ByPayment: []POSByPayment{{Payment: "GoFood", Gross: 100001}, {Payment: "Cash", Gross: 23456}}},
			{Name: "Drink", Net: 33333, ByPayment: []POSByPayment{{Payment: "GoFood", Gross: 33333}}},
		},
		Payments: []POSPayment{{Name: "GoFood", Net: 133334}, {Name: "Cash", Net: 23456}},
	}
	// 133.334 → 104.003 received: 22.0005…% — rounding matters.
	comm := []POSCommissionInput{{PaymentLabel: "GoFood", PosAmount: 133334, RealAmount: 104003}}
	pct := float64(133334-104003) / 133334
	food := jsRound(123457 - 100001*pct)
	drink := jsRound(33333 - 33333*pct)

	s := SummarizePOSSubmission([]string{"2026-06-01"},
		[][]POSAuditLine{{{Label: "Food", Amount: food}, {Label: "Drink", Amount: drink}}},
		[][]POSAuditLine{{{Label: "GoFood", Amount: 104003}, {Label: "Cash", Amount: 23456}}},
		nil, nil, comm)
	a := ComparePOSImport(p, s)
	if a.EditedCount != 0 {
		t.Fatalf("untouched import reported %d edits: %+v", a.EditedCount, a.Rows)
	}
	if c := a.Commissions[0]; c.Commission != 29331 || c.BaseEdited {
		t.Errorf("commission = %+v, want 29.331 measured against the file's figure", c)
	}
}

// A multi-day file is split across dates by the screen; the audit sums it
// back. A date that was not in the file is a change.
func TestPOSAudit_MultiDateSumsAndDateChange(t *testing.T) {
	p := POSAuditParsed{
		Dates:      []POSDateSummary{{Date: "2026-06-01"}, {Date: "2026-06-02"}},
		Categories: []POSCategory{{Name: "Food", Net: 1000}},
		Payments:   []POSPayment{{Name: "Cash", Net: 1000}},
	}
	s := SummarizePOSSubmission([]string{"2026-06-02", "2026-06-01"},
		[][]POSAuditLine{{{Label: "Food", Amount: 400}}, {{Label: "Food", Amount: 600}}},
		[][]POSAuditLine{{{Label: "Cash", Amount: 400}}, {{Label: "Cash", Amount: 600}}},
		nil, nil, nil)
	if a := ComparePOSImport(p, s); a.EditedCount != 0 || a.DateChanged {
		t.Fatalf("split file reported edits=%d dateChanged=%v", a.EditedCount, a.DateChanged)
	}

	p.Dates = nil
	p.Date = "2026-06-01"
	s = SummarizePOSSubmission([]string{"2026-06-05"},
		[][]POSAuditLine{{{Label: "Food", Amount: 1000}}},
		[][]POSAuditLine{{{Label: "Cash", Amount: 1000}}}, nil, nil, nil)
	if a := ComparePOSImport(p, s); !a.DateChanged || a.EditedCount != 1 {
		t.Errorf("changed date: dateChanged=%v edits=%d; want true, 1", a.DateChanged, a.EditedCount)
	}
}

// Discount is re-split per division with rounding: a rupiah per share is not
// an edit, a real change is. A line zeroed out (dropped) is an edit.
func TestPOSAudit_DiscountToleranceAndDroppedLine(t *testing.T) {
	p := POSAuditParsed{
		Categories: []POSCategory{{Name: "Food", Net: 5000}, {Name: "Drink", Net: 2000}},
		Payments:   []POSPayment{{Name: "Cash", Net: 7000}},
		TotalDisc:  1000.4,
	}
	rev := [][]POSAuditLine{{{Label: "Food", Amount: 5000}}} // Drink dropped
	cash := [][]POSAuditLine{{{Label: "Cash", Amount: 7000}}}

	split := [][]POSAuditLine{{{Label: "Dapur", Amount: -501}, {Label: "Bar", Amount: -500}}}
	a := ComparePOSImport(p, SummarizePOSSubmission([]string{"x"}, rev, cash, split, nil, nil))
	if r := row(a, "discount", "Diskon"); r.Edited {
		t.Errorf("rounded discount split flagged as edit: %+v", r)
	}
	if r := row(a, "revenue", "Drink"); !r.Edited || r.Saved != 0 || r.Diff != -2000 {
		t.Errorf("dropped line: %+v; want edited, saved 0, diff -2000", r)
	}

	cut := [][]POSAuditLine{{{Label: "Diskon", Amount: -800}}}
	a = ComparePOSImport(p, SummarizePOSSubmission([]string{"x"}, rev, cash, cut, nil, nil))
	if r := row(a, "discount", "Diskon"); !r.Edited || r.Diff != -200 {
		t.Errorf("edited discount: %+v; want edited, diff -200", r)
	}
}

// A commission measured against a cash line that had already been edited is
// flagged on the commission row.
func TestPOSAudit_CommissionOnEditedBase(t *testing.T) {
	p := POSAuditParsed{Payments: []POSPayment{{Name: "ShopeeFood", Net: 100000}}}
	s := SummarizePOSSubmission([]string{"x"}, nil,
		[][]POSAuditLine{{{Label: "ShopeeFood", Amount: 70000}}}, nil, nil,
		[]POSCommissionInput{{PaymentLabel: "ShopeeFood", PosAmount: 90000, RealAmount: 70000}})
	a := ComparePOSImport(p, s)
	if c := a.Commissions[0]; !c.BaseEdited || c.FileAmount != 100000 {
		t.Errorf("commission = %+v; want base_edited against file 100.000", c)
	}
	// Cash itself equals the typed received amount, so it is not a second edit.
	if r := row(a, "cash", "ShopeeFood"); r.Edited {
		t.Errorf("cash row flagged: %+v", r)
	}
}

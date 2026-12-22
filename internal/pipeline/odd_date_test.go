package pipeline

import "testing"

func TestAnOddDateFromTheModelLeavesAStoredDateUnflagged(t *testing.T) {
	for name, confidence := range map[string]string{"sure": "high", "unsure": "low"} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, 0)
			id := e.upload(t, "bill.pdf", pdfOf(billText))
			e.status(t, id, "ready")
			e.jobsIdle(t)
			e.fake.set("date", "01/03/2026")
			e.fake.set("confidence", confidence)
			e.rerun(t, id, "classify")
			e.jobsIdle(t)
			got := e.str(t, `SELECT step || '|' || doc_date FROM documents WHERE id = ?`, id)
			if confidence == "high" && got != "|2024-03-01" || confidence == "low" && got != "retry|2024-03-01" {
				t.Errorf("got %q: the stored date needs nothing from anyone", got)
			}
		})
	}
}

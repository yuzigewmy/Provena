package survey

import (
	"strings"
	"testing"
)

func TestWeightedReliabilityPreservesDiagnosticsWhenUnderTwoRows(t *testing.T) {
	csv := "q1,q2,w\n4,5,1.0\n3,4,\n2,3,-2\n"
	report, err := Analyze(strings.NewReader(csv), Options{
		WeightColumn: "w",
		Reliability:  &ReliabilityOptions{Columns: []string{"q1", "q2"}},
	})
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	if report.Reliability == nil || report.Reliability.Weighted == nil {
		t.Fatalf("expected Reliability.Weighted diagnostics to be populated even with <2 valid weighted rows: %+v", report.Reliability)
	}
	w := report.Reliability.Weighted
	if w.Included != 1 || w.MissingWeight != 1 || w.InvalidWeight != 1 || w.Alpha != nil {
		t.Fatalf("unexpected weighted diagnostics: %+v", w)
	}
}

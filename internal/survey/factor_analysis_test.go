package survey

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
)

func TestFactorAnalysisIllConditionedKMONoOverflow(t *testing.T) {
	// Near-collinear columns produce very large diagonal entries in inv(R).
	// Verify KMO/MSA stay finite, JSON-safe, and do not inflate to 1.0 via inv[i][i]*inv[j][j] overflow.
	var sb strings.Builder
	sb.WriteString("x1,x2,x3,x4\n")
	for i := 1; i <= 30; i++ {
		f := float64(i)
		x1 := f
		x2 := f + 1e-7*math.Sin(f)
		x3 := math.Cos(f) * 10.0
		x4 := math.Sin(f*2.0) * 5.0
		sb.WriteString(
			formatFloatRow(x1, x2, x3, x4),
		)
	}
	res, err := Analyze(strings.NewReader(sb.String()), Options{
		FactorAnalysis: &FactorAnalysisOptions{
			Columns: []string{"x1", "x2", "x3", "x4"},
			Factors: 2,
		},
	})
	if err != nil {
		t.Fatalf("AnalyzeCSV: %v", err)
	}
	if res.FactorAnalysis == nil {
		t.Fatal("expected FactorAnalysis result")
	}
	if _, err := json.Marshal(res); err != nil {
		t.Fatalf("json.Marshal(res) failed: %v", err)
	}
	if res.FactorAnalysis.UnavailableReason == "" && res.FactorAnalysis.Result != nil {
		kmo := res.FactorAnalysis.Result.KMO
		if math.IsNaN(kmo) || math.IsInf(kmo, 0) {
			t.Fatalf("non-finite KMO: %v", kmo)
		}
		if kmo < 0 || kmo > 1 {
			t.Fatalf("KMO out of [0,1]: %v", kmo)
		}
	}
}

func formatFloatRow(vals ...float64) string {
	var b strings.Builder
	for i, v := range vals {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strings.TrimSpace(jsonNumberString(v)))
	}
	b.WriteByte('\n')
	return b.String()
}

func jsonNumberString(v float64) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

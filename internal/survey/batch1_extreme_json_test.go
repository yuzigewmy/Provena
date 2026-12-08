package survey

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
)

func TestMultipleRegressionExtremeScalesJSONSafe(t *testing.T) {
	cases := []struct {
		name string
		csv  string
	}{
		{
			name: "tiny_predictor_scale",
			csv: strings.Join([]string{
				"x1,x2,y",
				"-1.5e-155,0,0",
				"-0.5e-155,1,1",
				"0.5e-155,1,2",
				"1.5e-155,0,1",
			}, "\n"),
		},
		{
			name: "huge_residual_variance",
			csv: strings.Join([]string{
				"x1,x2,y",
				"0,0,0",
				"1e-10,1,1e150",
				"2e-10,1,0",
				"3e-10,0,1e150",
			}, "\n"),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			report, err := Analyze(strings.NewReader(tc.csv), Options{
				MultipleRegression: &MultipleRegressionOptions{
					OutcomeColumn:    "y",
					PredictorColumns: []string{"x1", "x2"},
				},
			})
			if err != nil {
				t.Fatalf("Analyze failed: %v", err)
			}
			if _, err := json.Marshal(report); err != nil {
				t.Fatalf("json.Marshal failed (leaked NaN/Inf): %v", err)
			}
			if report.MultipleRegression == nil {
				t.Fatal("expected MultipleRegression in report")
			}
			mr := report.MultipleRegression
			if mr.Fit != nil {
				if math.IsNaN(mr.Fit.Intercept.StdError) || math.IsInf(mr.Fit.Intercept.StdError, 0) {
					t.Fatalf("non-finite intercept SE: %v", mr.Fit.Intercept.StdError)
				}
				for _, p := range mr.Fit.Predictors {
					if math.IsNaN(p.StdError) || math.IsInf(p.StdError, 0) {
						t.Fatalf("non-finite predictor %s SE: %v", p.Name, p.StdError)
					}
				}
			}
		})
	}
}

func TestPSMExtremePricesJSONSafe(t *testing.T) {
	csv := strings.Join([]string{
		"tc,ch,ex,te",
		"1e308,1e308,1e308,1e308",
		"1.5e308,1.5e308,1.5e308,1.5e308",
	}, "\n")
	report, err := Analyze(strings.NewReader(csv), Options{
		PSM: &PSMOptions{
			TooCheapColumn:     "tc",
			CheapColumn:        "ch",
			ExpensiveColumn:    "ex",
			TooExpensiveColumn: "te",
		},
	})
	if err != nil {
		t.Fatalf("Analyze failed: %v", err)
	}
	if _, err := json.Marshal(report); err != nil {
		t.Fatalf("json.Marshal failed (leaked NaN/Inf): %v", err)
	}
	if report.PSM == nil || report.PSM.Result == nil {
		t.Fatalf("expected finite PSM result, got %+v", report.PSM)
	}
	res := report.PSM.Result
	if res.PME != 1e308 || math.IsInf(res.PME, 0) || math.IsNaN(res.PME) {
		t.Fatalf("PME = %v, want 1e308", res.PME)
	}
}

func TestConjointExtremeRatingsJSONSafe(t *testing.T) {
	// With 4 levels [5e307, 5e307, 5e307, -1.5e308], QR and betas remain finite,
	// while maxU - minU = 2.0e308 overflows to +Inf and must downgrade to OUT_OF_RANGE.
	csv := strings.Join([]string{
		"brand,rating",
		"A,5e307",
		"B,5e307",
		"C,5e307",
		"D,-1.5e308",
	}, "\n")
	report, err := Analyze(strings.NewReader(csv), Options{
		Conjoint: &ConjointOptions{
			RatingColumn:     "rating",
			AttributeColumns: []string{"brand"},
		},
	})
	if err != nil {
		t.Fatalf("Analyze failed: %v", err)
	}
	if _, err := json.Marshal(report); err != nil {
		t.Fatalf("json.Marshal failed (leaked NaN/Inf): %v", err)
	}
	if report.Conjoint == nil {
		t.Fatal("expected Conjoint in report")
	}
	if report.Conjoint.UnavailableReason != "OUT_OF_RANGE" {
		t.Fatalf("UnavailableReason = %q, want OUT_OF_RANGE", report.Conjoint.UnavailableReason)
	}
}

package workbench

import (
	"strings"
	"testing"

	"research-agent/internal/literature"
)

func TestManuscriptCitationSentences(t *testing.T) {
	work := literature.Work{
		DOI: "10.1000/quantum.phase", Title: "Quantum phase transitions",
		Abstract: "Quantum phase boundaries reveal magnetic fluctuations in solid state systems.",
	}
	key := citationKey(work.DOI)
	allowed := map[string]literature.Work{work.DOI: work, "phase": work, key: work}
	for _, marker := range []string{"[@phase]", "[cite:phase]", "\\citep{phase}", "https://doi.org/10.1000/quantum.phase", "10.1000/quantum.phase"} {
		t.Run(marker, func(t *testing.T) {
			draft := "# Manuscript\n\nQuantum phase boundaries constrain magnetic fluctuations. Desert rainfall governs crop yields " + marker + "."
			_, defects := verifyCitationSentences(draft, allowed)
			if len(defects) != 1 || !strings.Contains(defects[0], "第 3 行") || !strings.Contains(defects[0], "citation_claim_mismatch") {
				t.Fatalf("missing claim mismatch at the citing sentence: %v", defects)
			}
		})
	}
	draft := "~~~text\n[@unknown]\n~~~\n\na `[@phase]` code example.\n\nQuantum phase boundaries\ncontrol magnetic fluctuations [@phase; @10.1000/quantum.phase]."
	want := strings.Replace(draft, "[@phase; @10.1000/quantum.phase]", "[@"+key+"; @"+key+"]", 1)
	if normalized, defects := verifyCitationSentences(draft, allowed); len(defects) != 0 || normalized != want {
		t.Fatalf("grouped keys or code spans were mishandled: %q, %v", normalized, defects)
	}
	if _, defects := verifyCitationSentences("Quantum effects [@phase-extra].", allowed); len(defects) != 1 {
		t.Fatal("prefix of a known key was accepted")
	}
	if _, defects := verifyCitationSentences("Desert rainfall governs crop yields. [@phase] Quantum fluctuations follow.", allowed); len(defects) != 1 {
		t.Fatal("citation after the period was attributed to the following sentence")
	}
	if err := checkWorkflowCitations("Quantum effects (https://doi.org/"+work.DOI+").", []reviewSource{{Key: key, DOI: work.DOI}}, true); err != nil {
		t.Fatalf("verified DOI in review: %v", err)
	}
}

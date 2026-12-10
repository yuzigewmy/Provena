package literature

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestQuorumVerifierTwoOfThreePassAndClaimMismatchCatch(t *testing.T) {
	crossrefSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "10.1000%2Freal-kuramoto") || strings.Contains(r.URL.Path, "10.1000/real-kuramoto") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"ok","message-type":"work","message":{"DOI":"10.1000/real-kuramoto","title":["Higher-order Kuramoto synchronization on multilayer networks"],"container-title":["Physical Review E"],"published":{"date-parts":[[2025]]},"author":[{"given":"Ada","family":"Lovelace"}],"abstract":"We study explosive synchronization transitions in multilayer Kuramoto oscillators with simplicial higher-order coupling."}}`))
			return
		}
		if strings.Contains(r.URL.Path, "10.1000%2Fsingle-hit") || strings.Contains(r.URL.Path, "10.1000/single-hit") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"ok","message-type":"work","message":{"DOI":"10.1000/single-hit","title":["Only Crossref Paper"],"published":{"date-parts":[[2024]]}}}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer crossrefSrv.Close()

	openAlexSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "real-kuramoto") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"doi":"https://doi.org/10.1000/real-kuramoto","title":"Higher-order Kuramoto synchronization on multilayer networks","publication_year":2025,"authorships":[{"author":{"display_name":"Ada Lovelace"}}],"abstract_inverted_index":{"Explosive":[0],"Kuramoto":[1],"synchronization":[2],"in":[3],"multilayer":[4],"networks.":[5]}}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer openAlexSrv.Close()

	s2Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "2501.09999") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"title":"Simplicial Percolation Dynamics in Temporal Graphs","year":2025,"venue":"arXiv","abstract":"Percolation thresholds in temporal simplicial complexes.","authors":[{"name":"Alan Turing"}]}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer s2Srv.Close()

	arxivSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.RawQuery, "2501.09999") {
			w.Header().Set("Content-Type", "application/atom+xml")
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><feed><entry><id>http://arxiv.org/abs/2501.09999v1</id><title>Simplicial Percolation Dynamics in Temporal Graphs</title><summary>We derive exact percolation thresholds for temporal simplicial complexes.</summary><published>2025-01-12T00:00:00Z</published><author><name>Alan Turing</name></author></entry></feed>`))
			return
		}
		http.NotFound(w, r)
	}))
	defer arxivSrv.Close()

	v := NewQuorumVerifierWithEndpoints(crossrefSrv.URL, openAlexSrv.URL, s2Srv.URL, arxivSrv.URL)
	ctx := context.Background()

	// 1. 2-of-3 hit (Crossref + OpenAlex) with aligned claim -> PASS.
	res, err := v.VerifyCandidate(ctx, Candidate{
		DOI:          "10.1000/real-kuramoto",
		Title:        "Higher-order Kuramoto synchronization on multilayer networks",
		Authors:      []string{"Ada Lovelace"},
		ClaimContext: "Explosive Kuramoto synchronization emerges in multilayer networks with higher-order coupling.",
	})
	if err != nil || !res.Verified || len(res.HitSources) != 2 || !res.ClaimAligned {
		t.Fatalf("expected 2/3 verified pass, got res=%+v err=%v", res, err)
	}

	// 2. Real DOI with completely unrelated claim -> citation_claim_mismatch!
	badClaim, err := v.VerifyCandidate(ctx, Candidate{
		DOI:          "10.1000/real-kuramoto",
		Title:        "Higher-order Kuramoto synchronization on multilayer networks",
		ClaimContext: "AlphaFold predicts protein folding amino acid tertiary structure accurately.",
	})
	if !errors.Is(err, ErrCitationClaimMismatch) || !badClaim.ClaimMismatch || badClaim.Verified {
		t.Fatalf("expected ErrCitationClaimMismatch, got res=%+v err=%v", badClaim, err)
	}

	// 3. Only 1-of-3 source hit -> ErrQuorumNotMet!
	singleRes, err := v.VerifyCandidate(ctx, Candidate{
		DOI:   "10.1000/single-hit",
		Title: "Only Crossref Paper",
	})
	if !errors.Is(err, ErrQuorumNotMet) || singleRes.Verified {
		t.Fatalf("expected ErrQuorumNotMet for 1/3 hit, got res=%+v err=%v", singleRes, err)
	}

	// 4. arXiv preprint hitting arXiv + S2 -> PASS with [Preprint] tag!
	preRes, err := v.VerifyCandidate(ctx, Candidate{
		ArXivID:      "2501.09999",
		Title:        "Simplicial Percolation Dynamics in Temporal Graphs",
		ClaimContext: "Temporal simplicial complexes exhibit percolation thresholds.",
	})
	if err != nil || !preRes.Verified || !preRes.Work.IsPreprint || !strings.Contains(preRes.Work.Journal, "[Preprint]") {
		t.Fatalf("expected verified arXiv preprint, got res=%+v err=%v", preRes, err)
	}
	preRes, err = v.VerifyCandidate(ctx, Candidate{DOI: "10.48550/arXiv.2501.09999"})
	if err != nil || !preRes.Work.IsPreprint {
		t.Fatalf("arXiv DOI did not use the preprint quorum: %+v, %v", preRes, err)
	}
}

func TestQuorumMergesOnlyCorroboratedMetadata(t *testing.T) {
	doi := "10.1000/spectra"
	paper := Work{DOI: doi, Title: "Molecular spectra in thin films", Authors: []string{"A. Li"}}
	unrelated := Work{DOI: doi, Title: "Geodesic networks on spheres", Abstract: "unrelated abstract"}
	sources := []sourceHit{{source: "crossref", work: unrelated}, {source: "openalex", work: paper}, {source: "semantic_scholar", work: paper}}
	result, err := evaluateQuorum(doi, "", Candidate{}, sources)
	if err != nil || !result.Verified || result.Work.Title != paper.Title || result.Work.Abstract != "" || len(result.Work.VerifiedSources) != 2 {
		t.Fatalf("conflicting registry contaminated verified work: %+v, %v", result, err)
	}
	sources[0].source = "arxiv"
	result, err = evaluateQuorum(doi, "2501.09999", Candidate{Title: unrelated.Title}, sources)
	if !errors.Is(err, ErrQuorumNotMet) || result.Verified {
		t.Fatalf("candidate title or two unofficial records overrode arXiv disagreement: %+v", result)
	}
	sources[0].work = paper
	sources[1].work = unrelated
	result, err = evaluateQuorum(doi, "2501.09999", Candidate{}, sources)
	if err != nil || len(result.Work.VerifiedSources) != 2 || result.Work.Abstract != "" {
		t.Fatalf("arXiv and the second agreeing corroborator: %+v, %v", result, err)
	}
	sources[2].work.Authors = []string{"B. Jones"}
	if _, err := evaluateQuorum(doi, "", Candidate{}, sources); !errors.Is(err, ErrQuorumNotMet) {
		t.Fatalf("conflicting first-author metadata: %v", err)
	}
}

func TestClaimAlignmentNeedsAbstractEvidence(t *testing.T) {
	const abstract = "Explosive synchronization occurs in multilayer networks with higher-order coupling."
	for _, tc := range []struct {
		abstract, claim string
		want            bool
	}{
		{abstract, "高阶网络发生同步。", true},
		{abstract, "该药显著改善了肿瘤患者预后。", false},
		{"", "高阶网络发生同步。", false},
		{"", "", true},
	} {
		if got, reason := CheckAbstractClaimAlignment("肿瘤与网络", tc.abstract, tc.claim); got != tc.want {
			t.Errorf("claim %q with abstract %q: aligned=%t, reason=%q", tc.claim, tc.abstract, got, reason)
		}
	}
}

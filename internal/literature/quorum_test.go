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
}

func TestQuorumAlignmentSemantics(t *testing.T) {
	noAbsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(strings.ToLower(r.URL.String()), "secretprose") {
			t.Errorf("bibliographic request leaked manuscript prose: %s", r.URL.String())
		}
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "no-abstract") {
			_, _ = w.Write([]byte(`{"status":"ok","message-type":"work","message":{"DOI":"10.1000/no-abstract","title":["Topological Data Analysis of Complex Networks"],"published":{"date-parts":[[2025]]},"author":[{"given":"Henri","family":"Poincare"}]}}`))
			return
		}
		if strings.Contains(r.URL.Path, "en-kuramoto") {
			_, _ = w.Write([]byte(`{"status":"ok","message-type":"work","message":{"DOI":"10.1000/en-kuramoto","title":["Explosive Kuramoto Synchronization on Simplicial Complexes"],"published":{"date-parts":[[2025]]},"author":[{"given":"Yoshiki","family":"Kuramoto"}],"abstract":"We analyze explosive phase synchronization transitions in higher-order coupled oscillator networks."}}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer noAbsSrv.Close()

	oaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(strings.ToLower(r.URL.String()), "secretprose") {
			t.Errorf("openalex request leaked manuscript prose: %s", r.URL.String())
		}
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "no-abstract") {
			_, _ = w.Write([]byte(`{"doi":"https://doi.org/10.1000/no-abstract","title":"Topological Data Analysis of Complex Networks","publication_year":2025,"authorships":[{"author":{"display_name":"Henri Poincare"}}]}`))
			return
		}
		if strings.Contains(r.URL.Path, "en-kuramoto") {
			_, _ = w.Write([]byte(`{"doi":"https://doi.org/10.1000/en-kuramoto","title":"Explosive Kuramoto Synchronization on Simplicial Complexes","publication_year":2025,"authorships":[{"author":{"display_name":"Yoshiki Kuramoto"}}],"abstract_inverted_index":{"We":[0],"analyze":[1],"explosive":[2],"phase":[3],"synchronization":[4],"transitions":[5],"in":[6],"higher-order":[7],"oscillator":[8],"networks.":[9]}}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer oaSrv.Close()

	s2Down := httptest.NewServer(http.NotFoundHandler())
	defer s2Down.Close()

	v := NewQuorumVerifierWithEndpoints(noAbsSrv.URL, oaSrv.URL, s2Down.URL, s2Down.URL)
	ctx := context.Background()

	// 1. Missing abstract -> Verified metadata, but AlignmentNeedsManualReview and ClaimAligned=false (never overstated).
	noAbs, err := v.VerifyCandidate(ctx, Candidate{
		DOI:          "10.1000/no-abstract",
		ClaimContext: "Topological data analysis secretprose reveals persistent homology cycles.",
	})
	if err != nil || !noAbs.Verified || noAbs.ClaimAligned || noAbs.AlignmentStatus != AlignmentNeedsManualReview {
		t.Fatalf("expected needs_manual_review with ClaimAligned=false when abstract missing, got %+v err=%v", noAbs, err)
	}
	if noAbs.Work.VerificationScope != AlignmentNeedsManualReview || noAbs.Work.AuthorConfirmed {
		t.Fatalf("unexpected work scope/confirmation: %+v", noAbs.Work)
	}

	// 2. Empty citing sentence -> needs_manual_review, ClaimAligned=false.
	noSent, err := v.VerifyCandidate(ctx, Candidate{DOI: "10.1000/en-kuramoto"})
	if err != nil || !noSent.Verified || noSent.ClaimAligned || noSent.AlignmentStatus != AlignmentNeedsManualReview {
		t.Fatalf("expected needs_manual_review when sentence empty, got %+v err=%v", noSent, err)
	}

	// 3. Pure Chinese sentence (including ASCII [@ref-...] citation bracket) citing pure English abstract -> needs_manual_review, ClaimAligned=false.
	crossLang, err := v.VerifyCandidate(ctx, Candidate{
		DOI:          "10.1000/en-kuramoto",
		ClaimContext: "高阶单纯形耦合能够诱发多层振子系统的爆炸同步相变 [@ref-0b5092bfa6ab92c4]。",
	})
	if err != nil || !crossLang.Verified || crossLang.ClaimAligned || crossLang.AlignmentStatus != AlignmentNeedsManualReview {
		t.Fatalf("expected cross-language citation without shared script to be needs_manual_review (ClaimAligned=false), got %+v err=%v", crossLang, err)
	}

	// 4. Shared domain vocabulary -> no_obvious_mismatch, AuthorConfirmed still false.
	shared, err := v.VerifyCandidate(ctx, Candidate{
		DOI:          "10.1000/en-kuramoto",
		ClaimContext: "高阶 Kuramoto synchronization 耦合诱发爆炸同步相变。",
	})
	if err != nil || !shared.Verified || !shared.ClaimAligned || shared.AlignmentStatus != AlignmentNoObviousMismatch || shared.Work.AuthorConfirmed {
		t.Fatalf("expected no_obvious_mismatch with AuthorConfirmed=false, got %+v err=%v", shared, err)
	}
}

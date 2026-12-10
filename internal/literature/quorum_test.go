package literature

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestQuorumVerifierTwoOfThreePassFakeDOIBlockedAndClaimMismatchBlocked(t *testing.T) {
	ctx := t.Context()

	// 1. Mock Crossref: knows 10.1103/kuramoto.2025 & 10.1056/oncology.2024; does NOT know 10.9999/hallucinated.2099.
	crossrefSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.EscapedPath(), "10.1103%2Fkuramoto.2025"):
			_, _ = w.Write([]byte(`{"status":"ok","message-type":"work","message":{
				"DOI":"10.1103/kuramoto.2025",
				"title":["Higher-Order Synchronization of Kuramoto Oscillators on Simplicial Complexes"],
				"container-title":["Physical Review Letters"],
				"published":{"date-parts":[[2025,4]]},
				"author":[{"given":"Elena","family":"barreto"}]
			}}`))
		case strings.Contains(r.URL.EscapedPath(), "10.1056%2Foncology.2024"):
			_, _ = w.Write([]byte(`{"status":"ok","message-type":"work","message":{
				"DOI":"10.1056/oncology.2024",
				"title":["Adjuvant Immunotherapy in Early-Stage Lung Carcinoma Patients"],
				"container-title":["New England Journal of Medicine"],
				"published":{"date-parts":[[2024,8]]},
				"author":[{"given":"Marcus","family":"Lin"}]
			}}`))
		case strings.Contains(r.URL.EscapedPath(), "10.1234%2Fcollision.2025"):
			_, _ = w.Write([]byte(`{"status":"ok","message-type":"work","message":{
				"DOI":"10.1234/collision.2025",
				"title":["Quantum Hall Conductance in Graphene Bilayers"],
				"author":[{"given":"Alice","family":"Zhang"}]
			}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer crossrefSrv.Close()

	// 2. Mock OpenAlex: knows 10.1103/kuramoto.2025 (with full inverted-index abstract), 10.1056/oncology.2024,
	//    10.48550/arxiv.2502.12345 preprint, AND returns a conflicting title for 10.1234/collision.2025!
	openAlexSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		escaped := strings.ToLower(r.URL.EscapedPath())
		switch {
		case strings.Contains(escaped, "10.1103%2fkuramoto.2025"):
			_, _ = w.Write([]byte(`{
				"doi":"https://doi.org/10.1103/kuramoto.2025",
				"title":"Higher-order synchronization of Kuramoto oscillators on simplicial complexes",
				"publication_year":2025,
				"primary_location":{"source":{"display_name":"Physical Review Letters"}},
				"authorships":[{"author":{"display_name":"E. Barreto"}}],
				"abstract_inverted_index":{
					"We":[0],"analyze":[1],"explosive":[2],"phase":[3],"transitions":[4],
					"and":[5],"critical":[6],"coupling":[7],"thresholds":[8],"for":[9],
					"Kuramoto":[10],"oscillator":[11],"synchronization":[12],"on":[13],
					"higher-order":[14],"simplicial":[15],"network":[16],"topologies.":[17]
				}
			}`))
		case strings.Contains(escaped, "10.1056%2foncology.2024"):
			_, _ = w.Write([]byte(`{
				"doi":"https://doi.org/10.1056/oncology.2024",
				"title":"Adjuvant Immunotherapy in Early-Stage Lung Carcinoma Patients",
				"publication_year":2024,
				"authorships":[{"author":{"display_name":"Marcus Lin"}}],
				"abstract_inverted_index":{
					"Randomized":[0],"clinical":[1],"trial":[2],"evaluating":[3],"postoperative":[4],
					"checkpoint":[5],"immunotherapy":[6],"survival":[7],"outcomes":[8],"in":[9],
					"resected":[10],"non-small-cell":[11],"lung":[12],"carcinoma":[13],"patients.":[14]
				}
			}`))
		case strings.Contains(escaped, "10.48550%2farxiv.2502.12345"):
			_, _ = w.Write([]byte(`{
				"doi":"https://doi.org/10.48550/arxiv.2502.12345",
				"title":"Spectral Percolation Bounds on Temporal Hypergraphs",
				"publication_year":2025,
				"authorships":[{"author":{"display_name":"Hao Wang"}}],
				"abstract_inverted_index":{
					"We":[0],"derive":[1],"spectral":[2],"percolation":[3],"thresholds":[4],
					"for":[5],"temporal":[6],"hypergraphs":[7],"under":[8],"random":[9],"edge":[10],"failures.":[11]
				}
			}`))
		case strings.Contains(escaped, "10.1234%2fcollision.2025"):
			// Completely different metadata -> similarity < 0.85!
			_, _ = w.Write([]byte(`{
				"title":"Agricultural Soil Moisture Forecasting in Semi-Arid Basins",
				"publication_year":2019,
				"authorships":[{"author":{"display_name":"Pedro Gomez"}}]
			}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer openAlexSrv.Close()

	// 3. Mock Semantic Scholar: simulate S2 outage/miss on kuramoto.2025 (so Crossref + OpenAlex = 2/3 quorum!),
	//    and return single-source-only hit on 10.9999/single-only.2025 (1/3 -> must fail quorum!).
	s2Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		escaped := strings.ToLower(r.URL.EscapedPath())
		if strings.Contains(escaped, "10.9999%2fsingle-only.2025") {
			_, _ = w.Write([]byte(`{"title":"Unverified Single Source Entry","year":2025,"authors":[{"name":"Ghost Author"}]}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer s2Srv.Close()

	// 4. Mock official arXiv Atom feed for preprint 2502.12345.
	arxivSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("id_list") == "2502.12345" {
			w.Header().Set("Content-Type", "application/atom+xml")
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>
				<feed xmlns="http://www.w3.org/2005/Atom">
				  <entry>
				    <id>http://arxiv.org/abs/2502.12345v1</id>
				    <published>2025-02-14T00:00:00Z</published>
				    <title>Spectral Percolation Bounds on Temporal Hypergraphs</title>
				    <summary>We derive spectral percolation thresholds for temporal hypergraphs under random edge failures.</summary>
				    <author><name>Hao Wang</name></author>
				  </entry>
				</feed>`))
			return
		}
		http.NotFound(w, r)
	}))
	defer arxivSrv.Close()

	verifier := NewQuorumVerifier(QuorumConfig{
		CrossrefBaseURL:        crossrefSrv.URL,
		OpenAlexBaseURL:        openAlexSrv.URL,
		SemanticScholarBaseURL: s2Srv.URL,
		ArXivBaseURL:           arxivSrv.URL,
	})

	// Case A: 2/3 quorum hit (Crossref + OpenAlex, S2 404) + aligned Chinese citing sentence -> PASS!
	verified, err := verifier.VerifyCandidate(ctx, CandidateCitation{
		DOI:          "10.1103/Kuramoto.2025",
		ClaimContext: "高阶单纯复形网络上的 Kuramoto 振子同步具有爆炸性相变临界耦合阈值 [@ref-kuramoto]。",
	})
	if err != nil {
		t.Fatalf("expected 2/3 quorum verification + Chinese claim alignment to pass, got %v", err)
	}
	if len(verified.MatchedSources) != 2 || verified.Similarity < MinQuorumSimilarity || !strings.Contains(verified.Abstract, "simplicial") {
		t.Fatalf("unexpected verified work: %+v", verified)
	}

	// Case B: Hallucinated DOI (0/3) and single-source-only DOI (1/3) -> ErrQuorumNotMet!
	if _, err := verifier.VerifyCandidate(ctx, CandidateCitation{DOI: "10.9999/hallucinated.2099"}); !errors.Is(err, ErrQuorumNotMet) {
		t.Fatalf("expected ErrQuorumNotMet for hallucinated DOI, got %v", err)
	}
	if _, err := verifier.VerifyCandidate(ctx, CandidateCitation{DOI: "10.9999/single-only.2025"}); !errors.Is(err, ErrQuorumNotMet) {
		t.Fatalf("expected ErrQuorumNotMet for 1/3 single-library hit, got %v", err)
	}

	// Case C: Cross-database metadata collision (< 0.85 similarity) -> ErrMetadataMismatch!
	if _, err := verifier.VerifyCandidate(ctx, CandidateCitation{DOI: "10.1234/collision.2025"}); !errors.Is(err, ErrMetadataMismatch) {
		t.Fatalf("expected ErrMetadataMismatch on conflicting database titles, got %v", err)
	}

	// Case D: Real 2/3-verified DOI (lung carcinoma clinical trial) paired with fabricated/unrelated network claim -> ErrCitationClaimMismatch!
	_, err = verifier.VerifyCandidate(ctx, CandidateCitation{
		DOI:          "10.1056/oncology.2024",
		ClaimContext: "Scale-free hypergraph percolation thresholds govern Kuramoto synchronization stability on power-grid topologies.",
	})
	if !errors.Is(err, ErrCitationClaimMismatch) {
		t.Fatalf("expected ErrCitationClaimMismatch when citing oncology trial for power-grid Kuramoto percolation, got %v", err)
	}

	// Case E: Pure arXiv preprint (arXiv + OpenAlex) -> PASS and auto-labeled [Preprint]!
	preprint, err := verifier.VerifyCandidate(ctx, CandidateCitation{
		ArXivID:      "arXiv:2502.12345v1",
		ClaimContext: "Temporal hypergraphs exhibit sharp spectral percolation thresholds under random failures.",
	})
	if err != nil {
		t.Fatalf("expected arXiv + OpenAlex preprint verification to pass, got %v", err)
	}
	if !preprint.IsPreprint || !strings.Contains(preprint.Journal, "[Preprint]") {
		t.Fatalf("expected [Preprint] badge on pure arXiv citation, got %+v", preprint)
	}
}

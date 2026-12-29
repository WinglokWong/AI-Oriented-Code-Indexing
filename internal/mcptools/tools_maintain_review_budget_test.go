package mcptools

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/aoci-spec/aoci-code/internal/codebatch"
	"github.com/aoci-spec/aoci-code/internal/cognition"
	"github.com/aoci-spec/aoci-code/internal/config"
	"github.com/aoci-spec/aoci-code/internal/dbcognition"
	"github.com/aoci-spec/aoci-code/internal/machinecontract"
	"github.com/aoci-spec/aoci-code/internal/volumegovernance"
)

func reviewBudgetFixture(n int) (volumeMaintainResult, []codebatch.Candidate) {
	id := strings.Repeat("a", 64)
	facts := &volumegovernance.Facts{}
	result := volumeMaintainResult{
		CodePlan:   &codebatch.Plan{BatchID: id, CompositeIdentity: id},
		Governance: &volumegovernance.TransportFacts{Facts: facts},
	}
	var targets []codebatch.Candidate
	for i := range n {
		path := fmt.Sprintf("服务/%03d<&>.go", i)
		target := codebatch.Target{Path: path, ObjectRef: "code:" + path, Change: cognition.ImpactChangeCreate,
			SourceSHA256: id, CandidateID: id}
		targets = append(targets, codebatch.Candidate{Target: target})
		result.Candidates = append(result.Candidates, codeMaintainCandidate(target))
		facts.CodeDrift.Missing = append(facts.CodeDrift.Missing, path)
		facts.Findings = append(facts.Findings, volumegovernance.Finding{Code: "code_missing", Domain: cognition.ScopeCode, Target: path})
	}
	result.Sets.setCandidates(&cognition.Set{CompositeIdentity: id}, result.Candidates)
	return result, targets
}

func TestMaintainReviewBudgetChargesSharedFlagOnce(t *testing.T) {
	result, targets := reviewBudgetFixture(12)
	before := slices.Clone(result.Candidates)
	// Measure the cost against actual JSON, including separators. The array
	// pays one byte per item plus a final bracket in the response framing.
	for n := 1; n <= len(targets); n++ {
		projected := result
		projected.Candidates = projected.Candidates[:n]
		shareAuthoringFlag(&projected)
		if projected.Batch.ModelAuthoringOnly != (n > maintainCandidateSampleLimit) {
			t.Fatalf("unexpected shared flag at %d", n)
		}
		for _, c := range projected.Candidates {
			if c.ModelAuthoringOnly == projected.Batch.ModelAuthoringOnly {
				t.Fatalf("expected exactly one authoring flag for %q", c.Path)
			}
		}
		items, _ := json.Marshal(projected.Candidates)
		batch, _ := json.Marshal(projected.Batch)
		original, _ := json.Marshal(result.Batch)
		exact := len(items) - 1 + len(batch) - len(original)
		budget := codebatch.Budget{Size: codeCandidateWireSize, Bytes: exact}
		if got := len(cutMaintainCodeBatch(targets, 0, budget)); got != n {
			t.Fatalf("exact boundary includes %d, want %d", got, n)
		}
		budget.Bytes--
		if got := len(cutMaintainCodeBatch(targets, 0, budget)); got != max(1, n-1) {
			t.Fatalf("one byte short of %d included %d", n, got)
		}
	}
	if !reflect.DeepEqual(before, result.Candidates) {
		t.Fatal("transport projection changed the shared plan")
	}
	for _, lane := range []string{"optimization", "database", "mixed", "different_flag"} {
		wire := result
		wire.Candidates = slices.Clone(result.Candidates)
		switch lane {
		case "optimization":
			wire.Optimization = &cognitionOptimizationStatus{}
		case "database":
			wire.DatabasePlan = &dbcognition.Plan{}
		case "mixed":
			wire.Candidates[1].Domain = cognition.ScopeDatabase
		case "different_flag":
			wire.Candidates[1].ModelAuthoringOnly = false
		}
		shareAuthoringFlag(&wire)
		if wire.Batch.ModelAuthoringOnly || !wire.Candidates[0].ModelAuthoringOnly {
			t.Fatalf("shared incompatible candidate flags in %s", lane)
		}
	}
}

func TestMaintainReviewBudgetLongestSampleAndLF(t *testing.T) {
	result, _ := reviewBudgetFixture(13)
	for i := range result.Sets.Review {
		result.Sets.Review[i] = fmt.Sprintf("code:调用者/%d.go", i)
		result.Sets.ReviewReasons[i] = cognition.ReviewReason{Reason: machinecontract.ReviewInbound, Distance: 1, Via: result.Candidates[i].ObjectRef}
	}
	// Pad to a real team budget so the last LF is the deciding byte.
	result.AuthoringMeta = strings.Repeat("x", 17<<10)
	original, _ := json.Marshal(result)
	for n := maintainCandidateSampleLimit; n >= 0; n-- {
		wire := result
		shareAuthoringFlag(&wire)
		boundMaintainTransport(&wire, n, n)
		expected, err := json.Marshal(wire)
		if err != nil {
			t.Fatal(err)
		}
		for delta := range 2 {
			cfg := &config.Config{MaintainTransportBudgetBytes: len(expected) + 1 - delta}
			data, fits, err := maintainPayload(result, cfg)
			if err != nil || fits != (n >= delta) {
				t.Fatalf("limit %d delta %d fits=%v err=%v", n, delta, fits, err)
			}
			if !fits {
				continue
			}
			if len(data)+1 > cfg.MaintainTransportBudgetBytes || (delta == 0 && string(data) != string(expected)) {
				t.Fatalf("limit %d delta %d body=%d bytes budget=%d", n, delta, len(data), cfg.MaintainTransportBudgetBytes)
			}
			var got volumeMaintainResult
			if err := json.Unmarshal(data, &got); err != nil {
				t.Fatal(err)
			}
			limit := n - delta
			s := got.Sets
			if !slices.Equal(s.Review, result.Sets.Review[:limit]) || !slices.Equal(s.ReviewReasons, result.Sets.ReviewReasons[:limit]) ||
				!slices.Equal(s.Write, result.Sets.Write[:limit]) || len(got.Governance.Findings) != limit || len(got.Governance.CodeDrift.Missing) != limit ||
				s.ReviewTotal != len(result.Sets.Review) || s.WriteTotal != len(result.Sets.Write) || s.ReviewRemaining != s.ReviewTotal-limit ||
				!reflect.DeepEqual(s.ReviewNext, reviewContinuation(&result, limit)) || len(got.Candidates) != len(result.Candidates) {
				t.Fatalf("sample %d lost reasons, continuation, count, or evidence", limit)
			}
		}
	}
	if after, _ := json.Marshal(result); string(after) != string(original) {
		t.Fatal("sizing mutated its input")
	}
}

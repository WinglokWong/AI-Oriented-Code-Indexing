package mcptools

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// A completed pass and a subsequent reverse edit can restore exactly the
// starting Volume. A fresh pass may then submit exactly the same replacement.
func TestOptimizationReissuedAfterRevert(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(map[bool]string{false: "same_session", true: "restart"}[restart], func(t *testing.T) {
			root := buildManagedScopeCognitionOptimizationRepo(t, 1)
			session := connectMCPClient(t, root)
			refs := cognitionOptimizationObjectRefs(1)
			first := callCognitionOptimizationMaintain(t, session, refs)
			if again := callCognitionOptimizationMaintain(t, session, refs); again.CodePlan.BatchID != first.CodePlan.BatchID ||
				again.Optimization.OptimizationID != first.Optimization.OptimizationID {
				t.Fatal("re-requesting identical open work changed the issuance")
			}
			original := first.Candidates[0].ExistingEntry
			replacement := refinedOptimizationEntry(t, original)
			paths := []string{"aoci.txt", "aoci.meta.txt", "aoci.code.txt", ".aoci/baseline.json", optimizationCheckpointRelativePath}
			request := func(plan optimizationMaintainPayload, entry string) map[string]any {
				return map[string]any{"code_batch_id": plan.CodePlan.BatchID, "entries": []map[string]any{
					{"path": plan.Candidates[0].Path, "new_entry": entry},
				}}
			}
			old := request(first, replacement)
			plan := first
			for step, next := range []string{replacement, original, replacement, original, replacement} {
				if step > 0 {
					if restart {
						_ = session.Close()
						session = connectMCPClient(t, root)
					}
					plan = callCognitionOptimizationMaintain(t, session, refs)
				}
				if plan.Candidates[0].ExistingEntry == next {
					t.Fatalf("step %d did not start on the expected preimage", step)
				}
				if step == 2 {
					if plan.CodePlan.BatchID == first.CodePlan.BatchID {
						t.Fatal("fresh and superseded requests are indistinguishable")
					}
					before := cognitionOptimizationFormalPreimages(t, root, paths)
					stale := callCognitionOptimizationUpdate(t, session, old)
					if stale.Status != autoStatusStopped || stale.FormalWritesStarted || stale.Applied != 0 {
						t.Fatalf("a superseded submission wrote over a fresh pass: %+v", stale)
					}
					assertCognitionOptimizationFormalPreimages(t, root, before)
				}
				args := request(plan, next)
				got := callCognitionOptimizationUpdate(t, session, args)
				if got.Status != autoStatusApplied || !got.Aligned || !got.FormalWritesStarted || got.Applied != 1 {
					t.Fatalf("step %d: status=%s applied=%d findings=%s", step, got.Status, got.Applied, got.Findings)
				}
				after := cognitionOptimizationFormalPreimages(t, root, paths)
				retry := callCognitionOptimizationUpdate(t, session, args)
				if retry.Status != autoStatusApplied || !retry.Aligned || retry.FormalWritesStarted || retry.Applied != 0 {
					t.Fatalf("step %d replay: %+v", step, retry)
				}
				assertCognitionOptimizationFormalPreimages(t, root, after)
				assertNoActiveOptimizationRecovery(t, root)
			}
			assertOrdinaryVolumeGovernanceAligned(t, root)
		})
	}
}

func TestOptimizationSupersededNoChangeCannotBecomeOrdinaryWrite(t *testing.T) {
	root := buildManagedScopeCognitionOptimizationRepo(t, 1)
	session := connectMCPClient(t, root)
	first := callCognitionOptimizationMaintain(t, session, nil)
	unchanged := callCognitionOptimizationUpdate(t, session, optimizationUpdateArguments(first, nil))
	if unchanged.Status != autoStatusApplied || unchanged.FormalWritesStarted {
		t.Fatalf("no-change: %+v", unchanged)
	}
	next := callCognitionOptimizationMaintain(t, session, nil)
	if next.CodePlan.BatchID == first.CodePlan.BatchID {
		t.Fatal("completed batch was reused")
	}
	again := callCognitionOptimizationMaintain(t, session, nil)
	if !reflect.DeepEqual(next.Candidates, again.Candidates) || next.CodePlan.BatchID != again.CodePlan.BatchID {
		t.Fatal("redelivery changed the current batch")
	}
	old := optimizationUpdateArguments(first, func(_ int, candidate optimizationCandidatePayload) string {
		return refinedOptimizationEntry(t, candidate.ExistingEntry)
	})
	// Even losing the disposable draft must not turn an old optimization
	// receipt into permission for an ordinary update.
	if err := os.Remove(filepath.Join(root, optimizationCheckpointRelativePath)); err != nil {
		t.Fatal(err)
	}
	before := cognitionOptimizationFormalPreimages(t, root, []string{"aoci.code.txt", ".aoci/baseline.json"})
	stale := callCognitionOptimizationUpdate(t, session, old)
	if stale.Status != autoStatusStopped || stale.Applied != 0 || stale.FormalWritesStarted {
		t.Fatalf("stale: %+v", stale)
	}
	assertCognitionOptimizationFormalPreimages(t, root, before)
}

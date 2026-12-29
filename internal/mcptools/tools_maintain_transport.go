package mcptools

import (
	"encoding/json"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/aoci-spec/aoci-code/internal/cognition"
	"github.com/aoci-spec/aoci-code/internal/config"
	"github.com/aoci-spec/aoci-code/internal/machinecontract"
	"github.com/aoci-spec/aoci-code/internal/volumegovernance"
)

// maintainPayload measures the exact tool text, including its newline. The
// caller can cut the candidate prefix when the response and its minimum
// sample are too wide. Each target travels with its required evidence.
func maintainPayload(result volumeMaintainResult, cfg *config.Config) (data []byte, fits bool, err error) {
	limit := machinecontract.MaintainTransportListLimit
	if len(result.Candidates) > 0 {
		limit = maintainCandidateSampleLimit
		shareAuthoringFlag(&result)
	}
	budget := maintainTransportBudget(cfg)
	// Database evidence is indivisible and can fill a response before its
	// review is visible. Keep the full review beside the evidence and leave
	// room for at least one governance finding before issuing a multi-table
	// batch. Single targets still get the unsplittable fallback below.
	reserveReview := result.DatabasePlan != nil && result.CodePlan == nil && len(result.Candidates) > 1 && !result.deliveredBatch
	for {
		wire := result
		setLimit := limit
		if reserveReview {
			setLimit = maintainCandidateSampleLimit
		}
		boundMaintainTransport(&wire, setLimit, limit)
		data, fits, err = marshalWithinBudget(wire, budget)
		if err != nil {
			return nil, false, err
		}
		if fits {
			return data, true, nil
		}
		if reserveReview && limit == 1 {
			return data, false, nil
		}
		if limit > 0 {
			if len(result.Candidates) > 0 {
				// One more neighbour can be the only direct caller.
				limit--
			} else {
				limit /= 2
			}
			continue
		}
		if len(result.Candidates) > 1 && !result.deliveredBatch {
			return data, false, nil
		}
		wire.Batch.TransportBudgetBytes = budget
		wire.Batch.TransportBudgetExceeded = true
		data, err = json.Marshal(wire)
		return data, err == nil, err
	}
}

// marshalWithinBudget measures the same UTF-8 JSON that goes to textResult.
// Both pre-publication probes and the final delivery include the trailing LF.
func marshalWithinBudget(value any, budget int) ([]byte, bool, error) {
	data, err := json.Marshal(value)
	return data, err == nil && len(data)+1 <= budget, err
}

// The location is a property of the batch, never of the space left in a
// response. Redelivery after a budget or instruction change must keep the
// same candidates. Only ordinary Code batches larger than the inline
// sample share this flag. Smaller batches keep the original encoding.
func shareAuthoringFlag(result *volumeMaintainResult) {
	if len(result.Candidates) <= maintainCandidateSampleLimit || result.Optimization != nil || result.DatabasePlan != nil {
		return
	}
	for _, candidate := range result.Candidates {
		if candidate.Domain != cognition.ScopeCode || !candidate.ModelAuthoringOnly {
			return
		}
	}
	// The input slice may still be needed to plan a sibling or a retry.
	result.Candidates = slices.Clone(result.Candidates)
	for i := range result.Candidates {
		result.Candidates[i].ModelAuthoringOnly = false
	}
	result.Batch.ModelAuthoringOnly = true
}

func maintainResponse(data []byte, result volumeMaintainResult, session *cognitionRefreshSession) *mcp.CallToolResult {
	if result.authoringContractDigest != "" {
		session.recordAuthoringContract(result.authoringContractDigest)
	}
	return textResult(string(data) + "\n")
}

func renderMaintainTransport(result volumeMaintainResult, cfg *config.Config, session *cognitionRefreshSession) *mcp.CallToolResult {
	data, fits, err := maintainPayload(result, cfg)
	if err != nil {
		return failResult(&Fail{Code: errInternal, Msg: "volumes_maintain_result_invalid"})
	}
	if !fits {
		return failResult(&Fail{Code: errInternal, Msg: "volumes_maintain_result_invalid"})
	}
	return maintainResponse(data, result, session)
}

func boundMaintainTransport(result *volumeMaintainResult, limit, governanceLimit int) {
	if len(result.Sets.Write) > limit {
		result.Sets.WriteTotal = len(result.Sets.Write)
		result.Sets.Write = result.Sets.Write[:limit]
	}
	if len(result.Sets.Review) > limit {
		result.Sets.ReviewTotal = len(result.Sets.Review)
		result.Sets.ReviewRemaining = len(result.Sets.Review) - limit
		result.Sets.ReviewNext = reviewContinuation(result, limit)
		result.Sets.Review = result.Sets.Review[:limit]
		if len(result.Sets.ReviewReasons) > limit {
			result.Sets.ReviewReasons = result.Sets.ReviewReasons[:limit]
		}
	}
	if result.Governance != nil {
		result.Governance = volumegovernance.BoundForMaintainTransport(result.Governance.Facts, governanceLimit)
	}
}

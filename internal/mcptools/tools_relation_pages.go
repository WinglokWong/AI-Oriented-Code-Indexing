package mcptools

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/aoci-spec/aoci-code/internal/baseline"
	"github.com/aoci-spec/aoci-code/internal/codebatch"
	"github.com/aoci-spec/aoci-code/internal/cognition"
	"github.com/aoci-spec/aoci-code/internal/dbcognition"
	"github.com/aoci-spec/aoci-code/internal/machinecontract"
)

// The entire next object is a valid aoci_get_entries input. No Overview
// session, write capability, candidate text or extra on-disk state is needed.
type relationPageRequest struct {
	Cursor string `json:"relation_cursor"`
}

type relationPage[T any] struct {
	Version                 string                     `json:"version"`
	CompositeIdentity       string                     `json:"composite_identity"`
	Derived                 bool                       `json:"derived"`
	Authoritative           bool                       `json:"authoritative"`
	Summary                 *cognition.RelationSummary `json:"summary,omitempty"`
	Offset                  int                        `json:"offset"`
	Total                   int                        `json:"total"`
	Items                   []T                        `json:"items"`
	Remaining               int                        `json:"remaining"`
	Next                    *relationPageRequest       `json:"next,omitempty"`
	TransportBudgetExceeded bool                       `json:"transport_budget_exceeded,omitempty"`
}

// Cursors are read-only consistency checks, not authorization. Review is
// derived from the delivered Volume set and the exact issued batch receipts.
// Health also depends on Baseline roles. Both can be resumed after a restart.
type relationBinding struct {
	kind, code, database, composite, baseline string
}

// V2 carries each full digest in 43 URL-safe characters instead of 64 hex
// characters. V1 cursors still resume against their original snapshot.
func (b relationBinding) compact() bool {
	return b.kind == machinecontract.ReviewCursorV2 || b.kind == machinecontract.RelationHealthCursorV2
}

func (b relationBinding) at(offset int) *relationPageRequest {
	encode := func(id string) string {
		if !b.compact() || id == "" {
			return id
		}
		raw, _ := hex.DecodeString(id) // Issued batch IDs are canonical SHA-256.
		return base64.RawURLEncoding.EncodeToString(raw)
	}
	prefix := strings.Join([]string{b.kind, encode(b.code), encode(b.database), strconv.Itoa(offset)}, ".")
	digest := codebatch.BytesSHA256([]byte("relation-page/v1\x00" + prefix + "\x00" + b.composite + "\x00" + b.baseline))
	return &relationPageRequest{Cursor: prefix + "." + encode(digest)}
}

// Check the identifier widths before decoding. The caller re-encodes the
// complete cursor with the current binding before opening any receipt.
func (b relationBinding) batchID(value string) (string, bool) {
	if value == "" {
		return "", true
	}
	if !b.compact() {
		return value, len(value) == hex.EncodedLen(sha256.Size)
	}
	encoding := base64.RawURLEncoding
	if len(value) != encoding.EncodedLen(sha256.Size) {
		return "", false
	}
	raw, err := encoding.Strict().DecodeString(value)
	return hex.EncodeToString(raw), err == nil && len(raw) == sha256.Size
}

func reviewContinuation(result *volumeMaintainResult, offset int) *relationPageRequest {
	b := relationBinding{kind: machinecontract.ReviewCursorV2, composite: result.Sets.reviewIdentity}
	if result.CodePlan != nil {
		b.code = result.CodePlan.BatchID
	}
	if result.DatabasePlan != nil {
		b.database = result.DatabasePlan.BatchID
	}
	if b.composite == "" || (b.code == "" && b.database == "") {
		return nil
	}
	return b.at(offset)
}

func handleRelationPage(root string, loaded *cognitionRepoCtx, input getEntriesIn) *mcp.CallToolResult {
	invalid := func() *mcp.CallToolResult {
		return failResult(&Fail{Code: errBadArgs, Msg: "relation_cursor_invalid_or_stale"})
	}
	b := relationBinding{kind: machinecontract.RelationHealthCursorV2, composite: loaded.set.CompositeIdentity}
	offset := 0
	if !input.RelationHealth {
		parts := strings.SplitN(input.RelationCursor, ".", 5)
		if len(parts) != 5 {
			return invalid()
		}
		b.kind = parts[0]
		if !b.compact() && b.kind != machinecontract.ReviewCursorV1 && b.kind != machinecontract.RelationHealthCursorV1 {
			return invalid()
		}
		var err error
		offset, err = strconv.Atoi(parts[3])
		if err != nil || offset < 0 {
			return invalid()
		}
		var ok bool
		if b.code, ok = b.batchID(parts[1]); !ok {
			return invalid()
		}
		if b.database, ok = b.batchID(parts[2]); !ok {
			return invalid()
		}
	}
	var result *mcp.CallToolResult
	budget := maintainTransportBudget(loaded.cfg)
	if b.kind == machinecontract.RelationHealthCursorV1 || b.kind == machinecontract.RelationHealthCursorV2 {
		if b.code != "" || b.database != "" {
			return invalid()
		}
		state, _, digest, err := baseline.LoadWithDigest(root)
		if err != nil {
			return failResult(&Fail{Code: errCognitionSnapshotUnavailable, Msg: "relation_baseline_unavailable"})
		}
		b.baseline = digest
		if !input.RelationHealth && b.at(offset).Cursor != input.RelationCursor {
			return invalid()
		}
		health := cognition.InspectRelations(loaded.set, state)
		result = renderRelationPage(b, offset, budget, health.Diagnostics, &health.RelationSummary)
		if _, _, current, err := baseline.LoadWithDigest(root); err != nil || current != digest {
			return invalid()
		}
	} else {
		if loaded.set.LayoutMode != cognition.LayoutVolumesV1 || b.at(offset).Cursor != input.RelationCursor {
			return invalid()
		}
		var refs []string
		if b.code != "" {
			receipt, err := codebatch.LoadReceipt(root, b.code)
			if err != nil || receipt.BatchID != b.code {
				return invalid()
			}
			for _, target := range receipt.Targets {
				refs = append(refs, target.ObjectRef)
			}
		}
		if b.database != "" {
			receipt, err := dbcognition.LoadReceipt(root, b.database)
			if err != nil || receipt.BatchID != b.database {
				return invalid()
			}
			for _, target := range receipt.Targets {
				refs = append(refs, target.ObjectRef)
			}
		}
		if len(refs) == 0 {
			return invalid()
		}
		result = renderRelationPage(b, offset, budget, cognition.RankReview(loaded.set, refs), nil)
	}
	if fail := confirmCognitionSnapshot(root, loaded.set); fail != nil {
		return failResult(fail)
	}
	if fail := pendingCognitionDeliveryFail(root, loaded.set); fail != nil {
		return failResult(fail)
	}
	return result
}

func renderRelationPage[T any](b relationBinding, offset, budget int, items []T, summary *cognition.RelationSummary) *mcp.CallToolResult {
	if offset < 0 || (offset != 0 && offset >= len(items)) {
		return failResult(&Fail{Code: errBadArgs, Msg: "relation_cursor_invalid_or_stale"})
	}
	page := relationPage[T]{Version: machinecontract.ReviewPageV1, CompositeIdentity: b.composite,
		Derived: true, Summary: summary, Offset: offset, Total: len(items)}
	if summary != nil {
		page.Version = summary.Version
	}
	// Measure exact JSON including the newline. Always make progress even
	// for one indivisible item wider than the configured transport budget.
	for n := min(len(items)-offset, machinecontract.MaintainTransportListLimit); ; n-- {
		page.Items = items[offset : offset+n]
		page.Remaining = len(items) - offset - n
		if page.Remaining > 0 {
			page.Next = b.at(offset + n)
		}
		data, fits, err := marshalWithinBudget(page, budget)
		if err != nil {
			return failResult(&Fail{Code: errInternal, Msg: "relation_page_invalid"})
		}
		if fits {
			return textResult(string(data) + "\n")
		}
		if n <= 1 {
			page.TransportBudgetExceeded = true
			data, _ = json.Marshal(page)
			return textResult(string(data) + "\n")
		}
	}
}

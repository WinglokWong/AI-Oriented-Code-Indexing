package mcptools

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/aoci-spec/aoci-code/internal/baseline"
	"github.com/aoci-spec/aoci-code/internal/cognition"
	"github.com/aoci-spec/aoci-code/internal/config"
	"github.com/aoci-spec/aoci-code/internal/machinecontract"
)

func relationPageFixture(t *testing.T) string {
	t.Helper()
	root := buildSingleCodeWriteRepo(t, false)
	body := strings.Replace(volumeFileText(t, root, "aoci.code.txt"), "R:-", "R:code:aaa.go", 1)
	body += "aaa.go[CD5T]: F:shared dependency | R:- | A:- | S:-\n"
	writeVolumeTestFile(t, root, "aaa.go", "package main\n")
	for i := range 27 {
		rel := fmt.Sprintf("z%02d.go", i)
		writeVolumeTestFile(t, root, rel, "package main\n")
		body += fmt.Sprintf("%s[CD5T]: F:consumer | R:code:main.go,code:former/%s | A:- | S:-\n", rel, rel)
	}
	writeVolumeTestFile(t, root, "aoci.code.txt", body)
	cfg, err := config.LoadBase(root)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, _, err := baseline.Snapshot(root, cfg.WalkOptions())
	if err != nil {
		t.Fatal(err)
	}
	if err := baseline.Save(root, baseline.NewBaseline(snapshot)); err != nil {
		t.Fatal(err)
	}
	return root
}

func collectReviewPages(t *testing.T, session *mcp.ClientSession, sets volumeMaintainSets) []string {
	t.Helper()
	refs := slices.Clone(sets.Review)
	if sets.ReviewTotal <= len(refs) || sets.ReviewRemaining != sets.ReviewTotal-len(refs) || sets.ReviewNext == nil {
		t.Fatalf("no expandable review: %+v", sets)
	}
	for next := sets.ReviewNext; next != nil; {
		raw := callVolumeTool(t, session, "aoci_get_entries", map[string]any{"relation_cursor": next.Cursor})
		var page relationPage[cognition.ReviewItem]
		if err := json.Unmarshal([]byte(raw), &page); err != nil {
			t.Fatalf("page: %v %.300s", err, raw)
		}
		if page.Version != machinecontract.ReviewPageV1 || page.Offset != len(refs) || !page.Derived || page.Authoritative ||
			page.Total != sets.ReviewTotal || len(page.Items) == 0 || len(page.Items) > machinecontract.MaintainTransportListLimit ||
			page.TransportBudgetExceeded || page.Offset+len(page.Items)+page.Remaining != page.Total {
			t.Fatalf("bad review page: %+v", page)
		}
		for _, item := range page.Items {
			if item.Reason == "" || slices.Contains(refs, item.ObjectRef) {
				t.Fatalf("duplicate or unexplained item: %+v", item)
			}
			refs = append(refs, item.ObjectRef)
		}
		next = page.Next
	}
	if len(refs) != sets.ReviewTotal {
		t.Fatalf("incomplete review: %d / %d", len(refs), sets.ReviewTotal)
	}
	return refs
}

func TestReviewPagesSurviveRestartAndNeverExpandWrite(t *testing.T) {
	root := relationPageFixture(t)
	writeVolumeTestFile(t, root, "main.go", "package main\n// source change\n")
	session := connectMCPClient(t, root)
	raw := callVolumeTool(t, session, "aoci_maintain", nil)
	var result volumeMaintainResult
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		t.Fatal(err)
	}
	sets := result.Sets
	if len(result.Candidates) != 1 || !slices.Equal(sets.Write, []string{"code:main.go"}) || sets.ReviewTotal != 29 ||
		len(sets.Review) != maintainCandidateSampleLimit || len(sets.ReviewReasons) != len(sets.Review) {
		t.Fatalf("wrong batch scope: %+v", sets)
	}
	for i, reason := range sets.ReviewReasons {
		if sets.Review[i] != fmt.Sprintf("code:z%02d.go", i) || reason.Reason != "direct_inbound" || reason.Distance != 1 || reason.Via != "code:main.go" {
			t.Fatalf("bad priority: %+v", sets)
		}
	}
	before := cognitionOptimizationFormalPreimages(t, root, []string{"aoci.code.txt", "aoci.txt", "aoci.meta.txt", ".aoci/baseline.json"})
	session = connectMCPClient(t, root)
	refs := collectReviewPages(t, session, sets)
	// A pre-upgrade Host may still be holding the hexadecimal cursor.
	old := sets
	old.ReviewNext = relationBinding{kind: machinecontract.ReviewCursorV1, code: result.CodePlan.BatchID,
		composite: result.CodePlan.CompositeIdentity}.at(len(sets.Review))
	if len(sets.ReviewNext.Cursor) >= len(old.ReviewNext.Cursor) || !slices.Equal(collectReviewPages(t, session, old), refs) {
		t.Fatal("compact and earlier Review cursors must deliver the same suffix")
	}
	if refs[27] != "code:aaa.go" || refs[28] != "code:main.go" {
		t.Fatalf("bad tail: %v", refs)
	}
	assertCognitionOptimizationFormalPreimages(t, root, before)
	parts := strings.Split(sets.ReviewNext.Cursor, ".")
	for _, args := range []map[string]any{
		{"relation_cursor": sets.ReviewNext.Cursor + "x"},
		{"relation_cursor": strings.Replace(sets.ReviewNext.Cursor, parts[1], parts[1]+"=", 1)},
		{"relation_cursor": strings.Replace(sets.ReviewNext.Cursor, parts[1], strings.Repeat("!", len(parts[1])), 1)},
		{"relation_cursor": strings.Replace(sets.ReviewNext.Cursor, "..", ".bad.", 1)},
		{"relation_cursor": strings.Replace(sets.ReviewNext.Cursor, ".5.", ".4.", 1)},
		{"relation_cursor": sets.ReviewNext.Cursor, "relation_health": true},
		{"relation_cursor": sets.ReviewNext.Cursor, "paths": []string{"main.go"}},
		{"relation_health": true, "dir": "."},
	} {
		if !toolCall(t, session, "aoci_get_entries", args).IsError {
			t.Fatalf("accepted %v", args)
		}
	}
	args := map[string]any{"code_batch_id": result.CodePlan.BatchID, "entries": []map[string]any{
		{"path": "main.go", "new_entry": "main.go[CD9S]: F:run the changed fixture | R:code:aaa.go | A:main | S:Keep execution deterministic"},
	}}
	got := applyVolumeBatch(t, session, args)
	if got.Applied != 1 || !got.Aligned || strings.Count(volumeFileText(t, root, "aoci.code.txt"), "F:consumer") != 27 {
		t.Fatalf("Review changed the writable batch: %+v", got)
	}
	if !toolCall(t, session, "aoci_get_entries", map[string]any{"relation_cursor": sets.ReviewNext.Cursor}).IsError {
		t.Fatal("accepted a cursor after changing the bound Volume")
	}
}

func TestRelationHealthPagesAreBaselineBoundAndReadOnly(t *testing.T) {
	root := relationPageFixture(t)
	session := connectMCPClient(t, root)
	before := cognitionOptimizationFormalPreimages(t, root, []string{"aoci.code.txt", "aoci.txt", "aoci.meta.txt", ".aoci/baseline.json"})
	read := func(args map[string]any) relationPage[cognition.RelationDiagnostic] {
		raw := callVolumeTool(t, session, "aoci_get_entries", args)
		var page relationPage[cognition.RelationDiagnostic]
		if err := json.Unmarshal([]byte(raw), &page); err != nil {
			t.Fatalf("page: %v %.300s", err, raw)
		}
		return page
	}
	first := read(map[string]any{"relation_health": true})
	if first.Summary == nil || first.Summary.Resolved != 28 || first.Summary.Counts["possible_move"] != 27 || first.Total != 27 ||
		first.Offset != 0 || first.Next == nil || !first.Derived || first.Authoritative {
		t.Fatalf("health: %+v", first)
	}
	args := map[string]any{"relation_cursor": first.Next.Cursor}
	second := read(args)
	_, _, digest, err := baseline.LoadWithDigest(root)
	if err != nil {
		t.Fatal(err)
	}
	previous := relationBinding{kind: machinecontract.RelationHealthCursorV1, composite: first.CompositeIdentity,
		baseline: digest}.at(len(first.Items))
	if len(first.Next.Cursor) >= len(previous.Cursor) || !reflect.DeepEqual(read(map[string]any{"relation_cursor": previous.Cursor}), second) {
		t.Fatal("compact and earlier health cursors must bind the same Baseline")
	}
	if !reflect.DeepEqual(first.Summary, second.Summary) || second.Offset != len(first.Items) || second.Remaining != 0 ||
		second.Next != nil || len(second.Items) != first.Remaining {
		t.Fatalf("bad continuation: %+v", second)
	}
	assertCognitionOptimizationFormalPreimages(t, root, before)
	writeVolumeTestFile(t, root, ".aoci/baseline.json", string(before[".aoci/baseline.json"])+"\n")
	if !toolCall(t, session, "aoci_get_entries", args).IsError {
		t.Fatal("health page crossed a Baseline change")
	}
}

func TestReviewPagesAcrossOptimizationAndCreateBatches(t *testing.T) {
	root := relationPageFixture(t)
	session := connectMCPClient(t, root)
	raw := callVolumeTool(t, session, "aoci_maintain", map[string]any{"intent": maintainIntentCognitionOptimization, "object_refs": []string{"code:main.go"}})
	var result volumeMaintainResult
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		t.Fatalf("optimization: %v %.300s", err, raw)
	}
	if refs := collectReviewPages(t, session, result.Sets); len(refs) != 29 {
		t.Fatal(refs)
	}
	root = buildManyFileVolumesRepo(t, 12)
	session = connectMCPClient(t, root)
	created := maintainVolumeBatch(t, session)
	if refs := collectReviewPages(t, session, created.Sets); !slices.Equal(refs, candidateRefs(created.Candidates)) {
		t.Fatalf("create targets changed: %v", refs)
	}
}

func TestReviewPagesFollowIssuedSiblingEvenWithoutSample(t *testing.T) {
	root := buildManyFileVolumesRepo(t, 150)
	session := connectMCPClient(t, root)
	lead := maintainVolumeBatch(t, session)
	if lead.CodePlan == nil || len(lead.CodePlan.Siblings) == 0 {
		t.Fatal("fixture issued no siblings")
	}
	var other volumeMaintainResult
	raw := callVolumeTool(t, session, "aoci_maintain", map[string]any{"batch_id": lead.CodePlan.Siblings[0].BatchID})
	if err := json.Unmarshal([]byte(raw), &other); err != nil {
		t.Fatal(err)
	}
	for _, batch := range []volumeMaintainResult{lead, other} {
		want := candidateRefs(batch.Candidates)
		if got := collectReviewPages(t, session, batch.Sets); !slices.Equal(got, want) {
			t.Fatalf("Review crossed sibling boundaries: %v / %v", got, want)
		}
		// Recreate the last sizing attempt with no room for any samples.
		batch.Sets.setCandidates(&cognition.Set{CompositeIdentity: batch.CodePlan.CompositeIdentity}, batch.Candidates)
		boundMaintainTransport(&batch, 0, 0)
		if len(batch.Sets.ReviewReasons) != 0 || len(batch.Sets.Review) != 0 ||
			!slices.Equal(collectReviewPages(t, session, batch.Sets), want) {
			t.Fatal("empty sample lost its expansion")
		}
	}
}

func TestRelationPageBudgetCountsEscapedBytes(t *testing.T) {
	b := relationBinding{kind: "r1", composite: strings.Repeat("c", 64), code: strings.Repeat("a", 64)}
	items := make([]string, 20)
	for i := range items {
		items[i] = strings.Repeat("<&>", 70)
	}
	for _, budget := range []int{4000, 1000} {
		raw := resText(t, renderRelationPage(b, 0, budget, items, nil))
		var page relationPage[string]
		if err := json.Unmarshal([]byte(raw), &page); err != nil {
			t.Fatal(err)
		}
		if (len(raw) > budget) != page.TransportBudgetExceeded || (page.TransportBudgetExceeded && len(page.Items) != 1) ||
			len(page.Items) == 0 || !slices.Equal(page.Items, items[:len(page.Items)]) || page.Next == nil || page.Next.Cursor != b.at(len(page.Items)).Cursor {
			t.Fatalf("budget %d result: bytes=%d items=%d exceeded=%t", budget, len(raw), len(page.Items), page.TransportBudgetExceeded)
		}
	}
}

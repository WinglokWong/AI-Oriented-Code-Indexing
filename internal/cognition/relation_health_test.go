package cognition

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/aoci-spec/aoci-code/internal/baseline"
	"github.com/aoci-spec/aoci-code/internal/machinecontract"
)

func TestRelationHealthIsAdvisoryAndOutsideProjectionIdentity(t *testing.T) {
	set, _ := loadImpactFixture(t, []string{
		codeImpactLine("main.go", "code:src/store.go,code:old/store.go,code:watch.go,code:planned.go,code:missing.go,code:../store.go"),
		codeImpactLine("store.go", "database://primary/public/orders,database://primary/public/not_here,https://example.invalid/spec"),
		codeImpactLine("orders", "orders,code:src/store.go,code:src/store.go"),
	}, primaryDatabaseImpact(databaseImpactLine("orders", "orders")))
	state := baseline.NewBaseline(map[string]baseline.Fingerprint{
		"watch.go":   {Role: machinecontract.ScopeRoleObserve},
		"planned.go": {},
	})
	p, err := BuildSystemProjection(set, state)
	if err != nil {
		t.Fatal(err)
	}
	h := InspectRelations(set, state)
	want := map[string]int{"observe": 1, "unindexed": 1, "possible_move": 1, "unresolved": 3, "ambiguous": 1, "external": 1}
	// Bare orders resolves inside the database namespace, but not from
	// Code. Two identical resolved annotations are still two tokens.
	if !reflect.DeepEqual(p.RelationHealth, &h) || h.Total != 13 || h.Resolved != 5 ||
		!reflect.DeepEqual(h.Counts, want) || len(h.Diagnostics) != h.Total-h.Resolved {
		t.Fatalf("inconsistent R accounting: %+v", h)
	}
	if len(p.Findings) != 0 || p.Authoritative || p.NetworkAccessed || p.BusinessDataRead {
		t.Fatal("advisories changed the projection contract")
	}
	for _, d := range h.Diagnostics {
		if d.Status == "possible_move" {
			if d.Token != "code:old/store.go" || d.Candidate != "code:src/store.go" {
				t.Fatalf("bad move hint: %+v", d)
			}
		} else if d.Candidate != "" {
			t.Fatalf("unsupported suggestion: %+v", d)
		}
	}
	// A role change with no corresponding formal Entry may change the
	// report but cannot change the graph, its identity, or any snapshot.
	q, err := BuildSystemProjection(set, nil)
	if err != nil || q.ProjectionIdentity != p.ProjectionIdentity || !reflect.DeepEqual(q.Relations, p.Relations) ||
		reflect.DeepEqual(q.RelationHealth, p.RelationHealth) {
		t.Fatalf("diagnostics leaked into graph identity: %v", err)
	}
	identity := *p
	identity.ProjectionIdentity, identity.RelationHealth = "", nil
	data, err := json.Marshal(identity)
	if err != nil || digestBytes(data) != p.ProjectionIdentity {
		t.Fatal("previous v1 projection no longer hashes identically")
	}
}

func TestRankReviewMultiSourceDirectionAndDistance(t *testing.T) {
	set, _ := loadImpactFixture(t, []string{
		codeImpactLine("root.go", "code:src/a.go,code:src/both.go,code:src/root.go"),
		codeImpactLine("a.go", "code:src/indirect.go"),
		codeImpactLine("indirect.go", "code:src/deep.go"),
		codeImpactLine("deep.go", "code:src/indirect.go"),
		codeImpactLine("both.go", "database://primary/public/orders"),
		codeImpactLine("z.go", "code:src/root.go,code:src/root.go"),
		codeImpactLine("unrelated.go", "code:missing/root.go"),
	}, primaryDatabaseImpact(databaseImpactLine("orders", "-")))
	db := "database://primary/public/orders"
	root := "code:src/root.go"
	refs := []string{root, db, root, "code:new.go"}
	items := RankReview(set, refs)
	var got, closure []string
	for _, i := range items {
		got = append(got, strings.TrimPrefix(i.ObjectRef, "code:src/")+"="+i.Reason)
		if i.ObjectRef != "code:new.go" {
			closure = append(closure, i.ObjectRef)
		}
	}
	want := []string{"both.go=direct_both", "z.go=direct_inbound", "a.go=direct_outbound", "indirect.go=transitive",
		"deep.go=transitive", "code:new.go=candidate", "root.go=candidate", db + "=candidate"}
	if !slices.Equal(got, want) || items[4].Distance != 3 || items[4].Via != "code:src/indirect.go" || items[0].Via != db {
		t.Fatalf("wrong order or predecessor: %+v", items)
	}
	slices.Sort(closure)
	if !slices.Equal(closure, ResolveReviewClosure(set, refs)) {
		t.Fatalf("ranking changed the full closure: %v", closure)
	}
	slices.Reverse(refs)
	if !reflect.DeepEqual(items, RankReview(set, refs)) {
		t.Fatal("seed order affected Review")
	}
}

func TestRankReviewLargeMixedGraphPreservesClosure(t *testing.T) {
	set := largeImpactSet(t, 5000)
	code, tables := set.Volumes[ScopeCode].Objects, set.Volumes[ScopeDatabase].Objects
	for i := range code {
		code[i].Entry.R = tables[i].CanonicalRef
		tables[i].Entry.R = code[(i+1)%len(code)].CanonicalRef
	}
	root := set.Volumes[ScopeCode].Objects[0].CanonicalRef
	refs := []string{root}
	want := ResolveReviewClosure(set, refs)
	var got []string
	for _, item := range RankReview(set, refs) {
		got = append(got, item.ObjectRef)
	}
	slices.Sort(got)
	if len(got) != 10000 || !slices.Equal(got, want) {
		t.Fatalf("large closure mismatch: %d / %d", len(got), len(want))
	}
}

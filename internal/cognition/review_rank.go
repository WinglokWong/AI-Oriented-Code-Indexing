package cognition

import (
	"sort"

	"github.com/aoci-spec/aoci-code/internal/machinecontract"
)

// ReviewReason describes a shortest path through explicit R annotations.
// Via is one deterministic predecessor, not a claim about runtime calls.
type ReviewReason struct {
	Reason   string `json:"reason"`
	Distance int    `json:"distance"`
	Via      string `json:"via,omitempty"`
}

type ReviewItem struct {
	ObjectRef string `json:"object_ref"`
	ReviewReason
}

// RankReview preserves the complete union of candidates and their loaded
// Review closure. New candidates have no edges. Candidates are already on
// the wire, so the sample spends its first slots on their neighbours.
func RankReview(set *Set, candidates []string) []ReviewItem {
	roots := make(map[string]bool, len(candidates))
	for _, ref := range candidates {
		roots[ref] = true
	}
	refs := sortedKeys(roots)
	ranked := make([]ReviewItem, 0, len(refs))
	if len(refs) > 0 && set != nil && len(set.Errors) == 0 {
		objects, findings := collectImpactObjects(set)
		if len(findings) == 0 {
			ranked = rankNeighbours(objects, refs, roots)
		}
	}
	for _, ref := range refs {
		ranked = append(ranked, ReviewItem{ObjectRef: ref, ReviewReason: ReviewReason{Reason: machinecontract.ReviewCandidate}})
	}
	return ranked
}

func rankNeighbours(objects impactRegistry, refs []string, roots map[string]bool) []ReviewItem {
	var queue []string
	for _, ref := range refs {
		if _, ok := objects[ref]; ok {
			queue = append(queue, ref)
		}
	}
	if len(queue) == 0 {
		return nil
	}
	// Only one snapshot is needed here. The write-side Impact Resolver
	// still uses both preimage and projected edges and its own ordering.
	graph := buildImpactGraph(objects, nil)
	seen := make(map[string]ReviewReason)
	for head := 0; head < len(queue); head++ {
		from := queue[head]
		distance := seen[from].Distance + 1
		visit := func(to, direction string) {
			if roots[to] {
				return
			}
			reason, known := seen[to]
			if known {
				if distance == 1 && reason.Reason != direction && reason.Reason != machinecontract.ReviewBoth {
					if direction == machinecontract.ReviewInbound {
						reason.Via = from
					}
					reason.Reason = machinecontract.ReviewBoth
					seen[to] = reason
				}
				return
			}
			if distance > 1 {
				direction = machinecontract.ReviewTransitive
			}
			seen[to] = ReviewReason{Reason: direction, Distance: distance, Via: from}
			queue = append(queue, to)
		}
		for _, edge := range graph.in[from] {
			visit(edge.from, machinecontract.ReviewInbound)
		}
		for _, edge := range graph.out[from] {
			visit(edge.to, machinecontract.ReviewOutbound)
		}
	}
	items := make([]ReviewItem, 0, len(seen))
	for ref, reason := range seen {
		items = append(items, ReviewItem{ObjectRef: ref, ReviewReason: reason})
	}
	sort.Slice(items, func(i, j int) bool {
		left, right := items[i], items[j]
		if left.Distance != right.Distance {
			return left.Distance < right.Distance
		}
		leftOutbound, rightOutbound := left.Reason == machinecontract.ReviewOutbound, right.Reason == machinecontract.ReviewOutbound
		if leftOutbound != rightOutbound {
			return rightOutbound
		}
		return left.ObjectRef < right.ObjectRef
	})
	return items
}

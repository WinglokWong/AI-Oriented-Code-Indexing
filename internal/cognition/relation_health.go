package cognition

import (
	"path"
	"strings"

	"github.com/aoci-spec/aoci-code/internal/baseline"
	afs "github.com/aoci-spec/aoci-code/internal/fs"
	"github.com/aoci-spec/aoci-code/internal/machinecontract"
)

// RelationHealth accounts for R tokens, including repeated annotations.
// Resolved tokens already appear in the graph. The other tokens are listed
// separately so a hint can never become an edge, a finding or a CAS guard.
type RelationHealth struct {
	RelationSummary
	Diagnostics []RelationDiagnostic `json:"diagnostics"`
}

type RelationSummary struct {
	Version  string         `json:"version"`
	Total    int            `json:"total"`
	Resolved int            `json:"resolved"`
	Counts   map[string]int `json:"counts"`
}

type RelationDiagnostic struct {
	From      string `json:"from"`
	Token     string `json:"token"`
	Status    string `json:"status"`
	Candidate string `json:"candidate,omitempty"`
	Matches   int    `json:"matches,omitempty"`
}

// InspectRelations uses only formal objects and the recorded Baseline roles.
// In particular, never open a path or URL supplied by an R annotation.
func InspectRelations(set *Set, state *baseline.Baseline) RelationHealth {
	return projectRelations(currentObjectRegistry(set), state, nil)
}

func projectRelations(registry impactRegistry, state *baseline.Baseline, projection *SystemProjection) RelationHealth {
	health := RelationHealth{RelationSummary: RelationSummary{Version: machinecontract.RelationHealthV1,
		Counts: map[string]int{}}, Diagnostics: []RelationDiagnostic{}}
	names, namespaces := buildImpactNameIndexes(registry)
	for _, ref := range sortedObjectRefs(registry) {
		source := registry[ref]
		for _, token := range splitImpactRelations(source.Entry) {
			health.Total++
			target := resolveImpactRelation(source, token, registry, names, namespaces)
			if target == "" {
				diagnostic := unmatchedRelation(ref, token, names, state)
				health.Counts[diagnostic.Status]++
				health.Diagnostics = append(health.Diagnostics, diagnostic)
				continue
			}
			health.Resolved++
			if projection != nil {
				projection.Relations = append(projection.Relations, SystemRelation{
					From: ref, To: target, Kind: "cognition_relation", Authority: "model_authored_R",
				})
			}
		}
	}
	return health
}

func unmatchedRelation(ref, token string, names map[string][]string, state *baseline.Baseline) RelationDiagnostic {
	d := RelationDiagnostic{From: ref, Token: token, Status: machinecontract.RelationUnresolved}
	if rel, code := strings.CutPrefix(token, "code:"); code {
		if state != nil {
			if fp, ok := state.Files[rel]; ok {
				d.Status = machinecontract.RelationUnindexed
				if baseline.EffectiveRole(fp) == machinecontract.ScopeRoleObserve {
					d.Status = machinecontract.RelationObserve
				}
				return d
			}
		}
		// A unique basename is a lead for a person or model to check, never
		// proof of a move. Exclude unsafe paths and never suggest a table.
		if normalized, err := afs.NormalizeRelPath(rel); err != nil || normalized != rel {
			return d
		}
		matches := names[path.Base(rel)]
		if len(matches) == 1 && strings.HasPrefix(matches[0], "code:") {
			d.Status, d.Candidate = machinecontract.RelationPossibleMove, matches[0]
		}
		return d
	}
	switch {
	case strings.HasPrefix(token, "database://"):
		// An absent canonical table never falls back to a bare name.
	case strings.Contains(token, "://"):
		d.Status = machinecontract.RelationExternal
	case len(names[token]) > 1:
		d.Status, d.Matches = machinecontract.RelationAmbiguous, len(names[token])
	}
	return d
}

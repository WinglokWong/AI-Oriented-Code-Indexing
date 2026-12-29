package machinecontract

// These are read-only projections. None is a finding or a write instruction.
const (
	RelationHealthCursorV1 = "h1"
	ReviewCursorV1         = "r1"
	RelationHealthCursorV2 = "h2"
	ReviewCursorV2         = "r2"

	RelationHealthV1     = "relation-health/v1"
	RelationObserve      = ScopeRoleObserve
	RelationUnindexed    = "unindexed"
	RelationAmbiguous    = "ambiguous"
	RelationUnresolved   = "unresolved"
	RelationExternal     = "external"
	RelationPossibleMove = "possible_move"

	ReviewPageV1     = "review-page/v1"
	ReviewInbound    = "direct_inbound"
	ReviewOutbound   = "direct_outbound"
	ReviewBoth       = "direct_both"
	ReviewTransitive = "transitive"
	ReviewCandidate  = "candidate"
)

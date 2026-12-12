package companion

// Synthetic research notes, written for this experiment rather than fetched
// from a service. Existing prose cases exercise docs; code and memory retain
// their original labels. These notes add research-specific near-neighbor tasks.
var efficiencyResearchDocs = []Doc{
	{ID: "r01", Kind: KindResearch, Text: "Research fixture: Conditional HTTP fetch. Retain the previous ETag and Last-Modified validator after a 304 Not Modified response. A fetch timestamp is observation metadata, not part of normalized content identity. Unchanged bytes should reuse the same content digest."},
	{ID: "r02", Kind: KindResearch, Text: "Research fixture: Network destination policy. Resolving a public hostname once is insufficient: validate the actual dial address and every redirect, rejecting loopback, private, link-local and cloud metadata targets unless explicitly allowed. This prevents DNS rebinding and server-side request forgery."},
	{ID: "r03", Kind: KindResearch, Text: "Research fixture: Evidence cache isolation. A digest proves byte equality, not permission to access another project's text. Apply owner, worktree, session and current privacy policy before cache reads or ranking. Revoking permission must invalidate access immediately."},
	{ID: "r04", Kind: KindResearch, Text: "Research fixture: Citation recovery. A search-provider snippet is an unverified lead. Fetch the original source and retain the exact excerpt, immutable revision or content hash, and recovery line span. Keep raw fetched bytes separate from normalized text so a reviewer can distinguish observation from interpretation."},
}

var efficiencyResearchQueries = []Query{
	{ID: "qr01", Kind: KindResearch, Text: "the remote page has not changed; should checking it alter our stable evidence key", Relevant: []string{"r01"}},
	{ID: "qr02", Kind: KindResearch, Text: "a permitted website redirects toward the machine's internal admin service", Relevant: []string{"r02"}},
	{ID: "qr03", Kind: KindResearch, Text: "may an identical hash bypass revoked access to another workspace's research", Relevant: []string{"r03"}},
	{ID: "qr04", Kind: KindResearch, Text: "how can the reader verify a claim initially found through a search result preview", Relevant: []string{"r04"}},
}

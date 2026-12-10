package learning

// ReadView keeps internal deduplication/failure bookkeeping out of agent context.
type ReadView struct {
	ID             string     `json:"id"`
	Topic          string     `json:"topic"`
	Kind           string     `json:"kind"`
	Status         string     `json:"status"`
	Trust          string     `json:"trust"`
	Summary        string     `json:"summary"`
	Content        string     `json:"content,omitempty"`
	Evidence       []Evidence `json:"evidence,omitempty"`
	Helpful        int        `json:"helpful,omitempty"`
	Observations   int        `json:"observations"`
	Freshness      string     `json:"freshness"`
	ExpiresAt      string     `json:"expires_at"`
	ContentOmitted bool       `json:"content_omitted,omitempty"`
	Recovery       string     `json:"recovery"`
}

type RecallView struct {
	Records []ReadView `json:"records"`
	Omitted int        `json:"omitted,omitempty"`
}

func Project(records []Record) RecallView {
	view := RecallView{Records: make([]ReadView, 0, len(records))}
	for _, record := range records {
		content := record.Content
		if content == record.Summary {
			content = ""
		}
		view.Records = append(view.Records, ReadView{ID: record.ID, Topic: record.Topic, Kind: record.Kind, Status: record.Status, Trust: record.Trust, Summary: record.Summary, Content: content, Evidence: record.Evidence, Helpful: record.Helpful, Observations: record.Observations, Freshness: record.Freshness, ExpiresAt: record.ExpiresAt, Recovery: "prowl knowledge show learned/" + record.ID + ".md"})
	}
	return view
}

func (view *RecallView) Reduce() bool {
	for i := len(view.Records) - 1; i >= 0; i-- {
		if view.Records[i].Content != "" {
			view.Records[i].Content = ""
			view.Records[i].ContentOmitted = true
			return true
		}
	}
	if len(view.Records) == 0 {
		return false
	}
	view.Records = view.Records[:len(view.Records)-1]
	view.Omitted++
	return true
}

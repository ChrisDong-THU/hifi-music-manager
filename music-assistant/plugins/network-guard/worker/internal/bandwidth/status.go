package bandwidth

// Status is the public dashboard contract shared by the worker and the preview.
// Counters are indexed by route (direct, proxy). Times are Unix seconds.
type Status struct {
	TidalDisabled bool                  `json:"tidalDisabled"`
	Metadata      Metadata              `json:"metadata"`
	Mode          string                `json:"mode"`
	Now           int64                 `json:"now"`
	Since         int64                 `json:"since"`
	Until         int64                 `json:"until"`
	RetryAt       int64                 `json:"retryAt"`
	Probing       bool                  `json:"probing"`
	Successes     int                   `json:"successes"`
	Required      int                   `json:"requiredSuccesses"`
	History       [LiveSeconds][2]int64 `json:"history"`
	Active        [2]int64              `json:"active"`
	Total         [2]int64              `json:"total"`
	Errors        [2]int64              `json:"errors"`
	Protocol      string                `json:"protocol"`
	Hooks         Hooks                 `json:"hooks"`
	Ready         bool                  `json:"ready"`
	Demo          bool                  `json:"demo,omitempty"`
}

type Hooks struct {
	Dash bool `json:"dash"`
	File bool `json:"file"`
}

type Metadata struct {
	Enabled  bool   `json:"enabled"`
	Protocol string `json:"protocol,omitempty"`
	Active   int64  `json:"active"`
	Opened   int64  `json:"opened"`
	Failed   int64  `json:"failed"`
}

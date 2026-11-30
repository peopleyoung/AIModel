package llm

type Deployment struct {
	ContextKey   string       `json:"context_key,omitempty"`
	Configured   bool         `json:"configured"`
	Model        string       `json:"model"`
	Capabilities Capabilities `json:"capabilities"`
}

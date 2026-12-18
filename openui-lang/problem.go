package openuilang

// Source names what found a [Problem].
type Source string

// The sources of spec §8.2.
const (
	SourceParser   Source = "parser"
	SourceRuntime  Source = "runtime"
	SourceQuery    Source = "query"
	SourceMutation Source = "mutation"
)

// Problem is the error object of spec §8.3: what went wrong and where, ready
// to hand back to the model that wrote the program.
type Problem struct {
	Source Source `json:"source"`
	// Code is one of the codes of spec §8.2, such as "unknown-component", or
	// "too-deep" and "too-large" when a limit cut the program off.
	Code        string `json:"code"`
	StatementID string `json:"statementId,omitempty"`
	Component   string `json:"component,omitempty"`
	Path        string `json:"path,omitempty"`
	Message     string `json:"message"`
	Hint        string `json:"hint,omitempty"`
	ToolName    string `json:"toolName,omitempty"`
	// Severity is "warning" for a problem the page renders through, today
	// only the fallback entry's no-root. It is empty otherwise.
	Severity string `json:"severity,omitempty"`
}

// Fatal reports whether nothing renders because of p.
func (p *Problem) Fatal() bool {
	switch p.Code {
	case "no-root", "parse-failed", "parse-exception":
		return p.Severity != "warning"
	}
	return false
}

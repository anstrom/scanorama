package productcatalog

// RuleDiagnostic describes a rule loading or validation result safe to show to callers.
type RuleDiagnostic struct {
	Source   string `json:"source" validate:"required" enums:"bundled,administrator,private"`
	Message  string `json:"message" validate:"required"`
	Recovery string `json:"recovery,omitempty"`
}

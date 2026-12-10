package gomod

// BuildFile holds parsed directives; it does not establish an effective build list.
type BuildFile struct {
	FlagsUnknown      bool          `json:"flagsUnknown,omitempty"`
	VendorPresent     bool          `json:"vendorPresent,omitempty"`
	Readable          bool          `json:"readable"`
	UsesValid         bool          `json:"usesValid"`
	Uses              []string      `json:"uses,omitempty"`
	RequiresValid     bool          `json:"requiresValid"`
	Requires          []Requirement `json:"requires,omitempty"`
	ReplacementsValid bool          `json:"replacementsValid"`
	Replacements      []Replacement `json:"replacements,omitempty"`
}

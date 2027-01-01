package types

type Skill struct {
	Metadata
	SkillManifest
	RepoID          string `json:"repoID,omitempty"`
	RepoURL         string `json:"repoURL,omitempty"`
	RepoRef         string `json:"repoRef,omitempty"`
	CommitSHA       string `json:"commitSHA,omitempty"`
	RelativePath    string `json:"relativePath,omitempty"`
	InstallHash     string `json:"installHash,omitempty"`
	Valid           bool   `json:"valid,omitempty"`
	ValidationError string `json:"validationError,omitempty"`
	LastIndexedAt   Time   `json:"lastIndexedAt,omitzero"`
}

type SkillManifest struct {
	Name           string            `json:"name,omitempty"`
	Description    string            `json:"description,omitempty"`
	DisplayName    string            `json:"displayName,omitempty"`
	License        string            `json:"license,omitempty"`
	Compatibility  string            `json:"compatibility,omitempty"`
	AllowedTools   string            `json:"allowedTools,omitempty"`
	MetadataValues map[string]string `json:"metadata,omitempty"`
}

type SkillList List[Skill]

// SkillStats counts the skills a caller can see. Unlike SkillList, it is not cut to a page.
type SkillStats struct {
	// Skills is how many skills the caller can see.
	Skills int `json:"skills"`
	// Sources is how many distinct repositories those skills come from.
	Sources int `json:"sources"`
	// Invalid is how many of those skills failed validation. Only ?all=true lists invalid skills.
	Invalid int `json:"invalid"`
}

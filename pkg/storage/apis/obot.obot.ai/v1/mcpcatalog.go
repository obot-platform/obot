package v1

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"slices"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	CatalogEntryTunnelSourceRevisionAnnotation = "obot.obot.ai/tunnel-source-revision"
)

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

type MCPCatalog struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`

	Spec   MCPCatalogSpec   `json:"spec"`
	Status MCPCatalogStatus `json:"status"`
}

type MCPCatalogSpec struct {
	DisplayName               string            `json:"displayName,omitempty"`
	SourceURLs                []string          `json:"sourceURLs,omitempty"`
	SourceURLGitCredentialIDs map[string]string `json:"sourceURLGitCredentialIDs,omitempty"`
}

type MCPCatalogStatus struct {
	LastSyncTime metav1.Time `json:"lastSyncTime,omitzero"`
	// SyncErrors is a map of source URLs to the error encountered while syncing it, if any.
	SyncErrors map[string]string `json:"syncErrors,omitempty"`
	// SkippedHostedEntries is a map of source URLs to the number of hosted entries of the source that remote-only mode
	// did not sync, if any.
	SkippedHostedEntries map[string]int `json:"skippedHostedEntries,omitempty"`
	IsSyncing            bool           `json:"isSyncing,omitempty"`
}

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

type MCPCatalogList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata"`

	Items []MCPCatalog `json:"items"`
}

func (in *MCPCatalog) GetColumns() [][]string {
	return [][]string{
		{"Name", "Name"},
		{"Source URLs", "Spec.SourceURLs"},
		{"Last Synced", "{{ago .Status.LastSyncTime}}"},
	}
}

func tunnelSourceRevisionKey(source string) string {
	digest := sha256.Sum256([]byte(source))
	return "obot.obot.ai/tunnel-source-" + hex.EncodeToString(digest[:16])
}

func (in *MCPCatalog) TunnelSourceRevision(source string) string {
	return in.Annotations[tunnelSourceRevisionKey(source)]
}

// SetSources changes the approval generation atomically with source membership.
func (in *MCPCatalog) SetSources(sources []string) {
	for _, old := range in.Spec.SourceURLs {
		if !slices.Contains(sources, old) {
			delete(in.Annotations, tunnelSourceRevisionKey(old))
		}
	}
	for _, source := range sources {
		if !slices.Contains(in.Spec.SourceURLs, source) {
			if in.Annotations == nil {
				in.Annotations = make(map[string]string)
			}
			in.Annotations[tunnelSourceRevisionKey(source)] = rand.Text()
		}
	}
	in.Spec.SourceURLs = sources
}

func (in *MCPCatalog) CurrentTunnelAssignment(entry *MCPServerCatalogEntry) *CatalogEntryTunnelAssignment {
	assignment := entry.Spec.TunnelAssignment
	if assignment == nil || !entry.IsGitManaged() || entry.Spec.MCPCatalogName != in.Name ||
		assignment.SourceURL != entry.Spec.SourceURL || assignment.EntryKey != entry.Spec.Manifest.EntryKey ||
		!slices.Contains(in.Spec.SourceURLs, assignment.SourceURL) ||
		in.TunnelSourceRevision(assignment.SourceURL) != entry.Annotations[CatalogEntryTunnelSourceRevisionAnnotation] {
		return nil
	}
	return assignment
}

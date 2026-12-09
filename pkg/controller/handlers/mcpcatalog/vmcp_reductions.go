package mcpcatalog

import (
	"bytes"
	"encoding/json"
	"slices"

	"github.com/obot-platform/obot/apiclient/types"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	vmcpconfig "github.com/obot-platform/obot/pkg/vmcp"
)

// reduceCatalogVMCP keeps deployed snapshots and intersects profile grants.
// Applying the requested profiles outright could grant access to the old target.
func reduceCatalogVMCP(existing *v1.VMCP, requested *types.VMCPManifest, removeComponents bool) *v1.VMCP {
	reduced := existing.DeepCopy()
	manifest := &reduced.Spec.Manifest
	if removeComponents {
		manifest.Components = slices.DeleteFunc(manifest.Components, func(component types.VMCPComponent) bool {
			if slices.ContainsFunc(requested.Components, func(candidate types.VMCPComponent) bool { return candidate.ID == component.ID }) {
				return false
			}
			delete(reduced.Spec.ComponentCatalogReferences, component.ID)
			delete(reduced.Spec.ComponentStaticConfigurationHashes, component.ID)
			return true
		})
		vmcpconfig.PruneRemovedComponentProfiles(existing.Spec.Manifest.Components, manifest)
	}

	// Each profile is narrowed against its own Git definition, so a broken profile does not block
	// revocations in the others. A profile whose Git definition is broken, or whose ID is defined
	// twice, is left as deployed rather than guessing what was meant; the failed update reports it.
	// A profile removed from Git is revoked. Component removals have already pruned old grants.
	profiles := make(map[string]types.VMCPProfile, len(requested.Profiles))
	duplicated := make(map[string]struct{})
	for _, profile := range requested.Profiles {
		if _, ok := profiles[profile.ID]; ok {
			duplicated[profile.ID] = struct{}{}
		}
		profiles[profile.ID] = profile
	}

	var narrowed []types.VMCPProfile
	for _, previous := range manifest.Profiles {
		next, ok := profiles[previous.ID]
		if !ok {
			continue
		}
		candidate := *requested
		candidate.Profiles = []types.VMCPProfile{next}
		if _, ambiguous := duplicated[previous.ID]; ambiguous || candidate.ValidateProfiles() != nil {
			narrowed = append(narrowed, previous)
			continue
		}

		previous.Subjects = intersectProfileSubjects(previous.Subjects, next.Subjects)
		if len(previous.Subjects) == 0 {
			continue
		}
		previous.Permissions = intersectProfilePermissions(previous, next, manifest.Components)
		narrowed = append(narrowed, previous)
	}
	for i := range narrowed {
		for id, grant := range narrowed[i].Permissions.AllowedComponents {
			grant.AllowedTools = slices.DeleteFunc(slices.Clone(grant.AllowedTools), func(tool string) bool {
				return manifest.ValidateToolReference(types.VMCPToolReference{ComponentID: id, Name: tool}) != nil
			})
			narrowed[i].Permissions.AllowedComponents[id] = grant
		}
	}
	// Drop only the profiles that no longer validate; names and IDs come from the
	// previous, already unique profiles.
	manifest.Profiles = slices.DeleteFunc(narrowed, func(profile types.VMCPProfile) bool {
		candidate := *manifest
		candidate.Profiles = []types.VMCPProfile{profile}
		return candidate.ValidateProfiles() != nil
	})

	// Compare the stored JSON form: equality.Semantic treats nil and empty slices as equal, but
	// a nil AllowedTools grants every tool and an empty one grants none. An encoding failure
	// applies the reduction rather than risk dropping a revocation.
	before, beforeErr := json.Marshal(existing.Spec)
	after, afterErr := json.Marshal(reduced.Spec)
	if beforeErr == nil && afterErr == nil && bytes.Equal(before, after) {
		return nil
	}
	return reduced
}

func intersectProfileSubjects(before, after []types.Subject) []types.Subject {
	// The wildcard covers users only. Other selectors can be intersected
	// exactly when both versions name the same subject.
	wildcard := types.Subject{Type: types.SubjectTypeSelector, ID: types.SubjectWildcardID}
	allBefore, allAfter := slices.Contains(before, wildcard), slices.Contains(after, wildcard)
	var result []types.Subject
	for _, subject := range before {
		if slices.Contains(after, subject) || (subject != wildcard && subject.Type != types.SubjectTypeAgent && allAfter) {
			result = append(result, subject)
		}
	}
	if allBefore && !allAfter {
		for _, subject := range after {
			if subject.Type != types.SubjectTypeAgent && !slices.Contains(result, subject) {
				result = append(result, subject)
			}
		}
	}
	return result
}

func intersectProfilePermissions(before, after types.VMCPProfile, components []types.VMCPComponent) types.VMCPProfilePermissions {
	if before.Permissions.AllowAllComponents && after.Permissions.AllowAllComponents {
		return types.VMCPProfilePermissions{AllowAllComponents: true}
	}
	grants := make(map[string]types.VMCPComponentSet)
	for _, component := range components {
		id := component.ID
		if !vmcpconfig.ProfileGrantsComponent(before, id) || !vmcpconfig.ProfileGrantsComponent(after, id) {
			continue
		}
		old, next := before.Permissions.AllowedComponents[id], after.Permissions.AllowedComponents[id]
		if before.Permissions.AllowAllComponents {
			old.AllowedTools = nil
		}
		if after.Permissions.AllowAllComponents {
			next.AllowedTools = nil
		}
		switch {
		case old.AllowedTools == nil || slices.Contains(old.AllowedTools, "*"):
			grants[id] = next
		case next.AllowedTools == nil || slices.Contains(next.AllowedTools, "*"):
			grants[id] = old
		default:
			grants[id] = types.VMCPComponentSet{AllowedTools: slices.DeleteFunc(slices.Clone(old.AllowedTools), func(tool string) bool {
				return !slices.Contains(next.AllowedTools, tool)
			})}
		}
	}
	return types.VMCPProfilePermissions{AllowedComponents: grants}
}

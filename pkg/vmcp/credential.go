package vmcp

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"uuid"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/principal"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/utils"
)

const (
	configurationCredentialName = "configuration"
	configurationKeyPrefix      = "vmcp.v1."
)

// fixedConfigurationReads holds the fixed configurations of vMCPs read during one call, so that a call that resolves
// many components of a vMCP, such as AgentReadiness, reads and decrypts its fixed configuration once. It lives only as
// long as the context of that call: nothing is kept across requests.
type fixedConfigurationReads struct {
	lock   sync.Mutex
	values map[string]map[string]string
}

type fixedConfigurationReadsKey struct{}

// SetStaticConfigurationHashes records both the deployment-wide synchronization
// hash and the component hashes used to retain unrelated migrated overrides.
func SetStaticConfigurationHashes(vmcp *v1.VMCP, configuration map[string]string) {
	vmcp.Spec.StaticConfigurationHash = utils.Digest(configuration)
	vmcp.Spec.ComponentStaticConfigurationHashes = make(map[string]string, len(vmcp.Spec.Manifest.Components))
	for _, component := range vmcp.Spec.Manifest.Components {
		values := map[string]string{}
		for _, policy := range component.Configuration {
			if policy.Policy == types.VMCPConfigurationPolicyFixed {
				if value, ok := configuration[ConfigurationKey(component.ID, policy.Key)]; ok {
					values[policy.Key] = value
				}
			}
		}
		vmcp.Spec.ComponentStaticConfigurationHashes[component.ID] = utils.Digest(values)
	}
}

// ConfigurationCredentialName is the name used for VMCP configuration credentials.
func ConfigurationCredentialName() string {
	return configurationCredentialName
}

func StaticConfigurationCredentialName(vmcp *v1.VMCP) string {
	if vmcp.Spec.StaticConfigurationCredentialName != "" {
		return vmcp.Spec.StaticConfigurationCredentialName
	}
	return ConfigurationCredentialName()
}

// VersionStaticConfiguration lets a manifest and its credential revision be
// published together without overwriting credentials used by the old manifest.
// The vMCP status handler deletes superseded revisions once a newer one is published.
func VersionStaticConfiguration(vmcp *v1.VMCP, configuration map[string]string) {
	SetStaticConfigurationHashes(vmcp, configuration)
	vmcp.Spec.StaticConfigurationCredentialName = ConfigurationCredentialName() + "-" + vmcp.Spec.StaticConfigurationHash
}

// StaticConfigurationCredentialContext scopes fixed configuration to a VMCP.
func StaticConfigurationCredentialContext(vmcpID string) string {
	return "vmcp/" + vmcpID
}

// InstanceConfigurationCredentialContext scopes user configuration to a VMCP instance.
func InstanceConfigurationCredentialContext(instanceID string) string {
	return "vmcp-instance/" + instanceID
}

// InstanceTakesUserConfiguration reports whether the configuration credential of instance
// (InstanceConfigurationCredentialContext) is read for its component servers and connections: a user's holds the
// values the user entered, and the instance of a user's setup through an agent (PairOwner) the values the user entered
// through the agent. An agent never enters configuration and is given only values fixed for everyone, by the vMCP or
// the catalog entry, so an agent's own is never read, whatever is stored there.
func InstanceTakesUserConfiguration(instance v1.VMCPInstance) bool {
	_, agent := principal.ParseAgent(instance.Spec.UserID)
	return !agent
}

// ConfigurationKey qualifies a configuration key with its VMCP component ID.
// Component IDs cannot contain periods, so configuration keys may contain them
// without making the encoded key ambiguous.
func ConfigurationKey(componentID, key string) string {
	return configurationKeyPrefix + componentID + "." + key
}

// ParseConfigurationKey parses a key produced by ConfigurationKey.
func ParseConfigurationKey(key string) (componentID, configurationKey string, ok bool) {
	remainder, ok := strings.CutPrefix(key, configurationKeyPrefix)
	if !ok {
		return "", "", false
	}

	componentID, configurationKey, ok = strings.Cut(remainder, ".")
	return componentID, configurationKey, ok && componentID != "" && configurationKey != ""
}

// InitializeComponentIDs assigns new IDs to every component during VMCP creation.
// Clients cannot choose IDs because they form part of the credential namespace.
func InitializeComponentIDs(manifest *types.VMCPManifest) error {
	for index := range manifest.Components {
		if manifest.Components[index].ID != "" {
			return fmt.Errorf("component %q ID is server-assigned and must be omitted", manifest.Components[index].Name)
		}
		manifest.Components[index].ID = uuid.New().String()
	}
	return nil
}

// ReconcileComponentIDs preserves IDs during update and assigns IDs to newly
// added components. A supplied ID must already belong to the VMCP.
func ReconcileComponentIDs(existing types.VMCPManifest, desired *types.VMCPManifest) error {
	existingByID := make(map[string]struct{}, len(existing.Components))
	existingByName := make(map[string]string, len(existing.Components))
	for _, component := range existing.Components {
		if component.ID != "" {
			existingByID[component.ID] = struct{}{}
			existingByName[component.Name] = component.ID
		}
	}

	for index := range desired.Components {
		component := &desired.Components[index]
		if component.ID == "" {
			if existingID := existingByName[component.Name]; existingID != "" {
				component.ID = existingID
			} else {
				component.ID = uuid.New().String()
			}
			continue
		}
		if _, ok := existingByID[component.ID]; !ok {
			return fmt.Errorf("component %q has unknown ID %q", component.Name, component.ID)
		}
	}
	return nil
}

// ExtractStaticConfiguration removes fixed values from a manifest and returns
// them in the flat representation used by the credential store. Empty values
// are omitted because they represent missing configuration.
func ExtractStaticConfiguration(manifest *types.VMCPManifest, existingConfig map[string]string) map[string]string {
	configuration := map[string]string{}
	for componentIndex := range manifest.Components {
		component := &manifest.Components[componentIndex]
		for policyIndex := range component.Configuration {
			policy := &component.Configuration[policyIndex]
			// Secret-bound values are resolved at launch, so a previously stored
			// literal must not linger in the credential.
			if policy.Policy == types.VMCPConfigurationPolicyFixed && policy.SecretBinding == nil {
				val := existingConfig[ConfigurationKey(component.ID, policy.Key)]
				if policy.Value != "" {
					val = policy.Value
				}
				if val != "" {
					configuration[ConfigurationKey(component.ID, policy.Key)] = val
				}
			}
			policy.Value = ""
		}
	}
	return configuration
}

// ValidateAndEncodeUserConfiguration validates that every supplied value is
// user-allowed by the VMCP and returns the credential-store representation.
func ValidateAndEncodeUserConfiguration(manifest types.VMCPManifest, configuration types.VMCPConfiguration) (map[string]string, error) {
	components := make(map[string]map[string]types.VMCPConfigurationPolicyType, len(manifest.Components))
	// Catalog-static and Secret-bound values belong to the catalog entry or the vMCP, never to a user, even when a
	// policy marks the key userAllowed. Catalog sync does not remove such policies, so they are refused here.
	serverOwned := make(map[string]map[string]struct{}, len(manifest.Components))
	for _, component := range manifest.Components {
		owned := map[string]struct{}{}
		for _, config := range ComponentConfig(component) {
			if config.Static || config.SecretBinding != nil {
				owned[config.Key] = struct{}{}
			}
		}
		serverOwned[component.ID] = owned
		if remote := component.CatalogEntry.Manifest.RemoteConfig; remote != nil && remote.FixedURL == "" && remote.Hostname != "" {
			if userURL := strings.TrimSpace(configuration.Components[component.ID]["__url"]); userURL != "" {
				if err := types.ValidateURLHostname(userURL, remote.Hostname); err != nil {
					return nil, fmt.Errorf("invalid URL for component %q: %w", component.ID, err)
				}
			}
		}
		policies := make(map[string]types.VMCPConfigurationPolicyType, len(component.Configuration))
		for _, policy := range component.Configuration {
			policies[policy.Key] = policy.Policy
		}
		components[component.ID] = policies
	}

	result := map[string]string{}
	for componentID, values := range configuration.Components {
		policies, ok := components[componentID]
		if !ok {
			return nil, fmt.Errorf("unknown component ID %q", componentID)
		}
		for key, value := range values {
			if _, owned := serverOwned[componentID][key]; owned || policies[key] != types.VMCPConfigurationPolicyUserAllowed {
				return nil, fmt.Errorf("configuration %q for component %q is not user-allowed", key, componentID)
			}
			if value = strings.TrimSpace(value); value != "" {
				result[ConfigurationKey(componentID, key)] = value
			}
		}
	}
	return result, nil
}

// ComponentServerConfiguration returns the configuration a component's server is given, by plain key: the vMCP's
// fixed values (staticConfiguration, keyed by ConfigurationKey) for its fixed keys, and the connection's own values
// (userConfiguration, likewise keyed) for its user-allowed keys, which an agent's connection never has: nothing enters
// configuration for an agent.
func ComponentServerConfiguration(component types.VMCPComponent, staticConfiguration, userConfiguration map[string]string) map[string]string {
	configuration := make(map[string]string)
	for _, policy := range component.Configuration {
		var source map[string]string
		switch policy.Policy {
		case types.VMCPConfigurationPolicyFixed:
			source = staticConfiguration
		case types.VMCPConfigurationPolicyUserAllowed:
			source = userConfiguration
		default:
			continue
		}

		if value, ok := source[ConfigurationKey(component.ID, policy.Key)]; ok {
			configuration[policy.Key] = value
		}
	}
	return configuration
}

// WithFixedConfigurationReads returns ctx in which ReadFixedConfiguration reads each vMCP's fixed configuration once.
func WithFixedConfigurationReads(ctx context.Context) context.Context {
	if _, ok := ctx.Value(fixedConfigurationReadsKey{}).(*fixedConfigurationReads); ok {
		return ctx
	}
	return context.WithValue(ctx, fixedConfigurationReadsKey{}, &fixedConfigurationReads{values: map[string]map[string]string{}})
}

// ReadFixedConfiguration returns the fixed configuration of the vMCP named vmcpName, as read returns it, reading it at
// most once in a context from WithFixedConfigurationReads, and on every call otherwise. A failed read is not kept.
func ReadFixedConfiguration(ctx context.Context, vmcpName string, read func() (map[string]string, error)) (map[string]string, error) {
	reads, ok := ctx.Value(fixedConfigurationReadsKey{}).(*fixedConfigurationReads)
	if !ok {
		return read()
	}
	reads.lock.Lock()
	defer reads.lock.Unlock()
	if values, ok := reads.values[vmcpName]; ok {
		return values, nil
	}
	values, err := read()
	if err != nil {
		return nil, err
	}
	reads.values[vmcpName] = values
	return values, nil
}

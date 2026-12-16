package mcp

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/obot-platform/obot/apiclient/types"
	gateway "github.com/obot-platform/obot/pkg/gateway/client"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	vmcpaccess "github.com/obot-platform/obot/pkg/vmcp"
)

var (
	_ vmcpaccess.ComponentTargetResolver = ComponentTargets{}
	_ vmcpaccess.ComponentTargetResolver = (*SessionManager)(nil)
)

// ComponentTargets resolves the upstream URLs that vMCPs' preconfigured OAuth grants are bound to
// (vmcpaccess.ComponentTargetResolver), reading the values the vMCP fixes from the gateway's credentials.
type ComponentTargets struct {
	gatewayClient *gateway.Client
}

func NewComponentTargets(gatewayClient *gateway.Client) ComponentTargets {
	return ComponentTargets{gatewayClient: gatewayClient}
}

// ComponentTarget resolves the upstream URL that an agent's connection to a remote component reaches, as
// ComponentTargets.ComponentTarget does, for the vMCP controller's probes.
func (sm *SessionManager) ComponentTarget(ctx context.Context, vmcp v1.VMCP, component types.VMCPComponent) (vmcpaccess.ComponentTarget, error) {
	return NewComponentTargets(sm.gatewayClient).ComponentTarget(ctx, vmcp, component)
}

// ComponentTarget resolves the upstream URL that an agent's connection to a remote component reaches
// (vmcpaccess.ComponentTargetResolver). It builds the URL from the same values, merged and expanded by the same
// functions, as the agent's component server is given. An agent is given only values fixed for everyone, so no value a
// user would enter is read:
//
//   - The vMCP's fixed values are merged as the MCPServer controller merges them for the component server
//     (vmcpaccess.ComponentServerConfiguration).
//   - A hostname-constrained remote reaches the __url that the vMCP fixes, which must have the hostname, as the runtime
//     reads it (configureRemoteRuntime); a URL template is expanded with the catalog entry's static values as the
//     controller expands it for the server (ResolveURLTemplate, as resolvedComponentURL calls it).
//
// A component whose definition fixes the URL reaches it whoever connects. Only the values the URL needs are read. A URL
// that does not satisfy its hostname, or values that change the host a URL template pins, are an ErrBadRequest; a value
// it needs that neither the vMCP nor the catalog entry fixes leaves the URL empty, with the keys in Missing.
func (t ComponentTargets) ComponentTarget(ctx context.Context, vmcp v1.VMCP, component types.VMCPComponent) (vmcpaccess.ComponentTarget, error) {
	if url, ok := vmcpaccess.StaticComponentTargetURL(component); ok {
		return vmcpaccess.ComponentTarget{URL: url}, nil
	}
	remote := component.CatalogEntry.Manifest.RemoteConfig
	if !vmcpaccess.ComponentUsesOAuth(component) || remote == nil {
		return vmcpaccess.ComponentTarget{}, nil
	}
	var keys []string
	switch {
	case remote.Hostname != "":
		keys = []string{"__url"}
	case remote.URLTemplate != "":
		keys = URLTemplateReferences(remote.URLTemplate)
	default:
		return vmcpaccess.ComponentTarget{}, nil
	}

	var target vmcpaccess.ComponentTarget
	staticValues, err := t.fixedURLValues(ctx, vmcp, component, keys)
	if err != nil {
		return vmcpaccess.ComponentTarget{}, err
	}
	configuration := vmcpaccess.ComponentServerConfiguration(component, staticValues, nil)

	var missing []string
	switch {
	case remote.Hostname != "":
		if target.URL = configuration["__url"]; target.URL == "" {
			missing = []string{"__url"}
		} else if err := types.ValidateURLHostname(target.URL, remote.Hostname); err != nil {
			// The fixed URL is configuration, so it is not repeated; the hostname is the catalog entry's.
			return vmcpaccess.ComponentTarget{}, types.NewErrBadRequest("the URL the vMCP fixes for component %q does not have hostname %q", component.ID, remote.Hostname)
		}
	default:
		config, err := ResolveStaticConfiguration(ctx, t.gatewayClient, component.MCPServerCatalogEntryID, component.CatalogEntry.Manifest.StaticConfigurationRevision, component.CatalogEntry.Manifest.Config)
		if err != nil {
			return vmcpaccess.ComponentTarget{}, err
		}
		// As the MCPServer controller expands it for the server (resolvedComponentURL): only fixed values an admin
		// set count as text the admin wrote, and values that change the template's host are refused rather than reached.
		var adminKeys []string
		if FixedValuesAreAdminText(vmcp, component.ID) {
			for _, policy := range component.Configuration {
				if policy.Policy == types.VMCPConfigurationPolicyFixed {
					adminKeys = append(adminKeys, policy.Key)
				}
			}
		}
		target.URL, missing, err = ResolveURLTemplate(remote.URLTemplate, config, configuration, adminKeys)
		if err != nil {
			// The error names the template's variables, never their values.
			return vmcpaccess.ComponentTarget{}, types.NewErrBadRequest("the URL template of component %q: %v", component.ID, err)
		}
	}
	if len(missing) > 0 {
		target.URL, target.Missing = "", missing
	}
	return target, nil
}

// fixedURLValues returns the vMCP's fixed values, keyed by vmcpaccess.ConfigurationKey, when the vMCP fixes any of the
// keys a component's URL needs. It reads nothing otherwise.
func (t ComponentTargets) fixedURLValues(ctx context.Context, vmcp v1.VMCP, component types.VMCPComponent, keys []string) (map[string]string, error) {
	if !slices.ContainsFunc(component.Configuration, func(policy types.VMCPConfigurationPolicy) bool {
		return policy.Policy == types.VMCPConfigurationPolicyFixed && slices.Contains(keys, policy.Key)
	}) {
		return map[string]string{}, nil
	}
	return vmcpaccess.ReadFixedConfiguration(ctx, vmcp.Name, func() (map[string]string, error) {
		credential, err := t.gatewayClient.RevealCredential(ctx, []string{vmcpaccess.StaticConfigurationCredentialContext(vmcp.Name)}, vmcpaccess.StaticConfigurationCredentialName(&vmcp))
		if errors.As(err, &gateway.CredentialNotFoundError{}) {
			return map[string]string{}, nil
		} else if err != nil {
			return nil, fmt.Errorf("reveal the fixed configuration of vMCP %q: %w", vmcp.Name, err)
		}
		return credential.Secrets, nil
	})
}

// FixedValuesAreAdminText reports whether a vMCP's fixed values for a component count as text an admin wrote when a
// URL template's host is checked. A shared vMCP's fixed values do, since only admins create one. A personal vMCP's
// owner may be any user. A GitOps vMCP's fixed values come from its catalog source's committers, which is accepted for
// entries of the catalog's own sources, but an obot:: reference reaches entries of any catalog, with their admins'
// secrets and OAuth credentials, so there they must not move the entry's host.
func FixedValuesAreAdminText(vmcp v1.VMCP, componentID string) bool {
	if vmcp.Spec.UserID != "" {
		return false
	}
	return vmcp.Spec.SourceURL == "" || !strings.HasPrefix(vmcp.Spec.ComponentCatalogReferences[componentID], ObotCatalogSourceID+"::")
}

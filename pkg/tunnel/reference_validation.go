package tunnel

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/obot-platform/obot/apiclient/types"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/system"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
)

// InvalidReferenceError reports that a tunnel reference is not valid, as opposed to the check itself failing, such as
// storage being unavailable. Only the first is a fact about the reference that can be recorded and shown; the second
// must be retried.
type InvalidReferenceError struct {
	Err error
}

func (e *InvalidReferenceError) Error() string { return e.Err.Error() }

func (e *InvalidReferenceError) Unwrap() error { return e.Err }

// Invalid marks err as the reference being invalid (InvalidReferenceError).
func Invalid(err error) error {
	return &InvalidReferenceError{Err: err}
}

// IsInvalidReference reports whether err says that a reference is invalid, rather than that it could not be checked.
func IsInvalidReference(err error) bool {
	var invalid *InvalidReferenceError
	return errors.As(err, &invalid)
}

// ValidateCatalogEntryTunnelReferences verifies every tunnel reference in a
// catalog manifest.
func ValidateCatalogEntryTunnelReferences(ctx context.Context, client kclient.Client, manifest types.MCPServerCatalogEntryManifest) error {
	switch manifest.Runtime {
	case types.RuntimeRemote:
		if manifest.RemoteConfig == nil || manifest.RemoteConfig.TunnelName == "" {
			return nil
		}
		if manifest.RemoteConfig.URLTemplate != "" {
			return fmt.Errorf("remoteConfig.tunnelName cannot be used with remoteConfig.urlTemplate")
		}

		target := manifest.RemoteConfig.FixedURL
		if target == "" {
			target = manifest.RemoteConfig.Hostname
		}
		if target == "" {
			return fmt.Errorf("remoteConfig.tunnelName requires a fixedURL or hostname")
		}
		return ValidateReference(ctx, client, manifest.RemoteConfig.TunnelName, target)
	}
	return nil
}

// ValidateServerTunnelReferences verifies every tunnel reference in a runtime
// server manifest.
func ValidateServerTunnelReferences(ctx context.Context, client kclient.Client, manifest types.MCPServerManifest) error {
	switch manifest.Runtime {
	case types.RuntimeRemote:
		if manifest.RemoteConfig == nil || manifest.RemoteConfig.TunnelName == "" {
			return nil
		}
		if manifest.RemoteConfig.IsTemplate || manifest.RemoteConfig.URLTemplate != "" {
			return fmt.Errorf("remoteConfig.tunnelName cannot be used with a URL template")
		}

		target := manifest.RemoteConfig.URL
		if target == "" {
			target = manifest.RemoteConfig.Hostname
		}
		if target == "" {
			return fmt.Errorf("remoteConfig.tunnelName requires a URL or hostname")
		}
		return ValidateReference(ctx, client, manifest.RemoteConfig.TunnelName, target)
	}
	return nil
}

// ValidateReference checks that name identifies an MCPTunnel whose current
// AllowedURLs authorize target.
func ValidateReference(ctx context.Context, client kclient.Client, name, target string) error {
	if name != strings.TrimSpace(name) {
		return Invalid(fmt.Errorf("MCP tunnel name must not contain leading or trailing whitespace"))
	}
	target = strings.TrimSpace(target)
	if err := types.ValidateTunnelName(name); err != nil {
		return Invalid(err)
	}
	if client == nil {
		return fmt.Errorf("cannot validate MCP tunnel %q without storage", name)
	}

	var tunnel v1.MCPTunnel
	if err := client.Get(ctx, kclient.ObjectKey{
		Namespace: system.DefaultNamespace,
		Name:      name,
	}, &tunnel); err != nil {
		err = fmt.Errorf("failed to get MCP tunnel %q: %w", name, err)
		if apierrors.IsNotFound(err) {
			return Invalid(err)
		}
		return err
	}
	tunnelName := tunnel.Spec.Manifest.DisplayName
	if tunnelName == "" {
		tunnelName = name
	}
	if err := tunnel.Spec.Manifest.Validate(); err != nil {
		return Invalid(fmt.Errorf("MCP tunnel %q is invalid: %w", tunnelName, err))
	}
	if !tunnel.Spec.Manifest.AllowsURL(target) {
		return Invalid(fmt.Errorf("MCP tunnel %q does not allow target %q", tunnelName, target))
	}
	return nil
}

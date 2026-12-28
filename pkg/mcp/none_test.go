package mcp

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/obot-platform/obot/apiclient/types"
)

func TestNoneBackend(t *testing.T) {
	ctx := context.Background()
	b := newNoneBackend(8080)

	remote := ServerConfig{
		Runtime:    types.RuntimeVMCP,
		Components: []ComponentServer{{URL: "https://obot.example.com/mcp-connect/c1"}},
	}
	got, err := b.ensureServerDeployment(ctx, remote)
	if err != nil {
		t.Fatalf("vmcp: unexpected error: %v", err)
	}
	if got.Components[0].URL != "http://localhost:8080/mcp-connect/c1" {
		t.Fatalf("component URL not looped back: %s", got.Components[0].URL)
	}
	if err := b.deployServer(ctx, ServerConfig{Runtime: types.RuntimeRemote}); err != nil {
		t.Fatalf("remote deploy: unexpected error: %v", err)
	}
	if err := b.shutdownServer(ctx, "x", true); err != nil {
		t.Fatalf("shutdown: unexpected error: %v", err)
	}
	if _, allowed := b.remoteConfig(RemoteMCPURLValidationConfig{}); len(allowed) != 1 || allowed[0] != "localhost:8080" {
		t.Fatalf("unexpected allow list: %v", allowed)
	}

	for _, runtime := range []types.Runtime{types.RuntimeNPX, types.RuntimeUVX, types.RuntimeContainerized, types.RuntimeOpenAPI} {
		_, err := b.ensureServerDeployment(ctx, ServerConfig{Runtime: runtime})
		if nse, ok := errors.AsType[*ErrNotSupportedByBackend](err); !ok || !strings.Contains(nse.Error(), "remote-only mode") {
			t.Fatalf("%s: expected remote-only ErrNotSupportedByBackend, got %v", runtime, err)
		}
		if ErrHostedRuntimeUnavailable(RuntimeBackendNone, runtime) == nil {
			t.Fatalf("%s: expected rejection in none backend", runtime)
		}
		if ErrHostedRuntimeUnavailable("docker", runtime) != nil {
			t.Fatalf("%s: docker backend must not reject", runtime)
		}
	}
	// Unknown runtimes are left to validation, which reports them as unsupported.
	for _, runtime := range []types.Runtime{types.RuntimeRemote, types.RuntimeVMCP, types.RuntimeBuiltin, "", "http"} {
		if ErrHostedRuntimeUnavailable(RuntimeBackendNone, runtime) != nil {
			t.Fatalf("%s runtime must be allowed in none backend", runtime)
		}
	}
}

package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/obot-platform/nah/pkg/router"
	"github.com/obot-platform/obot/apiclient/types"
	vmcphandler "github.com/obot-platform/obot/pkg/controller/handlers/vmcp"
	"github.com/obot-platform/obot/pkg/principal/principaltest"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	vmcpaccess "github.com/obot-platform/obot/pkg/vmcp"
	"github.com/stretchr/testify/require"
	kuser "k8s.io/apiserver/pkg/authentication/user"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
)

// retryResponse is the response of a controller handler, which records the delay it asks to be run again after.
type retryResponse struct {
	delay time.Duration
}

// wholeStatusClient saves a status update as an update of the whole object, for test storage without a status
// subresource.
type wholeStatusClient struct {
	kclient.WithWatch
}

type wholeStatusWriter struct {
	kclient.SubResourceWriter
	client kclient.Client
}

func (*retryResponse) Attributes() map[string]any {
	return map[string]any{}
}

func (r *retryResponse) RetryAfter(delay time.Duration) {
	if r.delay == 0 || delay < r.delay {
		r.delay = delay
	}
}

func (c wholeStatusClient) Status() kclient.SubResourceWriter {
	return wholeStatusWriter{SubResourceWriter: c.WithWatch.Status(), client: c.WithWatch}
}

func (w wholeStatusWriter) Update(ctx context.Context, obj kclient.Object, _ ...kclient.SubResourceUpdateOption) error {
	return w.client.Update(ctx, obj)
}

// probeManager is the session manager of a probe, which may reach the test servers on the loopback.
func probeManager() *SessionManager {
	return &SessionManager{remoteURLValidationConfig: RemoteMCPURLValidationConfig{AllowLocalhostMCP: true}}
}

// TestProbeOAuthRequirement checks what the background probe of the vMCP controller finds: a server that challenges
// initialize, as one with dynamic client registration does, and one that only publishes its protected resource metadata
// ask for OAuth; one that does neither does not; and a server whose answers say nothing either way is an error, which
// the controller records as unknown. The probe's requests, unauthenticated and ending their session, are the start's
// (TestStartOAuthAuthorizationFindsLateChallenges), as is a challenge to tools/list.
func TestProbeOAuthRequirement(t *testing.T) {
	for _, tt := range []struct {
		name      string
		challenge string
		wellKnown bool
		toolsList http.HandlerFunc
		want      bool
		// wantErr is part of the error of a probe that cannot tell.
		wantErr string
	}{
		{
			name:      "initialize challenge",
			challenge: "initialize",
			want:      true,
		},
		{
			name:      "only published metadata",
			wellKnown: true,
			want:      true,
		},
		{
			name: "no OAuth",
		},
		{
			name: "tools/list failure",
			toolsList: func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "unavailable", http.StatusServiceUnavailable)
			},
			wantErr: "tools/list was answered with status 503",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			upstream := newLateChallengeUpstream(t, tt.challenge, tt.wellKnown, tt.toolsList)
			required, err := probeManager().ProbeOAuthRequirement(t.Context(), upstream.mcpURL(), "")
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
				require.Equal(t, tt.want, required)
			}
		})
	}
}

// TestProbeOAuthRequirementIsUnknownWithoutEvidence checks that a server whose answer is not an OAuth challenge is not
// taken to ask for OAuth: a 401 from which no authorization could start, as a server that wants an API key may send,
// and an initialize that is refused outright, are both errors, which the controller records as unknown.
func TestProbeOAuthRequirementIsUnknownWithoutEvidence(t *testing.T) {
	for _, tt := range []struct {
		name    string
		handler http.HandlerFunc
		wantErr string
	}{
		{
			name: "a 401 without OAuth metadata",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("WWW-Authenticate", `Bearer realm="api"`)
				http.Error(w, "an API key is required", http.StatusUnauthorized)
			},
			wantErr: "publishes no OAuth authorization server metadata",
		},
		{
			name:    "initialize refused",
			handler: http.NotFound,
			wantErr: "initialize was answered with status 404",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(tt.handler)
			t.Cleanup(server.Close)
			required, err := probeManager().ProbeOAuthRequirement(t.Context(), server.URL+"/mcp", "")
			require.ErrorContains(t, err, tt.wantErr)
			require.False(t, required)
		})
	}
}

// TestAgentReadinessReportAgreesWithConnectForProbedOAuth is TestAgentReadinessReportAgreesWithConnect for a component
// without static OAuth that uses dynamic client registration and challenges initialize, from the vMCP controller's
// probe of it to the agent's connection. Before the probe, nothing shows that it needs OAuth, so every agent is ready.
// Once the controller has probed it, readiness and connect both refuse every agent granted the component while the
// vMCP holds no grant for it, with oauth_required, and the component's preconfigured OAuth state says it needs
// authorization; one grant, authorized on the vMCP, makes them all ready. An agent whose profiles do not grant the
// component is ready throughout. The status of the vMCP holds no URL. Users are never refused, and use the grant once
// the vMCP holds it.
func TestAgentReadinessReportAgreesWithConnectForProbedOAuth(t *testing.T) {
	upstream := newLateChallengeUpstream(t, "initialize", false, nil)
	vmcp, one, two := grantVMCP("vmcp1agreeprobe", false)
	vmcp.Spec.Manifest.Components[0].CatalogEntry.Manifest.RemoteConfig.FixedURL = upstream.mcpURL()
	one.Spec.Manifest.RemoteConfig.URL = upstream.mcpURL()
	storageClient := newVMCPTestStorage(vmcp, one, two)
	runVMCPInstanceController(t, storageClient, vmcp.DeepCopy())
	gateway := newGrantTestGateway(t)
	manager, grants := newGrantTestManager(storageClient, gateway)
	stored := func() *v1.VMCP {
		t.Helper()
		current := &v1.VMCP{}
		require.NoError(t, storageClient.Get(t.Context(), kclient.ObjectKeyFromObject(vmcp), current))
		return current
	}
	// requireUser requires that a user connects, never refused, with the vMCP's grant for the component when it holds
	// one, and otherwise with none, so with their own OAuth.
	requireUser := func(preconfigured bool) {
		t.Helper()
		cfg := connectVMCP(t, manager, vmcp.Name, principaltest.AsUser(&kuser.DefaultInfo{UID: "7"}))
		require.Equal(t, preconfigured, cfg.Components[0].OAuthGrant != nil)
	}

	requireReadinessAgreesWithConnect(t, manager, stored(), "not probed yet", map[uint]bool{7: true, 8: true, 9: true})
	requireUser(false)

	handler := vmcphandler.New(gateway, nil, nil, manager)
	response := &retryResponse{}
	require.NoError(t, handler.ProbeComponentOAuth(router.Request{Ctx: t.Context(), Client: wholeStatusClient{storageClient}, Object: stored()}, response))
	probed := stored()
	record := probed.Status.ComponentOAuth["one"]
	require.Equal(t, v1.VMCPComponentOAuthRequired, record.Required)
	encoded, err := json.Marshal(probed.Status)
	require.NoError(t, err)
	require.False(t, strings.Contains(string(encoded), upstream.server.URL), "the status holds the URL probed")
	// The next probe is the daily recheck, give or take a tenth of a day.
	require.InDelta(t, (24 * time.Hour).Seconds(), response.delay.Seconds(), (24*time.Hour/10).Seconds()+5)
	requireProbesUnauthenticated(t, upstream.recorded())

	reasons := requireReadinessAgreesWithConnect(t, manager, probed, "probed: asks for OAuth", map[uint]bool{7: false, 8: false, 9: true})
	required := []vmcpaccess.ReadinessReason{{ComponentID: "one", Code: types.AgentReadinessOAuthRequired}}
	require.Equal(t, required, reasons["agent:7"])
	require.Equal(t, required, reasons["agent:8"])
	status, err := grants.Status(t.Context(), *probed, "one")
	require.NoError(t, err)
	require.Equal(t, types.VMCPPreconfiguredOAuthNeedsAuthorization, status.State)
	requireUser(false)

	storeGrant(t, gateway, vmcp.Name, upstream.mcpURL(), "grant-one")
	requireReadinessAgreesWithConnect(t, manager, probed, "the vMCP authorized", map[uint]bool{7: true, 8: true, 9: true})
	requireUser(true)
}

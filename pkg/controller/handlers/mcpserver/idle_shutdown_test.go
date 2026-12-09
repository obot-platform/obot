package mcpserver

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/obot-platform/nah/pkg/router"
	"github.com/obot-platform/obot/pkg/mcp"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8sscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

// An idle server is marked before it is stopped, so the gateway refuses a watch that reconnects as the stop breaks
// it. A stop that fails leaves the mark, and the next pass stops the server again: it is never left running and
// marked stopped.
func TestShutdownIdleServersMarksShutdownBeforeStopping(t *testing.T) {
	server := newMCPServer("idle-server")
	server.Status.LastRequestTime = metav1.NewTime(time.Now().Add(-2 * time.Hour))
	client := newFakeClient(t, server)
	gateway := newTestGatewayClient(t)

	stored := func() *v1.MCPServer {
		t.Helper()
		var current v1.MCPServer
		require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(server), &current))
		return &current
	}

	// Stopping a server on Kubernetes prunes its objects, which LISTs them: record the mark each stop sees, and fail
	// the stop while failStop is set.
	var (
		failStop       bool
		idleDuringStop []*bool
	)
	mapper := meta.NewDefaultRESTMapper([]schema.GroupVersion{corev1.SchemeGroupVersion, appsv1.SchemeGroupVersion})
	for _, kind := range []string{"Secret", "Service"} {
		mapper.Add(corev1.SchemeGroupVersion.WithKind(kind), meta.RESTScopeNamespace)
	}
	mapper.Add(appsv1.SchemeGroupVersion.WithKind("Deployment"), meta.RESTScopeNamespace)
	cluster := fake.NewClientBuilder().WithScheme(k8sscheme.Scheme).WithRESTMapper(mapper).WithInterceptorFuncs(interceptor.Funcs{
		List: func(ctx context.Context, c kclient.WithWatch, list kclient.ObjectList, opts ...kclient.ListOption) error {
			if _, ok := list.(*metav1.PartialObjectMetadataList); ok {
				// The session manager's own startup, not a stop.
				return c.List(ctx, list, opts...)
			}
			idleDuringStop = append(idleDuringStop, stored().Status.Idle)
			if failStop {
				return errors.New("cluster unavailable")
			}
			return c.List(ctx, list, opts...)
		},
	}).Build()
	manager, err := mcp.NewSessionManager(t.Context(), false, false, mcp.NewGlobalTokenStore(gateway), nil, "https://obot.example", 8080,
		mcp.Options{MCPRuntimeBackend: mcp.RuntimeBackendKubernetes, MCPNamespace: "mcp"}, nil,
		&rest.Config{Host: "http://kubernetes.invalid"}, cluster, cluster, client, gateway, system.DefaultNamespace, nil, nil, nil)
	require.NoError(t, err)

	h := &Handler{mcpSessionManager: manager, singleUserIdleShutdownDelay: time.Hour, multiUserIdleShutdownDelay: time.Hour}
	reconcile := func() error {
		current := stored()
		return h.ShutdownIdleServers(router.Request{Client: client, Ctx: t.Context(), Object: current, Namespace: current.Namespace, Name: current.Name}, &router.ResponseWrapper{})
	}

	failStop = true
	require.Error(t, reconcile())
	require.Equal(t, new(false), stored().Status.Idle, "a failed stop must leave the shutdown begun")

	failStop = false
	require.NoError(t, reconcile())
	require.Equal(t, new(true), stored().Status.Idle)
	require.NotEmpty(t, idleDuringStop)
	for _, idle := range idleDuringStop {
		require.Equal(t, new(false), idle, "the server was stopped before it was marked")
	}

	// A stopped server isn't stopped again.
	stops := len(idleDuringStop)
	require.NoError(t, reconcile())
	require.Len(t, idleDuringStop, stops)

	// A request makes it active again.
	current := stored()
	current.Status.LastRequestTime = metav1.Now()
	require.NoError(t, client.Status().Update(t.Context(), current))
	require.NoError(t, reconcile())
	require.Nil(t, stored().Status.Idle)
}

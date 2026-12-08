package mcp

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/obot-platform/nah/pkg/apply"
	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/utils"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

const (
	// listsPerPrune is the number of LISTs one prune of a remote server issues: two apply passes, each listing
	// Secrets, Deployments, Services and PersistentVolumeClaims.
	listsPerPrune = 8
)

// pruneTestBackend returns a Kubernetes backend whose client counts LISTs and fails them while failLists is set.
func pruneTestBackend(t *testing.T, objs ...kclient.Object) (k *kubernetesBackend, lists *atomic.Int64, failLists *atomic.Bool) {
	t.Helper()

	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme() error = %v", err)
	}
	if err := appsv1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme() error = %v", err)
	}

	// nah resolves each prune type through the REST mapper, which the fake client leaves empty.
	mapper := meta.NewDefaultRESTMapper(nil)
	for _, gvk := range []schema.GroupVersionKind{
		corev1.SchemeGroupVersion.WithKind("Secret"),
		corev1.SchemeGroupVersion.WithKind("Service"),
		corev1.SchemeGroupVersion.WithKind("PersistentVolumeClaim"),
		appsv1.SchemeGroupVersion.WithKind("Deployment"),
	} {
		mapper.Add(gvk, meta.RESTScopeNamespace)
	}

	lists, failLists = new(atomic.Int64), new(atomic.Bool)
	client := fake.NewClientBuilder().WithScheme(scheme).WithRESTMapper(mapper).WithObjects(objs...).WithInterceptorFuncs(interceptor.Funcs{
		List: func(ctx context.Context, c kclient.WithWatch, list kclient.ObjectList, opts ...kclient.ListOption) error {
			lists.Add(1)
			if failLists.Load() {
				return errors.New("list failed")
			}
			return c.List(ctx, list, opts...)
		},
	}).Build()

	return &kubernetesBackend{
		client:          client,
		cachedClient:    client,
		mcpNamespace:    "obot-mcp",
		deploymentCache: map[string]*kubernetesDeploymentCacheEntry{},
	}, lists, failLists
}

func remoteServerConfig(runtime types.Runtime, scope string) ServerConfig {
	return ServerConfig{
		Runtime:       runtime,
		MCPServerName: "remote-server",
		Scope:         scope,
		URL:           "https://example.com/mcp",
	}
}

// ensureListsDelta runs ensureServerDeployment and returns how many LISTs it issued.
func ensureListsDelta(t *testing.T, k *kubernetesBackend, lists *atomic.Int64, server ServerConfig) int64 {
	t.Helper()

	before := lists.Load()
	got, err := k.ensureServerDeployment(t.Context(), server)
	if err != nil {
		t.Fatalf("ensureServerDeployment() error = %v", err)
	}
	if got.URL != server.URL || got.Runtime != server.Runtime {
		t.Fatalf("ensureServerDeployment() returned %+v, want the input config", got)
	}
	return lists.Load() - before
}

func TestEnsureServerDeploymentPrunesRemoteServersOncePerScope(t *testing.T) {
	tests := []struct {
		name      string
		runtime   types.Runtime
		scopes    []string
		wantLists []int64
	}{
		{
			name:      "remote, same scope twice",
			runtime:   types.RuntimeRemote,
			scopes:    []string{"scope-a", "scope-a"},
			wantLists: []int64{listsPerPrune, 0},
		},
		{
			name:      "remote, two scopes",
			runtime:   types.RuntimeRemote,
			scopes:    []string{"scope-a", "scope-b", "scope-a", "scope-b"},
			wantLists: []int64{listsPerPrune, listsPerPrune, 0, 0},
		},
		{
			name:      "vMCP, same scope twice",
			runtime:   types.RuntimeVMCP,
			scopes:    []string{"scope-a", "scope-a"},
			wantLists: []int64{listsPerPrune, 0},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			k, lists, _ := pruneTestBackend(t)
			for i, scope := range tt.scopes {
				if got := ensureListsDelta(t, k, lists, remoteServerConfig(tt.runtime, scope)); got != tt.wantLists[i] {
					t.Errorf("request %d (scope %q): LISTs = %d, want %d", i, scope, got, tt.wantLists[i])
				}
			}
		})
	}
}

func TestEnsureServerDeploymentPrunesLeftoverObjectsForRemoteServers(t *testing.T) {
	k, lists, _ := pruneTestBackend(t)
	server := remoteServerConfig(types.RuntimeRemote, "scope-a")

	// Create objects the way a hosted deployment of this server would have, so they carry its prune labels.
	meta := func(name string) metav1.ObjectMeta { return metav1.ObjectMeta{Name: name, Namespace: k.mcpNamespace} }
	leftovers := []kclient.Object{
		&appsv1.Deployment{ObjectMeta: meta(server.MCPServerName)},
		&corev1.Service{ObjectMeta: meta(server.MCPServerName)},
		&corev1.Secret{ObjectMeta: meta(server.MCPServerName + "-config")},
		&corev1.PersistentVolumeClaim{ObjectMeta: meta(server.MCPServerName + "-data")},
	}
	if err := apply.New(k.client).WithNamespace(k.mcpNamespace).WithOwnerSubContext(server.MCPServerName).WithPruneTypes(
		new(corev1.Secret), new(appsv1.Deployment), new(corev1.Service), new(corev1.PersistentVolumeClaim),
	).Apply(t.Context(), nil, leftovers...); err != nil {
		t.Fatalf("creating leftover objects: %v", err)
	}

	ensureListsDelta(t, k, lists, server)

	for _, obj := range leftovers {
		err := k.client.Get(t.Context(), kclient.ObjectKeyFromObject(obj), obj.DeepCopyObject().(kclient.Object))
		if err == nil {
			t.Errorf("%T %s still exists after the remote prune", obj, obj.GetName())
		}
	}
}

func TestEnsureServerDeploymentRetriesFailedRemotePrune(t *testing.T) {
	k, lists, failLists := pruneTestBackend(t)
	server := remoteServerConfig(types.RuntimeRemote, "scope-a")

	failLists.Store(true)
	if _, err := k.ensureServerDeployment(t.Context(), server); err == nil {
		t.Fatal("ensureServerDeployment() error = nil, want the prune error")
	}
	if cached := k.getDeploymentCache(server.MCPServerName); cached != nil {
		t.Fatalf("deployment cache = %+v after a failed prune, want no entry", cached)
	}

	failLists.Store(false)
	if got := ensureListsDelta(t, k, lists, server); got != listsPerPrune {
		t.Errorf("LISTs after a failed prune = %d, want %d", got, listsPerPrune)
	}
	if got := ensureListsDelta(t, k, lists, server); got != 0 {
		t.Errorf("LISTs after a successful prune = %d, want 0", got)
	}
}

func TestEnsureServerDeploymentPrunesRemoteServerAgainAfterInvalidation(t *testing.T) {
	tests := []struct {
		name       string
		invalidate func(t *testing.T, k *kubernetesBackend, name string)
	}{
		{
			name: "deployed as hosted",
			invalidate: func(_ *testing.T, k *kubernetesBackend, name string) {
				// Exactly what the hosted branch of ensureServerDeployment stores after a rollout.
				k.setDeploymentCache(name, kubernetesDeploymentCacheEntry{hash: "server-id-and-digest", podName: "p"})
			},
		},
		{
			name: "shut down",
			invalidate: func(t *testing.T, k *kubernetesBackend, name string) {
				t.Helper()
				if err := k.shutdownServer(t.Context(), name, false); err != nil {
					t.Fatalf("shutdownServer() error = %v", err)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			k, lists, _ := pruneTestBackend(t)
			server := remoteServerConfig(types.RuntimeRemote, "scope-a")

			ensureListsDelta(t, k, lists, server)
			tt.invalidate(t, k, server.MCPServerName)
			if got := ensureListsDelta(t, k, lists, server); got != listsPerPrune {
				t.Errorf("LISTs after invalidation = %d, want %d", got, listsPerPrune)
			}
		})
	}
}

func TestRemoteDeploymentCacheEntryIsMissForHostedServers(t *testing.T) {
	k, lists, _ := pruneTestBackend(t)
	server := remoteServerConfig(types.RuntimeRemote, "scope-a")
	ensureListsDelta(t, k, lists, server)

	cached := k.getDeploymentCache(server.MCPServerName)
	if cached == nil {
		t.Fatal("no deployment cache entry after a remote prune")
	}

	hosted := server
	hosted.Runtime = types.RuntimeContainerized
	hosted.ContainerImage = "example/image:latest"
	// The same comparison the hosted branch of ensureServerDeployment makes.
	if hash := serverID(hosted) + utils.Digest(hosted.Files); cached.hash == hash || cached.podName != "" {
		t.Errorf("remote entry %+v would be a hit for hosted hash %q", cached, hash)
	}
}

func TestEnsureServerDeploymentConcurrentRemotePrunes(t *testing.T) {
	k, lists, _ := pruneTestBackend(t)
	server := remoteServerConfig(types.RuntimeRemote, "scope-a")

	const workers = 16
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			if _, err := k.ensureServerDeployment(t.Context(), server); err != nil {
				t.Errorf("ensureServerDeployment() error = %v", err)
			}
		})
	}
	wg.Wait()

	// Concurrent first requests may each prune, but never more than once each.
	if got := lists.Load(); got < listsPerPrune || got > workers*listsPerPrune {
		t.Errorf("LISTs for concurrent first requests = %d, want between %d and %d", got, listsPerPrune, workers*listsPerPrune)
	}
	if got := ensureListsDelta(t, k, lists, server); got != 0 {
		t.Errorf("LISTs after concurrent first requests = %d, want 0", got)
	}
}

// The prune record is per replica. Another replica can deploy the server as hosted after this one pruned it while it
// was remote; when the server is remote again, this replica must prune that Deployment rather than trust its record.
func TestEnsureServerDeploymentPrunesDeploymentAnotherReplicaCreated(t *testing.T) {
	k, lists, _ := pruneTestBackend(t)
	server := remoteServerConfig(types.RuntimeRemote, "scope-a")
	ensureListsDelta(t, k, lists, server)

	// What another replica's hosted deploy leaves, with the prune labels of this server's scope.
	deployment := &appsv1.Deployment{Name: server.MCPServerName, Namespace: k.mcpNamespace}
	if err := apply.New(k.client).WithNamespace(k.mcpNamespace).WithOwnerSubContext(server.MCPServerName).WithPruneTypes(
		new(corev1.Secret), new(appsv1.Deployment), new(corev1.Service), new(corev1.PersistentVolumeClaim),
	).Apply(t.Context(), nil, deployment); err != nil {
		t.Fatalf("creating the other replica's Deployment: %v", err)
	}

	if got := ensureListsDelta(t, k, lists, server); got != listsPerPrune {
		t.Errorf("LISTs with a Deployment present = %d, want %d", got, listsPerPrune)
	}
	if err := k.client.Get(t.Context(), kclient.ObjectKeyFromObject(deployment), &appsv1.Deployment{}); err == nil {
		t.Error("the other replica's Deployment still exists after the request")
	}
	if got := ensureListsDelta(t, k, lists, server); got != 0 {
		t.Errorf("LISTs once the Deployment is gone = %d, want 0", got)
	}
}

package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/obot-platform/nah/pkg/name"
	clienttypes "github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	"github.com/obot-platform/obot/pkg/gateway/server/dispatcher"
	gatewaytypes "github.com/obot-platform/obot/pkg/gateway/types"
	"github.com/obot-platform/obot/pkg/license"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	storagescheme "github.com/obot-platform/obot/pkg/storage/scheme"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/watch"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

type failProviderChangeCreateStorage struct {
	kclient.WithWatch
}

func TestAuthProviderConfigurationReturnsOnlyVisibleNonSensitiveValues(t *testing.T) {
	provider := &v1.AuthProvider{
		Name:      "test-auth-provider",
		Namespace: system.DefaultNamespace,
	}
	provider.Spec.RequiredConfigurationParameters = []clienttypes.ProviderConfigurationParameter{
		{Name: "ISSUER"},
		{Name: "CLIENT_ID"},
		{
			Name:      "CLIENT_SECRET",
			Sensitive: true,
		},
	}
	provider.Spec.OptionalConfigurationParameters = []clienttypes.ProviderConfigurationParameter{
		{Name: "ALLOWED_DOMAINS"},
		{
			Name:   "INTERNAL_SETTING",
			Hidden: true,
		},
		{Name: "CLIENT_SECRET"},
		{Name: CookieSecretEnvVar},
	}
	gateway, _ := newHandlerTestGatewayWithDB(t)
	storage := newAuthProviderTestStorage(provider)
	handler := new(AuthProviderHandler)

	request := httptest.NewRequest(http.MethodGet, "/api/auth-providers/"+provider.Name+"/configuration", nil)
	request.SetPathValue("id", provider.Name)
	recorder := httptest.NewRecorder()
	req := api.Context{
		Request:        request,
		ResponseWriter: recorder,
		Storage:        storage,
		GatewayClient:  gateway,
	}
	var httpErr *clienttypes.ErrHTTP
	require.ErrorAs(t, handler.Configuration(req), &httpErr)
	require.Equal(t, http.StatusNotFound, httpErr.Code)

	require.NoError(t, gateway.UpsertCredential(t.Context(), gatewaytypes.Credential{
		Context: provider.Name,
		Name:    provider.Name,
		Secrets: map[string]string{
			"ISSUER":           "https://login.example.test",
			"CLIENT_ID":        "client-id",
			"ALLOWED_DOMAINS":  "example.test",
			"CLIENT_SECRET":    "client-secret",
			"INTERNAL_SETTING": "hidden-value",
			"UNDECLARED_KEY":   "unknown-value",
			CookieSecretEnvVar: "cookie-secret",
		},
	}))

	recorder = httptest.NewRecorder()
	req.ResponseWriter = recorder
	require.NoError(t, handler.Configuration(req))
	require.Equal(t, "no-store", recorder.Header().Get("Cache-Control"))
	var values map[string]string
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &values))
	require.Equal(t, map[string]string{
		"ISSUER":          "https://login.example.test",
		"CLIENT_ID":       "client-id",
		"ALLOWED_DOMAINS": "example.test",
	}, values)
}

func (f *failProviderChangeCreateStorage) Create(ctx context.Context, obj kclient.Object, opts ...kclient.CreateOption) error {
	if _, ok := obj.(*v1.ProviderConfigurationChange); ok {
		return errors.New("injected provider change create failure")
	}
	return f.WithWatch.Create(ctx, obj, opts...)
}

func TestEnsureNoPendingAuthProviderCleanup(t *testing.T) {
	authProvider := v1.AuthProvider{
		Name: "google-auth-provider",
		Spec: v1.AuthProviderSpec{
			AuthProviderManifest: clienttypes.AuthProviderManifest{
				GroupIDPrefix: "google/",
			},
		},
	}
	req := api.Context{
		Request: httptest.NewRequest(http.MethodPost, "/api/auth-providers/google-auth-provider/configure", nil),
		Storage: newFakeStorage(t,
			&v1.AuthProviderCleanup{
				Name:      name.SafeConcatName(system.AuthProviderCleanupPrefix, "google-auth-provider"),
				Namespace: system.DefaultNamespace,
				Spec: v1.AuthProviderCleanupSpec{
					AuthProviderName: "google-auth-provider",
				},
			},
		),
	}

	err := ensureNoPendingAuthProviderCleanup(req, authProvider)
	require.ErrorContains(t, err, "still being deconfigured")
	require.NoError(t, ensureNoPendingAuthProviderCleanup(req, v1.AuthProvider{Name: "github-auth-provider"}))
}

func TestEnsureNoPendingAuthProviderCleanupBlocksPrefixReuse(t *testing.T) {
	req := api.Context{
		Request: httptest.NewRequest(http.MethodPost, "/api/auth-providers/new-entra/configure", nil),
		Storage: newFakeStorage(t,
			&v1.AuthProviderCleanup{
				Name:      name.SafeConcatName(system.AuthProviderCleanupPrefix, "old-entra"),
				Namespace: system.DefaultNamespace,
				Spec: v1.AuthProviderCleanupSpec{
					AuthProviderName: "old-entra",
					GroupIDPrefix:    "entra/",
				},
			},
		),
	}
	authProvider := v1.AuthProvider{
		Name: "new-entra",
		Spec: v1.AuthProviderSpec{
			AuthProviderManifest: clienttypes.AuthProviderManifest{
				GroupIDPrefix: "entra/",
			},
		},
	}

	err := ensureNoPendingAuthProviderCleanup(req, authProvider)
	require.ErrorContains(t, err, "still being deconfigured")
}

func TestConfigureAuthProviderStagesCredentialAndWaitsForChangeDeletion(t *testing.T) {
	authProvider := &v1.AuthProvider{
		Name:      "google-auth-provider",
		Namespace: system.DefaultNamespace,
		Spec: v1.AuthProviderSpec{
			AuthProviderManifest: clienttypes.AuthProviderManifest{
				RequiredConfigurationParameters: []clienttypes.ProviderConfigurationParameter{
					{
						Name: "CLIENT_SECRET",
					},
				},
			},
		},
	}
	storage, watching := providerChangeWatchTestStorage(newAuthProviderTestStorage(authProvider))
	gatewayClient := newHandlerTestGateway(t)
	licenseProvider, err := license.NewProvider(t.Context(), nil, license.Config{})
	require.NoError(t, err)
	providerDispatcher := dispatcher.New(nil, storage, gatewayClient, licenseProvider, "", "", "")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	request := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/auth-providers/google-auth-provider/configure", bytes.NewBufferString(`{"CLIENT_SECRET":"secret","EMPTY":""}`))
	request.SetPathValue("id", authProvider.Name)
	req := api.Context{
		ResponseWriter: httptest.NewRecorder(),
		Request:        request,
		Storage:        storage,
		GatewayClient:  gatewayClient,
	}

	errC := make(chan error, 1)
	go func() {
		errC <- NewAuthProviderHandler(providerDispatcher, "", licenseProvider).Configure(req)
	}()

	var change v1.ProviderConfigurationChange
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		err := storage.Get(t.Context(), kclient.ObjectKey{
			Namespace: system.DefaultNamespace,
			Name:      system.ProviderChangeAuthName,
		}, &change)
		assert.NoError(collect, err)
	}, time.Second, 10*time.Millisecond)
	assert.Equal(t, v1.ProviderTypeAuth, change.Spec.ProviderType)
	assert.Equal(t, v1.ProviderDesiredStateConfigured, change.Spec.DesiredState)
	assert.NotEmpty(t, change.Spec.StagedCredentialName)

	staged, err := gatewayClient.RevealCredential(t.Context(), []string{system.StagedProviderCredentialContext}, change.Spec.StagedCredentialName)
	require.NoError(t, err)
	assert.Equal(t, "secret", staged.Secrets["CLIENT_SECRET"])
	assert.NotEmpty(t, staged.Secrets[CookieSecretEnvVar])
	assert.NotContains(t, staged.Secrets, "EMPTY")
	_, err = gatewayClient.RevealCredential(t.Context(), []string{authProvider.Name}, authProvider.Name)
	require.Error(t, err)

	select {
	case <-watching:
	case err := <-errC:
		t.Fatalf("configure returned before watching the staged change: %v", err)
	case <-ctx.Done():
		t.Fatal("configure did not start watching the staged change: ", ctx.Err())
	}
	require.NoError(t, storage.Delete(ctx, &change))
	select {
	case err := <-errC:
		require.NoError(t, err)
	case <-ctx.Done():
		t.Fatal("configure did not observe deletion of the staged change: ", ctx.Err())
	}
}

func newAuthProviderTestStorage(objects ...kclient.Object) kclient.WithWatch {
	return fake.NewClientBuilder().
		WithScheme(storagescheme.Scheme).
		WithObjects(objects...).
		WithIndex(&v1.AuthProvider{}, "status.configured", func(object kclient.Object) []string {
			return []string{strconv.FormatBool(object.(*v1.AuthProvider).Status.Configured)}
		}).
		// The provider configuration change controller, which some tests run, writes the status of auth providers.
		WithStatusSubresource(&v1.AuthProvider{}).
		Build()
}

// providerChangeWatchTestStorage lets tests wait for watch registration before
// simulating controller cleanup of a provider configuration change.
func providerChangeWatchTestStorage(storage kclient.WithWatch) (kclient.WithWatch, <-chan struct{}) {
	watching := make(chan struct{})
	return interceptor.NewClient(storage, interceptor.Funcs{
		Watch: func(ctx context.Context, c kclient.WithWatch, list kclient.ObjectList, opts ...kclient.ListOption) (watch.Interface, error) {
			w, err := c.Watch(ctx, list, opts...)
			if err == nil {
				// Fake watches neither replay resource versions nor honor context cancellation.
				// Register before deleting the change, and stop the watch if the test times out.
				context.AfterFunc(ctx, w.Stop)
				close(watching)
			}
			return w, err
		},
	}), watching
}

func TestSubmitProviderConfigurationChangeReturnsConflict(t *testing.T) {
	existing := &v1.ProviderConfigurationChange{
		Name:      system.ProviderChangeAuthName,
		Namespace: system.DefaultNamespace,
		Spec: v1.ProviderConfigurationChangeSpec{
			ProviderType: v1.ProviderTypeAuth,
			ProviderName: "existing",
			DesiredState: v1.ProviderDesiredStateDeconfigured,
		},
	}
	req := api.Context{
		Request:       httptest.NewRequest(http.MethodPost, "/", nil),
		Storage:       newFakeStorage(t, existing),
		GatewayClient: newHandlerTestGateway(t),
	}
	err := submitProviderConfigurationChange(req, &v1.ProviderConfigurationChange{
		Name:      existing.Name,
		Namespace: existing.Namespace,
		Spec:      existing.Spec,
	})
	var httpErr *clienttypes.ErrHTTP
	require.ErrorAs(t, err, &httpErr)
	assert.Equal(t, http.StatusConflict, httpErr.Code)
}

func TestFailedProviderChangeCreationRemovesOnlyItsStage(t *testing.T) {
	gatewayClient := newHandlerTestGateway(t)
	require.NoError(t, gatewayClient.UpsertCredential(t.Context(), gatewaytypes.Credential{
		Context: system.StagedProviderCredentialContext,
		Name:    "other-stage",
		Secrets: map[string]string{"key": "other"},
	}))
	require.NoError(t, gatewayClient.UpsertCredential(t.Context(), gatewaytypes.Credential{
		Context: system.StagedProviderCredentialContext,
		Name:    "request-stage",
		Secrets: map[string]string{"key": "request"},
	}))
	req := api.Context{
		Request: httptest.NewRequest(http.MethodPost, "/", nil),
		Storage: &failProviderChangeCreateStorage{
			WithWatch: newFakeStorage(t),
		},
		GatewayClient: gatewayClient,
	}
	err := submitProviderConfigurationChange(req, &v1.ProviderConfigurationChange{
		Name:      system.ProviderChangeAuthName,
		Namespace: system.DefaultNamespace,
		Spec: v1.ProviderConfigurationChangeSpec{
			ProviderType:         v1.ProviderTypeAuth,
			ProviderName:         "provider",
			DesiredState:         v1.ProviderDesiredStateConfigured,
			StagedCredentialName: "request-stage",
		},
	})
	require.ErrorContains(t, err, "injected provider change create failure")
	_, err = gatewayClient.RevealCredential(t.Context(), []string{system.StagedProviderCredentialContext}, "request-stage")
	require.Error(t, err)
	other, err := gatewayClient.RevealCredential(t.Context(), []string{system.StagedProviderCredentialContext}, "other-stage")
	require.NoError(t, err)
	assert.Equal(t, "other", other.Secrets["key"])
}

func TestSubmitProviderConfigurationChangeReturnsTerminalError(t *testing.T) {
	const terminalError = "only one authentication provider can be configured at a time"

	storage := newFakeStorage(t)
	req := api.Context{
		Request:       httptest.NewRequest(http.MethodPost, "/", nil),
		Storage:       storage,
		GatewayClient: newHandlerTestGateway(t),
	}

	errC := make(chan error, 1)
	go func() {
		errC <- submitProviderConfigurationChange(req, &v1.ProviderConfigurationChange{
			Name:      system.ProviderChangeAuthName,
			Namespace: system.DefaultNamespace,
			Spec: v1.ProviderConfigurationChangeSpec{
				ProviderType: v1.ProviderTypeAuth,
				ProviderName: "provider",
				DesiredState: v1.ProviderDesiredStateDeconfigured,
			},
		})
	}()

	// The wait only starts watching once the change exists, so keep writing the
	// terminal status until the watch picks it up.
	var err error
	require.Eventually(t, func() bool {
		var persisted v1.ProviderConfigurationChange
		if getErr := storage.Get(t.Context(), kclient.ObjectKey{
			Namespace: system.DefaultNamespace,
			Name:      system.ProviderChangeAuthName,
		}, &persisted); getErr == nil {
			persisted.Status.Error = terminalError
			// The fake client has no status subresource for this type, so the
			// status has to be written with a regular update.
			_ = storage.Update(t.Context(), &persisted)
		}
		select {
		case err = <-errC:
			return true
		case <-time.After(10 * time.Millisecond):
			return false
		}
	}, 10*time.Second, time.Millisecond)

	var httpErr *clienttypes.ErrHTTP
	require.ErrorAs(t, err, &httpErr)
	assert.Equal(t, http.StatusBadRequest, httpErr.Code)
	assert.Contains(t, httpErr.Error(), terminalError)
}

func TestActivateAuthProviderRequiresAVerificationForThatProvider(t *testing.T) {
	activeProvider := &v1.AuthProvider{
		Name:      "active-auth-provider",
		Namespace: system.DefaultNamespace,
		Status:    v1.AuthProviderStatus{Configured: true},
	}
	stagedProvider := &v1.AuthProvider{
		Name:      "incoming-auth-provider",
		Namespace: system.DefaultNamespace,
	}
	storage := newAuthProviderTestStorage(activeProvider, stagedProvider)
	gatewayClient := newHandlerTestGateway(t)
	require.NoError(t, gatewayClient.UpsertCredential(t.Context(), gatewaytypes.Credential{
		Context: activeProvider.Name,
		Name:    activeProvider.Name,
		Secrets: map[string]string{"CLIENT_SECRET": "active-secret"},
	}))
	require.NoError(t, gatewayClient.UpsertCredential(t.Context(), gatewaytypes.Credential{
		Context: system.ReplacementAuthProviderCredentialContext,
		Name:    stagedProvider.Name,
		Secrets: map[string]string{"CLIENT_SECRET": "incoming-secret"},
	}))

	licenseProvider, err := license.NewProvider(t.Context(), nil, license.Config{})
	require.NoError(t, err)
	providerDispatcher := dispatcher.New(nil, storage, gatewayClient, licenseProvider, "", "", "")
	handler := NewAuthProviderHandler(providerDispatcher, "", licenseProvider)

	activate := func() error {
		request := httptest.NewRequest(http.MethodPost, "/api/auth-providers/incoming-auth-provider/activate", nil)
		request.SetPathValue("id", stagedProvider.Name)
		return handler.Activate(api.Context{
			ResponseWriter: httptest.NewRecorder(),
			Request:        request,
			Storage:        storage,
			GatewayClient:  gatewayClient,
		})
	}

	// Nothing has signed in through the replacement yet.
	require.ErrorContains(t, activate(), "verify it before completing the switch")

	// A verification against some other provider proves nothing about this one, so it must not
	// stand in for one. Otherwise an unrelated bootstrap sign-in would open the switch.
	require.NoError(t, gatewayClient.SetTempUserCache(t.Context(),
		&gatewaytypes.User{ID: 1, Email: "owner@example.com"},
		"some-other-auth-provider", system.DefaultNamespace))
	require.ErrorContains(t, activate(), "verify it before completing the switch")

	// The outgoing provider is still the one serving logins throughout.
	configured, err := providerDispatcher.GetConfiguredAuthProvider(t.Context())
	require.NoError(t, err)
	assert.Equal(t, activeProvider.Name, configured)
}

// Turning off the only provider serving logins leaves nobody able to sign in and no session left
// to undo it with, which is the state an administrator cannot recover from on their own.
func TestDeconfigureAuthProviderRefusesToRemoveTheLastWayIn(t *testing.T) {
	activeProvider := &v1.AuthProvider{
		Name:      "active-auth-provider",
		Namespace: system.DefaultNamespace,
		Status:    v1.AuthProviderStatus{Configured: true},
	}
	otherProvider := &v1.AuthProvider{
		Name:      "other-auth-provider",
		Namespace: system.DefaultNamespace,
	}
	stagedProvider := &v1.AuthProvider{
		Name:      "staged-auth-provider",
		Namespace: system.DefaultNamespace,
	}
	storage, watching := providerChangeWatchTestStorage(newAuthProviderTestStorage(activeProvider, otherProvider, stagedProvider))
	gatewayClient := newHandlerTestGateway(t)
	require.NoError(t, gatewayClient.UpsertCredential(t.Context(), gatewaytypes.Credential{
		Context: activeProvider.Name,
		Name:    activeProvider.Name,
		Secrets: map[string]string{"CLIENT_SECRET": "active-secret"},
	}))
	require.NoError(t, gatewayClient.UpsertCredential(t.Context(), gatewaytypes.Credential{
		Context: system.ReplacementAuthProviderCredentialContext,
		Name:    stagedProvider.Name,
		Secrets: map[string]string{"CLIENT_SECRET": "staged-secret"},
	}))

	licenseProvider, err := license.NewProvider(t.Context(), nil, license.Config{})
	require.NoError(t, err)
	providerDispatcher := dispatcher.New(nil, storage, gatewayClient, licenseProvider, "", "", "")
	handler := NewAuthProviderHandler(providerDispatcher, "", licenseProvider)

	deconfigure := func(name string) error {
		request := httptest.NewRequest(http.MethodPost, "/api/auth-providers/"+name+"/deconfigure", nil)
		request.SetPathValue("id", name)
		return handler.Deconfigure(api.Context{
			ResponseWriter: httptest.NewRecorder(),
			Request:        request,
			Storage:        storage,
			GatewayClient:  gatewayClient,
		})
	}

	require.ErrorContains(t, deconfigure(activeProvider.Name), "would leave no way to sign in")
	// A staged replacement is discarded instead, which undoes what staging it set up.
	require.ErrorContains(t, deconfigure(stagedProvider.Name), "is staged as a replacement")

	// A provider that is not the one serving logins has nothing to do with this, and is still
	// deconfigured normally.
	errC := make(chan error, 1)
	go func() { errC <- deconfigure(otherProvider.Name) }()

	var change v1.ProviderConfigurationChange
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		assert.NoError(collect, storage.Get(t.Context(), kclient.ObjectKey{
			Namespace: system.DefaultNamespace,
			Name:      system.ProviderChangeAuthName,
		}, &change))
	}, time.Second, 10*time.Millisecond)
	assert.Equal(t, v1.ProviderDesiredStateDeconfigured, change.Spec.DesiredState)
	assert.Equal(t, otherProvider.Name, change.Spec.ProviderName)

	// Deconfigure only sees the deletion if it is already watching, so wait for that before deleting, as the
	// controller would; and bound the wait for it to return, so that a regression fails rather than hangs.
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	select {
	case <-watching:
	case err := <-errC:
		t.Fatalf("deconfigure returned before watching the change: %v", err)
	case <-ctx.Done():
		t.Fatal("deconfigure did not start watching the change: ", ctx.Err())
	}
	require.NoError(t, storage.Delete(ctx, &change))
	select {
	case err := <-errC:
		require.NoError(t, err)
	case <-ctx.Done():
		t.Fatal("deconfigure did not observe the deletion of the change: ", ctx.Err())
	}
}

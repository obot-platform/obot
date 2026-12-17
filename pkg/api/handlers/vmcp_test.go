package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/obot-platform/nah/pkg/router"
	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/accesscontrolrule"
	"github.com/obot-platform/obot/pkg/api"
	"github.com/obot-platform/obot/pkg/controller/handlers/vmcpdrift"
	gateway "github.com/obot-platform/obot/pkg/gateway/client"
	gatewaytypes "github.com/obot-platform/obot/pkg/gateway/types"
	"github.com/obot-platform/obot/pkg/principal/principaltest"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	storagescheme "github.com/obot-platform/obot/pkg/storage/scheme"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/obot-platform/obot/pkg/utils"
	vmcpconfig "github.com/obot-platform/obot/pkg/vmcp"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apiserver/pkg/authentication/user"
	gocache "k8s.io/client-go/tools/cache"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
	clientfake "sigs.k8s.io/controller-runtime/pkg/client/fake"
)

const (
	tunnelTestSource = "https://example.com/catalog"
)

type vmcpTestStorage struct {
	kclient.WithWatch
	next      int
	onCreate  func(kclient.Object)
	onUpdate  func(kclient.Object)
	updateErr error
}

// tunnelReadFailureStorage fails reads of tunnels, as storage does when it is unavailable.
type tunnelReadFailureStorage struct {
	*vmcpTestStorage
	fail bool
}

func TestVMCPHandlerRejectsProhibitedRequiredConfiguration(t *testing.T) {
	for _, operation := range []string{"create", "update", "trigger update"} {
		t.Run(operation, func(t *testing.T) {
			entry := vmcpCatalogEntryForTest("entry")
			entry.Spec.Manifest.Config = []types.MCPConfig{{
				Key:      "TOKEN",
				Required: true,
			}}
			manifest := testVMCPManifest()
			manifest.Components[0].Configuration = []types.VMCPConfigurationPolicy{{
				Key:    "TOKEN",
				Policy: types.VMCPConfigurationPolicyProhibited,
			}}
			storage := newVMCPTestStorage(entry)
			if operation != "create" {
				manifest.Components[0].ID = "component-id"
				manifest.Components[0].CatalogEntry.Manifest = entry.Spec.Manifest
				if err := storage.Create(t.Context(), &v1.VMCP{
					Name:      "vmcp1test",
					Namespace: system.DefaultNamespace,
					Spec:      v1.VMCPSpec{Manifest: manifest},
				}); err != nil {
					t.Fatal(err)
				}
			}
			storage.onCreate = func(kclient.Object) { t.Fatal("rejected request created a resource") }
			storage.onUpdate = func(kclient.Object) { t.Fatal("rejected request updated a resource") }
			body, err := json.Marshal(manifest)
			if err != nil {
				t.Fatal(err)
			}
			request := httptest.NewRequest(http.MethodPost, "/api/vmcps", bytes.NewReader(body))
			request.SetPathValue("vmcp_id", "vmcp1test")
			ctx := api.Context{
				Request:       request,
				Storage:       storage,
				GatewayClient: newHandlerTestGateway(t),
				User:          principaltest.AsUser(&user.DefaultInfo{UID: "admin", Groups: []string{types.GroupAdmin}}),
			}
			handler := NewVMCPHandler(nil, "", "")
			switch operation {
			case "create":
				err = handler.Create(ctx)
			case "update":
				err = handler.Update(ctx)
			case "trigger update":
				err = handler.TriggerUpdate(ctx)
			}
			var httpErr *types.ErrHTTP
			if !errors.As(err, &httpErr) || httpErr.Code != http.StatusBadRequest || !strings.Contains(httpErr.Message, `requires configuration "TOKEN": set its policy to fixed (with a value) or userAllowed`) {
				t.Fatalf("expected 400 for prohibited required configuration, got %v", err)
			}
		})
	}
}

func (s *vmcpTestStorage) Create(ctx context.Context, obj kclient.Object, opts ...kclient.CreateOption) error {
	if obj.GetName() == "" {
		s.next++
		obj.SetName(fmt.Sprintf("%stest-%d", obj.GetGenerateName(), s.next))
	}
	if s.onCreate != nil {
		s.onCreate(obj)
	}
	return s.WithWatch.Create(ctx, obj, opts...)
}

func (s *vmcpTestStorage) Update(ctx context.Context, obj kclient.Object, opts ...kclient.UpdateOption) error {
	if s.onUpdate != nil {
		s.onUpdate(obj)
	}
	if s.updateErr != nil {
		return s.updateErr
	}
	return s.WithWatch.Update(ctx, obj, opts...)
}

func TestVMCPOwnerCanChangeComponentForceSingleUser(t *testing.T) {
	storage := newVMCPTestStorage(vmcpCatalogEntryForTest("entry"))
	gatewayClient := newHandlerTestGateway(t)
	handler := vmcpHandlerForTest(t, storage)
	owner := principaltest.AsUser(&user.DefaultInfo{Name: "user-1", UID: "user-1", Groups: []string{types.GroupAPI}})
	manifest := testVMCPManifest()
	manifest.Components[0].ForceSingleUser = true
	created := callVMCPCreate(t, storage, gatewayClient, handler, manifest, owner)
	if !created.Components[0].ForceSingleUser {
		t.Fatal("owner could not create a single-user component")
	}
	key := kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: created.ID}
	for _, forceSingleUser := range []bool{false, true} {
		var current v1.VMCP
		if err := storage.Get(t.Context(), key, &current); err != nil {
			t.Fatal(err)
		}
		current.Spec.Manifest.Components[0].ForceSingleUser = forceSingleUser
		body, err := json.Marshal(current.Spec.Manifest)
		if err != nil {
			t.Fatal(err)
		}
		request := httptest.NewRequest(http.MethodPut, "/api/vmcps/"+created.ID, bytes.NewReader(body))
		request.SetPathValue("vmcp_id", created.ID)
		if err := handler.Update(api.Context{
			Request:        request,
			ResponseWriter: httptest.NewRecorder(),
			Storage:        storage,
			GatewayClient:  gatewayClient,
			User:           owner,
		}); err != nil {
			t.Fatal(err)
		}
		if err := storage.Get(t.Context(), key, &current); err != nil {
			t.Fatal(err)
		}
		if current.Spec.Manifest.Components[0].ForceSingleUser != forceSingleUser {
			t.Fatalf("override was not saved as %v", forceSingleUser)
		}
	}
}

func TestMigratedVMCPAllowsAdminToDisableComponentForceSingleUser(t *testing.T) {
	storage := newVMCPTestStorage()
	vmcp := &v1.VMCP{
		Name:      "vmcp1migrated",
		Namespace: system.DefaultNamespace,
		Spec: v1.VMCPSpec{
			LegacySlug: "legacy-composite",
			Manifest: types.VMCPManifest{Components: []types.VMCPComponent{{
				ID: "one", Name: "component", MCPServerCatalogEntryID: "entry", ForceSingleUser: true,
			}},
			},
		},
	}
	if err := storage.Create(t.Context(), vmcp); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPut, "/api/vmcps/"+vmcp.Name, strings.NewReader(`{"displayName":"Migrated vMCP","components":[{"id":"one","mcpServerCatalogEntryID":"entry","forceSingleUser":false}]}`))
	request.SetPathValue("vmcp_id", vmcp.Name)
	err := NewVMCPHandler(nil, "", "").Update(api.Context{
		ResponseWriter: httptest.NewRecorder(),
		GatewayClient:  newHandlerTestGateway(t),
		Request:        request,
		Storage:        storage,
		User:           principaltest.AsUser(&user.DefaultInfo{UID: "admin", Groups: []string{types.GroupAdmin}}),
	})
	if err != nil {
		t.Fatalf("administrator could not disable forceSingleUser: %v", err)
	}
	var persisted v1.VMCP
	if err := storage.Get(t.Context(), kclient.ObjectKeyFromObject(vmcp), &persisted); err != nil {
		t.Fatal(err)
	}
	if persisted.Spec.Manifest.Components[0].ForceSingleUser {
		t.Fatal("administrator update did not disable forceSingleUser")
	}
	if persisted.Spec.LegacySlug != vmcp.Spec.LegacySlug {
		t.Fatal("update changed the legacy connection ID")
	}
}

func TestVMCPHandlerUpdateRejectsCatalogSyncedVMCP(t *testing.T) {
	validBody, err := json.Marshal(testVMCPManifest())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		body string
	}{
		{
			name: "valid manifest",
			body: string(validBody),
		},
		{
			name: "unreadable manifest",
			body: "{not json",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vmcp := &v1.VMCP{
				Name:      "vmcp1synced",
				Namespace: system.DefaultNamespace,
				Spec: v1.VMCPSpec{
					SourceURL: "https://example.com/catalog",
					Manifest:  testVMCPManifest(),
				},
			}
			storage := newVMCPTestStorage(vmcp)
			storage.onUpdate = func(kclient.Object) { t.Fatal("rejected request updated a resource") }
			request := httptest.NewRequest(http.MethodPut, "/api/vmcps/"+vmcp.Name, strings.NewReader(tc.body))
			request.SetPathValue("vmcp_id", vmcp.Name)
			err := NewVMCPHandler(nil, "", "").Update(api.Context{
				ResponseWriter: httptest.NewRecorder(),
				GatewayClient:  newHandlerTestGateway(t),
				Request:        request,
				Storage:        storage,
				User:           principaltest.AsUser(&user.DefaultInfo{UID: "admin", Groups: []string{types.GroupAdmin}}),
			})
			var httpErr *types.ErrHTTP
			if !errors.As(err, &httpErr) || httpErr.Code != http.StatusBadRequest || !strings.Contains(httpErr.Message, "catalog synced vMCP vmcp1synced cannot be updated via API") {
				t.Fatalf("expected 400 for catalog synced vMCP, got %v", err)
			}
		})
	}
}

func TestVMCPHandlerUpdateMissingVMCPReturnsGetError(t *testing.T) {
	storage := newVMCPTestStorage()
	request := httptest.NewRequest(http.MethodPut, "/api/vmcps/missing", strings.NewReader("{not json"))
	request.SetPathValue("vmcp_id", "missing")
	err := NewVMCPHandler(nil, "", "").Update(api.Context{
		ResponseWriter: httptest.NewRecorder(),
		GatewayClient:  newHandlerTestGateway(t),
		Request:        request,
		Storage:        storage,
		User:           principaltest.AsUser(&user.DefaultInfo{UID: "admin", Groups: []string{types.GroupAdmin}}),
	})
	if err == nil || !strings.Contains(err.Error(), "failed to get VMCP") {
		t.Fatalf("expected get error before reading the manifest, got %v", err)
	}
}

func TestVMCPHandlerCreateAppliesScopeAndDefaults(t *testing.T) {
	storage := newVMCPTestStorage(vmcpCatalogEntryForTest("entry"))
	gatewayClient := newHandlerTestGateway(t)
	handler := vmcpHandlerForTest(t, storage)
	manifest := testVMCPManifest()
	manifest.Profiles = nil
	manifest.Components[0].Configuration = []types.VMCPConfigurationPolicy{{Key: "TOKEN"}}

	created := callVMCPCreate(t, storage, gatewayClient, handler, manifest, principaltest.AsUser(&user.DefaultInfo{
		Name: "user-1", UID: "user-1", Groups: []string{types.GroupAPI},
	}))
	if created.UserID != "user-1" {
		t.Fatalf("personal VMCP userID = %q, want user-1", created.UserID)
	}
	if len(created.Profiles) != 0 {
		t.Fatalf("personal VMCP profiles = %#v, want none", created.Profiles)
	}
	if got := created.Components[0].Configuration[0].Policy; got != types.VMCPConfigurationPolicyProhibited {
		t.Fatalf("default configuration policy = %q, want prohibited", got)
	}

	shared := callVMCPCreate(t, storage, gatewayClient, handler, manifest, principaltest.AsUser(&user.DefaultInfo{
		Name: "admin", UID: "admin", Groups: []string{types.GroupAdmin},
	}))
	if shared.UserID != "" {
		t.Fatalf("administrator-created VMCP userID = %q, want shared VMCP", shared.UserID)
	}
	if len(shared.Profiles) != 1 || shared.Profiles[0].Name != "default" || !shared.Profiles[0].Permissions.AllowAllComponents {
		t.Fatalf("unexpected shared default profiles: %#v", shared.Profiles)
	}
	if len(shared.Profiles[0].Subjects) != 1 || shared.Profiles[0].Subjects[0] != (types.Subject{Type: types.SubjectTypeObotGroup, ID: types.GroupAdmin}) {
		t.Fatalf("unexpected shared default profile subjects: %#v", shared.Profiles[0].Subjects)
	}

	personal := callVMCPCreate(t, storage, gatewayClient, handler, testVMCPManifest(), principaltest.AsUser(&user.DefaultInfo{
		Name: "admin", UID: "user-1", Groups: []string{types.GroupAdmin},
	}), "?scope=personal")
	if personal.UserID != "user-1" {
		t.Fatalf("administrator-created personal VMCP userID = %q, want user-1", personal.UserID)
	}

	if len(personal.Profiles) != 0 {
		t.Fatalf("administrator-created personal VMCP profiles = %#v, want none", personal.Profiles)
	}

	for _, tc := range []struct {
		vmcpID  string
		creator string
	}{
		{
			vmcpID:  created.ID,
			creator: "user-1",
		},
		{
			vmcpID:  shared.ID,
			creator: "admin",
		},
		{
			vmcpID:  personal.ID,
			creator: "user-1",
		},
	} {
		var persisted v1.VMCP
		if err := storage.Get(t.Context(), kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: tc.vmcpID}, &persisted); err != nil {
			t.Fatal(err)
		}
		if persisted.Spec.CreatorUserID != tc.creator {
			t.Fatalf("VMCP %q creator = %q, want %q", tc.vmcpID, persisted.Spec.CreatorUserID, tc.creator)
		}
	}
}

func TestVMCPHandlerCreateStoresStaticConfigurationInCredential(t *testing.T) {
	storage := newVMCPTestStorage(vmcpCatalogEntryForTest("entry"))
	gatewayClient := newHandlerTestGateway(t)
	storage.onCreate = func(obj kclient.Object) {
		if hash := obj.(*v1.VMCP).Spec.StaticConfigurationHash; hash != "" {
			t.Fatalf("static configuration hash was published before storing the credential: %q", hash)
		}
	}
	published := false
	updateAttempts := 0
	storage.onUpdate = func(obj kclient.Object) {
		vmcp := obj.(*v1.VMCP)
		updateAttempts++
		if updateAttempts == 1 {
			var latest v1.VMCP
			if err := storage.Get(t.Context(), kclient.ObjectKeyFromObject(vmcp), &latest); err != nil {
				t.Fatal(err)
			}
			latest.Annotations = map[string]string{"concurrent-update": "preserved"}
			if err := storage.WithWatch.Update(t.Context(), &latest); err != nil {
				t.Fatal(err)
			}
		}
		if vmcp.Spec.StaticConfigurationHash == "" {
			t.Fatal("static configuration hash was not published")
		}
		componentID := vmcp.Spec.Manifest.Components[0].ID
		if got := vmcp.Spec.ComponentStaticConfigurationHashes[componentID]; got != utils.Digest(map[string]string{"TOKEN": "secret-token", "REGION": "us-east-1"}) {
			t.Fatalf("unexpected component static configuration hash: %q", got)
		}
		credential, err := gatewayClient.RevealCredential(t.Context(),
			[]string{vmcpconfig.StaticConfigurationCredentialContext(vmcp.Name)},
			vmcpconfig.ConfigurationCredentialName(),
		)
		if err != nil {
			t.Fatalf("static configuration credential was not stored before publishing its hash: %v", err)
		}
		if got := credential.Secrets[vmcpconfig.ConfigurationKey(vmcp.Spec.Manifest.Components[0].ID, "TOKEN")]; got != "secret-token" {
			t.Fatalf("static configuration credential TOKEN = %q, want secret-token", got)
		}
		published = true
	}
	manifest := testVMCPManifest()
	manifest.Components[0].Configuration = []types.VMCPConfigurationPolicy{
		{Key: "TOKEN", Policy: types.VMCPConfigurationPolicyFixed, Value: "secret-token"},
		{Key: "REGION", Policy: types.VMCPConfigurationPolicyFixed, Value: "us-east-1"},
		{Key: "USER_HEADER", Policy: types.VMCPConfigurationPolicyUserAllowed},
	}

	created := callVMCPCreate(t, storage, gatewayClient, NewVMCPHandler(nil, "", ""), manifest, principaltest.AsUser(&user.DefaultInfo{
		Name: "admin", UID: "admin", Groups: []string{types.GroupAdmin},
	}))
	if !published {
		t.Fatal("static configuration hash was not published")
	}
	if updateAttempts != 2 {
		t.Fatalf("update attempts = %d, want 2", updateAttempts)
	}
	for _, policy := range created.Components[0].Configuration {
		if policy.Value != "" {
			t.Fatalf("configuration %q value was returned from the VMCP", policy.Key)
		}
	}

	credential, err := gatewayClient.RevealCredential(t.Context(),
		[]string{vmcpconfig.StaticConfigurationCredentialContext(created.ID)},
		vmcpconfig.ConfigurationCredentialName(),
	)
	if err != nil {
		t.Fatalf("reveal static configuration: %v", err)
	}
	want := map[string]string{
		vmcpconfig.ConfigurationKey(created.Components[0].ID, "TOKEN"):  "secret-token",
		vmcpconfig.ConfigurationKey(created.Components[0].ID, "REGION"): "us-east-1",
	}
	if got := fmt.Sprint(credential.Secrets); got != fmt.Sprint(want) {
		t.Fatalf("static configuration = %v, want %v", credential.Secrets, want)
	}
	if created.StaticConfigurationHash != utils.Digest(want) {
		t.Fatalf("static configuration hash = %q, want %q", created.StaticConfigurationHash, utils.Digest(want))
	}

	var stored v1.VMCP
	if err := storage.Get(t.Context(), kclient.ObjectKey{Name: created.ID, Namespace: system.DefaultNamespace}, &stored); err != nil {
		t.Fatalf("get stored VMCP: %v", err)
	}
	if stored.Spec.Manifest.Components[0].Configuration[0].Value != "" {
		t.Fatal("static configuration was persisted in the VMCP manifest")
	}
	if stored.Annotations["concurrent-update"] != "preserved" {
		t.Fatal("concurrent update was overwritten")
	}
}

func TestConvertVMCPRedactsSensitiveConfigurationValues(t *testing.T) {
	vmcp := v1.VMCP{Spec: v1.VMCPSpec{Manifest: types.VMCPManifest{Components: []types.VMCPComponent{{
		Configuration: []types.VMCPConfigurationPolicy{
			{Key: "SECRET", Value: "policy-secret"},
			{Key: "REGION", Value: "policy-value"},
		},
		CatalogEntry: types.MCPServerCatalogEntrySnapshot{Manifest: types.MCPServerCatalogEntryManifest{
			Config: []types.MCPConfig{
				{Key: "SECRET", Sensitive: true, Value: "catalog-secret"},
				{Key: "REGION", Value: "catalog-value"},
			},
		}},
	}}}}}

	converted := convertVMCP(vmcp)
	if converted.Components[0].Configuration[0].Value != "******" ||
		converted.Components[0].Configuration[1].Value != "policy-value" ||
		converted.Components[0].CatalogEntry.Manifest.Config[0].Value != "******" ||
		converted.Components[0].CatalogEntry.Manifest.Config[1].Value != "catalog-value" {
		t.Fatal("configuration values were not filtered correctly")
	}
	if vmcp.Spec.Manifest.Components[0].Configuration[0].Value != "policy-secret" ||
		vmcp.Spec.Manifest.Components[0].CatalogEntry.Manifest.Config[0].Value != "catalog-secret" {
		t.Fatal("source VMCP was mutated")
	}
}

func TestVMCPHandlerUpdatePreservesStaticConfiguration(t *testing.T) {
	for _, versioned := range []bool{false, true} {
		t.Run(fmt.Sprintf("versioned=%t", versioned), func(t *testing.T) {
			storage := newVMCPTestStorage(vmcpCatalogEntryForTest("entry"))
			gatewayClient := newHandlerTestGateway(t)
			handler := NewVMCPHandler(nil, "", "")
			admin := principaltest.AsUser(&user.DefaultInfo{UID: "admin", Groups: []string{types.GroupAdmin}})
			manifest := testVMCPManifest()
			manifest.Components[0].Configuration = []types.VMCPConfigurationPolicy{
				{
					Key:    "TOKEN",
					Policy: types.VMCPConfigurationPolicyFixed,
					Value:  "old-token",
				},
				{
					Key:    "REGION",
					Policy: types.VMCPConfigurationPolicyFixed,
					Value:  "old-region",
				},
				{
					Key:    "USER",
					Policy: types.VMCPConfigurationPolicyFixed,
				},
			}
			created := callVMCPCreate(t, storage, gatewayClient, handler, manifest, admin)
			if versioned {
				var stored v1.VMCP
				require.NoError(t, storage.Get(t.Context(), kclient.ObjectKey{Name: created.ID, Namespace: system.DefaultNamespace}, &stored))
				credential, err := gatewayClient.RevealCredential(t.Context(), []string{vmcpconfig.StaticConfigurationCredentialContext(created.ID)}, vmcpconfig.ConfigurationCredentialName())
				require.NoError(t, err)
				vmcpconfig.VersionStaticConfiguration(&stored, credential.Secrets)
				require.NoError(t, gatewayClient.UpsertCredential(t.Context(), gatewaytypes.Credential{
					Context: vmcpconfig.StaticConfigurationCredentialContext(created.ID),
					Name:    vmcpconfig.StaticConfigurationCredentialName(&stored),
					Secrets: credential.Secrets,
				}))
				require.NoError(t, storage.Update(t.Context(), &stored))
			}

			for _, token := range []string{"new-token", ""} {
				var stored v1.VMCP
				key := kclient.ObjectKey{Name: created.ID, Namespace: system.DefaultNamespace}
				if err := storage.Get(t.Context(), key, &stored); err != nil {
					t.Fatal(err)
				}
				manifest := stored.Spec.Manifest
				manifest.Components[0].Configuration[0].Value = token
				body, err := json.Marshal(manifest)
				if err != nil {
					t.Fatal(err)
				}
				request := httptest.NewRequest(http.MethodPut, "/api/vmcps/"+created.ID, bytes.NewReader(body))
				request.SetPathValue("vmcp_id", created.ID)
				if err := handler.Update(api.Context{
					Request:        request,
					ResponseWriter: httptest.NewRecorder(),
					Storage:        storage,
					GatewayClient:  gatewayClient,
					User:           admin,
				}); err != nil {
					t.Fatal(err)
				}
				require.NoError(t, storage.Get(t.Context(), key, &stored))
				credential, err := gatewayClient.RevealCredential(t.Context(),
					[]string{vmcpconfig.StaticConfigurationCredentialContext(created.ID)},
					vmcpconfig.StaticConfigurationCredentialName(&stored),
				)
				if err != nil {
					t.Fatal(err)
				}
				want := map[string]string{
					vmcpconfig.ConfigurationKey(manifest.Components[0].ID, "TOKEN"):  "new-token",
					vmcpconfig.ConfigurationKey(manifest.Components[0].ID, "REGION"): "old-region",
				}
				if !reflect.DeepEqual(credential.Secrets, want) {
					t.Fatalf("static configuration = %v, want %v", credential.Secrets, want)
				}
				if err := storage.Get(t.Context(), key, &stored); err != nil {
					t.Fatal(err)
				}
				if stored.Spec.StaticConfigurationHash != utils.Digest(want) {
					t.Fatal("static configuration hash does not reflect preserved values")
				}
			}
		})
	}
}

func TestVMCPHandlerUpdateUndoesStaticConfigurationWhenTheWriteFails(t *testing.T) {
	refused := &apierrors.StatusError{
		ErrStatus: metav1.Status{
			Code:    http.StatusPaymentRequired,
			Message: "There isn't room on the plan for this.",
		},
	}
	conflict := &apierrors.StatusError{
		ErrStatus: metav1.Status{
			Reason: metav1.StatusReasonConflict,
			Code:   http.StatusConflict,
		},
	}

	for _, tt := range []struct {
		name         string
		versioned    bool
		noCredential bool
		published    bool
		canceled     bool
		updateErr    error
		wantToken    string
	}{
		{
			name:      "a refused update puts the stored configuration back",
			updateErr: refused,
			wantToken: "old-token",
		},
		{
			name:         "a refused update deletes the configuration when none was stored",
			noCredential: true,
			updateErr:    refused,
		},
		{
			name:      "a conflict with a write that published no configuration puts it back",
			updateErr: conflict,
			wantToken: "old-token",
		},
		{
			name:      "a conflict leaves the configuration another update published",
			published: true,
			updateErr: conflict,
			wantToken: "other-token",
		},
		{
			name:      "a canceled request still puts the stored configuration back",
			canceled:  true,
			updateErr: context.Canceled,
			wantToken: "old-token",
		},
		{
			name:      "a refused update of a versioned vMCP leaves its revision alone",
			versioned: true,
			updateErr: refused,
			wantToken: "old-token",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			storage := newVMCPTestStorage(vmcpCatalogEntryForTest("entry"))
			gatewayClient := newHandlerTestGateway(t)
			handler := NewVMCPHandler(nil, "", "")
			admin := &user.DefaultInfo{UID: "admin", Groups: []string{types.GroupAdmin}}
			manifest := testVMCPManifest()
			manifest.Components[0].Configuration = []types.VMCPConfigurationPolicy{
				{
					Key:    "TOKEN",
					Policy: types.VMCPConfigurationPolicyFixed,
					Value:  "old-token",
				},
			}
			created := callVMCPCreate(t, storage, gatewayClient, handler, manifest, admin)
			key := kclient.ObjectKey{Name: created.ID, Namespace: system.DefaultNamespace}
			credentialContext := vmcpconfig.StaticConfigurationCredentialContext(created.ID)

			var stored v1.VMCP
			require.NoError(t, storage.Get(t.Context(), key, &stored))
			if tt.versioned {
				credential, err := gatewayClient.RevealCredential(t.Context(), []string{credentialContext}, vmcpconfig.ConfigurationCredentialName())
				require.NoError(t, err)
				vmcpconfig.VersionStaticConfiguration(&stored, credential.Secrets)
				require.NoError(t, gatewayClient.UpsertCredential(t.Context(), gatewaytypes.Credential{
					Context: credentialContext,
					Name:    vmcpconfig.StaticConfigurationCredentialName(&stored),
					Secrets: credential.Secrets,
				}))
				require.NoError(t, storage.Update(t.Context(), &stored))
			}
			if tt.noCredential {
				_, err := gatewayClient.DeleteCredential(t.Context(), credentialContext, vmcpconfig.ConfigurationCredentialName())
				require.NoError(t, err)
			}

			update := stored.Spec.Manifest
			update.Components[0].Configuration[0].Value = "new-token"
			body, err := json.Marshal(update)
			require.NoError(t, err)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			request := httptest.NewRequest(http.MethodPut, "/api/vmcps/"+created.ID, bytes.NewReader(body)).WithContext(ctx)
			request.SetPathValue("vmcp_id", created.ID)
			storage.updateErr = tt.updateErr
			if tt.canceled {
				// The caller goes away as the vMCP is written.
				storage.onUpdate = func(kclient.Object) { cancel() }
			}
			if tt.published {
				// Another update stores its configuration and publishes it before this one's write lands.
				storage.onUpdate = func(kclient.Object) {
					secrets := map[string]string{
						vmcpconfig.ConfigurationKey(update.Components[0].ID, "TOKEN"): "other-token",
					}
					require.NoError(t, gatewayClient.UpsertCredential(t.Context(), gatewaytypes.Credential{
						Context: credentialContext,
						Name:    vmcpconfig.ConfigurationCredentialName(),
						Secrets: secrets,
					}))
					var other v1.VMCP
					require.NoError(t, storage.Get(t.Context(), key, &other))
					vmcpconfig.SetStaticConfigurationHashes(&other, secrets)
					require.NoError(t, storage.WithWatch.Update(t.Context(), &other))
				}
			}
			err = handler.Update(api.Context{
				Request:        request,
				ResponseWriter: httptest.NewRecorder(),
				Storage:        storage,
				GatewayClient:  gatewayClient,
				User:           admin,
			})
			require.ErrorIs(t, err, tt.updateErr)

			// The vMCP wasn't written, so it still names the credential its servers read.
			require.NoError(t, storage.Get(t.Context(), key, &stored))
			credential, err := gatewayClient.RevealCredential(t.Context(), []string{credentialContext}, vmcpconfig.StaticConfigurationCredentialName(&stored))
			if tt.wantToken == "" {
				require.ErrorAs(t, err, &gateway.CredentialNotFoundError{})
				return
			}
			require.NoError(t, err)
			require.Equal(t, map[string]string{
				vmcpconfig.ConfigurationKey(update.Components[0].ID, "TOKEN"): tt.wantToken,
			}, credential.Secrets)
		})
	}
}

func TestVMCPHandlerUpdateDefaultsFromStoredPersonalScope(t *testing.T) {
	vmcp := &v1.VMCP{
		Name:      "vmcp-personal",
		Namespace: system.DefaultNamespace,
		Spec: v1.VMCPSpec{
			UserID: "user-1",
			Manifest: types.VMCPManifest{
				DisplayName: "Personal vMCP",
			},
		},
	}
	storage := newVMCPTestStorage(vmcp)
	gatewayClient := newHandlerTestGateway(t)
	handler := NewVMCPHandler(nil, "", "")

	body, err := json.Marshal(vmcp.Spec.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPut, "/api/vmcps/"+vmcp.Name, bytes.NewReader(body))
	request.SetPathValue("vmcp_id", vmcp.Name)
	if err := handler.Update(api.Context{
		ResponseWriter: httptest.NewRecorder(),
		Request:        request,
		Storage:        storage,
		GatewayClient:  gatewayClient,
		User: principaltest.AsUser(&user.DefaultInfo{
			Name:   "admin",
			UID:    "admin",
			Groups: []string{types.GroupAdmin},
		}),
	}); err != nil {
		t.Fatal(err)
	}

	var stored v1.VMCP
	if err := storage.Get(t.Context(), kclient.ObjectKey{
		Name:      vmcp.Name,
		Namespace: system.DefaultNamespace,
	}, &stored); err != nil {
		t.Fatal(err)
	}
	if stored.Spec.UserID != "user-1" {
		t.Fatalf("personal VMCP userID = %q, want user-1", stored.Spec.UserID)
	}
	if stored.Spec.Manifest.Profiles != nil {
		t.Fatalf("personal VMCP profiles = %#v, want none", stored.Spec.Manifest.Profiles)
	}
}

func TestVMCPHandlerCreateDefersCleanupWhenPublishingStaticConfigurationFails(t *testing.T) {
	storage := newVMCPTestStorage(vmcpCatalogEntryForTest("entry"))
	storage.updateErr = fmt.Errorf("update failed")
	gatewayClient := newHandlerTestGateway(t)
	manifest := testVMCPManifest()
	manifest.Components[0].Configuration = []types.VMCPConfigurationPolicy{{
		Key:    "TOKEN",
		Policy: types.VMCPConfigurationPolicyFixed,
		Value:  "secret-token",
	}}
	body, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	err = NewVMCPHandler(nil, "", "").Create(api.Context{
		Request:       httptest.NewRequest(http.MethodPost, "/api/vmcps", bytes.NewReader(body)),
		Storage:       storage,
		GatewayClient: gatewayClient,
		User:          principaltest.AsUser(&user.DefaultInfo{UID: "admin", Groups: []string{types.GroupAdmin}}),
	})
	if err == nil || !strings.Contains(err.Error(), "failed to publish VMCP static configuration") {
		t.Fatalf("Create() error = %v, want static configuration publication error", err)
	}
	var vmcps v1.VMCPList
	if err := storage.List(t.Context(), &vmcps); err != nil {
		t.Fatal(err)
	}
	if len(vmcps.Items) != 1 || vmcps.Items[0].DeletionTimestamp.IsZero() {
		t.Fatalf("failed creation was not marked for finalization: %#v", vmcps.Items)
	}
	if !slices.Equal(vmcps.Items[0].Finalizers, []string{v1.VMCPFinalizer}) {
		t.Fatalf("missing credential cleanup finalizer: %v", vmcps.Items[0].Finalizers)
	}
	credential, err := gatewayClient.RevealCredential(t.Context(),
		[]string{vmcpconfig.StaticConfigurationCredentialContext(system.VMCPPrefix + "test-1")},
		vmcpconfig.ConfigurationCredentialName(),
	)
	if err != nil || len(credential.Secrets) != 1 {
		t.Fatalf("credential should remain for controller cleanup: %v", err)
	}
}

func TestVMCPDeletesDeferCredentialCleanup(t *testing.T) {
	for _, tc := range []struct {
		name    string
		object  kclient.Object
		pathKey string
		delete  func(api.Context) error
	}{
		{
			name: "vMCP",
			object: &v1.VMCP{
				Name:       "vmcp",
				Namespace:  system.DefaultNamespace,
				Finalizers: []string{v1.VMCPFinalizer},
			},
			pathKey: "vmcp_id",
			delete:  NewVMCPHandler(nil, "", "").Delete,
		},
		{
			name: "vMCP instance",
			object: &v1.VMCPInstance{
				Name:       "instance",
				Namespace:  system.DefaultNamespace,
				Finalizers: []string{v1.VMCPInstanceFinalizer},
			},
			pathKey: "vmcp_instance_id",
			delete:  NewVMCPInstanceHandler().Delete,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			storage := newVMCPTestStorage(tc.object)
			request := httptest.NewRequest(http.MethodDelete, "/", nil)
			request.SetPathValue(tc.pathKey, tc.object.GetName())
			// No gateway client: deletion must only mark the resource for finalization.
			if err := tc.delete(api.Context{Request: request, Storage: storage}); err != nil {
				t.Fatal(err)
			}
			if err := storage.Get(t.Context(), kclient.ObjectKeyFromObject(tc.object), tc.object); err != nil {
				t.Fatal(err)
			}
			if tc.object.GetDeletionTimestamp().IsZero() || len(tc.object.GetFinalizers()) == 0 {
				t.Fatal("resource was not retained for credential finalization")
			}
		})
	}
}

func TestVMCPHandlerDeleteRejectsCatalogSyncedVMCP(t *testing.T) {
	vmcp := &v1.VMCP{
		Name:       "vmcp1synced",
		Namespace:  system.DefaultNamespace,
		Finalizers: []string{v1.VMCPFinalizer},
		Spec: v1.VMCPSpec{
			SourceURL: "https://example.com/catalog",
			Manifest:  testVMCPManifest(),
		},
	}
	storage := newVMCPTestStorage(vmcp)
	request := httptest.NewRequest(http.MethodDelete, "/api/vmcps/"+vmcp.Name, nil)
	request.SetPathValue("vmcp_id", vmcp.Name)
	err := NewVMCPHandler(nil, "", "").Delete(api.Context{Request: request, Storage: storage})
	var httpErr *types.ErrHTTP
	if !errors.As(err, &httpErr) || httpErr.Code != http.StatusBadRequest || !strings.Contains(httpErr.Message, "cannot delete vMCP vmcp1synced synced from a catalog") {
		t.Fatalf("expected 400 for catalog synced vMCP, got %v", err)
	}

	var persisted v1.VMCP
	if err := storage.Get(t.Context(), kclient.ObjectKeyFromObject(vmcp), &persisted); err != nil {
		t.Fatal(err)
	}
	if !persisted.GetDeletionTimestamp().IsZero() {
		t.Fatal("rejected request marked the vMCP for deletion")
	}
}

func TestVMCPHandlerDeleteMissingVMCPSucceeds(t *testing.T) {
	storage := newVMCPTestStorage()
	request := httptest.NewRequest(http.MethodDelete, "/api/vmcps/missing", nil)
	request.SetPathValue("vmcp_id", "missing")
	if err := NewVMCPHandler(nil, "", "").Delete(api.Context{Request: request, Storage: storage}); err != nil {
		t.Fatalf("expected deleting a missing vMCP to succeed, got %v", err)
	}
}

func TestVMCPHandlerListFiltersByProfileForAdministrators(t *testing.T) {
	visible := &v1.VMCP{
		Name:      "vmcp-visible",
		Namespace: system.DefaultNamespace,
		Spec: v1.VMCPSpec{
			CreatorUserID: "101",
			Manifest: types.VMCPManifest{
				Profiles: []types.VMCPProfile{{
					Name: "administrator",
					Subjects: []types.Subject{{
						Type: types.SubjectTypeUser,
						ID:   "101",
					}},
				}},
			},
		},
	}
	hiddenShared := &v1.VMCP{
		Name:      "vmcp-hidden-shared",
		Namespace: system.DefaultNamespace,
		Spec: v1.VMCPSpec{
			Manifest: types.VMCPManifest{
				Profiles: []types.VMCPProfile{{
					Name: "other-user",
					Subjects: []types.Subject{{
						Type: types.SubjectTypeUser,
						ID:   "102",
					}},
				}},
			},
		},
	}
	hiddenPersonal := &v1.VMCP{
		Name:      "vmcp-hidden-personal",
		Namespace: system.DefaultNamespace,
		Spec: v1.VMCPSpec{
			UserID: "103",
		},
	}
	storage := newVMCPTestStorage(visible, hiddenShared, hiddenPersonal)
	recorder := httptest.NewRecorder()
	err := NewVMCPHandler(nil, "", "").List(api.Context{
		ResponseWriter: recorder,
		Request:        httptest.NewRequest(http.MethodGet, "/api/vmcps", nil),
		Storage:        storage,
		User: principaltest.AsUser(&user.DefaultInfo{
			Name:   "101",
			UID:    "101",
			Groups: types.RoleAdmin.Groups(),
		}),
	})
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}

	var response types.VMCPList
	if err := json.NewDecoder(recorder.Body).Decode(&response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(response.Items) != 1 {
		t.Fatalf("VMCPs = %#v, want only the profile-matched VMCP", response.Items)
	}
	if response.Items[0].ID != visible.Name {
		t.Fatalf("visible VMCP ID = %q, want %q", response.Items[0].ID, visible.Name)
	}
	if response.Items[0].CreatorUserID != visible.Spec.CreatorUserID {
		t.Fatalf("visible VMCP creatorUserID = %q, want %q", response.Items[0].CreatorUserID, visible.Spec.CreatorUserID)
	}
}

func TestVMCPHandlerLimitsSharedVMCPToUserProfiles(t *testing.T) {
	vmcp := &v1.VMCP{
		Name:      "vmcp1shared",
		Namespace: system.DefaultNamespace,
		Spec: v1.VMCPSpec{
			Manifest: types.VMCPManifest{
				Components: []types.VMCPComponent{
					{ID: "gmail", Name: "Gmail", ToolOverrides: []types.ToolOverride{
						{Name: "send", OverrideName: "send_email", Enabled: true},
						{Name: "read", Enabled: true},
						{Name: "delete"},
					}},
					{ID: "outlook", Name: "Outlook", ToolOverrides: []types.ToolOverride{{Name: "send", Enabled: true}}},
					{ID: "drive", Name: "Drive", ToolOverrides: []types.ToolOverride{
						{Name: "list", Enabled: true},
						{Name: "upload"},
					}},
					{ID: "calendar", Name: "Calendar"},
					{ID: "tasks", Name: "Tasks", ToolOverrides: []types.ToolOverride{{Name: "create", Enabled: true}}},
				},
				Profiles: []types.VMCPProfile{
					{
						Name:     "user",
						Subjects: []types.Subject{{Type: types.SubjectTypeUser, ID: "1"}},
						Permissions: types.VMCPProfilePermissions{AllowedComponents: map[string]types.VMCPComponentSet{
							"gmail":    {AllowedTools: []string{"send", "delete"}},
							"calendar": {AllowedTools: []string{"events"}},
							"tasks":    {AllowedTools: []string{}},
						}},
					},
					{
						Name:        "team",
						Subjects:    []types.Subject{{Type: types.SubjectTypeObotGroup, ID: "team"}},
						Permissions: types.VMCPProfilePermissions{AllowedComponents: map[string]types.VMCPComponentSet{"drive": {}}},
					},
					{
						Name:        "other",
						Subjects:    []types.Subject{{Type: types.SubjectTypeUser, ID: "2"}},
						Permissions: types.VMCPProfilePermissions{AllowAllComponents: true},
					},
				},
			},
		},
		Status: v1.VMCPStatus{
			Ready: false,
			Components: []v1.VMCPComponentStatus{
				{Name: "Gmail", Ready: true},
				{Name: "Outlook", Error: "static OAuth credentials are not configured"},
				{Name: "Drive", Ready: true},
			},
		},
	}
	names := func(vmcp types.VMCP) (components, profiles, statuses []string, tools map[string][]types.ToolOverride) {
		tools = map[string][]types.ToolOverride{}
		for _, component := range vmcp.Components {
			components = append(components, component.ID)
			tools[component.ID] = component.ToolOverrides
		}
		for _, profile := range vmcp.Profiles {
			profiles = append(profiles, profile.Name)
		}
		for _, status := range vmcp.Status.Components {
			statuses = append(statuses, status.Name)
		}
		return components, profiles, statuses, tools
	}
	allTools := map[string][]types.ToolOverride{}
	for _, component := range vmcp.Spec.Manifest.Components {
		allTools[component.ID] = component.ToolOverrides
	}

	tests := []struct {
		name           string
		user           *user.DefaultInfo
		wantComponents []string
		wantProfiles   []string
		wantStatuses   []string
		wantTools      map[string][]types.ToolOverride
		wantReady      bool
	}{
		{
			name: "non-admin sees only their components and profiles",
			user: principaltest.AsUser(&user.DefaultInfo{
				UID:    "1",
				Groups: []string{types.GroupAPI},
				Extra:  map[string][]string{"obot_groups": {"team"}},
			}),
			wantComponents: []string{"gmail", "drive", "calendar", "tasks"},
			wantProfiles:   []string{"user", "team"},
			wantStatuses:   []string{"Gmail", "Drive"},
			wantTools: map[string][]types.ToolOverride{
				// Disabled overrides stay hidden even when granted.
				"gmail": {
					{
						Name:         "send",
						OverrideName: "send_email",
						Enabled:      true,
					},
				},
				// A grant of every tool keeps the definition's overrides.
				"drive": {
					{
						Name:    "list",
						Enabled: true,
					},
					{
						Name: "upload",
					},
				},
				// Without overrides, the granted tools are listed.
				"calendar": {
					{
						Name:    "events",
						Enabled: true,
					},
				},
				// An entry without tools still shows the component, with no tools.
				"tasks": nil,
			},
			wantReady: false,
		},
		{
			name: "administrator sees the full definition",
			user: principaltest.AsUser(&user.DefaultInfo{
				UID:    "1",
				Groups: types.RoleAdmin.Groups(),
			}),
			wantComponents: []string{"gmail", "outlook", "drive", "calendar", "tasks"},
			wantProfiles:   []string{"user", "team", "other"},
			wantStatuses:   []string{"Gmail", "Outlook", "Drive"},
			wantTools:      allTools,
			wantReady:      false,
		},
		{
			name: "auditor sees the full definition",
			user: principaltest.AsUser(&user.DefaultInfo{
				UID:    "3",
				Groups: []string{types.GroupAPI, types.GroupAuditor},
			}),
			wantComponents: []string{"gmail", "outlook", "drive", "calendar", "tasks"},
			wantProfiles:   []string{"user", "team", "other"},
			wantStatuses:   []string{"Gmail", "Outlook", "Drive"},
			wantTools:      allTools,
			wantReady:      false,
		},
		{
			name: "read-only administrator sees the full definition",
			user: principaltest.AsUser(&user.DefaultInfo{
				UID:    "3",
				Groups: []string{types.GroupAPI, types.GroupAdminReadonly},
			}),
			wantComponents: []string{"gmail", "outlook", "drive", "calendar", "tasks"},
			wantProfiles:   []string{"user", "team", "other"},
			wantStatuses:   []string{"Gmail", "Outlook", "Drive"},
			wantTools:      allTools,
			wantReady:      false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			storage := newVMCPTestStorage(vmcp.DeepCopy())
			check := func(got types.VMCP) {
				t.Helper()
				components, profiles, statuses, tools := names(got)
				if !slices.Equal(components, tt.wantComponents) || !slices.Equal(profiles, tt.wantProfiles) || !slices.Equal(statuses, tt.wantStatuses) {
					t.Fatalf("components = %v, profiles = %v, statuses = %v; want %v, %v, %v", components, profiles, statuses, tt.wantComponents, tt.wantProfiles, tt.wantStatuses)
				}
				if !reflect.DeepEqual(tools, tt.wantTools) {
					t.Fatalf("tools = %#v, want %#v", tools, tt.wantTools)
				}
				if got.Status.Ready != tt.wantReady {
					t.Fatalf("ready = %v, want %v", got.Status.Ready, tt.wantReady)
				}
			}

			listURL := "/api/vmcps"
			if slices.Contains(tt.user.Groups, types.GroupAuditor) || slices.Contains(tt.user.Groups, types.GroupAdminReadonly) {
				listURL += "?all=true"
			}
			recorder := httptest.NewRecorder()
			if err := NewVMCPHandler(nil, "", "").List(api.Context{
				ResponseWriter: recorder,
				Request:        httptest.NewRequest(http.MethodGet, listURL, nil),
				Storage:        storage,
				User:           tt.user,
			}); err != nil {
				t.Fatalf("List() error = %v", err)
			}
			var list types.VMCPList
			if err := json.NewDecoder(recorder.Body).Decode(&list); err != nil {
				t.Fatalf("decode list: %v", err)
			}
			if len(list.Items) != 1 {
				t.Fatalf("VMCPs = %#v, want one", list.Items)
			}
			check(list.Items[0])

			request := httptest.NewRequest(http.MethodGet, "/api/vmcps/"+vmcp.Name, nil)
			request.SetPathValue("vmcp_id", vmcp.Name)
			recorder = httptest.NewRecorder()
			if err := NewVMCPHandler(nil, "", "").Get(api.Context{
				ResponseWriter: recorder,
				Request:        request,
				Storage:        storage,
				User:           tt.user,
			}); err != nil {
				t.Fatalf("Get() error = %v", err)
			}
			var got types.VMCP
			if err := json.NewDecoder(recorder.Body).Decode(&got); err != nil {
				t.Fatalf("decode get: %v", err)
			}
			check(got)
		})
	}
}

func TestVMCPInstanceSelectionValidation(t *testing.T) {
	for _, method := range []string{http.MethodPost, http.MethodPut} {
		for _, selection := range []map[string]types.VMCPComponentSet{nil, {}, {"everything": {AllowedTools: []string{"echo"}}}, {"everything": {AllowedTools: []string{"forbidden"}}}} {
			t.Run(fmt.Sprintf("%s/%v", method, selection), func(t *testing.T) {
				vmcp := &v1.VMCP{Name: "vmcp1test", Namespace: system.DefaultNamespace, Spec: v1.VMCPSpec{Manifest: types.VMCPManifest{
					Components: []types.VMCPComponent{{ID: "everything", Name: "everything"}},
					Profiles:   []types.VMCPProfile{{Subjects: []types.Subject{{Type: types.SubjectTypeGroup, ID: "team"}}, Permissions: types.VMCPProfilePermissions{AllowedComponents: map[string]types.VMCPComponentSet{"everything": {AllowedTools: []string{"echo"}}}}}},
				}}}
				instance := &v1.VMCPInstance{Name: "vmcpi1test", Namespace: system.DefaultNamespace, Spec: v1.VMCPInstanceSpec{
					UserID:   "1",
					Manifest: types.VMCPInstanceManifest{VMCPID: vmcp.Name},
				}}
				storage := newVMCPTestStorage(vmcp)
				if method == http.MethodPut {
					if err := storage.Create(t.Context(), instance); err != nil {
						t.Fatal(err)
					}
				}
				body, err := json.Marshal(types.VMCPInstanceManifest{VMCPID: vmcp.Name, ComponentSet: selection})
				if err != nil {
					t.Fatal(err)
				}
				req := httptest.NewRequest(method, "/api/vmcp-instances", bytes.NewReader(body))
				req.SetPathValue("vmcp_instance_id", instance.Name)
				ctx := api.Context{
					ResponseWriter: httptest.NewRecorder(),
					Request:        req,
					Storage:        storage,
					User:           principaltest.AsUser(&user.DefaultInfo{UID: "1", Extra: map[string][]string{"auth_provider_groups": {"team"}}}),
				}
				if method == http.MethodPost {
					err = NewVMCPInstanceHandler().Create(ctx)
				} else {
					err = NewVMCPInstanceHandler().Update(ctx)
				}
				rejected := len(selection["everything"].AllowedTools) > 0 && selection["everything"].AllowedTools[0] == "forbidden"
				if (err != nil) != rejected {
					t.Fatalf("selection %v: error = %v", selection, err)
				}
			})
		}
	}
}

func TestVMCPInstanceCreateIsIdempotentPerUserAndVMCP(t *testing.T) {
	vmcp := &v1.VMCP{
		Name:      "vmcp-shared",
		Namespace: system.DefaultNamespace,
		Spec: v1.VMCPSpec{Manifest: types.VMCPManifest{Profiles: []types.VMCPProfile{{
			Name:        "default",
			Subjects:    []types.Subject{{Type: types.SubjectTypeSelector, ID: "*"}},
			Permissions: types.VMCPProfilePermissions{AllowAllComponents: true},
		}}, Components: []types.VMCPComponent{{ID: "component", Name: "component"}}}},
	}
	storage := newVMCPTestStorage(vmcp)
	handler := NewVMCPInstanceHandler()
	u := principaltest.AsUser(&user.DefaultInfo{Name: "1", UID: "1", Groups: []string{types.GroupAPI}})
	manifest := types.VMCPInstanceManifest{VMCPID: vmcp.Name, ComponentSet: map[string]types.VMCPComponentSet{"component": {AllowedTools: []string{"tool-a"}}}}

	first := callVMCPInstanceCreate(t, storage, handler, manifest, u)
	second := callVMCPInstanceCreate(t, storage, handler, manifest, u)
	if first.ID != second.ID {
		t.Fatalf("idempotent create returned IDs %q and %q", first.ID, second.ID)
	}
	if !strings.HasPrefix(first.ID, system.VMCPInstancePrefix) {
		t.Fatalf("VMCP instance ID = %q, want prefix %q", first.ID, system.VMCPInstancePrefix)
	}

	var list v1.VMCPInstanceList
	if err := storage.List(t.Context(), &list); err != nil {
		t.Fatalf("list instances: %v", err)
	}
	if len(list.Items) != 1 {
		t.Fatalf("instance count = %d, want 1", len(list.Items))
	}
	if !slices.Equal(list.Items[0].Finalizers, []string{v1.VMCPInstanceFinalizer}) {
		t.Fatalf("missing instance credential cleanup finalizer: %v", list.Items[0].Finalizers)
	}
}

func TestVMCPInstanceListHidesInstanceAfterProfileAccessLoss(t *testing.T) {
	vmcp := &v1.VMCP{
		Name:      "vmcp-shared",
		Namespace: system.DefaultNamespace,
		Spec: v1.VMCPSpec{Manifest: types.VMCPManifest{Profiles: []types.VMCPProfile{{
			Name:     "someone-else",
			Subjects: []types.Subject{{Type: types.SubjectTypeUser, ID: "other"}},
		}}}},
	}
	instance := &v1.VMCPInstance{
		Name:      "vmcpi-user-1",
		Namespace: system.DefaultNamespace,
		Spec: v1.VMCPInstanceSpec{
			UserID:   "user-1",
			Manifest: types.VMCPInstanceManifest{VMCPID: vmcp.Name},
		},
	}
	storage := newVMCPTestStorage(vmcp, instance)
	request := httptest.NewRequest(http.MethodGet, "/api/vmcp-instances", nil)
	recorder := httptest.NewRecorder()
	err := NewVMCPInstanceHandler().List(api.Context{
		ResponseWriter: recorder,
		Request:        request,
		Storage:        storage,
		User:           principaltest.AsUser(&user.DefaultInfo{Name: "user-1", UID: "user-1", Groups: []string{types.GroupAPI}}),
	})
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	var response types.VMCPInstanceList
	if err := json.NewDecoder(recorder.Body).Decode(&response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(response.Items) != 0 {
		t.Fatalf("instances = %#v, want no instances after profile access loss", response.Items)
	}
}

func TestVMCPInstanceConfigureStoresOnlyUserAllowedConfiguration(t *testing.T) {
	vmcp := &v1.VMCP{
		Name:      "vmcp-shared",
		Namespace: system.DefaultNamespace,
		Spec: v1.VMCPSpec{Manifest: types.VMCPManifest{
			Components: []types.VMCPComponent{{
				ID:   "component-id",
				Name: "component",
				Configuration: []types.VMCPConfigurationPolicy{
					{Key: "STATIC", Policy: types.VMCPConfigurationPolicyFixed},
					{Key: "HEADER", Policy: types.VMCPConfigurationPolicyUserAllowed},
				},
			}},
			Profiles: []types.VMCPProfile{{
				Name: "default", Subjects: []types.Subject{{Type: types.SubjectTypeSelector, ID: "*"}}, Permissions: types.VMCPProfilePermissions{AllowAllComponents: true},
			}},
		}},
	}
	instance := &v1.VMCPInstance{
		Name:      "vmcpi-user-1",
		Namespace: system.DefaultNamespace,
		Spec: v1.VMCPInstanceSpec{
			UserID:   "user-1",
			Manifest: types.VMCPInstanceManifest{VMCPID: vmcp.Name},
		},
	}
	storage := newVMCPTestStorage(vmcp, instance)
	gatewayClient := newHandlerTestGateway(t)
	body, err := json.Marshal(types.VMCPConfiguration{Components: map[string]map[string]string{
		"component-id": {"HEADER": "user-secret"},
	}})
	if err != nil {
		t.Fatalf("marshal configuration: %v", err)
	}
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost,
		"/api/vmcp-instances/"+instance.Name+"/configure", bytes.NewReader(body))
	request.SetPathValue("vmcp_instance_id", instance.Name)
	err = NewVMCPInstanceHandler().Configure(api.Context{
		ResponseWriter: recorder,
		Request:        request,
		Storage:        storage,
		GatewayClient:  gatewayClient,
		User:           principaltest.AsUser(&user.DefaultInfo{Name: "user-1", UID: "user-1", Groups: []string{types.GroupAPI}}),
	})
	if err != nil {
		t.Fatalf("Configure() error = %v", err)
	}
	credential, err := gatewayClient.RevealCredential(t.Context(),
		[]string{vmcpconfig.InstanceConfigurationCredentialContext(instance.Name)},
		vmcpconfig.ConfigurationCredentialName(),
	)
	if err != nil {
		t.Fatalf("reveal instance configuration: %v", err)
	}
	wantKey := vmcpconfig.ConfigurationKey("component-id", "HEADER")
	if len(credential.Secrets) != 1 || credential.Secrets[wantKey] != "user-secret" {
		t.Fatalf("instance configuration = %v, want %s=user-secret", credential.Secrets, wantKey)
	}
	var updatedInstance v1.VMCPInstance
	if err := storage.Get(t.Context(), kclient.ObjectKeyFromObject(instance), &updatedInstance); err != nil {
		t.Fatalf("get updated VMCP instance: %v", err)
	}
	if got, want := updatedInstance.Annotations[v1.VMCPInstanceConfigurationSyncAnnotation], utils.Digest(credential.Secrets); got != want {
		t.Fatalf("configuration sync annotation = %q, want %q", got, want)
	}
}

func TestVMCPInstanceConfigureRejectsFixedConfiguration(t *testing.T) {
	manifest := testVMCPManifest()
	manifest.Components[0].ID = "component-id"
	manifest.Components[0].Configuration = []types.VMCPConfigurationPolicy{{
		Key: "STATIC", Policy: types.VMCPConfigurationPolicyFixed,
	}}
	vmcp := &v1.VMCP{Name: "vmcp-shared", Namespace: system.DefaultNamespace, Spec: v1.VMCPSpec{Manifest: manifest}}
	instance := &v1.VMCPInstance{
		Name: "vmcpi-user-1", Namespace: system.DefaultNamespace,
		Spec: v1.VMCPInstanceSpec{UserID: "user-1", Manifest: types.VMCPInstanceManifest{VMCPID: vmcp.Name}},
	}
	body, err := json.Marshal(types.VMCPConfiguration{Components: map[string]map[string]string{
		"component-id": {"STATIC": "override"},
	}})
	if err != nil {
		t.Fatalf("marshal configuration: %v", err)
	}
	request := httptest.NewRequest(http.MethodPost,
		"/api/vmcp-instances/"+instance.Name+"/configure", bytes.NewReader(body))
	request.SetPathValue("vmcp_instance_id", instance.Name)
	err = NewVMCPInstanceHandler().Configure(api.Context{
		ResponseWriter: httptest.NewRecorder(),
		Request:        request,
		Storage:        newVMCPTestStorage(vmcp, instance),
		GatewayClient:  newHandlerTestGateway(t),
		User:           principaltest.AsUser(&user.DefaultInfo{Name: "user-1", UID: "user-1", Groups: []string{types.GroupAPI}}),
	})
	if err == nil {
		t.Fatal("Configure() accepted fixed configuration")
	}
}

func newVMCPTestStorage(objects ...kclient.Object) *vmcpTestStorage {
	return &vmcpTestStorage{WithWatch: clientfake.NewClientBuilder().
		WithScheme(storagescheme.Scheme).
		WithObjects(objects...).
		WithIndex(&v1.VMCPInstance{}, "spec.userID", func(object kclient.Object) []string {
			return []string{object.(*v1.VMCPInstance).Spec.UserID}
		}).
		WithIndex(&v1.MCPServerCatalogEntry{}, "spec.mcpCatalogName", func(object kclient.Object) []string {
			return []string{object.(*v1.MCPServerCatalogEntry).Spec.MCPCatalogName}
		}).
		WithIndex(&v1.VMCPInstance{}, "spec.manifest.vmcpID", func(object kclient.Object) []string {
			return []string{object.(*v1.VMCPInstance).Spec.Manifest.VMCPID}
		}).
		Build()}
}

func callVMCPCreate(t *testing.T, storage *vmcpTestStorage, gatewayClient *gateway.Client, handler *VMCPHandler, manifest types.VMCPManifest, u user.Info, query ...string) types.VMCP {
	t.Helper()
	body, err := json.Marshal(manifest)
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	recorder := httptest.NewRecorder()
	err = handler.Create(api.Context{
		ResponseWriter: recorder,
		Request:        httptest.NewRequest(http.MethodPost, "/api/vmcps"+strings.Join(query, ""), bytes.NewReader(body)),
		Storage:        storage,
		GatewayClient:  gatewayClient,
		User:           u,
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	var response types.VMCP
	if err := json.NewDecoder(recorder.Body).Decode(&response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	return response
}

func callVMCPInstanceCreate(t *testing.T, storage *vmcpTestStorage, handler *VMCPInstanceHandler, manifest types.VMCPInstanceManifest, u user.Info) types.VMCPInstance {
	t.Helper()
	body, err := json.Marshal(manifest)
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	recorder := httptest.NewRecorder()
	err = handler.Create(api.Context{
		ResponseWriter: recorder,
		Request:        httptest.NewRequest(http.MethodPost, "/api/vmcp-instances", bytes.NewReader(body)),
		Storage:        storage,
		User:           u,
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	var response types.VMCPInstance
	if err := json.NewDecoder(recorder.Body).Decode(&response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	return response
}

func testVMCPManifest() types.VMCPManifest {
	return types.VMCPManifest{
		DisplayName: "Example",
		Components: []types.VMCPComponent{{
			Name:                    "component",
			MCPCatalogID:            "catalog",
			MCPServerCatalogEntryID: "entry",
		}},
		Profiles: []types.VMCPProfile{},
	}
}

func vmcpCatalogEntryForTest(id string) *v1.MCPServerCatalogEntry {
	return &v1.MCPServerCatalogEntry{
		Name: id, Namespace: system.DefaultNamespace,
		Spec: v1.MCPServerCatalogEntrySpec{
			MCPCatalogName:   "catalog",
			Manifest:         types.MCPServerCatalogEntryManifest{Name: "Stored " + id, Runtime: types.RuntimeRemote},
			UnsupportedTools: []string{"unsupported"},
		},
	}
}

func TestLoadComponentSnapshotsRejectsNewServerWithoutStaticOAuth(t *testing.T) {
	entry := vmcpCatalogEntryForTest("entry")
	entry.Spec.Manifest.RemoteConfig = &types.RemoteCatalogConfig{FixedURL: "https://example.com/mcp", StaticOAuthRequired: true}
	for _, tt := range []struct {
		name               string
		configured         bool
		existing           bool
		rejectUnconfigured bool
		wantError          bool
	}{
		{
			name:               "new server missing OAuth",
			rejectUnconfigured: true,
			wantError:          true,
		},
		{
			name:               "new server configured",
			configured:         true,
			rejectUnconfigured: true,
		},
		{
			name:               "existing server remains editable",
			existing:           true,
			rejectUnconfigured: true,
		},
		{
			name:               "snapshot refresh remains available",
			rejectUnconfigured: false,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			current := entry.DeepCopy()
			current.Status.OAuthCredentialConfigured = tt.configured
			storage := newVMCPTestStorage(current)
			manifest := testVMCPManifest()
			manifest.Components[0].ID = "component"
			var existing []types.VMCPComponent
			if tt.existing {
				existing = []types.VMCPComponent{{ID: "component", MCPServerCatalogEntryID: entry.Name}}
			}
			err := vmcpHandlerForTest(t, storage).loadComponentSnapshots(api.Context{
				Request: httptest.NewRequest(http.MethodPost, "/api/vmcps", nil),
				Storage: storage,
				User:    principaltest.AsUser(&user.DefaultInfo{UID: "user-1", Groups: []string{types.GroupAdmin}}),
			}, &manifest, "", existing, tt.rejectUnconfigured, nil)
			if tt.wantError {
				require.ErrorContains(t, err, `MCP server "Stored entry" requires administrator OAuth configuration before it can be added to a vMCP`)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestVMCPCreateRejectsUnconfiguredStaticOAuthServer(t *testing.T) {
	entry := vmcpCatalogEntryForTest("entry")
	entry.Spec.Manifest.RemoteConfig = &types.RemoteCatalogConfig{FixedURL: "https://example.com/mcp", StaticOAuthRequired: true}
	storage := newVMCPTestStorage(entry)
	manifest := testVMCPManifest()
	body, err := json.Marshal(manifest)
	require.NoError(t, err)

	err = vmcpHandlerForTest(t, storage).Create(api.Context{
		Request:        httptest.NewRequest(http.MethodPost, "/api/vmcps", bytes.NewReader(body)),
		ResponseWriter: httptest.NewRecorder(),
		Storage:        storage,
		User:           principaltest.AsUser(&user.DefaultInfo{UID: "user-1", Groups: []string{types.GroupAdmin}}),
	})
	require.ErrorContains(t, err, "requires administrator OAuth configuration")
	var vmcps v1.VMCPList
	require.NoError(t, storage.List(t.Context(), &vmcps))
	require.Empty(t, vmcps.Items)
}

func vmcpHandlerForTest(t *testing.T, storage kclient.Client) *VMCPHandler {
	t.Helper()
	indexer := gocache.NewIndexer(gocache.MetaNamespaceKeyFunc, gocache.Indexers{
		"selectors":           func(any) ([]string, error) { return []string{"*"}, nil },
		"catalog-entry-names": func(any) ([]string, error) { return nil, nil },
	})
	if err := indexer.Add(&v1.AccessControlRule{
		Name: "allow", Namespace: system.DefaultNamespace,
		Spec: v1.AccessControlRuleSpec{
			MCPCatalogID: "catalog",
			Manifest: types.AccessControlRuleManifest{
				Subjects: []types.Subject{{Type: types.SubjectTypeUser, ID: "user-1"}},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	return NewVMCPHandler(accesscontrolrule.NewAccessControlRuleHelper(indexer, storage), "", "")
}

func TestVMCPComponentSnapshots(t *testing.T) {
	entry := vmcpCatalogEntryForTest("entry")
	entry.Spec.Manifest.RemoteConfig = &types.RemoteCatalogConfig{StaticOAuthRequired: true, FixedURL: "https://example.com/mcp"}
	entry.Status.OAuthCredentialConfigured = true
	entry.Spec.Manifest.Config = []types.MCPConfig{
		{Key: "STATIC", Static: true, Usage: types.Env},
		{Key: "BOUND", SecretBinding: &types.MCPSecretBinding{Name: "config", Key: "token"}, Usage: types.Env},
	}
	storage := newVMCPTestStorage(entry)
	handler := vmcpHandlerForTest(t, storage)
	gatewayClient := newHandlerTestGateway(t)
	u := principaltest.AsUser(&user.DefaultInfo{UID: "user-1"})
	manifest := testVMCPManifest()
	manifest.Components[0].MCPCatalogID = "forged-catalog"
	manifest.Components[0].CatalogEntry.Manifest.Name = "forged-snapshot"
	manifest.Components[0].SourceDigest = "forged-digest"
	manifest.Components[0].OAuthCredentialID = "forged-credential"
	manifest.Components[0].Configuration = []types.VMCPConfigurationPolicy{
		{Key: "STATIC", Policy: types.VMCPConfigurationPolicyFixed, Value: "override"},
		{Key: "BOUND", Policy: types.VMCPConfigurationPolicyUserAllowed},
	}
	created := callVMCPCreate(t, storage, gatewayClient, handler, manifest, u)
	component := created.Components[0]
	if len(component.Configuration) != 0 || !component.CatalogEntry.Manifest.Config[0].Static {
		t.Fatalf("catalog static configuration was overridden: %#v", component)
	}
	if component.OAuthCredentialID != system.MCPOAuthCredentialName(entry.Name) {
		t.Fatalf("incorrect OAuth reference: %q", component.OAuthCredentialID)
	}
	if component.MCPCatalogID != "catalog" || component.CatalogEntry.Manifest.Name != entry.Spec.Manifest.Name ||
		component.SourceDigest != utils.Digest(component.CatalogEntry) || len(component.CatalogEntry.UnsupportedTools) != 1 {
		t.Fatalf("snapshot was not loaded from storage: %#v", component)
	}

	entry.Spec.Manifest.Name = "Updated source"
	entry.Spec.Manifest.RemoteConfig.StaticOAuthRequired = false
	if err := storage.Update(t.Context(), entry); err != nil {
		t.Fatal(err)
	}
	// An update needs only the entry ID and the stable component identity, not a snapshot or catalog ID.
	manifest.Components[0] = types.VMCPComponent{
		ID: component.ID, MCPServerCatalogEntryID: entry.Name,
		Configuration: []types.VMCPConfigurationPolicy{
			{Key: "STATIC", Policy: types.VMCPConfigurationPolicyUserAllowed},
			{Key: "BOUND", Policy: types.VMCPConfigurationPolicyFixed, Value: "override"},
		},
	}
	body, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPut, "/api/vmcps/"+created.ID, bytes.NewReader(body))
	request.SetPathValue("vmcp_id", created.ID)
	if err := handler.Update(api.Context{
		ResponseWriter: httptest.NewRecorder(),
		Request:        request,
		Storage:        storage,
		GatewayClient:  gatewayClient,
		User:           u,
	}); err != nil {
		t.Fatal(err)
	}
	var stored v1.VMCP
	if err := storage.Get(t.Context(), kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: created.ID}, &stored); err != nil {
		t.Fatal(err)
	}
	updated := stored.Spec.Manifest.Components[0]
	if len(updated.Configuration) != 0 || !updated.CatalogEntry.Manifest.Config[0].Static {
		t.Fatalf("catalog static configuration was overridden during update: %#v", updated)
	}
	if updated.SourceDigest != component.SourceDigest || updated.CatalogEntry.Manifest.Name != component.CatalogEntry.Manifest.Name || updated.OAuthCredentialID != component.OAuthCredentialID {
		t.Fatalf("ordinary update refreshed the snapshot: %#v", updated)
	}
	request = httptest.NewRequest(http.MethodPost, "/api/vmcps/"+created.ID+"/trigger-update", nil)
	request.SetPathValue("vmcp_id", created.ID)
	if err := handler.TriggerUpdate(api.Context{
		ResponseWriter: httptest.NewRecorder(),
		Request:        request,
		Storage:        storage,
		User:           u,
	}); err != nil {
		t.Fatal(err)
	}
	if err := storage.Get(t.Context(), kclient.ObjectKeyFromObject(&stored), &stored); err != nil {
		t.Fatal(err)
	}
	updated = stored.Spec.Manifest.Components[0]
	if updated.OAuthCredentialID != "" {
		t.Fatal("non-static component retained an OAuth reference")
	}
	if updated.CatalogEntry.Manifest.Name != "Updated source" || updated.ID != component.ID || updated.SourceDigest == component.SourceDigest {
		t.Fatalf("update did not resolve the current snapshot: %#v", updated)
	}
	if err := storage.Delete(t.Context(), entry); err != nil {
		t.Fatal(err)
	}
	// Deleted sources remain editable, but cannot be upgraded.
	ctx := api.Context{ResponseWriter: httptest.NewRecorder(), Request: request, Storage: storage, User: u, GatewayClient: gatewayClient}
	if err := handler.TriggerUpdate(ctx); err == nil {
		t.Fatal("upgrade with missing source succeeded")
	}
	request = httptest.NewRequest(http.MethodPut, "/api/vmcps/"+created.ID, bytes.NewReader(body))
	request.SetPathValue("vmcp_id", created.ID)
	ctx.Request = request
	if err := handler.Update(ctx); err != nil {
		t.Fatalf("edit with missing source failed: %v", err)
	}
}

func TestVMCPSnapshotLoadingPrunesDisallowedProfileTools(t *testing.T) {
	for _, tc := range []struct {
		name        string
		tools       []string
		want        []string
		wantError   bool
		noOverrides bool
	}{
		{
			name:        "no overrides preserves profile tools",
			tools:       []string{"disabled", "echo", "unknown"},
			want:        []string{"disabled", "echo", "unknown"},
			noOverrides: true,
		},
		{
			name:  "mixed tools",
			tools: []string{"disabled", "echo", "unknown"},
			want:  []string{"echo"},
		},
		{
			name:  "all removed grants nothing",
			tools: []string{"disabled"},
			want:  []string{},
		},
		{
			name: "all tools",
		},
		{
			name:  "empty tools",
			tools: []string{},
			want:  []string{},
		},
		{
			name:  "wildcard",
			tools: []string{"*", "disabled"},
			want:  []string{"*"},
		},
		{
			name:      "malformed tool remains invalid",
			tools:     []string{""},
			want:      []string{""},
			wantError: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			storage := newVMCPTestStorage(vmcpCatalogEntryForTest("entry"))
			manifest := testVMCPManifest()
			manifest.Components[0].ID = "component"
			manifest.Components[0].ToolOverrides = []types.ToolOverride{
				{Name: "echo", Enabled: true},
				{Name: "disabled", Enabled: false},
			}
			if tc.noOverrides {
				manifest.Components[0].ToolOverrides = nil
			}
			manifest.Profiles = []types.VMCPProfile{{
				Name:     "profile",
				Subjects: []types.Subject{{Type: types.SubjectTypeUser, ID: "user-1"}},
				Permissions: types.VMCPProfilePermissions{
					AllowedComponents: map[string]types.VMCPComponentSet{"component": {AllowedTools: tc.tools}},
				},
			}}
			if err := vmcpHandlerForTest(t, storage).loadComponentSnapshots(api.Context{
				Request: httptest.NewRequest(http.MethodPost, "/api/vmcps", nil),
				Storage: storage,
				User:    principaltest.AsUser(&user.DefaultInfo{UID: "user-1", Groups: []string{types.GroupAdmin}}),
			}, &manifest, "", nil, true, nil); err != nil {
				t.Fatal(err)
			}
			if err := manifest.Validate(); (err != nil) != tc.wantError {
				t.Fatalf("Validate() = %v, want error %v", err, tc.wantError)
			}
			// Check persisted semantics, including empty versus unrestricted grants.
			data, err := json.Marshal(manifest)
			if err != nil {
				t.Fatal(err)
			}
			var decoded types.VMCPManifest
			if err := json.Unmarshal(data, &decoded); err != nil {
				t.Fatal(err)
			}
			if got := decoded.Profiles[0].Permissions.AllowedComponents["component"].AllowedTools; !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("profile tools = %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestVMCPRemovalPrunesProfileComponents(t *testing.T) {
	storage := newVMCPTestStorage(vmcpCatalogEntryForTest("entry"))
	handler := vmcpHandlerForTest(t, storage)
	gatewayClient := newHandlerTestGateway(t)
	u := principaltest.AsUser(&user.DefaultInfo{UID: "user-1", Groups: []string{types.GroupAdmin}})
	manifest := testVMCPManifest()
	second := manifest.Components[0]
	second.Name = "second"
	manifest.Components = append(manifest.Components, second)
	created := callVMCPCreate(t, storage, gatewayClient, handler, manifest, u)
	manifest = created.VMCPManifest
	removedID, keptID := manifest.Components[0].ID, manifest.Components[1].ID
	manifest.Components = manifest.Components[1:]
	manifest.Profiles = []types.VMCPProfile{
		{Name: "explicit", Subjects: []types.Subject{{Type: types.SubjectTypeUser, ID: "user-1"}}, Permissions: types.VMCPProfilePermissions{AllowedComponents: map[string]types.VMCPComponentSet{removedID: {AllowedTools: []string{"echo"}}, keptID: {AllowedTools: []string{"*"}}}}},
		{Name: "all", Subjects: []types.Subject{{Type: types.SubjectTypeUser, ID: "user-1"}}, Permissions: types.VMCPProfilePermissions{AllowAllComponents: true, AllowedComponents: map[string]types.VMCPComponentSet{removedID: {AllowedTools: []string{"*"}}}}},
	}
	body, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPut, "/api/vmcps/"+created.ID, bytes.NewReader(body))
	request.SetPathValue("vmcp_id", created.ID)
	if err := handler.Update(api.Context{ResponseWriter: httptest.NewRecorder(), Request: request, Storage: storage, GatewayClient: gatewayClient, User: u}); err != nil {
		t.Fatal(err)
	}
	var stored v1.VMCP
	if err := storage.Get(t.Context(), kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: created.ID}, &stored); err != nil {
		t.Fatal(err)
	}
	require.Len(t, stored.Spec.Manifest.Profiles, len(manifest.Profiles))
	for i := range manifest.Profiles {
		delete(manifest.Profiles[i].Permissions.AllowedComponents, removedID)
		if len(manifest.Profiles[i].Permissions.AllowedComponents) == 0 {
			manifest.Profiles[i].Permissions.AllowedComponents = nil // Empty grants are omitted in storage JSON.
		}
		// Profiles sent without IDs are new, so the update assigns them.
		require.NotEmpty(t, stored.Spec.Manifest.Profiles[i].ID)
		manifest.Profiles[i].ID = stored.Spec.Manifest.Profiles[i].ID
	}
	if !reflect.DeepEqual(stored.Spec.Manifest.Profiles, manifest.Profiles) {
		t.Fatalf("profiles = %#v, want %#v", stored.Spec.Manifest.Profiles, manifest.Profiles)
	}
}

func TestVMCPTriggerUpdateValidatesAllComponentsBeforeSaving(t *testing.T) {
	for _, missing := range []bool{false, true} {
		t.Run(fmt.Sprintf("missing=%t", missing), func(t *testing.T) {
			first, second := vmcpCatalogEntryForTest("entry"), vmcpCatalogEntryForTest("second")
			first.Spec.Manifest.RemoteConfig = &types.RemoteCatalogConfig{FixedURL: "https://example.com/mcp"}
			second.Spec.Manifest.RemoteConfig = &types.RemoteCatalogConfig{FixedURL: "https://example.com/mcp"}
			storage := newVMCPTestStorage(first, second)
			handler := vmcpHandlerForTest(t, storage)
			u := principaltest.AsUser(&user.DefaultInfo{UID: "user-1"})
			manifest := testVMCPManifest()
			manifest.Components = append(manifest.Components, types.VMCPComponent{Name: "second", MCPServerCatalogEntryID: second.Name})
			created := callVMCPCreate(t, storage, newHandlerTestGateway(t), handler, manifest, u)
			first.Spec.Manifest.Name = "new snapshot"
			if err := storage.Update(t.Context(), first); err != nil {
				t.Fatal(err)
			}
			if missing {
				if err := storage.Delete(t.Context(), second); err != nil {
					t.Fatal(err)
				}
			} else {
				second.Spec.Manifest.Runtime = types.RuntimeNPX
				if err := storage.Update(t.Context(), second); err != nil {
					t.Fatal(err)
				}
			}
			request := httptest.NewRequest(http.MethodPost, "/api/vmcps/"+created.ID+"/trigger-update", nil)
			request.SetPathValue("vmcp_id", created.ID)
			if err := handler.TriggerUpdate(api.Context{
				ResponseWriter: httptest.NewRecorder(),
				Request:        request,
				Storage:        storage,
				User:           u,
			}); err == nil {
				t.Fatal("invalid upgrade succeeded")
			}
			var stored v1.VMCP
			if err := storage.Get(t.Context(), kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: created.ID}, &stored); err != nil {
				t.Fatal(err)
			}
			if utils.Digest(stored.Spec.Manifest) != utils.Digest(created.VMCPManifest) {
				t.Fatal("failed upgrade changed stored snapshots or policy")
			}
		})
	}
}

func TestVMCPComponentAccess(t *testing.T) {
	for _, tc := range []struct {
		name      string
		personal  bool
		catalog   string
		workspace bool
		missing   bool
		allowed   bool
	}{
		{
			name:     "accessible catalog",
			personal: true,
			catalog:  "catalog",
			allowed:  true,
		},
		{
			name:     "denied second component",
			personal: true,
			catalog:  "private",
		},
		{
			name:    "shared does not require catalog grant",
			catalog: "private",
			allowed: true,
		},
		{
			name:      "own workspace",
			personal:  true,
			workspace: true,
			allowed:   true,
		},
		{
			name:     "missing source",
			personal: true,
			missing:  true,
		},
	} {
		for _, update := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/update=%t", tc.name, update), func(t *testing.T) {
				first, second := vmcpCatalogEntryForTest("entry"), vmcpCatalogEntryForTest("second")
				second.Spec.MCPCatalogName = tc.catalog
				workspace := &v1.PowerUserWorkspace{
					Name: "workspace", Namespace: system.DefaultNamespace,
					Spec: v1.PowerUserWorkspaceSpec{UserID: "user-1"},
				}
				if tc.workspace {
					second.Spec.PowerUserWorkspaceID = workspace.Name
				}
				storage := newVMCPTestStorage(first, second, workspace)
				if tc.missing {
					if err := storage.Delete(t.Context(), second); err != nil {
						t.Fatal(err)
					}
				}
				handler := vmcpHandlerForTest(t, storage)
				manifest := testVMCPManifest()
				manifest.Components = append(manifest.Components, types.VMCPComponent{
					MCPServerCatalogEntryID: second.Name,
					MCPCatalogID:            "catalog", // Must not grant access to an entry in a different scope.
				})
				u := principaltest.AsUser(&user.DefaultInfo{UID: "user-1"})
				if !tc.personal {
					u.Groups = []string{types.GroupAdmin}
				}
				body, err := json.Marshal(manifest)
				if err != nil {
					t.Fatal(err)
				}
				ctx := api.Context{
					ResponseWriter: httptest.NewRecorder(),
					Request:        httptest.NewRequest(http.MethodPost, "/api/vmcps", bytes.NewReader(body)),
					Storage:        storage,
					GatewayClient:  newHandlerTestGateway(t),
					User:           u,
				}
				if update {
					vmcp := &v1.VMCP{Name: "vmcp-existing", Namespace: system.DefaultNamespace}
					if tc.personal {
						vmcp.Spec.UserID = u.UID
					}
					if err := storage.Create(t.Context(), vmcp); err != nil {
						t.Fatal(err)
					}
					ctx.SetPathValue("vmcp_id", vmcp.Name)
					err = handler.Update(ctx)
				} else {
					err = handler.Create(ctx)
				}
				if (err == nil) != tc.allowed {
					t.Fatalf("error = %v, want allowed=%t", err, tc.allowed)
				}
				if !tc.allowed {
					if !tc.missing && !strings.Contains(err.Error(), "access denied") {
						t.Fatalf("expected access denial, got %v", err)
					}
					var list v1.VMCPList
					if err := storage.List(t.Context(), &list); err != nil {
						t.Fatal(err)
					}
					if update {
						if len(list.Items) != 1 || len(list.Items[0].Spec.Manifest.Components) != 0 {
							t.Fatal("rejected update changed the VMCP")
						}
					} else if len(list.Items) != 0 {
						t.Fatal("rejected create persisted a VMCP")
					}
				}
			})
		}
	}
}

func TestVMCPHandlerCreateRefusesProfilesForMissingSCIMGroups(t *testing.T) {
	storage := newVMCPTestStorage(vmcpCatalogEntryForTest("entry"))
	gatewayClient := newHandlerTestGateway(t)
	if _, _, err := gatewayClient.CreateSCIMConnection(t.Context(), gateway.CreateSCIMConnectionOptions{
		AuthProviderNamespace: system.DefaultNamespace,
		AuthProviderName:      "okta-auth-provider",
		GroupIDPrefix:         "okta/",
		Origin:                gatewaytypes.SCIMConnectionOriginSCIMFirst,
	}); err != nil {
		t.Fatal(err)
	}
	handler := vmcpHandlerForTest(t, storage)
	manifest := testVMCPManifest()
	manifest.Profiles = []types.VMCPProfile{{
		Name: "team",
		Subjects: []types.Subject{{
			Type: types.SubjectTypeGroup,
			ID:   "okta/00g-missing",
		}},
		Permissions: types.VMCPProfilePermissions{
			AllowAllComponents: true,
		},
	}}
	body, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}

	err = handler.Create(api.Context{
		ResponseWriter: httptest.NewRecorder(),
		Request:        httptest.NewRequest(http.MethodPost, "/api/vmcps", bytes.NewReader(body)),
		Storage:        storage,
		GatewayClient:  gatewayClient,
		User:           principaltest.AsUser(&user.DefaultInfo{Name: "admin", UID: "admin", Groups: []string{types.GroupAdmin}}),
	})
	if err == nil || !strings.Contains(err.Error(), "okta/00g-missing") || !strings.Contains(err.Error(), "push the group") {
		t.Fatalf("Create() error = %v, want a refusal of the missing group", err)
	}
	var vmcps v1.VMCPList
	if err := storage.List(t.Context(), &vmcps); err != nil {
		t.Fatal(err)
	}
	if len(vmcps.Items) != 0 {
		t.Fatalf("a refused vMCP was saved: %+v", vmcps.Items)
	}
}

func TestVMCPTriggerUpdateReleasesOutdatedConnectionSnapshots(t *testing.T) {
	entry := vmcpCatalogEntryForTest("entry")
	entry.Spec.Manifest.RemoteConfig = &types.RemoteCatalogConfig{FixedURL: "https://example.com/v2"}
	storage := newVMCPTestStorage(entry)
	handler := vmcpHandlerForTest(t, storage)
	u := principaltest.AsUser(&user.DefaultInfo{UID: "user-1"})
	created := callVMCPCreate(t, storage, newHandlerTestGateway(t), handler, testVMCPManifest(), u)
	var parent v1.VMCP
	require.NoError(t, storage.Get(t.Context(), kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: created.ID}, &parent))
	component := parent.Spec.Manifest.Components[0]
	binding := utils.Digest([]any{component, parent.Spec.ComponentStaticConfigurationHashes[component.ID]})

	retained := func(name, vmcpID, digest, url string) *v1.VMCPInstance {
		legacy := *component.DeepCopy()
		legacy.SourceDigest = digest
		legacy.ToolPrefix = "mine_"
		legacy.CatalogEntry.Manifest.RemoteConfig = &types.RemoteCatalogConfig{FixedURL: url}
		return &v1.VMCPInstance{
			Name:      name,
			Namespace: system.DefaultNamespace,
			Spec: v1.VMCPInstanceSpec{
				UserID:           "user-1",
				LegacySlug:       name,
				Manifest:         types.VMCPInstanceManifest{VMCPID: vmcpID},
				LegacyComponents: []types.VMCPComponent{legacy},
			},
		}
	}
	instances := []*v1.VMCPInstance{
		retained("outdated", parent.Name, binding, "https://example.com/v1"),
		retained("current", parent.Name, binding, "https://example.com/v2"),
		retained("released", parent.Name, "retired", "https://example.com/v1"),
		retained("other", "other-vmcp", binding, "https://example.com/v1"),
	}
	for _, instance := range instances {
		require.NoError(t, storage.Create(t.Context(), instance))
	}

	request := httptest.NewRequest(http.MethodPost, "/api/vmcps/"+created.ID+"/trigger-update", nil)
	request.SetPathValue("vmcp_id", created.ID)
	require.NoError(t, handler.TriggerUpdate(api.Context{
		ResponseWriter: httptest.NewRecorder(),
		Request:        request,
		Storage:        storage,
		User:           u,
	}))

	var stored v1.VMCP
	require.NoError(t, storage.Get(t.Context(), kclient.ObjectKeyFromObject(&parent), &stored))
	require.Equal(t, parent.Spec.Manifest, stored.Spec.Manifest, "a current component is unchanged")
	for _, instance := range instances {
		var got v1.VMCPInstance
		require.NoError(t, storage.Get(t.Context(), kclient.ObjectKeyFromObject(instance), &got))
		if instance.Name == "outdated" {
			require.Empty(t, got.Spec.LegacyComponents, "the outdated snapshot is released")
			require.Equal(t, parent.Spec.Manifest.Components, vmcpconfig.ComponentsForInstance(stored, got))
			continue
		}
		require.Equal(t, instance.Spec.LegacyComponents, got.Spec.LegacyComponents, instance.Name)
	}
}

func TestVMCPTriggerUpdatePublishesBeforeReleasingConnectionSnapshots(t *testing.T) {
	entry, second := vmcpCatalogEntryForTest("entry"), vmcpCatalogEntryForTest("second")
	entry.Spec.Manifest.RemoteConfig = &types.RemoteCatalogConfig{FixedURL: "https://example.com/v2"}
	second.Spec.Manifest.RemoteConfig = &types.RemoteCatalogConfig{FixedURL: "https://example.com/mcp"}
	storage := newVMCPTestStorage(entry, second)
	handler := vmcpHandlerForTest(t, storage)
	u := principaltest.AsUser(&user.DefaultInfo{UID: "user-1"})
	manifest := testVMCPManifest()
	manifest.Components = append(manifest.Components, types.VMCPComponent{Name: "second", MCPServerCatalogEntryID: second.Name})
	created := callVMCPCreate(t, storage, newHandlerTestGateway(t), handler, manifest, u)
	var parent v1.VMCP
	require.NoError(t, storage.Get(t.Context(), kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: created.ID}, &parent))
	component := parent.Spec.Manifest.Components[0]
	legacy := *component.DeepCopy()
	legacy.SourceDigest = utils.Digest([]any{component, parent.Spec.ComponentStaticConfigurationHashes[component.ID]})
	legacy.CatalogEntry.Manifest.RemoteConfig = &types.RemoteCatalogConfig{FixedURL: "https://example.com/v1"}
	instance := &v1.VMCPInstance{
		Name:      "outdated",
		Namespace: system.DefaultNamespace,
		Spec: v1.VMCPInstanceSpec{
			UserID:           "user-1",
			LegacySlug:       "outdated",
			Manifest:         types.VMCPInstanceManifest{VMCPID: parent.Name},
			LegacyComponents: []types.VMCPComponent{legacy},
		},
	}
	require.NoError(t, storage.Create(t.Context(), instance))
	second.Spec.Manifest.Name = "Updated second"
	require.NoError(t, storage.Update(t.Context(), second))

	var failRelease, concurrentInstanceWrite, concurrentStatusWrite bool
	bumpParentStatus := func() {
		var current v1.VMCP
		require.NoError(t, storage.Get(t.Context(), kclient.ObjectKeyFromObject(&parent), &current))
		current.Status.Ready = !current.Status.Ready
		require.NoError(t, storage.WithWatch.Update(t.Context(), &current))
	}
	storage.onUpdate = func(object kclient.Object) {
		storage.updateErr = nil
		updated, ok := object.(*v1.VMCPInstance)
		if !ok {
			if concurrentStatusWrite {
				// A controller writes the vMCP's status while the update is loading, so it conflicts once.
				concurrentStatusWrite = false
				bumpParentStatus()
			}
			return
		}
		if failRelease {
			storage.updateErr = errors.New("release failed")
			return
		}
		if concurrentInstanceWrite {
			// Another writer changes the connection, so this write conflicts once.
			concurrentInstanceWrite = false
			var current v1.VMCPInstance
			require.NoError(t, storage.Get(t.Context(), kclient.ObjectKeyFromObject(updated), &current))
			current.Status.Configured = !current.Status.Configured
			require.NoError(t, storage.WithWatch.Update(t.Context(), &current))
		}
		// Drift detection watches connections and writes the vMCP's status.
		bumpParentStatus()
	}
	triggerUpdate := func() error {
		request := httptest.NewRequest(http.MethodPost, "/api/vmcps/"+created.ID+"/trigger-update", nil)
		request.SetPathValue("vmcp_id", created.ID)
		return handler.TriggerUpdate(api.Context{
			ResponseWriter: httptest.NewRecorder(),
			Request:        request,
			Storage:        storage,
			User:           u,
		})
	}

	failRelease = true
	require.Error(t, triggerUpdate())
	var stored v1.VMCP
	require.NoError(t, storage.Get(t.Context(), kclient.ObjectKeyFromObject(&parent), &stored))
	require.Equal(t, "Updated second", stored.Spec.Manifest.Components[1].CatalogEntry.Manifest.Name, "the update is published before snapshots are released")
	require.Equal(t, parent.Spec.Manifest.Components[0], stored.Spec.Manifest.Components[0])
	var got v1.VMCPInstance
	require.NoError(t, storage.Get(t.Context(), kclient.ObjectKeyFromObject(instance), &got))
	require.Len(t, got.Spec.LegacyComponents, 1, "a failed release leaves the snapshot for a retry")

	failRelease, concurrentInstanceWrite, concurrentStatusWrite = false, true, true
	require.NoError(t, triggerUpdate())
	require.NoError(t, storage.Get(t.Context(), kclient.ObjectKeyFromObject(instance), &got))
	require.Empty(t, got.Spec.LegacyComponents, "a retry releases the outdated snapshot")
	require.False(t, concurrentInstanceWrite)
	require.False(t, concurrentStatusWrite)
}

func TestVMCPConnectionURLComponentsUseRequestingUsersEffectiveSnapshots(t *testing.T) {
	vmcp := &v1.VMCP{Name: "vmcp1urls", Namespace: system.DefaultNamespace}
	vmcp.Spec.Manifest.Profiles = []types.VMCPProfile{{
		Name:        "default",
		Subjects:    []types.Subject{{Type: types.SubjectTypeSelector, ID: "*"}},
		Permissions: types.VMCPProfilePermissions{AllowAllComponents: true},
	}}
	component := types.VMCPComponent{ID: "provider"}
	component.CatalogEntry.Manifest.RemoteConfig = &types.RemoteCatalogConfig{Hostname: "gitmcp.io"}
	vmcp.Spec.Manifest.Components = []types.VMCPComponent{component}
	// A migrated connection retains the URL it was deployed with.
	legacy := *component.DeepCopy()
	legacy.SourceDigest = utils.Digest([]any{component, ""})
	legacy.CatalogEntry.Manifest.RemoteConfig.FixedURL = "https://gitmcp.io/docs"
	instance := &v1.VMCPInstance{Name: "vmcpi1urls", Namespace: system.DefaultNamespace}
	instance.Spec.Manifest.VMCPID = vmcp.Name
	instance.Spec.UserID = "301"
	instance.Spec.LegacyComponents = []types.VMCPComponent{legacy}
	for _, tc := range []struct {
		name     string
		userID   string
		disabled bool
		want     []string
	}{
		{
			name:   "retained snapshot has a fixed URL",
			userID: "301",
			want:   []string{},
		},
		{
			name:   "other users supply the URL",
			userID: "302",
			want:   []string{"provider"},
		},
		{
			name:     "disabled components need no URL",
			userID:   "302",
			disabled: true,
			want:     []string{},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			connection := instance.DeepCopy()
			connections := []kclient.Object{vmcp, connection}
			if tc.disabled {
				other := &v1.VMCPInstance{Name: "vmcpi2urls", Namespace: system.DefaultNamespace}
				other.Spec.Manifest.VMCPID = vmcp.Name
				other.Spec.UserID = "302"
				other.Spec.LegacyDisabledComponents = []string{component.ID}
				connections = append(connections, other)
			}
			req := api.Context{
				Request: httptest.NewRequest(http.MethodGet, "/api/vmcps/"+vmcp.Name, nil),
				Storage: newVMCPTestStorage(connections...),
				User:    principaltest.AsUser(&user.DefaultInfo{UID: tc.userID}),
			}
			resolved, err := vmcpconfig.FindInstance(req.Context(), req.Storage, vmcp.Namespace, vmcp.Name, req.User.GetUID())
			if err != nil {
				t.Fatal(err)
			}
			got := convertVMCPForInstance(req, *vmcp, resolved)
			if !reflect.DeepEqual(got.ConnectionURLComponents, tc.want) {
				t.Fatalf("connection URL components = %v, want %v", got.ConnectionURLComponents, tc.want)
			}
		})
	}
}

func TestVMCPCallbackPathsUseRequestingUsersEffectiveSnapshots(t *testing.T) {
	vmcp := &v1.VMCP{Name: "vmcp1paths", Namespace: system.DefaultNamespace}
	vmcp.Spec.Manifest.Profiles = []types.VMCPProfile{{
		Name:        "default",
		Subjects:    []types.Subject{{Type: types.SubjectTypeSelector, ID: "*"}},
		Permissions: types.VMCPProfilePermissions{AllowAllComponents: true},
	}}
	component := types.VMCPComponent{ID: "provider"}
	component.CatalogEntry.Manifest.RemoteConfig = &types.RemoteCatalogConfig{LocalhostCallbackEnabled: true, LocalhostCallbackPath: "/current"}
	vmcp.Spec.Manifest.Components = []types.VMCPComponent{component}
	legacy := *component.DeepCopy()
	legacy.SourceDigest = utils.Digest([]any{component, ""})
	legacy.CatalogEntry.Manifest.RemoteConfig.LocalhostCallbackPath = "/retained"
	instance := &v1.VMCPInstance{Name: "vmcpi1paths", Namespace: system.DefaultNamespace}
	instance.Spec.Manifest.VMCPID = vmcp.Name
	instance.Spec.UserID = "301"
	instance.Spec.LegacyComponents = []types.VMCPComponent{legacy}
	for _, tc := range []struct {
		name     string
		userID   string
		disabled bool
		want     []string
	}{
		{
			name:   "retained callback",
			userID: "301",
			want:   []string{"/retained"},
		},
		{
			name:   "other users do not inherit snapshots",
			userID: "302",
			want:   []string{"/current"},
		},
		{
			name:     "disabled components require no callbacks",
			userID:   "301",
			disabled: true,
			want:     []string{},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			connection := instance.DeepCopy()
			if tc.disabled {
				connection.Spec.LegacyDisabledComponents = []string{component.ID}
			}
			req := api.Context{
				Request: httptest.NewRequest(http.MethodGet, "/api/vmcps/"+vmcp.Name, nil),
				Storage: newVMCPTestStorage(vmcp, connection),
				User:    principaltest.AsUser(&user.DefaultInfo{UID: tc.userID}),
			}
			resolved, err := vmcpconfig.FindInstance(req.Context(), req.Storage, vmcp.Namespace, vmcp.Name, req.User.GetUID())
			if err != nil {
				t.Fatal(err)
			}
			got := convertVMCPForInstance(req, *vmcp, resolved)
			if !reflect.DeepEqual(got.LocalhostCallbackPaths, tc.want) {
				t.Fatalf("callback paths = %v, want %v", got.LocalhostCallbackPaths, tc.want)
			}
			if got.Components[0].CatalogEntry.Manifest.RemoteConfig.LocalhostCallbackPath != "/current" {
				t.Fatal("conversion changed the public component snapshot")
			}
		})
	}
}

func TestVMCPHandlerListMinimal(t *testing.T) {
	entry := minimalResponseTestEntry()
	entry.Spec.Manifest.Description = strings.Repeat("Long catalog description. ", 100)
	entry.Spec.Manifest.Config = []types.MCPConfig{{
		Key:   "TOKEN",
		Usage: types.Env,
	}}
	snapshot := types.MCPServerCatalogEntrySnapshot{Manifest: entry.Spec.Manifest}
	vmcp := &v1.VMCP{
		Name:      "vmcp-minimal",
		Namespace: system.DefaultNamespace,
		Spec: v1.VMCPSpec{
			UserID: "owner",
			Manifest: types.VMCPManifest{
				DisplayName: "Development vMCP",
				Description: "Keep the vMCP description",
				Components: []types.VMCPComponent{{
					ID:                      "component",
					Name:                    "Test Entry",
					MCPServerCatalogEntryID: entry.Name,
					CatalogEntry:            snapshot,
					Configuration: []types.VMCPConfigurationPolicy{{
						Key:    "TOKEN",
						Policy: types.VMCPConfigurationPolicyUserAllowed,
					}},
					ToolOverrides: []types.ToolOverride{{
						Name:                "tool",
						OverrideName:        "renamed_tool",
						Description:         strings.Repeat("Tool description. ", 50),
						OverrideDescription: "Override description",
						Enabled:             true,
					}},
				}},
			},
		},
		Status: v1.VMCPStatus{
			Components: []v1.VMCPComponentStatus{{
				Name:               "Test Entry",
				Ready:              true,
				ConnectionSnapshot: &snapshot,
			}},
		},
	}
	hidden := vmcp.DeepCopy()
	hidden.Name = "vmcp-hidden"
	hidden.Spec.UserID = "other"
	storage := newVMCPTestStorage(vmcp, hidden)

	owner := principaltest.AsUser(&user.DefaultInfo{
		Name:   "owner",
		UID:    "owner",
		Groups: []string{types.GroupAPI},
	})
	admin := principaltest.AsUser(&user.DefaultInfo{
		Name:   "admin",
		UID:    "admin",
		Groups: types.RoleAdmin.Groups(),
	})

	for _, tc := range []struct {
		name    string
		query   string
		user    *user.DefaultInfo
		minimal bool
		want    []*v1.VMCP
	}{
		{
			name: "default full response",
			user: owner,
			want: []*v1.VMCP{vmcp},
		},
		{
			name:    "minimal response",
			query:   "?minimal=true",
			user:    owner,
			minimal: true,
			want:    []*v1.VMCP{vmcp},
		},
		{
			name:    "minimal response ignores all for non-admin",
			query:   "?minimal=true&all=true",
			user:    owner,
			minimal: true,
			want:    []*v1.VMCP{vmcp},
		},
		{
			name:    "minimal response with all for admin",
			query:   "?minimal=true&all=true",
			user:    admin,
			minimal: true,
			want:    []*v1.VMCP{hidden, vmcp}, // storage lists by name
		},
		{
			name:  "uppercase flag defaults to full response",
			query: "?minimal=TRUE",
			user:  owner,
			want:  []*v1.VMCP{vmcp},
		},
		{
			name:  "numeric flag defaults to full response",
			query: "?minimal=1",
			user:  owner,
			want:  []*v1.VMCP{vmcp},
		},
		{
			name:  "explicit full response",
			query: "?minimal=false",
			user:  owner,
			want:  []*v1.VMCP{vmcp},
		},
		{
			name:  "invalid flag defaults to full response",
			query: "?minimal=invalid",
			user:  owner,
			want:  []*v1.VMCP{vmcp},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			err := NewVMCPHandler(nil, "", "").List(api.Context{
				ResponseWriter: recorder,
				Request:        httptest.NewRequest(http.MethodGet, "/api/vmcps"+tc.query, nil),
				Storage:        storage,
				User:           tc.user,
			})
			if err != nil {
				t.Fatal(err)
			}
			if recorder.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", recorder.Code)
			}
			var response types.VMCPList
			if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
				t.Fatal(err)
			}

			expectedItems := make([]types.VMCP, 0, len(tc.want))
			fullItems := make([]types.VMCP, 0, len(tc.want))
			for _, obj := range tc.want {
				expected := convertVMCP(vmcpForUser(api.Context{User: tc.user}, *obj))
				expected.LocalhostCallbackPaths = []string{}
				expected.ConnectionURLComponents = []string{}
				fullItems = append(fullItems, convertVMCP(*obj))
				if tc.minimal {
					minimizeVMCP(&expected)
				}
				expectedItems = append(expectedItems, expected)
			}
			if tc.minimal {
				// Check the trimmed shape independently of minimizeVMCP.
				wantManifest := types.MCPServerCatalogEntryManifest{
					Metadata:         entry.Spec.Manifest.Metadata,
					EntryKey:         entry.Spec.Manifest.EntryKey,
					Name:             entry.Spec.Manifest.Name,
					ShortDescription: entry.Spec.Manifest.ShortDescription,
					Icon:             entry.Spec.Manifest.Icon,
					Runtime:          entry.Spec.Manifest.Runtime,
					RemoteConfig:     entry.Spec.Manifest.RemoteConfig,
				}
				wantOverrides := []types.ToolOverride{{
					Name:         "tool",
					OverrideName: "renamed_tool",
					Enabled:      true,
				}}
				for _, item := range response.Items {
					component := item.Components[0]
					if !reflect.DeepEqual(component.CatalogEntry.Manifest, wantManifest) {
						t.Fatalf("component manifest = %#v, want %#v", component.CatalogEntry.Manifest, wantManifest)
					}
					if got := item.Status.Components[0].ConnectionSnapshot; got == nil || !reflect.DeepEqual(got.Manifest, wantManifest) {
						t.Fatalf("connection snapshot = %#v, want manifest %#v", got, wantManifest)
					}
					if !reflect.DeepEqual(component.ToolOverrides, wantOverrides) {
						t.Fatalf("tool overrides = %#v, want %#v", component.ToolOverrides, wantOverrides)
					}
					if len(component.Configuration) != 1 || component.Configuration[0].Policy != types.VMCPConfigurationPolicyUserAllowed {
						t.Fatalf("configuration policies not kept: %#v", component.Configuration)
					}
				}
			}
			// Compare the complete wire response, including configuration and status.
			want, err := json.Marshal(types.VMCPList{Items: expectedItems})
			if err != nil {
				t.Fatal(err)
			}
			var expectedResponse types.VMCPList
			if err := json.Unmarshal(want, &expectedResponse); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(response, expectedResponse) {
				t.Fatalf("response = %s, want %s", recorder.Body.String(), want)
			}
			if tc.minimal {
				full, err := json.Marshal(types.VMCPList{Items: fullItems})
				if err != nil {
					t.Fatal(err)
				}
				if recorder.Body.Len() >= len(full) {
					t.Fatalf("minimal payload (%d) is not smaller than full (%d)", recorder.Body.Len(), len(full))
				}
			}
		})
	}
}

func TestMinimizeVMCPDoesNotMutateSource(t *testing.T) {
	entry := minimalResponseTestEntry()
	entry.Spec.Manifest.Description = "catalog description"
	entry.Spec.Manifest.RepoURL = "https://example.com/repo"
	entry.Spec.Manifest.ToolPreview = []types.MCPServerTool{{Name: "tool"}}
	entry.Spec.Manifest.Config = []types.MCPConfig{{Key: "TOKEN", Usage: types.Env}}
	snapshot := types.MCPServerCatalogEntrySnapshot{Manifest: entry.Spec.Manifest}
	source := v1.VMCP{
		Name:      "vmcp-source",
		Namespace: system.DefaultNamespace,
		Spec: v1.VMCPSpec{
			Manifest: types.VMCPManifest{
				Components: []types.VMCPComponent{{
					ID:           "component",
					CatalogEntry: snapshot,
					ToolOverrides: []types.ToolOverride{{
						Name:        "tool",
						Description: "Tool description",
						Enabled:     true,
					}},
				}},
			},
		},
		Status: v1.VMCPStatus{
			Components: []v1.VMCPComponentStatus{{
				Name:               "component",
				ConnectionSnapshot: &snapshot,
			}},
		},
	}
	original := source.DeepCopy()

	item := convertVMCP(source)
	minimizeVMCP(&item)

	if got := item.Components[0].CatalogEntry.Manifest; got.Description != "" || got.RepoURL != "" || got.ToolPreview != nil {
		t.Fatalf("component manifest not minimized: %#v", got)
	}
	if got := item.Status.Components[0].ConnectionSnapshot.Manifest; got.Description != "" || got.RepoURL != "" || got.ToolPreview != nil {
		t.Fatalf("connection snapshot manifest not minimized: %#v", got)
	}
	if got := item.Components[0].CatalogEntry.Manifest.Config; got != nil {
		t.Fatalf("component config not minimized: %#v", got)
	}
	if got := item.Components[0].ToolOverrides[0].Description; got != "" {
		t.Fatalf("tool override description not minimized: %q", got)
	}
	if !reflect.DeepEqual(source.Spec, original.Spec) || !reflect.DeepEqual(source.Status, original.Status) {
		t.Fatal("minimizeVMCP modified the source vMCP")
	}
}

func TestReleaseOutdatedLegacyComponentsKeepsGoingPastARefusal(t *testing.T) {
	component := types.VMCPComponent{
		ID:   "component",
		Name: "component",
		CatalogEntry: types.MCPServerCatalogEntrySnapshot{
			Manifest: types.MCPServerCatalogEntryManifest{
				Name:    "current",
				Runtime: types.RuntimeNPX,
			},
		},
	}
	legacy := component
	legacy.SourceDigest = utils.Digest([]any{component, ""})
	legacy.CatalogEntry.Manifest.Name = "outdated"
	vmcp := v1.VMCP{
		Name:      "vmcp1",
		Namespace: system.DefaultNamespace,
		Spec: v1.VMCPSpec{
			Manifest: types.VMCPManifest{
				Components: []types.VMCPComponent{component},
			},
		},
	}
	instance := func(name string) *v1.VMCPInstance {
		return &v1.VMCPInstance{
			Name:      name,
			Namespace: system.DefaultNamespace,
			Spec: v1.VMCPInstanceSpec{
				Manifest: types.VMCPInstanceManifest{
					VMCPID: vmcp.Name,
				},
				LegacyComponents: []types.VMCPComponent{legacy},
			},
		}
	}
	storage := newVMCPTestStorage(&vmcp, instance("refused"), instance("released"))
	// Storage refuses releasing the first connection for going past the plan.
	storage.onUpdate = func(obj kclient.Object) {
		storage.updateErr = nil
		if obj.GetName() == "refused" {
			storage.updateErr = &apierrors.StatusError{
				ErrStatus: metav1.Status{
					Code:    http.StatusPaymentRequired,
					Message: "There isn't room on the plan for this.",
				},
			}
		}
	}

	err := releaseOutdatedLegacyComponents(api.Context{
		ResponseWriter: httptest.NewRecorder(),
		Request:        httptest.NewRequest(http.MethodPost, "/api/vmcps/vmcp1/trigger-update", nil),
		Storage:        storage,
	}, vmcp)
	if httpErr, ok := errors.AsType[*types.ErrHTTP](err); !ok || httpErr.Code != http.StatusPaymentRequired ||
		!strings.Contains(httpErr.Message, "There isn't room on the plan for this.") {
		t.Fatalf("releaseOutdatedLegacyComponents() error = %v, want the plan's refusal", err)
	}
	for name, wantLegacy := range map[string]bool{"refused": true, "released": false} {
		var stored v1.VMCPInstance
		if err := storage.Get(t.Context(), kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: name}, &stored); err != nil {
			t.Fatal(err)
		}
		if kept := len(stored.Spec.LegacyComponents) > 0; kept != wantLegacy {
			t.Errorf("%s kept its outdated snapshot = %v, want %v", name, kept, wantLegacy)
		}
	}
}

func (s *tunnelReadFailureStorage) Get(ctx context.Context, key kclient.ObjectKey, obj kclient.Object, opts ...kclient.GetOption) error {
	if _, ok := obj.(*v1.MCPTunnel); ok && s.fail {
		return errors.New("storage unavailable")
	}
	return s.vmcpTestStorage.Get(ctx, key, obj, opts...)
}

// newTunnelAssignmentStorage stores a synced catalog, a tunnel that allows https://1.1.1.1/*, and one Git-managed
// remote entry per fixed URL, each with a current assignment to that tunnel. Entries are named entry0, entry1, ...
func newTunnelAssignmentStorage(t *testing.T, fixedURLs ...string) *tunnelReadFailureStorage {
	t.Helper()
	catalog := &v1.MCPCatalog{Name: "catalog", Namespace: system.DefaultNamespace}
	catalog.SetSources([]string{tunnelTestSource})
	objects := []kclient.Object{catalog, &v1.MCPTunnel{
		Name:      "mt1office",
		Namespace: system.DefaultNamespace,
		Spec: v1.MCPTunnelSpec{
			Manifest: types.MCPTunnelManifest{DisplayName: "Office", AllowedURLs: []string{"https://1.1.1.1/*"}},
		},
	}}
	for i, fixedURL := range fixedURLs {
		entry := vmcpCatalogEntryForTest(fmt.Sprintf("entry%d", i))
		entry.Annotations = map[string]string{v1.CatalogEntryTunnelSourceRevisionAnnotation: catalog.TunnelSourceRevision(tunnelTestSource)}
		entry.Spec.SourceURL = tunnelTestSource
		entry.Spec.Manifest.EntryKey = entry.Name
		entry.Spec.Manifest.RemoteConfig = &types.RemoteCatalogConfig{FixedURL: fixedURL}
		entry.Spec.TunnelAssignment = &v1.CatalogEntryTunnelAssignment{
			SourceURL:   tunnelTestSource,
			EntryKey:    entry.Name,
			TunnelName:  "mt1office",
			ExpectedURL: fixedURL,
		}
		objects = append(objects, entry)
	}
	return &tunnelReadFailureStorage{vmcpTestStorage: newVMCPTestStorage(objects...)}
}

// createTunnelTestVMCP stores a vMCP whose components snapshot each entry without its tunnel, as before the
// assignment was made. Component i uses entry i.
func createTunnelTestVMCP(t *testing.T, storage *tunnelReadFailureStorage, entries int) *v1.VMCP {
	t.Helper()
	manifest := testVMCPManifest()
	manifest.Components = nil
	for i := range entries {
		var entry v1.MCPServerCatalogEntry
		require.NoError(t, storage.Get(t.Context(), kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: fmt.Sprintf("entry%d", i)}, &entry))
		manifest.Components = append(manifest.Components, types.VMCPComponent{
			ID:                      fmt.Sprintf("component%d", i),
			Name:                    fmt.Sprintf("component%d", i),
			MCPCatalogID:            "catalog",
			MCPServerCatalogEntryID: entry.Name,
			CatalogEntry:            types.MCPServerCatalogEntrySnapshot{Manifest: entry.Spec.Manifest},
		})
	}
	vmcp := &v1.VMCP{
		Name:      "vmcp1tunnel",
		Namespace: system.DefaultNamespace,
		Spec:      v1.VMCPSpec{UserID: "user-1", Manifest: manifest},
	}
	require.NoError(t, storage.Create(t.Context(), vmcp))
	return vmcp
}

func triggerTunnelTestVMCPUpdate(t *testing.T, storage *tunnelReadFailureStorage, vmcp *v1.VMCP) (types.VMCPManifest, error) {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/vmcps/"+vmcp.Name+"/trigger-update", nil)
	request.SetPathValue("vmcp_id", vmcp.Name)
	err := vmcpHandlerForTest(t, storage).TriggerUpdate(api.Context{
		ResponseWriter: httptest.NewRecorder(),
		Request:        request,
		Storage:        storage,
		User:           principaltest.AsUser(&user.DefaultInfo{UID: "user-1"}),
	})
	var stored v1.VMCP
	require.NoError(t, storage.Get(t.Context(), kclient.ObjectKeyFromObject(vmcp), &stored))
	return stored.Spec.Manifest, err
}

func TestTriggerUpdateAdoptsTunnelAssignment(t *testing.T) {
	storage := newTunnelAssignmentStorage(t, "https://1.1.1.1/mcp")
	vmcp := createTunnelTestVMCP(t, storage, 1)

	manifest, err := triggerTunnelTestVMCPUpdate(t, storage, vmcp)

	require.NoError(t, err)
	require.Equal(t, "mt1office", manifest.Components[0].CatalogEntry.Manifest.RemoteConfig.TunnelName)
}

// TestTriggerUpdateKeepsTunnelOfRenamedOrRemovedEntry checks a manually managed vMCP that adopted a tunnel assignment
// and still points at the old object after Git renamed or removed its entry, which sync detaches with its assignment
// cleared. Updating keeps the tunnel, from the replacement or, for a removed entry, from the deployed snapshot while the
// tunnel still allows its URL. Clearing the assignment on the replacement is a change the update adopts.
func TestTriggerUpdateKeepsTunnelOfRenamedOrRemovedEntry(t *testing.T) {
	for _, tt := range []struct {
		name            string
		replacement     bool
		clearAssignment bool
		narrowTunnel    bool
		wantTunnel      string
		wantErr         bool
	}{
		{
			name:        "renamed",
			replacement: true,
			wantTunnel:  "mt1office",
		},
		{
			name:       "removed",
			wantTunnel: "mt1office",
		},
		{
			name:            "renamed, then the assignment was cleared",
			replacement:     true,
			clearAssignment: true,
		},
		{
			name:         "removed, then the tunnel stopped allowing the URL",
			narrowTunnel: true,
			wantTunnel:   "mt1office",
			wantErr:      true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			storage := newTunnelAssignmentStorage(t, "https://1.1.1.1/mcp")
			vmcp := createTunnelTestVMCP(t, storage, 1)
			_, err := triggerTunnelTestVMCPUpdate(t, storage, vmcp)
			require.NoError(t, err)

			var old v1.MCPServerCatalogEntry
			require.NoError(t, storage.Get(t.Context(), kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: "entry0"}, &old))
			if tt.replacement {
				replacement := old.DeepCopy()
				replacement.ResourceVersion = ""
				replacement.Name = "entry0renamed"
				replacement.Spec.Manifest.Name = "Renamed"
				if tt.clearAssignment {
					replacement.Spec.TunnelAssignment = nil
				}
				require.NoError(t, storage.Create(t.Context(), replacement))
			}
			old.Spec.Detached = true
			old.Spec.TunnelAssignment = nil
			delete(old.Annotations, v1.CatalogEntryTunnelSourceRevisionAnnotation)
			require.NoError(t, storage.Update(t.Context(), &old))
			if tt.narrowTunnel {
				var tunnel v1.MCPTunnel
				require.NoError(t, storage.Get(t.Context(), kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: "mt1office"}, &tunnel))
				tunnel.Spec.Manifest.AllowedURLs = []string{"https://3.3.3.3/*"}
				require.NoError(t, storage.Update(t.Context(), &tunnel))
			}

			manifest, err := triggerTunnelTestVMCPUpdate(t, storage, vmcp)

			if tt.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tt.wantTunnel, manifest.Components[0].CatalogEntry.Manifest.RemoteConfig.TunnelName)
		})
	}
}

// TestTriggerUpdateKeepsSnapshotOfBlockedComponent checks that a component whose assignment is no longer valid keeps
// serving its previous snapshot while the others are updated.
func TestTriggerUpdateKeepsSnapshotOfBlockedComponent(t *testing.T) {
	storage := newTunnelAssignmentStorage(t, "https://1.1.1.1/mcp", "https://2.2.2.2/mcp")
	vmcp := createTunnelTestVMCP(t, storage, 2)

	manifest, err := triggerTunnelTestVMCPUpdate(t, storage, vmcp)

	require.NoError(t, err)
	require.Equal(t, "mt1office", manifest.Components[0].CatalogEntry.Manifest.RemoteConfig.TunnelName)
	require.Equal(t, vmcp.Spec.Manifest.Components[1], manifest.Components[1])
}

// TestTriggerUpdateFailsWhenEveryComponentIsBlocked checks that an update that can adopt nothing reports why, and
// still releases connections' outdated snapshots so drift detection stops reporting an update.
func TestTriggerUpdateFailsWhenEveryComponentIsBlocked(t *testing.T) {
	storage := newTunnelAssignmentStorage(t, "https://2.2.2.2/mcp")
	vmcp := createTunnelTestVMCP(t, storage, 1)
	legacy := vmcp.Spec.Manifest.Components[0]
	legacy.SourceDigest = utils.Digest([]any{vmcp.Spec.Manifest.Components[0], ""})
	legacy.CatalogEntry.Manifest.Name = "outdated"
	instance := &v1.VMCPInstance{
		Name:      "connection",
		Namespace: system.DefaultNamespace,
		Spec: v1.VMCPInstanceSpec{
			Manifest:         types.VMCPInstanceManifest{VMCPID: vmcp.Name},
			LegacyComponents: []types.VMCPComponent{legacy},
		},
	}
	require.NoError(t, storage.Create(t.Context(), instance))

	manifest, err := triggerTunnelTestVMCPUpdate(t, storage, vmcp)

	httpErr, ok := errors.AsType[*types.ErrHTTP](err)
	require.True(t, ok, "error = %v", err)
	require.Equal(t, http.StatusBadRequest, httpErr.Code)
	require.Equal(t, vmcp.Spec.Manifest.Components, manifest.Components)
	require.NoError(t, storage.Get(t.Context(), kclient.ObjectKeyFromObject(instance), instance))
	require.Empty(t, instance.Spec.LegacyComponents)
}

// TestTriggerUpdateFailsWhenAssignmentCannotBeChecked checks that an unreadable tunnel is not taken for an invalid
// assignment: the update fails to be retried, rather than reporting success with the component left behind.
func TestTriggerUpdateFailsWhenAssignmentCannotBeChecked(t *testing.T) {
	storage := newTunnelAssignmentStorage(t, "https://1.1.1.1/mcp", "https://1.1.1.1/other")
	vmcp := createTunnelTestVMCP(t, storage, 2)
	storage.fail = true

	manifest, err := triggerTunnelTestVMCPUpdate(t, storage, vmcp)

	require.ErrorContains(t, err, "storage unavailable")
	httpErr, ok := errors.AsType[*types.ErrHTTP](err)
	require.False(t, ok && httpErr.Code == http.StatusBadRequest, "error = %v", err)
	require.Equal(t, vmcp.Spec.Manifest.Components, manifest.Components)
}

// TestReleaseOutdatedLegacyComponentsReleasesThoseOfBlockedComponents checks that connections release an outdated
// snapshot of a component the update could not refresh: they move onto the component's kept snapshot, which the blocked
// assignment does not change.
func TestReleaseOutdatedLegacyComponentsReleasesThoseOfBlockedComponents(t *testing.T) {
	component := types.VMCPComponent{
		ID:   "component",
		Name: "component",
		CatalogEntry: types.MCPServerCatalogEntrySnapshot{
			Manifest: types.MCPServerCatalogEntryManifest{Name: "current", Runtime: types.RuntimeNPX},
		},
	}
	legacy := component
	legacy.SourceDigest = utils.Digest([]any{component, ""})
	legacy.CatalogEntry.Manifest.Name = "outdated"
	vmcp := v1.VMCP{Spec: v1.VMCPSpec{Manifest: types.VMCPManifest{Components: []types.VMCPComponent{component}}}}
	instance := &v1.VMCPInstance{Spec: v1.VMCPInstanceSpec{LegacyComponents: []types.VMCPComponent{legacy}}}

	require.True(t, releaseOutdatedLegacyComponentsOf(vmcp, instance))
	require.Empty(t, instance.Spec.LegacyComponents)
}

// TestReleaseClearsDriftOfComponentWithInvalidAssignment checks that once an update releases a connection's outdated
// snapshot of a component whose assignment is invalid, drift detection no longer reports that the vMCP needs an update.
func TestReleaseClearsDriftOfComponentWithInvalidAssignment(t *testing.T) {
	const target = "https://1.1.1.1/mcp"
	catalog := &v1.MCPCatalog{Name: "catalog", Namespace: "default"}
	catalog.SetSources([]string{tunnelTestSource})
	entry := &v1.MCPServerCatalogEntry{
		Name:        "entry",
		Namespace:   "default",
		Annotations: map[string]string{v1.CatalogEntryTunnelSourceRevisionAnnotation: catalog.TunnelSourceRevision(tunnelTestSource)},
		Spec: v1.MCPServerCatalogEntrySpec{
			MCPCatalogName: catalog.Name,
			SourceURL:      tunnelTestSource,
			Manifest: types.MCPServerCatalogEntryManifest{
				Name:         "Server",
				EntryKey:     "server",
				Runtime:      types.RuntimeRemote,
				RemoteConfig: &types.RemoteCatalogConfig{FixedURL: target},
			},
			// The tunnel it names does not exist, so the assignment is invalid.
			TunnelAssignment: &v1.CatalogEntryTunnelAssignment{
				SourceURL:   tunnelTestSource,
				EntryKey:    "server",
				TunnelName:  "mt1office",
				ExpectedURL: target,
			},
		},
	}
	snapshot := types.MCPServerCatalogEntrySnapshot{Manifest: entry.Spec.Manifest}
	component := types.VMCPComponent{
		ID:                      "server",
		Name:                    "server",
		MCPServerCatalogEntryID: entry.Name,
		CatalogEntry:            snapshot,
		SourceDigest:            vmcpconfig.SourceDigest(snapshot),
	}
	vmcp := &v1.VMCP{
		Name:      "vmcp1bundle",
		Namespace: "default",
		Spec:      v1.VMCPSpec{Manifest: types.VMCPManifest{Components: []types.VMCPComponent{component}}},
	}
	legacy := *component.DeepCopy()
	legacy.SourceDigest = utils.Digest([]any{component, ""})
	legacy.CatalogEntry.Manifest.Name = "Older"
	instance := &v1.VMCPInstance{
		Name:      "instance",
		Namespace: "default",
		Spec: v1.VMCPInstanceSpec{
			Manifest:         types.VMCPInstanceManifest{VMCPID: vmcp.Name},
			LegacyComponents: []types.VMCPComponent{legacy},
		},
	}
	client := clientfake.NewClientBuilder().WithScheme(storagescheme.Scheme).WithObjects(catalog, entry, vmcp, instance).
		WithStatusSubresource(vmcp).
		WithIndex(&v1.MCPServerCatalogEntry{}, "spec.mcpCatalogName", func(object kclient.Object) []string {
			return []string{object.(*v1.MCPServerCatalogEntry).Spec.MCPCatalogName}
		}).
		WithIndex(&v1.VMCPInstance{}, "spec.manifest.vmcpID", func(object kclient.Object) []string {
			return []string{object.(*v1.VMCPInstance).Spec.Manifest.VMCPID}
		}).
		Build()
	needsUpdate := func() bool {
		t.Helper()
		var current v1.VMCP
		require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(vmcp), &current))
		require.NoError(t, vmcpdrift.DetectDrift(router.Request{Ctx: t.Context(), Client: client, Object: &current}, nil))
		require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(vmcp), &current))
		require.Len(t, current.Status.Components, 1)
		require.NotEmpty(t, current.Status.Components[0].TunnelAssignmentError)
		return current.Status.Components[0].NeedsUpdate
	}
	require.True(t, needsUpdate(), "the connection retains an outdated snapshot")

	if releaseOutdatedLegacyComponentsOf(*vmcp, instance) {
		require.NoError(t, client.Update(t.Context(), instance))
	}

	require.False(t, needsUpdate())
}

func TestVMCPForUserReportsHiddenMissingSource(t *testing.T) {
	tests := []struct {
		name      string
		sourceURL string
		wantReady bool
	}{
		{
			name:      "GitOps vMCP is not ready",
			sourceURL: "https://github.com/example/catalog",
			wantReady: false,
		},
		{
			name:      "UI vMCP keeps serving its snapshot",
			sourceURL: "",
			wantReady: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			vmcp := v1.VMCP{
				Spec: v1.VMCPSpec{
					SourceURL: tt.sourceURL,
					Manifest: types.VMCPManifest{
						Components: []types.VMCPComponent{
							{ID: "hidden", Name: "Hidden"},
							{ID: "visible", Name: "Visible"},
						},
						Profiles: []types.VMCPProfile{{
							Name:        "user",
							Subjects:    []types.Subject{{Type: types.SubjectTypeUser, ID: "1"}},
							Permissions: types.VMCPProfilePermissions{AllowedComponents: map[string]types.VMCPComponentSet{"visible": {}}},
						}},
					},
				},
				Status: v1.VMCPStatus{Components: []v1.VMCPComponentStatus{
					{Name: "Hidden", SourceMissing: true},
					{Name: "Visible", Ready: true},
				}},
			}
			caller := principaltest.AsUser(&user.DefaultInfo{UID: "1", Groups: []string{types.GroupAPI}})

			got := vmcpForUser(api.Context{User: caller}, vmcp)

			if len(got.Status.Components) != 1 || got.Status.Components[0].Name != "Visible" {
				t.Fatalf("statuses = %+v, want only Visible", got.Status.Components)
			}
			if got.Status.Ready != tt.wantReady {
				t.Fatalf("ready = %v, want %v", got.Status.Ready, tt.wantReady)
			}
		})
	}
}

func TestConvertVMCPReportsMissingSourceToUsersItIsHiddenFrom(t *testing.T) {
	tests := []struct {
		name              string
		sourceURL         string
		hiddenStatus      v1.VMCPComponentStatus
		wantSourceMissing bool
	}{
		{
			name:              "GitOps vMCP with a missing entry",
			sourceURL:         "https://github.com/example/catalog",
			hiddenStatus:      v1.VMCPComponentStatus{Name: "Hidden", SourceMissing: true},
			wantSourceMissing: true,
		},
		{
			name:         "GitOps vMCP that is still deploying",
			sourceURL:    "https://github.com/example/catalog",
			hiddenStatus: v1.VMCPComponentStatus{Name: "Hidden", Error: "component deployment: Progressing"},
		},
		{
			name:         "UI vMCP keeps serving its snapshot",
			hiddenStatus: v1.VMCPComponentStatus{Name: "Hidden", SourceMissing: true},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			vmcp := v1.VMCP{
				Spec: v1.VMCPSpec{
					SourceURL: tt.sourceURL,
					Manifest: types.VMCPManifest{
						Components: []types.VMCPComponent{
							{ID: "hidden", Name: "Hidden"},
							{ID: "visible", Name: "Visible"},
						},
						Profiles: []types.VMCPProfile{{
							Name:        "user",
							Subjects:    []types.Subject{{Type: types.SubjectTypeUser, ID: "1"}},
							Permissions: types.VMCPProfilePermissions{AllowedComponents: map[string]types.VMCPComponentSet{"visible": {}}},
						}},
					},
				},
				Status: v1.VMCPStatus{Components: []v1.VMCPComponentStatus{
					tt.hiddenStatus,
					{Name: "Visible", Ready: true},
				}},
			}
			caller := principaltest.AsUser(&user.DefaultInfo{UID: "1", Groups: []string{types.GroupAPI}})

			got := convertVMCPForInstance(api.Context{User: caller}, vmcp, nil)

			if got.Status.SourceMissing != tt.wantSourceMissing {
				t.Fatalf("sourceMissing = %v, want %v", got.Status.SourceMissing, tt.wantSourceMissing)
			}
		})
	}
}

func TestVMCPTriggerUpdateLeavesCatalogSyncedSnapshotsToSync(t *testing.T) {
	for _, tc := range []struct {
		name string
		// outdatedConnection gives a connection an outdated snapshot to release.
		outdatedConnection bool
		wantErr            bool
	}{
		{
			name:    "an outdated component is refused",
			wantErr: true,
		},
		{
			name:               "an outdated connection snapshot is released",
			outdatedConnection: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entry := vmcpCatalogEntryForTest("entry")
			entry.Spec.Manifest.RemoteConfig = &types.RemoteCatalogConfig{FixedURL: "https://example.com/v1"}
			storage := newVMCPTestStorage(entry)
			handler := vmcpHandlerForTest(t, storage)
			u := principaltest.AsUser(&user.DefaultInfo{UID: "user-1"})
			created := callVMCPCreate(t, storage, newHandlerTestGateway(t), handler, testVMCPManifest(), u)
			var parent v1.VMCP
			require.NoError(t, storage.Get(t.Context(), kclient.ObjectKey{Namespace: system.DefaultNamespace, Name: created.ID}, &parent))
			parent.Spec.SourceURL = "https://github.com/example/catalog"
			require.NoError(t, storage.Update(t.Context(), &parent))
			component := parent.Spec.Manifest.Components[0]

			// The entry changes, so the component is behind it. Only catalog sync may adopt that.
			entry.Spec.Manifest.RemoteConfig = &types.RemoteCatalogConfig{FixedURL: "https://example.com/v2"}
			require.NoError(t, storage.Update(t.Context(), entry))

			var instance *v1.VMCPInstance
			if tc.outdatedConnection {
				legacy := *component.DeepCopy()
				legacy.SourceDigest = utils.Digest([]any{component, parent.Spec.ComponentStaticConfigurationHashes[component.ID]})
				legacy.ToolPrefix = "mine_"
				legacy.CatalogEntry.Manifest.RemoteConfig = &types.RemoteCatalogConfig{FixedURL: "https://example.com/v0"}
				instance = &v1.VMCPInstance{
					Name:      "outdated",
					Namespace: system.DefaultNamespace,
					Spec: v1.VMCPInstanceSpec{
						UserID:           "user-1",
						LegacySlug:       "outdated",
						Manifest:         types.VMCPInstanceManifest{VMCPID: parent.Name},
						LegacyComponents: []types.VMCPComponent{legacy},
					},
				}
				require.NoError(t, storage.Create(t.Context(), instance))
			}

			request := httptest.NewRequest(http.MethodPost, "/api/vmcps/"+created.ID+"/trigger-update", nil)
			request.SetPathValue("vmcp_id", created.ID)
			err := handler.TriggerUpdate(api.Context{
				ResponseWriter: httptest.NewRecorder(),
				Request:        request,
				Storage:        storage,
				User:           u,
			})
			if tc.wantErr {
				var httpErr *types.ErrHTTP
				require.ErrorAs(t, err, &httpErr)
				require.Equal(t, http.StatusBadRequest, httpErr.Code)
				require.Contains(t, httpErr.Message, "catalog sync")
			} else {
				require.NoError(t, err)
			}

			var stored v1.VMCP
			require.NoError(t, storage.Get(t.Context(), kclient.ObjectKeyFromObject(&parent), &stored))
			require.Equal(t, parent.Spec.Manifest, stored.Spec.Manifest, "the vMCP keeps its deployed snapshot")
			if instance != nil {
				var got v1.VMCPInstance
				require.NoError(t, storage.Get(t.Context(), kclient.ObjectKeyFromObject(instance), &got))
				require.Empty(t, got.Spec.LegacyComponents, "the outdated connection snapshot is released")
			}
		})
	}
}

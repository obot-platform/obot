package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/mcp"
	"github.com/obot-platform/obot/pkg/system"
)

func TestFilterStageValidation(t *testing.T) {
	for _, tt := range []struct {
		name      string
		manifest  types.MCPWebhookValidationManifest
		wantErr   string
		wantStage types.MCPFilterStage
	}{
		{
			name:     "content by default",
			manifest: types.MCPWebhookValidationManifest{URL: "https://filter.example"},
		},
		{
			name:     "explicit content is stored as the default",
			manifest: types.MCPWebhookValidationManifest{Stage: types.MCPFilterStageContent, URL: "https://filter.example"},
		},
		{
			name:      "authorization webhook",
			manifest:  types.MCPWebhookValidationManifest{Stage: types.MCPFilterStageAuthorization, URL: "https://policy.example", Secret: "signing"},
			wantStage: types.MCPFilterStageAuthorization,
		},
		{
			name:      "authorization catalog entry",
			manifest:  types.MCPWebhookValidationManifest{Stage: types.MCPFilterStageAuthorization, SystemMCPServerCatalogEntryID: "entry", ToolName: "authorize"},
			wantStage: types.MCPFilterStageAuthorization,
		},
		{
			name:     "unknown stage",
			manifest: types.MCPWebhookValidationManifest{Stage: "response", URL: "https://filter.example"},
			wantErr:  "unknown filter stage",
		},
		{
			name:     "authorization can't mutate",
			manifest: types.MCPWebhookValidationManifest{Stage: types.MCPFilterStageAuthorization, URL: "https://policy.example", AllowedToMutate: true},
			wantErr:  "can't change messages",
		},
		{
			name:     "a guardrail is a content filter",
			manifest: types.MCPWebhookValidationManifest{Stage: types.MCPFilterStageAuthorization, Guardrail: &types.MCPGuardrailFilterConfig{}},
			wantErr:  "guardrail filter is a content filter",
		},
		{
			name:     "authorization still needs a server",
			manifest: types.MCPWebhookValidationManifest{Stage: types.MCPFilterStageAuthorization},
			wantErr:  "is required",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := validateManifest(t.Context(), &tt.manifest, mcp.ValidationOptions{})
			if tt.wantErr == "" && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("error = %v, want %q", err, tt.wantErr)
			}
			if err == nil && tt.manifest.Stage != tt.wantStage {
				t.Fatalf("stage = %q, want %q", tt.manifest.Stage, tt.wantStage)
			}
		})
	}
}

// TestAuthorizationFilterLifecycle checks that an authorization filter is created, updated and
// stored like a content filter, and that a filter's stage can't change.
func TestAuthorizationFilterLifecycle(t *testing.T) {
	storage := newFakeStorage(t)
	gatewayClient := newHandlerTestGateway(t)
	handler := NewMCPWebhookValidationHandler(&mcp.SessionManager{})
	manifest := types.MCPWebhookValidationManifest{
		Name:   "CRM",
		Stage:  types.MCPFilterStageAuthorization,
		URL:    "https://policy.example/obot",
		Secret: "signing-secret",
	}
	req, recorder := catalogEntryRequest(t, storage, gatewayClient, http.MethodPost, "/api/mcp-webhook-validations", manifest, nil)
	if err := handler.Create(req); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(recorder.Body.String(), "signing-secret") {
		t.Fatal("create leaked secret")
	}
	var created types.MCPWebhookValidation
	if err := json.Unmarshal(recorder.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Stage != types.MCPFilterStageAuthorization {
		t.Fatalf("stage = %q", created.Stage)
	}
	// The secret is the filter's ordinary webhook secret, which its converter signs with.
	cred, err := gatewayClient.RevealCredential(t.Context(), []string{system.MCPWebhookValidationCredentialContext}, created.ID)
	if err != nil || cred.Secrets["secret"] != "signing-secret" {
		t.Fatalf("secret not stored as the filter's secret: %v err=%v", cred.Secrets, err)
	}
	pathValues := map[string]string{"mcp_webhook_validation_id": created.ID}

	expectBadRequest := func(t *testing.T, err error) {
		t.Helper()
		var httpErr *types.ErrHTTP
		if !errors.As(err, &httpErr) || httpErr.Code != http.StatusBadRequest {
			t.Fatalf("expected a 400, got %v", err)
		}
	}

	// Editing other fields keeps the stage.
	manifest.Name = "CRM policy"
	manifest.Secret = ""
	req, recorder = catalogEntryRequest(t, storage, gatewayClient, http.MethodPut, "/api/mcp-webhook-validations/"+created.ID, manifest, pathValues)
	if err := handler.Update(req); err != nil {
		t.Fatal(err)
	}
	var updated types.MCPWebhookValidation
	if err := json.Unmarshal(recorder.Body.Bytes(), &updated); err != nil {
		t.Fatal(err)
	}
	if updated.Name != "CRM policy" || updated.Stage != types.MCPFilterStageAuthorization || !updated.HasSecret {
		t.Fatalf("update lost the filter's settings: %+v", updated)
	}

	// An authorization filter can't become a content filter, whether the stage is named or left
	// out.
	for _, stage := range []types.MCPFilterStage{"", types.MCPFilterStageContent} {
		content := manifest
		content.Stage = stage
		req, _ = catalogEntryRequest(t, storage, gatewayClient, http.MethodPut, "/api/mcp-webhook-validations/"+created.ID, content, pathValues)
		expectBadRequest(t, handler.Update(req))
	}

	// Nor can a content filter become an authorization filter.
	content := types.MCPWebhookValidationManifest{Name: "Content", URL: "https://content.example/filter"}
	req, recorder = catalogEntryRequest(t, storage, gatewayClient, http.MethodPost, "/api/mcp-webhook-validations", content, nil)
	if err := handler.Create(req); err != nil {
		t.Fatal(err)
	}
	var contentFilter types.MCPWebhookValidation
	if err := json.Unmarshal(recorder.Body.Bytes(), &contentFilter); err != nil {
		t.Fatal(err)
	}
	if contentFilter.Stage != "" {
		t.Fatalf("content filter stage = %q", contentFilter.Stage)
	}
	content.Stage = types.MCPFilterStageAuthorization
	req, _ = catalogEntryRequest(t, storage, gatewayClient, http.MethodPut, "/api/mcp-webhook-validations/"+contentFilter.ID, content, map[string]string{"mcp_webhook_validation_id": contentFilter.ID})
	expectBadRequest(t, handler.Update(req))
}

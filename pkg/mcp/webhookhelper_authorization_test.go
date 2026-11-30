package mcp

import (
	"slices"
	"strings"
	"testing"

	"github.com/obot-platform/obot/apiclient/types"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/system"
	"k8s.io/client-go/tools/cache"
)

func TestAuthorizationFilterIsASingleStage(t *testing.T) {
	authorization := &v1.MCPWebhookValidation{
		Name:      "filter1",
		Namespace: "default",
		Spec: v1.MCPWebhookValidationSpec{Manifest: types.MCPWebhookValidationManifest{
			Name:      "CRM policy",
			Stage:     types.MCPFilterStageAuthorization,
			URL:       "https://policy.example",
			Selectors: types.MCPSelectors{{Method: "resources/read", Identifiers: []string{"crm://customer"}}},
		}},
	}
	content := &v1.MCPWebhookValidation{
		Name:      "filter2",
		Namespace: "default",
		Spec: v1.MCPWebhookValidationSpec{Manifest: types.MCPWebhookValidationManifest{
			Name: "Content",
			URL:  "https://content.example",
		}},
	}
	helper := &WebhookHelper{baseURL: "https://obot.example"}
	identity := func(s string) string { return s }

	// An authorization filter is used before its server is ready, so its requests are refused
	// rather than allowed; a content filter still waits until its server is configured.
	webhooks := helper.appendWebhooks("default", []any{authorization, content}, map[string]struct{}{}, nil, identity)
	if len(webhooks) != 1 || webhooks[0].Name != "filter1" || !webhooks[0].Authorization || !webhooks[0].HTTPWebhook {
		t.Fatalf("authorization filter not used on its own: %+v", webhooks)
	}

	content.Status.Configured = true
	webhooks = helper.appendWebhooks("default", []any{authorization, content}, map[string]struct{}{}, nil, identity)
	mappings := hookDefinitions(webhooks, strings.NewReplacer())
	if len(mappings) != 2 {
		t.Fatalf("wrong mappings: %+v", mappings)
	}
	auth := mappings[0]
	if auth.Authorization == nil || len(auth.Targets) != 0 {
		t.Fatalf("an authorization filter must have no content target: %+v", auth)
	}
	// Like a content filter configured with a URL, it calls the webhook converter's tool on its
	// own system server.
	if a := auth.Authorization; a.FilterID != "filter1" || a.Name != "CRM policy" || a.Target != "filter1/"+defaultWebhookToolName || !a.Webhook {
		t.Fatalf("wrong authorization hook: %+v", a)
	}
	if !auth.Matches("resources/read", map[string]string{"name": "crm://customer"}) || auth.Matches("tools/call", nil) {
		t.Fatal("selector compilation changed")
	}
	if mappings[1].Authorization != nil || len(mappings[1].Targets) != 1 {
		t.Fatalf("a content filter must have no authorization: %+v", mappings[1])
	}

	// An MCP server filter calls its own tool.
	authorization.Spec.Manifest.URL = ""
	authorization.Spec.Manifest.SystemMCPServerManifest = &types.SystemMCPServerManifest{}
	authorization.Spec.Manifest.ToolName = "authorize"
	webhooks = helper.appendWebhooks("default", []any{authorization}, map[string]struct{}{}, nil, identity)
	if a := hookDefinitions(webhooks, strings.NewReplacer())[0].Authorization; a == nil || a.Target != "filter1/authorize" || a.Webhook {
		t.Fatalf("wrong MCP authorization hook: %+v", a)
	}
}

func TestAuthorizationFiltersRunInFilterIDOrder(t *testing.T) {
	indexer := cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{
		"server-names":        func(any) ([]string, error) { return nil, nil },
		"catalog-entry-names": func(any) ([]string, error) { return nil, nil },
		"catalog-names":       func(any) ([]string, error) { return nil, nil },
		"selectors":           func(any) ([]string, error) { return []string{"*"}, nil },
	})
	// Added out of order: the index returns them in no particular order.
	for _, id := range []string{"mwv1c", "mwv1a", "mwv1content", "mwv1b"} {
		filter := &v1.MCPWebhookValidation{Name: id, Namespace: system.DefaultNamespace}
		filter.Spec.Manifest.Resources = []types.Resource{{Type: types.ResourceTypeSelector, ID: "*"}}
		if id == "mwv1content" {
			filter.Spec.Manifest.URL = "https://content.example"
			filter.Status.Configured = true
		} else {
			filter.Spec.Manifest.Stage = types.MCPFilterStageAuthorization
			filter.Spec.Manifest.URL = "https://" + id + ".example"
		}
		if err := indexer.Add(filter); err != nil {
			t.Fatal(err)
		}
	}
	manager := &SessionManager{webhookHelper: NewWebhookHelper(indexer, "https://obot.example.com"), backend: &dockerBackend{hostBaseURLWithPort: "http://172.17.0.1:8080"}}

	for range 20 {
		webhooks, err := manager.webhooksForServerConfig(ServerConfig{MCPServerName: "ms1server", MCPServerNamespace: system.DefaultNamespace})
		if err != nil {
			t.Fatal(err)
		}
		var order []string
		for _, hook := range hookDefinitions(webhooks, strings.NewReplacer()) {
			if hook.Authorization != nil {
				order = append(order, hook.Authorization.FilterID)
			}
		}
		if !slices.Equal(order, []string{"mwv1a", "mwv1b", "mwv1c"}) {
			t.Fatalf("authorization filters out of order: %v", order)
		}
	}

	// A vMCP's component servers carry no filters: the vMCP's own filters apply once, at the
	// vMCP, so the internal call to a component is never authorized again.
	webhooks, err := manager.webhooksForServerConfig(ServerConfig{MCPServerName: "ms1component", MCPServerNamespace: system.DefaultNamespace, ComponentMCPServer: true})
	if err != nil || len(webhooks) != 0 {
		t.Fatalf("component server has filters: %+v err=%v", webhooks, err)
	}
}

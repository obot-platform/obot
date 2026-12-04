package client

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	types2 "github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/gateway/types"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apiserver/pkg/server/options/encryptionconfig"
	"k8s.io/apiserver/pkg/storage/value"
)

const (
	testReasonAdmin  = "admin-only rule crm/eu-data-residency"
	testPolicySecret = "admin-only policy-7f3a"
	testRequestMark  = "payload-only-request-subject"
)

// scramblingTransformer changes every byte, so plain text in a stored column proves the column
// did not go through the transformer. (testTransformer only adds a prefix.)
type scramblingTransformer struct{}

func (scramblingTransformer) TransformToStorage(_ context.Context, data []byte, _ value.Context) ([]byte, error) {
	out := make([]byte, len(data))
	for i, b := range data {
		out[i] = b ^ 0x5a
	}
	return out, nil
}

func (scramblingTransformer) TransformFromStorage(ctx context.Context, data []byte, dataCtx value.Context) ([]byte, bool, error) {
	out, err := scramblingTransformer{}.TransformToStorage(ctx, data, dataCtx)
	return out, false, err
}

// storeAuthorizationContextLog persists one MCP audit row with one authorization evaluation: the
// request Obot sent, and the admin reason and context the filter returned. It returns the row ID.
func storeAuthorizationContextLog(t *testing.T, c *Client) uint {
	t.Helper()
	contexts, err := json.Marshal([]types.MCPAuthorizationContext{{
		FilterID:     "crm-policy",
		EvaluationID: "eval-1",
		AdminReason:  testReasonAdmin,
		Request:      json.RawMessage(`{"subject":{"type":"user","id":"` + testRequestMark + `"}}`),
		Context:      json.RawMessage(`{"policy_id":"` + testPolicySecret + `"}`),
	}})
	if err != nil {
		t.Fatal(err)
	}
	c.LogMCPAuditEntry(types.MCPAuditLog{
		CreatedAt: time.Now().UTC(),
		UserID:    "user-1",
		MCPFields: &types.MCPAuditLogFields{
			MCPID:            "mcp-1",
			CallType:         "tools/call",
			RequestBody:      json.RawMessage(`{"request":"body"}`),
			ResponseBody:     json.RawMessage(`{"response":"body"}`),
			ResponseStatus:   403,
			ResponseReceived: true,
			WebhookStatuses: []types.MCPWebhookStatus{{
				Type: "authorization", FilterID: "crm-policy", EvaluationID: "eval-1", Status: "deny", ContextStored: true,
			}},
			AuthorizationContexts: contexts,
		},
	})
	if err := c.persistMCPAuditLogs(); err != nil {
		t.Fatalf("persist audit log: %v", err)
	}
	var stored types.MCPAuditLog
	if err := c.db.WithContext(t.Context()).First(&stored).Error; err != nil {
		t.Fatalf("load audit log: %v", err)
	}
	return stored.ID
}

func TestAuthorizationContextsAreEncryptedAtRest(t *testing.T) {
	c := newTestClient(t)
	c.encryptionConfig = &encryptionconfig.EncryptionConfiguration{
		Transformers: map[schema.GroupResource]value.Transformer{mcpAuditLogGroupResource: scramblingTransformer{}},
	}
	id := storeAuthorizationContextLog(t, c)

	var raw struct {
		AuthorizationContexts []byte
		WebhookStatuses       []byte
	}
	if err := c.db.WithContext(t.Context()).Raw("SELECT authorization_contexts, webhook_statuses FROM mcp_audit_logs WHERE id = ?", id).Scan(&raw).Error; err != nil {
		t.Fatal(err)
	}
	if len(raw.AuthorizationContexts) == 0 {
		t.Fatal("expected stored authorization contexts")
	}
	got, err := c.GetMCPAuditLog(t.Context(), id, false, types.AuthorizationContextsVisible)
	if err != nil || !strings.Contains(string(got.MCP().AuthorizationContexts), testPolicySecret) {
		t.Fatalf("contexts did not round trip: %s err=%v", got.MCP().AuthorizationContexts, err)
	}
	for _, secret := range []string{testReasonAdmin, testPolicySecret, testRequestMark} {
		if bytes.Contains(raw.AuthorizationContexts, []byte(secret)) || bytes.Contains(raw.WebhookStatuses, []byte(secret)) {
			t.Fatalf("%q stored in plain text", secret)
		}
	}
}

func TestAuthorizationContextAccessLevels(t *testing.T) {
	for _, encrypted := range []bool{true, false} {
		c := newTestClient(t)
		if encrypted {
			c.encryptionConfig = testEncryptionConfig()
		}
		id := storeAuthorizationContextLog(t, c)

		for _, tt := range []struct {
			name      string
			payload   bool
			access    types.AuthorizationContextAccess
			wantAdmin bool
		}{
			{
				name:    "server owner: payload and the request, no reasons or contexts",
				payload: true,
				access:  types.AuthorizationContextsNone,
			},
			{
				name:      "admin: reasons and contexts, no payload or request",
				access:    types.AuthorizationContextsVisible,
				wantAdmin: true,
			},
			{
				name:      "auditor: everything",
				payload:   true,
				access:    types.AuthorizationContextsVisible,
				wantAdmin: true,
			},
		} {
			t.Run(tt.name, func(t *testing.T) {
				check := func(t *testing.T, log *types.MCPAuditLog) {
					t.Helper()
					contexts := string(log.MCP().AuthorizationContexts)
					if strings.Contains(contexts, testReasonAdmin) != tt.wantAdmin {
						t.Fatalf("admin reason visibility wrong: %s", contexts)
					}
					if strings.Contains(contexts, testPolicySecret) != tt.wantAdmin {
						t.Fatalf("context visibility wrong: %s", contexts)
					}
					if strings.Contains(contexts, testRequestMark) != tt.payload {
						t.Fatalf("request visibility wrong: %s", contexts)
					}
					if (len(log.MCP().RequestBody) > 0) != tt.payload {
						t.Fatalf("payload visibility wrong: %s", log.MCP().RequestBody)
					}
					if !log.MCP().WebhookStatuses[0].ContextStored {
						t.Fatal("expected the plain status to report the stored context")
					}
				}

				got, err := c.GetMCPAuditLog(t.Context(), id, tt.payload, tt.access)
				if err != nil {
					t.Fatal(err)
				}
				check(t, got)

				logs, _, err := c.GetMCPAuditLogs(t.Context(), MCPAuditLogOptions{
					SourceTypes:            []types2.AuditLogSourceType{types2.AuditLogSourceTypeMCP},
					WithRequestAndResponse: tt.payload,
					AuthorizationContexts:  tt.access,
				})
				if err != nil || len(logs) != 1 {
					t.Fatalf("logs=%d err=%v", len(logs), err)
				}
				check(t, &logs[0])
			})
		}
	}
}

func TestLimitAuthorizationContexts(t *testing.T) {
	contexts := json.RawMessage(`[{"evaluationID":"a","adminReason":"why","request":{"action":{"name":"tools/call"}},"context":{"rule":"r1"}},{"evaluationID":"b","context":{"rule":"r2"}},{"evaluationID":"c","request":{"action":{"name":"tools/list"}}}]`)
	if got := limitAuthorizationContexts(contexts, types.AuthorizationContextsNone, false); got != nil {
		t.Fatalf("none: %s", got)
	}
	if got := limitAuthorizationContexts(contexts, types.AuthorizationContextsVisible, true); !bytes.Equal(got, contexts) {
		t.Fatalf("all: %s", got)
	}
	got := limitAuthorizationContexts(contexts, types.AuthorizationContextsVisible, false)
	if string(got) != `[{"evaluationID":"a","adminReason":"why","context":{"rule":"r1"}},{"evaluationID":"b","context":{"rule":"r2"}}]` {
		t.Fatalf("admin: %s", got)
	}
	got = limitAuthorizationContexts(contexts, types.AuthorizationContextsNone, true)
	if string(got) != `[{"evaluationID":"a","request":{"action":{"name":"tools/call"}}},{"evaluationID":"c","request":{"action":{"name":"tools/list"}}}]` {
		t.Fatalf("payload: %s", got)
	}
	if got := limitAuthorizationContexts(json.RawMessage(`not json`), types.AuthorizationContextsVisible, true); got != nil {
		t.Fatalf("invalid: %s", got)
	}
}

// TestAuthorizationContextsOmittedByDefault checks that a read which doesn't ask for authorization
// details, as the audit log list doesn't, gets none of them.
func TestAuthorizationContextsOmittedByDefault(t *testing.T) {
	c := newTestClient(t)
	storeAuthorizationContextLog(t, c)
	logs, _, err := c.GetMCPAuditLogs(t.Context(), MCPAuditLogOptions{SourceTypes: []types2.AuditLogSourceType{types2.AuditLogSourceTypeMCP}})
	if err != nil || len(logs) != 1 {
		t.Fatalf("logs=%d err=%v", len(logs), err)
	}
	if contexts := logs[0].MCP().AuthorizationContexts; len(contexts) > 0 {
		t.Fatalf("authorization details returned without being asked for: %s", contexts)
	}
	if columns := mcpAuditLogOmittedColumns(false, false, MCPAuditLogOptions{}.AuthorizationContexts); !slices.Contains(columns, mcpAuditLogAuthorizationContextsColumn) {
		t.Fatalf("the authorization column is read by default: omitted=%v", columns)
	}
}

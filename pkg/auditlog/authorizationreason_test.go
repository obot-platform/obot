package auditlog

import (
	"encoding/json"
	"strings"
	"testing"

	api "github.com/obot-platform/obot/apiclient/types"
	gatewaytypes "github.com/obot-platform/obot/pkg/gateway/types"
)

func TestPlainReason(t *testing.T) {
	for _, tt := range []struct {
		name  string
		text  string
		limit int
		want  string
	}{
		{
			name:  "plain",
			text:  "Not allowed.",
			limit: 512,
			want:  "Not allowed.",
		},
		{
			name:  "whitespace and controls collapse, format characters are removed",
			text:  "  a\n\n\tb\u0000c\u202ed\u200b  ",
			limit: 512,
			want:  "a b cd",
		},
		{
			name:  "cut on a rune boundary",
			text:  "ééééé",
			limit: 7,
			want:  "éé…",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := PlainReason(tt.text, tt.limit); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestPresentAuthorizationContexts(t *testing.T) {
	const policySecret = "policy-7f3a"
	log := gatewaytypes.MCPAuditLog{
		SourceType: api.AuditLogSourceTypeMCP,
		MCPFields: &gatewaytypes.MCPAuditLogFields{
			CallType: "tools/call",
			WebhookStatuses: []gatewaytypes.MCPWebhookStatus{{
				Type: "authorization", EvaluationID: "eval-1", Status: "deny", Message: "for the caller", ContextStored: true,
			}},
			AuthorizationContexts: json.RawMessage(`[{"evaluationID":"eval-1","adminReason":"for admins","request":{"subject":{"id":"user-7"}},"context":{"policy_id":"` + policySecret + `"}}]`),
		},
	}
	for _, tt := range []struct {
		name        string
		access      gatewaytypes.AuthorizationContextAccess
		redacted    bool
		wantRequest bool
		wantAdmin   bool
	}{
		{
			name:     "neither",
			access:   gatewaytypes.AuthorizationContextsNone,
			redacted: true,
		},
		{
			name:        "payload readers see the request only",
			access:      gatewaytypes.AuthorizationContextsNone,
			wantRequest: true,
		},
		{
			name:      "admins see the reason and context without the request",
			access:    gatewaytypes.AuthorizationContextsVisible,
			redacted:  true,
			wantAdmin: true,
		},
		{
			name:        "both",
			access:      gatewaytypes.AuthorizationContextsVisible,
			wantRequest: true,
			wantAdmin:   true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			event := Present(log, PresentOptions{IncludeDetails: true, PayloadRedacted: tt.redacted, AuthorizationContexts: tt.access})
			status := event.Details.WebhookStatuses[0]
			if status.Message != "for the caller" || !status.ContextStored {
				t.Fatalf("public fields changed: %+v", status)
			}
			if strings.Contains(string(status.Request), "user-7") != tt.wantRequest {
				t.Fatalf("request=%s", status.Request)
			}
			if (status.ReasonAdmin == "for admins") != tt.wantAdmin {
				t.Fatalf("reasonAdmin=%q", status.ReasonAdmin)
			}
			if strings.Contains(string(status.Context), policySecret) != tt.wantAdmin {
				t.Fatalf("context=%s", status.Context)
			}
		})
	}
}

func TestAuthorizationReason(t *testing.T) {
	for _, tt := range []struct {
		name  string
		raw   string
		limit int
		want  string
	}{
		{
			name:  "string",
			raw:   `"Not allowed."`,
			limit: 512,
			want:  "Not allowed.",
		},
		{
			name:  "plain en tag wins",
			raw:   `{"en-403":"tagged","en":"plain","de":"nein"}`,
			limit: 512,
			want:  "plain",
		},
		{
			name:  "first en- tag in sorted order",
			raw:   `{"fr-403":"non","en-US":"us","en-403":"403"}`,
			limit: 512,
			want:  "403",
		},
		{
			name:  "no English entry",
			raw:   `{"de":"nein"}`,
			limit: 512,
		},
		{
			name:  "not a reason",
			raw:   `42`,
			limit: 512,
		},
		{
			name:  "whitespace and controls collapse, format characters are removed",
			raw:   `"  a\n\n\tb\u0000c\u202ed\u200b  "`,
			limit: 512,
			want:  "a b cd",
		},
		{
			name:  "cut on a rune boundary",
			raw:   `"ééééé"`,
			limit: 7,
			want:  "éé…",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := AuthorizationReason(json.RawMessage(tt.raw), tt.limit); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

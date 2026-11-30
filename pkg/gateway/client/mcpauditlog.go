package client

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	types2 "github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/auditlog"
	"github.com/obot-platform/obot/pkg/gateway/types"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apiserver/pkg/storage/value"
)

const (
	// effectiveAuditLogTimeSQL selects the timestamp used to order and time-filter a row. For MCP
	// rows this is the server-assigned created_at, but for local-agent rows it is occurred_at, which
	// is client-reported. This is intentional so an event sorts by when it actually happened on the
	// client, but it means a skewed or hostile client can position its local-agent events anywhere in
	// the merged timeline relative to server-timestamped MCP rows. The server-controlled created_at is
	// preserved separately (and surfaced as RecordedAt) so this ordering is never mistaken for a
	// tamper-resistant record of when Obot received the event.
	effectiveAuditLogTimeSQL = "CASE WHEN source_type = 'local_agent_tool_call' THEN occurred_at ELSE created_at END"
)

var (
	mcpAuditLogGroupResource = schema.GroupResource{
		Group:    "obot.obot.ai",
		Resource: "mcpauditlogs",
	}

	mcpAuditLogSortColumns = map[string]string{
		"created_at":                    "created_at",
		"mcp_id":                        "mcp_id",
		"mcp_server_display_name":       "mcp_server_display_name",
		"mcp_server_catalog_entry_name": "mcp_server_catalog_entry_name",
		"call_type":                     "call_type",
		"call_identifier":               "call_identifier",
		"processing_time_ms":            "processing_time_ms",
		"client_name":                   "client_name",
		"client_version":                "client_version",
		"response_status":               "response_status",
		"client_ip":                     "client_ip",
	}
	localAgentAuditLogSortColumns = map[string]string{
		"created_at":     "created_at",
		"occurred_at":    "occurred_at",
		"agent_provider": "agent_provider",
		"status":         "outcome_status",
		"tool_name":      "action_name",
		"tool_kind":      "action_kind",
		"duration_ms":    "duration_ms",
		"client_ip":      "client_ip",
	}

	// mcpAuditLogSensitiveColumns are the large/sensitive columns dropped when payloads are not
	// requested: request/response bodies, the raw local-agent event, and the encrypted local-agent
	// metadata that blankLocalAgentSensitiveFields clears. Columns for both source types are listed
	// because a single query can span both.
	mcpAuditLogSensitiveColumns = []string{
		// MCP fields
		"request_body", "mutated_request_body", "response_body", "original_response_body",
		// Local-agent fields
		"local_agent_error", "hostname", "local_username", "reported_user_email", "cwd",
		"git_root", "git_remotes", "git_branch", "transcript_path",
		"local_agent_request_body", "local_agent_response_body", "local_agent_raw_event",
	}

	// mcpAuditLogAuthorizationContextsColumn holds the encrypted authorization evaluations. It is
	// read when the reader may see some of it: each evaluation's request with payload access, and
	// its admin reason and context with AuthorizationContextAccess. A server owner can see the
	// requests but not the reasons, and an admin the reasons without the requests.
	mcpAuditLogAuthorizationContextsColumn = "authorization_contexts"

	// mcpAuditLogHeaderColumns hold MCP request/response headers. The list view drops them, but the
	// single-log detail view keeps them (their sensitive values are redacted at write time).
	mcpAuditLogHeaderColumns = []string{"request_headers", "response_headers"}

	// auditLogUnifiedFilterOptionExpr maps a source-agnostic UI filter key to the SQL expression that
	// yields its per-row value, so distinct options can be gathered across both sources in one query.
	auditLogUnifiedFilterOptionExpr = map[string]string{
		"actor":      "CASE WHEN COALESCE(device_id, '') <> '' THEN device_id ELSE user_id END",
		"operation":  "CASE WHEN source_type = 'local_agent_tool_call' THEN 'tools/call' ELSE call_type END",
		"mcp_server": "CASE WHEN source_type = 'local_agent_tool_call' THEN target_parent_name ELSE mcp_server_display_name END",
		"tool":       "CASE WHEN source_type = 'local_agent_tool_call' THEN action_name ELSE call_identifier END",
		"client":     "CASE WHEN source_type = 'local_agent_tool_call' THEN agent_provider ELSE client_name END",
	}

	localAgentFilterOptionColumns = map[string]string{
		"agent_provider": "agent_provider", "status": "outcome_status", "tool_name": "action_name",
		"tool_kind": "action_kind", "device_id": "device_id",
	}
)

// MCPAuditLogOptions configures audit-row queries across MCP and local-agent catalogs. Common
// filters apply to every selected source. MCP-only and local-agent-only filters are mutually
// exclusive; ValidateAuditLogOptions enforces those rules before a query runs.
type MCPAuditLogOptions struct {
	ScheduledExport *AuditLogExportQuery

	// WithRequestAndResponse requests decrypted payload and sensitive environment fields. It must
	// only be set after the caller has passed the corresponding authorization check.
	WithRequestAndResponse bool
	// AuthorizationContexts is whether to return authorization filters' admin reasons and decision
	// contexts. It is separate from WithRequestAndResponse, which also returns the requests Obot
	// sent them, and must only be raised after checking the caller is an admin or Auditor.
	AuthorizationContexts types.AuthorizationContextAccess
	// SourceTypes selects the persisted source kinds. Empty preserves the MCP-only default.
	SourceTypes []types2.AuditLogSourceType
	// PowerUserWorkspaceID and OwnServerMCPIDs define the authorized MCP-server scope. When both
	// are present, a row may match either scope.
	PowerUserWorkspaceID []string
	OwnServerMCPIDs      []string
	// APIKeyID, UserID, SessionID, and ClientIP are common filters shared by both sources.
	APIKeyID  []uint
	UserID    []string
	SessionID []string
	ClientIP  []string
	// ProcessingTimeMin and ProcessingTimeMax filter the normalized duration field, using MCP
	// processing time or local-agent duration as appropriate. Active bounds exclude missing
	// durations (zero or NULL); without bounds, those rows remain visible.
	ProcessingTimeMin int64
	ProcessingTimeMax int64

	// MCP-only filters.
	MCPID                     []string
	MCPServerDisplayName      []string
	MCPServerCatalogEntryName []string
	CallType                  []string
	CallIdentifier            []string
	ClientName                []string
	ClientVersion             []string
	ResponseStatus            []string

	// Local-agent tool-call filters.
	AgentProvider []string
	Status        []string
	ToolName      []string
	ToolKind      []string
	DeviceID      []string

	// Unified, source-agnostic filters used by the audit log UI.
	//
	//   Actor     matches user_id OR device_id (users and enrolled devices).
	//   Operation matches MCP call_type; local-agent rows have the implicit operation tools/call.
	//   MCPServer matches MCP mcp_id/mcp_server_display_name, or a local-agent row's MCP parent.
	//   Tool      matches MCP call_identifier or a local-agent action_name.
	//   Outcome   matches the normalized outcome (success/failure/denied/timeout/unknown); MCP rows
	//             are classified from response_status/error the same way ClassifyMCPOutcome does.
	//   Client    matches MCP client_name or local-agent agent_provider.
	Actor     []string
	Operation []string
	MCPServer []string
	Tool      []string
	Outcome   []string
	Client    []string

	// Query searches the non-sensitive text columns of every selected source and matching user
	// display names.
	Query     string
	StartTime time.Time
	EndTime   time.Time
	Limit     int
	Offset    int
	// SortBy accepts timestamp, event_type, outcome, and duration for mixed queries. A single-source
	// query may additionally use that source's allowlisted storage columns.
	SortBy string
	// SortOrder accepts asc or desc. Empty defaults to descending.
	SortOrder string
}

// MCPUsageStatsOptions represents options for querying MCP usage statistics
type MCPUsageStatsOptions struct {
	MCPID                      string
	PowerUserWorkspaceID       []string // Workspace filtering support (same as audit logs)
	OwnServerMCPIDs            []string // MCPIDs for user's own servers (union with PowerUserWorkspaceID)
	UserIDs                    []string
	MCPServerDisplayNames      []string
	MCPServerCatalogEntryNames []string
	StartTime                  time.Time
	EndTime                    time.Time
}

func (c *Client) insertMCPAuditLogs(ctx context.Context, logs []types.MCPAuditLog) error {
	if len(logs) == 0 {
		return nil
	}

	// Separate logs into three categories
	toInsert := make([]types.MCPAuditLog, 0, len(logs)/2)
	responseOnlyLogs := make([]types.MCPAuditLog, 0, len(logs)/2)

	for _, log := range logs {
		// Convert timestamp to UTC for consistency
		log.CreatedAt = log.CreatedAt.UTC()
		log.NormalizeMCPFields()
		if err := log.ValidateSourceFields(); err != nil {
			return fmt.Errorf("invalid audit log source fields: %w", err)
		}
		mcp := log.MCP()

		if !mcp.ResponseReceived {
			// Request-only logs
			toInsert = append(toInsert, log)
		} else if len(mcp.RequestBody) > 0 {
			// Complete logs (has both request and response data)
			toInsert = append(toInsert, log)
		} else {
			// Response-only logs (need to find and update existing request)
			responseOnlyLogs = append(responseOnlyLogs, log)
		}
	}

	now := time.Now().UTC()
	defer c.endPendingAuditBodies(logs)
	sharedBodies, err := c.prepareAuditBodiesForStore(ctx, logs, now)
	if err != nil {
		return err
	}

	// Use a transaction to ensure atomicity
	err = c.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Shared bodies go first so no committed row references a body that was not written.
		if err := storeAuditBodies(tx, sharedBodies); err != nil {
			return fmt.Errorf("failed to store shared audit log bodies: %w", err)
		}

		// Insert request-only and complete logs in batches
		if len(toInsert) > 0 {
			if err := tx.CreateInBatches(toInsert, 100).Error; err != nil {
				return fmt.Errorf("failed to insert audit logs: %w", err)
			}
		}

		// Process response-only logs
		for _, responseLog := range responseOnlyLogs {
			responseMCP := responseLog.MCP()
			// Find and lock the pending request from the same proxied HTTP exchange.
			// Legacy cross-request responses do not have an exchange ID, so they
			// continue to use protocol session metadata as a fallback.
			query := tx.Where("request_id = ? AND mcp_id = ? AND user_id = ? AND response_received = ? AND source_type = ?",
				responseMCP.RequestID, responseMCP.MCPID, responseLog.UserID, false, types2.AuditLogSourceTypeMCP)
			if responseMCP.ProxyExchangeID != "" {
				query = query.Where("proxy_exchange_id = ?", responseMCP.ProxyExchangeID)
			} else if responseMCP.SessionID == "" {
				query = query.Where("COALESCE(session_id, '') = ''")
			} else {
				query = query.Where("session_id = ? OR (COALESCE(session_id, '') = '' AND call_type = ?)",
					responseMCP.SessionID, "initialize")
			}
			var existingLog types.MCPAuditLog
			err := query.
				Clauses(clause.Locking{Strength: "UPDATE"}).
				Order(clause.Expr{SQL: "CASE WHEN session_id = ? THEN 0 ELSE 1 END", Vars: []any{responseMCP.SessionID}}).
				Order("created_at DESC").
				First(&existingLog).Error

			if err == nil {
				existingMCP := existingLog.MCP()
				// Found matching request - update with response data
				updates := map[string]any{
					"response_received": true,
				}

				// Update response-specific fields if they have values
				if len(responseMCP.MutatedRequestBody) > 0 {
					updates["mutated_request_body"] = responseMCP.MutatedRequestBody
					updates["request_mutated"] = true
				}
				if len(responseMCP.ResponseBody) > 0 {
					updates["response_body"] = responseMCP.ResponseBody
				}
				if len(responseMCP.OriginalResponseBody) > 0 {
					updates["original_response_body"] = responseMCP.OriginalResponseBody
					updates["response_mutated"] = true
				}
				if len(responseMCP.ResponseHeaders) > 0 {
					updates["response_headers"] = responseMCP.ResponseHeaders
				}
				if responseMCP.ResponseStatus != 0 {
					updates["response_status"] = responseMCP.ResponseStatus
				}
				if responseMCP.Error != "" {
					updates["error"] = responseMCP.Error
				}
				if len(responseMCP.WebhookStatuses) > 0 {
					updates["webhook_statuses"] = append(existingMCP.WebhookStatuses, responseMCP.WebhookStatuses...)
				}
				if len(responseMCP.AuthorizationContexts) > 0 && len(existingMCP.AuthorizationContexts) == 0 {
					// Authorization runs on requests, so a response entry carries contexts only
					// when its request entry was not written separately. Already encoded.
					updates[mcpAuditLogAuthorizationContextsColumn] = responseMCP.AuthorizationContexts
				}
				if existingLog.UserID == "" {
					updates["user_id"] = responseLog.UserID
				}
				if existingLog.ClientIP == "" {
					updates["client_ip"] = responseLog.ClientIP
				}
				if existingMCP.ClientName == "" {
					updates["client_name"] = responseMCP.ClientName
				}
				if existingMCP.ClientVersion == "" {
					updates["client_version"] = responseMCP.ClientVersion
				}
				if existingMCP.SessionID == "" && responseMCP.SessionID != "" {
					updates["session_id"] = responseMCP.SessionID
				}

				// Calculate processing time as difference between response and request timestamps
				updates["processing_time_ms"] = responseLog.CreatedAt.Sub(existingLog.CreatedAt).Milliseconds()

				// Update the existing log
				if err := tx.Model(&existingLog).Updates(updates).Error; err != nil {
					return fmt.Errorf("failed to update audit log with response data: %w", err)
				}
			} else if errors.Is(err, gorm.ErrRecordNotFound) {
				// No matching request found - insert as new record
				if err := tx.Create(&responseLog).Error; err != nil {
					return fmt.Errorf("failed to insert orphaned response audit log: %w", err)
				}
			} else {
				// Database error
				return fmt.Errorf("failed to query for existing audit log: %w", err)
			}
		}

		return nil
	})
	return err
}

// InsertLocalAgentAuditLogs persists completed local-agent tool-call audit logs.
// Duplicate idempotency keys are treated as successful no-ops for transport retries.
// When MCP audit logging is disabled, logs are discarded without error so
// devices do not retry them. The submit handler validates them beforehand.
func (c *Client) InsertLocalAgentAuditLogs(ctx context.Context, logs []types.MCPAuditLog) error {
	if len(logs) == 0 || !c.MCPAuditLogEnabled() {
		return nil
	}

	toInsert := make([]types.MCPAuditLog, 0, len(logs))
	for i := range logs {
		log := logs[i]
		log.CreatedAt = log.CreatedAt.UTC()
		if log.SourceType != types2.AuditLogSourceTypeLocalAgentToolCall {
			return fmt.Errorf("local agent audit log source type is required")
		}
		if err := log.ValidateSourceFields(); err != nil {
			return fmt.Errorf("invalid local agent audit log source fields: %w", err)
		}
		if err := c.encryptMCPAuditLog(ctx, &log); err != nil {
			return fmt.Errorf("failed to encrypt local agent audit log: %w", err)
		}
		toInsert = append(toInsert, log)
	}

	return c.db.WithContext(ctx).
		Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "idempotency_key"}},
			DoNothing: true,
		}).
		CreateInBatches(toInsert, 100).Error
}

// GetMCPAuditLogs retrieves a single, globally ordered page of audit rows from the selected
// sources. An empty SourceTypes selection preserves the MCP-only default. Mixed-source queries use
// each source's effective event time before applying one count, order, limit, and offset window.
// ScheduledExport instead uses server update time and skips the total count for keyset pages.
// Sensitive payload fields are blanked unless WithRequestAndResponse is true.
func (c *Client) GetMCPAuditLogs(ctx context.Context, opts MCPAuditLogOptions) ([]types.MCPAuditLog, int64, error) {
	sources := auditlog.NormalizeSourceTypes(opts.SourceTypes)
	if err := ValidateAuditLogOptions(opts, sources); err != nil {
		return nil, 0, err
	}

	db, eventTime, err := c.auditLogBaseQuery(ctx, opts, sources)
	if err != nil {
		return nil, 0, err
	}

	if hasMCPAuditLogFilters(opts) {
		db = applyMCPAuditLogFilters(db.Where("source_type = ?", types2.AuditLogSourceTypeMCP), opts)
	} else if hasLocalAgentAuditLogFilters(opts) {
		db = applyLocalAgentAuditLogFilters(db.Where("source_type = ?", types2.AuditLogSourceTypeLocalAgentToolCall), opts)
	}

	db = applyUnifiedAuditLogFilters(db, opts)

	// When payloads aren't requested, avoid reading/transferring the large sensitive columns that
	// prepareAuditLogPayload would blank anyway. The list view drops headers too.
	if columns := mcpAuditLogOmittedColumns(opts.WithRequestAndResponse, false, opts.AuthorizationContexts); len(columns) > 0 {
		db = db.Omit(columns...)
	}

	var total int64
	if opts.ScheduledExport != nil {
		db = db.Order("id ASC")
	} else {
		if err := db.Count(&total).Error; err != nil {
			return nil, 0, err
		}
		sortExpression, err := auditLogSortExpression(opts, sources, eventTime)
		if err != nil {
			return nil, 0, err
		}
		order := "DESC"
		if opts.SortOrder == "asc" {
			order = "ASC"
		}
		db = db.Order(sortExpression + " " + order)
		if sortExpression != eventTime {
			db = db.Order(eventTime + " " + order)
		}
		db = db.Order("id " + order)
	}
	if opts.Limit > 0 {
		db = db.Limit(opts.Limit)
	}
	if opts.Offset > 0 {
		db = db.Offset(opts.Offset)
	}

	var logs []types.MCPAuditLog
	if err := db.Find(&logs).Error; err != nil {
		return nil, 0, err
	}
	if err := c.enrichMCPAuditLogAPIKeyRevocation(ctx, logs); err != nil {
		return nil, 0, err
	}
	if err := c.prepareAuditLogPayloads(ctx, logs, opts.WithRequestAndResponse, opts.AuthorizationContexts); err != nil {
		return nil, 0, err
	}
	return logs, total, nil
}

// auditLogBaseQuery applies the source, search, shared-column, time, and duration filters common
// to audit-log list and filter-option queries. It also returns the effective event-time expression
// used by the time filters so list queries can reuse it for ordering. Callers add source-specific
// and unified filters.
func (c *Client) auditLogBaseQuery(ctx context.Context, opts MCPAuditLogOptions, sources []types2.AuditLogSourceType) (*gorm.DB, string, error) {
	db := c.db.WithContext(ctx).Model(&types.MCPAuditLog{}).Where("source_type IN ?", sources)
	db = applySharedAuditLogFilters(db, opts)
	if opts.Query != "" {
		var err error
		if db, err = c.applyAuditLogSearch(ctx, db, opts.Query); err != nil {
			return nil, "", err
		}
	}

	eventTime := auditLogEventTimeExpression(sources)
	if opts.ScheduledExport != nil {
		db = applyScheduledAuditLogQuery(db, opts.ScheduledExport, opts.StartTime, opts.EndTime)
	} else {
		if !opts.StartTime.IsZero() {
			db = db.Where(eventTime+" >= ?", opts.StartTime.UTC())
		}
		if !opts.EndTime.IsZero() {
			db = db.Where(eventTime+" < ?", opts.EndTime.UTC())
		}
	}
	if opts.ProcessingTimeMin > 0 {
		db = db.Where("NULLIF(CASE WHEN source_type = ? THEN duration_ms ELSE processing_time_ms END, 0) >= ?",
			types2.AuditLogSourceTypeLocalAgentToolCall, opts.ProcessingTimeMin)
	}
	if opts.ProcessingTimeMax > 0 {
		db = db.Where("NULLIF(CASE WHEN source_type = ? THEN duration_ms ELSE processing_time_ms END, 0) <= ?",
			types2.AuditLogSourceTypeLocalAgentToolCall, opts.ProcessingTimeMax)
	}
	return db, eventTime, nil
}

// ValidateAuditLogOptions verifies source selection, source-specific filter compatibility, and sort
// parameters. If sources is empty, validation uses opts.SourceTypes and applies the MCP-only default
// when that field is also empty. Validation does not perform any authorization checks; callers must
// authorize the selected sources separately.
func ValidateAuditLogOptions(opts MCPAuditLogOptions, sources []types2.AuditLogSourceType) error {
	if len(sources) == 0 {
		sources = auditlog.NormalizeSourceTypes(opts.SourceTypes)
	}
	for _, source := range sources {
		if source != types2.AuditLogSourceTypeMCP && source != types2.AuditLogSourceTypeLocalAgentToolCall {
			return fmt.Errorf("invalid audit log source type %q", source)
		}
	}
	hasMCP, hasLocal := hasMCPAuditLogFilters(opts), hasLocalAgentAuditLogFilters(opts)
	if hasMCP && hasLocal {
		return errors.New("MCP and local-agent-specific audit log filters cannot be combined")
	}
	// Source-specific filters narrow the query to a single source, so combining them with a
	// multi-source selection would silently drop the other source's rows. Require the caller to
	// scope the selection to the one source those filters apply to.
	if (hasMCP || hasLocal) && len(sources) > 1 {
		return errors.New("source-specific audit log filters require selecting a single audit log source")
	}
	if hasMCP && !slices.Contains(sources, types2.AuditLogSourceTypeMCP) {
		return errors.New("MCP-specific filters require the MCP audit log source")
	}
	if hasLocal && !slices.Contains(sources, types2.AuditLogSourceTypeLocalAgentToolCall) {
		return errors.New("local-agent-specific filters require the local-agent audit log source")
	}
	if opts.SortOrder != "" && opts.SortOrder != "asc" && opts.SortOrder != "desc" {
		return fmt.Errorf("invalid audit log sort direction %q", opts.SortOrder)
	}
	eventTime := auditLogEventTimeExpression(sources)
	_, err := auditLogSortExpression(opts, sources, eventTime)
	return err
}

func hasMCPAuditLogFilters(opts MCPAuditLogOptions) bool {
	return len(opts.PowerUserWorkspaceID) > 0 || len(opts.OwnServerMCPIDs) > 0 || len(opts.MCPID) > 0 ||
		len(opts.MCPServerDisplayName) > 0 || len(opts.MCPServerCatalogEntryName) > 0 || len(opts.CallType) > 0 ||
		len(opts.CallIdentifier) > 0 || len(opts.ClientName) > 0 || len(opts.ClientVersion) > 0 || len(opts.ResponseStatus) > 0
}

func hasLocalAgentAuditLogFilters(opts MCPAuditLogOptions) bool {
	return len(opts.AgentProvider) > 0 || len(opts.Status) > 0 || len(opts.ToolName) > 0 || len(opts.ToolKind) > 0 || len(opts.DeviceID) > 0
}

func applySharedAuditLogFilters(db *gorm.DB, opts MCPAuditLogOptions) *gorm.DB {
	if len(opts.APIKeyID) > 0 {
		db = db.Where("api_key_id IN ?", opts.APIKeyID)
	}
	if len(opts.UserID) > 0 {
		db = db.Where("user_id IN ?", opts.UserID)
	}
	if len(opts.SessionID) > 0 {
		db = db.Where("session_id IN ?", opts.SessionID)
	}
	if len(opts.ClientIP) > 0 {
		db = db.Where("client_ip IN ?", opts.ClientIP)
	}
	return db
}

func applyMCPAuditLogFilters(db *gorm.DB, opts MCPAuditLogOptions) *gorm.DB {
	if len(opts.PowerUserWorkspaceID) > 0 || len(opts.OwnServerMCPIDs) > 0 {
		var conditions []string
		var args []any
		if len(opts.PowerUserWorkspaceID) > 0 {
			conditions, args = append(conditions, "power_user_workspace_id IN ?"), append(args, opts.PowerUserWorkspaceID)
		}
		if len(opts.OwnServerMCPIDs) > 0 {
			conditions, args = append(conditions, "mcp_id IN ?"), append(args, opts.OwnServerMCPIDs)
		}
		db = db.Where("("+strings.Join(conditions, " OR ")+")", args...)
	}
	for _, filter := range []struct {
		column string
		values []string
	}{
		{"mcp_id", opts.MCPID}, {"mcp_server_display_name", opts.MCPServerDisplayName},
		{"mcp_server_catalog_entry_name", opts.MCPServerCatalogEntryName}, {"call_type", opts.CallType},
		{"call_identifier", opts.CallIdentifier}, {"client_name", opts.ClientName},
		{"client_version", opts.ClientVersion}, {"response_status", opts.ResponseStatus},
	} {
		if len(filter.values) > 0 {
			db = db.Where(filter.column+" IN ?", filter.values)
		}
	}
	return db
}

func applyLocalAgentAuditLogFilters(db *gorm.DB, opts MCPAuditLogOptions) *gorm.DB {
	for _, filter := range []struct {
		column string
		values []string
	}{
		{"agent_provider", opts.AgentProvider}, {"outcome_status", opts.Status}, {"action_name", opts.ToolName},
		{"action_kind", opts.ToolKind}, {"device_id", opts.DeviceID},
	} {
		if len(filter.values) > 0 {
			db = db.Where(filter.column+" IN ?", filter.values)
		}
	}
	return db
}

// applyUnifiedAuditLogFilters applies the source-agnostic filters used by the audit logs UI.
// Each predicate is guarded by source_type so a single filter value resolves to the correct column
// for MCP rows and for local-agent rows, making the filters safe on mixed-source queries. These are
// additive to the source-specific filters; the export path uses the source-specific fields instead.
func applyUnifiedAuditLogFilters(db *gorm.DB, opts MCPAuditLogOptions) *gorm.DB {
	// Actor: an Obot user (user_id, both sources) or an enrolled device (device_id, local-agent).
	if len(opts.Actor) > 0 {
		db = db.Where("(user_id IN ? OR device_id IN ?)", opts.Actor, opts.Actor)
	}
	// Operation: MCP call_type; local-agent tool calls have the implicit operation "tools/call".
	if len(opts.Operation) > 0 {
		conditions := []string{"(source_type = ? AND call_type IN ?)"}
		args := []any{types2.AuditLogSourceTypeMCP, opts.Operation}
		if slices.Contains(opts.Operation, "tools/call") {
			conditions = append(conditions, "source_type = ?")
			args = append(args, types2.AuditLogSourceTypeLocalAgentToolCall)
		}
		db = db.Where("("+strings.Join(conditions, " OR ")+")", args...)
	}
	// MCP server identifier: the server for MCP rows, or a local-agent row's MCP parent target.
	if len(opts.MCPServer) > 0 {
		db = db.Where("((source_type = ? AND (mcp_id IN ? OR mcp_server_display_name IN ?)) OR (source_type = ? AND target_parent_name IN ?))",
			types2.AuditLogSourceTypeMCP, opts.MCPServer, opts.MCPServer,
			types2.AuditLogSourceTypeLocalAgentToolCall, opts.MCPServer)
	}
	// Tool identifier: MCP call_identifier or local-agent action_name.
	if len(opts.Tool) > 0 {
		db = db.Where("((source_type = ? AND call_identifier IN ?) OR (source_type = ? AND action_name IN ?))",
			types2.AuditLogSourceTypeMCP, opts.Tool,
			types2.AuditLogSourceTypeLocalAgentToolCall, opts.Tool)
	}
	// Client: MCP client name or local-agent runtime provider.
	if len(opts.Client) > 0 {
		db = db.Where("((source_type = ? AND client_name IN ?) OR (source_type = ? AND agent_provider IN ?))",
			types2.AuditLogSourceTypeMCP, opts.Client,
			types2.AuditLogSourceTypeLocalAgentToolCall, opts.Client)
	}
	// Outcome: normalized status. Local-agent rows store it directly; MCP rows are classified from
	// their HTTP status/error the same way ClassifyMCPOutcome (pkg/auditlog) does.
	if len(opts.Outcome) > 0 {
		db = applyOutcomeAuditLogFilter(db, opts.Outcome)
	}
	return db
}

// mcpOutcomeStatusPredicate returns the SQL predicate selecting MCP rows whose classified outcome
// equals status, mirroring ClassifyMCPOutcome. It returns "" for an unrecognized status so callers
// can skip it. Ranges are kept in sync with pkg/auditlog.ClassifyMCPOutcome.
func mcpOutcomeStatusPredicate(status string) string {
	switch types2.AuditLogOutcomeStatus(status) {
	case types2.AuditLogOutcomeStatusSuccess:
		return "response_status BETWEEN 1 AND 399"
	case types2.AuditLogOutcomeStatusDenied:
		return "response_status IN (401, 403)"
	case types2.AuditLogOutcomeStatusTimeout:
		return "response_status IN (408, 504)"
	case types2.AuditLogOutcomeStatusFailure:
		return "((error <> '' OR response_status >= 400) AND response_status NOT IN (401, 403, 408, 504))"
	case types2.AuditLogOutcomeStatusUnknown:
		return "(response_status <= 0 AND (error IS NULL OR error = ''))"
	default:
		return ""
	}
}

// applyOutcomeAuditLogFilter filters by normalized outcome across both sources: local-agent rows by
// their stored outcome_status, MCP rows by classifying response_status/error.
func applyOutcomeAuditLogFilter(db *gorm.DB, outcomes []string) *gorm.DB {
	var (
		parts []string
		args  []any
	)

	var mcpPredicates []string
	for _, outcome := range outcomes {
		if predicate := mcpOutcomeStatusPredicate(outcome); predicate != "" {
			mcpPredicates = append(mcpPredicates, predicate)
		}
	}
	if len(mcpPredicates) > 0 {
		parts = append(parts, "(source_type = ? AND ("+strings.Join(mcpPredicates, " OR ")+"))")
		args = append(args, types2.AuditLogSourceTypeMCP)
	}

	parts = append(parts, "(source_type = ? AND outcome_status IN ?)")
	args = append(args, types2.AuditLogSourceTypeLocalAgentToolCall, outcomes)

	return db.Where("("+strings.Join(parts, " OR ")+")", args...)
}

func (c *Client) applyAuditLogSearch(ctx context.Context, db *gorm.DB, queryValue string) (*gorm.DB, error) {
	users, err := c.UsersIncludeDeleted(ctx, types.UserQuery{})
	if err != nil {
		return nil, fmt.Errorf("failed to get users: %w", err)
	}
	var userIDs []string
	for _, user := range users {
		if strings.Contains(strings.ToLower(user.DisplayName), strings.ToLower(queryValue)) {
			userIDs = append(userIDs, strconv.FormatUint(uint64(user.ID), 10))
		}
	}
	like := "LIKE"
	if db.Name() == "postgres" {
		like = "ILIKE"
	}
	columns := []string{
		"mcp_id", "mcp_server_display_name", "mcp_server_catalog_entry_name", "client_name", "client_version",
		"client_ip", "call_type", "call_identifier", "error", "session_id", "request_id", "user_agent",
		"agent_provider", "agent_version", "cli_name", "cli_version", "outcome_status", "outcome_reason", "action_name",
		"action_kind", "target_name", "target_parent_name", "tool_use_id", "turn_id", "device_id", "os", "architecture",
		"model", "model_id", "permission_mode", "git_commit",
	}
	parts := []string{"user_id IN ?"}
	args := []any{userIDs}
	for _, column := range columns {
		parts = append(parts, column+" "+like+" ?")
		args = append(args, "%"+queryValue+"%")
	}
	if status, err := strconv.Atoi(queryValue); err == nil {
		parts, args = append(parts, "response_status = ?"), append(args, status)
	}
	return db.Where("("+strings.Join(parts, " OR ")+")", args...), nil
}

func auditLogSortExpression(opts MCPAuditLogOptions, sources []types2.AuditLogSourceType, eventTime string) (string, error) {
	sortBy := opts.SortBy
	if sortBy == "" || sortBy == "timestamp" {
		return eventTime, nil
	}
	switch sortBy {
	case "event_type":
		return "CASE source_type WHEN 'mcp' THEN 0 ELSE 1 END", nil
	case "duration":
		return "CASE WHEN source_type = 'local_agent_tool_call' THEN duration_ms ELSE processing_time_ms END", nil
	}
	if len(sources) != 1 {
		return "", fmt.Errorf("sort key %q is not supported for mixed audit logs", sortBy)
	}
	if sources[0] == types2.AuditLogSourceTypeMCP {
		if column, ok := mcpAuditLogSortColumns[sortBy]; ok {
			return column, nil
		}
	} else if column, ok := localAgentAuditLogSortColumns[sortBy]; ok {
		return column, nil
	}
	return "", fmt.Errorf("invalid audit log sort key %q", sortBy)
}

func auditLogEventTimeExpression(sources []types2.AuditLogSourceType) string {
	if len(sources) == 1 {
		if sources[0] == types2.AuditLogSourceTypeLocalAgentToolCall {
			return "occurred_at"
		}
		return "created_at"
	}
	return effectiveAuditLogTimeSQL
}

// prepareAuditLogPayloads keeps only each row's own source fields, then either restores the
// payloads of the whole page together, so shared bodies are loaded once, or blanks them. The
// authorization evaluations are restored and limited to what the reader may see on their own.
func (c *Client) prepareAuditLogPayloads(ctx context.Context, logs []types.MCPAuditLog, includePayload bool, contexts types.AuthorizationContextAccess) error {
	toDecrypt := make([]*types.MCPAuditLog, 0, len(logs))
	for i := range logs {
		log := &logs[i]
		if log.SourceType == types2.AuditLogSourceTypeLocalAgentToolCall {
			log.MCPFields = nil
			if !includePayload && log.LocalAgentToolCallFields != nil {
				blankLocalAgentSensitiveFields(log.LocalAgentToolCallFields)
			}
			if includePayload {
				toDecrypt = append(toDecrypt, log)
			}
			continue
		}
		log.LocalAgentToolCallFields = nil
		mcp := log.MCP()
		if !includePayload {
			mcp.RequestBody, mcp.MutatedRequestBody, mcp.ResponseBody, mcp.OriginalResponseBody = nil, nil, nil, nil
			mcp.RequestHeaders, mcp.ResponseHeaders = nil, nil
		}
		if contexts == types.AuthorizationContextsNone && !includePayload {
			mcp.AuthorizationContexts = nil
		}
		if includePayload || len(mcp.AuthorizationContexts) > 0 {
			toDecrypt = append(toDecrypt, log)
		}
	}
	if len(toDecrypt) > 0 {
		if err := c.decryptMCPAuditLogs(ctx, toDecrypt); err != nil {
			return fmt.Errorf("failed to decrypt audit logs: %w", err)
		}
	}
	for i := range logs {
		if mcp := logs[i].MCP(); mcp != nil && logs[i].SourceType != types2.AuditLogSourceTypeLocalAgentToolCall {
			mcp.AuthorizationContexts = limitAuthorizationContexts(mcp.AuthorizationContexts, contexts, includePayload)
		}
	}
	return nil
}

// limitAuthorizationContexts returns as much of the decoded authorization evaluations as the
// reader may see: each one's request only with payload access, and its admin reason and decision
// context only when access allows them.
func limitAuthorizationContexts(contexts json.RawMessage, access types.AuthorizationContextAccess, includePayload bool) json.RawMessage {
	if len(contexts) == 0 || (access == types.AuthorizationContextsNone && !includePayload) {
		return nil
	}
	var entries []types.MCPAuthorizationContext
	if json.Unmarshal(contexts, &entries) != nil {
		return nil
	}
	limited := make([]types.MCPAuthorizationContext, 0, len(entries))
	for _, entry := range entries {
		kept := types.MCPAuthorizationContext{FilterID: entry.FilterID, EvaluationID: entry.EvaluationID}
		if includePayload {
			kept.Request = entry.Request
		}
		if access == types.AuthorizationContextsVisible {
			kept.AdminReason, kept.Context = entry.AdminReason, entry.Context
		}
		if len(kept.Request) > 0 || len(kept.Context) > 0 || kept.AdminReason != "" {
			limited = append(limited, kept)
		}
	}
	if len(limited) == 0 {
		return nil
	}
	data, err := json.Marshal(limited)
	if err != nil {
		return nil
	}
	return data
}

// blankLocalAgentSensitiveFields clears the encrypted/sensitive local-agent fields so metadata can
// be returned to callers without exposing payloads.
func blankLocalAgentSensitiveFields(local *types.LocalAgentToolCallAuditLogFields) {
	local.OutcomeError = ""
	local.Hostname = ""
	local.LocalUsername = ""
	local.ReportedUserEmail = ""
	local.CWD = ""
	local.GitRoot = ""
	local.GitRemotes = nil
	local.GitBranch = ""
	local.TranscriptPath = ""
	local.RequestBody = nil
	local.ResponseBody = nil
	local.RawEvent = nil
}

// mcpAuditLogOmittedColumns lists the columns a read leaves out of the SELECT, so they are never
// read from or transferred by the DB: the large/sensitive payload columns when payloads are not
// requested, the header columns unless keepHeaders, and the authorization evaluations when the
// reader may see none of them. It mirrors what prepareAuditLogPayloads and
// blankLocalAgentSensitiveFields blank; that blanking is retained as a safety net.
func mcpAuditLogOmittedColumns(includePayload, keepHeaders bool, contexts types.AuthorizationContextAccess) []string {
	var columns []string
	if !includePayload {
		columns = append(columns, mcpAuditLogSensitiveColumns...)
		if !keepHeaders {
			columns = append(columns, mcpAuditLogHeaderColumns...)
		}
	}
	if contexts == types.AuthorizationContextsNone && !includePayload {
		columns = append(columns, mcpAuditLogAuthorizationContextsColumn)
	}
	return columns
}

// omitMCPAuditLogSensitiveFields excludes the large/sensitive payload columns, and the authorization
// decision contexts, from the SELECT. keepHeaders leaves the MCP header columns selected,
// matching GetMCPAuditLog's detail view which returns redacted headers.
func omitMCPAuditLogSensitiveFields(db *gorm.DB, keepHeaders bool) *gorm.DB {
	return db.Omit(mcpAuditLogOmittedColumns(false, keepHeaders, types.AuthorizationContextsNone)...)
}

// GetMCPAuditLog retrieves a single MCP audit log by ID
// contexts is whether to return authorization filters' admin reasons and contexts, independently of
// withRequestAndResponse; callers must check the reader's role before raising it.
func (c *Client) GetMCPAuditLog(ctx context.Context, id uint, withRequestAndResponse bool, contexts types.AuthorizationContextAccess) (*types.MCPAuditLog, error) {
	var log types.MCPAuditLog

	db := c.db.WithContext(ctx).Model(&types.MCPAuditLog{})
	// Avoid reading/transferring the large sensitive columns that get blanked below. Headers are
	// kept: the detail view returns them with sensitive values redacted.
	if columns := mcpAuditLogOmittedColumns(withRequestAndResponse, true, contexts); len(columns) > 0 {
		db = db.Omit(columns...)
	}

	if err := db.Where("id = ?", id).First(&log).Error; err != nil {
		return nil, err
	}
	logs := []types.MCPAuditLog{log}
	if err := c.enrichMCPAuditLogAPIKeyRevocation(ctx, logs); err != nil {
		return nil, err
	}
	log = logs[0]
	if log.SourceType == types2.AuditLogSourceTypeLocalAgentToolCall {
		log.MCPFields = nil
	} else {
		log.LocalAgentToolCallFields = nil
	}

	// Decrypt if requested
	if err := c.decryptMCPAuditLog(ctx, &log); err != nil {
		return nil, fmt.Errorf("failed to decrypt MCP audit log: %w", err)
	}
	if !withRequestAndResponse {
		mcp := log.MCP()
		if mcp != nil {
			// Blank out encrypted fields
			mcp.RequestBody = nil
			mcp.MutatedRequestBody = nil
			mcp.ResponseBody = nil
			mcp.OriginalResponseBody = nil
			// Request and response headers are intentionally kept non-nil, since sensitive values are redacted
		}
		if local := log.LocalAgentToolCallFields; local != nil {
			blankLocalAgentSensitiveFields(local)
		}
	}

	if mcp := log.MCP(); mcp != nil {
		mcp.AuthorizationContexts = limitAuthorizationContexts(mcp.AuthorizationContexts, contexts, withRequestAndResponse)
	}

	return &log, nil
}

// isUnifiedFilterOption reports whether option is one of the reworked UI's source-agnostic filters.
func isUnifiedFilterOption(option string) bool {
	_, ok := auditLogUnifiedFilterOptionExpr[option]
	return ok
}

// getUnifiedAuditLogFilterOptions returns the distinct values for a source-agnostic UI filter,
// computed per row from the appropriate source column via a CASE expression and unioned across
// sources. It applies the same scope, time, and (other) unified filters as the list query.
func (c *Client) getUnifiedAuditLogFilterOptions(ctx context.Context, option string, opts MCPAuditLogOptions) ([]string, error) {
	expr := auditLogUnifiedFilterOptionExpr[option]
	sources := auditlog.NormalizeSourceTypes(opts.SourceTypes)

	db, _, err := c.auditLogBaseQuery(ctx, opts, sources)
	if err != nil {
		return nil, err
	}

	// Authorized scope (role-based own-server / workspace, and embedded-view server props). Reusing
	// applyMCPAuditLogFilters with a scope-only options value keeps the scope predicates identical to
	// the list query; the source-specific filter columns are empty here so they add nothing.
	db = applyMCPAuditLogFilters(db, MCPAuditLogOptions{
		PowerUserWorkspaceID:      opts.PowerUserWorkspaceID,
		OwnServerMCPIDs:           opts.OwnServerMCPIDs,
		MCPID:                     opts.MCPID,
		MCPServerDisplayName:      opts.MCPServerDisplayName,
		MCPServerCatalogEntryName: opts.MCPServerCatalogEntryName,
	})

	// Other active unified filters narrow the options; the caller removes the current filter's own key.
	db = applyUnifiedAuditLogFilters(db, opts)

	db = db.Where(expr+" <> ?", "")

	q := db.Distinct().Select(expr + " AS value").Order(expr)
	if opts.Limit > 0 {
		q = q.Limit(opts.Limit)
	}

	var result []string
	return result, q.Scan(&result).Error
}

// GetAuditLogFilterOptions returns distinct values for an allowed audit-log filter column under
// the same source, scope, common-filter, and time constraints used by the list query. The caller
// must validate option against its public allowlist before calling this method.
func (c *Client) GetAuditLogFilterOptions(ctx context.Context, option string, opts MCPAuditLogOptions, exclude ...any) ([]string, error) {
	sources := auditlog.NormalizeSourceTypes(opts.SourceTypes)
	if err := ValidateAuditLogOptions(opts, sources); err != nil {
		return nil, err
	}
	if isUnifiedFilterOption(option) {
		return c.getUnifiedAuditLogFilterOptions(ctx, option, opts)
	}
	if len(sources) > 1 && !hasMCPAuditLogFilters(opts) && !hasLocalAgentAuditLogFilters(opts) &&
		(option == "user_id" || option == "session_id" || option == "client_ip") {
		return c.getMixedAuditLogFilterOptions(ctx, option, opts, exclude...)
	}
	if (len(sources) == 1 && sources[0] == types2.AuditLogSourceTypeLocalAgentToolCall) ||
		(len(sources) > 1 && (hasLocalAgentAuditLogFilters(opts) || isLocalAgentFilterOption(option))) {
		return c.getLocalAgentAuditLogFilterOptions(ctx, option, opts, exclude...)
	}

	db := c.db.WithContext(ctx).Model(&types.MCPAuditLog{}).Where("source_type = ?", types2.AuditLogSourceTypeMCP).Distinct(option)

	// Apply the same filters as GetMCPAuditLogs (excluding sorting, offset)
	db = applySharedAuditLogFilters(db, opts)
	if len(opts.MCPID) > 0 {
		db = db.Where("mcp_id IN (?)", opts.MCPID)
	}
	if len(opts.MCPServerDisplayName) > 0 {
		db = db.Where("mcp_server_display_name IN (?)", opts.MCPServerDisplayName)
	}
	if len(opts.MCPServerCatalogEntryName) > 0 {
		db = db.Where("mcp_server_catalog_entry_name IN (?)", opts.MCPServerCatalogEntryName)
	}
	if len(opts.CallType) > 0 {
		db = db.Where("call_type IN (?)", opts.CallType)
	}
	if len(opts.CallIdentifier) > 0 {
		db = db.Where("call_identifier IN (?)", opts.CallIdentifier)
	}
	if len(opts.ClientName) > 0 {
		db = db.Where("client_name IN (?)", opts.ClientName)
	}
	if len(opts.ClientVersion) > 0 {
		db = db.Where("client_version IN (?)", opts.ClientVersion)
	}
	if len(opts.ResponseStatus) > 0 {
		db = db.Where("response_status IN (?)", opts.ResponseStatus)
	}
	// Apply scope filtering (union of workspace servers OR own servers)
	if len(opts.PowerUserWorkspaceID) > 0 || len(opts.OwnServerMCPIDs) > 0 {
		var (
			conditions []string
			args       []any
		)

		if len(opts.PowerUserWorkspaceID) > 0 {
			conditions = append(conditions, "power_user_workspace_id IN (?)")
			args = append(args, opts.PowerUserWorkspaceID)
		}
		if len(opts.OwnServerMCPIDs) > 0 {
			conditions = append(conditions, "mcp_id IN (?)")
			args = append(args, opts.OwnServerMCPIDs)
		}

		db = db.Where(strings.Join(conditions, " OR "), args...)
	}
	if !opts.StartTime.IsZero() {
		db = db.Where("created_at >= ?", opts.StartTime.UTC())
	}
	if !opts.EndTime.IsZero() {
		db = db.Where("created_at < ?", opts.EndTime.UTC())
	}

	var result []string
	if len(exclude) != 0 {
		db = db.Where(option+" NOT IN ?", exclude)
	}
	if opts.Limit > 0 {
		// Ensure deterministic subset when using DISTINCT + LIMIT by ordering on the same option
		db = db.Order(option).Limit(opts.Limit)
	}
	return result, db.Select(option).Scan(&result).Error
}

func isLocalAgentFilterOption(option string) bool {
	_, ok := localAgentFilterOptionColumns[option]
	return ok
}

func (c *Client) getMixedAuditLogFilterOptions(ctx context.Context, option string, opts MCPAuditLogOptions, exclude ...any) ([]string, error) {
	db := c.db.WithContext(ctx).Model(&types.MCPAuditLog{}).
		Where("source_type IN ?", auditlog.NormalizeSourceTypes(opts.SourceTypes)).Distinct(option)
	db = applySharedAuditLogFilters(db, opts)
	if !opts.StartTime.IsZero() {
		db = db.Where("((source_type = ? AND created_at >= ?) OR (source_type = ? AND occurred_at >= ?))",
			types2.AuditLogSourceTypeMCP, opts.StartTime.UTC(), types2.AuditLogSourceTypeLocalAgentToolCall, opts.StartTime.UTC())
	}
	if !opts.EndTime.IsZero() {
		db = db.Where("((source_type = ? AND created_at < ?) OR (source_type = ? AND occurred_at < ?))",
			types2.AuditLogSourceTypeMCP, opts.EndTime.UTC(), types2.AuditLogSourceTypeLocalAgentToolCall, opts.EndTime.UTC())
	}
	if len(exclude) > 0 {
		db = db.Where(option+" NOT IN ?", exclude)
	}
	if opts.Limit > 0 {
		db = db.Order(option).Limit(opts.Limit)
	}
	var result []string
	return result, db.Select(option).Scan(&result).Error
}

// getLocalAgentAuditLogFilterOptions returns the distinct values for a local-agent filter column.
func (c *Client) getLocalAgentAuditLogFilterOptions(ctx context.Context, option string, opts MCPAuditLogOptions, exclude ...any) ([]string, error) {
	column := localAgentFilterOptionColumns[option]
	if column == "" {
		column = option
	}
	db := c.db.WithContext(ctx).Model(&types.MCPAuditLog{}).Where("source_type = ?", types2.AuditLogSourceTypeLocalAgentToolCall).Distinct(column)

	db = applySharedAuditLogFilters(db, opts)
	if len(opts.AgentProvider) > 0 {
		db = db.Where("agent_provider IN ?", opts.AgentProvider)
	}
	if len(opts.Status) > 0 {
		db = db.Where("outcome_status IN ?", opts.Status)
	}
	if len(opts.ToolName) > 0 {
		db = db.Where("action_name IN ?", opts.ToolName)
	}
	if len(opts.ToolKind) > 0 {
		db = db.Where("action_kind IN ?", opts.ToolKind)
	}
	if len(opts.DeviceID) > 0 {
		db = db.Where("device_id IN ?", opts.DeviceID)
	}
	if !opts.StartTime.IsZero() {
		db = db.Where("occurred_at >= ?", opts.StartTime.UTC())
	}
	if !opts.EndTime.IsZero() {
		db = db.Where("occurred_at < ?", opts.EndTime.UTC())
	}

	var result []string
	if len(exclude) != 0 {
		db = db.Where(column+" NOT IN ?", exclude)
	}
	if opts.Limit > 0 {
		db = db.Order(column).Limit(opts.Limit)
	}
	return result, db.Select(column).Scan(&result).Error
}

// GetMCPUsageStats retrieves usage statistics for MCP servers
func (c *Client) GetMCPUsageStats(ctx context.Context, opts MCPUsageStatsOptions) (types.MCPUsageStatsList, error) {
	type totalCallsAndUniqueUsers struct {
		TotalCalls  int64
		UniqueUsers int64
	}

	var (
		callsAndUsers totalCallsAndUniqueUsers
		stats         []types.MCPUsageStatItem
	)

	// Get basic stats for each server
	if err := c.db.WithContext(ctx).Transaction(func(base *gorm.DB) error {
		base = base.Model(&types.MCPAuditLog{}).Where("source_type = ?", types2.AuditLogSourceTypeMCP).Session(&gorm.Session{})
		tx := base.Where("created_at >= ? AND created_at < ?", opts.StartTime, opts.EndTime)

		if opts.MCPID != "" {
			tx = tx.Where("mcp_id = ?", opts.MCPID)
		}
		// Apply scope filtering (union of workspace servers OR own servers)
		if len(opts.PowerUserWorkspaceID) > 0 || len(opts.OwnServerMCPIDs) > 0 {
			var conditions []string
			var args []any

			if len(opts.PowerUserWorkspaceID) > 0 {
				conditions = append(conditions, "power_user_workspace_id IN (?)")
				args = append(args, opts.PowerUserWorkspaceID)
			}
			if len(opts.OwnServerMCPIDs) > 0 {
				conditions = append(conditions, "mcp_id IN (?)")
				args = append(args, opts.OwnServerMCPIDs)
			}

			tx = tx.Where(strings.Join(conditions, " OR "), args...)
		}
		if len(opts.UserIDs) > 0 {
			tx = tx.Where("user_id IN (?)", opts.UserIDs)
		}
		if len(opts.MCPServerDisplayNames) > 0 {
			tx = tx.Where("mcp_server_display_name IN (?)", opts.MCPServerDisplayNames)
		}
		if len(opts.MCPServerCatalogEntryNames) > 0 {
			tx = tx.Where("mcp_server_catalog_entry_name IN (?)", opts.MCPServerCatalogEntryNames)
		}

		type basicStats struct {
			MCPID                     string
			MCPServerDisplayName      string
			MCPServerCatalogEntryName string
		}

		if err := tx.Select("COUNT(*) AS total_calls, COUNT(DISTINCT user_id) AS unique_users").Scan(&callsAndUsers).Error; err != nil {
			return err
		}

		var basicStatsList []basicStats
		if err := tx.Select("mcp_id, mcp_server_display_name, mcp_server_catalog_entry_name").
			Group("mcp_id, mcp_server_display_name, mcp_server_catalog_entry_name").
			Scan(&basicStatsList).Error; err != nil {
			return err
		}

		var stat types.MCPUsageStatItem
		stats = make([]types.MCPUsageStatItem, 0, len(basicStatsList))
		// Build the full stats with tool call breakdown
		for _, basic := range basicStatsList {
			stat = types.MCPUsageStatItem{
				MCPID:                     basic.MCPID,
				MCPServerDisplayName:      basic.MCPServerDisplayName,
				MCPServerCatalogEntryName: basic.MCPServerCatalogEntryName,
			}

			// Get tool call items and build stats from them
			var toolItems []types.MCPToolCallStatsItem
			if err := base.
				Select("call_identifier as tool_name, created_at, user_id, processing_time_ms, response_status, error").
				Where("mcp_id = ? AND call_type = ? AND created_at >= ? AND created_at < ?",
					basic.MCPID, "tools/call", opts.StartTime, opts.EndTime).
				Where("call_identifier != ''").
				Scan(&toolItems).Error; err != nil {
				return err
			}

			// Build tool stats from items using a map for efficiency
			toolStatsMap := make(map[string][]types.MCPToolCallStatsItem)
			for _, item := range toolItems {
				toolStatsMap[item.ToolName] = append(toolStatsMap[item.ToolName], item)
			}

			// Convert map to slice of MCPToolCallStats
			var toolStats []types.MCPToolCallStats
			for toolName, items := range toolStatsMap {
				toolStats = append(toolStats, types.MCPToolCallStats{
					ToolName:  toolName,
					CallCount: int64(len(items)),
					Items:     items,
				})
			}

			// Get resource read breakdown for this server
			var resourceStats []types.MCPResourceReadStats
			if err := base.
				Select("call_identifier as resource_uri, COUNT(*) as read_count").
				Where("mcp_id = ? AND call_type = ? AND created_at >= ? AND created_at < ?",
					basic.MCPID, "resources/read", opts.StartTime, opts.EndTime).
				Where("call_identifier != ''").
				Group("call_identifier").
				Scan(&resourceStats).Error; err != nil {
				return err
			}

			// Get prompt read breakdown for this server
			var promptStats []types.MCPPromptReadStats
			if err := base.
				Select("call_identifier as prompt_name, COUNT(*) as read_count").
				Where("mcp_id = ? AND call_type = ? AND created_at >= ? AND created_at < ?",
					basic.MCPID, "prompts/get", opts.StartTime, opts.EndTime).
				Where("call_identifier != ''").
				Group("call_identifier").
				Scan(&promptStats).Error; err != nil {
				return err
			}

			stat.ToolCalls = toolStats
			stat.ResourceReads = resourceStats
			stat.PromptReads = promptStats
			stats = append(stats, stat)
		}

		return nil
	}); err != nil {
		return types.MCPUsageStatsList{}, err
	}

	return types.MCPUsageStatsList{
		TimeStart:   opts.StartTime,
		TimeEnd:     opts.EndTime,
		TotalCalls:  callsAndUsers.TotalCalls,
		UniqueUsers: callsAndUsers.UniqueUsers,
		Items:       stats,
	}, nil
}

// encryptMCPAuditLog puts log's payload fields into their stored form. Bodies are compressed and,
// for list responses, replaced by a reference to a shared body; that happens whether or not
// encryption is configured. The remaining sensitive fields are encrypted when it is.
//
// It changes the field structs log points to in place and must be applied to a captured entry
// exactly once: a second pass would encode the already encoded bodies again.
func (c *Client) encryptMCPAuditLog(ctx context.Context, log *types.MCPAuditLog) error {
	transformer := c.mcpAuditLogTransformer()
	dataCtx := mcpAuditLogDataCtx(log)

	if err := c.encodeMCPAuditLogBodies(ctx, transformer, dataCtx, log); err != nil {
		return err
	}
	if transformer == nil {
		return nil
	}

	if mcp := log.MCP(); mcp != nil {
		for _, field := range []*json.RawMessage{
			&mcp.RequestHeaders,
			&mcp.ResponseHeaders,
		} {
			if err := encryptRawMessageField(ctx, transformer, dataCtx, field); err != nil {
				return err
			}
		}
	}

	if local := log.LocalAgentToolCallFields; local != nil {
		for _, field := range []*string{
			&local.OutcomeError,
			&local.Hostname,
			&local.LocalUsername,
			&local.ReportedUserEmail,
			&local.CWD,
			&local.GitRoot,
			&local.GitBranch,
			&local.TranscriptPath,
		} {
			if err := encryptStringField(ctx, transformer, dataCtx, field); err != nil {
				return err
			}
		}

		if err := encryptStringSliceField(ctx, transformer, dataCtx, []string(local.GitRemotes)); err != nil {
			return err
		}
	}

	log.Encrypted = true

	return nil
}

func (c *Client) decryptMCPAuditLog(ctx context.Context, log *types.MCPAuditLog) error {
	return c.decryptMCPAuditLogs(ctx, []*types.MCPAuditLog{log})
}

// decryptMCPAuditLogs restores the payload fields of logs to what was captured. It handles the
// rows together so that a shared body referenced by several of them is loaded once.
//
// It stops at the first row with a field that cannot be decrypted: a legacy body, or a field such
// as the headers that every encrypted row keeps under per-row encryption. That fails the whole
// page or export batch either way, and an export batch has thousands of rows, so one row's error
// is reported rather than every one.
func (c *Client) decryptMCPAuditLogs(ctx context.Context, logs []*types.MCPAuditLog) error {
	var (
		transformer = c.mcpAuditLogTransformer()
		references  []pendingAuditBodyReference
		unavailable unavailableAuditBodies
	)
	defer unavailable.report()
	for _, log := range logs {
		dataCtx := mcpAuditLogDataCtx(log)
		logReferences, err := decodeMCPAuditLogBodies(ctx, transformer, dataCtx, log, &unavailable)
		if err == nil && log.Encrypted && transformer != nil {
			err = decryptMCPAuditLogFields(ctx, transformer, dataCtx, log)
		}
		if err != nil {
			return fmt.Errorf("audit log %d: %w", log.ID, err)
		}
		references = append(references, logReferences...)
	}
	return c.resolveAuditBodyReferences(ctx, transformer, references, &unavailable)
}

// decryptMCPAuditLogFields decrypts the sensitive fields of log other than its bodies.
func decryptMCPAuditLogFields(ctx context.Context, transformer value.Transformer, dataCtx value.Context, log *types.MCPAuditLog) error {
	var errs []error

	if mcp := log.MCP(); mcp != nil {
		errs = append(errs,
			decryptRawMessageField(ctx, transformer, dataCtx, &mcp.RequestHeaders),
			decryptRawMessageField(ctx, transformer, dataCtx, &mcp.ResponseHeaders),
		)
	}

	if local := log.LocalAgentToolCallFields; local != nil {
		errs = append(errs,
			decryptStringField(ctx, transformer, dataCtx, &local.OutcomeError),
			decryptStringField(ctx, transformer, dataCtx, &local.Hostname),
			decryptStringField(ctx, transformer, dataCtx, &local.LocalUsername),
			decryptStringField(ctx, transformer, dataCtx, &local.ReportedUserEmail),
			decryptStringField(ctx, transformer, dataCtx, &local.CWD),
			decryptStringField(ctx, transformer, dataCtx, &local.GitRoot),
			decryptStringSliceField(ctx, transformer, dataCtx, []string(local.GitRemotes)),
			decryptStringField(ctx, transformer, dataCtx, &local.GitBranch),
			decryptStringField(ctx, transformer, dataCtx, &local.TranscriptPath),
		)
	}

	return errors.Join(errs...)
}

func encryptRawMessageField(ctx context.Context, transformer value.Transformer, dataCtx value.Context, field *json.RawMessage) error {
	if len(*field) == 0 {
		return nil
	}
	b, err := transformer.TransformToStorage(ctx, *field, dataCtx)
	if err != nil {
		return err
	}
	*field = base64.StdEncoding.AppendEncode(nil, b)
	return nil
}

func decryptRawMessageField(ctx context.Context, transformer value.Transformer, dataCtx value.Context, field *json.RawMessage) error {
	if len(*field) == 0 {
		return nil
	}
	decoded := make([]byte, base64.StdEncoding.DecodedLen(len(*field)))
	n, err := base64.StdEncoding.Decode(decoded, *field)
	if err != nil {
		return err
	}
	out, _, err := transformer.TransformFromStorage(ctx, decoded[:n], dataCtx)
	if err != nil {
		return err
	}
	*field = out
	return nil
}

func encryptStringField(ctx context.Context, transformer value.Transformer, dataCtx value.Context, field *string) error {
	if *field == "" {
		return nil
	}
	b, err := transformer.TransformToStorage(ctx, []byte(*field), dataCtx)
	if err != nil {
		return err
	}
	*field = base64.StdEncoding.EncodeToString(b)
	return nil
}

func decryptStringField(ctx context.Context, transformer value.Transformer, dataCtx value.Context, field *string) error {
	if *field == "" {
		return nil
	}
	decoded := make([]byte, base64.StdEncoding.DecodedLen(len(*field)))
	n, err := base64.StdEncoding.Decode(decoded, []byte(*field))
	if err != nil {
		return err
	}
	out, _, err := transformer.TransformFromStorage(ctx, decoded[:n], dataCtx)
	if err != nil {
		return err
	}
	*field = string(out)
	return nil
}

func encryptStringSliceField(ctx context.Context, transformer value.Transformer, dataCtx value.Context, field []string) error {
	for i := range field {
		if err := encryptStringField(ctx, transformer, dataCtx, &field[i]); err != nil {
			return err
		}
	}
	return nil
}

func decryptStringSliceField(ctx context.Context, transformer value.Transformer, dataCtx value.Context, field []string) error {
	for i := range field {
		if err := decryptStringField(ctx, transformer, dataCtx, &field[i]); err != nil {
			return err
		}
	}
	return nil
}

func mcpAuditLogDataCtx(log *types.MCPAuditLog) value.Context {
	mcp := log.MCP()
	if mcp == nil {
		return value.DefaultContext(fmt.Sprintf("%s/%s/%s", mcpAuditLogGroupResource.String(), log.SourceType, log.UserID))
	}
	return value.DefaultContext(fmt.Sprintf("%s/%s/%s", mcpAuditLogGroupResource.String(), mcp.MCPID, log.UserID))
}

package mcpgateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	"github.com/obot-platform/obot/pkg/auditlog"
	gateway "github.com/obot-platform/obot/pkg/gateway/client"
	gatewaytypes "github.com/obot-platform/obot/pkg/gateway/types"
	"github.com/obot-platform/obot/pkg/mcp"
	"github.com/obot-platform/obot/pkg/mcp/auditlogs"
	"github.com/obot-platform/obot/pkg/principal"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/obot-platform/obot/pkg/utils"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"k8s.io/apimachinery/pkg/fields"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
)

var (
	// filterOptions represent the values that a user can use to filter MCP audit logs.
	// The values of this map represent the "zero" values that are excluded when looking for options in the database.
	// For example, "" for strings and 0 for numbers.
	filterOptions = map[string]any{
		"user_id":                       "",
		"mcp_id":                        "",
		"mcp_server_display_name":       "",
		"mcp_server_catalog_entry_name": "",
		"call_type":                     "",
		"call_identifier":               "",
		"session_id":                    "",
		"client_name":                   "",
		"client_version":                "",
		"response_status":               0,
		"client_ip":                     "",
	}

	// localAgentFilterOptions are the filter columns available for local-agent tool-call audit logs.
	// As with filterOptions, values are the "zero" values excluded when scanning for options.
	localAgentFilterOptions = map[string]any{
		"user_id":        "",
		"client_ip":      "",
		"session_id":     "",
		"agent_provider": "",
		"status":         "",
		"tool_name":      "",
		"tool_kind":      "",
		"device_id":      "",
	}

	// defaultFilterOptions will always be present of the given filter, regardless of what is in the database.
	defaultFilterOptions = map[string][]string{
		"call_type": {"prompts/list", "resources/read", "tools/list", "tools/call", "prompts/get", "resources/list"},
		// Unified UI filters.
		"operation": {"prompts/list", "resources/read", "tools/list", "tools/call", "prompts/get", "resources/list"},
		"outcome":   {"success", "failure", "denied", "timeout", "unknown"},
	}

	// unifiedFilterOptions are the source-agnostic filter keys used by the reworked audit-log UI. They
	// are available regardless of the selected source(s). "outcome" is served entirely from
	// defaultFilterOptions (a fixed enum); the rest resolve to distinct values across both sources.
	unifiedFilterOptions = map[string]struct{}{
		"actor":      {},
		"actor_kind": {},
		"operation":  {},
		"mcp_server": {},
		"tool":       {},
		"outcome":    {},
		"client":     {},

		// The users agents acted for, which the on_behalf_of filter takes.
		api.OnBehalfOfParam: {},
	}
)

// AuditLogHandler serves audit-log ingestion, normalized reads, filter options, and MCP usage
// statistics. Read authorization is applied before rows are presented through pkg/auditlog.
type AuditLogHandler struct {
	gatewayClient *gateway.Client
}

type auditLogInput struct {
	gatewaytypes.MCPAuditLog `json:",inline"`
	Metadata                 map[string]string `json:"metadata"`
	Subject                  string            `json:"subject"`
}

// NewAuditLogHandler constructs an AuditLogHandler backed by gatewayClient.
func NewAuditLogHandler(gatewayClient *gateway.Client) *AuditLogHandler {
	return &AuditLogHandler{
		gatewayClient: gatewayClient,
	}
}

// getOwnServerMCPIDs returns the MCP IDs for the servers and vMCPs that the user owns directly
// (not through a workspace or catalog). These are the single-user MCPServers and the personal
// VMCPs where Spec.UserID is the user's ID; an audit log records either kind in its MCPID.
func getOwnServerMCPIDs(req api.Context) ([]string, error) {
	ownedByUser := &kclient.ListOptions{
		FieldSelector: fields.OneTermEqualSelector("spec.userID", req.User.GetUID()),
	}

	var mcpServers v1.MCPServerList
	if err := req.List(&mcpServers, ownedByUser); err != nil {
		return nil, err
	}

	var mcpIDs []string
	for _, server := range mcpServers.Items {
		if server.Spec.IsSingleUser() {
			mcpIDs = append(mcpIDs, server.Name)
		}
	}

	var vmcps v1.VMCPList
	if err := req.List(&vmcps, ownedByUser); err != nil {
		return nil, err
	}

	for _, vmcp := range vmcps.Items {
		mcpIDs = append(mcpIDs, vmcp.Name)
	}

	return mcpIDs, nil
}

// parseMultiValueParam parses query parameters that can have multiple values
// Supports JSON string arrays, comma-separated values, and repeated parameters.
func parseMultiValueParam(queryValues map[string][]string, key string) []string {
	values := queryValues[key]
	if len(values) == 0 {
		return nil
	}

	var result []string
	for _, value := range values {
		if value == "" {
			continue
		}
		var items []string
		if strings.HasPrefix(strings.TrimSpace(value), "[") && json.Unmarshal([]byte(value), &items) == nil {
			for _, item := range items {
				if item != "" {
					result = append(result, item)
				}
			}
			continue
		}
		// Split by comma to support comma-separated values
		for part := range strings.SplitSeq(value, ",") {
			part = strings.TrimSpace(part)
			if part != "" {
				result = append(result, part)
			}
		}
	}

	if len(result) == 0 {
		return nil
	}
	return result
}

func (a *auditLogInput) UnmarshalJSON(data []byte) error {
	// This custom unmarshaling logic allows us to accept the old, flat structure for MCP audit logs.
	type auditLogInputJSON struct {
		ID                             uint                     `json:"id"`
		CreatedAt                      time.Time                `json:"createdAt"`
		SourceType                     types.AuditLogSourceType `json:"sourceType"`
		UserID                         string                   `json:"userID"`
		ClientIP                       string                   `json:"clientIP"`
		ResponseReceived               bool                     `json:"responseReceived"`
		Encrypted                      bool                     `json:"encrypted"`
		Metadata                       map[string]string        `json:"metadata"`
		Subject                        string                   `json:"subject"`
		gatewaytypes.MCPAuditLogFields `json:",inline"`
	}

	var in auditLogInputJSON
	if err := json.Unmarshal(data, &in); err != nil {
		return err
	}
	if in.SourceType == "" {
		in.SourceType = types.AuditLogSourceTypeMCP
	}

	a.MCPAuditLog = gatewaytypes.MCPAuditLog{
		ID:         in.ID,
		CreatedAt:  in.CreatedAt,
		SourceType: in.SourceType,
		UserID:     in.UserID,
		ClientIP:   in.ClientIP,
		MCPFields:  &in.MCPAuditLogFields,
		Encrypted:  in.Encrypted,
	}
	a.MCPFields.ResponseReceived = in.ResponseReceived
	a.Metadata = in.Metadata
	a.Subject = in.Subject
	return nil
}

// parseAuditLogOpts parses the query parameters common to ListAuditLogs and ListAuditLogFilterOptions.
// Callers are responsible for setting any additional fields (e.g. default Limit, WithRequestAndResponse).
func parseAuditLogOpts(query url.Values) gateway.MCPAuditLogOptions {
	opts := gateway.MCPAuditLogOptions{
		APIKeyID:                  api.ParseUintList(query["api_key_id"]),
		UserID:                    parseMultiValueParam(query, "user_id"),
		IncludeOnBehalfOf:         api.IncludeOnBehalfOf(query),
		OnBehalfOf:                parseMultiValueParam(query, api.OnBehalfOfParam),
		ActorKind:                 parseMultiValueParam(query, "actor_kind"),
		MCPID:                     parseMultiValueParam(query, "mcp_id"),
		MCPServerDisplayName:      parseMultiValueParam(query, "mcp_server_display_name"),
		MCPServerCatalogEntryName: parseMultiValueParam(query, "mcp_server_catalog_entry_name"),
		CallType:                  parseMultiValueParam(query, "call_type"),
		CallIdentifier:            parseMultiValueParam(query, "call_identifier"),
		SessionID:                 parseMultiValueParam(query, "session_id"),
		ClientName:                parseMultiValueParam(query, "client_name"),
		ClientVersion:             parseMultiValueParam(query, "client_version"),
		ResponseStatus:            parseMultiValueParam(query, "response_status"),
		ClientIP:                  parseMultiValueParam(query, "client_ip"),
		AgentProvider:             parseMultiValueParam(query, "agent_provider"),
		Status:                    parseMultiValueParam(query, "status"),
		ToolName:                  parseMultiValueParam(query, "tool_name"),
		ToolKind:                  parseMultiValueParam(query, "tool_kind"),
		DeviceID:                  parseMultiValueParam(query, "device_id"),

		// Unified, source-agnostic filters used by the reworked audit-log UI. These map to the correct
		// column per source in the gateway client and are additive to the source-specific filters above
		// (which the export path still uses). "outcome" is deliberately distinct from the export form's
		// "status" param so the two filter vocabularies never collide.
		Actor:     parseMultiValueParam(query, "actor"),
		Operation: parseMultiValueParam(query, "operation"),
		MCPServer: parseMultiValueParam(query, "mcp_server"),
		Tool:      parseMultiValueParam(query, "tool"),
		Outcome:   parseMultiValueParam(query, "outcome"),
		Client:    parseMultiValueParam(query, "client"),

		SortBy:    query.Get("sort_by"),
		SortOrder: query.Get("sort_order"),
		Query:     strings.TrimSpace(query.Get("query")),
	}

	if startTime := query.Get("start_time"); startTime != "" {
		if t, err := time.Parse(time.RFC3339, startTime); err == nil {
			opts.StartTime = t
		}
	}

	if endTime := query.Get("end_time"); endTime != "" {
		if t, err := time.Parse(time.RFC3339, endTime); err == nil {
			opts.EndTime = t
		}
	}

	if limitStr := query.Get("limit"); limitStr != "" {
		if l, err := strconv.Atoi(limitStr); err == nil && l > 0 {
			opts.Limit = l
		}
	}

	if offsetStr := query.Get("offset"); offsetStr != "" {
		if o, err := strconv.Atoi(offsetStr); err == nil && o >= 0 {
			opts.Offset = o
		}
	}

	if processingTimeMin := query.Get("processing_time_min"); processingTimeMin != "" {
		if minVal, err := strconv.ParseInt(processingTimeMin, 10, 64); err == nil && minVal >= 0 {
			opts.ProcessingTimeMin = minVal
		}
	}

	if processingTimeMax := query.Get("processing_time_max"); processingTimeMax != "" {
		if maxVal, err := strconv.ParseInt(processingTimeMax, 10, 64); err == nil && maxVal >= 0 {
			opts.ProcessingTimeMax = maxVal
		}
	}

	return opts
}

func parseAuditLogEventTypes(query url.Values) ([]types.AuditLogSourceType, error) {
	if _, exists := query["source_type"]; exists {
		return nil, types.NewErrBadRequest("source_type is not supported; use event_type")
	}
	requested := parseMultiValueParam(query, "event_type")
	sources := make([]types.AuditLogSourceType, 0, len(requested))
	for _, eventType := range requested {
		var source types.AuditLogSourceType
		switch types.AuditLogEventType(eventType) {
		case types.AuditLogEventTypeMCPCall:
			source = types.AuditLogSourceTypeMCP
		case types.AuditLogEventTypeLocalAgentToolCall:
			source = types.AuditLogSourceTypeLocalAgentToolCall
		default:
			return nil, types.NewErrBadRequest("invalid event_type: %s", eventType)
		}
		sources = append(sources, source)
	}

	if len(sources) == 0 {
		return nil, nil
	}
	return auditlog.NormalizeSourceTypes(sources), nil
}

// defaultAuditLogSources returns the source selection to use when the caller did not specify an
// event_type: every source the caller is authorized to read. Administrative viewers may read both MCP and local-agent logs.
// Other users are limited to MCP logs.
func defaultAuditLogSources(req api.Context) []types.AuditLogSourceType {
	if req.UserCanViewAdmin() {
		return []types.AuditLogSourceType{
			types.AuditLogSourceTypeMCP,
			types.AuditLogSourceTypeLocalAgentToolCall,
		}
	}
	return []types.AuditLogSourceType{types.AuditLogSourceTypeMCP}
}

func authorizeAuditLogSources(req api.Context, sources []types.AuditLogSourceType) error {
	if slices.Contains(sources, types.AuditLogSourceTypeLocalAgentToolCall) && !req.UserCanViewAdmin() {
		return types.NewErrForbidden("you do not have access to local agent tool call audit logs")
	}
	return nil
}

func validateAuditLogOptions(opts gateway.MCPAuditLogOptions) error {
	if err := gateway.ValidateAuditLogOptions(opts, opts.SourceTypes); err != nil {
		return types.NewErrBadRequest("invalid audit log filters: %v", err)
	}
	return nil
}

// ListAuditLogs handles GET /api/mcp-audit-logs and /api/mcp-audit-logs/{mcp_id}
func (h *AuditLogHandler) ListAuditLogs(req api.Context) error {
	query := req.URL.Query()

	// Any filters parsed here need to be available in the "filter options" API.
	// In order for that to be the case, the map in the GetAuditLogFilterOptions method should be updated.
	opts := parseAuditLogOpts(query)
	sources, err := parseAuditLogEventTypes(query)
	if err != nil {
		return err
	}
	if len(sources) == 0 {
		sources = defaultAuditLogSources(req)
	}
	if err := authorizeAuditLogSources(req, sources); err != nil {
		return err
	}
	opts.SourceTypes = sources
	// Always exclude request/response bodies from list responses for performance.
	opts.WithRequestAndResponse = false
	// Default limit is 100; overridden by the parsed value if present.
	if opts.Limit == 0 {
		opts.Limit = 100
	}

	// Apply scope filtering based on user role. Non-privileged callers are limited to MCP logs
	// for their own servers or workspace.
	if !req.UserCanViewAdmin() {
		ownServerMCPIDs, err := getOwnServerMCPIDs(req)
		if err != nil {
			return fmt.Errorf("failed to get own server MCPIDs: %w", err)
		}
		opts.OwnServerMCPIDs = ownServerMCPIDs

		// PowerUsers also see workspace servers
		if req.UserIsPowerUser() {
			workspaceID := system.GetPowerUserWorkspaceID(req.User.GetUID())
			opts.PowerUserWorkspaceID = []string{workspaceID}
		}

		// Return empty if no access scope
		if len(opts.OwnServerMCPIDs) == 0 && len(opts.PowerUserWorkspaceID) == 0 {
			return req.Write(types.AuditLogEventResponse{
				Items:  []types.AuditLogEvent{},
				Total:  0,
				Limit:  opts.Limit,
				Offset: opts.Offset,
			})
		}
	}

	// Handle path parameter for mcp_id (takes precedence over query parameter)
	if pathMcpID := req.PathValue("mcp_id"); pathMcpID != "" {
		opts.MCPID = []string{pathMcpID}
	}
	if err := validateAuditLogOptions(opts); err != nil {
		return err
	}

	// Get audit logs
	logs, total, err := req.GatewayClient.GetMCPAuditLogs(req.Context(), opts)
	if err != nil {
		return err
	}

	// Convert to API types
	result := make([]types.AuditLogEvent, 0, len(logs))
	for _, log := range logs {
		result = append(result, auditlog.Present(log, auditlog.PresentOptions{}))
	}

	return req.Write(types.AuditLogEventResponse{
		Items:  result,
		Total:  total,
		Limit:  opts.Limit,
		Offset: opts.Offset,
	})
}

// GetAuditLog handles GET /api/mcp-audit-logs/detail/{audit_log_id}
func (h *AuditLogHandler) GetAuditLog(req api.Context) error {
	// Parse ID from path
	id := req.PathValue("audit_log_id")
	if id == "" {
		return types.NewErrBadRequest("missing audit log id")
	}

	// Convert ID to uint
	var auditLogID uint64
	if _, err := fmt.Sscanf(id, "%d", &auditLogID); err != nil {
		return types.NewErrBadRequest("invalid audit log id: %v", err)
	}

	// Fetch metadata first to check authorization
	log, err := req.GatewayClient.GetMCPAuditLog(req.Context(), uint(auditLogID), false)
	if err != nil {
		return err
	}

	var canAccessFullPayload bool
	if log.SourceType == types.AuditLogSourceTypeLocalAgentToolCall {
		// Local-agent logs have no MCP server ownership or workspace scope.
		if !req.UserCanViewAdmin() {
			return types.NewErrForbidden("you do not have access to this audit log")
		}
		// Only auditors may see the encrypted payload fields.
		canAccessFullPayload = req.UserIsAuditor()
	} else {
		canAccessFullPayload = req.UserIsAuditor()
		if !req.UserIsAuditor() {
			mcp := log.MCP()
			ownServerMCPIDs, err := getOwnServerMCPIDs(req)
			if err != nil {
				return fmt.Errorf("failed to get own server MCPIDs: %w", err)
			}

			isOwnServer := mcp != nil && slices.Contains(ownServerMCPIDs, mcp.MCPID)

			isInWorkspace := false
			if req.UserIsPowerUser() && mcp != nil {
				workspaceID := system.GetPowerUserWorkspaceID(req.User.GetUID())
				isInWorkspace = mcp.PowerUserWorkspaceID == workspaceID
			}

			// Without administrative visibility, the log must be from the caller’s server or workspace.
			if !req.UserCanViewAdmin() && !isOwnServer && !isInWorkspace {
				return types.NewErrForbidden("you do not have access to this audit log")
			}

			// Full payload only for OWN servers (not workspace servers or catalog entry workspace servers)
			canAccessFullPayload = isOwnServer
		}
	}

	// Re-fetch with full payload if authorized
	if canAccessFullPayload {
		log, err = req.GatewayClient.GetMCPAuditLog(req.Context(), uint(auditLogID), true)
		if err != nil {
			return err
		}
	}

	// Convert to API type
	result := auditlog.Present(*log, auditlog.PresentOptions{
		IncludeDetails:  true,
		PayloadRedacted: !canAccessFullPayload,
	})

	return req.Write(result)
}

func (h *AuditLogHandler) ListAuditLogFilterOptions(req api.Context) error {
	filter := req.PathValue("filter")
	if filter == "" {
		return types.NewErrBadRequest("missing option")
	}

	query := req.URL.Query()
	opts := parseAuditLogOpts(query)
	sources, err := parseAuditLogEventTypes(query)
	if err != nil {
		return err
	}
	if len(sources) == 0 {
		sources = defaultAuditLogSources(req)
	}
	if err := authorizeAuditLogSources(req, sources); err != nil {
		return err
	}
	opts.SourceTypes = sources

	if filter == "event_type" {
		options := []string{string(types.AuditLogEventTypeMCPCall)}
		if req.UserCanViewAdmin() {
			options = append(options, string(types.AuditLogEventTypeLocalAgentToolCall))
		}
		return req.Write(map[string]any{"options": options})
	}

	// The unified "outcome" (normalized status) filter is a fixed enum independent of the data.
	if filter == "outcome" {
		return req.Write(map[string]any{"options": defaultFilterOptions["outcome"]})
	}

	// Apply scope filtering based on user role
	if !req.UserCanViewAdmin() {
		ownServerMCPIDs, err := getOwnServerMCPIDs(req)
		if err != nil {
			return fmt.Errorf("failed to get own server MCPIDs: %w", err)
		}
		opts.OwnServerMCPIDs = ownServerMCPIDs

		// PowerUsers also see workspace servers
		if req.UserIsPowerUser() {
			workspaceID := system.GetPowerUserWorkspaceID(req.User.GetUID())
			opts.PowerUserWorkspaceID = []string{workspaceID}
		}

		// Return empty if no access scope
		if len(opts.OwnServerMCPIDs) == 0 && len(opts.PowerUserWorkspaceID) == 0 {
			return req.Write(map[string]any{
				"options": []string{},
			})
		}
	}
	if filter == "api_key_id" {
		if err := validateAuditLogOptions(opts); err != nil {
			return err
		}
		options, err := req.GatewayClient.GetMCPAuditLogAPIKeyFilterOptions(req.Context(), opts)
		if err != nil {
			return err
		}
		return req.Write(map[string]any{"options": options})
	}

	availableOptions := make(map[string]any, len(filterOptions)+len(localAgentFilterOptions))
	if slices.Contains(sources, types.AuditLogSourceTypeMCP) {
		maps.Copy(availableOptions, filterOptions)
	}
	if slices.Contains(sources, types.AuditLogSourceTypeLocalAgentToolCall) {
		maps.Copy(availableOptions, localAgentFilterOptions)
	}

	var excludeArgs []any
	if zeroValue, ok := availableOptions[filter]; ok {
		// Legacy per-source filter column: exclude its zero value from the returned options.
		excludeArgs = []any{zeroValue}
	} else if _, ok := unifiedFilterOptions[filter]; !ok {
		return types.NewErrBadRequest("invalid option: %s", filter)
	}
	if err := validateAuditLogOptions(opts); err != nil {
		return err
	}

	options, err := req.GatewayClient.GetAuditLogFilterOptions(req.Context(), filter, opts, excludeArgs...)
	if err != nil {
		return err
	}

	if defaultOptions := defaultFilterOptions[filter]; len(defaultOptions) > 0 {
		existingOptions := make(map[string]struct{}, len(options))
		for _, option := range options {
			existingOptions[option] = struct{}{}
		}

		for _, option := range defaultOptions {
			if _, ok := existingOptions[option]; !ok {
				options = append(options, option)
			}
		}
	}

	// Ensure final options are lexicographically sorted after merging defaults
	sort.Strings(options)

	return req.Write(map[string]any{
		"options": options,
	})
}

// GetUsageStats handles GET /api/mcp-stats and /api/mcp-stats/{mcp_id}
func (h *AuditLogHandler) GetUsageStats(req api.Context) error {
	query := req.URL.Query()

	var mcpServerDisplayNames, mcpServerCatalogEntryNames, userIDs []string
	mcpID := req.PathValue("mcp_id")
	if mcpID == "" {
		mcpID = query.Get("mcp_id")
		// Only look at these query parameters if the MCP ID is not provided.
		mcpServerDisplayNames = parseMultiValueParam(query, "mcp_server_display_names")
		mcpServerCatalogEntryNames = parseMultiValueParam(query, "mcp_server_catalog_entry_names")
		userIDs = parseMultiValueParam(query, "user_ids")
	}

	opts := gateway.MCPUsageStatsOptions{
		MCPID:                      mcpID,
		MCPServerDisplayNames:      mcpServerDisplayNames,
		MCPServerCatalogEntryNames: mcpServerCatalogEntryNames,
		UserIDs:                    userIDs,
		IncludeOnBehalfOf:          api.IncludeOnBehalfOf(query),
		// Unlike the filters above, it applies to a single server's stats too.
		OnBehalfOf: parseMultiValueParam(query, api.OnBehalfOfParam),
	}

	// Apply scope filtering based on user role (same logic as audit logs)
	if !req.UserCanViewAdmin() {
		ownServerMCPIDs, err := getOwnServerMCPIDs(req)
		if err != nil {
			return fmt.Errorf("failed to get own server MCPIDs: %w", err)
		}
		opts.OwnServerMCPIDs = ownServerMCPIDs

		// PowerUsers also see workspace servers
		if req.UserIsPowerUser() {
			workspaceID := system.GetPowerUserWorkspaceID(req.User.GetUID())
			opts.PowerUserWorkspaceID = []string{workspaceID}
		}

		// Return empty if no access scope
		if len(opts.OwnServerMCPIDs) == 0 && len(opts.PowerUserWorkspaceID) == 0 {
			return req.Write(types.MCPUsageStats{
				TimeStart: *types.NewTime(time.Now().Add(-24 * time.Hour)),
				TimeEnd:   *types.NewTime(time.Now()),
				Items:     []types.MCPUsageStatItem{},
			})
		}
	}

	var (
		err        error
		start, end time.Time
	)
	if startTime := query.Get("start_time"); startTime != "" {
		start, err = time.Parse(time.RFC3339, startTime)
		if err != nil {
			return types.NewErrBadRequest("invalid start_time format, expected RFC3339")
		}
	} else {
		// Default to last 24 hours
		start = time.Now().Add(-24 * time.Hour)
	}

	if endTime := query.Get("end_time"); endTime != "" {
		end, err = time.Parse(time.RFC3339, endTime)
		if err != nil {
			return types.NewErrBadRequest("invalid end_time format, expected RFC3339")
		}
	} else {
		end = time.Now()
	}

	opts.StartTime = start
	opts.EndTime = end

	// Get usage stats
	stats, err := req.GatewayClient.GetMCPUsageStats(req.Context(), opts)
	if err != nil {
		return err
	}

	// Convert to API types
	var result []types.MCPUsageStatItem
	for _, stat := range stats.Items {
		result = append(result, gatewaytypes.ConvertMCPUsageStats(stat))
	}

	return req.Write(types.MCPUsageStats{
		TimeStart:   *types.NewTime(stats.TimeStart),
		TimeEnd:     *types.NewTime(stats.TimeEnd),
		TotalCalls:  stats.TotalCalls,
		UniqueUsers: stats.UniqueUsers,
		Items:       result,
	})
}

// CollectMCPAuditEntry converts a nanobot audit log entry to an API audit log entry and queues it for processing.
// The entry is the MCP server's, so nothing in it says that an agent acted on behalf of a user.
func (h *AuditLogHandler) CollectMCPAuditEntry(entry auditlogs.MCPAuditLog) {
	h.collectMCPAuditEntry(context.Background(), entry)
}

func (h *AuditLogHandler) collectMCPAuditEntry(ctx context.Context, entry auditlogs.MCPAuditLog) {
	entry.Metadata = maps.Clone(entry.Metadata)
	delete(entry.Metadata, mcp.AuditLogOnBehalfOf)
	h.collectMCPEntry(ctx, entry, false, false, "", "")
}

// CollectMCPProxyAuditEntry records proxy-only persistence metadata. The
// nanobot audit type predates ResponseReceived and has no internal exchange ID,
// so the proxy passes both values separately. responseMethod is the MCP method a
// response-only entry answers, when the proxy knows it.
//
// The gateway recorded the entry itself, for the caller it authenticated, so the user an agent acted on behalf of is
// taken from the entry's metadata (mcp.AuditLogOnBehalfOf), which the gateway set from that caller.
func (h *AuditLogHandler) CollectMCPProxyAuditEntry(entry auditlogs.MCPAuditLog, responseReceived bool, proxyExchangeID, responseMethod string) {
	h.collectMCPProxyAuditEntry(context.Background(), entry, responseReceived, proxyExchangeID, responseMethod)
}

func (h *AuditLogHandler) collectMCPProxyAuditEntry(ctx context.Context, entry auditlogs.MCPAuditLog, responseReceived bool, proxyExchangeID, responseMethod string) {
	h.collectMCPEntry(ctx, entry, true, responseReceived, proxyExchangeID, responseMethod)
}

// collectMCPEntry records entry. byGateway reports that the MCP gateway recorded it for the caller it authenticated,
// rather than an MCP server submitting it; only then is it attributed to a user an agent acted on behalf of.
func (h *AuditLogHandler) collectMCPEntry(ctx context.Context, entry auditlogs.MCPAuditLog, byGateway, responseReceived bool, proxyExchangeID, responseMethod string) {
	if !h.gatewayClient.MCPAuditLogEnabled() {
		return
	}
	if entry.Metadata[mcp.AuditLogIgnore] == "true" || entry.CallType == "" {
		// If the call type is empty, then this is a response to a request.
		// The audit log will be handled elsewhere.
		// Additionally, if the ignore flag is set, we should not process this log entry.
		return
	}

	var auditLog auditLogInput
	if err := utils.JSONCoerce(entry, &auditLog); err != nil {
		slog.Warn("failed to convert audit log entry", "error", err)
		return
	}

	convertMCPAuditLog(&auditLog)
	if byGateway {
		attributeOnBehalfOf(&auditLog)
	}
	if err := h.attributeMCPAuditLogAPIKey(ctx, &auditLog); err != nil {
		slog.Warn("failed to attribute MCP audit log API key", "error", err)
	}
	auditLog.MCP().ResponseReceived = responseReceived
	auditLog.MCP().ProxyExchangeID = proxyExchangeID
	auditLog.MCP().ResponseMethod = responseMethod
	h.gatewayClient.LogMCPAuditEntry(auditLog.MCPAuditLog)
}

// attributeMCPAuditLogAPIKey snapshots attribution for deployed nanobot MCP
// servers. Their current authentication-proxy contract only propagates the
// user subject, while their audit payload includes a non-secret redacted API
// key prefix. Resolving the key at ingestion keeps audit reads
// independent of the mutable API-key table.
func (h *AuditLogHandler) attributeMCPAuditLogAPIKey(ctx context.Context, auditLog *auditLogInput) error {
	if auditLog.APIKeyID != nil || h.gatewayClient == nil {
		return nil
	}
	mcpFields := auditLog.MCPFields
	if mcpFields == nil {
		return nil
	}

	ownerKind, ownerID, keyID, err := gateway.ParseRedactedAPIKey(mcpFields.APIKey)
	if err != nil {
		return nil
	}

	// The key is looked up as a key of the owner its prefix names, so an agent's key is never attributed to the
	// user with the same ID, or the other way around.
	var (
		owner  principal.Principal
		apiKey *gatewaytypes.APIKey
	)
	if ownerKind == types.PrincipalKindAgent {
		owner = principal.Agent(ownerID)
		apiKey, err = h.gatewayClient.GetAgentAPIKey(ctx, ownerID, keyID)
	} else {
		owner = principal.User(ownerID)
		apiKey, err = h.gatewayClient.GetAPIKey(ctx, ownerID, keyID)
	}
	var attribution principal.APIKeyAttribution
	if err == nil {
		attribution = principal.NewAPIKeyAttribution(apiKey.ID, owner, apiKey.Name)
	} else if errors.Is(err, gorm.ErrRecordNotFound) {
		// Older keys may no longer have metadata. Preserve the stable ID and
		// safe display fallback anyway.
		attribution = principal.NewAPIKeyAttribution(keyID, owner, "")
	} else {
		return fmt.Errorf("get API key %d for %s %d: %w", keyID, ownerKind, ownerID, err)
	}

	auditLog.APIKeyID = &attribution.ID
	auditLog.APIKeyName = attribution.Name
	return nil
}

func convertMCPAuditLog(auditLog *auditLogInput) {
	if auditLog.UserID == "" {
		auditLog.UserID = auditLog.Subject
	}
	if auditLog.UserID == "" {
		auditLog.UserID = auditLog.Metadata["userID"]
	}
	if auditLog.SourceType == "" {
		auditLog.SourceType = types.AuditLogSourceTypeMCP
	}
	// The subject arrives as the storage encoding of the caller, as the MCP server was given it, so it is decoded
	// into the row's attribution here rather than from a UserInfo. An agent's call has no user ID. Nothing an MCP server
	// sends can say that an agent acted for a user.
	actor := gatewaytypes.ActorForOwner(auditLog.UserID)
	auditLog.UserID, auditLog.PrincipalKind, auditLog.PrincipalID = actor.UserID, actor.PrincipalKind, actor.PrincipalID
	auditLog.OnBehalfOf = actor.OnBehalfOf
	if apiKeyID, err := strconv.ParseUint(auditLog.Metadata[principal.APIKeyIDExtra], 10, 0); err == nil && apiKeyID > 0 {
		id := uint(apiKeyID)
		auditLog.APIKeyID = &id
		auditLog.APIKeyName = auditLog.Metadata[principal.APIKeyNameExtra]
	}

	fields := auditLog.MCP()
	if fields == nil {
		return
	}

	if fields.MCPID == "" {
		fields.MCPID = auditLog.Metadata["mcpID"]
	}
	if fields.MCPServerCatalogEntryName == "" {
		fields.MCPServerCatalogEntryName = auditLog.Metadata["mcpServerCatalogEntryName"]
	}
	if fields.PowerUserWorkspaceID == "" {
		fields.PowerUserWorkspaceID = auditLog.Metadata["powerUserWorkspaceID"]
	}
	if fields.MCPServerDisplayName == "" {
		fields.MCPServerDisplayName = auditLog.Metadata["mcpServerDisplayName"]
	}
	if fields.VMCPID == "" {
		fields.VMCPID = auditLog.Metadata[mcp.AuditLogVMCPID]
	}
	if fields.VMCPComponentID == "" {
		fields.VMCPComponentID = auditLog.Metadata[mcp.AuditLogComponentID]
	}
	if len(fields.ProfileIDs) == 0 {
		fields.ProfileIDs = auditProfileIDs(auditLog.Metadata[mcp.AuditLogProfiles])
	}
}

// attributeOnBehalfOf attributes an entry that the MCP gateway recorded to the user that its agent acted on behalf of,
// as the gateway recorded it from the caller it authenticated (proxyAudit.setCaller). Only an agent's call is, and only
// with a user ID in canonical form.
func attributeOnBehalfOf(auditLog *auditLogInput) {
	onBehalfOf := auditLog.Metadata[mcp.AuditLogOnBehalfOf]
	if onBehalfOf == "" || !principal.IsAgentKind(auditLog.PrincipalKind) || auditLog.PrincipalID == "" {
		return
	}
	if user, err := principal.Parse(onBehalfOf); err == nil && user.Kind == types.PrincipalKindUser && user.ID == onBehalfOf {
		auditLog.OnBehalfOf = onBehalfOf
	}
}

// auditProfileIDs decodes the comma-separated profile IDs of audit metadata. Profile IDs never contain commas.
func auditProfileIDs(value string) datatypes.JSONSlice[string] {
	var ids datatypes.JSONSlice[string]
	for id := range strings.SplitSeq(value, ",") {
		if id = strings.TrimSpace(id); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

// Close releases resources owned by the handler. AuditLogHandler currently owns no independent
// resources, so Close is a no-op and exists to satisfy the surrounding handler lifecycle.
func (h *AuditLogHandler) Close() {}

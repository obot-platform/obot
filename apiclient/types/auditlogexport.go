package types

const (
	AuditLogTypeMCP AuditLogType = "mcp"
	AuditLogTypeLLM AuditLogType = "llm"
	// AuditLogTypeAdmin exports the admin change audit: changes to agents, their API keys, the policies and profiles
	// that name agents, and vMCPs' preconfigured OAuth grants.
	AuditLogTypeAdmin AuditLogType = "admin"

	AuditLogExportStateRunning   AuditLogExportState = "running"
	AuditLogExportStateCompleted AuditLogExportState = "completed"
	AuditLogExportStateFailed    AuditLogExportState = "failed"

	StorageProviderS3        StorageProviderType = "s3"
	StorageProviderGCS       StorageProviderType = "gcs"
	StorageProviderAzureBlob StorageProviderType = "azure"
	StorageProviderCustomS3  StorageProviderType = "custom"
)

// AuditLogExportCreateRequest represents a request to create an audit log export
type AuditLogExportCreateRequest struct {
	Name         string                        `json:"name"`
	Type         AuditLogType                  `json:"type,omitempty"`
	StartTime    Time                          `json:"startTime"`
	EndTime      Time                          `json:"endTime"`
	Filters      *AuditLogExportFilters        `json:"filters,omitempty"`
	LLMFilters   *LLMAuditLogExportFilters     `json:"llmFilters,omitempty"`
	AdminFilters *AdminAuditEventExportFilters `json:"adminFilters,omitempty"`
	Bucket       string                        `json:"bucket"`
	KeyPrefix    string                        `json:"keyPrefix,omitempty"`
}

// AuditLogExportResponse represents an audit log export
type AuditLogExportResponse struct {
	ID              string                        `json:"id"`
	Name            string                        `json:"name"`
	Type            AuditLogType                  `json:"type"`
	StorageProvider StorageProviderType           `json:"storageProvider"`
	Bucket          string                        `json:"bucket,omitempty"`
	KeyPrefix       string                        `json:"keyPrefix,omitempty"`
	StartTime       Time                          `json:"startTime"`
	EndTime         Time                          `json:"endTime"`
	Filters         *AuditLogExportFilters        `json:"filters,omitempty"`
	LLMFilters      *LLMAuditLogExportFilters     `json:"llmFilters,omitempty"`
	AdminFilters    *AdminAuditEventExportFilters `json:"adminFilters,omitempty"`
	State           string                        `json:"state"`
	Error           string                        `json:"error,omitempty"`
	ExportSize      int64                         `json:"exportSize,omitempty"`
	ExportPath      string                        `json:"exportPath,omitempty"`
	StartedAt       Time                          `json:"startedAt,omitempty"`
	CompletedAt     Time                          `json:"completedAt,omitempty"`
	CreatedAt       Time                          `json:"createdAt"`
}

// AuditLogExportListResponse represents a list of audit log exports
type AuditLogExportListResponse struct {
	Items []AuditLogExportResponse `json:"items"`
	Total int64                    `json:"total"`
}

// ScheduledAuditLogExportCreateRequest represents a request to create a scheduled audit log export
type ScheduledAuditLogExportCreateRequest struct {
	Name                  string                        `json:"name"`
	Type                  AuditLogType                  `json:"type,omitempty"`
	Bucket                string                        `json:"bucket"`
	KeyPrefix             string                        `json:"keyPrefix,omitempty"`
	Schedule              Schedule                      `json:"schedule"`
	RetentionPeriodInDays int                           `json:"retentionPeriodInDays,omitempty"`
	Filters               *AuditLogExportFilters        `json:"filters,omitempty"`
	LLMFilters            *LLMAuditLogExportFilters     `json:"llmFilters,omitempty"`
	AdminFilters          *AdminAuditEventExportFilters `json:"adminFilters,omitempty"`
}

// ScheduledAuditLogExportUpdateRequest represents a request to update a scheduled audit log export
type ScheduledAuditLogExportUpdateRequest struct {
	Name                  *string                       `json:"name,omitempty"`
	Type                  *AuditLogType                 `json:"type,omitempty"`
	Enabled               *bool                         `json:"enabled,omitempty"`
	Schedule              *Schedule                     `json:"schedule,omitempty"`
	RetentionPeriodInDays *int                          `json:"retentionPeriodInDays,omitempty"`
	Filters               *AuditLogExportFilters        `json:"filters,omitempty"`
	LLMFilters            *LLMAuditLogExportFilters     `json:"llmFilters,omitempty"`
	AdminFilters          *AdminAuditEventExportFilters `json:"adminFilters,omitempty"`
	Bucket                *string                       `json:"bucket,omitempty"`
	KeyPrefix             *string                       `json:"keyPrefix,omitempty"`
}

// ScheduledAuditLogExportResponse represents a scheduled audit log export
type ScheduledAuditLogExportResponse struct {
	ID                    string                        `json:"id"`
	Type                  AuditLogType                  `json:"type"`
	Bucket                string                        `json:"bucket"`
	KeyPrefix             string                        `json:"keyPrefix"`
	Name                  string                        `json:"name"`
	Enabled               bool                          `json:"enabled"`
	Schedule              Schedule                      `json:"schedule"`
	RetentionPeriodInDays int                           `json:"retentionPeriodInDays,omitempty"`
	Filters               *AuditLogExportFilters        `json:"filters,omitempty"`
	LLMFilters            *LLMAuditLogExportFilters     `json:"llmFilters,omitempty"`
	AdminFilters          *AdminAuditEventExportFilters `json:"adminFilters,omitempty"`
	LastRunAt             Time                          `json:"lastRunAt,omitempty"`
	LastExportedThrough   Time                          `json:"lastExportedThrough,omitempty"`
}

type Schedule struct {
	// Valid values are: "hourly", "daily", "weekly", "monthly"
	Interval string `json:"interval"`
	Hour     int    `json:"hour"`
	Minute   int    `json:"minute"`
	Day      int    `json:"day"`
	Weekday  int    `json:"weekday"`
	TimeZone string `json:"timezone"`
}

// ScheduledAuditLogExportListResponse represents a list of scheduled audit log exports
type ScheduledAuditLogExportListResponse struct {
	Items []ScheduledAuditLogExportResponse `json:"items"`
	Total int64                             `json:"total"`
}

// AuditLogExportFilters represents filters for audit log export
type AuditLogExportFilters struct {
	// SourceTypes selects which audit-log source(s) to export and is required: the API rejects an
	// empty list. Pass multiple values (e.g. both mcp and local_agent_tool_call) to export more than
	// one source in the same export. Legacy stored exports predating this field are normalized to the
	// MCP-only default at execution time.
	SourceTypes []AuditLogSourceType `json:"sourceTypes,omitempty"`

	// Common cross-source filters. These resolve to the appropriate column per source and are the
	// only filters allowed when more than one source is selected.

	// Actors matches an Obot user ID, an agent as "agent:<id>", or an enrolled device ID.
	Actors []string `json:"actors,omitempty"`
	// IncludeOnBehalfOf makes the users that Actors and UserIDs name also match the calls agents made on their behalf.
	IncludeOnBehalfOf bool `json:"includeOnBehalfOf,omitempty"`
	// OnBehalfOf matches the calls that agents made on behalf of any of these users, by ID. It narrows the other
	// filters, with one source or several: with an agent in Actors or UserIDs, it selects that agent's calls for these
	// users.
	OnBehalfOf []string `json:"onBehalfOf,omitempty"`
	// Operations is the MCP call type; local-agent tool calls are implicitly tools/call.
	Operations []string `json:"operations,omitempty"`
	// MCPServers is the MCP server (id/display name) or a local-agent row's MCP parent.
	MCPServers []string `json:"mcpServers,omitempty"`
	// Tools is the MCP call identifier or local-agent action name.
	Tools []string `json:"tools,omitempty"`
	// Outcomes is the normalized status: success/failure/denied/timeout/unknown.
	Outcomes []string `json:"outcomes,omitempty"`
	// Clients is the MCP client name or local-agent provider.
	Clients []string `json:"clients,omitempty"`
	// APIKeyIDs matches API keys used to make requests.
	APIKeyIDs []uint `json:"apiKeyIDs,omitempty"`

	// Single-source filters.
	// UserIDs matches the user ID of a user, or "agent:<id>" for an agent. ActorKinds matches the kind of principal
	// that made the call, "user" or "agent".
	UserIDs                    []string `json:"userIDs,omitempty"`
	ActorKinds                 []string `json:"actorKinds,omitempty"`
	MCPIDs                     []string `json:"mcpIDs,omitempty"`
	MCPServerDisplayNames      []string `json:"mcpServerDisplayNames,omitempty"`
	MCPServerCatalogEntryNames []string `json:"mcpServerCatalogEntryNames,omitempty"`
	CallTypes                  []string `json:"callTypes,omitempty"`
	CallIdentifiers            []string `json:"callIdentifiers,omitempty"`
	SessionIDs                 []string `json:"sessionIDs,omitempty"`
	ClientNames                []string `json:"clientNames,omitempty"`
	ClientVersions             []string `json:"clientVersions,omitempty"`
	ResponseStatuses           []string `json:"responseStatuses,omitempty"`
	ClientIPs                  []string `json:"clientIPs,omitempty"`

	// Local-agent tool-call filters. Only applied when SourceTypes includes local_agent_tool_call.
	AgentProviders []string `json:"agentProviders,omitempty"`
	Statuses       []string `json:"statuses,omitempty"`
	ToolNames      []string `json:"toolNames,omitempty"`
	ToolKinds      []string `json:"toolKinds,omitempty"`
	DeviceIDs      []string `json:"deviceIDs,omitempty"`

	Query string `json:"query,omitempty"`
}

// LLMAuditLogExportFilters represents filters for LLM audit log export
type LLMAuditLogExportFilters struct {
	APIKeyIDs []uint `json:"apiKeyIDs,omitempty"`
	// UserIDs matches the user ID of a user, or "agent:<id>" for an agent. ActorKinds matches the kind of principal
	// that made the request, "user" or "agent".
	UserIDs    []string `json:"userIDs,omitempty"`
	ActorKinds []string `json:"actorKinds,omitempty"`
	// IncludeOnBehalfOf makes the users that UserIDs names also match the requests agents made on their behalf.
	IncludeOnBehalfOf bool `json:"includeOnBehalfOf,omitempty"`
	// OnBehalfOf matches the requests that agents made on behalf of any of these users, by ID. It narrows the other
	// filters: with an agent in UserIDs, it selects that agent's requests for these users.
	OnBehalfOf       []string `json:"onBehalfOf,omitempty"`
	ModelProviders   []string `json:"modelProviders,omitempty"`
	TargetModels     []string `json:"targetModels,omitempty"`
	RequestPaths     []string `json:"requestPaths,omitempty"`
	ResponseStatuses []int    `json:"responseStatuses,omitempty"`
	Outcomes         []string `json:"outcomes,omitempty"`
	UserAgents       []string `json:"userAgents,omitempty"`
	ClientSessionIDs []string `json:"clientSessionIDs,omitempty"`
	Query            string   `json:"query,omitempty"`
	// MessagePolicyTriggered keeps exports scheduled before message policies became
	// guardrails exporting only the rows they did. It is no longer offered for new exports.
	MessagePolicyTriggered []bool `json:"messagePolicyTriggered,omitempty"`
}

// AdminAuditEventExportFilters are the filters of an export of the admin change audit (AuditLogTypeAdmin). Each is a
// list of values that match any, and the filters combine with and.
type AdminAuditEventExportFilters struct {
	// ResourceKinds are agent, apiKey, vmcp, vmcpProfile, modelAccessPolicy, skillAccessRule, agentDelegation or
	// agentDelegationRequest.
	ResourceKinds []string `json:"resourceKinds,omitempty"`
	ResourceIDs   []string `json:"resourceIDs,omitempty"`
	// Actors are user IDs, "system", or "agent:<id>" for an agent in the approval of a delegation.
	Actors  []string `json:"actors,omitempty"`
	Actions []string `json:"actions,omitempty"`
}

// AuditLogType identifies the source of logs exported by a unified audit log export resource.
type AuditLogType string

// StorageCredentialsTestRequest represents a request to test storage credentials
type StorageCredentialsTestRequest struct {
	Provider StorageProviderType `json:"provider"`
	StorageConfig
}

// StorageCredentialsTestResponse represents a response to a credentials test
type StorageCredentialsTestResponse struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
}

type StorageCredentialsResponse struct {
	Provider            StorageProviderType `json:"provider"`
	UseWorkloadIdentity bool                `json:"useWorkloadIdentity"`
	StorageConfig
}

type AuditLogExportState string

type StorageProviderType string

type StorageProviderConfigInput struct {
	Provider            StorageProviderType `json:"provider"`
	UseWorkloadIdentity bool                `json:"useWorkloadIdentity,omitempty"`
	StorageConfig
}

type StorageConfig struct {
	// S3-compatible storage config
	S3Config *S3Config `json:"s3Config,omitempty"`
	// Google Cloud Storage config
	GCSConfig *GCSConfig `json:"gcsConfig,omitempty"`
	// Azure Blob Storage config
	AzureConfig *AzureConfig `json:"azureConfig,omitempty"`
	// Custom S3-compatible storage config
	CustomS3Config *CustomS3Config `json:"customS3Config,omitempty"`
}

type S3Config struct {
	Region string `json:"region"`

	AccessKeyID     string `json:"accessKeyID,omitempty"`
	SecretAccessKey string `json:"secretAccessKey,omitempty"`
}

type GCSConfig struct {
	ServiceAccountJSON string `json:"serviceAccountJSON,omitempty"`
}

type AzureConfig struct {
	StorageAccount string `json:"storageAccount,omitempty"`
	ClientID       string `json:"clientID,omitempty"`
	TenantID       string `json:"tenantID,omitempty"`
	ClientSecret   string `json:"clientSecret,omitempty"`
}

type CustomS3Config struct {
	Endpoint string `json:"endpoint"`
	Region   string `json:"region"`

	AccessKeyID     string `json:"accessKeyID,omitempty"`
	SecretAccessKey string `json:"secretAccessKey,omitempty"`
}

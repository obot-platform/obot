---
title: "Audit data and retention"
---

Audit records, device inventories, and product analytics have different purposes and access rules.

| Data | Guidance |
|---|---|
| MCP/LLM request metadata and payloads | [MCP audit logs](./audit-data.md#audit-logs-and-usage-mcp-audit-logs) and [LLM audit logs](../llm-gateway/audit.md) |
| One-time and scheduled exports | [Audit Log Exports](../configuration/audit-log-export.md) |
| Device scans and captured files | [Inventory and local auditing](../device-management/inventory.md) |
| Aggregate telemetry and consent | [Product Analytics](../configuration/product-analytics.md) |
| Encrypted fields | [Encryption coverage](./credentials.md) |

MCP audit logs, LLM audit logs, and device scans have separate retention settings in [Server Configuration](../configuration/server-configuration.md). Their documented defaults are 90 days; setting the corresponding retention value to zero disables its automatic cleanup. Export records before expiration when longer retention is required.

Admins, Owners, and users with Read-Only Admin can view organization-wide audit metadata. The Auditor add-on grants sensitive gateway request and response payloads. Users can also view MCP payloads for their own servers. Read-Only Admin grants inventory visibility, with captured file contents limited to scans the user submitted unless another role grants access.

Captured configuration files can contain sensitive content even when structured scan fields omit secret values. Field encryption does not protect exported objects or all metadata; configure destination storage permissions and encryption separately.

## Product analytics and consent

Product analytics shares installation-wide aggregate usage with the Obot team. Reports include installation identifiers, version and runtime information, and aggregate feature counts. They do not include prompts, messages, credentials, URLs, custom MCP configuration details, or audit-log content.

In the default `consent` mode, Owners and Admins choose whether to share usage in **Platform > Product Analytics**. Operators can force analytics on or off with `OBOT_SERVER_PRODUCT_ANALYTICS_MODE`. Update checks have a separate control and are not disabled by declining analytics.

See [Product Analytics](../configuration/product-analytics.md) for the complete field-by-field disclosure, reporting schedule, consent modes, and update-check controls.

## Audit activity

The MCP Platform provides visibility into MCP and LLM gateway activity through audit logs and usage tracking. These features help with monitoring, compliance, and understanding how MCP servers and LLM gateway models are being used.

:::info Auditor Role
Sensitive data (MCP request/response bodies) can **only** be viewed by users with the Auditor role. All other roles, including Owner and Admin, see only metadata for these resources. The Auditor role is an add-on permission that can be combined with any other role, granting read-only access to sensitive data across the platform. See [User Roles](./policy-coverage.md#user-roles-auditor) for details.
:::

## MCP Audit Logs {#audit-logs-and-usage-mcp-audit-logs}

Audit logs capture all MCP interactions that flow through the gateway.

### What's Logged {#audit-logs-and-usage-whats-logged}

- **MCP Requests**: Tool calls, resource access, and other MCP operations
- **MCP Responses**: Results returned from MCP servers
- **User Information**: Who made the request
- **Timestamps**: When the request occurred
- **Server Information**: Which MCP server handled the request

### Viewing Audit Logs {#audit-logs-and-usage-viewing-audit-logs}

Navigate to **Operations > Audit Logs**, then select **MCP** in the MCP Platform.

The audit log view shows:
- Timestamp
- User
- MCP Server
- Operation type
- Status (success/failure)

### Detailed View {#audit-logs-and-usage-detailed-view}

Click on any log entry to see additional details:
- Request and response metadata
- Error details (if applicable)
- Full request/response payloads and headers (Auditor role required)

### Filtering {#audit-logs-and-usage-filtering}

Filter logs by:
- Date range
- User or [agent](./agent-identities.md#audit), and actor kind
- MCP Server
- Operation type
- Status

An agent's calls are attributed to the agent and its key, with an **Agent** badge, and name the vMCP, the component, and the IDs of the profiles that granted the agent the vMCP. Profiles carry no configuration or OAuth grants. See [Audit fields](../reference/agent-identities.md#activity-audit).

### Retention {#audit-logs-and-usage-retention}

Audit logs are automatically deleted after **90 days** by default. To preserve logs beyond this period, use the export functionality before they are deleted. See [Server Configuration](../configuration/server-configuration.md) for retention settings.

### Exporting Audit Logs {#audit-logs-and-usage-exporting-audit-logs}

MCP audit logs can be exported for external analysis, compliance requirements, or long-term retention. See [Audit Log Export](../configuration/audit-log-export.md) for configuration options.

## Usage {#audit-logs-and-usage-usage}

Usage tracking provides aggregate statistics about MCP server activity.

### Metrics Available {#audit-logs-and-usage-metrics-available}

- **Request counts**: Total requests per server
- **User activity**: Which users are using which servers
- **Tool usage**: Most frequently called tools
- **Error rates**: Success/failure ratios
- **Response times**: Performance metrics

### Viewing Usage {#audit-logs-and-usage-viewing-usage}

Navigate to **Operations > Usage** in the MCP Platform.

### Use Cases {#audit-logs-and-usage-use-cases}

- **Cost management**: Understand which servers are most used
- **Capacity planning**: Identify servers that may need scaling
- **Adoption tracking**: See which tools are popular
- **Troubleshooting**: Identify servers with high error rates

## Access by Role {#audit-logs-and-usage-access-by-role}

**Power User / Power User+**
- View audit logs and usage for their own activity
- Metadata only (no request/response content)

**Admin / Owner**
- View audit logs and usage for all users
- Export MCP and LLM audit logs
- Metadata only (no request/response content)

**Auditor (add-on)**
- View full request/response payloads and headers
- Export audit logs with full content
- Read-only access to admin views

## Privacy Considerations {#audit-logs-and-usage-privacy-considerations}

Audit logs may contain sensitive information from MCP requests/responses and LLM gateway requests/responses. Consider:

- **Data retention**: Configure how long logs are kept (see [Retention](./audit-data.md#audit-logs-and-usage-retention))
- **Access control**: Limit who can view detailed logs
- **Export security**: Secure any exported log data
- **Compliance**: Ensure logging meets regulatory requirements
## Creating Exports {#audit-log-export-creating-exports}

Configure [export storage and credentials](../configuration/audit-log-export.md#storage-configuration) first. MCP and LLM exports share the storage configuration.

### One-Time Exports {#audit-log-export-one-time-exports}

One-time exports allow you to export MCP or LLM audit logs for a specific time range with optional filters.

1. **Navigate to Audit Logs**:

   - For MCP audit logs, go to Operations → Audit Logs → MCP
   - For LLM audit logs, go to Operations → Audit Logs → Model
   - Apply any desired filters

2. **Create Export**:

   - Click "Create Export" → "Create One-time Export"
   - If filters are applied, you'll be asked whether to include them

3. **Configure Export**:

   - **Name**: Descriptive name for the export
   - **Bucket**: Storage bucket name where exports will be saved
   - **Key Prefix**: Path prefix within the bucket. If empty, defaults to `mcp-audit-logs/YYYY/MM/DD/` for MCP exports and `llm-audit-logs/YYYY/MM/DD/` for LLM exports, based on the current date.
   - **Time Range**: Start and end dates/times
   - **Filters**: Additional filters to apply

4. **Submit Export**:
   - Click "Create Export" to start the process
   - Monitor progress in the exports list

### Scheduled Exports {#audit-log-export-scheduled-exports}

Scheduled exports run automatically at specified intervals. The first export uses the configured **Initial Backfill** to select retained history, or all retained logs if you choose **All Logs**. Existing schedules start this way on their first run after upgrading; previous run times are not treated as proof that data was exported.

After a successful export, each window starts five seconds before the end of the last successful window and ends at the scheduled cutoff. Empty successful exports advance progress too. Failed exports retry the same window; progress advances only after upload and completion status are saved. Each schedule has at most one unfinished export. Disabling a schedule prevents new windows, and re-enabling it resumes from its saved progress. A pending export keeps its captured settings; edits apply to future windows. Changing Initial Backfill after progress has been saved does not replay history.

Scheduled selection uses server update time, falling back to server creation time for older rows without an update timestamp. Event timestamps in exported records stay unchanged. This includes delayed local-agent submissions and later MCP responses to older requests. Consumers can receive duplicates from the five-second overlap or retries, and later versions of an event retain the same event ID. Consumers should account for both duplicates and updated versions.

The overlap covers brief write and commit delays. This is best-effort delivery: a write that remains invisible to export queries for more than five seconds can be missed. After an extended outage or a long disabled period, exports can recover only logs still retained by Obot; expired data cannot be recovered.

1. **Create Schedule**:

   - Click "Create Export" → "Create Export Schedule"
   - Configure the same options as one-time exports

2. **Schedule Configuration**:

   - **Frequency**: Hourly, Daily, Weekly, or Monthly
   - **Time**: Specific time to run (for daily/weekly/monthly)
   - **Day**: Day of week (weekly) or month (monthly)
   - **Initial Backfill**: Retained history to include before incremental exports begin
   - **Bucket**: Storage bucket name where exports will be saved
   - **Key Prefix**: Path prefix within the bucket. If empty, defaults to `mcp-audit-logs/YYYY/MM/DD/` for MCP exports and `llm-audit-logs/YYYY/MM/DD/` for LLM exports, based on the scheduled cutoff date.

3. **Manage Schedules**:
   - View and manage schedules in the "Export Schedules" tab
   - Enable/disable schedules as needed
   - Edit schedule configuration

### Admin Change Exports {#audit-log-export-admin-change-exports}

The [admin change history](../reference/agent-identities.md#admin-audit) records changes to agents, their API keys, the policies and profiles that name agents, and vMCPs' preconfigured OAuth, and the requests, approvals and revocations of agents acting on behalf of users. To export it, go to Operations → Audit Logs and click "Admin Change Exports", then click "Add Export" → "Create One-time Export" or "Create Export Schedule". The forms are the same as above, with these differences:

- **Key Prefix**: If empty, defaults to `admin-audit-events/YYYY/MM/DD/`.
- **Filters**: Resource kinds, actions, actors (users, agents, which make their own requests to act on behalf of users, or System for changes Obot makes itself), and resource IDs. The history has no free-text search.

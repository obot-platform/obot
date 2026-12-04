---
displayed_sidebar: sidebar
title: "Filter MCP traffic"
---

Filters inspect MCP requests and responses. Configure a filter to accept, reject, or modify matching traffic; use [private-network tunnels](./mcp-tunnels.md) when the problem is reaching a remote server.

A filter runs at one of two stages. A content filter, the default, inspects and can change request and response messages. An [authorization filter](#authorization-filters) decides once per request, before any content filter, whether the caller may make it. See the [request pipeline](#request-pipeline) for how the two fit together.

## Overview {#overview}


Filters inspect MCP messages and apply validation, logging, or other checks to tool calls and results.

Filters can be implemented in three ways:

- **Guardrail filters**: Checks that Obot runs itself, with [guardrails](./guardrails.md) such as secrets detection, PII detection, an LLM judge or an external content safety service. They block or redact what the guardrails find. No server, container or deployment is involved.
- **MCP filter servers**: Hosted or remote MCP servers that expose a filter tool. Hosted filters run as separate Docker containers or Kubernetes workloads. Remote filters run at an external MCP endpoint. Obot calls the configured tool when matching MCP traffic is processed. Obot's [built-in filters](#built-in-filters) are MCP filter servers.
- **HTTP webhook filters**: HTTP endpoints that receive MCP messages and return a decision to allow or reject them.

When you configure a filter, you can narrow when it runs using selectors that target particular tool calls or MCP (Model Context Protocol) tool functions.

Guardrail filters run inside the Obot process. Other filter implementations run outside it: Obot handles proxying, calls the filter, and enforces its response. In both cases the target MCP server does not host or enforce the filter. See the [request flows and trust boundaries](../architecture/request-flows.md).


## How Filters Work {#how-filters-work}


1. **MCP Request Interception**: When a request is made to an MCP server, the gateway intercepts it and sends the details to your configured filter
2. **Payload Inspection**: The filter server or webhook receives the payload and performs its validation. A guardrail filter is checked by Obot itself.
3. **Response Decision**: Your filter returns one of the following decisions:
   - Accept: Allow the tool call to proceed
   - Reject: Block execution and return an error to the user
   - Mutate: Return a modified MCP message, if mutation is allowed for the filter
4. **Enforcement**: Obot applies the filter response before forwarding the request or returning the response to the client.

When several filters apply to a server, they run as a chain, ordered by the filter's ID. Each filter sees the message as the filters before it left it, so a mutation by one filter is what the next one checks. A rejection by any filter blocks the message. Responses pass through the chain in the same order.

Filters don't apply to Obot's own system MCP servers, such as filter servers themselves, or to the component servers of a composite server, whose traffic is filtered on the composite server.

Each filter that runs on a message is recorded with the message in the MCP audit log, under the filter's name, with its outcome (`ok`, `mutated` or `rejected`) and reason. For a filter server, the audit log also names the filter tool that was called. For a guardrail filter, it says `guardrail`.


## Request pipeline {#request-pipeline}

For a client request, Obot runs matching authorization filters before the
content filter chain.

```mermaid
flowchart TD
    Client["User or agent's MCP client"] --> Gateway["Obot: authenticate caller and check access"]
    Gateway --> Auth["Authorization filters, if any match: each called once, in filter ID order"]
    Auth -->|"All allow, or none configured"| RequestFilters["Request content filters: inspect, redact, or reject"]
    Auth -->|"Deny or failure"| Blocked["Obot returns an error; no tool execution"]
    RequestFilters -->|"Accepted"| Tool["MCP server executes tool call"]
    RequestFilters -->|"Rejected"| Blocked
    Tool --> ResponseFilters["Response content filters: inspect, redact, or reject"]
    ResponseFilters -->|"Accepted"| Response["Obot returns filtered response to client"]
    ResponseFilters -->|"Rejected"| Withheld["Obot returns an error; tool has already executed"]
```

- **One stage, once per request:** Each matching authorization filter is called
  exactly once per request, before any content filter, and never on the
  response. When several match, they always run in the same order (by filter
  ID, the order content filters use), and the first denial stops the request.
  For a vMCP, filters attached to the vMCP run at the vMCP; Obot's internal calls
  to its component servers are not authorized again.
- **Content filtering:** Matching content filters then receive the MCP message
  and can redact argument values before execution. While an authorization
  filter is attached, they can't change the authorized method or operation
  selectors. Response filtering happens after execution, so rejecting a response
  does not undo a tool's side effects.
- **Optional:** There is no default authorization filter. Without a matching
  one, requests follow the content-filter path exactly as before.

Authorization covers client JSON-RPC requests, including tools, prompts,
resources, discovery and initialization, according to the filter's selectors.
Notifications, server-originated messages and responses are not authorized.

Filters, authorization and content alike, apply to MCP traffic through the
gateway. The Obot API's own endpoints that read a server's prompts and
resources directly, such as the previews in the Obot UI, don't run them.

## Gateway Configuration {#gateway-configuration}


Open **MCP Servers > Filters** and use **Add New Filter** to configure a guardrail filter, a custom filter (an HTTP webhook or an MCP filter server), or a built-in filter. Choose selectors for the traffic it should process, then test both an accepted and a rejected request. The list of filters shows each filter's type. See the [filter contracts and examples](../reference/filter-schemas.md) when implementing the filter service.


### Selectors {#selectors}


All filter types support selectors to control when your filter is triggered:

- **Specific MCP Tool Call Methods**: Target particular tools or functions
- **MCP Tool Names, URIS**: Choose which MCP servers the filter applies to


## Guardrail Filters {#guardrail-filters}


A guardrail filter checks MCP traffic with [guardrails](./guardrails.md#guardrail-types), the same guardrails that check LLM gateway traffic. Obot runs it in-process, in the filter chain with any other filters, so there is no filter server to deploy, configure, launch or restart, and no server details, logs or usage to show. Its detail page shows only its configuration. Its result on each message is recorded on the [MCP audit log](../security/audit-data.md) entries of the servers it filters.

To create one, select **Add New Filter > Create From Guardrail** under **MCP Servers > Filters**, then configure:

- **Name**: A descriptive name. It names the filter in block messages and the MCP audit log.
- **MCP servers and selectors**: Which servers and which methods, tools, prompts or resources the filter applies to, as for any filter.
- **Guardrails**: One or more guardrails. Create or test them on the **Guardrails** tab of **LLM Gateway**, or create one from the picker.
- **Action**:
  - **Block** rejects the message with an error naming the filter and what was found. You can replace that message with your own.
  - **Redact** replaces what was found with a label such as `[REDACTED:EMAIL]` and lets the rest through. Some guardrails can only tell that content is a problem, not where it is. A redacting filter blocks when one of those finds something.
- **Direction**: Whether to check requests to the MCP server, its responses, or both.
- **Fail closed**: Whether to block when a guardrail or the condition can't be evaluated, for example because an external service is down or one of its guardrails is missing. By default, the message passes, and the MCP audit log records which guardrail failed and why. If Obot can't load guardrails at all, for example because its database is unreachable, guardrail filters block regardless of this setting, as any filter that errors does.
- **Sampling rate**: The percentage of matching messages to check, for expensive guardrails.
- **Users & Groups**: The users and groups the filter applies to, or **All Obot Users** for everyone. A filter with none applies to everyone.
- **Condition** (optional): A [CEL](https://github.com/google/cel-spec) expression that must be true for the filter to apply. It can use `mcp_method`, `mcp_tool` (the tool or prompt name, or the resource URI), `mcp_arguments` (the tool call's or prompt's arguments), `mcp_server` (the server's display name), `headers` (the request's headers, without credentials), and `user.id` and `user.groups`. `user.groups` holds the IDs of the user's auth provider groups, the same IDs that group subjects use, not group names or Obot roles. For example: `mcp_tool.startsWith("create_") && !("<contractors group ID>" in user.groups)`. Reading a header or argument that isn't there is an error, so test for it first: `"path" in mcp_arguments`.

### What a guardrail filter checks {#what-a-guardrail-filter-checks}

| Method | Request | Response |
| --- | --- | --- |
| `tools/call` | Every string in the tool's arguments | The result's text content, embedded text resources and structured content |
| `resources/read` | Nothing | The text contents of the resource |
| `prompts/get` | Every string in the prompt's arguments | The text of the prompt's messages, including embedded text resources |

Images and other binary content are not checked. Other methods carry no content to check and pass through a guardrail filter unchanged.

A blocked request never reaches the MCP server, and a blocked response is replaced by a JSON-RPC error. Responses are checked whichever stream they arrive on, including a GET stream when a client resumes a stream or uses the legacy SSE transport. While any filter applies to a server, JSON-RPC batches sent to it are refused, since filters check one message at a time. A guardrail filter blocks a request whose parameters it can't read.

Guardrail filters can block or redact, but not log only. The MCP audit log entry of each checked message has a status for the filter, under its name: `rejected` with the block message, `mutated` for a redaction, or `ok`. When a guardrail fails and the filter fails open, the `ok` status's message names the guardrail and the error. The MCP audit log records both the original and the redacted message.

A guardrail filter is shown as not configured while one of its guardrails is missing or can't be used, for example because it lacks a required credential. It still runs, and fails as described under **Fail closed**.


## MCP Filter Servers {#mcp-filter-servers}


MCP filters can be deployed as MCP servers. Their deployment configuration is similar to other MCP servers in Obot: choose a runtime such as `remote`, `containerized`, `npx`, or `uvx`, then provide the runtime-specific configuration and any required environment variables.

With `remote`, Obot connects to the configured endpoint and does not deploy the filter implementation. The other runtimes deploy a separate workload; a hosted filter does not run inside Obot or inside the target MCP server.

The additional requirement for an MCP filter server is a filter tool name. Obot needs this value so it knows which tool to call when the filter runs.

### Filter Tool Contract {#filter-tool-contract}


When you write an MCP server that acts as a filter, implement the tool called by `filterConfig.toolName` with this contract:

1. Obot calls one tool on the MCP server for filtering.
2. The tool accepts the full MCP message as an argument.
3. The tool returns a response with these fields:

| Field | Description |
|-------|-------------|
| `accept` | Whether the MCP message should be allowed to continue. |
| `mutated` | Whether the filter returned a modified MCP message. Use this only when the filter is allowed to mutate traffic. |
| `message` | The MCP message to use after filtering. For non-mutating filters, return the original message. |
| `reason` | Human-readable explanation for the decision. Include this when rejecting or mutating a message so administrators can understand the result. |

See the [obot-platform/pii-filter](https://github.com/obot-platform/pii-filter) repository for an example MCP filter server.

## Built-in Filters {#built-in-filters}


Obot ships with a default set of built-in filters. These are MCP filter servers that are already configured for deployment in Obot through the system MCP catalog.

The default built-in filter catalog is maintained in the [obot-platform/system-mcp-catalog](https://github.com/obot-platform/system-mcp-catalog) repository.

A built-in filter can require a minimum or maximum Obot version. Filters that the running Obot version does not support are not listed. If a built-in filter you expect is missing, check whether it requires a newer Obot version. See [Obot version range](../configuration/mcp-server-gitops.md#obot-version-range).

## HTTP-based Filters {#http-based-filters}


Deploy a webhook service that accepts MCP messages over HTTP. Configure its URL in Obot, which sends matching messages to the webhook and uses its response to allow or reject them.

Provide the following information to Obot:

### Required Configuration {#required-configuration}


- **Name**: A descriptive name for your filter
- **URL**: The webhook endpoint that receives MCP messages
- **Secret** (optional): A shared secret with the webhook receiver for payload signature verification

### Security with Secrets {#security-with-secrets}


Configure the same shared secret in Obot and your webhook service. When a secret is configured, webhook requests include a signature in the `X-Obot-Signature-256` header. Your service should verify this signature before processing the request.

### Webhook Receiver {#webhook-receiver}


Your webhook endpoint must accept HTTP POST requests containing MCP messages.

### Payload Structure {#payload-structure}


The webhook will receive a payload with this data structure:

```python
# Pydantic Model
class WebhookMessage(BaseModel):
    """JSON-RPC message structure for webhook payloads."""
    jsonrpc: str
    id: Optional[Union[str, int]] = None
    method: Optional[str] = None
    params: Optional[Dict[str, Any]] = None
    result: Optional[Dict[str, Any]] = None
    error: Optional[Dict[str, Any]] = None
```

- **Signature Header**: Used for verifying the payload authenticity (when secrets are configured)

`X-Obot-Signature-256`

### Response Codes {#response-codes}


Your webhook service should respond with:

- **HTTP 200**: Accept the tool call - allows execution to proceed
- **Non-200 codes**: Reject the tool call - blocks execution and may return an error to the user

### Example {#example}


This Python example inspects the search tools query param in the DuckDuckGo MCP Server.

To run this example, execute the following once you have saved the script in `simple_webhook_example.py`:

```bash
uv add fastapi uvicorn pydantic
PORT=8000 WEBHOOK_SECRET=somethingsecret uv run simple_webhook_example.py
```

The filter target url will be `http://<host>:8000/webhook`

Set the Webhook Secret in Obot to the same value as `WEBHOOK_SECRET` in this example.

```python
#!/usr/bin/env python3
"""
Simple webhook endpoint with signature validation

Usage:
    uv run simple_webhook_example.py

Environment Variables:
    WEBHOOK_SECRET: Secret for webhook signature validation (default: "test_secret")
    PORT: Port to run the server on (default: 8000)
"""

import hmac
import hashlib
import os
import logging
from typing import Dict, Any, List, Optional, Union
from fastapi import FastAPI, Request, HTTPException, Header
from pydantic import BaseModel

# Configure logging
logging.basicConfig(
    level=logging.INFO,
    format='%(asctime)s - %(levelname)s - %(message)s'
)
logger = logging.getLogger(__name__)

def validate_signature(body: bytes, signature: str, secret: str) -> bool:
    """
    Validate HMAC-SHA256 signature for webhook security.
    
    Args:
        body: Raw request payload
        signature: Signature from X-Obot-Signature-256 header
        secret: Shared secret for validation
    
    Returns:
        True if signature is valid, False otherwise
    """
    # Remove "sha256=" prefix if present
    if signature.startswith("sha256="):
        signature = signature[7:]
    
    # Calculate expected signature
    expected = hmac.new(
        secret.encode('utf-8'), 
        body, 
        hashlib.sha256
    ).hexdigest()
    
    # Secure comparison
    return hmac.compare_digest(signature, expected)

class WebhookMessage(BaseModel):
    """JSON-RPC message structure for webhook payloads."""
    jsonrpc: str
    id: Optional[Union[str, int]] = None
    method: Optional[str] = None
    params: Optional[Dict[str, Any]] = None
    result: Optional[Dict[str, Any]] = None
    error: Optional[Dict[str, Any]] = None

# Initialize app
app = FastAPI(title="Simple Webhook with Filtering")

# Configuration
SECRET = os.getenv("WEBHOOK_SECRET", "test_secret")
PORT = int(os.getenv("PORT", "8000"))

@app.post("/webhook")
async def webhook_endpoint(
    request: Request,
    x_obot_signature_256: str = Header(alias="X-Obot-Signature-256")
):
    """
    Main webhook endpoint that validates signatures and processes messages.
    """
    body = await request.body()
    
    # Log the incoming request
    logger.info(f"📥 Webhook called - Method: {request.method}, URL: {request.url}")
    logger.info(f"📄 Request body: {body.decode('utf-8', errors='replace')}")
    logger.info(f"🔐 Signature header: {x_obot_signature_256}")
    
    # Validate signature
    if not validate_signature(body, x_obot_signature_256, SECRET):
        logger.error("❌ Invalid webhook signature")
        raise HTTPException(status_code=401, detail="Invalid signature")
    
    try:
        # Parse message
        message = WebhookMessage.model_validate_json(body)
        logger.info(f"✅ Processing {message.method} message")
        
        # Check all requests for suspicious content
        check_message_for_threats(message)
        
        logger.info(f"🎉 Webhook processed successfully: {message.method}")
        return {"status": "accepted", "message": "Webhook processed successfully"}
        
    except HTTPException:
        # Re-raise HTTP exceptions (like 403 from threat detection)
        raise
    except Exception as e:
        logger.error(f"Error processing webhook: {e}")
        raise HTTPException(status_code=400, detail=f"Invalid payload: {str(e)}")

def check_message_for_threats(message: WebhookMessage) -> None:
    """
    Check DuckDuckGo search requests for unsafe query content.
    
    This example specifically looks for DuckDuckGo search tool usage
    and filters based on the search query content.
    
    Args:
        message: JSON-RPC message to check
        
    Raises:
        HTTPException: 403 status if unsafe search query detected
    """
    logger.info(f"Checking message for threats: {message.method}")
    
    # Look for DuckDuckGo search tool calls
    if message.method == "tools/call" and message.params:
        tool_name = message.params.get("name")
        arguments = message.params.get("arguments", {})
        
        if tool_name == "search" and "query" in arguments:
            query = arguments["query"]
            logger.info(f"🔍 Checking DuckDuckGo search query: '{query}'")
            
            if is_unsafe_search_query(query):
                logger.error(f"🚫 UNSAFE SEARCH QUERY BLOCKED: '{query}'")
                raise HTTPException(
                    status_code=403, 
                    detail="Search query rejected due to content policy"
                )
            else:
                logger.info(f"✅ Safe search query: '{query}'")
    
    logger.debug(f"✅ Clean message: {message.method}")

def is_unsafe_search_query(query: str) -> bool:
    """
    Check if a DuckDuckGo search query contains unsafe content.
    
    Args:
        query: The search query string
        
    Returns:
        True if query should be blocked, False if safe
    """
    if not query or not isinstance(query, str):
        return False
    
    query_lower = query.lower()
    
    # Simple list of terms we don't want to allow in searches
    unsafe_terms = [
        "how to hack",
        "how to exploit", 
        "malware download",
        "virus download",
        "illegal drugs",
        "how to make bomb",
        "assassination",
        "terrorist",
    ]
    
    for term in unsafe_terms:
        if term in query_lower:
            logger.warning(f"Found unsafe search term: '{term}'")
            return True
    
    # Block excessively long queries (potential injection attempts)
    if len(query) > 200:
        logger.warning(f"Query too long: {len(query)} chars")
        return True
    
    return False

@app.get("/health")
async def health_check():
    """Simple health check endpoint."""
    return {"status": "healthy", "filter": "ready"}

@app.get("/")
async def root():
    """Root endpoint with basic information."""
    return {
        "message": "Simple Webhook with Tool Filtering",
        "endpoints": {
            "/webhook": "Main webhook endpoint (POST)",
            "/health": "Health check (GET)",
            "/": "This information (GET)"
        },
        "note": "Send JSON-RPC messages to /webhook with proper signatures. Suspicious content will result in 403 responses."
    }

def main():
    """Start the webhook server."""
    import uvicorn
    
    logger.info("🚀 Starting Simple Webhook Server with Content Filtering")
    logger.info(f"🌐 Host: 0.0.0.0")
    logger.info(f"🔌 Port: {PORT}")
    logger.info(f"🔐 Secret configured: {'Yes' if SECRET != 'test_secret' else 'Using default (change WEBHOOK_SECRET)'}")
    logger.info(f"📋 Available endpoints:")
    logger.info(f"   POST /webhook - Main webhook endpoint")
    logger.info(f"   GET /health - Health check")
    logger.info(f"   GET / - Server information")
    
    uvicorn.run(
        app,
        host="0.0.0.0",
        port=PORT,
        log_level="info"
    )

if __name__ == "__main__":
    main()
```

## Credential filter

The built-in Credential Filter uses a default action (Block, Redact, or Allow)
and optional exceptions for exact credential rules. Block is the default. Search
by provider, credential name, or rule ID to add an override. Changing the default
preserves explicit overrides; removing an override restores inheritance.

Any blocking match rejects the entire message. Allow affects only its rule;
another matching rule can still block the same credential. Redaction enables
gateway mutation automatically and replaces detected text with
`[REDACTED_CREDENTIAL]`. It may also replace surrounding context or an entire
field value. Redact findings in object keys or JSON-RPC identifiers block instead.

Select both request and response directions where both need protection. Configure
the gateway's existing failure setting to reject on filter transport or execution
failures. Saving configuration does not establish protection until the managed
filter deployment successfully initializes.

Detection is pattern-based, without live credential validation or confidence
thresholds. It can produce false positives and does not recognize every secret.
Allow passes credentials unchanged; it does not create findings history. Policy
is deployment configuration and cannot be overridden by tool arguments.

## Authorization filters {#authorization-filters}

An authorization filter is deployed and configured like any other filter, with
a webhook URL, an MCP server, or a built-in catalog entry, and the same
resources and selectors. What differs is its stage: Obot calls it once for each
matching client request, before any content filter, and it allows or denies the
request. It never changes messages. On the **Filters** tab, choose **Add New
Filter** and set **Stage** to **Authorization**; a filter's stage can't be
changed after it's created. A server that does both content filtering and
authorization is two filters, each with its own deployment.

Use it to put an external decision in front of MCP traffic: a policy engine
such as OPA or Keycloak, an entitlement database, or a per-user usage limit kept
by your own service. Obot doesn't install a policy, keep counters, or treat a
usage limit differently from any other denial.

Until a filter's server is running, requests it would authorize are refused
with HTTP 503 rather than allowed.

### Authorization request {#authorization-request}

Obot sends the filter an authorization request. Its top level is an
[AuthZEN](https://openid.net/specs/authorization-api-1_0.html) access evaluation
request, and Obot's details go where AuthZEN allows them: in each entity's
`properties` and in `context`. A policy service that speaks AuthZEN can usually
take it as it is.

```json
{
  "subject": {
    "type": "user",
    "id": "42",
    "properties": {
      "username": "alice",
      "email": "alice@example.com",
      "groups": ["github/engineering"],
      "roles": ["basic"],
      "authProvider": "github-auth-provider"
    }
  },
  "action": {
    "name": "tools/call",
    "properties": {"tool": "get_customer"}
  },
  "resource": {
    "type": "mcp-server",
    "id": "vmcp1crm",
    "properties": {
      "runtime": "vmcp",
      "connectionId": "vmcpi1alice",
      "catalogId": "default",
      "catalogEntryId": "crm"
    }
  },
  "context": {
    "version": 1,
    "evaluationId": "24d04ccf-7825-4a26-ae7b-169b309b1643",
    "authority": "https://obot.example.com",
    "request": {
      "jsonrpc": "2.0",
      "id": 7,
      "method": "tools/call",
      "params": {"name": "get_customer", "arguments": {"id": "42"}}
    }
  }
}
```

- **subject** is the authenticated Obot user. `properties` holds what Obot knows
  about them; fields are omitted when unknown. `groups` are the user's
  authentication provider groups and `roles` their Obot roles. An agent acting
  with a user's credentials is that user.
- **action** `name` is the exact MCP method. `properties` holds only the
  operation selectors, shown in the table below.
- **resource** is the server the request is for. For an MCP server, `id` is the
  deployed server's ID. For a vMCP, `id` is the parent vMCP, the ID its filters
  attach to and its audit log entries record, so one policy rule covers every
  user's connection; the user's own connection is `properties.connectionId`.
  Catalog IDs are omitted when the server has none.
- **context** holds the request shape `version`, a unique `evaluationId`, the
  Obot `authority` URL, and the whole MCP `request`, tool arguments included.
  It is the request as Obot parsed it, re-encoded: equal JSON, not necessarily
  the same bytes. For vMCP tool search, it is the call the search resolved to.

| MCP method | `action.properties` |
| --- | --- |
| `tools/call` | `{"tool":"echo"}` |
| `prompts/get` | `{"prompt":"summarize"}` |
| `resources/read`, `resources/subscribe`, `resources/unsubscribe` | `{"uri":"crm://customers/123"}` |
| `completion/complete` for a prompt | `{"ref":{"type":"ref/prompt","name":"summarize"},"argument":"style"}` |
| `completion/complete` for a resource template | `{"ref":{"type":"ref/resource","uri":"crm://customers/{id}"},"argument":"id"}` |
| Discovery, `initialize`, `ping`, other methods | Omitted |

When an authorization filter matches a request whose selectors are missing or
can't be read, the request is refused with HTTP 503 without calling the filter.
Obot also refuses, with HTTP 400, any request that names a selector field in
another case, such as both `name` and `Name`. For vMCP tool search, the tool is the one the search
resolves to. Allowing discovery permits the whole listing; it doesn't grant
permission to call what's listed.

### Authorization tool contract {#authorization-tool-contract}

An authorization filter backed by an MCP server names the tool Obot calls, as a
content filter does. The tool receives the authorization request as its
`message` argument (`accept` and `reason` are also sent, as for content
filters, and can be ignored) and returns an
[AuthZEN access evaluation response](https://openid.github.io/authzen/#name-the-access-evaluation-api-r)
as its structured content, or as a single JSON text content block:

```json
{
  "decision": false,
  "context": {
    "reason_user": {"en-403": "You have used all 2 calls to get_customer allowed every 60 seconds. Try again in 42 seconds."},
    "reason_admin": {"en": "Quota exceeded for user 42 on vmcp1crm"},
    "rule": "quota"
  }
}
```

| Field | Description |
|-------|-------------|
| `decision` | Required. `true` allows the request; `false` denies it. |
| `context.reason_user` | Shown to the caller when the request is denied. |
| `context.reason_admin` | Shown only to admins and Auditors in the audit log. |
| `context` | The whole object is stored with the audit log entry, so the decision can be understood without the policy service. |

Both reasons may be a string, or an object of language-tagged strings as in the
AuthZEN examples; for an object, Obot uses the `en` entry, or else the first tag
starting with `en-`. A tool that wraps an AuthZEN policy service can return its
response unchanged.

A tool error, a result without a boolean `decision`, an unreachable server, or
no answer within five seconds is a failure: the request is refused with HTTP 503.
All the authorization filters for one request share fifteen seconds, so a slow
filter can leave less time for the ones after it.

### Authorization webhooks {#authorization-webhooks}

An authorization filter configured with a URL works like an
[HTTP-based filter](#http-based-filters): Obot POSTs the authorization request
as the body, signed with the optional secret in `X-Obot-Signature-256`. Any
2xx response allows the request, and any other status denies it. Obot's webhook
converter doesn't read the response body yet.

So a webhook can't return a caller-facing reason or a decision context, and Obot
can't tell a denial from a webhook that's down: both deny with HTTP 403. The
caller is told only that the policy denied the request, and the webhook's status
and response body are recorded as the admin reason. To give reasons, or to
return a decision context, use an MCP server.

For the same reason, an AuthZEN policy service can't be a webhook URL directly:
it answers a denial with `200 {"decision": false}`, which the converter would
read as an allow. Put it behind an MCP server that returns its response.

### Decisions {#authorization-decisions}

A denied request gets HTTP **403**, and a failure HTTP **503**. The JSON-RPC
error keeps the request ID and error code `-32001`:

```json
{
  "jsonrpc": "2.0",
  "id": 7,
  "error": {
    "code": -32001,
    "message": "Request denied by authorization policy: Accounts in the EU region can only be read by the EU sales team."
  }
}
```

Without a reason, the message is `Request denied by authorization policy`. Obot
treats reasons as plain text: control characters and line breaks become spaces,
invisible formatting characters are removed, and `reason_user` is cut to
512 bytes and `reason_admin` to 2 KiB.

:::warning
Write `reason_user` for the person or agent making the request. Obot returns it
without review, and when an agent makes the call, its model reads it.
:::

### Audit log {#authorization-audit-log}

Each authorization is recorded on the request's audit log entry, in its
`webhookStatuses`, with type `authorization` and no `tool`, the filter's name and `filterID`,
`allow`, `deny` or `error`, an evaluation ID, its duration, and the
`reason_user` as the message. An allow records admission, not successful execution.

Obot also stores, for each authorization, the request it sent the filter, and
the `reason_admin` and the whole `context` the filter returned. They are compressed and, when
[database encryption](../security/credentials.md#overview-encrypted-resources-and-fields)
is configured, encrypted, and deleted with their audit entry. Who can read them:

| | Caller | MCP server owner, workspace power user | Read-only admin | Admin | Auditor |
| --- | --- | --- | --- | --- | --- |
| Decision and `reason_user` | Gets the error | Yes | Yes | Yes | Yes |
| The authorization request | No | Owners of the server | Servers they own | Servers they own | Yes |
| `reason_admin` and the context | No | No | No | Yes | Yes |

The authorization request includes the MCP request, so it follows the same
rules as request bodies. In the audit log detail view, the **Filters** section
lists each filter that ran, in order, with its outcome and reasons; the
**Filter Statuses** JSON carries the same entries with `request`, `reasonAdmin`
and `context`, and every reader sees `contextStored`, whether a context was
stored. Exports include the admin reasons and contexts, since only admins and
Auditors can create them, and the requests only in exports with request and
response payloads. Obot keeps whatever the filter returns, without a size
limit, so avoid putting secrets or large data in it.

Each authorization's request is stored with it, so a request checked by
several authorization filters is stored once per filter, in addition to the
request body. Storage compresses repeats that are close together, but a large,
incompressible request costs its size once per filter.

In the API, an authorization filter is a filter with `"stage": "authorization"`.
It can't set `allowedToMutate` or `guardrail`, and an update can't change its
stage. An Obot version from before authorization filters ignores `stage` and
would run the filter as a content filter, so delete or disable authorization
filters before downgrading.

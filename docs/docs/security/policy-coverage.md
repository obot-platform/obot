---
title: "Roles and access policies"
---

Roles determine platform capabilities. Resource policies and profiles determine which resources a caller can use. Review both.

| Control | What it governs | Important limit |
|---|---|---|
| [User roles](./policy-coverage.md#user-roles-available-roles) | Administration, publishing, and audit visibility | Owner/Admin does not automatically include sensitive audit payload access |
| [MCP access policies](../mcp-gateway/access.md) | Catalog server access | Does not replace shared-vMCP profiles |
| [vMCP profiles](../mcp-gateway/access.md#virtual-mcps-tools-and-profiles) | Shared endpoint and tool grants | Matching grants are additive |
| [Model policies](../functionality/model-access-policies.md) | Accessible models | A configured provider alone does not grant model access |
| [Skill policies](../registries/publish-skills.md) | Skill discovery and installation | Administrators bypass these grants; downloaded copies remain |
| [API keys](../functionality/api-keys.md) | Programmatic credential capabilities | Cannot exceed the owning user's access |
| [Agent identities](./agent-identities.md) | Non-human principals with their own keys | Have no roles or groups; access comes only from vMCP profiles, model policies and skill policies that name them |
| [Sentry allowlists](../device-management/enforcement.md) | Supported local client tool calls | Stable for Claude Code and beta for other clients ([support levels](../device-management/enforcement.md#tool-call-enforcement)); runs on the user's device; [limitations](../device-management/enforcement.md#limitations) and fail-closed behavior apply |


Use a regular test account with the intended group membership to verify grants. Review broadly matching profiles and policies before concluding a narrow rule is ineffective. [User management](./authentication.md) describes administrative account controls.

Obot uses role-based access control to manage what users can do in the MCP Platform. Each role has different permissions and sees different parts of the interface.

## Available Roles {#user-roles-available-roles}

### Owner {#user-roles-owner}

Full platform management plus the ability to assign the Owner and Auditor roles to users.

### Admin {#user-roles-admin}

Full platform management, including server and model configuration, users, and platform settings. Cannot assign the Owner or Auditor roles.

### Power User+ {#user-roles-power-user}

All Power User permissions plus the ability to create MCP Registries and share MCP servers with other users.

### Power User {#user-roles-power-user-1}

All Standard User permissions plus publishing custom MCP servers (personal use only) and viewing Audit Logs and Usage statistics for their activity.

### Standard User {#user-roles-standard-user}

Connect to approved MCP servers and use models granted through access policies.

### Read-Only Admin {#user-roles-admin-read-only}

Read-Only Admins can inspect administrative configuration and organization-wide audit metadata. Obot masks sensitive values in administrative configuration.

Admins and Owners can grant Read-Only Admin directly or through an identity-provider group. The add-on preserves the user's existing base role and personal capabilities, including any Power User workspace. Admins and Owners inherit this access, and promotion to either role removes a direct Read-Only Admin grant.

Read-Only Admins can inspect audit export jobs and schedules and view captured device scan files. Captured files can include credentials from the scanned device. Combine Read-Only Admin with Auditor to inspect sensitive audit payloads and run exports with those payloads.

### Auditor {#user-roles-auditor}

Auditor is an add-on that grants sensitive audit access across the platform, including MCP request and response bodies. Users can view payloads for their own MCP servers through their existing permissions. Auditor can be combined with any base role and with Read-Only Admin.

Auditors also have read access to administrative areas including users, groups, MCP catalogs, and billing. Assign [Read-Only Admin](#user-roles-admin-read-only) when someone needs to inspect administrative configuration with sensitive values masked.

## Role Comparison {#user-roles-role-comparison}

| Capability | Standard | Power | Power+ | Admin | Owner |
|------------|-------|-------|--------|-------|-------|
| Connect to MCP servers | Yes | Yes | Yes | Yes | Yes   |
| View Audit Logs | | Yes* | Yes* | Yes** | Yes** |
| View Usage | | Yes* | Yes* | Yes | Yes   |
| View admin configuration (servers, models, users, settings) | | | | Yes | Yes   |
| Publish personal MCP servers | | Yes | Yes | Yes | Yes   |
| Share MCP servers through registries | | | Yes | Yes | Yes   |
| Manage Filters | | | | Yes | Yes   |
| Server Scheduling | | | | Yes | Yes   |
| User Management | | | | Yes | Yes   |
| App Preferences | | | | Yes | Yes   |
| Assign Owner/Auditor roles | | | | | Yes   |

\* Only for servers they deployed

\*\* Metadata only. Full request/response bodies require the Auditor role. Owners can assign Auditor to themselves, but this is an explicit action to prevent accidental exposure to sensitive data.

## Security Model {#user-roles-security-model}

Obot's MCP hosting platform runs the MCP servers that users add. The **Power User** and **Power User+** roles can publish and deploy MCP servers — including `npx` (npm) and `uvx` (PyPI) packages, and **containerized** servers that run an arbitrary OCI image with a user-supplied command, arguments, and environment. By design, these roles can therefore cause code to execute on Obot's MCP hosting backend.

Treat Power User and Power User+ as **privileged** roles. Grant them only to users you trust to run code on your infrastructure, and harden the hosting backend so that the code those users deploy stays contained:

- **Docker deployments** bind-mount the host Docker socket, so a containerized MCP server runs on the host Docker daemon — effectively host-level access on that machine. Use Docker deployments only for development or single-machine, single-tenant use. See [Docker Deployment](../installation/docker-deployment.md).
- **Kubernetes deployments** isolate each MCP server in its own pod. For multi-tenant or untrusted users, keep the restricted Pod Security Admission policy and the MCP NetworkPolicy enabled (both are on by default), and consider a sandboxed container runtime such as gVisor or Kata Containers. See [MCP Deployments in Kubernetes](../configuration/mcp-deployments-in-kubernetes.md).

The [default role for new users](./policy-coverage.md#user-roles-default-role-for-new-users) is configurable. Do not default new users to Power User or Power User+ unless every user who can sign up is trusted to run code on your infrastructure.

## Managing User Roles {#user-roles-managing-user-roles}

### Updating a User's Role {#user-roles-updating-a-users-role}

1. Navigate to **Identity & Access > Users**
2. Click the three vertical dots on the user's current role
3. Click **Update Role**
4. Select the new role

### Default Role for New Users {#user-roles-default-role-for-new-users}

Configure the default role for new users on the **Identity & Access > Roles** page. The role picker offers Standard User, Power User, Power User+, and Admin.

### Roles from Groups {#user-roles-roles-from-groups}

Assign a base role, an add-on, or both to an identity-provider group on **Identity & Access > Groups**. Obot chooses the highest base role across direct and group assignments in this order: Owner, Admin, Power User+, Power User, and Standard User. An active assignment can grant Auditor or Read-Only Admin. Obot ignores Read-Only Admin mappings for users who are currently Admins or Owners. Removing the last source revokes the add-on.

### Pre-Assigning Roles {#user-roles-pre-assigning-roles}

Obot does not assign roles based on email addresses. To give users a role before they log in, assign the role in Obot to a group that your identity provider supplies, such as a group pushed through [Okta SCIM](../configuration/okta-scim.md):

1. Navigate to **Identity & Access > Groups**
2. Click **Add Assignment**
3. Select the group and the role

Members of the group get the role while they belong to it. The role is added to the role stored on each user, so it doesn't appear as a change to their own role. To change a user's own role instead, [update the user's role](#user-roles-updating-a-users-role) after they log in for the first time.

To provision the first Owner of a deployment that uses the built-in Local provider, set `OBOT_SERVER_LOCAL_AUTH_INITIAL_OWNER_EMAIL`. See [Server Configuration](../configuration/server-configuration.md).

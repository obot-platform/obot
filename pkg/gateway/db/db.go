package db

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/obot-platform/obot/pkg/gateway/types"
	"gorm.io/gorm"
)

const (

	// migrationLockID is the Postgres advisory lock that serializes the gateway migrations
	// across Obot replicas.
	migrationLockID int64 = 0x6f626f7467776d // "obotgwm"
)

type DB struct {
	gormDB      *gorm.DB
	sqlDB       *sql.DB
	autoMigrate bool
}

func New(db *gorm.DB, sqlDB *sql.DB, autoMigrate bool) (*DB, error) {
	return &DB{
		gormDB:      db,
		sqlDB:       sqlDB,
		autoMigrate: autoMigrate,
	}, nil
}

func (db *DB) AutoMigrate() (err error) {
	if !db.autoMigrate {
		return nil
	}

	tx := db.gormDB.Begin()
	defer func() {
		if err != nil {
			tx.Rollback()
		} else {
			tx.Commit()
		}
	}()

	// Replicas that start together would all run the migrations at once, and Postgres
	// doesn't make creating the same table concurrently safe: all but one fail with a
	// duplicate key on pg_type_typname_nsp_index. The lock makes them take turns, and
	// commit or rollback releases it.
	if db.gormDB.Name() == "postgres" {
		if err = tx.Exec("SELECT pg_advisory_xact_lock(?)", migrationLockID).Error; err != nil {
			return fmt.Errorf("failed to lock the gateway migrations: %w", err)
		}
	}

	if err = tx.AutoMigrate(&types.Migration{}); err != nil {
		return fmt.Errorf("failed to migrate migration table: %w", err)
	}

	// Only run PostgreSQL-specific migrations if using PostgreSQL
	if db.gormDB.Name() == "postgres" {
		if err = addAuthProviderNameAndNamespace(tx); err != nil {
			return fmt.Errorf("failed to add auth provider name and namespace: %w", err)
		}
	}

	if err = addIdentityAndUserHashedFields(tx); err != nil {
		return fmt.Errorf("failed to add identity and user hashed fields: %w", err)
	}

	if err = dropMCPOAuthTokensTableForUserIDPrimaryKey(tx); err != nil {
		return fmt.Errorf("failed to drop mcp_server_instance table: %w", err)
	}

	if err = migrateIfEntryNotFoundInMigrationsTable(tx, "auditor_user_role", migrateUserRoles); err != nil {
		return fmt.Errorf("failed to migrate user roles: %w", err)
	}

	if err = migrateMCPAuditLogClientInfo(tx); err != nil {
		return fmt.Errorf("failed to migrate mcp_audit_log client info: %w", err)
	}

	if err = migrateRunTokenActivityInputOutput(tx); err != nil {
		return fmt.Errorf("failed to rename run_token_activities token columns: %w", err)
	}

	if err = dropRunTokenActivityPersonalToken(tx); err != nil {
		return fmt.Errorf("failed to drop run_token_activities personal_token column: %w", err)
	}

	if err = dropUserVerifiedEmail(tx); err != nil {
		return fmt.Errorf("failed to drop users verified_email column: %w", err)
	}

	if err = migrateUserDailyTokenLimits(tx); err != nil {
		return fmt.Errorf("failed to rename users daily token limit columns: %w", err)
	}

	if err = migrateIfEntryNotFoundInMigrationsTable(tx, "drop_session_cookies", dropSessionCookiesTable); err != nil {
		return fmt.Errorf("failed to drop session_cookies table: %w", err)
	}

	if err = migrateIfEntryNotFoundInMigrationsTable(tx, "drop_sessions", dropSessionsTable); err != nil {
		return fmt.Errorf("failed to drop sessions table: %w", err)
	}

	if err = migrateIfEntryNotFoundInMigrationsTable(tx, "remove_github_groups", removeGitHubGroups); err != nil {
		return fmt.Errorf("failed to remove GitHub groups: %w", err)
	}

	if err = migrateIfEntryNotFoundInMigrationsTable(tx, "drop_obot_mcp_tokens", dropObotMCPTokensTable); err != nil {
		return fmt.Errorf("failed to drop obot_mcp_tokens table: %w", err)
	}

	if err = migrateIfEntryNotFoundInMigrationsTable(tx, "drop_mcp_oauth_token_state_columns", dropMCPOAuthTokenStateColumns); err != nil {
		return fmt.Errorf("failed to drop state columns from mcp_oauth_tokens: %w", err)
	}

	if err = migrateIfEntryNotFoundInMigrationsTable(tx, "drop_run_thread_run_states_tables", dropRunThreadAndRunStatesTables); err != nil {
		return fmt.Errorf("failed to drop run, thread, and run_states tables: %w", err)
	}

	if err = migrateIfEntryNotFoundInMigrationsTable(tx, "apikey_skills_access_backfill", migrateAPIKeySkillsAccess); err != nil {
		return fmt.Errorf("failed to migrate API key skills access: %w", err)
	}

	if err = migrateIfEntryNotFoundInMigrationsTable(tx, uiCatalogConfigMigrationName, migrateUICatalogEntryConfig); err != nil {
		return fmt.Errorf("failed to migrate UI catalog entry configuration: %w", err)
	}

	if err = migrateIfEntryNotFoundInMigrationsTable(tx, uiSystemCatalogConfigMigrationName, func(tx *gorm.DB) error {
		return migrateUICatalogConfigTable(tx, "systemmcpservercatalogentry")
	}); err != nil {
		return fmt.Errorf("failed to migrate UI system catalog entry configuration: %w", err)
	}

	if err = migrateIfEntryNotFoundInMigrationsTable(tx, mcpServerConfigMigrationName, func(tx *gorm.DB) error {
		if err := migrateUICatalogConfigTable(tx, "mcpserver"); err != nil {
			return err
		}

		return migrateUICatalogConfigTable(tx, "mcpserverinstance")
	}); err != nil {
		return fmt.Errorf("failed to migrate MCP server configuration: %w", err)
	}

	if err = migrateIfEntryNotFoundInMigrationsTable(tx, systemMCPServerConfigMigrationName, func(tx *gorm.DB) error {
		return migrateUICatalogConfigTable(tx, "systemmcpserver")
	}); err != nil {
		return fmt.Errorf("failed to migrate system MCP server configuration: %w", err)
	}

	if err := tx.AutoMigrate(
		types.AuthToken{},
		types.TokenRequest{},
		types.LLMAuditLog{},
		types.EgressAuditLog{},
		types.LLMGatewayBudget{},
		types.GuardrailPolicy{},
		types.Guardrail{},
		types.LLMGatewayBudgetUsage{},
		types.User{},
		types.Identity{},
		types.Group{},
		types.GroupMemberships{},
		types.GroupRoleAssignment{},
		types.APIActivity{},
		types.Image{},
		types.RunTokenActivity{},
		types.MCPOAuthToken{},
		types.MCPOAuthPendingState{},
		types.MCPOAuthChallenge{},
		types.MCPOAuthAttemptBudget{},
		types.MCPAuditLog{},
		types.MCPAuditLogBody{},
		types.TempSetupUser{},
		types.Property{},
		types.APIKey{},
		types.ServiceAccountAPIKey{},
		types.MessagePolicyViolation{},
		types.DeviceScan{},
		types.DeviceScanMCPServer{},
		types.DeviceScanSkill{},
		types.DeviceScanPlugin{},
		types.DeviceScanFile{},
		types.DeviceScanClient{},
		types.MDMAssetBundle{},
		types.MDMConfiguration{},
		types.MDMConfigurationArtifact{},
		types.DeviceEnrollmentKey{},
		types.Device{},
		types.Credential{},
		types.ClaudeOrganizationAccount{},
		types.ClaudeEnvironment{},
		types.ClaudeWorkOrder{},
		types.LocalAuthUser{},
		types.LocalAuthSession{},
		types.RecoveryGrant{},
		types.RecoverySession{},
		types.EnforcementDecisionLog{},
		types.UserLifecycleEvent{},
		types.Agent{},
		types.AgentLifecycleEvent{},
		types.AgentDelegationRequest{},
		types.AgentDelegation{},
		types.AgentDelegationCleanup{},
		types.AdminAuditEvent{},
		types.SCIMConnection{},
		types.SCIMUserBinding{},
		types.SCIMGroupBinding{},
		types.SCIMPendingGroupDeletion{},
		types.SCIMGroupSubjectCleanup{},
		types.SCIMReferenceWrite{},
		types.SCIMRequestFailure{},
	); err != nil {
		return fmt.Errorf("failed to auto migrate gateway types: %w", err)
	}

	if err = migrateIfEntryNotFoundInMigrationsTable(tx, "identity_first_sign_in_backfill", backfillIdentityFirstSignIn); err != nil {
		return fmt.Errorf("failed to backfill identity sign-in times: %w", err)
	}

	if err = migrateIfEntryNotFoundInMigrationsTable(tx, "initial_owner_grant_backfill", backfillInitialOwnerGrants); err != nil {
		return fmt.Errorf("failed to backfill initial owner grants: %w", err)
	}

	if err = migrateIfEntryNotFoundInMigrationsTable(tx, "mcp_audit_log_source_type_backfill", migrateMCPAuditLogSourceType); err != nil {
		return fmt.Errorf("failed to migrate mcp_audit_log source type: %w", err)
	}

	if err = migrateIfEntryNotFoundInMigrationsTable(tx, "drop_legacy_local_agent_audit_log_columns", dropLegacyLocalAgentAuditLogColumns); err != nil {
		return fmt.Errorf("failed to drop legacy local-agent audit log columns: %w", err)
	}

	// This runs on every startup rather than once: during a rolling upgrade, a replica on an
	// earlier version can restart after the indexes were dropped and create them again.
	if err = dropUnusedMCPAuditLogIndexes(tx); err != nil {
		return fmt.Errorf("failed to drop unused mcp_audit_log indexes: %w", err)
	}

	if err = migrateIfEntryNotFoundInMigrationsTable(tx, "remove_user_impersonation_role", removeUserImpersonationRole); err != nil {
		return fmt.Errorf("failed to remove the user impersonation role: %w", err)
	}

	if err = migrateIfEntryNotFoundInMigrationsTable(tx, "drop_published_artifact_scope_columns", dropPublishedArtifactScopeColumns); err != nil {
		return fmt.Errorf("failed to drop the published artifact scope columns: %w", err)
	}

	if err = migrateIfEntryNotFoundInMigrationsTable(tx, "retire_hosted_agent_api_keys", retireHostedAgentAPIKeys); err != nil {
		return fmt.Errorf("failed to retire hosted agent API keys: %w", err)
	}

	// MIGRATION: replace mcp_server_instance with mcp_id as the new primary key.
	// First, check to se if the mcp_server_instance column still exists.
	if exists := tx.Migrator().HasColumn(&types.MCPOAuthToken{}, "mcp_server_instance"); exists {
		// If the column exists, we need to drop this table and recreate it.
		// It will delete all entries in the process, which is what we want.
		if err := tx.Migrator().DropTable(&types.MCPOAuthToken{}); err != nil {
			return fmt.Errorf("failed to drop mcp_server_instance table: %w", err)
		}

		if err := tx.AutoMigrate(&types.MCPOAuthToken{}); err != nil {
			return fmt.Errorf("failed to auto migrate mcp_server_instance table: %w", err)
		}
	}

	return nil
}

func (db *DB) Check(ctx context.Context) error {
	return db.sqlDB.PingContext(ctx)
}

func (db *DB) Close() error {
	return db.sqlDB.Close()
}

func (db *DB) WithContext(ctx context.Context) *gorm.DB {
	return db.gormDB.WithContext(ctx)
}

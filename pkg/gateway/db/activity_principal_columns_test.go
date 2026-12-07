package db

import (
	"strings"
	"testing"
	"time"

	apitypes "github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/gateway/types"
	"gorm.io/gorm"
)

// The activity tables as they were before rows were attributed by principal: only a user_id.

type llmAuditLogBeforePrincipals struct {
	ID        string `gorm:"primaryKey;type:text"`
	CreatedAt time.Time
	UserID    string `gorm:"type:text"`
}

type mcpAuditLogBeforePrincipals struct {
	ID            uint `gorm:"primaryKey"`
	CreatedAt     time.Time
	SourceType    string `gorm:"default:mcp"`
	UserID        string
	ClientName    string
	ClientVersion string
}

type runTokenActivityBeforePrincipals struct {
	ID           uint
	CreatedAt    time.Time
	UserID       string
	InputTokens  int
	OutputTokens int
}

func (llmAuditLogBeforePrincipals) TableName() string { return "llm_audit_logs" }

func (mcpAuditLogBeforePrincipals) TableName() string { return "mcp_audit_logs" }

func (runTokenActivityBeforePrincipals) TableName() string { return "run_token_activities" }

func TestActivityPrincipalColumnsMigrationOnSQLite(t *testing.T) {
	database, gormDB := newSQLiteTestDatabase(t)
	testActivityPrincipalColumnsMigration(t, database, gormDB)
}

func TestActivityPrincipalColumnsMigrationOnPostgres(t *testing.T) {
	database, gormDB := newPostgresTestDatabase(t, "obot_activity_principals_")
	testActivityPrincipalColumnsMigration(t, database, gormDB)
}

// testActivityPrincipalColumnsMigration migrates activity tables of the release before principals. Existing rows of
// users keep reading as users through the principal_kind default, without being rewritten.
func testActivityPrincipalColumnsMigration(t *testing.T, database *DB, gormDB *gorm.DB) {
	t.Helper()

	if err := gormDB.AutoMigrate(&llmAuditLogBeforePrincipals{}, &mcpAuditLogBeforePrincipals{}, &runTokenActivityBeforePrincipals{}); err != nil {
		t.Fatalf("failed to create the previous tables: %v", err)
	}
	now := time.Now().UTC()
	for _, record := range []any{
		&llmAuditLogBeforePrincipals{ID: "user-row", CreatedAt: now, UserID: "7"},
		&mcpAuditLogBeforePrincipals{CreatedAt: now, UserID: "7"},
		&runTokenActivityBeforePrincipals{CreatedAt: now, UserID: "7", InputTokens: 3},
	} {
		if err := gormDB.Create(record).Error; err != nil {
			t.Fatalf("failed to create %T: %v", record, err)
		}
	}

	if err := database.AutoMigrate(); err != nil {
		t.Fatalf("failed to migrate: %v", err)
	}
	// Migrating again finds nothing to change.
	if err := database.AutoMigrate(); err != nil {
		t.Fatalf("failed to migrate again: %v", err)
	}
	// The indexes of the attribution columns serve agents' rows only, so that users' writes, most of them, don't
	// maintain them: each is partial, on the column that only agents' rows set.
	migrator := gormDB.Migrator()
	query := "SELECT indexdef FROM pg_indexes WHERE indexname = ?"
	if gormDB.Name() != "postgres" {
		query = "SELECT sql FROM sqlite_master WHERE type = 'index' AND name = ?"
	}
	for model, indexes := range map[any]map[string]string{
		&types.LLMAuditLog{}:      {"idx_llm_audit_principal": "principal_kind", "idx_llm_audit_on_behalf_of_created": "on_behalf_of"},
		&types.MCPAuditLog{}:      {"idx_mcp_audit_principal": "principal_kind", "idx_mcp_audit_logs_on_behalf_of": "on_behalf_of"},
		&types.RunTokenActivity{}: {"idx_run_token_activity_principal": "principal_kind", "idx_run_token_activity_on_behalf_of_created": "on_behalf_of"},
	} {
		for index, column := range indexes {
			if !migrator.HasIndex(model, index) {
				t.Errorf("%T has no %s index", model, index)
				continue
			}
			var definition string
			if err := gormDB.Raw(query, index).Scan(&definition).Error; err != nil {
				t.Fatalf("failed to read the %s index: %v", index, err)
			}
			if _, predicate, _ := strings.Cut(definition, "WHERE"); !strings.Contains(predicate, column) {
				t.Errorf("%s = %q, want an index of the rows that set %s only", index, definition, column)
			}
		}
	}

	type attribution struct {
		kind, id, userID string
	}
	for name, test := range map[string]struct {
		model any
		// userWhere selects the table's previous row of the user.
		userWhere string
		wantUser  attribution
	}{
		"llm audit logs": {
			model:     &types.LLMAuditLog{},
			userWhere: "id = 'user-row'",
			wantUser:  attribution{kind: "user", id: "", userID: "7"},
		},
		"mcp audit logs": {
			model:     &types.MCPAuditLog{},
			userWhere: "user_id = '7'",
			wantUser:  attribution{kind: "user", id: "", userID: "7"},
		},
		"run token activities": {
			model:     &types.RunTokenActivity{},
			userWhere: "input_tokens = 3",
			wantUser:  attribution{kind: "user", id: "", userID: "7"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			read := func(where string) (got attribution) {
				t.Helper()
				var row struct {
					PrincipalKind string
					PrincipalID   string
					UserID        string
					OnBehalfOf    *string
				}
				if err := gormDB.Model(test.model).Where(where).Take(&row).Error; err != nil {
					t.Fatalf("failed to read the row where %s: %v", where, err)
				}
				// The on-behalf-of column is new and nullable, so a previous row is not rewritten: it acts for no one.
				if row.OnBehalfOf != nil {
					t.Errorf("previous row on_behalf_of = %q, want NULL", *row.OnBehalfOf)
				}
				return attribution{kind: row.PrincipalKind, id: row.PrincipalID, userID: row.UserID}
			}
			if got := read(test.userWhere); got != test.wantUser {
				t.Errorf("user row = %+v, want %+v", got, test.wantUser)
			}
		})
	}

	// A row of a user from before principals is read as the user's.
	if got, want := (types.Actor{PrincipalKind: "user", UserID: "7"}).Ref(), (apitypes.PrincipalRef{Kind: apitypes.PrincipalKindUser, ID: "7"}); got != want {
		t.Errorf("legacy user row principal = %+v, want %+v", got, want)
	}
}

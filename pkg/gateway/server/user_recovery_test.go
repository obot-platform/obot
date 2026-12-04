package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	types2 "github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api"
	"github.com/obot-platform/obot/pkg/gateway/client"
	gatewaydb "github.com/obot-platform/obot/pkg/gateway/db"
	"github.com/obot-platform/obot/pkg/gateway/types"
	"github.com/obot-platform/obot/pkg/principal"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	storagescheme "github.com/obot-platform/obot/pkg/storage/scheme"
	sservices "github.com/obot-platform/obot/pkg/storage/services"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/stretchr/testify/require"
	"k8s.io/apiserver/pkg/authentication/user"
	clientfake "sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestGetCurrentUserReportsTheRecoverySession(t *testing.T) {
	storageServices, err := sservices.New(sservices.Config{DSN: "sqlite://:memory:"})
	require.NoError(t, err)
	db, err := gatewaydb.New(storageServices.DB.DB, storageServices.DB.SQLDB, true)
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate())
	storageClient := clientfake.NewClientBuilder().
		WithScheme(storagescheme.Scheme).
		WithObjects(&v1.UserDefaultRoleSetting{
			Name:      system.DefaultRoleSettingName,
			Namespace: system.DefaultNamespace,
			Spec: v1.UserDefaultRoleSettingSpec{
				Role: types2.RoleBasic,
			},
		}).
		Build()
	gatewayClient := client.New(t.Context(), db, storageClient, nil, nil, time.Hour, 10, 0, 0, 0, false)
	t.Cleanup(func() { _ = gatewayClient.Close() })

	recoveryUser, err := gatewayClient.EnsureRecoveryUser(t.Context(), "contact@example.com")
	require.NoError(t, err)
	// An admin raising the stored role changes nothing about the session.
	require.NoError(t, storageServices.DB.DB.Model(new(types.User)).Where("id = ?", recoveryUser.ID).Update("role", types2.RoleOwner).Error)

	expiresAt := time.Date(2026, 12, 2, 17, 0, 0, 0, time.UTC)
	rec := httptest.NewRecorder()
	err = (&Server{}).getCurrentUser(api.Context{
		ResponseWriter: rec,
		Request:        httptest.NewRequest(http.MethodGet, "/api/me", nil),
		GatewayClient:  gatewayClient,
		User: &user.DefaultInfo{
			Name:   recoveryUser.Username,
			UID:    fmt.Sprint(recoveryUser.ID),
			Groups: types2.RoleBasic.Groups(),
			Extra: map[string][]string{
				"auth_provider_name":             {system.RecoveryAuthProviderName},
				principal.RecoveryGrantExtra:     {"grant-1"},
				principal.RecoveryExpiresAtExtra: {expiresAt.Format(time.RFC3339)},
			},
		},
	})
	require.NoError(t, err)

	var got types2.User
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Equal(t, system.RecoveryAuthProviderName, got.CurrentAuthProvider)
	require.NotNil(t, got.RecoverySessionExpiresAt)
	require.True(t, got.RecoverySessionExpiresAt.Time.Equal(expiresAt))
	require.True(t, got.Recovery)
	require.Equal(t, types2.RoleBasic, got.EffectiveRole)
	require.Equal(t, types2.RoleBasic.Groups(), got.Groups)
}

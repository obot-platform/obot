package operations_test

import (
	"net/http"
	"testing"

	"github.com/obot-platform/obot/apiclient/types"
	"github.com/obot-platform/obot/pkg/api/operations"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/storage/scheme"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kuser "k8s.io/apiserver/pkg/authentication/user"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestVMCPsForAdmin(t *testing.T) {
	now := metav1.Now()
	storage := fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(
		&v1.VMCP{ObjectMeta: metav1.ObjectMeta{Name: "live", Namespace: system.DefaultNamespace}},
		&v1.VMCP{ObjectMeta: metav1.ObjectMeta{Name: "gone", Namespace: system.DefaultNamespace, DeletionTimestamp: &now, Finalizers: []string{"x"}}},
	).Build()
	admin := &kuser.DefaultInfo{Extra: map[string][]string{"obot_groups": types.RoleAdmin.Groups()}}
	basic := &kuser.DefaultInfo{Extra: map[string][]string{"obot_groups": types.RoleBasic.Groups()}}

	list, err := operations.ListVMCPsForAdmin(t.Context(), storage, admin)
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.Equal(t, "live", list[0].Name)

	_, err = operations.GetVMCPForAdmin(t.Context(), storage, admin, "live")
	require.NoError(t, err)
	for _, id := range []string{"gone", "missing"} {
		_, err = operations.GetVMCPForAdmin(t.Context(), storage, admin, id)
		var status *types.ErrHTTP
		require.ErrorAs(t, err, &status)
		require.Equal(t, http.StatusNotFound, status.Code)
	}

	_, err = operations.ListVMCPsForAdmin(t.Context(), storage, basic)
	require.Error(t, err)
	_, err = operations.GetVMCPForAdmin(t.Context(), storage, basic, "live")
	require.Error(t, err)
}

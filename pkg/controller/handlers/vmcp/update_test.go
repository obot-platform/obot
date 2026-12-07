package vmcp

import (
	"context"
	"testing"
	"time"

	"github.com/obot-platform/nah/pkg/router"
	"github.com/obot-platform/nah/pkg/untriggered"
	v1 "github.com/obot-platform/obot/pkg/storage/apis/obot.obot.ai/v1"
	"github.com/obot-platform/obot/pkg/storage/scheme"
	"github.com/obot-platform/obot/pkg/system"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

type updateTestResponse struct{ delay time.Duration }

func (*updateTestResponse) Attributes() map[string]any { return nil }

func (r *updateTestResponse) RetryAfter(delay time.Duration) { r.delay = delay }

func TestNotifyToolsChangedNotifiesEveryConnectionOfTheVMCP(t *testing.T) {
	instance := func(name, vmcpID, userID string) *v1.VMCPInstance {
		in := &v1.VMCPInstance{Name: name, Namespace: system.DefaultNamespace}
		in.Spec.UserID = userID
		in.Spec.Manifest.VMCPID = vmcpID
		return in
	}
	update := &v1.VMCPUpdate{Name: "vmcpu1update", Namespace: system.DefaultNamespace, Spec: v1.VMCPUpdateSpec{VMCPID: "vmcp1updated"}}
	var uncached bool
	client := fake.NewClientBuilder().WithScheme(scheme.Scheme).
		WithObjects(update, instance("vmcpi1first", "vmcp1updated", "1"), instance("vmcpi1second", "vmcp1updated", "2"), instance("vmcpi1other", "vmcp1other", "1"),
			instance("vmcpi1agent", "vmcp1updated", "agent:5"), instance("vmcpi1pair", "vmcp1updated", "agent:5/user:7")).
		WithIndex(&v1.VMCPInstance{}, "spec.manifest.vmcpID", func(o kclient.Object) []string { return []string{o.(*v1.VMCPInstance).Spec.Manifest.VMCPID} }).
		WithInterceptorFuncs(interceptor.Funcs{List: func(ctx context.Context, c kclient.WithWatch, list kclient.ObjectList, opts ...kclient.ListOption) error {
			// The controller's client reads untriggered, uncached lists from storage.
			if holder, ok := list.(*untriggered.HolderList); ok {
				uncached = holder.IsUncached()
				return c.List(ctx, holder.ObjectList, opts...)
			}
			return c.List(ctx, list, opts...)
		}}).
		Build()

	var notified []string
	handler := NotifyToolsChanged(func(connectionID, userID string) { notified = append(notified, connectionID+"/"+userID) })
	require.NoError(t, handler(router.Request{Ctx: t.Context(), Client: client, Object: update}, &updateTestResponse{}))

	// The agent acting on behalf of user 7 has its sessions on the agent's own instance.
	require.ElementsMatch(t, []string{
		"vmcpi1first/1",
		"vmcpi1second/2",
		"vmcpi1agent/agent:5",
		"vmcpi1pair/agent:5/user:7",
		"vmcpi1agent/agent:5/user:7",
	}, notified)
	require.True(t, uncached, "replicas must not watch or cache instances")
	// Every replica processes the update; only the leader's cleanup deletes it.
	require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(update), &v1.VMCPUpdate{}))
}

func TestCleanupUpdateKeepsUpdatesForEveryReplica(t *testing.T) {
	newUpdate := func(age time.Duration) (*v1.VMCPUpdate, kclient.WithWatch) {
		update := &v1.VMCPUpdate{
			Name:              "vmcpu1update",
			Namespace:         system.DefaultNamespace,
			CreationTimestamp: metav1.NewTime(time.Now().Add(-age)),
		}
		return update, fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(update).Build()
	}

	update, client := newUpdate(10 * time.Second)
	resp := &updateTestResponse{}
	require.NoError(t, CleanupUpdate(router.Request{Ctx: t.Context(), Client: client, Object: update}, resp))
	require.InDelta(t, (20 * time.Second).Seconds(), resp.delay.Seconds(), 1, "retried when every replica has had time")
	require.NoError(t, client.Get(t.Context(), kclient.ObjectKeyFromObject(update), &v1.VMCPUpdate{}))

	update, client = newUpdate(vmcpUpdateRetention + time.Second)
	resp = &updateTestResponse{}
	require.NoError(t, CleanupUpdate(router.Request{Ctx: t.Context(), Client: client, Object: update}, resp))
	require.Zero(t, resp.delay)
	err := client.Get(t.Context(), kclient.ObjectKeyFromObject(update), &v1.VMCPUpdate{})
	require.True(t, apierrors.IsNotFound(err), "the update is deleted after the retention: %v", err)
}

func TestRecordUpdateRecordsManifestChanges(t *testing.T) {
	vmcp := &v1.VMCP{Name: "vmcp1changed", Namespace: system.DefaultNamespace}
	vmcp.Spec.Manifest.DisplayName = "first"
	client := fake.NewClientBuilder().WithScheme(scheme.Scheme).WithObjects(vmcp).WithStatusSubresource(vmcp).Build()
	record := func() []v1.VMCPUpdate {
		t.Helper()
		require.NoError(t, RecordUpdate(router.Request{Ctx: t.Context(), Client: client, Object: vmcp}, &updateTestResponse{}))
		var updates v1.VMCPUpdateList
		require.NoError(t, client.List(t.Context(), &updates))
		return updates.Items
	}

	require.Empty(t, record(), "the first manifest seen is recorded without notifying")
	require.NotEmpty(t, vmcp.Status.ToolsNotifiedHash)
	require.Empty(t, record(), "an unchanged manifest does not notify")

	vmcp.Spec.Manifest.DisplayName = "second"
	require.NoError(t, client.Update(t.Context(), vmcp))
	updates := record()
	require.Len(t, updates, 1, "a changed manifest notifies")
	require.Equal(t, vmcp.Name, updates[0].Spec.VMCPID)
	require.Len(t, record(), 1, "the change notifies once")
}

package controller

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	schedulingv1 "k8s.io/api/scheduling/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/scheme"
	kclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func TestHostedAgentCleanupWithNamespaceScopedRBAC(t *testing.T) {
	const namespace = "mcp"
	client := fake.NewClientBuilder().WithScheme(scheme.Scheme).WithInterceptorFuncs(interceptor.Funcs{
		List: func(ctx context.Context, client kclient.WithWatch, list kclient.ObjectList, opts ...kclient.ListOption) error {
			if _, ok := list.(*schedulingv1.PriorityClassList); ok {
				return apierrors.NewForbidden(schema.GroupResource{Group: "scheduling.k8s.io", Resource: "priorityclasses"}, "",
					errors.New("cannot list resource at the cluster scope"))
			}
			require.Equal(t, namespace, (&kclient.ListOptions{}).ApplyOptions(opts).Namespace)
			return client.List(ctx, list, opts...)
		},
	}).Build()

	require.NoError(t, deleteHostedAgentRuntime(t.Context(), client, namespace))
}

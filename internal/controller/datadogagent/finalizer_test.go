package datadogagent

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	datadoghqv2alpha1 "github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/component"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/component/agent"
	agenttestutils "github.com/DataDog/datadog-operator/internal/controller/datadogagent/testutils"
	"github.com/DataDog/datadog-operator/internal/controller/testutils"
	"github.com/DataDog/datadog-operator/pkg/agentprofile"
	"github.com/DataDog/datadog-operator/pkg/constants"
	"github.com/DataDog/datadog-operator/pkg/kubernetes/rbac"
)

func Test_handleFinalizer(t *testing.T) {
	// This is not an exhaustive test. The finalizer should remove all the
	// kubernetes resources associated with the Datadog Agent being removed, but
	// to simplify a bit, this test doesn't check all the resources, it just
	// checks a few ones (cluster roles, cluster role bindings, profile labels).

	now := metav1.Now()

	dda := &datadoghqv2alpha1.DatadogAgent{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:  "foo",
			Name:       "bar",
			Finalizers: []string{"finalizer.agent.datadoghq.com"},
		},
		Spec: datadoghqv2alpha1.DatadogAgentSpec{
			Global: &datadoghqv2alpha1.GlobalConfig{
				Credentials: &datadoghqv2alpha1.DatadogCredentials{
					APIKey: new("apiKey"),
					AppKey: new("appKey"),
				},
			},
		},
	}
	dda.DeletionTimestamp = &now // Mark for deletion

	// These are some cluster roles that we know that the reconciler creates by
	// default
	existingClusterRoles := []*rbacv1.ClusterRole{
		{
			TypeMeta: metav1.TypeMeta{
				Kind:       rbac.ClusterRoleKind,
				APIVersion: rbacv1.SchemeGroupVersion.String(),
			},
			ObjectMeta: metav1.ObjectMeta{
				Name: agent.GetAgentRoleName(dda),
				Labels: map[string]string{
					"operator.datadoghq.com/managed-by-store": "true",
					"app.kubernetes.io/part-of":               "foo-bar",
					"app.kubernetes.io/managed-by":            "datadog-operator",
				},
			},
		},
		{
			TypeMeta: metav1.TypeMeta{
				Kind:       rbac.ClusterRoleKind,
				APIVersion: rbacv1.SchemeGroupVersion.String(),
			},
			ObjectMeta: metav1.ObjectMeta{
				Name: component.GetClusterAgentName(dda),
				Labels: map[string]string{
					"operator.datadoghq.com/managed-by-store": "true",
					"app.kubernetes.io/part-of":               "foo-bar",
					"app.kubernetes.io/managed-by":            "datadog-operator",
				},
			},
		},
	}

	// These are some cluster role bindings that we know that the reconciler
	// creates by default
	existingClusterRoleBindings := []*rbacv1.ClusterRoleBinding{
		{
			TypeMeta: metav1.TypeMeta{
				Kind:       rbac.ClusterRoleBindingKind,
				APIVersion: rbacv1.SchemeGroupVersion.String(),
			},
			ObjectMeta: metav1.ObjectMeta{
				Name: agent.GetAgentRoleName(dda), // Same name as the cluster role
				Labels: map[string]string{
					"operator.datadoghq.com/managed-by-store": "true",
					"app.kubernetes.io/part-of":               "foo-bar",
					"app.kubernetes.io/managed-by":            "datadog-operator",
				},
			},
		},
		{
			TypeMeta: metav1.TypeMeta{
				Kind:       rbac.ClusterRoleBindingKind,
				APIVersion: rbacv1.SchemeGroupVersion.String(),
			},
			ObjectMeta: metav1.ObjectMeta{
				Name: component.GetClusterAgentName(dda),
				Labels: map[string]string{
					"operator.datadoghq.com/managed-by-store": "true",
					"app.kubernetes.io/part-of":               "foo-bar",
					"app.kubernetes.io/managed-by":            "datadog-operator",
				},
			},
		},
	}

	nodes := []*corev1.Node{
		testutils.NewNode("node-1", nil),
		testutils.NewNode("node-2", map[string]string{
			constants.ProfileLabelKey:          "legacy-profile",
			agentprofile.NodeLabelKey("foo"):   "profile",
			agentprofile.NodeLabelKey("other"): "other-profile",
		}),
		testutils.NewNode("node-3", map[string]string{agentprofile.NodeLabelKey("foo"): "profile"}),
	}

	initialKubeObjects := make([]client.Object, 0, 1+len(existingClusterRoles)+len(existingClusterRoleBindings)+len(nodes))
	initialKubeObjects = append(initialKubeObjects, dda)

	for _, clusterRole := range existingClusterRoles {
		initialKubeObjects = append(initialKubeObjects, clusterRole)
	}

	for _, clusterRoleBinding := range existingClusterRoleBindings {
		initialKubeObjects = append(initialKubeObjects, clusterRoleBinding)
	}

	for _, node := range nodes {
		initialKubeObjects = append(initialKubeObjects, node)
	}

	reconciler := reconcilerForFinalizerTest(initialKubeObjects)

	err := reconciler.finalizeDad(context.Background(), dda)
	require.NoError(t, err)

	// With DDAI always enabled, the DDA finalizer no longer deletes cluster-level resources
	// (the DDAI controller handles cleanup). Verify they still exist.
	for _, clusterRole := range existingClusterRoles {
		err = reconciler.client.Get(context.TODO(), types.NamespacedName{Name: clusterRole.Name}, &rbacv1.ClusterRole{})
		require.NoError(t, err, "ClusterRole %s should still exist (DDAI handles cleanup)", clusterRole.Name)
	}

	for _, clusterRoleBinding := range existingClusterRoleBindings {
		err = reconciler.client.Get(context.TODO(), types.NamespacedName{Name: clusterRoleBinding.Name}, &rbacv1.ClusterRoleBinding{})
		require.NoError(t, err, "ClusterRoleBinding %s should still exist (DDAI handles cleanup)", clusterRoleBinding.Name)
	}

	// Check that the nodes don't have the profile label anymore
	for _, node := range nodes {
		currentNode := &corev1.Node{}
		err = reconciler.client.Get(context.TODO(), types.NamespacedName{Name: node.Name}, currentNode)
		require.NoError(t, err)
		assert.NotContains(t, currentNode.Labels, constants.ProfileLabelKey)
		assert.NotContains(t, currentNode.Labels, agentprofile.NodeLabelKey("foo"))
		if node.Name == "node-2" {
			assert.Equal(t, "other-profile", currentNode.Labels[agentprofile.NodeLabelKey("other")])
		}
	}
}

func reconcilerForFinalizerTest(initialKubeObjects []client.Object) Reconciler {
	s := agenttestutils.TestScheme()

	fakeClient := fake.NewClientBuilder().WithObjects(initialKubeObjects...).WithScheme(s).Build()

	return Reconciler{
		client:   fakeClient,
		scheme:   s,
		recorder: record.NewBroadcaster().NewRecorder(s, corev1.EventSource{}),
		options:  ReconcilerOptions{},
	}
}

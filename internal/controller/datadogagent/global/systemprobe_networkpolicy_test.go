// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package global

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	netv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/feature"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/store"
	"github.com/DataDog/datadog-operator/pkg/kubernetes"
	"github.com/DataDog/datadog-operator/pkg/testutils"
)

// With the experimental system-probe DaemonSet, the system-probe pods get their own copy of the
// node Agent network policy (intake egress for direct send), selecting component=system-probe.
func TestNetworkPolicySystemProbeDaemonSet(t *testing.T) {
	const annotation = "experimental.agent.datadoghq.com/system-probe-daemonset"
	for _, flavor := range []v2alpha1.NetworkPolicyFlavor{v2alpha1.NetworkPolicyFlavorKubernetes, v2alpha1.NetworkPolicyFlavorCilium} {
		for _, split := range []bool{true, false} {
			t.Run(string(flavor)+map[bool]string{true: "/split", false: "/no split"}[split], func(t *testing.T) {
				dda := testutils.NewDatadogAgentBuilder().WithName("dda").BuildWithDefaults()
				dda.Namespace = "ns"
				dda.Spec.Global.NetworkPolicy = &v2alpha1.NetworkPolicyConfig{Create: ptr.To(true), Flavor: flavor}
				if split {
					dda.Annotations = map[string]string{annotation: "true"}
				}
				sch := runtime.NewScheme()
				sch.AddKnownTypes(v2alpha1.GroupVersion, &v2alpha1.DatadogAgent{})
				s := store.NewStore(dda, &store.StoreOptions{Scheme: sch})
				require.NoError(t, addNetworkPolicyDependencies(dda, &dda.Spec, feature.NewResourceManagers(s), v2alpha1.NodeAgentComponentName))

				kind := kubernetes.ObjectKind(kubernetes.NetworkPoliciesKind)
				if flavor == v2alpha1.NetworkPolicyFlavorCilium {
					kind = kubernetes.ObjectKind(kubernetes.CiliumNetworkPoliciesKind)
				}
				_, nodeFound := s.Get(kind, "ns", "dda-agent")
				assert.True(t, nodeFound)
				obj, found := s.Get(kind, "ns", "dda-system-probe")
				require.Equal(t, split, found)
				if !split {
					return
				}
				switch policy := obj.(type) {
				case *netv1.NetworkPolicy:
					assert.Equal(t, "system-probe", policy.Spec.PodSelector.MatchLabels[apicommon.AgentDeploymentComponentLabelKey])
					assert.NotEmpty(t, policy.Spec.Egress)
					node, _ := s.Get(kind, "ns", "dda-agent")
					assert.Equal(t, "agent", node.(*netv1.NetworkPolicy).Spec.PodSelector.MatchLabels[apicommon.AgentDeploymentComponentLabelKey], "node Agent policy must be unchanged")
				case *unstructured.Unstructured:
					specs, ok, err := unstructured.NestedSlice(policy.Object, "specs")
					require.NoError(t, err)
					require.True(t, ok)
					require.NotEmpty(t, specs)
					for _, spec := range specs {
						component, _, _ := unstructured.NestedString(spec.(map[string]any), "endpointSelector", "matchLabels", apicommon.AgentDeploymentComponentLabelKey)
						assert.Equal(t, "system-probe", component)
					}
				default:
					t.Fatalf("unexpected policy type %T", obj)
				}
			})
		}
	}
}

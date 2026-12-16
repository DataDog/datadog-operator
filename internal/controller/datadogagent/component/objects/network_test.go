// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package objects

import (
	"testing"

	"github.com/stretchr/testify/assert"
	netv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	cilium "github.com/DataDog/datadog-operator/pkg/cilium/v1"
)

func TestKubernetesNetworkPolicyDCAToCCR(t *testing.T) {
	dda := &metav1.ObjectMeta{Name: "datadog", Namespace: "ns"}
	_, dcaSelector := GetNetworkPolicyMetadata(dda, v2alpha1.ClusterAgentComponentName)
	_, ccrSelector := GetNetworkPolicyMetadata(dda, v2alpha1.ClusterChecksRunnerComponentName)
	port := netv1.NetworkPolicyPort{Port: &intstr.IntOrString{Type: intstr.Int, IntVal: 5005}}

	_, _, _, _, _, dcaEgress := BuildKubernetesNetworkPolicy(dda, v2alpha1.ClusterAgentComponentName)
	assert.Contains(t, dcaEgress, netv1.NetworkPolicyEgressRule{
		Ports: []netv1.NetworkPolicyPort{port},
		To:    []netv1.NetworkPolicyPeer{{PodSelector: &ccrSelector}},
	})

	_, _, _, _, ccrIngress, _ := BuildKubernetesNetworkPolicy(dda, v2alpha1.ClusterChecksRunnerComponentName)
	assert.Equal(t, []netv1.NetworkPolicyIngressRule{{
		Ports: []netv1.NetworkPolicyPort{port},
		From:  []netv1.NetworkPolicyPeer{{PodSelector: &dcaSelector}},
	}}, ccrIngress)
}

func TestCiliumPolicyDCAToCCR(t *testing.T) {
	dda := &metav1.ObjectMeta{Name: "datadog", Namespace: "ns"}
	_, dcaSelector := GetNetworkPolicyMetadata(dda, v2alpha1.ClusterAgentComponentName)
	_, ccrSelector := GetNetworkPolicyMetadata(dda, v2alpha1.ClusterChecksRunnerComponentName)
	ports := []cilium.PortRule{{Ports: []cilium.PortProtocol{{Port: "5005", Protocol: cilium.ProtocolTCP}}}}

	_, _, dcaSpecs := BuildCiliumPolicy(dda, "datadoghq.com", "", false, nil, v2alpha1.ClusterAgentComponentName)
	assert.Contains(t, dcaSpecs, cilium.NetworkPolicySpec{
		Description:      "Egress to cluster checks runners",
		EndpointSelector: dcaSelector,
		Egress:           []cilium.EgressRule{{ToEndpoints: []metav1.LabelSelector{ccrSelector}, ToPorts: ports}},
	})

	_, _, ccrSpecs := BuildCiliumPolicy(dda, "datadoghq.com", "", false, nil, v2alpha1.ClusterChecksRunnerComponentName)
	assert.Contains(t, ccrSpecs, cilium.NetworkPolicySpec{
		Description:      "Ingress from cluster agent",
		EndpointSelector: ccrSelector,
		Ingress:          []cilium.IngressRule{{FromEndpoints: []metav1.LabelSelector{dcaSelector}, ToPorts: ports}},
	})
}

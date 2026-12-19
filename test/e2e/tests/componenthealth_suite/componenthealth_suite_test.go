// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

// Package componenthealthsuite contains end-to-end tests for the operator's
// ComponentHealth controller (--componentHealthEnabled / --componentHealthIntakeEnabled).
// The suite provisions a kind cluster + fakeintake, deploys the operator, points
// its agenthealth intake at the fakeintake (via --componentHealthIntakeURL), then
// injects faults on the managed Cluster Agent (via a DatadogAgent whose component
// is deliberately broken) and asserts the operator emits the expected
// HealthReport issues by reading them back from the fakeintake.
//
// Credentials are dummy on purpose: the fakeintake does not validate the API
// key, and the faults under test (image pull, scheduling) never bring the
// Cluster Agent to a running state.
package componenthealthsuite

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/DataDog/agent-payload/v5/healthplatform"
	"github.com/DataDog/datadog-agent/test/e2e-framework/components/datadog/operatorparams"
	"github.com/DataDog/datadog-agent/test/e2e-framework/testing/e2e"
	"github.com/DataDog/datadog-agent/test/e2e-framework/testing/environments"
	"github.com/stretchr/testify/assert"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	k8sclient "k8s.io/client-go/kubernetes"

	"github.com/DataDog/datadog-operator/pkg/constants"
	"github.com/DataDog/datadog-operator/test/e2e/common"
	"github.com/DataDog/datadog-operator/test/e2e/provisioners"
	"github.com/DataDog/datadog-operator/test/e2e/tests/utils"

	_ "embed"
)

const (
	// ddaName is the DatadogAgent the faults are applied to.
	ddaName = "datadog"
	// operatorPodSelector selects the operator manager pod/deployment.
	operatorPodSelector = "app.kubernetes.io/name=datadog-operator"
	// operatorContainerName is the operator container in the datadog-operator Helm
	// chart (the chart templates it as `.Chart.Name`). The intake env is merged into
	// this container by name.
	operatorContainerName = "datadog-operator"
	// fieldManager owns the applied DatadogAgent so that re-applying a manifest
	// without a given override removes that override (server-side apply).
	fieldManager = "componenthealth-e2e"

	// agenthealthPath is the fakeintake route that captures agent-health payloads
	// (matches the operator's agenthealthPath and fakeintake's agentHealthEndpoint).
	agenthealthPath = "/api/v2/agenthealth"

	// leaderElectionLease is the operator's leader-election Lease name (matches
	// LeaderElectionID in cmd/main.go). controller-runtime sets the Lease
	// holderIdentity to "<podname>_<uuid>", so a pod holds it when the identity is
	// prefixed by the pod name.
	leaderElectionLease = "datadog-operator-lock"

	// Env the suite injects onto the operator to redirect the intake at the
	// fakeintake once its (dynamic) URL is known. (Detection itself is enabled via
	// DD_COMPONENT_HEALTH_ENABLED in the static Helm values.)
	envIntakeEnabled = "DD_COMPONENT_HEALTH_INTAKE_ENABLED"
	envIntakeURL     = "DD_COMPONENT_HEALTH_INTAKE_URL"

	// dummy credentials: the fakeintake does not validate the key, and the faults
	// under test never bring the Cluster Agent to a running state.
	dummyAPIKey = "00000000000000000000000000000000"
	dummyAppKey = "0000000000000000000000000000000000000000"

	// imagePullBadTag is a Cluster Agent image tag that does not exist, forcing
	// ImagePullBackOff.
	imagePullBadTag = "this-tag-does-not-exist-e2e"

	detectTimeout    = 5 * time.Minute
	resolveTimeout   = 5 * time.Minute
	leaderTimeout    = 3 * time.Minute
	pollInterval     = 10 * time.Second
	operatorReplicas = 2
	operatorService  = "datadog-operator"
)

// datadogAgentGVR is the GroupVersionResource for the DatadogAgent CRD.
var datadogAgentGVR = schema.GroupVersionResource{
	Group:    "datadoghq.com",
	Version:  "v2alpha1",
	Resource: "datadogagents",
}

// Operator Helm values live in testdata and are embedded at build time. The
// ${NAMESPACE} placeholder is substituted with the operator/DDA namespace.
//
//go:embed testdata/operator-values.yaml
var operatorValues string

func operatorHelmValues() string {
	return strings.ReplaceAll(operatorValues, "${NAMESPACE}", common.NamespaceName)
}

// componentHealthSuite validates component-level issue detection, emission, and
// resolution end-to-end. local selects the local kind provisioner (vs AWS
// kind-on-VM in CI).
type componentHealthSuite struct {
	e2e.BaseSuite[environments.Kubernetes]
	local bool

	kubeClient     k8sclient.Interface
	dynClient      dynamic.Interface
	clusterID      string
	operatorPods   []corev1.Pod
	leaderIdentity string
}

func (s *componentHealthSuite) SetupSuite() {
	s.BaseSuite.SetupSuite()

	s.kubeClient = s.Env().KubernetesCluster.Client()
	dyn, err := dynamic.NewForConfig(s.Env().KubernetesCluster.KubernetesClient.K8sConfig)
	s.Require().NoError(err, "failed to build dynamic client")
	s.dynClient = dyn
	ns, err := s.kubeClient.CoreV1().Namespaces().Get(s.T().Context(), "kube-system", metav1.GetOptions{})
	s.Require().NoError(err, "get cluster identity")
	s.clusterID = string(ns.UID)
	s.Require().NotEmpty(s.clusterID, "kube-system UID must identify this cluster")

	s.waitForOperator()
	s.pointIntakeAtFakeintake()
}

// buildProvisionerOptions deploys the operator (with the ComponentHealth
// controller enabled via Helm values) and no DatadogAgent; the suite applies the
// fault DatadogAgents itself. The fakeintake is provisioned by default.
func buildProvisionerOptions(local bool) []provisioners.KubernetesProvisionerOption {
	operatorOptions := []operatorparams.Option{
		operatorparams.WithNamespace(common.NamespaceName),
		operatorparams.WithOperatorFullImagePath(common.OperatorImageName),
		operatorparams.WithHelmValues(operatorHelmValues()),
	}
	return []provisioners.KubernetesProvisionerOption{
		provisioners.WithTestName("e2e-componenthealth"),
		provisioners.WithOperatorOptions(operatorOptions...),
		provisioners.WithoutDDA(),
		provisioners.WithLocal(local),
	}
}

// waitForOperator waits until the operator pod is Running.
func (s *componentHealthSuite) waitForOperator() {
	s.Require().Eventuallyf(func() bool {
		pods, err := s.kubeClient.CoreV1().Pods(common.NamespaceName).List(s.T().Context(), metav1.ListOptions{
			LabelSelector: operatorPodSelector,
			FieldSelector: "status.phase=Running",
		})
		return err == nil && len(pods.Items) >= 1
	}, 5*time.Minute, 10*time.Second, "operator pod did not reach Running")
}

// pointIntakeAtFakeintake enables intake on two replicas using the provisioned fakeintake URL.
func (s *componentHealthSuite) pointIntakeAtFakeintake() {
	s.Require().NotNil(s.Env().FakeIntake, "fakeintake must be provisioned")
	url := strings.TrimRight(s.Env().FakeIntake.URL, "/") + agenthealthPath
	s.T().Logf("Pointing operator agenthealth intake at fakeintake: %s", url)

	deps := s.kubeClient.AppsV1().Deployments(common.NamespaceName)
	list, err := deps.List(s.T().Context(), metav1.ListOptions{LabelSelector: operatorPodSelector})
	s.Require().NoError(err, "list operator deployment")
	s.Require().NotEmpty(list.Items, "operator deployment not found")
	dep := &list.Items[0]

	// Enable intake on two replicas so the suite can observe a leader and a standby.
	s.Require().True(hasContainer(dep, operatorContainerName), "operator container %q not found in %s", operatorContainerName, dep.Name)
	patch := envMergePatch(operatorContainerName, []corev1.EnvVar{
		{Name: envIntakeEnabled, Value: "true"},
		{Name: envIntakeURL, Value: url},
	})
	_, err = deps.Patch(s.T().Context(), dep.Name, k8stypes.StrategicMergePatchType, patch, metav1.PatchOptions{})
	s.Require().NoError(err, "patch operator deployment with intake env")

	// Wait for both new replicas and the old revision's removal before checking leadership.
	s.Require().Eventuallyf(func() bool {
		deployment, err := deps.Get(s.T().Context(), dep.Name, metav1.GetOptions{})
		if err != nil || deployment.Status.ObservedGeneration < deployment.Generation ||
			deployment.Status.UpdatedReplicas != operatorReplicas || deployment.Status.ReadyReplicas != operatorReplicas ||
			deployment.Status.Replicas != operatorReplicas {
			return false
		}
		pods, err := s.kubeClient.CoreV1().Pods(common.NamespaceName).List(s.T().Context(), metav1.ListOptions{
			LabelSelector: operatorPodSelector,
		})
		if err != nil || len(pods.Items) != operatorReplicas {
			return false
		}
		for i := range pods.Items {
			pod := &pods.Items[i]
			if pod.Status.Phase != corev1.PodRunning || !pod.DeletionTimestamp.IsZero() || !podHasEnv(pod, envIntakeURL) {
				return false
			}
		}
		s.operatorPods = pods.Items
		return true
	}, 5*time.Minute, pollInterval, "two operator replicas did not roll out with the intake URL env")

	// Wait for a new replica to acquire the lease before asserting on its snapshots.
	s.waitForLeader()
}

// hasContainer reports whether the Deployment's pod template declares a container
// with the given name.
func hasContainer(dep *appsv1.Deployment, name string) bool {
	for i := range dep.Spec.Template.Spec.Containers {
		if dep.Spec.Template.Spec.Containers[i].Name == name {
			return true
		}
	}
	return false
}

// envMergePatch enables two replicas and sets the intake env on the named container.
func envMergePatch(container string, env []corev1.EnvVar) []byte {
	patch, _ := json.Marshal(map[string]interface{}{
		"spec": map[string]interface{}{
			"replicas": operatorReplicas,
			"template": map[string]interface{}{
				"spec": map[string]interface{}{
					"containers": []map[string]interface{}{
						{"name": container, "env": env},
					},
				},
			},
		},
	})
	return patch
}

// waitForLeader records which rolled-out replica holds the leader-election lease.
func (s *componentHealthSuite) waitForLeader() {
	s.Require().Eventuallyf(func() bool {
		lease, err := s.kubeClient.CoordinationV1().Leases(common.NamespaceName).Get(s.T().Context(), leaderElectionLease, metav1.GetOptions{})
		if err != nil || lease.Spec.HolderIdentity == nil {
			return false
		}
		for _, pod := range s.operatorPods {
			if strings.HasPrefix(*lease.Spec.HolderIdentity, pod.Name+"_") {
				s.leaderIdentity = *lease.Spec.HolderIdentity
				return true
			}
		}
		return false
	}, leaderTimeout, pollInterval, "new operator replicas did not acquire lease %q", leaderElectionLease)
}

// podHasEnv reports whether any container in the pod declares the given env var.
func podHasEnv(pod *corev1.Pod, name string) bool {
	for i := range pod.Spec.Containers {
		for _, e := range pod.Spec.Containers[i].Env {
			if e.Name == name {
				return true
			}
		}
	}
	return false
}

// registerDatadogResourceCleanup deletes the DatadogAgent CRs (their finalizer
// deletes the DatadogAgentInternals) while the operator is still running, so CRD
// teardown during Pulumi destroy does not deadlock on operator finalizers
// (mirrors the untaint suite).
func (s *componentHealthSuite) registerDatadogResourceCleanup() {
	s.T().Cleanup(func() {
		k8sConfig := s.Env().KubernetesCluster.KubernetesClient.K8sConfig
		if k8sConfig == nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		if err := utils.DeleteAllDatadogAgents(ctx, k8sConfig, common.NamespaceName); err != nil {
			s.T().Logf("Warning: failed to delete DatadogAgents during cleanup: %v", err)
		}
	})
}

// applyDatadogAgent replaces the owned override (nil clears it) and returns the server's action time.
func (s *componentHealthSuite) applyDatadogAgent(override map[string]interface{}) time.Time {
	spec := map[string]interface{}{
		"global": map[string]interface{}{
			"registry":    "public.ecr.aws/datadog",
			"kubelet":     map[string]interface{}{"tlsVerify": false},
			"credentials": map[string]interface{}{"apiKey": dummyAPIKey, "appKey": dummyAppKey},
		},
	}
	if override != nil {
		spec["override"] = override
	}
	obj := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "datadoghq.com/v2alpha1",
		"kind":       "DatadogAgent",
		"metadata":   map[string]interface{}{"name": ddaName, "namespace": common.NamespaceName},
		"spec":       spec,
	}}
	applied, err := s.dynClient.Resource(datadogAgentGVR).Namespace(common.NamespaceName).
		Apply(s.T().Context(), ddaName, obj, metav1.ApplyOptions{FieldManager: fieldManager, Force: true})
	s.Require().NoError(err, "apply DatadogAgent")
	// Use kind's API-server clock so AWS tests do not depend on the test runner's clock.
	for _, managed := range applied.GetManagedFields() {
		if managed.Manager == fieldManager && managed.Time != nil {
			s.Require().False(managed.Time.IsZero(), "apply timestamp must be populated")
			return managed.Time.Time
		}
	}
	s.Require().FailNow("applied DatadogAgent has no timestamp for field manager " + fieldManager)
	return time.Time{}
}

// clusterAgentImagePullFault pins the Cluster Agent image to a nonexistent tag
// (ImagePullBackOff -> image_pull_failure).
func clusterAgentImagePullFault() map[string]interface{} {
	return map[string]interface{}{
		"clusterAgent": map[string]interface{}{
			"image": map[string]interface{}{"name": "cluster-agent", "tag": imagePullBadTag, "pullPolicy": "Always"},
		},
	}
}

// clusterAgentUnschedulableFault pins the Cluster Agent to a nodeSelector no node
// satisfies (Pending/Unschedulable -> component_unschedulable).
func clusterAgentUnschedulableFault() map[string]interface{} {
	return map[string]interface{}{
		"clusterAgent": map[string]interface{}{
			"nodeSelector": map[string]interface{}{"componenthealth.datadoghq.com/no-such-node": "true"},
		},
	}
}

// waitForIssueState requires a matching report emitted strictly after the server's action timestamp.
func (s *componentHealthSuite) waitForIssueState(issueType string, state healthplatform.IssueState, after time.Time, timeout time.Duration, msg string) {
	issueID := common.NamespaceName + "/" + constants.DefaultClusterAgentResourceSuffix + "/" + issueType
	s.Require().EventuallyWithTf(func(c *assert.CollectT) {
		payloads, err := s.Env().FakeIntake.Client().GetAgentHealth()
		if !assert.NoError(c, err, "GetAgentHealth") {
			return
		}
		found := false
		for _, p := range payloads {
			if p == nil || p.GetService() != operatorService || p.GetHost().GetHostname() != s.clusterID {
				continue
			}
			emittedAt, err := time.Parse(time.RFC3339, p.GetEmittedAt())
			if err != nil || !emittedAt.After(after) {
				continue
			}
			iss := p.GetIssues()[issueID]
			if iss == nil || iss.GetId() != issueID || iss.GetSource() != operatorService ||
				iss.GetIssueType() != issueType || iss.GetPersistedIssue().GetState() != state {
				continue
			}
			if state == healthplatform.IssueState_ISSUE_STATE_RESOLVED && iss.GetPersistedIssue().GetFirstSeen() == "" {
				continue
			}
			found = true
		}
		assert.Truef(c, found, "no %q issue with state %s emitted after %s for cluster %q", issueID, state, after, s.clusterID)
	}, timeout, pollInterval, "%s", msg)
	s.assertOnlyLeaderReports()
}

// assertOnlyLeaderReports uses per-pod logs because HealthReport has no sender pod identity.
func (s *componentHealthSuite) assertOnlyLeaderReports() {
	lease, err := s.kubeClient.CoordinationV1().Leases(common.NamespaceName).Get(s.T().Context(), leaderElectionLease, metav1.GetOptions{})
	s.Require().NoError(err, "read operator lease")
	s.Require().NotNil(lease.Spec.HolderIdentity)
	s.Require().Equal(s.leaderIdentity, *lease.Spec.HolderIdentity, "leadership changed during the issue lifecycle")
	for _, original := range s.operatorPods {
		pod, err := s.kubeClient.CoreV1().Pods(common.NamespaceName).Get(s.T().Context(), original.Name, metav1.GetOptions{})
		s.Require().NoError(err, "get operator pod %s", original.Name)
		s.Require().Equal(original.UID, pod.UID, "operator pod was replaced")
		s.Require().True(pod.DeletionTimestamp.IsZero(), "operator pod is terminating")
		for _, status := range pod.Status.ContainerStatuses {
			if status.Name == operatorContainerName {
				s.Require().Zero(status.RestartCount, "operator restarted during the issue lifecycle")
				s.Require().True(status.Ready, "operator container is not ready")
			}
		}
		if strings.HasPrefix(s.leaderIdentity, pod.Name+"_") {
			s.Require().EventuallyWithTf(func(c *assert.CollectT) {
				logs, err := s.kubeClient.CoreV1().Pods(common.NamespaceName).GetLogs(pod.Name, &corev1.PodLogOptions{
					Container: operatorContainerName,
				}).DoRaw(s.T().Context())
				if assert.NoError(c, err, "read leader logs for %s", pod.Name) {
					assert.Contains(c, string(logs), "sent component health snapshot", "leader must deliver snapshots")
				}
			}, pollInterval, time.Second, "leader did not log successful delivery")
		} else {
			logs, err := s.kubeClient.CoreV1().Pods(common.NamespaceName).GetLogs(pod.Name, &corev1.PodLogOptions{
				Container: operatorContainerName,
			}).DoRaw(s.T().Context())
			s.Require().NoError(err, "read standby logs for %s", pod.Name)
			s.Require().NotContains(string(logs), "Starting component health snapshot loop", "standby must not run the snapshot loop")
			s.Require().NotContains(string(logs), "sent component health snapshot", "standby must not deliver snapshots")
		}
	}
}

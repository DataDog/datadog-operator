// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package renderer

import (
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	datadoghqv2alpha1 "github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	apiutils "github.com/DataDog/datadog-operator/api/utils"
	"github.com/DataDog/datadog-operator/internal/controller/datadogagent/experimental"
	"github.com/DataDog/datadog-operator/pkg/kubernetes"
)

// update regenerates the golden files instead of comparing against them.
// Run: go test ./internal/controller/testutils/renderer/ -run TestRender_Golden -update
var update = flag.Bool("update", false, "update golden files")

// goldenImageTag pins the node Agent, Cluster Agent, and Cluster Checks Runner
// image tags so default-version bumps don't churn the golden files. Keep this
// at a plausible version because some rendering paths gate behavior on it.
const goldenImageTag = "7.80.0"

// goldenFIPSImageTag pins the FIPS proxy sidecar tag for the same reason as
// goldenImageTag: decouple goldens from FIPSProxyLatestVersion bumps.
const goldenFIPSImageTag = "1.1.29"

// pinImageTags overrides image tags on the in-memory DDA before rendering,
// rather than in the testdata fixtures, so the fixtures stay representative
// of real user input. It merges into any existing per-component override
// (e.g. testdata/override-dda.yaml already overrides nodeAgent.volumes)
// instead of replacing it.
func pinImageTags(dda *datadoghqv2alpha1.DatadogAgent) {
	pinImageTagsTo(dda, goldenImageTag)
}

// pinImageTagsTo is pinImageTags with an explicit tag, for cases whose behavior is gated on a newer Agent.
func pinImageTagsTo(dda *datadoghqv2alpha1.DatadogAgent, tag string) {
	if dda.Spec.Override == nil {
		dda.Spec.Override = map[datadoghqv2alpha1.ComponentName]*datadoghqv2alpha1.DatadogAgentComponentOverride{}
	}
	setImageTag(dda, datadoghqv2alpha1.NodeAgentComponentName, tag)
	setImageTag(dda, datadoghqv2alpha1.ClusterAgentComponentName, tag)
	if dda.Spec.Features != nil && dda.Spec.Features.ClusterChecks != nil &&
		apiutils.BoolValue(dda.Spec.Features.ClusterChecks.UseClusterChecksRunners) {
		setImageTag(dda, datadoghqv2alpha1.ClusterChecksRunnerComponentName, tag)
	}
	pinFIPSImageTag(dda)
}

// pinFIPSImageTag sets a fixed FIPS proxy tag when the fixture enables FIPS,
// so goldens don't churn on FIPSProxyLatestVersion bumps.
func pinFIPSImageTag(dda *datadoghqv2alpha1.DatadogAgent) {
	if dda.Spec.Global == nil || dda.Spec.Global.FIPS == nil {
		return
	}
	dda.Spec.Global.FIPS.Image = &datadoghqv2alpha1.AgentImageConfig{Tag: goldenFIPSImageTag}
}

func setImageTag(dda *datadoghqv2alpha1.DatadogAgent, component datadoghqv2alpha1.ComponentName, tag string) {
	override, ok := dda.Spec.Override[component]
	if !ok || override == nil {
		override = &datadoghqv2alpha1.DatadogAgentComponentOverride{}
		dda.Spec.Override[component] = override
	}
	override.Image = &datadoghqv2alpha1.AgentImageConfig{Tag: tag}
}

// TestRender_Golden is the regression safety net for the GKE Autopilot refactor
// (experimental imperative overrides → providercaps declarative framework).
//
// Each case renders a fixture with a trigger injected here (not in the fixture
// file) and byte-compares the full rendered manifest against a committed golden.
// GKE Autopilot is triggered via the experimental opt-in annotation, which works
// both before the refactor (original autopilot.go fires on it) and after (the DDA
// controller maps it to the gke-autopilot provider) — so the golden diff between
// the safety-net commit and the refactor commit is exactly the refactor's delta.
// EKS uses its provider annotation directly.
func TestRender_Golden(t *testing.T) {
	tests := []struct {
		name      string
		ddaFile   string
		autopilot bool   // inject the experimental GKE Autopilot opt-in annotation
		provider  string // inject the provider annotation (e.g. EKS); "" = none
		// sccAllowed is the canned OpenShift SCC authorization verdict. Default false
		// means "not authorized", under which the OpenShift ServiceAccount wiring must
		// make no change at all.
		sccAllowed bool
		// imageTag overrides goldenImageTag for cases whose behavior is gated on a newer Agent.
		imageTag string
		golden   string
	}{
		{
			name:      "comprehensive dda, autopilot",
			ddaFile:   "testdata/comprehensive-dda.yaml",
			autopilot: true,
			golden:    "testdata/golden/comprehensive-autopilot.golden.yaml",
		},
		{
			name:    "comprehensive dda, baseline (no provider)",
			ddaFile: "testdata/comprehensive-dda.yaml",
			golden:  "testdata/golden/comprehensive-baseline.golden.yaml",
		},
		{
			// Guards the existing EKS-EC2 useHostnameFromFile provider spec
			// (DD_HOSTNAME_FILE env + cloud-init volume).
			name:     "comprehensive dda, eks-ec2 use-hostname-from-file",
			ddaFile:  "testdata/comprehensive-dda.yaml",
			provider: kubernetes.EKSEC2UseHostnameFromFileProvider,
			golden:   "testdata/golden/comprehensive-eks-hostname-from-file.golden.yaml",
		},
		{
			// AKS adds DD_ADMISSION_CONTROLLER_ADD_AKS_SELECTORS to the cluster-agent
			// via the admission controller's ClusterAgentProviderCapabilities.
			name:     "comprehensive dda, aks",
			ddaFile:  "testdata/comprehensive-dda.yaml",
			provider: kubernetes.AKSProvider,
			golden:   "testdata/golden/comprehensive-aks.golden.yaml",
		},
		{
			name:      "minimal dda, autopilot",
			ddaFile:   "testdata/minimal-dda.yaml",
			autopilot: true,
			golden:    "testdata/golden/minimal-autopilot.golden.yaml",
		},
		{
			name:    "minimal dda, baseline (no provider)",
			ddaFile: "testdata/minimal-dda.yaml",
			golden:  "testdata/golden/minimal-baseline.golden.yaml",
		},
		{
			// The single container runs the image entrypoint, which also starts the Data
			// Plane. From 7.88 the Agent defaults data_plane.enabled to true, so the Core
			// Agent must be told explicitly when the Data Plane is off.
			name:     "single container dda, baseline (no provider)",
			ddaFile:  "testdata/single-container-dda.yaml",
			imageTag: "7.88.0",
			golden:   "testdata/golden/single-container-baseline.golden.yaml",
		},
		{
			// A user override re-adds volumes GKE Autopilot strips. Pre-refactor the
			// overrides applied last and were stripped; post-refactor removals run
			// before overrides, so override content survives — a reviewed diff.
			name:      "override dda, autopilot",
			ddaFile:   "testdata/override-dda.yaml",
			autopilot: true,
			golden:    "testdata/golden/override-autopilot.golden.yaml",
		},
		{
			name:    "override dda, baseline (no provider)",
			ddaFile: "testdata/override-dda.yaml",
			golden:  "testdata/golden/override-baseline.golden.yaml",
		},
		{
			// GPU (pod-resources socket), SBOM (host + uncompressed-layers), and FIPS
			// are all enabled. On baseline the volumes/sidecar appear; on autopilot
			// NodeAgentProviderCapabilities strips the forbidden hostPath volumes and
			// the FIPS gate suppresses the fips-proxy sidecar.
			name:    "suppression dda, baseline (gpu+sbom+fips present)",
			ddaFile: "testdata/suppression-dda.yaml",
			golden:  "testdata/golden/suppression-baseline.golden.yaml",
		},
		{
			name:      "suppression dda, autopilot (gpu+sbom+fips suppressed)",
			ddaFile:   "testdata/suppression-dda.yaml",
			autopilot: true,
			golden:    "testdata/golden/suppression-autopilot.golden.yaml",
		},
		{
			// oomKill, tcpQueueLength, cws and cspm each strip host volumes
			// (src/modules/passwd/group) that don't exist on Talos.
			name:    "talos dda, baseline (no provider)",
			ddaFile: "testdata/talos-dda.yaml",
			golden:  "testdata/golden/talos-baseline.golden.yaml",
		},
		{
			name:     "talos dda, talos",
			ddaFile:  "testdata/talos-dda.yaml",
			provider: kubernetes.TalosProvider,
			golden:   "testdata/golden/talos-talos.golden.yaml",
		},
		// OpenShift cases. Provider strings are the real node-label-derived values:
		// detection yields "openshift-<os_id>", never a bare "openshift".
		{
			// Control: identical fixture with no provider. Diffing this against the
			// openshift-rhcos golden isolates exactly what the provider changes.
			name:    "openshift dda, baseline (no provider)",
			ddaFile: "testdata/openshift-dda.yaml",
			golden:  "testdata/golden/openshift-baseline.golden.yaml",
		},
		{
			// The common real-world value (production OpenShift nodes report rhcos).
			// Gains SELinux spc_t, master/infra tolerations and kubelet tlsVerify false.
			name:       "openshift dda, openshift-rhcos",
			ddaFile:    "testdata/openshift-dda.yaml",
			provider:   "openshift-rhcos",
			sccAllowed: true,
			golden:     "testdata/golden/openshift-rhcos.golden.yaml",
		},
		{
			// Log collection off. spc_t must still be injected: the node agent needs it
			// for host paths and the system-probe seccomp profile, not only pod logs.
			name:       "openshift dda, log collection disabled",
			ddaFile:    "testdata/openshift-nologs-dda.yaml",
			provider:   "openshift-rhcos",
			sccAllowed: true,
			golden:     "testdata/golden/openshift-nologs.golden.yaml",
		},
		{
			// Every injectable field explicitly user-set to the opposite value: the
			// operator fills gaps and must not overwrite intent. Only tolerations
			// differ, since those are appended.
			name:       "openshift user-set dda, openshift-rhcos",
			ddaFile:    "testdata/openshift-userset-dda.yaml",
			provider:   "openshift-rhcos",
			sccAllowed: true,
			golden:     "testdata/golden/openshift-userset.golden.yaml",
		},
		{
			// Off OpenShift the authorizer must never be consulted, so authorizing
			// changes nothing. Reuses the committed baseline golden.
			name:       "comprehensive dda, no provider, scc authorized (must be ignored)",
			ddaFile:    "testdata/comprehensive-dda.yaml",
			sccAllowed: true,
			golden:     "testdata/golden/comprehensive-baseline.golden.yaml",
		},
		{
			// Control plane monitoring on Talos has two tiers. The fixture above
			// has no control-plane toleration, so only the cluster-check tier
			// (apiserver/scheduler/controller-manager) renders. This fixture adds
			// the toleration, which is what unlocks the etcd tier: the etcd config
			// gets mounted into the node agent along with the host cert hostPath.
			// Diffing the two goldens isolates exactly what the toleration buys.
			name:     "talos dda with control-plane toleration, talos",
			ddaFile:  "testdata/talos-cp-toleration-dda.yaml",
			provider: kubernetes.TalosProvider,
			golden:   "testdata/golden/talos-cp-toleration-talos.golden.yaml",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dda, err := LoadDDA(tt.ddaFile)
			require.NoError(t, err)

			if dda.Annotations == nil {
				dda.Annotations = map[string]string{}
			}
			if tt.autopilot {
				dda.Annotations[experimental.ExperimentalAnnotationPrefix+"/"+experimental.ExperimentalAutopilotSubkey] = "true"
			}
			if tt.provider != "" {
				dda.Annotations[kubernetes.ProviderAnnotationKey] = tt.provider
			}
			if tt.imageTag != "" {
				pinImageTagsTo(dda, tt.imageTag)
			} else {
				pinImageTags(dda)
			}

			objects, scheme, err := Render(Options{DDA: dda, SCCAllowed: tt.sccAllowed})
			require.NoError(t, err)

			out, err := Serialize(objects, scheme, "yaml", false)
			require.NoError(t, err)

			assertGolden(t, tt.golden, out)
		})
	}
}

// assertGolden compares got against the golden file at path. With -update it
// writes got to the file instead (creating the directory if needed).
func assertGolden(t *testing.T, path string, got []byte) {
	t.Helper()

	if *update {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, got, 0o644))
		return
	}

	want, err := os.ReadFile(path)
	require.NoError(t, err, "missing golden %s; regenerate with -update", path)
	require.Equal(t, string(want), string(got),
		"rendered output differs from golden %s; if intentional, regenerate with -update", path)
}

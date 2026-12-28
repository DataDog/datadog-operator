package kubernetes

import (
	policyv1 "k8s.io/api/policy/v1"
	policyv1beta1 "k8s.io/api/policy/v1beta1"
	v1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/version"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/DataDog/datadog-operator/pkg/utils"
)

const (
	appArmorProfileMinimumVersion = "1.30.0-0"
	hpaToleranceMinimumVersion    = "1.35.0-0"
)

type PlatformInfo struct {
	versionInfo          *version.Info
	apiPreferredVersions map[string]string
	apiOtherVersions     map[string]string
}

func NewPlatformInfo(versionInfo *version.Info, groups []*v1.APIGroup, resources []*v1.APIResourceList) PlatformInfo {
	preferredGroupVersions := make(map[string]struct{})

	for _, group := range groups {
		preferredGroupVersions[group.PreferredVersion.GroupVersion] = struct{}{}
	}

	preferred := make([]*v1.APIResourceList, 0, len(resources))
	others := make([]*v1.APIResourceList, 0, len(resources))
	for _, list := range resources {
		if _, found := preferredGroupVersions[list.GroupVersion]; found {
			preferred = append(preferred, list)
		} else {
			others = append(others, list)
		}
	}

	apiPreferredVersions := map[string]string{}
	apiOtherVersions := map[string]string{}

	for i := range preferred {
		for j := range preferred[i].APIResources {
			apiPreferredVersions[preferred[i].APIResources[j].Kind] = preferred[i].GroupVersion
		}
	}

	for i := range others {
		for j := range others[i].APIResources {
			apiOtherVersions[others[i].APIResources[j].Kind] = others[i].GroupVersion
		}
	}

	return NewPlatformInfoFromVersionMaps(
		versionInfo,
		apiPreferredVersions,
		apiOtherVersions,
	)
}

func NewPlatformInfoFromVersionMaps(versionInfo *version.Info, apiPreferredVersions, apiOtherVersions map[string]string) PlatformInfo {
	return PlatformInfo{
		versionInfo:          versionInfo,
		apiPreferredVersions: apiPreferredVersions,
		apiOtherVersions:     apiOtherVersions,
	}
}

func (platformInfo *PlatformInfo) UseV1Beta1PDB() bool {
	preferredVersion := platformInfo.apiPreferredVersions["PodDisruptionBudget"]

	// If policy isn't v1beta1 version, we default to v1.
	return preferredVersion == "policy/v1beta1"
}

func (platformInfo *PlatformInfo) CreatePDBObject() client.Object {
	if platformInfo.UseV1Beta1PDB() {
		return &policyv1beta1.PodDisruptionBudget{}
	}
	return &policyv1.PodDisruptionBudget{}
}

func (platformInfo *PlatformInfo) CreatePDBObjectList() client.ObjectList {
	if platformInfo.UseV1Beta1PDB() {
		return &policyv1beta1.PodDisruptionBudgetList{}
	}
	return &policyv1.PodDisruptionBudgetList{}
}

func (platformInfo *PlatformInfo) GetAgentResourcesKind(withCiliumResources bool) []ObjectKind {
	return getResourcesKind(withCiliumResources)
}

// IsResourceSupported returns true if a Kubernetes resource is supported by the server
func (platformInfo *PlatformInfo) IsResourceSupported(resource string) bool {
	if platformInfo == nil {
		return false
	}
	if _, ok := platformInfo.apiPreferredVersions[resource]; ok {
		return true
	}
	if _, ok := platformInfo.apiOtherVersions[resource]; ok {
		return true
	}
	return false
}

// GetAPIVersions returns the preferred and alternate API versions for a resource.
func (platformInfo *PlatformInfo) GetAPIVersions(name string) (preferred string, other string) {
	preferred = platformInfo.apiPreferredVersions[name]
	other = platformInfo.apiOtherVersions[name]
	return preferred, other
}

func (platformInfo *PlatformInfo) GetVersionInfo() *version.Info {
	return platformInfo.versionInfo
}

// SupportsAppArmorProfile returns whether the Kubernetes API server supports
// the appArmorProfile security context field. The field is available starting
// with Kubernetes 1.30.
func (platformInfo *PlatformInfo) SupportsAppArmorProfile() bool {
	if platformInfo == nil || platformInfo.versionInfo == nil || platformInfo.versionInfo.GitVersion == "" {
		return false
	}

	return utils.IsAboveMinVersion(platformInfo.versionInfo.GitVersion, appArmorProfileMinimumVersion, new(false))
}

// SupportsHPATolerance returns whether the Kubernetes API server keeps the
// tolerance of HorizontalPodAutoscaler scaling rules. The HPAConfigurableTolerance
// feature gate is enabled by default starting with Kubernetes 1.35: earlier API
// servers discard the field, and API servers before 1.33 reject a server-side
// apply that sets it because the field is not in their schema.
func (platformInfo *PlatformInfo) SupportsHPATolerance() bool {
	if platformInfo == nil || platformInfo.versionInfo == nil || platformInfo.versionInfo.GitVersion == "" {
		return false
	}

	return utils.IsAboveMinVersion(platformInfo.versionInfo.GitVersion, hpaToleranceMinimumVersion, new(false))
}

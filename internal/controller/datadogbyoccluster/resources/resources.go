// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package resources

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	datadoghqv1alpha1 "github.com/DataDog/datadog-operator/api/datadoghq/v1alpha1"
	byocimage "github.com/DataDog/datadog-operator/internal/controller/datadogbyoccluster/image"
)

// Resources is the complete set of Kubernetes resources managed for a cluster.
type Resources struct {
	configMap       *corev1.ConfigMap
	serviceAccount  *corev1.ServiceAccount
	headlessService *corev1.Service
	components      map[string]*ComponentResources
	objects         []client.Object
	obsoleteObjects []client.Object
}

// Objects returns the resources in apply order.
func (r *Resources) Objects() []client.Object {
	return r.objects
}

// ObsoleteObjects returns optional resources that are no longer desired.
func (r *Resources) ObsoleteObjects() []client.Object {
	return r.obsoleteObjects
}

// Component returns the resources of an enabled component, or nil when the component is disabled.
func (r *Resources) Component(name string) *ComponentResources {
	return r.components[name]
}

// Options describes the Kubernetes API server that the resources are built for.
type Options struct {
	// SupportsHPATolerance reports whether the API server keeps the tolerance of HorizontalPodAutoscaler scaling
	// rules. When it does not, the tolerance is dropped from every HorizontalPodAutoscaler.
	SupportsHPATolerance bool
}

// BuildResources builds deterministic Kubernetes resources from a defaulted cluster and resolved images.
func BuildResources(cluster *datadoghqv1alpha1.DatadogBYOCCluster, images *byocimage.ResolvedImages, options Options) (*Resources, error) {
	cluster = cluster.DeepCopy()

	nodeConfig, err := newNodeConfig(cluster)
	if err != nil {
		return nil, err
	}
	configMap, err := newConfigMap(cluster, nodeConfig)
	if err != nil {
		return nil, err
	}
	r := &Resources{
		configMap:       configMap,
		headlessService: newHeadlessService(cluster),
		components:      map[string]*ComponentResources{},
	}
	r.objects = append(r.objects, r.configMap)
	switch name, managed := serviceAccountName(cluster); {
	case managed:
		r.serviceAccount = newServiceAccount(cluster)
		r.objects = append(r.objects, r.serviceAccount)
	case name != cluster.Name:
		// Keep the ServiceAccount when the user adopts the one previously created by the controller.
		r.obsoleteObjects = append(r.obsoleteObjects, &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: cluster.Name, Namespace: cluster.Namespace}})
	}
	r.objects = append(r.objects, r.headlessService)

	checksum := sha256.Sum256([]byte(configMap.Data[nodeConfigFileName]))
	pod := podInput{cluster: cluster, image: images.Pomsky, checksum: hex.EncodeToString(checksum[:]), clusterID: fmt.Sprint(nodeConfig[quickwitClusterIDConfigKey])}
	for _, c := range components(cluster) {
		if !c.enabled() {
			r.obsoleteObjects = append(r.obsoleteObjects, disabledComponentObjects(cluster, c)...)
			continue
		}
		resources, err := newComponentResources(pod, c)
		if err != nil {
			return nil, err
		}
		if !options.SupportsHPATolerance {
			dropHPATolerance(resources.HPA)
		}
		r.components[c.name] = resources
		r.objects = append(r.objects, resources.objects()...)
		r.obsoleteObjects = append(r.obsoleteObjects, resources.obsoleteObjects(cluster, c)...)
	}
	return r, nil
}

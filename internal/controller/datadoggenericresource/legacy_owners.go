// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package datadoggenericresource

import (
	"context"
	"fmt"
	"strconv"
	"sync"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/DataDog/datadog-operator/api/datadoghq/v1alpha1"
)

// legacyListPageSize bounds the size of each page when listing legacy CRs.
// Kept at 100 so large CRs (such as DatadogDashboards with big widget JSON)
// don't cause large transient memory spikes while listing.
const legacyListPageSize = 100

// legacyKind describes a legacy CRD that manages the same Datadog objects as
// a DatadogGenericResource type.
type legacyKind struct {
	kind     string
	resource string
	newObj   func() client.Object
	newList  func() client.ObjectList
	// statusIDs returns the Datadog ID managed by each item of list, keyed by
	// the item's namespace and name. Items without an ID are left out.
	statusIDs func(list client.ObjectList) map[types.NamespacedName]string
	statusID  func(obj client.Object) string
}

var legacyKinds = map[v1alpha1.SupportedResourcesType]legacyKind{
	v1alpha1.Monitor: {
		kind:     "DatadogMonitor",
		resource: "datadogmonitors",
		newObj:   func() client.Object { return &v1alpha1.DatadogMonitor{} },
		newList:  func() client.ObjectList { return &v1alpha1.DatadogMonitorList{} },
		statusIDs: func(list client.ObjectList) map[types.NamespacedName]string {
			ids := map[types.NamespacedName]string{}
			for _, item := range list.(*v1alpha1.DatadogMonitorList).Items {
				if item.Status.ID != 0 {
					ids[types.NamespacedName{Namespace: item.Namespace, Name: item.Name}] = strconv.Itoa(item.Status.ID)
				}
			}
			return ids
		},
		statusID: func(obj client.Object) string {
			if id := obj.(*v1alpha1.DatadogMonitor).Status.ID; id != 0 {
				return strconv.Itoa(id)
			}
			return ""
		},
	},
	v1alpha1.Dashboard: {
		kind:     "DatadogDashboard",
		resource: "datadogdashboards",
		newObj:   func() client.Object { return &v1alpha1.DatadogDashboard{} },
		newList:  func() client.ObjectList { return &v1alpha1.DatadogDashboardList{} },
		statusIDs: func(list client.ObjectList) map[types.NamespacedName]string {
			ids := map[types.NamespacedName]string{}
			for _, item := range list.(*v1alpha1.DatadogDashboardList).Items {
				if item.Status.ID != "" {
					ids[types.NamespacedName{Namespace: item.Namespace, Name: item.Name}] = item.Status.ID
				}
			}
			return ids
		},
		statusID: func(obj client.Object) string { return obj.(*v1alpha1.DatadogDashboard).Status.ID },
	},
	v1alpha1.SLO: {
		kind:     "DatadogSLO",
		resource: "datadogslos",
		newObj:   func() client.Object { return &v1alpha1.DatadogSLO{} },
		newList:  func() client.ObjectList { return &v1alpha1.DatadogSLOList{} },
		statusIDs: func(list client.ObjectList) map[types.NamespacedName]string {
			ids := map[types.NamespacedName]string{}
			for _, item := range list.(*v1alpha1.DatadogSLOList).Items {
				if item.Status.ID != "" {
					ids[types.NamespacedName{Namespace: item.Namespace, Name: item.Name}] = item.Status.ID
				}
			}
			return ids
		},
		statusID: func(obj client.Object) string { return obj.(*v1alpha1.DatadogSLO).Status.ID },
	},
}

// legacyOwnerIndex finds the DatadogMonitor, DatadogDashboard or DatadogSLO
// that manages a Datadog object, so that a DatadogGenericResource never adopts
// an object that another controller manages.
//
// The API server can't filter custom resources on status.id, and the shared
// cache only has legacy kinds whose controller is enabled. The index is
// therefore built from one paginated, uncached list per kind, the first time
// that kind is needed, and only keeps the ID, namespace and name of each CR.
// A hit is confirmed with a GET, which also drops stale entries. A legacy CR
// that gets its status.id after the list isn't in the index: to collide, a
// DatadogGenericResource would have to adopt an ID that didn't exist yet. A
// restart refreshes the index.
type legacyOwnerIndex struct {
	reader client.Reader

	// kinds is populated once at construction with an entry per legacy kind,
	// so lookups synchronize on the per-kind mutex only.
	kinds map[v1alpha1.SupportedResourcesType]*legacyKindIndex
}

type legacyKindIndex struct {
	mu    sync.RWMutex
	built bool
	// notInstalled means the CRD doesn't exist, so it can't own anything.
	notInstalled bool
	owners       map[string]types.NamespacedName
}

func newLegacyOwnerIndex(reader client.Reader) *legacyOwnerIndex {
	kinds := make(map[v1alpha1.SupportedResourcesType]*legacyKindIndex, len(legacyKinds))
	for rt := range legacyKinds {
		kinds[rt] = &legacyKindIndex{}
	}
	return &legacyOwnerIndex{reader: reader, kinds: kinds}
}

// owner returns a description of the legacy CR that manages the Datadog
// object of the given type and ID, or an empty string if there is none. It
// fails closed: an error means the check couldn't be done.
func (x *legacyOwnerIndex) owner(ctx context.Context, resourceType v1alpha1.SupportedResourcesType, id string) (string, error) {
	lk, ok := legacyKinds[resourceType]
	if !ok {
		return "", nil
	}

	idx := x.kinds[resourceType]
	key, found, err := x.lookup(ctx, idx, lk, id)
	if err != nil || !found {
		return "", err
	}

	// Confirm the hit without holding the lock: the CR may be gone or manage
	// another object by now.
	obj := lk.newObj()
	if err := x.reader.Get(ctx, key, obj); err != nil {
		if apierrors.IsNotFound(err) {
			idx.deleteOwner(id, key)
			return "", nil
		}
		return "", fmt.Errorf("checking whether %s %s manages %s %s: %w", lk.kind, key, resourceType, id, err)
	}
	if lk.statusID(obj) != id {
		idx.deleteOwner(id, key)
		return "", nil
	}
	if v1alpha1.IsOrphaned(obj) {
		// Keep the index entry: if the orphan annotation is later removed
		// (for example after rolling back), a future adoption must see it again.
		return "", nil
	}
	if !obj.GetDeletionTimestamp().IsZero() {
		// Its finalizer may still delete the object.
		return fmt.Sprintf("%s %s manages it and is being deleted. Annotate it with %s=%s to prevent its finalizer from deleting the object if it hasn't already; the adoption then goes ahead", lk.kind, key, v1alpha1.ManagementPolicyAnnotationKey, v1alpha1.ManagementPolicyOrphan), nil
	}
	hint := ""
	if resourceType == v1alpha1.Monitor {
		hint = fmt.Sprintf(", or run \"kubectl datadog monitor migrate %s -n %s\"", key.Name, key.Namespace)
	}
	return fmt.Sprintf("%s %s manages it. Annotate it with %s=%s so that it releases the object without deleting it%s; the adoption then goes ahead", lk.kind, key, v1alpha1.ManagementPolicyAnnotationKey, v1alpha1.ManagementPolicyOrphan, hint), nil
}

// lookup returns the indexed legacy CR for id, building the kind's index once
// on the first call. Concurrent calls for the same kind wait for that single
// list; once built, lookups run concurrently under RLock.
func (x *legacyOwnerIndex) lookup(ctx context.Context, idx *legacyKindIndex, lk legacyKind, id string) (types.NamespacedName, bool, error) {
	idx.mu.RLock()
	if idx.built {
		var key types.NamespacedName
		var ok bool
		if !idx.notInstalled {
			key, ok = idx.owners[id]
		}
		idx.mu.RUnlock()
		return key, ok, nil
	}
	idx.mu.RUnlock()

	idx.mu.Lock()
	defer idx.mu.Unlock()
	if !idx.built {
		if err := x.build(ctx, idx, lk); err != nil {
			return types.NamespacedName{}, false, err
		}
	}
	if idx.notInstalled {
		return types.NamespacedName{}, false, nil
	}
	key, ok := idx.owners[id]
	return key, ok, nil
}

func (idx *legacyKindIndex) deleteOwner(id string, key types.NamespacedName) {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	if idx.owners[id] == key {
		delete(idx.owners, id)
	}
}

// build lists the legacy kind once into idx. On error nothing is cached, so the
// next check lists again. Must be called with idx.mu held.
func (x *legacyOwnerIndex) build(ctx context.Context, idx *legacyKindIndex, lk legacyKind) error {
	owners := map[string]types.NamespacedName{}
	notInstalled := false
	continueToken := ""
	for {
		list := lk.newList()
		err := x.reader.List(ctx, list, client.Limit(legacyListPageSize), client.Continue(continueToken))
		if err != nil {
			if meta.IsNoMatchError(err) || apierrors.IsNotFound(err) {
				notInstalled = true
				owners = nil
				break
			}
			if apierrors.IsForbidden(err) {
				return fmt.Errorf("the Operator needs the list permission on %s.datadoghq.com to check that no %s manages the object: %w", lk.resource, lk.kind, err)
			}
			return fmt.Errorf("listing %s resources: %w", lk.kind, err)
		}
		for key, id := range lk.statusIDs(list) {
			owners[id] = key
		}
		listMeta, err := meta.ListAccessor(list)
		if err != nil {
			return err
		}
		if continueToken = listMeta.GetContinue(); continueToken == "" {
			break
		}
	}

	ctrl.LoggerFrom(ctx).Info("Indexed legacy resources for adoption checks", "kind", lk.kind, "installed", !notInstalled, "count", len(owners))
	idx.notInstalled = notInstalled
	idx.owners = owners
	idx.built = true
	return nil
}

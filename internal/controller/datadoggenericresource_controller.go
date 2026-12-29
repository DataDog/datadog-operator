// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package controller

import (
	"context"
	"time"

	"github.com/go-logr/logr"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrlcontroller "sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/DataDog/datadog-operator/api/datadoghq/v1alpha1"
	ddgr "github.com/DataDog/datadog-operator/internal/controller/datadoggenericresource"
	"github.com/DataDog/datadog-operator/pkg/config"
)

// DatadogGenericResourceReconciler reconciles a DatadogGenericResource object
type DatadogGenericResourceReconciler struct {
	Client       client.Client
	CredsManager *config.CredentialManager
	Log          logr.Logger
	Scheme       *runtime.Scheme
	Recorder     record.EventRecorder
	Options      DatadogGenericResourceReconcilerOptions
	internal     *ddgr.Reconciler
}

type DatadogGenericResourceReconcilerOptions struct {
	MaxConcurrentReconciles int
	RequeuePeriod           time.Duration
	// SecretResolver resolves jsonSpec secret references; nil disables it.
	SecretResolver ddgr.SecretResolver
}

// +kubebuilder:rbac:groups=datadoghq.com,resources=datadoggenericresources,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=datadoghq.com,resources=datadoggenericresources/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=datadoghq.com,resources=datadoggenericresources/finalizers,verbs=get;list;watch;create;update;patch;delete
// Adoption checks that no legacy CR manages the object to adopt.
// +kubebuilder:rbac:groups=datadoghq.com,resources=datadogmonitors;datadogdashboards;datadogslos,verbs=get;list

func (r *DatadogGenericResourceReconciler) Reconcile(ctx context.Context, instance *v1alpha1.DatadogGenericResource) (ctrl.Result, error) {
	return r.internal.Reconcile(ctx, instance)
}

// SetupWithManager sets up the controller with the Manager.
func (r *DatadogGenericResourceReconciler) SetupWithManager(mgr ctrl.Manager) error {
	// Finds other DatadogGenericResources that manage or adopt the same Datadog object.
	if err := mgr.GetFieldIndexer().IndexField(context.Background(), &v1alpha1.DatadogGenericResource{}, ddgr.IDIndexField, ddgr.IDIndexValues); err != nil {
		return err
	}

	r.internal = ddgr.NewReconciler(r.Client, r.CredsManager, r.Scheme, r.Log, r.Recorder, ddgr.ReconcilerOptions{
		APIReader:      mgr.GetAPIReader(),
		RequeuePeriod:  r.Options.RequeuePeriod,
		SecretResolver: r.Options.SecretResolver,
	})

	or := reconcile.AsReconciler[*v1alpha1.DatadogGenericResource](r.Client, r)
	return ctrl.NewControllerManagedBy(mgr).
		For(&v1alpha1.DatadogGenericResource{}).
		WithEventFilter(datadogResourcePredicate()).
		WithOptions(ctrlcontroller.Options{
			MaxConcurrentReconciles: r.Options.MaxConcurrentReconciles,
		}).
		WithLogConstructor(reconcileLogConstructor(mgr.GetLogger(), genericResourceControllerName)).
		Complete(or)
}

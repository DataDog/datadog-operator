// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package datadogagent

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apiextensions-apiserver/pkg/controller/openapi/builder"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/managedfields"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/apimachinery/pkg/util/validation/field"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/structured-merge-diff/v6/typed"

	apicommon "github.com/DataDog/datadog-operator/api/datadoghq/common"
	"github.com/DataDog/datadog-operator/pkg/constants"
)

const (
	ddaiCRDName = "datadogagentinternals.datadoghq.com"
)

// crdMerger merges two custom resource objects in memory using the CRD's
// OpenAPI v3 schema. Unlike managedfields.FieldManager, it ignores
// metadata.managedFields. Profile merges build base and profile DDAIs in memory
// without managedFields, so this is safe today; if a caller ever needs
// managedFields pruning or conflict detection, use managedfields.FieldManager
// instead.
type crdMerger struct {
	typeConverter managedfields.TypeConverter
	scheme        *runtime.Scheme
	gvk           schema.GroupVersionKind
}

func newFieldManager(ctx context.Context, client client.Client, scheme *runtime.Scheme, objGVK schema.GroupVersionKind) (*crdMerger, error) {
	crd := &apiextensionsv1.CustomResourceDefinition{}
	if err := client.Get(ctx, types.NamespacedName{Name: ddaiCRDName}, crd); err != nil {
		return nil, fmt.Errorf("failed to get CRD %s: %w", ddaiCRDName, err)
	}

	s, err := builder.BuildOpenAPIV3(crd, objGVK.Version, builder.Options{})
	if err != nil {
		return nil, err
	}

	typeConverter, err := managedfields.NewTypeConverter(s.Components.Schemas, false)
	if err != nil {
		return nil, fmt.Errorf("failed to create type converter: %w", err)
	}

	return &crdMerger{
		typeConverter: typeConverter,
		scheme:        scheme,
		gvk:           objGVK,
	}, nil
}

// merge applies patch on top of base using the CRD schema, without ManagedFields tracking.
func (m *crdMerger) merge(base, patch runtime.Object) (runtime.Object, error) {
	versionedBase, err := m.scheme.ConvertToVersion(base, m.gvk.GroupVersion())
	if err != nil {
		return nil, fmt.Errorf("failed to convert base object: %w", err)
	}
	typedBase, err := m.typeConverter.ObjectToTyped(versionedBase, typed.AllowDuplicates)
	if err != nil {
		return nil, fmt.Errorf("failed to convert base object to typed value: %w", err)
	}
	typedPatch, err := m.typeConverter.ObjectToTyped(patch)
	if err != nil {
		return nil, fmt.Errorf("failed to convert patch object to typed value: %w", err)
	}
	merged, err := typedBase.Merge(typedPatch)
	if err != nil {
		return nil, fmt.Errorf("failed to merge objects: %w", err)
	}
	unstructuredObj, err := m.typeConverter.TypedToObject(merged)
	if err != nil {
		return nil, fmt.Errorf("failed to convert merged value to object: %w", err)
	}
	result, err := m.scheme.ConvertToVersion(unstructuredObj, m.gvk.GroupVersion())
	if err != nil {
		return nil, fmt.Errorf("failed to convert merged object to %s: %w", m.gvk.GroupVersion(), err)
	}
	m.scheme.Default(result)
	return result, nil
}

// ssaMergeCRD merges two custom resource objects using server-side apply semantics without applying the result in k8s.
func (r *Reconciler) ssaMergeCRD(ctx context.Context, original, modified runtime.Object) (runtime.Object, error) {
	newObj, err := r.fieldManager.merge(original, modified)
	if err != nil {
		// Backward-compatibility: if the installed CRD schema is older than the operator code,
		// schema conversion fails with "field not declared in schema".
		//
		// This merge is used to compute a desired object (not directly applied); when
		// the apiserver CRD is outdated, these unknown fields are pruned anyway.
		// So we can safely strip them from the merge inputs and retry.
		paths := extractMissingSchemaPaths(err)
		if len(paths) == 0 {
			return nil, fmt.Errorf("failed to apply merge: %w", err)
		}

		orig := original.DeepCopyObject()
		mod := modified.DeepCopyObject()

		for _, p := range paths {
			_ = stripDottedFieldPath(orig, p)
			_ = stripDottedFieldPath(mod, p)
		}

		var retryErr error
		newObj, retryErr = r.fieldManager.merge(orig, mod)
		if retryErr != nil {
			// If we still fail, return the original error to avoid masking other issues.
			return nil, fmt.Errorf("failed to apply merge: %w", err)
		}

		originalKV := objectIdentityKV("original", original)
		modifiedKV := objectIdentityKV("modified", modified)
		kv := make([]any, 0, 2+len(originalKV)+len(modifiedKV))
		kv = append(kv, "paths", paths)
		kv = append(kv, originalKV...)
		kv = append(kv, modifiedKV...)
		ctrl.LoggerFrom(ctx).V(1).Info("SSA merge failed due to missing CRD schema fields; retried after stripping unknown fields", kv...)
		return newObj, nil
	}

	return newObj, nil
}

func objectIdentityKV(prefix string, obj runtime.Object) []any {
	if obj == nil {
		return []any{prefix + "_nil", true}
	}

	kv := []any{prefix + "_gvk", obj.GetObjectKind().GroupVersionKind().String()}

	accessor, err := meta.Accessor(obj)
	if err != nil {
		return append(kv, prefix+"_metaError", err.Error())
	}

	kv = append(kv,
		prefix+"_namespace", accessor.GetNamespace(),
		prefix+"_name", accessor.GetName(),
		prefix+"_uid", string(accessor.GetUID()),
	)

	labels := accessor.GetLabels()
	if labels != nil {
		if val, ok := labels[constants.ProfileLabelKey]; ok && val != "" {
			kv = append(kv, prefix+"_profile", val)
		}
		if val, ok := labels[apicommon.DatadogAgentNameLabelKey]; ok && val != "" {
			kv = append(kv, prefix+"_datadogAgent", val)
		}
	}

	return kv
}

var missingSchemaPathRe = regexp.MustCompile(`(\.[A-Za-z0-9_-]+(?:\.[A-Za-z0-9_-]+)+): field not declared in schema`)

// extractMissingSchemaPaths finds dotted field paths from managedfields errors, e.g.
// ".spec.features.cws.enforcement: field not declared in schema".
func extractMissingSchemaPaths(err error) []string {
	if err == nil {
		return nil
	}
	matches := missingSchemaPathRe.FindAllStringSubmatch(err.Error(), -1)
	if len(matches) == 0 {
		return nil
	}
	seen := sets.NewString()
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		p := strings.TrimSpace(m[1])
		if p == "" || seen.Has(p) {
			continue
		}
		seen.Insert(p)
		out = append(out, p)
	}
	return out
}

// stripDottedFieldPath removes a dotted path (starting with ".") from a runtime.Object by converting it
// to unstructured and removing the nested field. Best-effort; returns an error only for invalid paths
// or conversion failures.
func stripDottedFieldPath(obj runtime.Object, dottedPath string) error {
	if obj == nil {
		return nil
	}
	p := strings.TrimSpace(dottedPath)
	if p == "" {
		return nil
	}
	if !strings.HasPrefix(p, ".") {
		return field.Invalid(field.NewPath("path"), dottedPath, "expected dotted path starting with '.'")
	}
	parts := strings.Split(strings.TrimPrefix(p, "."), ".")
	if len(parts) == 0 {
		return nil
	}
	if slices.Contains(parts, "") {
		return field.Invalid(field.NewPath("path"), dottedPath, "invalid empty path segment")
	}

	m, err := runtime.DefaultUnstructuredConverter.ToUnstructured(obj)
	if err != nil {
		return err
	}
	unstructured.RemoveNestedField(m, parts...)
	return runtime.DefaultUnstructuredConverter.FromUnstructured(m, obj)
}

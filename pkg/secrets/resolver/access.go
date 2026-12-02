// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package resolver

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/util/validation"
)

// ErrDenied is returned when a resource references a secret its namespace isn't allowed to use.
var ErrDenied = errors.New("secret access denied")

// Access limits which Kubernetes Secrets a resource can reference, based on the resource's namespace.
// The zero value allows every handle.
type Access struct {
	// SameNamespace allows only Secrets in the resource's own namespace.
	SameNamespace bool
	// AllowedNamespaces, if set, allows only Secrets in these namespaces.
	AllowedNamespaces []string
}

// Restricted reports whether any rule is set.
func (a Access) Restricted() bool {
	return a.SameNamespace || len(a.AllowedNamespaces) > 0
}

// Validate reports invalid namespaces in AllowedNamespaces.
func (a Access) Validate() error {
	for _, ns := range a.AllowedNamespaces {
		if errs := validation.IsDNS1123Label(ns); len(errs) > 0 {
			return fmt.Errorf("invalid allowed namespace %q: %s", ns, strings.Join(errs, "; "))
		}
	}
	return nil
}

// allows reports whether a resource in namespace may use handle. With rules set, handles must use
// the k8s.secrets format "namespace/name;key"; any other handle is denied.
func (a Access) allows(namespace, handle string) bool {
	if !a.Restricted() {
		return true
	}
	secretNS, ok := handleNamespace(handle)
	if !ok {
		return false
	}
	if a.SameNamespace && secretNS != namespace {
		return false
	}
	return len(a.AllowedNamespaces) == 0 || slices.Contains(a.AllowedNamespaces, secretNS)
}

// handleNamespace returns the namespace of a k8s.secrets handle. The namespace and name must be
// valid Kubernetes names, since the backend puts them in the API path unescaped.
func handleNamespace(handle string) (string, bool) {
	path, key, ok := strings.Cut(handle, ";")
	if !ok || key == "" {
		return "", false
	}
	ns, name, ok := strings.Cut(path, "/")
	if !ok || len(validation.IsDNS1123Label(ns)) > 0 || len(validation.IsDNS1123Subdomain(name)) > 0 {
		return "", false
	}
	return ns, true
}

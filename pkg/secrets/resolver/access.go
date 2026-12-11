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
	// namespaced allows only Secrets in the resource's own namespace or in allowedNamespaces.
	namespaced bool
	// allowedNamespaces are namespaces whose Secrets any resource can reference when namespaced is set.
	allowedNamespaces []string
}

// NewAccess returns the access rules for the Operator's secret backend settings. With k8s.secrets
// (and no custom command, which takes precedence), resources can only reference Secrets in their
// own namespace or in allowedNamespaces. Other backends' handles have no namespace to check.
func NewAccess(backendType, backendCommand string, allowedNamespaces []string) (Access, error) {
	a := Access{
		namespaced:        backendType == "k8s.secrets" && backendCommand == "",
		allowedNamespaces: allowedNamespaces,
	}
	for _, ns := range allowedNamespaces {
		if errs := validation.IsDNS1123Label(ns); len(errs) > 0 {
			return Access{}, fmt.Errorf("invalid allowed namespace %q: %s", ns, strings.Join(errs, "; "))
		}
	}
	if len(allowedNamespaces) > 0 && !a.namespaced {
		return Access{}, errors.New("allowed namespaces require the k8s.secrets backend without a custom backend command")
	}
	return a, nil
}

// allows reports whether a resource in namespace may use handle. When namespaced, handles must use
// the k8s.secrets format "namespace/name;key"; any other handle is denied.
func (a Access) allows(namespace, handle string) bool {
	if !a.namespaced {
		return true
	}
	secretNS, ok := handleNamespace(handle)
	if !ok {
		return false
	}
	return secretNS == namespace || slices.Contains(a.allowedNamespaces, secretNS)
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

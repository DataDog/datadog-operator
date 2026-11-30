// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package datadoggenericresource

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/DataDog/datadog-operator/api/datadoghq/v1alpha1"
	ctrutils "github.com/DataDog/datadog-operator/pkg/controller/utils"
	"github.com/DataDog/datadog-operator/pkg/secrets/resolver"
)

// errNoSecretBackend blocks sending references as literal text, which would overwrite working values in Datadog.
var errNoSecretBackend = fmt.Errorf("%w: no secret backend is configured", resolver.ErrUnresolved)

// SecretResolver resolves ENC[] secret references in a resource's jsonSpec.
type SecretResolver interface {
	ResolveJSON(jsonSpec string) (resolver.Result, error)
}

// payload is what's sent to Datadog: the instance with resolved references, and the values to redact.
type payload struct {
	instance     *v1alpha1.DatadogGenericResource
	secretValues []string
}

// resolveSecrets returns the payload for instance, with a copy if references were resolved.
func (r *Reconciler) resolveSecrets(instance *v1alpha1.DatadogGenericResource) (payload, error) {
	if r.secretResolver == nil {
		return payload{instance: instance}, nil
	}
	res, err := r.secretResolver.ResolveJSON(instance.Spec.JsonSpec)
	if err != nil {
		return payload{}, err
	}
	if res.NoBackend {
		return payload{}, errNoSecretBackend
	}
	if len(res.Values) == 0 {
		return payload{instance: instance}, nil
	}
	resolved := instance.DeepCopy()
	resolved.Spec.JsonSpec = res.JSON
	return payload{instance: resolved, secretValues: res.Values}, nil
}

// remoteDefinitionHash drops the hash for specs with references: it covers resolved values,
// and skipping force syncs would keep changed secrets from reaching Datadog.
func remoteDefinitionHash(instance *v1alpha1.DatadogGenericResource, hash string) string {
	if resolver.HasReferences(instance.Spec.JsonSpec) {
		return ""
	}
	return hash
}

// redactedError replaces err's message, keeping err in the chain for classification.
type redactedError struct {
	err error
	msg string
}

func (e *redactedError) Error() string { return e.msg }
func (e *redactedError) Unwrap() error { return e.err }

// hideResponseBody omits untrusted SDK details while preserving error classification.
func hideResponseBody(err error) error {
	bodyErr, ok := errors.AsType[*responseBodyError](err)
	if !ok {
		return err
	}
	msg := bodyErr.msg
	if apiErr, ok := errors.AsType[*ctrutils.APIError](err); ok && apiErr.StatusCode > 0 {
		msg += fmt.Sprintf(": %d %s", apiErr.StatusCode, http.StatusText(apiErr.StatusCode))
	}
	msg += " (response omitted because the spec contains secret references)"
	return &redactedError{err: err, msg: strings.Replace(err.Error(), bodyErr.Error(), msg, 1)}
}

// hideDecodeErrorBody hides a read's SDK decode error (2xx), whose body is the stored resource.
// Read requests carry no payload, so other error bodies can't echo resolved values.
func hideDecodeErrorBody(err error) error {
	if apiErr, ok := errors.AsType[*ctrutils.APIError](err); ok && apiErr.StatusCode >= 200 && apiErr.StatusCode < 300 {
		return hideResponseBody(err)
	}
	return err
}

// hideSecrets removes the API response body and resolved values from err's message.
func hideSecrets(err error, values []string) error {
	if err == nil || len(values) == 0 {
		return err
	}
	err = hideResponseBody(err)
	var forms []string
	for _, v := range values {
		forms = append(forms, secretForms(v)...)
	}
	slices.SortFunc(forms, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
	var replacements []string
	for _, form := range forms {
		if form != "" {
			replacements = append(replacements, form, "[redacted]")
		}
	}
	msg := strings.NewReplacer(replacements...).Replace(err.Error())
	if msg == err.Error() {
		return err
	}
	return &redactedError{err: err, msg: msg}
}

// secretForms returns how v can appear in a message: as is, %q-escaped and JSON-escaped.
func secretForms(v string) []string {
	quoted := strconv.Quote(v)
	forms := []string{v, quoted[1 : len(quoted)-1]}
	if jsonQuoted, err := json.Marshal(v); err == nil {
		forms = append(forms, string(jsonQuoted[1:len(jsonQuoted)-1]))
	}
	return forms
}

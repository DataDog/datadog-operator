// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package datadoggenericresource

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	datadogapi "github.com/DataDog/datadog-api-client-go/v2/api/datadog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"

	datadoghqv1alpha1 "github.com/DataDog/datadog-operator/api/datadoghq/v1alpha1"
	"github.com/DataDog/datadog-operator/pkg/config"
	ctrutils "github.com/DataDog/datadog-operator/pkg/controller/utils"
	"github.com/DataDog/datadog-operator/pkg/secrets"
	"github.com/DataDog/datadog-operator/pkg/secrets/resolver"
)

const (
	secretRef     = "ENC[ns/client;tls.key]"
	secretValue   = "DUMMYSECRETVALUE"
	specWithRef   = `{"key": "` + secretRef + `"}`
	specResolved  = `{"key": "` + secretValue + `"}`
	unresolvedMsg = "unable to resolve secret references: ns/client;tls.key"
)

var errUnresolved = fmt.Errorf("%w: ns/client;tls.key", resolver.ErrUnresolved)

// apiError builds an error like a handler does for a Datadog API error response.
func apiError(code int, body string) error {
	return translateClientError(
		datadogapi.GenericOpenAPIError{ErrorMessage: fmt.Sprintf("%d %s", code, http.StatusText(code)), ErrorBody: []byte(body)},
		&http.Response{StatusCode: code},
		"error calling API",
	)
}

// fakeSecretResolver replaces secretRef with value, or fails with err.
type fakeSecretResolver struct {
	err       error
	value     string
	calls     int
	namespace string
	onResolve func()
}

func (f *fakeSecretResolver) ResolveJSON(namespace, spec string) (resolver.Result, error) {
	f.calls++
	f.namespace = namespace
	if f.onResolve != nil {
		f.onResolve()
	}
	if !strings.Contains(spec, "ENC[") {
		return resolver.Result{JSON: spec}, nil
	}
	if f.err != nil {
		return resolver.Result{}, f.err
	}
	value := f.value
	if value == "" {
		value = secretValue
	}
	escaped, err := json.Marshal(value)
	if err != nil {
		return resolver.Result{}, err
	}
	return resolver.Result{
		JSON:   strings.ReplaceAll(spec, `"`+secretRef+`"`, string(escaped)),
		Values: []string{value},
	}, nil
}

type secretsTestEnv struct {
	r        *Reconciler
	resolver *fakeSecretResolver
	recorder *record.FakeRecorder
	logs     *bytes.Buffer
}

func (e *secretsTestEnv) ctx() context.Context {
	return ctrl.LoggerInto(context.Background(), e.r.log)
}

func newSecretsTestEnv(t *testing.T, jsonSpec string) *secretsTestEnv {
	t.Helper()
	resetMockHandlerState()
	t.Setenv("DD_API_KEY", "DUMMY_API_KEY")
	t.Setenv("DD_APP_KEY", "DUMMY_APP_KEY")

	s := scheme.Scheme
	s.AddKnownTypes(datadoghqv1alpha1.GroupVersion, &datadoghqv1alpha1.DatadogGenericResource{})
	logs := &bytes.Buffer{}
	logger := zap.New(zap.WriteTo(logs))
	env := &secretsTestEnv{
		resolver: &fakeSecretResolver{},
		recorder: record.NewFakeRecorder(100),
		logs:     logs,
	}
	env.r = NewReconciler(
		fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(&datadoghqv1alpha1.DatadogGenericResource{}).Build(),
		config.NewCredentialManager(fake.NewClientBuilder().Build()),
		s,
		logger,
		env.recorder,
		ReconcilerOptions{SecretResolver: env.resolver},
	)
	env.r.handlers = map[datadoghqv1alpha1.SupportedResourcesType]ResourceHandler{
		mockSubresource: &MockHandler{},
	}

	instance := mockGenericResource()
	instance.Spec.JsonSpec = jsonSpec
	instance.Finalizers = []string{datadogGenericResourceFinalizer}
	require.NoError(t, env.r.client.Create(env.ctx(), instance))
	return env
}

func (e *secretsTestEnv) reconcile(t *testing.T) ctrl.Result {
	t.Helper()
	result, err := reconcileRequest(e.r, e.ctx(), newRequest(resourcesNamespace, resourcesName))
	require.NoError(t, err)
	return result
}

func (e *secretsTestEnv) get(t *testing.T) *datadoghqv1alpha1.DatadogGenericResource {
	t.Helper()
	obj := &datadoghqv1alpha1.DatadogGenericResource{}
	require.NoError(t, e.r.client.Get(e.ctx(), client.ObjectKey{Namespace: resourcesNamespace, Name: resourcesName}, obj))
	return obj
}

// assertNoSecretValue checks the stored resource, events and logs.
func (e *secretsTestEnv) assertNoSecretValue(t *testing.T) {
	t.Helper()
	obj, err := json.Marshal(e.get(t))
	require.NoError(t, err)
	assert.NotContains(t, string(obj), secretValue, "resource or status")
	close(e.recorder.Events)
	for event := range e.recorder.Events {
		assert.NotContains(t, event, secretValue, "event")
	}
	assert.NotContains(t, e.logs.String(), secretValue, "logs")
}

func errorMessage(obj *datadoghqv1alpha1.DatadogGenericResource) string {
	for _, c := range obj.Status.Conditions {
		if c.Type == "Error" {
			return c.Message
		}
	}
	return ""
}

func TestSecretsCreateResolvesCopy(t *testing.T) {
	env := newSecretsTestEnv(t, specWithRef)

	env.reconcile(t)
	assert.Equal(t, 1, mockCreateCalls)
	assert.JSONEq(t, specResolved, mockLastJSONSpec)
	assert.Equal(t, resourcesNamespace, env.resolver.namespace, "access rules need the resource's namespace")

	obj := env.get(t)
	assert.JSONEq(t, specWithRef, obj.Spec.JsonSpec, "the resource must keep the reference")
	assert.Equal(t, mockResourceID, obj.Status.Id)
	env.assertNoSecretValue(t)
}

func TestSecretsCreateResolutionFailure(t *testing.T) {
	env := newSecretsTestEnv(t, specWithRef)
	env.resolver.err = errUnresolved

	result := env.reconcile(t)
	assert.Zero(t, mockCreateCalls, "nothing must be created")
	assert.Equal(t, defaultRequeuePeriod, result.RequeueAfter)

	obj := env.get(t)
	assert.Equal(t, datadoghqv1alpha1.DatadogSyncStatusCreateError, obj.Status.SyncStatus)
	assert.Contains(t, errorMessage(obj), unresolvedMsg)
	assert.Empty(t, obj.Status.Id)

	// Once the secret resolves, the next reconcile creates the resource.
	env.resolver.err = nil
	env.reconcile(t)
	assert.Equal(t, 1, mockCreateCalls)
	assert.Equal(t, mockResourceID, env.get(t).Status.Id)
	env.assertNoSecretValue(t)
}

// failingDecryptor fails every Decrypt with a backend message.
type failingDecryptor struct{}

func (failingDecryptor) Decrypt([]string) (map[string]string, error) {
	return nil, secrets.NewDecryptorError(errors.New("DUMMY_BACKEND_DETAIL"), false)
}

func TestSecretsResolutionFailureLogsCause(t *testing.T) {
	env := newSecretsTestEnv(t, specWithRef)
	env.r.secretResolver = resolver.New(failingDecryptor{}, resolver.Access{})

	env.reconcile(t)
	obj := env.get(t)
	assert.Equal(t, datadoghqv1alpha1.DatadogSyncStatusCreateError, obj.Status.SyncStatus)
	assert.Contains(t, errorMessage(obj), "unable to resolve secret references: secret backend failed")
	assert.NotContains(t, errorMessage(obj), "DUMMY_BACKEND_DETAIL", "backend output must stay out of status")
	assert.Contains(t, env.logs.String(), "DUMMY_BACKEND_DETAIL", "backend output must reach operator logs")
}

func TestSecretsUpdateResolutionFailure(t *testing.T) {
	env := newSecretsTestEnv(t, `{"foo": "bar"}`)
	env.reconcile(t)
	createdHash := env.get(t).Status.CurrentHash

	obj := env.get(t)
	obj.Spec.JsonSpec = specWithRef
	require.NoError(t, env.r.client.Update(env.ctx(), obj))
	env.resolver.err = errUnresolved

	result := env.reconcile(t)
	assert.Zero(t, mockUpdateCalls, "the remote resource must be left unchanged")
	assert.Equal(t, defaultRequeuePeriod, result.RequeueAfter)
	obj = env.get(t)
	assert.Equal(t, datadoghqv1alpha1.DatadogSyncStatusUpdateError, obj.Status.SyncStatus)
	assert.Equal(t, createdHash, obj.Status.CurrentHash, "the hash must not advance, so the update is retried")

	env.resolver.err = nil
	env.reconcile(t)
	assert.Equal(t, 1, mockUpdateCalls)
	assert.JSONEq(t, specResolved, mockLastJSONSpec)
	assert.Equal(t, datadoghqv1alpha1.DatadogSyncStatusOK, env.get(t).Status.SyncStatus)
	env.assertNoSecretValue(t)
}

func TestSecretsAPIErrorOmitsBody(t *testing.T) {
	env := newSecretsTestEnv(t, specWithRef)
	errMockCreate = apiError(http.StatusBadRequest, `{"errors": ["invalid key `+secretValue+`"]}`)

	result := env.reconcile(t)
	assert.Equal(t, 1, mockCreateCalls)
	assert.Equal(t, env.r.forceSyncPeriod, result.RequeueAfter, "permanent errors keep their classification")
	assert.Equal(t, "error calling API: 400 Bad Request (response omitted because the spec contains secret references)", errorMessage(env.get(t)))
	env.assertNoSecretValue(t)
}

func TestSecretsErrorDetailsKept(t *testing.T) {
	for name, tc := range map[string]struct {
		spec string
		err  error
		want string
	}{
		"no references": {`{"foo": "bar"}`, apiError(http.StatusBadRequest, `{"errors": ["invalid foo"]}`), "invalid foo"},
		"local error":   {specWithRef, translateUnmarshalError(errors.New("cannot unmarshal string into field port"), "error unmarshalling API test spec"), "cannot unmarshal string into field port"},
	} {
		t.Run(name, func(t *testing.T) {
			env := newSecretsTestEnv(t, tc.spec)
			errMockCreate = tc.err
			env.reconcile(t)
			assert.Contains(t, errorMessage(env.get(t)), tc.want)
		})
	}
}

func TestSecretsUpdateNotFoundRecreates(t *testing.T) {
	env := newSecretsTestEnv(t, specWithRef)
	env.reconcile(t)

	obj := env.get(t)
	obj.Spec.JsonSpec = `{"key": "` + secretRef + `", "other": 1}`
	require.NoError(t, env.r.client.Update(env.ctx(), obj))
	env.resolver.value = ctrutils.NotFoundString
	errMockUpdate = apiError(http.StatusNotFound, secretValue)
	calls := env.resolver.calls

	env.reconcile(t)
	assert.Equal(t, 1, mockUpdateCalls)
	assert.Equal(t, 2, mockCreateCalls, "a 404 on update must still recreate the resource")
	assert.Equal(t, calls+1, env.resolver.calls, "update and the recreate must share one resolution")
	env.assertNoSecretValue(t)
}

func TestSecretsDeleteDoesNotResolve(t *testing.T) {
	env := newSecretsTestEnv(t, specWithRef)
	env.reconcile(t)
	calls := env.resolver.calls

	env.resolver.err = errUnresolved
	require.NoError(t, env.r.client.Delete(env.ctx(), env.get(t)))
	env.reconcile(t)

	assert.Equal(t, 1, mockDeleteCalls)
	assert.Equal(t, calls, env.resolver.calls, "deletion must not resolve secrets")
}

func TestSecretsLocalErrorRedacted(t *testing.T) {
	env := newSecretsTestEnv(t, specWithRef)
	env.resolver.value = "-----BEGIN KEY-----\nDUMMYKEY\n-----END KEY-----\n"
	errMockCreate = fmt.Errorf("slo_id cannot be changed from %q to %q", "old", env.resolver.value)

	env.reconcile(t)
	assert.Equal(t, `slo_id cannot be changed from "old" to "[redacted]"`, errorMessage(env.get(t)))
	assert.NotContains(t, env.logs.String(), "DUMMYKEY")
}

func TestHideSecrets(t *testing.T) {
	require.NoError(t, hideSecrets(nil, []string{secretValue}))
	omitted := " (response omitted because the spec contains secret references)"
	for name, tc := range map[string]struct {
		err    error
		values []string
		want   string // empty: err is returned unchanged
	}{
		"no values in message": {err: errors.New("dial tcp: connection refused"), values: []string{secretValue}},
		"no references":        {err: apiError(http.StatusBadRequest, "invalid foo")},
		"transient API error":  {apiError(http.StatusServiceUnavailable, "upstream"), []string{secretValue}, "error calling API: 503 Service Unavailable" + omitted},
		"wrapped API error":    {fmt.Errorf("step X: %w", apiError(http.StatusBadRequest, "echo "+secretValue)), []string{secretValue}, "step X: error calling API: 400 Bad Request" + omitted},
		"raw and quoted":       {fmt.Errorf("value %s and %s", secretValue, "a\"b"), []string{secretValue, "a\"b"}, "value [redacted] and [redacted]"},
		"short value first":    {fmt.Errorf("%s %q", "abc", "abcdef"), []string{"abc", "abcdef"}, `[redacted] "[redacted]"`},
		"long value first":     {fmt.Errorf("%s %q", "abcdef", "abc"), []string{"abcdef", "abc"}, `[redacted] "[redacted]"`},
		"multiline overlap":    {fmt.Errorf("%s %q", "a", "a\nb"), []string{"a", "a\nb"}, `[redacted] "[redacted]"`},
	} {
		t.Run(name, func(t *testing.T) {
			got := hideSecrets(tc.err, tc.values)
			if tc.want == "" {
				assert.Equal(t, tc.err, got)
				return
			}
			assert.Equal(t, tc.want, got.Error())
			assert.Equal(t, ctrutils.IsPermanentAPIError(tc.err), ctrutils.IsPermanentAPIError(got), "classification is kept")
		})
	}
}

func TestSecretsReadErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		refresh bool
		status  int
		hidden  bool
	}{
		"get decode error":     {status: http.StatusOK, hidden: true},
		"refresh decode error": {refresh: true, status: http.StatusOK, hidden: true},
		"get server error":     {status: http.StatusInternalServerError},
	} {
		t.Run(name, func(t *testing.T) {
			env := newSecretsTestEnv(t, specWithRef)
			env.reconcile(t)
			obj := env.get(t)
			stale := metav1.NewTime(time.Now().Add(-2 * defaultForceSyncPeriod))
			if tc.refresh {
				obj.Status.StateLastUpdateTime = &stale
			} else {
				obj.Status.LastForceSyncTime = &stale
			}
			require.NoError(t, env.r.client.Status().Update(env.ctx(), obj))
			// A 2xx SDK decode error includes the stored resource; reads send no payload otherwise.
			body := "upstream unavailable"
			if tc.hidden {
				body = `{"value":"` + secretValue + `"}`
			}
			err := translateClientError(datadogapi.GenericOpenAPIError{ErrorMessage: "read failed", ErrorBody: []byte(body)},
				&http.Response{StatusCode: tc.status}, "error reading resource")
			errMockGet, errMockRefreshState = err, err
			calls := env.resolver.calls
			env.reconcile(t)
			assert.Equal(t, calls, env.resolver.calls, "read errors must not need secret resolution")
			conditions := fmt.Sprint(env.get(t).Status.Conditions)
			if tc.hidden {
				assert.Contains(t, conditions, "response omitted")
				env.assertNoSecretValue(t)
			} else {
				assert.Contains(t, conditions, body)
			}
		})
	}
}

func TestSecretsFreshnessCheckedAfterResolution(t *testing.T) {
	env := newSecretsTestEnv(t, specWithRef)
	env.resolver.onResolve = func() {
		obj := env.get(t)
		obj.Status.Id = "already-created"
		require.NoError(t, env.r.client.Status().Update(env.ctx(), obj))
	}
	result := env.reconcile(t)
	assert.Zero(t, mockCreateCalls)
	assert.Equal(t, defaultErrRequeuePeriod, result.RequeueAfter)
	assert.Equal(t, "already-created", env.get(t).Status.Id)
}

func TestSecretsForceSyncResolutionFailure(t *testing.T) {
	env := newSecretsTestEnv(t, specWithRef)
	env.reconcile(t)

	obj := env.get(t)
	stale := metav1.NewTime(time.Now().Add(-2 * defaultForceSyncPeriod).Truncate(time.Second))
	obj.Status.LastForceSyncTime = &stale
	require.NoError(t, env.r.client.Status().Update(env.ctx(), obj))
	env.resolver.err = errUnresolved

	result := env.reconcile(t)
	assert.Zero(t, mockUpdateCalls, "nothing is sent while the secret can't be resolved")
	assert.Equal(t, defaultRequeuePeriod, result.RequeueAfter)
	obj = env.get(t)
	assert.True(t, stale.Equal(obj.Status.LastForceSyncTime), "the force sync stays due, so it's retried")
	assert.Contains(t, errorMessage(obj), unresolvedMsg)

	env.resolver.err = nil
	env.reconcile(t)
	assert.Equal(t, 1, mockUpdateCalls)
	assert.JSONEq(t, specResolved, mockLastJSONSpec)
	assert.True(t, env.get(t).Status.LastForceSyncTime.After(stale.Time))
	env.assertNoSecretValue(t)
}

// rotatingDecryptor returns value for every reference and counts backend runs.
type rotatingDecryptor struct {
	value string
	runs  int
}

func (d *rotatingDecryptor) Decrypt(refs []string) (map[string]string, error) {
	d.runs++
	out := make(map[string]string, len(refs))
	for _, ref := range refs {
		out[ref] = d.value
	}
	return out, nil
}

// Expiry is covered with a fake clock in pkg/secrets.
func TestSecretsForceSyncWithinCacheTTL(t *testing.T) {
	env := newSecretsTestEnv(t, specWithRef)
	backend := &rotatingDecryptor{value: "DUMMYSECRETV1"}
	env.r.secretResolver = resolver.New(secrets.NewCachedDecryptor(backend, time.Hour), resolver.Access{})

	env.reconcile(t)
	assert.Equal(t, 1, mockCreateCalls)
	assert.JSONEq(t, `{"key": "DUMMYSECRETV1"}`, mockLastJSONSpec)

	backend.value = "DUMMYSECRETV2"
	obj := env.get(t)
	stale := metav1.NewTime(time.Now().Add(-2 * defaultForceSyncPeriod).Truncate(time.Second))
	obj.Status.LastForceSyncTime = &stale
	require.NoError(t, env.r.client.Status().Update(env.ctx(), obj))
	env.reconcile(t)

	assert.Equal(t, 1, mockUpdateCalls)
	assert.JSONEq(t, `{"key": "DUMMYSECRETV1"}`, mockLastJSONSpec, "a force sync within the TTL sends the cached value")
	assert.Equal(t, 1, backend.runs)
}

// failingFor moves the start of every tracked secret failure back by d.
func (e *secretsTestEnv) failingFor(d time.Duration) {
	e.r.secretFailuresMu.Lock()
	defer e.r.secretFailuresMu.Unlock()
	for uid, f := range e.r.secretFailures {
		f.since = time.Now().Add(-d)
		e.r.secretFailures[uid] = f
	}
}

func (e *secretsTestEnv) trackedFailures() int {
	e.r.secretFailuresMu.Lock()
	defer e.r.secretFailuresMu.Unlock()
	return len(e.r.secretFailures)
}

func TestSecretsResolutionFailureBacksOff(t *testing.T) {
	env := newSecretsTestEnv(t, specWithRef)
	env.resolver.err = errUnresolved
	assert.Equal(t, defaultRequeuePeriod, env.reconcile(t).RequeueAfter, "the first retry uses the requeue period")
	assert.Contains(t, env.logs.String(), `"retryIn":"1m0s"`, "the log says when the next attempt is")

	env.failingFor(4 * time.Minute)
	assert.InDelta(t, 4*time.Minute, env.reconcile(t).RequeueAfter, float64(2*time.Second), "the delay grows with the failure")
	assert.Contains(t, errorMessage(env.get(t)), unresolvedMsg, "each attempt still reports the failure")

	env.failingFor(2 * time.Hour)
	assert.Equal(t, maxSecretRetryPeriod, env.reconcile(t).RequeueAfter, "the delay is capped")

	// A spec change starts over. The fake client doesn't bump the generation.
	obj := env.get(t)
	obj.Spec.JsonSpec = `{"other": "` + secretRef + `"}`
	obj.Generation++
	require.NoError(t, env.r.client.Update(env.ctx(), obj))
	assert.Equal(t, defaultRequeuePeriod, env.reconcile(t).RequeueAfter)

	// A success forgets the failure.
	env.failingFor(2 * time.Hour)
	env.resolver.err = nil
	env.reconcile(t)
	assert.Zero(t, env.trackedFailures())
	assert.Empty(t, errorMessage(env.get(t)))
}

func TestSecretsResolutionFailureBacksOffAfterNotFound(t *testing.T) {
	env := newSecretsTestEnv(t, specWithRef)
	env.reconcile(t)

	// The remote object was deleted, so each force sync gets a 404 before resolving secrets.
	obj := env.get(t)
	stale := metav1.NewTime(time.Now().Add(-2 * defaultForceSyncPeriod))
	obj.Status.LastForceSyncTime = &stale
	require.NoError(t, env.r.client.Status().Update(env.ctx(), obj))
	errMockGet = apiError(http.StatusNotFound, `{"errors":["Not found"]}`)
	env.resolver.err = errUnresolved
	assert.Equal(t, defaultRequeuePeriod, env.reconcile(t).RequeueAfter)

	env.failingFor(4 * time.Minute)
	assert.InDelta(t, 4*time.Minute, env.reconcile(t).RequeueAfter, float64(2*time.Second), "the 404 in between must not restart the backoff")
	assert.Equal(t, 1, mockCreateCalls, "nothing is recreated while the secret can't be resolved")
}

func TestSecretsFailureForgottenOnDeleteAndOrphan(t *testing.T) {
	t.Run("delete", func(t *testing.T) {
		env := newSecretsTestEnv(t, specWithRef)
		env.resolver.err = errUnresolved
		env.reconcile(t)
		require.Equal(t, 1, env.trackedFailures())

		require.NoError(t, env.r.client.Delete(env.ctx(), env.get(t)))
		env.reconcile(t)
		assert.Zero(t, env.trackedFailures())
	})
	t.Run("orphan", func(t *testing.T) {
		env := newSecretsTestEnv(t, specWithRef)
		env.resolver.err = errUnresolved
		env.reconcile(t)
		require.Equal(t, 1, env.trackedFailures())

		obj := env.get(t)
		obj.Annotations = map[string]string{datadoghqv1alpha1.ManagementPolicyAnnotationKey: datadoghqv1alpha1.ManagementPolicyOrphan}
		require.NoError(t, env.r.client.Update(env.ctx(), obj))
		env.reconcile(t)
		assert.Zero(t, env.trackedFailures())
	})
}

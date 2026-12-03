// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package datadog

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"maps"
	"math/rand/v2"
	"os"
	"strings"
	"sync"
	"time"

	datadogapi "github.com/DataDog/datadog-api-client-go/v2/api/datadog"
	datadogV1 "github.com/DataDog/datadog-api-client-go/v2/api/datadogV1"
	"github.com/DataDog/datadog-api-client-go/v2/api/datadogV2"
	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/DataDog/datadog-operator/api/datadoghq/v1alpha1"
	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/pkg/config"
	"github.com/DataDog/datadog-operator/pkg/constants"
	"github.com/DataDog/datadog-operator/pkg/datadogclient"
	"github.com/DataDog/datadog-operator/pkg/kubernetes"
	"github.com/DataDog/datadog-operator/pkg/secrets"
)

const (
	datadogAgentKind            = "DatadogAgent"
	datadogAgentInternalKind    = "DatadogAgentInternal"
	datadogMonitorKind          = "DatadogMonitor"
	defaultMetricsRetryInterval = 15 * time.Second
	defaultSendMetricsInterval  = 15 * time.Second
	defaultMetricsNamespace     = "datadog.operator"
	gaugeType                   = "gauge"
	countType                   = "count"
	deploymentSuccessValue      = 1.0
	deploymentFailureValue      = 0.0
	deploymentMetricFormat      = "%s.%s.deployment.success"
	stateTagFormat              = "state:%s"
	crAgentNameTagFormat        = "cr_agent_name:%s"
	clusterNameTagFormat        = "kube_cluster_name:%s"
	nsTagFormat                 = "kube_namespace:%s"
	resourceNameTagFormat       = "resource_name:%s"
	crPreferredVersionTagFormat = "cr_preferred_version:%s"
	crOtherVersionTagFormat     = "cr_other_version:%s"
	agentName                   = "agent"
	clusteragentName            = "clusteragent"
	clusterchecksrunnerName     = "clusterchecksrunner"
	reconcileSuccessValue       = 1.0
	reconcileFailureValue       = 0.0
	reconcileMetricFormat       = "%s.reconcile.success"
	reconcileErrTagFormat       = "reconcile_err:%s"
	featureEnabledValue         = 1.0
	featureEnabledFormat        = "%s.%s.feature.enabled"
	customResourceFormat        = "%s.%s.custom_resource.count"
	defaultbaseURL              = "https://api.datadoghq.com"
	defaultEventsURL            = "https://event-management-intake.datadoghq.com"
	urlPrefix                   = "https://api."
	eventsURLPrefix             = "https://event-management-intake."
	// Limit enforced by the v2 events intake on changed_resource.name
	maxEventChangedResourceNameLen = 128
	// Not in the client's enum, but accepted by the intake; reports the event with the same "Datadog" source as v1 events.
	eventIntegrationID datadogV2.EventPayloadIntegrationId = "system"
)

var (
	// ErrEmptyAPIKey empty APIKey error
	ErrEmptyAPIKey = errors.New("empty api key")
	// errInitValue used to initialize lastReconcileErr
	errInitValue = errors.New("last error init value")
)

// datadogForwarderConditionType type use to represent a Datadog Metrics Forwarder condition.
type datadogForwarderConditionType string

const (
	// datadogMetricsActive forwarding metrics and events to Datadog is active.
	datadogMetricsActive datadogForwarderConditionType = "ActiveDatadogMetrics"
	// datadogMetricsError cannot forward deployment metrics and events to Datadog.
	datadogMetricsError datadogForwarderConditionType = "DatadogMetricsError"
)

// delegatedAPI is used for testing purpose, it serves for mocking the Datadog API
type delegatedAPI interface {
	delegatedSendDeploymentMetric(context.Context, float64, string, []string) error
	delegatedSendReconcileMetric(context.Context, float64, []string) error
	delegatedSendFeatureMetric(context.Context, string) error
	delegatedSendEvent(string, EventType) error
	delegatedValidateCreds(string) error
}

// hashKeys is used to detect if credentials have changed
// hashKeys is NOT a security function
func hashKeys(apiKey string) uint64 {
	h := fnv.New64()
	_, _ = h.Write([]byte(apiKey))
	return h.Sum64()
}

// jitteredDelay returns a random duration in [0, d), used to stagger forwarder
// start times so a bulk-created batch of CRs doesn't tick in lockstep.
func jitteredDelay(d time.Duration) time.Duration {
	if d <= 0 {
		return 0
	}
	return rand.N(d)
}

// jitteredInterval returns a duration in [90% of d, 110% of d), keeping the
// average send cadence close to d while preventing forwarders that complete at
// the same time from remaining in lockstep.
func jitteredInterval(d time.Duration) time.Duration {
	if d <= 0 {
		return 0
	}

	spread := d / 10
	if spread == 0 {
		return d
	}
	return d - spread + rand.N(2*spread)
}

// metricsForwarder sends metrics directly to Datadog using the public API
// its lifecycle must be handled by a ForwardersManager
type metricsForwarder struct {
	id                  string
	monitoredObjectKind string
	datadogMetricsAPI   *datadogV2.MetricsApi // metrics
	datadogEventsAPI    *datadogV2.EventsApi  // events
	k8sClient           client.Client

	platformInfo *kubernetes.PlatformInfo
	apiKey       string
	clusterName  string
	labels       map[string]string
	dsStatus     []*v2alpha1.DaemonSetStatus
	dcaStatus    *v2alpha1.DeploymentStatus
	ccrStatus    *v2alpha1.DeploymentStatus
	agentStatus  *v2alpha1.DaemonSetStatus

	EnabledFeatures map[string][]string

	keysHash            uint64
	retryInterval       time.Duration
	sendMetricsInterval time.Duration
	metricsPrefix       string
	globalTags          []string
	tags                []string
	stopChan            chan struct{}
	errorChan           chan error
	eventChan           chan Event
	lastReconcileErr    error
	namespacedName      types.NamespacedName
	logger              logr.Logger
	delegator           delegatedAPI
	decryptor           secrets.Decryptor
	creds               sync.Map
	baseURL             string
	eventsURL           string
	status              *ConditionCommon
	credsManager        *config.CredentialManager
	sync.RWMutex
}

// newMetricsForwarder returns a new Datadog MetricsForwarder instance
func newMetricsForwarder(k8sClient client.Client, decryptor secrets.Decryptor, obj client.Object, platforminfo *kubernetes.PlatformInfo, credsManager *config.CredentialManager) *metricsForwarder {
	objKind := getObjKind(obj)
	logger := log.WithValues("kind", objKind, "namespace", obj.GetNamespace(), "name", obj.GetName())

	return &metricsForwarder{
		id:                  getObjID(obj),
		monitoredObjectKind: objKind,
		k8sClient:           k8sClient,
		platformInfo:        platforminfo,
		namespacedName:      GetNamespacedName(obj),
		retryInterval:       defaultMetricsRetryInterval,
		sendMetricsInterval: defaultSendMetricsInterval,
		metricsPrefix:       defaultMetricsNamespace,
		stopChan:            make(chan struct{}),
		errorChan:           make(chan error, 100),
		eventChan:           make(chan Event, 10),
		lastReconcileErr:    errInitValue,
		decryptor:           decryptor,
		creds:               sync.Map{},
		baseURL:             defaultbaseURL,
		eventsURL:           defaultEventsURL,
		logger:              logger,
		credsManager:        credsManager,
		EnabledFeatures:     make(map[string][]string),
	}
}

// start establishes a connection with the Datadog API
// it starts sending deployment metrics once the connection is validated
// designed to run a separate goroutine and stopped using the stop method
func (mf *metricsForwarder) start(wg *sync.WaitGroup) {
	mf.startWithDelays(wg, jitteredDelay, jitteredInterval)
}

// startWithDelays contains the forwarder run loop. Delay functions are passed
// in so timer behavior can be tested deterministically with a fake clock.
func (mf *metricsForwarder) startWithDelays(wg *sync.WaitGroup, initialDelay, recurringDelay func(time.Duration) time.Duration) {
	defer wg.Done()

	mf.logger.Info("Starting Datadog metrics forwarder")

	// Delay initialization by a random amount so a batch of CRs created
	// together don't all issue their credential-validation call and
	// CR-detected event to the Datadog API in the same instant; the
	// periodic-send jitter below only takes effect afterward, once this
	// initial connection has already succeeded.
	startupTimer := time.NewTimer(initialDelay(mf.sendMetricsInterval))
	defer startupTimer.Stop()
	select {
	case <-startupTimer.C:
	case <-mf.stopChan:
		// stopChan was closed while waiting to start initializing
		mf.logger.Info("Datadog metrics forwarder shut down before initialization started")
		return
	}

	// Create a context that gets cancelled when stopChan is closed
	ctx := wait.ContextForChannel(mf.stopChan)

	// wait.PollUntilContextCancel is blocking until mf.connectToDatadogAPI returns true or context is cancelled
	// wait.PollUntilContextCancel keeps retrying to connect to the Datadog API without returning an error
	// wait.PollUntilContextCancel returns an error only when context is cancelled
	if err := wait.PollUntilContextCancel(ctx, mf.retryInterval, true, mf.connectToDatadogAPI); errors.Is(err, context.Canceled) {
		// stopChan was closed while trying to connect to Datadog API
		// The metrics forwarder stopped by the ForwardersManager
		mf.logger.Info("Datadog metrics forwarder shut down before initialization completed")
		return
	}

	// Global tags need to be set only once
	mf.initGlobalTags()
	// Set up v2 datadog client
	mf.setUpDatadogAPIClient()

	mf.logger.Info("Datadog metrics forwarder initialized successfully", "url", mf.baseURL)

	// Send CR detection event
	crEvent := crDetected(mf.id)
	if err := mf.forwardEvent(crEvent); err != nil {
		mf.logger.Error(err, "an error occurred while sending event")
	}

	// The first send is spread across the full interval. Subsequent sends use a
	// slightly jittered interval and are scheduled only after the previous send
	// finishes, avoiding the immediate catch-up send that a queued ticker tick
	// can cause after a slow request.
	metricsTimer := time.NewTimer(initialDelay(mf.sendMetricsInterval))
	defer metricsTimer.Stop()

	for {
		select {
		case <-mf.stopChan:
			// The metrics forwarder is stopped by the ForwardersManager
			// forward metrics and deletion event then return
			if err := mf.forwardMetrics(); err != nil {
				mf.logger.Error(err, "an error occurred while sending metrics")
			}
			crEvent := crDeleted(mf.id)
			if err := mf.forwardEvent(crEvent); err != nil {
				mf.logger.Error(err, "an error occurred while sending event")
			}
			mf.logger.Info("Datadog metrics forwarder shut down after sending final metrics")
			return
		case <-metricsTimer.C:
			if err := mf.forwardMetrics(); err != nil {
				mf.logger.Error(err, "an error occurred while sending metrics")
			}
			metricsTimer.Reset(recurringDelay(mf.sendMetricsInterval))
		case reconcileErr := <-mf.errorChan:
			if err := mf.processReconcileError(reconcileErr); err != nil {
				mf.logger.Error(err, "an error occurred while processing reconcile metrics")
			}
		case event := <-mf.eventChan:
			if err := mf.forwardEvent(event); err != nil {
				mf.logger.Error(err, "an error occurred while sending event")
			}
		}
	}
}

// ConditionCommon defines a common struct for the Status Condition
type ConditionCommon struct {
	ConditionType  string
	Status         bool
	LastUpdateTime metav1.Time
	Reason         string
	Message        string
}

// stop closes the stopChan to stop the start method
func (mf *metricsForwarder) stop() {
	close(mf.stopChan)
}

// getStatus returns the status of the metrics forwarder
func (mf *metricsForwarder) getStatus() *ConditionCommon {
	mf.RLock()
	defer mf.RUnlock()
	return mf.status
}

func (mf *metricsForwarder) setStatus(newStatus *ConditionCommon) {
	mf.Lock()
	defer mf.Unlock()
	mf.status = newStatus
}

func (mf *metricsForwarder) setup() error {
	credsSet := mf.setupFromOperator()

	// If this is a DDA forwarder, then need to set status metrics from DDA even if credentials were set by the Operator
	if mf.monitoredObjectKind == datadogAgentKind {
		dda, err := mf.getDatadogAgent()
		if err != nil {
			mf.logger.Error(err, "cannot retrieve DatadogAgent to get Datadog credentials, will retry later...")
			return err
		}
		return mf.setupFromDDA(dda, credsSet)
	}

	if mf.monitoredObjectKind == datadogAgentInternalKind {
		ddai, err := mf.getDatadogAgentInternal()
		if err != nil {
			mf.logger.Error(err, "cannot retrieve DatadogAgentInternal to get Datadog credentials, will retry later...")
			return err
		}
		return mf.setupFromDDAI(ddai, credsSet)
	}

	return nil

}

func (mf *metricsForwarder) setupFromOperator() bool {
	if mf.credsManager == nil {
		return false
	}
	creds, err := mf.credsManager.GetCredentials()
	if err != nil {
		return false
	}

	// API key
	mf.apiKey = creds.APIKey

	// base URL
	mf.baseURL, mf.eventsURL = defaultbaseURL, defaultEventsURL

	if u := os.Getenv(constants.DDddURL); u != "" {
		mf.baseURL, mf.eventsURL = u, u
	} else if u := os.Getenv(constants.DDURL); u != "" {
		mf.baseURL, mf.eventsURL = u, u
	} else if site := os.Getenv(constants.DDSite); site != "" {
		mf.baseURL = urlPrefix + strings.TrimSpace(site)
		mf.eventsURL = eventsURLPrefix + strings.TrimSpace(site)
	}

	// cluster name
	mf.clusterName = os.Getenv(constants.DDClusterName)
	return true
}

func (mf *metricsForwarder) setupFromDDA(dda *v2alpha1.DatadogAgent, credsSetFromOperator bool) error {
	if !credsSetFromOperator {
		mf.baseURL = getbaseURL(&dda.Spec)
		mf.eventsURL = getEventsURL(&dda.Spec)

		// set apiKey
		apiKey, err := mf.getCredentialsFromDDA(dda)
		if err != nil {
			return err
		}
		mf.apiKey = apiKey
	}

	mf.labels = dda.GetLabels()

	status := dda.Status.DeepCopy()
	mf.dsStatus = status.AgentList
	mf.dcaStatus = status.ClusterAgent
	mf.ccrStatus = status.ClusterChecksRunner

	if mf.clusterName == "" && dda.Spec.Global != nil && dda.Spec.Global.ClusterName != nil {
		mf.clusterName = *dda.Spec.Global.ClusterName
	}

	return nil
}

func (mf *metricsForwarder) setupFromDDAI(ddai *v1alpha1.DatadogAgentInternal, credsSetFromOperator bool) error {
	if !credsSetFromOperator {
		mf.baseURL = getbaseURL(&ddai.Spec)
		mf.eventsURL = getEventsURL(&ddai.Spec)

		// set apiKey
		apiKey, err := mf.getCredentialsFromDDAI(ddai)
		if err != nil {
			return err
		}
		mf.apiKey = apiKey
	}

	mf.labels = ddai.GetLabels()

	status := ddai.Status.DeepCopy()
	mf.agentStatus = status.Agent
	mf.dcaStatus = status.ClusterAgent
	mf.ccrStatus = status.ClusterChecksRunner

	if mf.clusterName == "" && ddai.Spec.Global != nil && ddai.Spec.Global.ClusterName != nil {
		mf.clusterName = *ddai.Spec.Global.ClusterName
	}

	return nil
}

// connectToDatadogAPI ensures the connection to the Datadog API is valid
// implements wait.ConditionWithContextFunc and never returns error to keep retrying
func (mf *metricsForwarder) connectToDatadogAPI(ctx context.Context) (bool, error) {
	var err error
	err = mf.setup()

	defer mf.updateStatusIfNeeded(err)
	if err != nil {
		mf.logger.Error(err, "cannot get Datadog credentials, will retry later...")
		return false, nil
	}
	mf.logger.V(1).Info("Starting Datadog metrics forwarder", "url", mf.baseURL)
	if err = mf.initAPIClient(mf.apiKey); err != nil {
		mf.logger.Error(err, "cannot retrieve Datadog metrics forwarder to send deployment metrics, will retry later...")
		return false, nil
	}
	// Initialize lastReconcileErr to nil after successful setup so the first
	// reconcile metric reports success instead of an initialization error.
	if errors.Is(mf.getLastReconcileError(), errInitValue) {
		mf.setLastReconcileError(nil)
	}
	return true, nil
}

// forwardMetrics sends metrics to Datadog
// it tries to refresh credentials each time it's called
// forwardMetrics updates status conditions of the Custom Resource
// related to Datadog metrics forwarding by calling updateStatusIfNeeded
func (mf *metricsForwarder) forwardMetrics() error {
	var err error
	err = mf.setup()

	defer mf.updateStatusIfNeeded(err)
	if err != nil {
		mf.logger.Error(err, "cannot get Datadog credentials")
		return err
	}
	if err = mf.updateCredsIfNeeded(mf.apiKey); err != nil {
		mf.logger.Error(err, "cannot update Datadog credentials")
		return err
	}
	ctx := mf.generateDatadogContext()

	// Send status-based metrics
	// DatadogAgent status metrics are handled by the DDAI controller, so skip them here.
	if mf.monitoredObjectKind == datadogAgentKind {
		mf.logger.V(1).Info("DatadogAgentInternal handles status metrics for DatadogAgent, skipping")
	} else {
		if err = mf.sendStatusMetrics(ctx, mf.dsStatus, mf.dcaStatus, mf.ccrStatus, mf.agentStatus); err != nil {
			mf.logger.Error(err, "cannot send status metrics to Datadog")
			return err
		}
	}

	// Send reconcile errors metric
	reconcileErr := mf.getLastReconcileError()
	var metricValue float64
	var tags []string
	metricValue, tags, err = mf.prepareReconcileMetric(reconcileErr)
	if err != nil {
		mf.logger.Error(err, "cannot prepare reconcile metric")
		return err
	}
	if err = mf.sendReconcileMetric(ctx, metricValue, tags); err != nil {
		mf.logger.Error(err, "cannot send reconcile errors metric to Datadog")
		return err
	}

	// send feature metrics
	for _, featuresList := range mf.snapshotEnabledFeatures() {
		for _, feature := range featuresList {
			mf.sendFeatureMetric(ctx, feature)
		}
	}

	mf.sendResourceCountMetric(ctx)

	return nil
}

func (mf *metricsForwarder) snapshotEnabledFeatures() map[string][]string {
	mf.RLock()
	defer mf.RUnlock()
	return maps.Clone(mf.EnabledFeatures)
}

// processReconcileError updates lastReconcileErr
// and sends reconcile metrics based on the reconcile errors
func (mf *metricsForwarder) processReconcileError(reconcileErr error) error {
	if errors.Is(reconcileErr, mf.getLastReconcileError()) {
		// Error didn't change
		return nil
	}

	// Update lastReconcileErr with the new reconcile error
	mf.setLastReconcileError(reconcileErr)

	// Prepare and send reconcile metric
	metricValue, tags, err := mf.prepareReconcileMetric(reconcileErr)
	if err != nil {
		return err
	}
	return mf.sendReconcileMetric(mf.generateDatadogContext(), metricValue, tags)
}

// prepareReconcileMetric returns the corresponding metric value and tags for the last reconcile error metric
// returns an error if lastReconcileErr still equals the init value
func (mf *metricsForwarder) prepareReconcileMetric(reconcileErr error) (float64, []string, error) {
	var metricValue float64
	var tags []string

	if errors.Is(reconcileErr, errInitValue) {
		// Metrics forwarder didn't receive any reconcile error
		// lastReconcileErr has never been updated
		return metricValue, nil, errors.New("last reconcile error not updated")
	}

	if reconcileErr == nil {
		metricValue = reconcileSuccessValue
		tags = mf.tagsWithExtraTag(reconcileErrTagFormat, "null")
	} else {
		metricValue = reconcileFailureValue
		reason := string(apierrors.ReasonForError(reconcileErr))
		if reason == "" {
			reason = reconcileErr.Error()
		}
		tags = mf.tagsWithExtraTag(reconcileErrTagFormat, reason)
	}
	tags = append(tags, mf.getCRVersionTags()...)
	return metricValue, tags, nil
}

// getLastReconcileError provides thread-safe read access to lastReconcileErr
func (mf *metricsForwarder) getLastReconcileError() error {
	mf.RLock()
	defer mf.RUnlock()
	return mf.lastReconcileErr
}

// setLastReconcileError provides thread-safe write access to lastReconcileErr
func (mf *metricsForwarder) setLastReconcileError(newErr error) {
	mf.Lock()
	defer mf.Unlock()
	mf.lastReconcileErr = newErr
}

// initAPIClient initializes and validates the Datadog API client
func (mf *metricsForwarder) initAPIClient(apiKey string) error {
	if mf.delegator == nil {
		mf.delegator = mf
	}
	err := mf.validateCreds(apiKey)
	if err != nil {
		return err
	}
	mf.keysHash = hashKeys(apiKey)
	return nil
}

// updateCredsIfNeeded used to update Datadog apiKey if it changes
func (mf *metricsForwarder) updateCredsIfNeeded(apiKey string) error {
	if mf.keysHash != hashKeys(apiKey) {
		return mf.initAPIClient(apiKey)
	}
	return nil
}

// validateCreds validates the API key by querying the Datadog API
func (mf *metricsForwarder) validateCreds(apiKey string) error {
	return mf.delegator.delegatedValidateCreds(apiKey)
}

// delegatedValidateCreds is separated from validateCreds to facilitate mocking the Datadog API
func (mf *metricsForwarder) delegatedValidateCreds(apiKey string) error {
	// Create context with API key for validation
	ctx := mf.generateDatadogContext()

	apiClient := datadogclient.NewAPIClient()
	authAPI := datadogV1.NewAuthenticationApi(apiClient)

	_, _, err := authAPI.Validate(ctx)
	if err != nil {
		return fmt.Errorf("cannot validate datadog credentials: %w", err)
	}

	return nil
}

func (mf *metricsForwarder) sendStatusMetrics(ctx context.Context, dsStatus []*v2alpha1.DaemonSetStatus, dcaStatus, ccrStatus *v2alpha1.DeploymentStatus, agentStatus *v2alpha1.DaemonSetStatus) error {
	var metricValue float64

	// Agent deployment metrics from DDA
	if len(dsStatus) > 0 {
		for _, status := range dsStatus {
			if status.Available == status.Desired {
				metricValue = deploymentSuccessValue
			} else {
				metricValue = deploymentFailureValue
			}
			tags := mf.tagsWithExtraTag(stateTagFormat, status.State)
			tags = append(tags, mf.getCRVersionTags()...)
			tags = append(tags, fmt.Sprintf(crAgentNameTagFormat, status.DaemonsetName))
			if err := mf.sendDeploymentMetric(ctx, metricValue, agentName, tags); err != nil {
				return err
			}
		}
	}

	// Agent deployment metrics from DDAI
	if agentStatus != nil {
		if agentStatus.Available == agentStatus.Desired {
			metricValue = deploymentSuccessValue
		} else {
			metricValue = deploymentFailureValue
		}
		tags := mf.tagsWithExtraTag(stateTagFormat, agentStatus.State)
		tags = append(tags, mf.getCRVersionTags()...)
		tags = append(tags, fmt.Sprintf(crAgentNameTagFormat, agentStatus.DaemonsetName))
		if err := mf.sendDeploymentMetric(ctx, metricValue, agentName, tags); err != nil {
			return err
		}
	}

	// Cluster Agent deployment metrics
	if dcaStatus != nil {
		if dcaStatus.AvailableReplicas == dcaStatus.Replicas {
			metricValue = deploymentSuccessValue
		} else {
			metricValue = deploymentFailureValue
		}
		tags := mf.tagsWithExtraTag(stateTagFormat, dcaStatus.State)
		tags = append(tags, mf.getCRVersionTags()...)
		if err := mf.sendDeploymentMetric(ctx, metricValue, clusteragentName, tags); err != nil {
			return err
		}
	}

	// Cluster Check Runner deployment metrics
	if ccrStatus != nil {
		if ccrStatus.AvailableReplicas == ccrStatus.Replicas {
			metricValue = deploymentSuccessValue
		} else {
			metricValue = deploymentFailureValue
		}
		tags := mf.tagsWithExtraTag(stateTagFormat, ccrStatus.State)
		tags = append(tags, mf.getCRVersionTags()...)
		if err := mf.sendDeploymentMetric(ctx, metricValue, clusterchecksrunnerName, tags); err != nil {
			return err
		}
	}

	return nil
}

// tagsWithExtraTag used to append an extra tag to the forwarder tags
func (mf *metricsForwarder) tagsWithExtraTag(tagFormat, tag string) []string {
	return append(mf.globalTags, append(mf.tags, fmt.Sprintf(tagFormat, tag))...)
}

// getDatadogAgentCRVersionTags returns DatadogAgent CRD version tags
func (mf *metricsForwarder) getCRVersionTags() []string {
	ddaPreferredVersion, ddaOtherVersion := mf.platformInfo.GetAPIVersions(mf.monitoredObjectKind)

	versionTags := []string{}

	if ddaPreferredVersion == "" {
		// This should never happen, since forwarder is created for an object created by Kubernetes, implying support for that API.
		ddaPreferredVersion = "null"
	}
	versionTags = append(versionTags, fmt.Sprintf(crPreferredVersionTagFormat, ddaPreferredVersion))
	if ddaOtherVersion != "" {
		versionTags = append(versionTags, fmt.Sprintf(crOtherVersionTagFormat, ddaOtherVersion))
	}
	return versionTags
}

// sendDeploymentMetric is a generic method used to forward component deployment metrics to Datadog
func (mf *metricsForwarder) sendDeploymentMetric(ctx context.Context, metricValue float64, component string, tags []string) error {
	return mf.delegator.delegatedSendDeploymentMetric(ctx, metricValue, component, tags)
}

// delegatedSendDeploymentMetric is separated from sendDeploymentMetric to facilitate mocking the Datadog API
func (mf *metricsForwarder) delegatedSendDeploymentMetric(ctx context.Context, metricValue float64, component string, tags []string) error {
	metricName := fmt.Sprintf(deploymentMetricFormat, mf.metricsPrefix, component)
	return mf.sendMetric(ctx, metricName, datadogV2.METRICINTAKETYPE_GAUGE, tags, metricValue)
}

// initGlobalTags defines the Custom Resource namespace and name tags
func (mf *metricsForwarder) initGlobalTags() {
	mf.globalTags = append(mf.globalTags, []string{
		fmt.Sprintf(nsTagFormat, mf.namespacedName.Namespace),
		fmt.Sprintf(resourceNameTagFormat, mf.namespacedName.Name),
	}...)

	if mf.clusterName != "" {
		mf.globalTags = append(mf.globalTags, fmt.Sprintf(clusterNameTagFormat, mf.clusterName))
	}
}

// getDatadogAgent retrieves the DatadogAgent using Get client method
func (mf *metricsForwarder) getDatadogAgent() (*v2alpha1.DatadogAgent, error) {
	dda := &v2alpha1.DatadogAgent{}
	err := mf.k8sClient.Get(context.TODO(), mf.namespacedName, dda)

	return dda, err
}

// getDatadogAgentInternal retrieves the DatadogAgentInternal using Get client method
func (mf *metricsForwarder) getDatadogAgentInternal() (*v1alpha1.DatadogAgentInternal, error) {
	ddai := &v1alpha1.DatadogAgentInternal{}
	err := mf.k8sClient.Get(context.TODO(), mf.namespacedName, ddai)

	return ddai, err
}

// getCredentialsFromDDA retrieves the API key configured in the DatadogAgent
func (mf *metricsForwarder) getCredentialsFromDDA(dda *v2alpha1.DatadogAgent) (string, error) {
	if dda.Spec.Global == nil || dda.Spec.Global.Credentials == nil {
		return "", fmt.Errorf("credentials not configured in the DatadogAgent")
	}

	defaultSecretName := secrets.GetDefaultCredentialsSecretName(dda)

	var apiKey string
	var err error

	if dda.Spec.Global != nil && dda.Spec.Global.Credentials != nil && dda.Spec.Global.Credentials.APIKey != nil && *dda.Spec.Global.Credentials.APIKey != "" {
		apiKey = *dda.Spec.Global.Credentials.APIKey
	} else {
		_, secretName, secretKeyName := secrets.GetAPIKeySecret(dda.Spec.Global.Credentials, defaultSecretName)
		apiKey, err = mf.getKeyFromSecret(dda.Namespace, secretName, secretKeyName)
		if err != nil {
			return "", err
		}
	}

	if apiKey == "" {
		return "", ErrEmptyAPIKey
	}

	return mf.resolveSecretsIfNeeded(apiKey)
}

// getCredentialsFromDDAI retrieves the API key configured in the DatadogAgentInternal
// credentials are always stored in a secret, so we don't need to resolve secrets.
func (mf *metricsForwarder) getCredentialsFromDDAI(ddai *v1alpha1.DatadogAgentInternal) (string, error) {
	defaultSecretName := secrets.GetDefaultCredentialsSecretName(ddai)

	_, secretName, secretKeyName := secrets.GetAPIKeySecret(ddai.Spec.Global.Credentials, defaultSecretName)
	apiKey, err := mf.getKeyFromSecret(ddai.Namespace, secretName, secretKeyName)
	if err != nil {
		return "", err
	}

	if apiKey == "" {
		return "", ErrEmptyAPIKey
	}

	return mf.resolveSecretsIfNeeded(apiKey)
}

// resolveSecretsIfNeeded calls the secret backend if creds are encrypted
func (mf *metricsForwarder) resolveSecretsIfNeeded(apiKey string) (string, error) {
	if !secrets.IsEnc(apiKey) {
		// Credentials are not encrypted
		return apiKey, nil
	}

	// Try to get secrets from the local cache
	if decAPIKey, cacheHit := mf.getSecretsFromCache(apiKey); cacheHit {
		// Creds are found in local cache
		return decAPIKey, nil
	}

	// Cache miss, call the secret decryptor
	decrypted, err := mf.decryptor.Decrypt([]string{apiKey})
	if err != nil {
		mf.logger.Error(err, "cannot decrypt secrets")
		return "", err
	}

	// Update the local cache with the decrypted secrets
	mf.resetSecretsCache(decrypted)

	return decrypted[apiKey], nil
}

// getSecretsFromCache returns the cached and decrypted values of encrypted creds
func (mf *metricsForwarder) getSecretsFromCache(encAPIKey string) (string, bool) {
	decAPIKey, found := mf.creds.Load(encAPIKey)
	if !found {
		return "", false
	}

	return decAPIKey.(string), true
}

// resetSecretsCache updates the local secret cache with new secret values
func (mf *metricsForwarder) resetSecretsCache(newSecrets map[string]string) {
	mf.cleanSecretsCache()
	for k, v := range newSecrets {
		mf.creds.Store(k, v)
	}
}

// cleanSecretsCache deletes all cached secrets
func (mf *metricsForwarder) cleanSecretsCache() {
	mf.creds.Range(func(k, v any) bool {
		mf.creds.Delete(k)
		return true
	})
}

// getKeyFromSecret is used to retrieve an API or App key from a secret object
func (mf *metricsForwarder) getKeyFromSecret(namespace, secretName, dataKey string) (string, error) {
	secret := &corev1.Secret{}
	err := mf.k8sClient.Get(context.TODO(), types.NamespacedName{Namespace: namespace, Name: secretName}, secret)
	if err != nil {
		return "", err
	}

	return string(secret.Data[dataKey]), nil
}

// updateStatusIfNeeded updates the Datadog metrics forwarding status in the DatadogAgent status
func (mf *metricsForwarder) updateStatusIfNeeded(err error) {
	now := metav1.NewTime(time.Now())
	conditionStatus := true
	message := "Datadog metrics forwarding ok"
	reason := "MetricsForwardingSucceeded"
	conditionType := string(datadogMetricsActive)

	if err != nil {
		conditionStatus = false
		message = "Datadog metrics forwarding error"
		reason = "MetricsForwardingError"
		conditionType = string(datadogMetricsError)
	}

	newConditionStatus := &ConditionCommon{
		ConditionType:  conditionType,
		Status:         conditionStatus,
		LastUpdateTime: now,
		Message:        message,
		Reason:         reason,
	}
	mf.setStatus(newConditionStatus)
}

// sendReconcileMetric is used to forward reconcile metrics to Datadog
func (mf *metricsForwarder) sendReconcileMetric(ctx context.Context, metricValue float64, tags []string) error {
	return mf.delegator.delegatedSendReconcileMetric(ctx, metricValue, tags)
}

// delegatedSendReconcileMetric is separated from sendReconcileMetric to facilitate mocking the Datadog API
func (mf *metricsForwarder) delegatedSendReconcileMetric(ctx context.Context, metricValue float64, tags []string) error {
	metricName := fmt.Sprintf(reconcileMetricFormat, mf.metricsPrefix)
	return mf.sendMetric(ctx, metricName, datadogV2.METRICINTAKETYPE_GAUGE, tags, metricValue)
}

// forwardEvent sends events to Datadog
func (mf *metricsForwarder) forwardEvent(event Event) error {
	return mf.delegator.delegatedSendEvent(event.Title, event.Type)
}

// delegatedSendEvent is separated from forwardEvent to facilitate mocking the Datadog API
func (mf *metricsForwarder) delegatedSendEvent(eventTitle string, eventType EventType) error {
	ctx := mf.generateDatadogContextForURL(mf.eventsURL)
	_, _, err := mf.datadogEventsAPI.CreateEvent(ctx, mf.newEventRequest(eventTitle, eventType))
	return err
}

func (mf *metricsForwarder) newEventRequest(eventTitle string, eventType EventType) datadogV2.EventCreateRequestPayload {
	resourceName := mf.id
	if len(resourceName) > maxEventChangedResourceNameLen {
		resourceName = resourceName[:maxEventChangedResourceNameLen]
	}
	changedResource := datadogV2.NewChangeEventCustomAttributesChangedResource(resourceName, datadogV2.CHANGEEVENTCUSTOMATTRIBUTESCHANGEDRESOURCETYPE_CONFIGURATION)
	attributes := datadogV2.NewChangeEventCustomAttributes(*changedResource)
	attributes.ChangeMetadata = map[string]any{
		"kind":   mf.monitoredObjectKind,
		"action": string(eventType),
	}

	payload := datadogV2.NewEventPayload(
		datadogV2.ChangeEventCustomAttributesAsEventPayloadAttributes(attributes),
		datadogV2.EVENTCATEGORY_CHANGE,
		eventTitle,
	)
	payload.Timestamp = new(time.Now().UTC().Format(time.RFC3339))
	payload.IntegrationId = new(eventIntegrationID)
	payload.Tags = append(mf.globalTags, mf.tags...)

	return *datadogV2.NewEventCreateRequestPayload(*datadogV2.NewEventCreateRequest(*payload, datadogV2.EVENTCREATEREQUESTTYPE_EVENT))
}

// sendFeatureMetric is used to forward feature enabled metrics to Datadog
func (mf *metricsForwarder) sendFeatureMetric(ctx context.Context, feature string) error {
	return mf.delegator.delegatedSendFeatureMetric(ctx, feature)
}

// delegatedSendFeatureMetric is separated from sendFeatureMetric to facilitate mocking the Datadog API
func (mf *metricsForwarder) delegatedSendFeatureMetric(ctx context.Context, feature string) error {
	metricName := fmt.Sprintf(featureEnabledFormat, mf.metricsPrefix, feature)
	return mf.sendMetric(ctx, metricName, datadogV2.METRICINTAKETYPE_GAUGE, mf.globalTags, featureEnabledValue)
}

var objectKindToSnake = map[string]string{
	datadogAgentKind:         "datadog_agent",
	datadogAgentInternalKind: "datadog_agent_internal",
	datadogMonitorKind:       "datadog_monitor",
}

func (mf *metricsForwarder) sendResourceCountMetric(ctx context.Context) error {
	// At start mf.monitoredObjectKind may be empty; don't send metric in this case
	if _, ok := objectKindToSnake[mf.monitoredObjectKind]; !ok {
		return nil
	}

	metricName := fmt.Sprintf(customResourceFormat, mf.metricsPrefix, objectKindToSnake[mf.monitoredObjectKind])
	tags := append(mf.tags, mf.globalTags...)
	return mf.sendMetric(ctx, metricName, datadogV2.METRICINTAKETYPE_COUNT, tags, 1)
}

// isErrChanFull returs if the errorChan is full
func (mf *metricsForwarder) isErrChanFull() bool {
	return len(mf.errorChan) == cap(mf.errorChan)
}

// isEventChanFull returs if the eventChan is full
func (mf *metricsForwarder) isEventChanFull() bool {
	return len(mf.eventChan) == cap(mf.eventChan)
}

func getbaseURL(dda *v2alpha1.DatadogAgentSpec) string {
	if dda.Global != nil && dda.Global.Endpoint != nil && dda.Global.Endpoint.URL != nil {
		return *dda.Global.Endpoint.URL
	} else if dda.Global != nil && dda.Global.Site != nil && *dda.Global.Site != "" {
		return urlPrefix + *dda.Global.Site
	}
	return defaultbaseURL
}

// getEventsURL mirrors getbaseURL: v2 events are served from their own intake host, but an explicit
// endpoint URL (e.g. a proxy) is used as-is.
func getEventsURL(dda *v2alpha1.DatadogAgentSpec) string {
	if dda.Global != nil && dda.Global.Endpoint != nil && dda.Global.Endpoint.URL != nil {
		return *dda.Global.Endpoint.URL
	} else if dda.Global != nil && dda.Global.Site != nil && *dda.Global.Site != "" {
		return eventsURLPrefix + *dda.Global.Site
	}
	return defaultEventsURL
}

// setEnabledFeatures updates the list of enabled features for a namespaced object
func (mf *metricsForwarder) setEnabledFeatures(features []string) {
	mf.Lock()
	defer mf.Unlock()

	if len(mf.EnabledFeatures) == 0 {
		mf.EnabledFeatures = make(map[string][]string)
	}

	mf.EnabledFeatures[mf.id] = features
}

func (mf *metricsForwarder) setUpDatadogAPIClient() {
	apiClient := datadogclient.NewAPIClient()
	mf.datadogMetricsAPI = datadogV2.NewMetricsApi(apiClient)
	mf.datadogEventsAPI = datadogV2.NewEventsApi(apiClient)
}

// generateDatadogContext configures the API key and endpoint used by API calls.
func (mf *metricsForwarder) generateDatadogContext() context.Context {
	return mf.generateDatadogContextForURL(mf.baseURL)
}

func (mf *metricsForwarder) generateDatadogContextForURL(url string) context.Context {
	ctx := context.Background()
	ctx = context.WithValue(ctx, datadogapi.ContextAPIKeys,
		map[string]datadogapi.APIKey{"apiKeyAuth": {Key: mf.apiKey}},
	)
	ctx = context.WithValue(ctx, datadogapi.ContextServerIndex, 1)
	ctx = context.WithValue(ctx, datadogapi.ContextServerVariables,
		map[string]string{"name": strings.TrimPrefix(url, "https://")},
	)

	return ctx
}

func (mf *metricsForwarder) sendMetric(ctx context.Context, metricName string, metricType datadogV2.MetricIntakeType, tags []string, value float64) error {
	body := datadogV2.MetricPayload{
		Series: []datadogV2.MetricSeries{
			{
				Metric: metricName,
				Points: []datadogV2.MetricPoint{
					{
						Timestamp: new(time.Now().Unix()),
						Value:     new(value),
					},
				},
				Type: metricType.Ptr(),
				Tags: tags,
				Metadata: &datadogV2.MetricMetadata{
					Origin: &datadogV2.MetricOrigin{
						AdditionalProperties: map[string]any{
							"origin_product":     datadogapi.PtrInt32(34),
							"origin_sub_product": datadogapi.PtrInt32(64),
						},
					},
				},
			},
		},
	}
	_, _, err := mf.datadogMetricsAPI.SubmitMetrics(ctx, body, *datadogV2.NewSubmitMetricsOptionalParameters())
	return err
}

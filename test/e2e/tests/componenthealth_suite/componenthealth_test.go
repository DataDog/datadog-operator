// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package componenthealthsuite

import (
	"github.com/DataDog/agent-payload/v5/healthplatform"

	"github.com/DataDog/datadog-operator/pkg/componenthealth"
)

// TestComponentHealthReporting verifies fresh reports through fault injection and recovery.
func (s *componentHealthSuite) TestComponentHealthReporting() {
	// Delete the DatadogAgent before the Pulumi stack destroy so CRD teardown does
	// not deadlock on operator finalizers.
	s.registerDatadogResourceCleanup()

	s.Require().True(s.Run("image_pull_failure is reported ACTIVE", func() {
		after := s.applyDatadogAgent(clusterAgentImagePullFault())
		s.waitForIssueState(componenthealth.IssueImagePullFailure, healthplatform.IssueState_ISSUE_STATE_ACTIVE,
			after, detectTimeout, "operator did not emit image_pull_failure as ACTIVE after injecting the bad image")
	}))

	s.Require().True(s.Run("image_pull_failure is reported RESOLVED after remediation", func() {
		after := s.applyDatadogAgent(nil) // Drops the image override.
		s.waitForIssueState(componenthealth.IssueImagePullFailure, healthplatform.IssueState_ISSUE_STATE_RESOLVED,
			after, resolveTimeout, "operator did not emit image_pull_failure as RESOLVED after remediation")
	}))

	s.Run("unschedulable is reported ACTIVE", func() {
		after := s.applyDatadogAgent(clusterAgentUnschedulableFault())
		s.waitForIssueState(componenthealth.IssueUnschedulable, healthplatform.IssueState_ISSUE_STATE_ACTIVE,
			after, detectTimeout, "operator did not emit component_unschedulable as ACTIVE after pinning to an unschedulable nodeSelector")
	})
}

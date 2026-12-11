// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package constants

// Fleet Automation managed-install labels. They live here — not in pkg/fleet —
// because both pkg/fleet and internal/controller/datadogagent need them, and
// pkg/fleet's integration tests import the controllers, so the controllers must
// not import pkg/fleet back.
const (
	// FleetManagedAgentInstallationStateLabel reports the lifecycle state of a
	// Fleet Automation managed install on a DatadogAgent.
	FleetManagedAgentInstallationStateLabel = "fleet.datadoghq.com/managed-agent-installation-state"
	// FleetManagedAgentInstallationStatePartial is stamped while Fleet is still
	// rolling the install out.
	FleetManagedAgentInstallationStatePartial = "partial"
	// FleetManagedAgentInstallationStateReady is stamped once the install is
	// fully materialized.
	FleetManagedAgentInstallationStateReady = "ready"
)

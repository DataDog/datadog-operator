// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2025-present Datadog, Inc.

package otelagentgateway

const (
	otelAgentVolumeName = "otel-agent-gateway-config-volume"
	otelConfigFileName  = "otel-gateway-config.yaml"
	// DefaultOTelAgentConf default otel agent gateway ConfigMap name
	defaultOTelAgentGatewayConf string = "otel-agent-gateway-config"
	// DDOtelCollectorGatewayService is the k8s Service fronting the gateway, which the
	// collector reports for the Fleet Automation gateway topology.
	DDOtelCollectorGatewayService = "DD_OTELCOLLECTOR_GATEWAY_SERVICE"
)

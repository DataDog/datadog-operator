// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2025-present Datadog, Inc.

package otelcollector

const (
	DDOtelCollectorCoreConfigEnabled          = "DD_OTELCOLLECTOR_ENABLED"
	DDOtelCollectorCoreConfigExtensionURL     = "DD_OTELCOLLECTOR_EXTENSION_URL"
	DDOtelCollectorCoreConfigExtensionTimeout = "DD_OTELCOLLECTOR_EXTENSION_TIMEOUT"
	DDOtelCollectorConverterFeatures          = "DD_OTELCOLLECTOR_CONVERTER_FEATURES"
	DDOtelCollectorGatewayDaemonSet           = "DD_OTELCOLLECTOR_GATEWAY_DAEMONSET"
	DDOtelCollectorInstallationMethod         = "DD_OTELCOLLECTOR_INSTALLATION_METHOD"
	DDOtelStandalone                          = "DD_OTEL_STANDALONE"
	// K8sNodeName is the node name of the otel-agent container, as the OpenTelemetry Helm charts provide it.
	K8sNodeName = "K8S_NODE_NAME"
)

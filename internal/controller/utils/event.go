// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package utils

import (
	"fmt"
)

// EventType enumerates the possible Kubernetes event types emitted by the controllers.
type EventType string

const (
	// CreationEvent should be used for resource creation events
	CreationEvent EventType = "Create"
	// UpdateEvent should be used for resource update events
	UpdateEvent EventType = "Update"
	// DeletionEvent should be used for resource deletion events
	DeletionEvent EventType = "Delete"
)

// EventInfo contains the required information
// to create Kubernetes events.
type EventInfo struct {
	objName      string
	objNamespace string
	objKind      string
	eventType    EventType
}

// BuildEventInfo creates a new EventInfo instance.
func BuildEventInfo(name, ns, kind string, eventType EventType) EventInfo {
	return EventInfo{
		objName:      name,
		objNamespace: ns,
		objKind:      kind,
		eventType:    eventType,
	}
}

// GetReason returns the event reason.
func (ei *EventInfo) GetReason() string {
	return fmt.Sprintf("%s %s", ei.eventType, ei.objKind)
}

// GetMessage returns the event message.
func (ei *EventInfo) GetMessage() string {
	return fmt.Sprintf("%s/%s", ei.objNamespace, ei.objName)
}

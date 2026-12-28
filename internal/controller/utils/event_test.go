// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package utils

import (
	"testing"
)

func Test_EventInfo_GetReason(t *testing.T) {
	type fields struct {
		objName      string
		objNamespace string
		objKind      string
		eventType    EventType
	}
	tests := []struct {
		name   string
		fields fields
		want   string
	}{
		{
			name: "DaemonSet creation",
			fields: fields{
				objName:      "foo",
				objNamespace: "bar",
				objKind:      "DaemonSet",
				eventType:    CreationEvent,
			},
			want: "Create DaemonSet",
		},
		{
			name: "Service deletion",
			fields: fields{
				objName:      "foo",
				objNamespace: "bar",
				objKind:      "Service",
				eventType:    DeletionEvent,
			},
			want: "Delete Service",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ei := &EventInfo{
				objName:      tt.fields.objName,
				objNamespace: tt.fields.objNamespace,
				objKind:      tt.fields.objKind,
				eventType:    tt.fields.eventType,
			}
			if got := ei.GetReason(); got != tt.want {
				t.Errorf("EventInfo.GetReason() = %v, want %v", got, tt.want)
			}
		})
	}
}

func Test_EventInfo_GetMessage(t *testing.T) {
	type fields struct {
		objName      string
		objNamespace string
		objKind      string
		eventType    EventType
	}
	tests := []struct {
		name   string
		fields fields
		want   string
	}{
		{
			name: "nominal case",
			fields: fields{
				objName:      "foo",
				objNamespace: "bar",
				objKind:      "DaemonSet",
				eventType:    CreationEvent,
			},
			want: "bar/foo",
		},
		{
			name: "empty namespace",
			fields: fields{
				objName:      "foo",
				objNamespace: "",
				objKind:      "ClusterRole",
				eventType:    CreationEvent,
			},
			want: "/foo",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ei := &EventInfo{
				objName:      tt.fields.objName,
				objNamespace: tt.fields.objNamespace,
				objKind:      tt.fields.objKind,
				eventType:    tt.fields.eventType,
			}
			if got := ei.GetMessage(); got != tt.want {
				t.Errorf("EventInfo.GetMessage() = %v, want %v", got, tt.want)
			}
		})
	}
}

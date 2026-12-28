// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed by Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package defaults

import (
	"testing"

	"github.com/google/go-cmp/cmp"
	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/utils/ptr"

	datadoghqv1alpha1 "github.com/DataDog/datadog-operator/api/datadoghq/v1alpha1"
)

func TestApply(t *testing.T) {
	tests := []struct {
		name    string
		cluster *datadoghqv1alpha1.DatadogBYOCCluster
		want    *datadoghqv1alpha1.DatadogBYOCClusterComponentsSpec
	}{
		{
			name: "defaults",
			cluster: &datadoghqv1alpha1.DatadogBYOCCluster{
				Spec: datadoghqv1alpha1.DatadogBYOCClusterSpec{
					Components: &datadoghqv1alpha1.DatadogBYOCClusterComponentsSpec{
						Metastore:         &datadoghqv1alpha1.DatadogBYOCClusterMetastoreComponentSpec{},
						ReadOnlyMetastore: &datadoghqv1alpha1.DatadogBYOCClusterMetastoreComponentSpec{},
						Indexer:           &datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec{},
						Searcher:          &datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec{},
						Pipelines:         []datadoghqv1alpha1.DatadogBYOCClusterPipelineSpec{{Name: "logs"}},
						ControlPlane:      &datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{},
						Compactor:         &datadoghqv1alpha1.DatadogBYOCClusterCompactorComponentSpec{},
						Janitor:           &datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{},
					},
				},
			},
			want: &datadoghqv1alpha1.DatadogBYOCClusterComponentsSpec{
				Metastore: &datadoghqv1alpha1.DatadogBYOCClusterMetastoreComponentSpec{
					DatadogBYOCClusterComponentSpec: datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{
						PodSecurityContext: &corev1.PodSecurityContext{FSGroup: ptr.To[int64](1005)},
						SecurityContext: &corev1.SecurityContext{
							RunAsNonRoot:           ptr.To(true),
							RunAsUser:              ptr.To[int64](1005),
							ReadOnlyRootFilesystem: ptr.To(true),
						},
						Replicas: ptr.To[int32](2),
						Resources: &corev1.ResourceRequirements{
							Limits: corev1.ResourceList{
								corev1.ResourceMemory: resource.MustParse("4Gi"),
							},
							Requests: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("2"),
								corev1.ResourceMemory: resource.MustParse("4Gi"),
							},
						},
					},
				},
				ReadOnlyMetastore: &datadoghqv1alpha1.DatadogBYOCClusterMetastoreComponentSpec{
					DatadogBYOCClusterComponentSpec: datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{
						PodSecurityContext: &corev1.PodSecurityContext{FSGroup: ptr.To[int64](1005)},
						SecurityContext: &corev1.SecurityContext{
							RunAsNonRoot:           ptr.To(true),
							RunAsUser:              ptr.To[int64](1005),
							ReadOnlyRootFilesystem: ptr.To(true),
						},
						Replicas: ptr.To[int32](2),
						Resources: &corev1.ResourceRequirements{
							Limits: corev1.ResourceList{
								corev1.ResourceMemory: resource.MustParse("4Gi"),
							},
							Requests: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("2"),
								corev1.ResourceMemory: resource.MustParse("4Gi"),
							},
						},
					},
				},
				Indexer: &datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec{
					DatadogBYOCClusterComponentSpec: datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{
						PodSecurityContext: &corev1.PodSecurityContext{FSGroup: ptr.To[int64](1005)},
						SecurityContext: &corev1.SecurityContext{
							RunAsNonRoot:           ptr.To(true),
							RunAsUser:              ptr.To[int64](1005),
							ReadOnlyRootFilesystem: ptr.To(true),
						},
						Replicas: ptr.To[int32](2),
						Resources: &corev1.ResourceRequirements{
							Limits: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("4"),
								corev1.ResourceMemory: resource.MustParse("16Gi"),
							},
							Requests: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("4"),
								corev1.ResourceMemory: resource.MustParse("16Gi"),
							},
						},
						TerminationGracePeriodSeconds: ptr.To[int64](300),
					},
					Storage: &datadoghqv1alpha1.DatadogBYOCClusterStorageSpec{
						VolumeClaimTemplate: &datadoghqv1alpha1.DatadogBYOCClusterEmbeddedPersistentVolumeClaim{
							Spec: corev1.PersistentVolumeClaimSpec{
								AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
								Resources: corev1.VolumeResourceRequirements{
									Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("30Gi")},
								},
							},
						},
					},
					PodManagementPolicy: ptr.To(appsv1.ParallelPodManagement),
				},
				Searcher: &datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec{
					DatadogBYOCClusterComponentSpec: datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{
						PodSecurityContext: &corev1.PodSecurityContext{FSGroup: ptr.To[int64](1005)},
						SecurityContext: &corev1.SecurityContext{
							RunAsNonRoot:           ptr.To(true),
							RunAsUser:              ptr.To[int64](1005),
							ReadOnlyRootFilesystem: ptr.To(true),
						},
						Replicas: ptr.To[int32](2),
						Resources: &corev1.ResourceRequirements{
							Limits: corev1.ResourceList{
								corev1.ResourceMemory: resource.MustParse("16Gi"),
							},
							Requests: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("4"),
								corev1.ResourceMemory: resource.MustParse("16Gi"),
							},
						},
					},
					Storage:             &datadoghqv1alpha1.DatadogBYOCClusterStorageSpec{EmptyDir: &corev1.EmptyDirVolumeSource{}},
					PodManagementPolicy: ptr.To(appsv1.ParallelPodManagement),
				},
				Pipelines: []datadoghqv1alpha1.DatadogBYOCClusterPipelineSpec{{
					Name: "logs",
					DatadogBYOCClusterPipelineComponentSpec: datadoghqv1alpha1.DatadogBYOCClusterPipelineComponentSpec{
						DatadogBYOCClusterStatefulComponentSpec: datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec{
							DatadogBYOCClusterComponentSpec: datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{
								Replicas: ptr.To[int32](2),
								Resources: &corev1.ResourceRequirements{
									Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("4Gi")},
									Requests: corev1.ResourceList{
										corev1.ResourceCPU:    resource.MustParse("2"),
										corev1.ResourceMemory: resource.MustParse("4Gi"),
									},
								},
								TerminationGracePeriodSeconds: ptr.To[int64](70),
							},
							Storage: &datadoghqv1alpha1.DatadogBYOCClusterStorageSpec{
								VolumeClaimTemplate: &datadoghqv1alpha1.DatadogBYOCClusterEmbeddedPersistentVolumeClaim{
									Spec: corev1.PersistentVolumeClaimSpec{
										AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
										Resources: corev1.VolumeResourceRequirements{
											Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("30Gi")},
										},
									},
								},
							},
						},
					},
				}},
				ControlPlane: &datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{
					PodSecurityContext: &corev1.PodSecurityContext{FSGroup: ptr.To[int64](1005)},
					SecurityContext: &corev1.SecurityContext{
						RunAsNonRoot:           ptr.To(true),
						RunAsUser:              ptr.To[int64](1005),
						ReadOnlyRootFilesystem: ptr.To(true),
					},
					Replicas: ptr.To[int32](1),
					Resources: &corev1.ResourceRequirements{
						Limits: corev1.ResourceList{
							corev1.ResourceMemory: resource.MustParse("4Gi"),
						},
						Requests: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("2"),
							corev1.ResourceMemory: resource.MustParse("4Gi"),
						},
					},
				},
				Compactor: &datadoghqv1alpha1.DatadogBYOCClusterCompactorComponentSpec{
					DatadogBYOCClusterComponentSpec: datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{
						PodSecurityContext: &corev1.PodSecurityContext{FSGroup: ptr.To[int64](1005)},
						SecurityContext: &corev1.SecurityContext{
							RunAsNonRoot:           ptr.To(true),
							RunAsUser:              ptr.To[int64](1005),
							ReadOnlyRootFilesystem: ptr.To(true),
						},
						Replicas:                      ptr.To[int32](1),
						TerminationGracePeriodSeconds: ptr.To[int64](300),
					},
				},
				Janitor: &datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{
					PodSecurityContext: &corev1.PodSecurityContext{FSGroup: ptr.To[int64](1005)},
					SecurityContext: &corev1.SecurityContext{
						RunAsNonRoot:           ptr.To(true),
						RunAsUser:              ptr.To[int64](1005),
						ReadOnlyRootFilesystem: ptr.To(true),
					},
					Replicas: ptr.To[int32](1),
					Resources: &corev1.ResourceRequirements{
						Limits: corev1.ResourceList{
							corev1.ResourceMemory: resource.MustParse("4Gi"),
						},
						Requests: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("2"),
							corev1.ResourceMemory: resource.MustParse("4Gi"),
						},
					},
				},
			},
		},
		{
			name: "preserves security contexts and omitted optional components",
			cluster: &datadoghqv1alpha1.DatadogBYOCCluster{
				Spec: datadoghqv1alpha1.DatadogBYOCClusterSpec{
					Components: &datadoghqv1alpha1.DatadogBYOCClusterComponentsSpec{
						Metastore: &datadoghqv1alpha1.DatadogBYOCClusterMetastoreComponentSpec{},
						Indexer:   &datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec{},
						Searcher:  &datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec{},
						Pipelines: []datadoghqv1alpha1.DatadogBYOCClusterPipelineSpec{{Name: "logs"}},
						ControlPlane: &datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{
							PodSecurityContext: &corev1.PodSecurityContext{
								SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
							},
							SecurityContext: &corev1.SecurityContext{AllowPrivilegeEscalation: ptr.To(false)},
						},
						Janitor: &datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{
							PodSecurityContext: &corev1.PodSecurityContext{},
							SecurityContext:    &corev1.SecurityContext{},
						},
					},
				},
			},
			want: &datadoghqv1alpha1.DatadogBYOCClusterComponentsSpec{
				Metastore: &datadoghqv1alpha1.DatadogBYOCClusterMetastoreComponentSpec{
					DatadogBYOCClusterComponentSpec: datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{
						PodSecurityContext: &corev1.PodSecurityContext{FSGroup: ptr.To[int64](1005)},
						SecurityContext: &corev1.SecurityContext{
							RunAsNonRoot:           ptr.To(true),
							RunAsUser:              ptr.To[int64](1005),
							ReadOnlyRootFilesystem: ptr.To(true),
						},
						Replicas: ptr.To[int32](2),
						Resources: &corev1.ResourceRequirements{
							Limits: corev1.ResourceList{
								corev1.ResourceMemory: resource.MustParse("4Gi"),
							},
							Requests: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("2"),
								corev1.ResourceMemory: resource.MustParse("4Gi"),
							},
						},
					},
				},
				Indexer: &datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec{
					DatadogBYOCClusterComponentSpec: datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{
						PodSecurityContext: &corev1.PodSecurityContext{FSGroup: ptr.To[int64](1005)},
						SecurityContext: &corev1.SecurityContext{
							RunAsNonRoot:           ptr.To(true),
							RunAsUser:              ptr.To[int64](1005),
							ReadOnlyRootFilesystem: ptr.To(true),
						},
						Replicas: ptr.To[int32](2),
						Resources: &corev1.ResourceRequirements{
							Limits: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("4"),
								corev1.ResourceMemory: resource.MustParse("16Gi"),
							},
							Requests: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("4"),
								corev1.ResourceMemory: resource.MustParse("16Gi"),
							},
						},
						TerminationGracePeriodSeconds: ptr.To[int64](300),
					},
					Storage: &datadoghqv1alpha1.DatadogBYOCClusterStorageSpec{
						VolumeClaimTemplate: &datadoghqv1alpha1.DatadogBYOCClusterEmbeddedPersistentVolumeClaim{
							Spec: corev1.PersistentVolumeClaimSpec{
								AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
								Resources: corev1.VolumeResourceRequirements{
									Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("30Gi")},
								},
							},
						},
					},
					PodManagementPolicy: ptr.To(appsv1.ParallelPodManagement),
				},
				Searcher: &datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec{
					DatadogBYOCClusterComponentSpec: datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{
						PodSecurityContext: &corev1.PodSecurityContext{FSGroup: ptr.To[int64](1005)},
						SecurityContext: &corev1.SecurityContext{
							RunAsNonRoot:           ptr.To(true),
							RunAsUser:              ptr.To[int64](1005),
							ReadOnlyRootFilesystem: ptr.To(true),
						},
						Replicas: ptr.To[int32](2),
						Resources: &corev1.ResourceRequirements{
							Limits: corev1.ResourceList{
								corev1.ResourceMemory: resource.MustParse("16Gi"),
							},
							Requests: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("4"),
								corev1.ResourceMemory: resource.MustParse("16Gi"),
							},
						},
					},
					Storage:             &datadoghqv1alpha1.DatadogBYOCClusterStorageSpec{EmptyDir: &corev1.EmptyDirVolumeSource{}},
					PodManagementPolicy: ptr.To(appsv1.ParallelPodManagement),
				},
				Pipelines: []datadoghqv1alpha1.DatadogBYOCClusterPipelineSpec{{
					Name: "logs",
					DatadogBYOCClusterPipelineComponentSpec: datadoghqv1alpha1.DatadogBYOCClusterPipelineComponentSpec{
						DatadogBYOCClusterStatefulComponentSpec: datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec{
							DatadogBYOCClusterComponentSpec: datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{
								Replicas: ptr.To[int32](2),
								Resources: &corev1.ResourceRequirements{
									Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("4Gi")},
									Requests: corev1.ResourceList{
										corev1.ResourceCPU:    resource.MustParse("2"),
										corev1.ResourceMemory: resource.MustParse("4Gi"),
									},
								},
								TerminationGracePeriodSeconds: ptr.To[int64](70),
							},
							Storage: &datadoghqv1alpha1.DatadogBYOCClusterStorageSpec{
								VolumeClaimTemplate: &datadoghqv1alpha1.DatadogBYOCClusterEmbeddedPersistentVolumeClaim{
									Spec: corev1.PersistentVolumeClaimSpec{
										AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
										Resources: corev1.VolumeResourceRequirements{
											Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("30Gi")},
										},
									},
								},
							},
						},
					},
				}},
				ControlPlane: &datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{
					PodSecurityContext: &corev1.PodSecurityContext{
						SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
					},
					SecurityContext: &corev1.SecurityContext{AllowPrivilegeEscalation: ptr.To(false)},
					Replicas:        ptr.To[int32](1),
					Resources: &corev1.ResourceRequirements{
						Limits: corev1.ResourceList{
							corev1.ResourceMemory: resource.MustParse("4Gi"),
						},
						Requests: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("2"),
							corev1.ResourceMemory: resource.MustParse("4Gi"),
						},
					},
				},
				Janitor: &datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{
					PodSecurityContext: &corev1.PodSecurityContext{},
					SecurityContext:    &corev1.SecurityContext{},
					Replicas:           ptr.To[int32](1),
					Resources: &corev1.ResourceRequirements{
						Limits: corev1.ResourceList{
							corev1.ResourceMemory: resource.MustParse("4Gi"),
						},
						Requests: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("2"),
							corev1.ResourceMemory: resource.MustParse("4Gi"),
						},
					},
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			original := tt.cluster.DeepCopy()
			got := Apply(tt.cluster)
			if diff := cmp.Diff(tt.want, got.Spec.Components); diff != "" {
				t.Errorf("Apply() components mismatch (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(original, tt.cluster); diff != "" {
				t.Errorf("Apply() modified its input (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(got, Apply(got)); diff != "" {
				t.Errorf("Apply() is not idempotent (-want +got):\n%s", diff)
			}
		})
	}
}

func TestApplyPipelineDefaults(t *testing.T) {
	custom := &datadoghqv1alpha1.DatadogBYOCClusterPipelineComponentSpec{
		DatadogBYOCClusterStatefulComponentSpec: datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec{
			DatadogBYOCClusterComponentSpec: datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{
				Replicas:                      ptr.To[int32](4),
				Resources:                     &corev1.ResourceRequirements{},
				TerminationGracePeriodSeconds: ptr.To[int64](120),
			},
			Storage: &datadoghqv1alpha1.DatadogBYOCClusterStorageSpec{EmptyDir: &corev1.EmptyDirVolumeSource{}},
		},
		PipelineID: ptr.To("existing-pipeline"),
	}
	tests := []struct {
		name     string
		pipeline *datadoghqv1alpha1.DatadogBYOCClusterPipelineComponentSpec
		want     *datadoghqv1alpha1.DatadogBYOCClusterPipelineComponentSpec
	}{
		{
			name:     "defaults",
			pipeline: &datadoghqv1alpha1.DatadogBYOCClusterPipelineComponentSpec{},
			want: &datadoghqv1alpha1.DatadogBYOCClusterPipelineComponentSpec{
				DatadogBYOCClusterStatefulComponentSpec: datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec{
					DatadogBYOCClusterComponentSpec: datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{
						Replicas:                      ptr.To[int32](2),
						Resources:                     pipelineResources(),
						TerminationGracePeriodSeconds: ptr.To[int64](70),
					},
					Storage: &datadoghqv1alpha1.DatadogBYOCClusterStorageSpec{
						VolumeClaimTemplate: &datadoghqv1alpha1.DatadogBYOCClusterEmbeddedPersistentVolumeClaim{
							Spec: corev1.PersistentVolumeClaimSpec{
								AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
								Resources: corev1.VolumeResourceRequirements{
									Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("30Gi")},
								},
							},
						},
					},
				},
			},
		},
		{
			name:     "preserves custom values",
			pipeline: custom.DeepCopy(),
			want:     custom.DeepCopy(),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			applyPipelineDefaults(tt.pipeline)
			if diff := cmp.Diff(tt.want, tt.pipeline); diff != "" {
				t.Errorf("applyPipelineDefaults() mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestApplyIndexerDefaults(t *testing.T) {
	tests := []struct {
		name    string
		indexer *datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec
		want    *datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec
	}{
		{
			name:    "defaults",
			indexer: &datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec{},
			want: &datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec{
				DatadogBYOCClusterComponentSpec: datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{
					PodSecurityContext: &corev1.PodSecurityContext{FSGroup: ptr.To[int64](1005)},
					SecurityContext: &corev1.SecurityContext{
						RunAsNonRoot:           ptr.To(true),
						RunAsUser:              ptr.To[int64](1005),
						ReadOnlyRootFilesystem: ptr.To(true),
					},
					Replicas: ptr.To[int32](2),
					Resources: &corev1.ResourceRequirements{
						Limits: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("4"),
							corev1.ResourceMemory: resource.MustParse("16Gi"),
						},
						Requests: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("4"),
							corev1.ResourceMemory: resource.MustParse("16Gi"),
						},
					},
					TerminationGracePeriodSeconds: ptr.To[int64](300),
				},
				Storage: &datadoghqv1alpha1.DatadogBYOCClusterStorageSpec{
					VolumeClaimTemplate: &datadoghqv1alpha1.DatadogBYOCClusterEmbeddedPersistentVolumeClaim{
						Spec: corev1.PersistentVolumeClaimSpec{
							AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
							Resources: corev1.VolumeResourceRequirements{
								Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("30Gi")},
							},
						},
					},
				},
				PodManagementPolicy: ptr.To(appsv1.ParallelPodManagement),
			},
		},
		{
			name: "preserves custom values",
			indexer: &datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec{
				DatadogBYOCClusterComponentSpec: datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{
					Replicas:                      ptr.To[int32](4),
					Resources:                     &corev1.ResourceRequirements{},
					TerminationGracePeriodSeconds: ptr.To[int64](600),
				},
				Storage: &datadoghqv1alpha1.DatadogBYOCClusterStorageSpec{
					VolumeClaimTemplate: &datadoghqv1alpha1.DatadogBYOCClusterEmbeddedPersistentVolumeClaim{
						Metadata: datadoghqv1alpha1.DatadogBYOCClusterEmbeddedObjectMetadata{
							Annotations: map[string]string{"example.com/storage": "custom"},
						},
						Spec: corev1.PersistentVolumeClaimSpec{
							AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteMany},
							Resources: corev1.VolumeResourceRequirements{
								Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("500Gi")},
							},
						},
					},
				},
				PodManagementPolicy: ptr.To(appsv1.OrderedReadyPodManagement),
			},
			want: &datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec{
				DatadogBYOCClusterComponentSpec: datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{
					PodSecurityContext: &corev1.PodSecurityContext{FSGroup: ptr.To[int64](1005)},
					SecurityContext: &corev1.SecurityContext{
						RunAsNonRoot:           ptr.To(true),
						RunAsUser:              ptr.To[int64](1005),
						ReadOnlyRootFilesystem: ptr.To(true),
					},
					Replicas:                      ptr.To[int32](4),
					Resources:                     &corev1.ResourceRequirements{},
					TerminationGracePeriodSeconds: ptr.To[int64](600),
				},
				Storage: &datadoghqv1alpha1.DatadogBYOCClusterStorageSpec{
					VolumeClaimTemplate: &datadoghqv1alpha1.DatadogBYOCClusterEmbeddedPersistentVolumeClaim{
						Metadata: datadoghqv1alpha1.DatadogBYOCClusterEmbeddedObjectMetadata{
							Annotations: map[string]string{"example.com/storage": "custom"},
						},
						Spec: corev1.PersistentVolumeClaimSpec{
							AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteMany},
							Resources: corev1.VolumeResourceRequirements{
								Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("500Gi")},
							},
						},
					},
				},
				PodManagementPolicy: ptr.To(appsv1.OrderedReadyPodManagement),
			},
		},
		{
			name: "empty dir",
			indexer: &datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec{
				Storage: &datadoghqv1alpha1.DatadogBYOCClusterStorageSpec{EmptyDir: &corev1.EmptyDirVolumeSource{}},
			},
			want: &datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec{
				DatadogBYOCClusterComponentSpec: datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{
					PodSecurityContext: &corev1.PodSecurityContext{FSGroup: ptr.To[int64](1005)},
					SecurityContext: &corev1.SecurityContext{
						RunAsNonRoot:           ptr.To(true),
						RunAsUser:              ptr.To[int64](1005),
						ReadOnlyRootFilesystem: ptr.To(true),
					},
					Replicas: ptr.To[int32](2),
					Resources: &corev1.ResourceRequirements{
						Limits: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("4"),
							corev1.ResourceMemory: resource.MustParse("16Gi"),
						},
						Requests: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("4"),
							corev1.ResourceMemory: resource.MustParse("16Gi"),
						},
					},
					TerminationGracePeriodSeconds: ptr.To[int64](300),
				},
				Storage:             &datadoghqv1alpha1.DatadogBYOCClusterStorageSpec{EmptyDir: &corev1.EmptyDirVolumeSource{}},
				PodManagementPolicy: ptr.To(appsv1.ParallelPodManagement),
			},
		},
	}

	autoscaling := tests[0]
	autoscaling.name = "autoscaling"
	autoscaling.indexer = &datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec{
		Autoscaling: &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{},
	}
	autoscaling.want = tests[0].want.DeepCopy()
	autoscaling.want.Autoscaling = &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{
		MinReplicas: ptr.To[int32](2),
		MaxReplicas: ptr.To[int32](10),
		Metrics: []autoscalingv2.MetricSpec{{
			Type: autoscalingv2.ResourceMetricSourceType,
			Resource: &autoscalingv2.ResourceMetricSource{
				Name: corev1.ResourceCPU,
				Target: autoscalingv2.MetricTarget{
					Type:               autoscalingv2.UtilizationMetricType,
					AverageUtilization: ptr.To[int32](70),
				},
			},
		}},
		Behavior: wantIndexerBehavior(),
	}
	tests = append(tests, autoscaling)

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			applyIndexerDefaults(tt.indexer)
			if diff := cmp.Diff(tt.want, tt.indexer); diff != "" {
				t.Errorf("applyIndexerDefaults() mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestApplySearcherDefaults(t *testing.T) {
	tests := []struct {
		name     string
		searcher *datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec
		want     *datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec
	}{
		{
			name:     "defaults",
			searcher: &datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec{},
			want: &datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec{
				DatadogBYOCClusterComponentSpec: datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{
					PodSecurityContext: &corev1.PodSecurityContext{FSGroup: ptr.To[int64](1005)},
					SecurityContext: &corev1.SecurityContext{
						RunAsNonRoot:           ptr.To(true),
						RunAsUser:              ptr.To[int64](1005),
						ReadOnlyRootFilesystem: ptr.To(true),
					},
					Replicas: ptr.To[int32](2),
					Resources: &corev1.ResourceRequirements{
						Limits: corev1.ResourceList{
							corev1.ResourceMemory: resource.MustParse("16Gi"),
						},
						Requests: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("4"),
							corev1.ResourceMemory: resource.MustParse("16Gi"),
						},
					},
				},
				Storage: &datadoghqv1alpha1.DatadogBYOCClusterStorageSpec{
					EmptyDir: &corev1.EmptyDirVolumeSource{},
				},
				PodManagementPolicy: ptr.To(appsv1.ParallelPodManagement),
			},
		},
		{
			name: "preserves volume claim template",
			searcher: &datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec{
				Storage: &datadoghqv1alpha1.DatadogBYOCClusterStorageSpec{
					VolumeClaimTemplate: &datadoghqv1alpha1.DatadogBYOCClusterEmbeddedPersistentVolumeClaim{},
				},
			},
			want: &datadoghqv1alpha1.DatadogBYOCClusterStatefulComponentSpec{
				DatadogBYOCClusterComponentSpec: datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{
					PodSecurityContext: &corev1.PodSecurityContext{FSGroup: ptr.To[int64](1005)},
					SecurityContext: &corev1.SecurityContext{
						RunAsNonRoot:           ptr.To(true),
						RunAsUser:              ptr.To[int64](1005),
						ReadOnlyRootFilesystem: ptr.To(true),
					},
					Replicas: ptr.To[int32](2),
					Resources: &corev1.ResourceRequirements{
						Limits: corev1.ResourceList{
							corev1.ResourceMemory: resource.MustParse("16Gi"),
						},
						Requests: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("4"),
							corev1.ResourceMemory: resource.MustParse("16Gi"),
						},
					},
				},
				Storage: &datadoghqv1alpha1.DatadogBYOCClusterStorageSpec{
					VolumeClaimTemplate: &datadoghqv1alpha1.DatadogBYOCClusterEmbeddedPersistentVolumeClaim{},
				},
				PodManagementPolicy: ptr.To(appsv1.ParallelPodManagement),
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			applySearcherDefaults(tt.searcher)
			if diff := cmp.Diff(tt.want, tt.searcher); diff != "" {
				t.Errorf("applySearcherDefaults() mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestApplyComponentDefaults(t *testing.T) {
	customResources := &corev1.ResourceRequirements{
		Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("8")},
	}
	tests := []struct {
		name             string
		component        *datadoghqv1alpha1.DatadogBYOCClusterComponentSpec
		defaultReplicas  int32
		defaultResources *corev1.ResourceRequirements
		want             *datadoghqv1alpha1.DatadogBYOCClusterComponentSpec
	}{
		{
			name:             "defaults",
			component:        &datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{},
			defaultReplicas:  2,
			defaultResources: deploymentResources(),
			want: &datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{
				Replicas:  ptr.To[int32](2),
				Resources: deploymentResources(),
			},
		},
		{
			name: "preserves custom values",
			component: &datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{
				Replicas:  ptr.To[int32](3),
				Resources: customResources.DeepCopy(),
			},
			defaultReplicas:  2,
			defaultResources: deploymentResources(),
			want: &datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{
				Replicas:  ptr.To[int32](3),
				Resources: customResources.DeepCopy(),
			},
		},
		{
			name:            "no resource default",
			component:       &datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{},
			defaultReplicas: 1,
			want:            &datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{Replicas: ptr.To[int32](1)},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			applyComponentDefaults(tt.component, tt.defaultReplicas, tt.defaultResources)
			if diff := cmp.Diff(tt.want, tt.component); diff != "" {
				t.Errorf("applyComponentDefaults() mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestApplyCompactorDefaults(t *testing.T) {
	tests := []struct {
		name      string
		compactor *datadoghqv1alpha1.DatadogBYOCClusterCompactorComponentSpec
		want      *datadoghqv1alpha1.DatadogBYOCClusterCompactorComponentSpec
	}{
		{
			name:      "defaults",
			compactor: &datadoghqv1alpha1.DatadogBYOCClusterCompactorComponentSpec{},
			want: &datadoghqv1alpha1.DatadogBYOCClusterCompactorComponentSpec{
				DatadogBYOCClusterComponentSpec: datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{
					PodSecurityContext: &corev1.PodSecurityContext{FSGroup: ptr.To[int64](1005)},
					SecurityContext: &corev1.SecurityContext{
						RunAsNonRoot:           ptr.To(true),
						RunAsUser:              ptr.To[int64](1005),
						ReadOnlyRootFilesystem: ptr.To(true),
					},
					Replicas:                      ptr.To[int32](1),
					TerminationGracePeriodSeconds: ptr.To[int64](300),
				},
			},
		},
		{
			name: "preserves custom values",
			compactor: &datadoghqv1alpha1.DatadogBYOCClusterCompactorComponentSpec{
				DatadogBYOCClusterComponentSpec: datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{
					Replicas:                      ptr.To[int32](3),
					TerminationGracePeriodSeconds: ptr.To[int64](120),
				},
			},
			want: &datadoghqv1alpha1.DatadogBYOCClusterCompactorComponentSpec{
				DatadogBYOCClusterComponentSpec: datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{
					PodSecurityContext: &corev1.PodSecurityContext{FSGroup: ptr.To[int64](1005)},
					SecurityContext: &corev1.SecurityContext{
						RunAsNonRoot:           ptr.To(true),
						RunAsUser:              ptr.To[int64](1005),
						ReadOnlyRootFilesystem: ptr.To(true),
					},
					Replicas:                      ptr.To[int32](3),
					TerminationGracePeriodSeconds: ptr.To[int64](120),
				},
			},
		},
		{
			name: "autoscaling",
			compactor: &datadoghqv1alpha1.DatadogBYOCClusterCompactorComponentSpec{
				Autoscaling: &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{},
			},
			want: &datadoghqv1alpha1.DatadogBYOCClusterCompactorComponentSpec{
				DatadogBYOCClusterComponentSpec: datadoghqv1alpha1.DatadogBYOCClusterComponentSpec{
					PodSecurityContext: &corev1.PodSecurityContext{FSGroup: ptr.To[int64](1005)},
					SecurityContext: &corev1.SecurityContext{
						RunAsNonRoot:           ptr.To(true),
						RunAsUser:              ptr.To[int64](1005),
						ReadOnlyRootFilesystem: ptr.To(true),
					},
					Replicas:                      ptr.To[int32](1),
					TerminationGracePeriodSeconds: ptr.To[int64](300),
				},
				Autoscaling: &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{
					MinReplicas: ptr.To[int32](1),
					MaxReplicas: ptr.To[int32](10),
					Metrics: []autoscalingv2.MetricSpec{{
						Type: autoscalingv2.ResourceMetricSourceType,
						Resource: &autoscalingv2.ResourceMetricSource{
							Name: corev1.ResourceCPU,
							Target: autoscalingv2.MetricTarget{
								Type:               autoscalingv2.UtilizationMetricType,
								AverageUtilization: ptr.To[int32](75),
							},
						},
					}},
					Behavior: wantCompactorBehavior(),
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			applyCompactorDefaults(tt.compactor)
			if diff := cmp.Diff(tt.want, tt.compactor); diff != "" {
				t.Errorf("applyCompactorDefaults() mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestApplyAutoscalingDefaults(t *testing.T) {
	custom := &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{
		MinReplicas: ptr.To[int32](3),
		MaxReplicas: ptr.To[int32](20),
		Metrics:     []autoscalingv2.MetricSpec{{Type: autoscalingv2.ExternalMetricSourceType}},
		Behavior:    &autoscalingv2.HorizontalPodAutoscalerBehavior{},
	}
	tests := []struct {
		name               string
		autoscaling        *datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec
		minReplicas        int32
		averageUtilization int32
		behavior           *autoscalingv2.HorizontalPodAutoscalerBehavior
		want               *datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec
	}{
		{
			name:               "defaults",
			autoscaling:        &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{},
			minReplicas:        2,
			averageUtilization: 70,
			behavior:           stabilizationBehavior(0, 300),
			want: &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{
				MinReplicas: ptr.To[int32](2),
				MaxReplicas: ptr.To[int32](10),
				Metrics: []autoscalingv2.MetricSpec{{
					Type: autoscalingv2.ResourceMetricSourceType,
					Resource: &autoscalingv2.ResourceMetricSource{
						Name: corev1.ResourceCPU,
						Target: autoscalingv2.MetricTarget{
							Type:               autoscalingv2.UtilizationMetricType,
							AverageUtilization: ptr.To[int32](70),
						},
					},
				}},
				Behavior: &autoscalingv2.HorizontalPodAutoscalerBehavior{
					ScaleUp:   &autoscalingv2.HPAScalingRules{StabilizationWindowSeconds: ptr.To[int32](0)},
					ScaleDown: &autoscalingv2.HPAScalingRules{StabilizationWindowSeconds: ptr.To[int32](300)},
				},
			},
		},
		{
			name: "minimum above default maximum",
			autoscaling: &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{
				MinReplicas: ptr.To[int32](20),
			},
			minReplicas:        2,
			averageUtilization: 70,
			behavior:           stabilizationBehavior(0, 300),
			want: &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{
				MinReplicas: ptr.To[int32](20),
				MaxReplicas: ptr.To[int32](20),
				Metrics: []autoscalingv2.MetricSpec{{
					Type: autoscalingv2.ResourceMetricSourceType,
					Resource: &autoscalingv2.ResourceMetricSource{
						Name: corev1.ResourceCPU,
						Target: autoscalingv2.MetricTarget{
							Type:               autoscalingv2.UtilizationMetricType,
							AverageUtilization: ptr.To[int32](70),
						},
					},
				}},
				Behavior: &autoscalingv2.HorizontalPodAutoscalerBehavior{
					ScaleUp:   &autoscalingv2.HPAScalingRules{StabilizationWindowSeconds: ptr.To[int32](0)},
					ScaleDown: &autoscalingv2.HPAScalingRules{StabilizationWindowSeconds: ptr.To[int32](300)},
				},
			},
		},
		{
			name: "maximum below default minimum",
			autoscaling: &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{
				MaxReplicas: ptr.To[int32](1),
			},
			minReplicas:        2,
			averageUtilization: 70,
			behavior:           stabilizationBehavior(0, 300),
			want: &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{
				MinReplicas: ptr.To[int32](1),
				MaxReplicas: ptr.To[int32](1),
				Metrics: []autoscalingv2.MetricSpec{{
					Type: autoscalingv2.ResourceMetricSourceType,
					Resource: &autoscalingv2.ResourceMetricSource{
						Name: corev1.ResourceCPU,
						Target: autoscalingv2.MetricTarget{
							Type:               autoscalingv2.UtilizationMetricType,
							AverageUtilization: ptr.To[int32](70),
						},
					},
				}},
				Behavior: &autoscalingv2.HorizontalPodAutoscalerBehavior{
					ScaleUp:   &autoscalingv2.HPAScalingRules{StabilizationWindowSeconds: ptr.To[int32](0)},
					ScaleDown: &autoscalingv2.HPAScalingRules{StabilizationWindowSeconds: ptr.To[int32](300)},
				},
			},
		},
		{
			name: "minimum within default bounds",
			autoscaling: &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{
				MinReplicas: ptr.To[int32](3),
			},
			minReplicas:        2,
			averageUtilization: 70,
			behavior:           stabilizationBehavior(0, 300),
			want: &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{
				MinReplicas: ptr.To[int32](3),
				MaxReplicas: ptr.To[int32](10),
				Metrics: []autoscalingv2.MetricSpec{{
					Type: autoscalingv2.ResourceMetricSourceType,
					Resource: &autoscalingv2.ResourceMetricSource{
						Name: corev1.ResourceCPU,
						Target: autoscalingv2.MetricTarget{
							Type:               autoscalingv2.UtilizationMetricType,
							AverageUtilization: ptr.To[int32](70),
						},
					},
				}},
				Behavior: &autoscalingv2.HorizontalPodAutoscalerBehavior{
					ScaleUp:   &autoscalingv2.HPAScalingRules{StabilizationWindowSeconds: ptr.To[int32](0)},
					ScaleDown: &autoscalingv2.HPAScalingRules{StabilizationWindowSeconds: ptr.To[int32](300)},
				},
			},
		},
		{
			name: "maximum within default bounds",
			autoscaling: &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{
				MaxReplicas: ptr.To[int32](5),
			},
			minReplicas:        2,
			averageUtilization: 70,
			behavior:           stabilizationBehavior(0, 300),
			want: &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{
				MinReplicas: ptr.To[int32](2),
				MaxReplicas: ptr.To[int32](5),
				Metrics: []autoscalingv2.MetricSpec{{
					Type: autoscalingv2.ResourceMetricSourceType,
					Resource: &autoscalingv2.ResourceMetricSource{
						Name: corev1.ResourceCPU,
						Target: autoscalingv2.MetricTarget{
							Type:               autoscalingv2.UtilizationMetricType,
							AverageUtilization: ptr.To[int32](70),
						},
					},
				}},
				Behavior: &autoscalingv2.HorizontalPodAutoscalerBehavior{
					ScaleUp:   &autoscalingv2.HPAScalingRules{StabilizationWindowSeconds: ptr.To[int32](0)},
					ScaleDown: &autoscalingv2.HPAScalingRules{StabilizationWindowSeconds: ptr.To[int32](300)},
				},
			},
		},
		{
			name:               "scaling policies",
			autoscaling:        &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{},
			minReplicas:        2,
			averageUtilization: 70,
			behavior:           indexerAutoscalingBehavior(),
			want: &datadoghqv1alpha1.DatadogBYOCClusterAutoscalingSpec{
				MinReplicas: ptr.To[int32](2),
				MaxReplicas: ptr.To[int32](10),
				Metrics: []autoscalingv2.MetricSpec{{
					Type: autoscalingv2.ResourceMetricSourceType,
					Resource: &autoscalingv2.ResourceMetricSource{
						Name: corev1.ResourceCPU,
						Target: autoscalingv2.MetricTarget{
							Type:               autoscalingv2.UtilizationMetricType,
							AverageUtilization: ptr.To[int32](70),
						},
					},
				}},
				Behavior: wantIndexerBehavior(),
			},
		},
		{
			name:               "preserves custom values",
			autoscaling:        custom.DeepCopy(),
			minReplicas:        2,
			averageUtilization: 70,
			behavior:           stabilizationBehavior(0, 300),
			want:               custom.DeepCopy(),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			applyAutoscalingDefaults(tt.autoscaling, tt.minReplicas, tt.averageUtilization, tt.behavior)
			if diff := cmp.Diff(tt.want, tt.autoscaling); diff != "" {
				t.Errorf("applyAutoscalingDefaults() mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// wantIndexerBehavior returns the indexer autoscaling behavior of the CloudPrem Helm chart values.
func wantIndexerBehavior() *autoscalingv2.HorizontalPodAutoscalerBehavior {
	return &autoscalingv2.HorizontalPodAutoscalerBehavior{
		ScaleUp: &autoscalingv2.HPAScalingRules{
			StabilizationWindowSeconds: ptr.To[int32](0),
			Tolerance:                  ptr.To(resource.MustParse("0")),
			SelectPolicy:               ptr.To(autoscalingv2.MaxChangePolicySelect),
			Policies: []autoscalingv2.HPAScalingPolicy{
				{Type: autoscalingv2.PercentScalingPolicy, Value: 50, PeriodSeconds: 30},
				{Type: autoscalingv2.PodsScalingPolicy, Value: 4, PeriodSeconds: 30},
			},
		},
		ScaleDown: &autoscalingv2.HPAScalingRules{
			StabilizationWindowSeconds: ptr.To[int32](300),
			Tolerance:                  ptr.To(resource.MustParse("100m")),
			SelectPolicy:               ptr.To(autoscalingv2.MaxChangePolicySelect),
			Policies: []autoscalingv2.HPAScalingPolicy{
				{Type: autoscalingv2.PercentScalingPolicy, Value: 25, PeriodSeconds: 60},
				{Type: autoscalingv2.PodsScalingPolicy, Value: 3, PeriodSeconds: 60},
			},
		},
	}
}

// wantCompactorBehavior returns the compactor autoscaling behavior of the CloudPrem Helm chart values.
func wantCompactorBehavior() *autoscalingv2.HorizontalPodAutoscalerBehavior {
	return &autoscalingv2.HorizontalPodAutoscalerBehavior{
		ScaleUp: &autoscalingv2.HPAScalingRules{
			StabilizationWindowSeconds: ptr.To[int32](0),
			Tolerance:                  ptr.To(resource.MustParse("0")),
			SelectPolicy:               ptr.To(autoscalingv2.MaxChangePolicySelect),
			Policies:                   []autoscalingv2.HPAScalingPolicy{{Type: autoscalingv2.PercentScalingPolicy, Value: 100, PeriodSeconds: 15}},
		},
		ScaleDown: &autoscalingv2.HPAScalingRules{
			StabilizationWindowSeconds: ptr.To[int32](300),
			SelectPolicy:               ptr.To(autoscalingv2.MaxChangePolicySelect),
			Policies:                   []autoscalingv2.HPAScalingPolicy{{Type: autoscalingv2.PercentScalingPolicy, Value: 100, PeriodSeconds: 15}},
		},
	}
}

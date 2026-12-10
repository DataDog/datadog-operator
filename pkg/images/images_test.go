// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package images

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	corev1 "k8s.io/api/core/v1"

	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
)

func TestGetLatestAgentImage(t *testing.T) {
	tests := []struct {
		name string
		want string
	}{
		{
			name: "default registry",
			want: fmt.Sprintf("%s/agent:%s", DatadogContainerRegistry, AgentLatestVersion),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := GetLatestAgentImage(); got != tt.want {
				t.Errorf("GetLatestAgentImage() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestGetLatestWindowsAgentImage(t *testing.T) {
	got := GetLatestWindowsAgentImage()
	// Must use the default registry (consistent with other sibling functions).
	if !strings.HasPrefix(got, DefaultImageRegistry+"/") {
		t.Errorf("GetLatestWindowsAgentImage() registry = %q, want prefix %q", got, DefaultImageRegistry+"/")
	}
	// Must carry the -servercore suffix.
	if !strings.HasSuffix(got, WindowsServerCoreTagSuffix) {
		t.Errorf("GetLatestWindowsAgentImage() = %q, want suffix %q", got, WindowsServerCoreTagSuffix)
	}
	// Must embed the current agent version.
	if !strings.Contains(got, AgentLatestVersion) {
		t.Errorf("GetLatestWindowsAgentImage() = %q, want version %q", got, AgentLatestVersion)
	}
	want := fmt.Sprintf("%s/agent:%s%s", DefaultImageRegistry, AgentLatestVersion, WindowsServerCoreTagSuffix)
	if got != want {
		t.Errorf("GetLatestWindowsAgentImage() = %q, want %q", got, want)
	}
}

func TestGetLatestHostProfilerImage(t *testing.T) {
	want := fmt.Sprintf("%s/ddot-ebpf:%s", DatadogContainerRegistry, HostProfilerLatestVersion)
	if got := GetLatestHostProfilerImage(); got != want {
		t.Errorf("GetLatestHostProfilerImage() = %v, want %v", got, want)
	}
}

func TestHostProfilerImageFIPSVersionError(t *testing.T) {
	// Mirrors the global useFIPSAgent rewrite applied to every container image.
	fipsImage := FromString(GetLatestHostProfilerImage()).WithFIPS(true)
	if err := fipsImage.FIPSVersionError(); err == nil {
		t.Errorf("FIPSVersionError() = nil for %s, want an error", fipsImage.ToString())
	}
	if err := FromString(GetLatestHostProfilerImage()).FIPSVersionError(); err != nil {
		t.Errorf("FIPSVersionError() = %v for non-FIPS host profiler image, want nil", err)
	}
}

func TestGetLatestClusterAgentImage(t *testing.T) {
	tests := []struct {
		name string
		want string
	}{
		{
			name: "default registry",
			want: fmt.Sprintf("%s/cluster-agent:%s", DatadogContainerRegistry, ClusterAgentLatestVersion),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := GetLatestClusterAgentImage(); got != tt.want {
				t.Errorf("GetLatestClusterAgentImage() = %v, want %v", got, tt.want)
			}
		})
	}
}

func Test_newImage(t *testing.T) {
	type args struct {
		registry string
		name     string
		tag      string
		isJMX    bool
		isFIPS   bool
		isFull   bool
	}
	tests := []struct {
		name string
		args args
		want *Image
	}{
		{
			name: "default",
			args: args{
				name: "foo",
				tag:  "bar",
			},
			want: &Image{
				registry: "gcr.io/datadoghq",
				name:     "foo",
				tag:      "bar",
			},
		},
		{
			name: "jmx option",
			args: args{
				name:  "foo",
				tag:   "bar",
				isJMX: true,
			},
			want: &Image{
				registry: "gcr.io/datadoghq",
				name:     "foo",
				tag:      "bar",
				isJMX:    true,
			},
		},
		{
			name: "fips suffix",
			args: args{
				name:   "foo",
				tag:    "bar",
				isFIPS: true,
			},
			want: &Image{
				registry: "gcr.io/datadoghq",
				name:     "foo",
				tag:      "bar",
				isFIPS:   true,
			},
		},
		{
			name: "jmx and fips suffix",
			args: args{
				name:   "foo",
				tag:    "bar",
				isJMX:  true,
				isFIPS: true,
			},
			want: &Image{
				registry: "gcr.io/datadoghq",
				name:     "foo",
				tag:      "bar",
				isJMX:    true,
				isFIPS:   true,
			},
		},
		{
			name: "full suffix",
			args: args{
				name:   "foo",
				tag:    "bar",
				isJMX:  false,
				isFIPS: false,
				isFull: true,
			},
			want: &Image{
				registry: "gcr.io/datadoghq",
				name:     "foo",
				tag:      "bar",
				isJMX:    false,
				isFIPS:   false,
				isFull:   true,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := newImage("gcr.io/datadoghq", tt.args.name, tt.args.tag, tt.args.isJMX, tt.args.isFIPS, tt.args.isFull); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("newImage() = %v, want %v", got, tt.want)
			}
		})
	}
}

func Test_imageNameContainsTag(t *testing.T) {
	cases := map[string]bool{
		"foo:bar":             true,
		"foo/bar:baz":         true,
		"foo/bar:baz:tar":     true,
		"foo/bar:baz-tar":     true,
		"foo/bar:baz_tar":     true,
		"foo/bar:baz.tar":     true,
		"foo/foo/bar:baz:tar": true,
		"foo":                 false,
		":foo":                false,
		"foo:foo/bar":         false,
	}
	for tc, expected := range cases {
		assert.Equal(t, expected, imageNameContainsTag(tc))
	}
}

func Test_IsGCRRegistry(t *testing.T) {
	cases := map[string]bool{
		"gcr.io/datadoghq":          true,
		"gcr.io/datadoghq/":         false,
		"eu.gcr.io/datadoghq":       true,
		"asia.gcr.io/datadoghq":     true,
		"registry.datadoghq.com":    false,
		"public.ecr.aws/datadog":    false,
		"gcr.io/other":              false,
		"notgcr.io/datadoghq":       false,
		"custom/gcr.io/datadoghq":   false,
		"eu.gcr.io/datadoghq/agent": false,
	}
	for registry, expected := range cases {
		assert.Equal(t, expected, IsGCRRegistry(registry), registry)
	}
}

func Test_AssembleImage(t *testing.T) {
	tests := []struct {
		name      string
		imageSpec *v2alpha1.AgentImageConfig
		registry  string
		want      string
	}{
		{
			name: "backward compatible",
			imageSpec: &v2alpha1.AgentImageConfig{
				Name: GetLatestAgentImage(),
			},
			want: GetLatestAgentImage(),
		},
		{
			name: "nominal case",
			imageSpec: &v2alpha1.AgentImageConfig{
				Name: "agent",
				Tag:  "7",
			},
			registry: "public.ecr.aws/datadog",
			want:     "public.ecr.aws/datadog/agent:7",
		},
		{
			name: "prioritize the full path",
			imageSpec: &v2alpha1.AgentImageConfig{
				Name: "docker.io/datadog/agent:7.28.1-rc.3",
				Tag:  "latest",
			},
			registry: "gcr.io/datadoghq",
			want:     "docker.io/datadog/agent:7.28.1-rc.3",
		},
		{
			name: "default registry",
			imageSpec: &v2alpha1.AgentImageConfig{
				Name: "agent",
				Tag:  "latest",
			},
			want: "registry.datadoghq.com/agent:latest",
		},
		{
			name: "cluster-agent",
			imageSpec: &v2alpha1.AgentImageConfig{
				Name:       "cluster-agent",
				Tag:        ClusterAgentLatestVersion,
				JMXEnabled: false,
			},
			want: GetLatestClusterAgentImage(),
		},
		{
			name: "do not duplicate jmx",
			imageSpec: &v2alpha1.AgentImageConfig{
				Name:       "agent",
				Tag:        "latest-jmx",
				JMXEnabled: true,
			},
			want: "registry.datadoghq.com/agent:latest-jmx",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, AssembleImage(tt.imageSpec, tt.registry))
		})
	}
}

// Test ToString
func Test_ToString(t *testing.T) {
	tests := []struct {
		name  string
		image *Image
		want  string
	}{
		{
			name: "default",
			image: &Image{
				registry: "gcr.io/datadoghq",
				name:     "agent",
				tag:      "7.64.0",
			},
			want: "gcr.io/datadoghq/agent:7.64.0",
		},
		{
			name: "with jmx",
			image: &Image{
				registry: "gcr.io/datadoghq",
				name:     "agent",
				tag:      "7.64.0",
				isJMX:    true,
			},
			want: "gcr.io/datadoghq/agent:7.64.0-jmx",
		},
		{
			name: "with fips",
			image: &Image{
				registry: "gcr.io/datadoghq",
				name:     "agent",
				tag:      "7.64.0",
				isFIPS:   true,
			},
			want: "gcr.io/datadoghq/agent:7.64.0-fips",
		},
		{
			name: "with jmx and fips",
			image: &Image{
				registry: "gcr.io/datadoghq",
				name:     "agent",
				tag:      "7.64.0",
				isJMX:    true,
				isFIPS:   true,
			},
			want: "gcr.io/datadoghq/agent:7.64.0-fips-jmx",
		},
		{
			name: "with full",
			image: &Image{
				registry: "gcr.io/datadoghq",
				name:     "agent",
				tag:      "7.64.0",
				isJMX:    false,
				isFIPS:   false,
				isFull:   true,
			},
			want: "gcr.io/datadoghq/agent:7.64.0-full",
		},
		{
			name: "with full and jmx",
			image: &Image{
				registry: "gcr.io/datadoghq",
				name:     "agent",
				tag:      "7.64.0",
				isJMX:    true,
				isFIPS:   false,
				isFull:   true,
			},
			want: "gcr.io/datadoghq/agent:7.64.0-full",
		},
		{
			name: "with full and fips",
			image: &Image{
				registry: "gcr.io/datadoghq",
				name:     "agent",
				tag:      "7.64.0",
				isJMX:    false,
				isFIPS:   true,
				isFull:   true,
			},
			want: "gcr.io/datadoghq/agent:7.64.0-fips-full",
		},
		{
			name: "with full, jmx and fips",
			image: &Image{
				registry: "gcr.io/datadoghq",
				name:     "agent",
				tag:      "7.64.0",
				isJMX:    true,
				isFIPS:   true,
				isFull:   true,
			},
			want: "gcr.io/datadoghq/agent:7.64.0-fips-full",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.image.ToString())
		})
	}
}

// Test FromString
func Test_FromString(t *testing.T) {
	tests := []struct {
		name        string
		imageString string
		want        *Image
	}{
		{
			name:        "default",
			imageString: "gcr.io/datadoghq/agent:7.64.0",
			want: &Image{
				registry: "gcr.io/datadoghq",
				name:     "agent",
				tag:      "7.64.0",
			},
		},
		{
			name:        "with jmx",
			imageString: "gcr.io/datadoghq/agent:7.64.0-jmx",
			want: &Image{
				registry: "gcr.io/datadoghq",
				name:     "agent",
				tag:      "7.64.0",
				isJMX:    true,
			},
		},
		{
			name:        "with fips",
			imageString: "gcr.io/datadoghq/agent:7.64.0-fips",
			want: &Image{
				registry: "gcr.io/datadoghq",
				name:     "agent",
				tag:      "7.64.0",
				isFIPS:   true,
			},
		},
		{
			name:        "with jmx and fips",
			imageString: "gcr.io/datadoghq/agent:7.64.0-fips-jmx",
			want: &Image{
				registry: "gcr.io/datadoghq",
				name:     "agent",
				tag:      "7.64.0",
				isJMX:    true,
				isFIPS:   true,
			},
		},
		{
			name:        "with full",
			imageString: "gcr.io/datadoghq/agent:7.64.0-full",
			want: &Image{
				registry: "gcr.io/datadoghq",
				name:     "agent",
				tag:      "7.64.0",
				isFull:   true,
			},
		},
		{
			name:        "with fips and full",
			imageString: "gcr.io/datadoghq/agent:7.64.0-fips-full",
			want: &Image{
				registry: "gcr.io/datadoghq",
				name:     "agent",
				tag:      "7.64.0",
				isFIPS:   true,
				isFull:   true,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, FromString(tt.imageString))
		})
	}
}

func Test_IsJMXImage(t *testing.T) {
	tests := []struct {
		name        string
		imageConfig *v2alpha1.AgentImageConfig
		want        bool
	}{
		{
			name: "nil image config",
			want: false,
		},
		{
			name:        "JMX enabled",
			imageConfig: &v2alpha1.AgentImageConfig{JMXEnabled: true},
			want:        true,
		},
		{
			name:        "JMX tag",
			imageConfig: &v2alpha1.AgentImageConfig{Tag: "7.64.0-jmx"},
			want:        true,
		},
		{
			name:        "FIPS JMX tag",
			imageConfig: &v2alpha1.AgentImageConfig{Tag: "7.64.0-fips-jmx"},
			want:        true,
		},
		{
			name:        "full tag",
			imageConfig: &v2alpha1.AgentImageConfig{Tag: "7.64.0-full"},
			want:        true,
		},
		{
			name:        "FIPS full tag",
			imageConfig: &v2alpha1.AgentImageConfig{Tag: "7.80.2-fips-full"},
			want:        true,
		},
		{
			name:        "JMX image string",
			imageConfig: &v2alpha1.AgentImageConfig{Name: "gcr.io/datadoghq/agent:7.64.0-jmx"},
			want:        true,
		},
		{
			name:        "FIPS JMX image string",
			imageConfig: &v2alpha1.AgentImageConfig{Name: "gcr.io/datadoghq/agent:7.64.0-fips-jmx"},
			want:        true,
		},
		{
			name:        "full image string",
			imageConfig: &v2alpha1.AgentImageConfig{Name: "gcr.io/datadoghq/agent:7.80.2-full"},
			want:        true,
		},
		{
			name:        "FIPS full image string",
			imageConfig: &v2alpha1.AgentImageConfig{Name: "gcr.io/datadoghq/agent:7.80.2-fips-full"},
			want:        true,
		},
		{
			name: "tagged image name ignores JMX enabled",
			imageConfig: &v2alpha1.AgentImageConfig{
				Name:       "gcr.io/datadoghq/agent:7.64.0",
				JMXEnabled: true,
			},
			want: false,
		},
		{
			name: "tagged image name ignores JMX tag and JMX enabled",
			imageConfig: &v2alpha1.AgentImageConfig{
				Name:       "gcr.io/datadoghq/agent:7.64.0",
				Tag:        "7.64.0-jmx",
				JMXEnabled: true,
			},
			want: false,
		},
		{
			name:        "non JMX image config",
			imageConfig: &v2alpha1.AgentImageConfig{Tag: "7.64.0"},
			want:        false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, IsJMXImage(tt.imageConfig))
		})
	}
}

// Test OverrideAgentImage
func Test_OverrideAgentImage(t *testing.T) {
	tests := []struct {
		name              string
		currentImage      string
		overrideImageSpec *v2alpha1.AgentImageConfig
		want              string
	}{
		{
			name:         "override image name",
			currentImage: "gcr.io/datadoghq/agent:7.64.0",
			overrideImageSpec: &v2alpha1.AgentImageConfig{
				Name: "custom-agent",
				Tag:  "7.64.0",
			},
			want: "gcr.io/datadoghq/custom-agent:7.64.0",
		},
		{
			name:         "registry port with a tag field",
			currentImage: "gcr.io/datadoghq/agent:7.64.0",
			overrideImageSpec: &v2alpha1.AgentImageConfig{
				Name: "registry.example:5000/datadog/agent",
				Tag:  "7.65.0",
			},
			want: "registry.example:5000/datadog/agent:7.65.0",
		},
		{
			name:         "override image tag",
			currentImage: "gcr.io/datadoghq/agent:7.64.0",
			overrideImageSpec: &v2alpha1.AgentImageConfig{
				Name: "agent",
				Tag:  "latest",
			},
			want: "gcr.io/datadoghq/agent:latest",
		},
		{
			name:         "override image with jmx suffix",
			currentImage: "gcr.io/datadoghq/agent:7.64.0",
			overrideImageSpec: &v2alpha1.AgentImageConfig{
				Name:       "agent",
				Tag:        "7.64.0",
				JMXEnabled: true,
			},
			want: "gcr.io/datadoghq/agent:7.64.0-jmx",
		},
		{
			name:         "override image with jmx and tag suffix",
			currentImage: "gcr.io/datadoghq/agent:7.64.0",
			overrideImageSpec: &v2alpha1.AgentImageConfig{
				Name:       "agent",
				Tag:        "7.64.0-jmx",
				JMXEnabled: true,
			},
			want: "gcr.io/datadoghq/agent:7.64.0-jmx",
		},
		{
			name:         "override image tag and jmx suffix",
			currentImage: "gcr.io/datadoghq/agent:7.64.0",
			overrideImageSpec: &v2alpha1.AgentImageConfig{
				Name:       "agent",
				Tag:        "latest",
				JMXEnabled: true,
			},
			want: "gcr.io/datadoghq/agent:latest-jmx",
		},
		{
			name:         "override image name is full name",
			currentImage: "gcr.io/datadoghq/agent:7.64.0",
			overrideImageSpec: &v2alpha1.AgentImageConfig{
				Name: "docker.io/datadog/agent:latest",
			},
			want: "docker.io/datadog/agent:latest",
		},
		{
			name:         "override image name is full name, ignore tag",
			currentImage: "gcr.io/datadoghq/agent:7.64.0",
			overrideImageSpec: &v2alpha1.AgentImageConfig{
				Name: "docker.io/datadog/agent:latest",
				Tag:  "other-tag",
			},
			want: "docker.io/datadog/agent:latest",
		},
		{
			name:         "override image name is full name, ignore JMX",
			currentImage: "gcr.io/datadoghq/agent:7.64.0",
			overrideImageSpec: &v2alpha1.AgentImageConfig{
				Name:       "docker.io/datadog/agent:latest",
				JMXEnabled: true,
			},
			want: "docker.io/datadog/agent:latest",
		},
		{
			name:         "override image name is full name with JMX",
			currentImage: "gcr.io/datadoghq/agent:7.64.0",
			overrideImageSpec: &v2alpha1.AgentImageConfig{
				Name:       "docker.io/datadog/agent:latest-jmx",
				JMXEnabled: true,
			},
			want: "docker.io/datadog/agent:latest-jmx",
		},
		{
			name:         "override image tag is with JMX",
			currentImage: "gcr.io/datadoghq/agent:7.64.0",
			overrideImageSpec: &v2alpha1.AgentImageConfig{
				Tag:        "latest-jmx",
				JMXEnabled: true,
			},
			want: "gcr.io/datadoghq/agent:latest-jmx",
		},
		{
			name:         "override image name is name:tag",
			currentImage: "gcr.io/datadoghq/agent:7.64.0",
			overrideImageSpec: &v2alpha1.AgentImageConfig{
				Name: "agent:latest",
			},
			want: "gcr.io/datadoghq/agent:latest",
		},
		{
			name:         "override image name is name:tag, ignore tag",
			currentImage: "gcr.io/datadoghq/agent:7.64.0",
			overrideImageSpec: &v2alpha1.AgentImageConfig{
				Name: "agent:latest",
				Tag:  "other-tag",
			},
			want: "gcr.io/datadoghq/agent:latest",
		},
		{
			name:         "override image name is name:tag, ignore JMX",
			currentImage: "gcr.io/datadoghq/agent:7.64.0",
			overrideImageSpec: &v2alpha1.AgentImageConfig{
				Name:       "agent:latest",
				JMXEnabled: true,
			},
			want: "gcr.io/datadoghq/agent:latest",
		},
		{
			name:         "current image includes FIPS suffix and override enables jmx",
			currentImage: "gcr.io/datadoghq/agent:7.64.0-fips",
			overrideImageSpec: &v2alpha1.AgentImageConfig{
				JMXEnabled: true,
			},
			want: "gcr.io/datadoghq/agent:7.64.0-fips-jmx",
		},
		{
			name:         "current image includes FIPS suffix and override also includes FIPS suffix",
			currentImage: "gcr.io/datadoghq/agent:7.64.0-fips",
			overrideImageSpec: &v2alpha1.AgentImageConfig{
				Name:       "agent:7.65.0-fips",
				JMXEnabled: true,
			},
			want: "gcr.io/datadoghq/agent:7.65.0-fips",
		},
		{
			name:         "current image includes FIPS suffix and override tag does not include FIPS suffix",
			currentImage: "gcr.io/datadoghq/agent:7.64.0-fips",
			overrideImageSpec: &v2alpha1.AgentImageConfig{
				Tag: "7.65.0",
			},
			want: "gcr.io/datadoghq/agent:7.65.0",
		},
		{
			name:         "current image includes full suffix and override also includes full suffix",
			currentImage: "gcr.io/datadoghq/agent:7.64.0-full",
			overrideImageSpec: &v2alpha1.AgentImageConfig{
				Name: "agent:7.65.0-full",
			},
			want: "gcr.io/datadoghq/agent:7.65.0-full",
		},
		{
			name:         "current image includes full suffix and override tag also includes full suffix",
			currentImage: "gcr.io/datadoghq/agent:7.64.0-full",
			overrideImageSpec: &v2alpha1.AgentImageConfig{
				Tag: "7.65.0-full",
			},
			want: "gcr.io/datadoghq/agent:7.65.0-full",
		},
		{
			name:         "current image includes full suffix and override also includes full suffix, jmx enabled",
			currentImage: "gcr.io/datadoghq/agent:7.64.0-full",
			overrideImageSpec: &v2alpha1.AgentImageConfig{
				Name:       "agent:7.65.0-full",
				JMXEnabled: true,
			},
			want: "gcr.io/datadoghq/agent:7.65.0-full",
		},
		{
			name:         "current image includes full suffix and override tag also includes full suffix, jmx enabled",
			currentImage: "gcr.io/datadoghq/agent:7.64.0-full",
			overrideImageSpec: &v2alpha1.AgentImageConfig{
				Tag:        "7.65.0-full",
				JMXEnabled: true,
			},
			want: "gcr.io/datadoghq/agent:7.65.0-full",
		},
		{
			name:         "current image includes fips suffix and override includes full suffix",
			currentImage: "gcr.io/datadoghq/agent:7.64.0-fips",
			overrideImageSpec: &v2alpha1.AgentImageConfig{
				Name: "agent:7.65.0-full",
			},
			want: "gcr.io/datadoghq/agent:7.65.0-full",
		},
		{
			name:         "current image includes fips suffix and override tag includes full suffix",
			currentImage: "gcr.io/datadoghq/agent:7.64.0-fips",
			overrideImageSpec: &v2alpha1.AgentImageConfig{
				Tag: "7.65.0-full",
			},
			want: "gcr.io/datadoghq/agent:7.65.0-full",
		},
		{
			name:         "current image includes fips-full suffix and override tag does not include suffix",
			currentImage: "gcr.io/datadoghq/agent:7.64.0-fips-full",
			overrideImageSpec: &v2alpha1.AgentImageConfig{
				Tag: "7.65.0",
			},
			want: "gcr.io/datadoghq/agent:7.65.0",
		},
		{
			name:         "current image is ddot-collector with fips and override tag does not preserve fips",
			currentImage: "gcr.io/datadoghq/ddot-collector:7.64.0-fips",
			overrideImageSpec: &v2alpha1.AgentImageConfig{
				Tag: "7.75.0",
			},
			want: "gcr.io/datadoghq/ddot-collector:7.75.0",
		},
		{
			name:         "current image includes fips suffix and override tag includes fips-full suffix",
			currentImage: "gcr.io/datadoghq/agent:7.64.0-fips",
			overrideImageSpec: &v2alpha1.AgentImageConfig{
				Tag: "7.65.0-fips-full",
			},
			want: "gcr.io/datadoghq/agent:7.65.0-fips-full",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, OverrideAgentImage(tt.currentImage, tt.overrideImageSpec))
		})
	}
}

func Test_FIPSVersionError(t *testing.T) {
	tests := []struct {
		name      string
		image     *Image
		wantError bool
	}{
		// No error: FIPS not requested
		{
			name:      "ddot-collector, no fips",
			image:     &Image{name: DefaultDdotCollectorImageName, tag: "7.77.0", isFIPS: false},
			wantError: false,
		},
		{
			name:      "agent-full, no fips",
			image:     &Image{name: DefaultAgentImageName, tag: "7.77.0", isFull: true, isFIPS: false},
			wantError: false,
		},
		// No error: regular agent -fips has existed before 7.78
		{
			name:      "agent, fips, old version",
			image:     &Image{name: DefaultAgentImageName, tag: "7.77.0", isFIPS: true},
			wantError: false,
		},
		// No error: version is sufficient
		{
			name:      "ddot-collector, fips, version 7.78.0",
			image:     &Image{name: DefaultDdotCollectorImageName, tag: "7.78.0", isFIPS: true},
			wantError: false,
		},
		{
			name:      "ddot-collector, fips, version above 7.78",
			image:     &Image{name: DefaultDdotCollectorImageName, tag: "7.80.0", isFIPS: true},
			wantError: false,
		},
		{
			name:      "agent-full, fips, version 7.78.0",
			image:     &Image{name: DefaultAgentImageName, tag: "7.78.0", isFIPS: true, isFull: true},
			wantError: false,
		},
		// No error: unparseable version is assumed sufficient (fallback = true)
		{
			name:      "ddot-collector, fips, unparseable version",
			image:     &Image{name: DefaultDdotCollectorImageName, tag: "latest", isFIPS: true},
			wantError: false,
		},
		// Error: ddot-collector -fips does not exist before 7.78
		{
			name:      "ddot-collector, fips, version below 7.78",
			image:     &Image{name: DefaultDdotCollectorImageName, tag: "7.77.0", isFIPS: true},
			wantError: true,
		},
		{
			name:      "ddot-collector, fips, version 7.67.0",
			image:     &Image{name: DefaultDdotCollectorImageName, tag: "7.67.0", isFIPS: true},
			wantError: true,
		},
		// Error: agent -fips-full does not exist before 7.78
		{
			name:      "agent-full, fips, version below 7.78",
			image:     &Image{name: DefaultAgentImageName, tag: "7.77.0", isFIPS: true, isFull: true},
			wantError: true,
		},
		// No error: custom image with fips-full naming — not a known DD image, don't validate
		{
			name:      "custom image, fips-full naming, low version",
			image:     &Image{name: "my-image", tag: "1.0.0", isFIPS: true, isFull: true},
			wantError: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.image.FIPSVersionError()
			if tt.wantError {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestOverrideImageVersion(t *testing.T) {
	const (
		ebpf     = "gcr.io/datadoghq/ddot-ebpf:7.86.0"
		ebpfFIPS = "gcr.io/datadoghq/ddot-ebpf:7.86.0-fips"
	)
	tests := []struct {
		name     string
		current  string
		override *v2alpha1.AgentImageConfig
		want     string
	}{
		// No-op overrides.
		{name: "nil override", current: ebpf, override: nil, want: ebpf},
		{name: "empty override", current: ebpf, override: &v2alpha1.AgentImageConfig{}, want: ebpf},
		{name: "jmx flag only", current: ebpf, override: &v2alpha1.AgentImageConfig{JMXEnabled: true}, want: ebpf},
		{name: "pull policy only", current: ebpf, override: &v2alpha1.AgentImageConfig{PullPolicy: new(corev1.PullAlways)}, want: ebpf},

		// A Name targets the Agent image: the whole override is ignored, tag included.
		{name: "name only", current: ebpf, override: &v2alpha1.AgentImageConfig{Name: "agent"}, want: ebpf},
		{name: "name and tag", current: ebpf, override: &v2alpha1.AgentImageConfig{Name: "agent", Tag: "7.87.0"}, want: ebpf},
		{name: "name with tag", current: ebpf, override: &v2alpha1.AgentImageConfig{Name: "agent:7.87.0"}, want: ebpf},
		{name: "fully qualified name", current: ebpf, override: &v2alpha1.AgentImageConfig{Name: "gcr.io/datacat/agent:7.87.0", Tag: "7.88.0"}, want: ebpf},
		{name: "registry with port in name", current: ebpf, override: &v2alpha1.AgentImageConfig{Name: "registry.local:5000/agent", Tag: "7.87.0"}, want: ebpf},

		// Tag-only overrides: only the version is applied.
		{name: "plain tag", current: ebpf, override: &v2alpha1.AgentImageConfig{Tag: "7.87.0"}, want: "gcr.io/datadoghq/ddot-ebpf:7.87.0"},
		{name: "non-semver tag", current: ebpf, override: &v2alpha1.AgentImageConfig{Tag: "nightly-main-abc123"}, want: "gcr.io/datadoghq/ddot-ebpf:nightly-main-abc123"},
		{name: "rc tag", current: ebpf, override: &v2alpha1.AgentImageConfig{Tag: "7.87.0-rc.1"}, want: "gcr.io/datadoghq/ddot-ebpf:7.87.0-rc.1"},
		{name: "same tag", current: ebpf, override: &v2alpha1.AgentImageConfig{Tag: "7.86.0"}, want: ebpf},
		{name: "pull policy kept out of the image", current: ebpf, override: &v2alpha1.AgentImageConfig{Tag: "7.87.0", PullPolicy: new(corev1.PullAlways)}, want: "gcr.io/datadoghq/ddot-ebpf:7.87.0"},

		// Variant suffixes and JMXEnabled in the override are ignored.
		{name: "jmx suffix", current: ebpf, override: &v2alpha1.AgentImageConfig{Tag: "7.87.0-jmx"}, want: "gcr.io/datadoghq/ddot-ebpf:7.87.0"},
		{name: "jmx flag", current: ebpf, override: &v2alpha1.AgentImageConfig{Tag: "7.87.0", JMXEnabled: true}, want: "gcr.io/datadoghq/ddot-ebpf:7.87.0"},
		{name: "jmx suffix and flag", current: ebpf, override: &v2alpha1.AgentImageConfig{Tag: "7.87.0-jmx", JMXEnabled: true}, want: "gcr.io/datadoghq/ddot-ebpf:7.87.0"},
		{name: "full suffix", current: ebpf, override: &v2alpha1.AgentImageConfig{Tag: "7.87.0-full"}, want: "gcr.io/datadoghq/ddot-ebpf:7.87.0"},
		{name: "fips suffix", current: ebpf, override: &v2alpha1.AgentImageConfig{Tag: "7.87.0-fips"}, want: "gcr.io/datadoghq/ddot-ebpf:7.87.0"},
		{name: "fips-jmx suffix", current: ebpf, override: &v2alpha1.AgentImageConfig{Tag: "7.87.0-fips-jmx"}, want: "gcr.io/datadoghq/ddot-ebpf:7.87.0"},
		{name: "fips-full suffix", current: ebpf, override: &v2alpha1.AgentImageConfig{Tag: "7.87.0-fips-full"}, want: "gcr.io/datadoghq/ddot-ebpf:7.87.0"},
		{name: "fips suffix and jmx flag", current: ebpf, override: &v2alpha1.AgentImageConfig{Tag: "7.87.0-fips", JMXEnabled: true}, want: "gcr.io/datadoghq/ddot-ebpf:7.87.0"},
		{name: "servercore suffix", current: ebpf, override: &v2alpha1.AgentImageConfig{Tag: "7.87.0-servercore"}, want: "gcr.io/datadoghq/ddot-ebpf:7.87.0"},

		// The current image keeps its own variants (e.g. FIPS set by global.useFIPSAgent).
		{name: "current fips kept on plain tag", current: ebpfFIPS, override: &v2alpha1.AgentImageConfig{Tag: "7.87.0"}, want: "gcr.io/datadoghq/ddot-ebpf:7.87.0-fips"},
		{name: "current fips kept on fips tag", current: ebpfFIPS, override: &v2alpha1.AgentImageConfig{Tag: "7.87.0-fips"}, want: "gcr.io/datadoghq/ddot-ebpf:7.87.0-fips"},
		{name: "current fips kept on jmx tag", current: ebpfFIPS, override: &v2alpha1.AgentImageConfig{Tag: "7.87.0-jmx"}, want: "gcr.io/datadoghq/ddot-ebpf:7.87.0-fips"},
		{name: "current fips kept on name override", current: ebpfFIPS, override: &v2alpha1.AgentImageConfig{Name: "agent", Tag: "7.87.0"}, want: ebpfFIPS},

		// Registry and name of the current image are kept.
		{name: "custom registry", current: "custom.registry.io/ddot-ebpf:7.86.0", override: &v2alpha1.AgentImageConfig{Tag: "7.87.0"}, want: "custom.registry.io/ddot-ebpf:7.87.0"},
		{name: "registry with port", current: "registry.local:5000/ddot-ebpf:7.86.0", override: &v2alpha1.AgentImageConfig{Tag: "7.87.0"}, want: "registry.local:5000/ddot-ebpf:7.87.0"},
		{name: "nested registry path", current: "registry.local/team/mirror/ddot-ebpf:7.86.0", override: &v2alpha1.AgentImageConfig{Tag: "7.87.0-jmx"}, want: "registry.local/team/mirror/ddot-ebpf:7.87.0"},
		{name: "custom image name", current: "gcr.io/datadoghq/host-profiler:v1", override: &v2alpha1.AgentImageConfig{Tag: "7.87.0"}, want: "gcr.io/datadoghq/host-profiler:7.87.0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, OverrideImageVersion(tt.current, tt.override))
		})
	}
}

func TestOverrideImageVersionDoesNotMutateOverride(t *testing.T) {
	override := &v2alpha1.AgentImageConfig{Tag: "7.87.0-fips-jmx", JMXEnabled: true}
	_ = OverrideImageVersion("gcr.io/datadoghq/ddot-ebpf:7.86.0", override)
	assert.Equal(t, &v2alpha1.AgentImageConfig{Tag: "7.87.0-fips-jmx", JMXEnabled: true}, override)
}

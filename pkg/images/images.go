// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package images

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/DataDog/datadog-operator/api/datadoghq/v2alpha1"
	"github.com/DataDog/datadog-operator/pkg/utils"
)

const (
	// AgentLatestVersion corresponds to the latest stable agent release
	AgentLatestVersion = "7.86.0"
	// ClusterAgentLatestVersion corresponds to the latest stable cluster-agent release
	ClusterAgentLatestVersion = "7.86.0"
	// DdotCollectorLatestVersion corresponds to the latest stable ddot-collector release
	DdotCollectorLatestVersion = "7.86.0"
	// HostProfilerLatestVersion corresponds to the latest ddot-ebpf release used by the host profiler
	HostProfilerLatestVersion = "7.86.0"
	// FIPSProxyLatestVersion corresponds to the latest stable fips-proxy release
	FIPSProxyLatestVersion = "1.1.35"
	// DDOTFIPSMinimumVersion is the minimum version at which ddot-collector publishes a -fips variant.
	// Note: the regular agent -fips image predates this; this constant only applies to ddot-collector.
	// Add "-0" so that pre-release versions are considered sufficient. https://github.com/Masterminds/semver#working-with-prerelease-versions
	DDOTFIPSMinimumVersion = "7.78.0-0"
	// CSILatestImageVersion corresponds to the latest stable Datadog CSIDriver release
	CSILatestImageVersion = "1.4.0"
	// DefaultRegistrarImageVersion corresponds to the default CSI registrar image used
	// renovate: datasource=github-releases depName=kubernetes-csi/node-driver-registrar
	DefaultRegistrarImageVersion = "v2.18.1"
	// Datadog container registry
	DatadogContainerRegistry = "registry.datadoghq.com"
	// GCRContainerRegistry corresponds to the datadoghq GCR registry
	GCRContainerRegistry = "gcr.io/datadoghq"
	// DockerHubContainerRegistry corresponds to the datadoghq docker.io registry
	DockerHubContainerRegistry = "docker.io/datadog"
	// PublicECSContainerRegistry corresponds to the datadoghq PublicECSContainerRegistry registry
	PublicECSContainerRegistry = "public.ecr.aws/datadog"
	// DefaultImageRegistry corresponds to the datadoghq containers registry
	DefaultImageRegistry = DatadogContainerRegistry
	// Alternate image registries
	DefaultAzureImageRegistry  string = "datadoghq.azurecr.io"
	DefaultEuropeImageRegistry string = "eu.gcr.io/datadoghq"
	DefaultAsiaImageRegistry   string = "asia.gcr.io/datadoghq"
	DefaultGovImageRegistry    string = "public.ecr.aws/datadog"
	// SIG Storage Kubernetes registry
	SIGStorageRegistry = "registry.k8s.io/sig-storage"
	// JMXTagSuffix tag suffix for agent JMX images
	JMXTagSuffix = "-jmx"
	// FIPSTagSuffix tag suffix for agent FIPS images
	FIPSTagSuffix = "-fips"
	// FullTagSuffix tag suffix for full agent images
	FullTagSuffix = "-full"
	// WindowsServerCoreTagSuffix tag suffix for Windows Server Core agent images
	WindowsServerCoreTagSuffix = "-servercore"
	// Default Image names
	DefaultAgentImageName         string = "agent"
	DefaultClusterAgentImageName  string = "cluster-agent"
	DefaultDdotCollectorImageName string = "ddot-collector"
	DefaultHostProfilerImageName  string = "ddot-ebpf"
)

// IsGCRRegistry reports whether registry points to a Datadog GCR registry,
// including the known regional GCR registries.
func IsGCRRegistry(registry string) bool {
	return registry == GCRContainerRegistry ||
		registry == DefaultEuropeImageRegistry ||
		registry == DefaultAsiaImageRegistry
}

// imageHasTag identifies whether an image string contains a tag suffix
// Ref: https://github.com/distribution/distribution/blob/v2.7.1/reference/reference.go
var imageHasTag = regexp.MustCompile(`.+:[\w][\w.-]{0,127}$`)

// imageNameContainsTag return true if the image name contains a tag
func imageNameContainsTag(name string) bool {
	// The image name corresponds to a full image string
	return imageHasTag.MatchString(name)
}

// Image represents a container image information
type Image struct {
	registry string
	name     string
	tag      string
	isJMX    bool
	isFIPS   bool
	isFull   bool
}

// newImage return a new Image instance
// Assumes that tag suffixes have already been trimmed and booleans updated accordingly
func newImage(registry, name, tag string, isJMX, isFIPS, isFull bool) *Image {
	return &Image{
		registry: registry,
		name:     name,
		tag:      tag,
		isJMX:    isJMX,
		isFIPS:   isFIPS,
		isFull:   isFull,
	}
}

func (i *Image) WithRegistry(registry string) *Image {
	if registry == "" {
		return i
	}
	i.registry = registry
	return i
}

func (i *Image) WithTag(tag string) *Image {
	if tag == "" {
		return i
	}
	i.tag = tag
	return i
}

func (i *Image) WithName(name string) *Image {
	if name == "" {
		return i
	}
	i.name = name
	return i
}

func (i *Image) WithJMX(isJMX bool) *Image {
	i.isJMX = isJMX
	return i
}

func (i *Image) WithFIPS(isFIPS bool) *Image {
	i.isFIPS = isFIPS
	return i
}

func (i *Image) WithFull(isFull bool) *Image {
	i.isFull = isFull
	return i
}

// FIPSVersionError returns an error if this image requires a FIPS variant that does not exist
// for the configured version. Specifically:
//   - agent -fips-full (isFIPS && isFull) is only published from v7.78.0
//   - ddot-collector -fips (isFIPS && name == DefaultDdotCollectorImageName) is only published from v7.78.0
//   - ddot-ebpf -fips (isFIPS && name == DefaultHostProfilerImageName) is not published
//
// Returns nil if no incompatibility is detected.
func (i *Image) FIPSVersionError() error {
	if !i.isFIPS {
		return nil
	}
	if i.name == DefaultHostProfilerImageName {
		return fmt.Errorf("%s:%s does not have a FIPS variant: the host profiler is not supported with useFIPSAgent", i.name, i.tag)
	}
	if (i.name == DefaultAgentImageName && i.isFull) || i.name == DefaultDdotCollectorImageName {
		if !utils.IsAboveMinVersion(i.tag, DDOTFIPSMinimumVersion, nil) {
			return fmt.Errorf("%s:%s does not have a FIPS variant: agent -fips-full and ddot-collector -fips are only published from v7.78.0", i.name, i.tag)
		}
	}
	return nil
}

// GetLatestAgentImage returns the latest stable agent release version
func GetLatestAgentImage() string {
	image := newImage(DefaultImageRegistry, DefaultAgentImageName, AgentLatestVersion, false, false, false)
	return image.ToString()
}

// GetLatestWindowsAgentImage returns the Windows Server Core variant of the latest agent image.
// Windows agent images use the "-servercore" tag suffix (e.g. 7.80.2-servercore).
// Note: the registry is overwritten by updateContainerImages when GlobalConfig.Registry is set;
// the tag suffix "-servercore" is also incompatible with FIPS (which would produce a non-existent
// tag like "7.80.2-servercore-fips") — FIPS + Windows is not supported.
func GetLatestWindowsAgentImage() string {
	image := newImage(DefaultImageRegistry, DefaultAgentImageName, AgentLatestVersion+WindowsServerCoreTagSuffix, false, false, false)
	return image.ToString()
}

// GetLatestDdotCollectorImage returns the latest ddot collector image
func GetLatestDdotCollectorImage() string {
	image := newImage(DefaultImageRegistry, DefaultDdotCollectorImageName, DdotCollectorLatestVersion, false, false, false)
	return image.ToString()
}

// GetLatestHostProfilerImage returns the latest host profiler (ddot-ebpf) image
func GetLatestHostProfilerImage() string {
	image := newImage(DefaultImageRegistry, DefaultHostProfilerImageName, HostProfilerLatestVersion, false, false, false)
	return image.ToString()
}

// GetLatestClusterAgentImage returns the latest stable agent release version
func GetLatestClusterAgentImage() string {
	image := newImage(DefaultImageRegistry, DefaultClusterAgentImageName, ClusterAgentLatestVersion, false, false, false)
	return image.ToString()
}

// AssembleImage builds the image string based on ImageConfig and the registry configuration.
func AssembleImage(imageSpec *v2alpha1.AgentImageConfig, registry string) string {
	if imageNameContainsTag(imageSpec.Name) {
		return imageSpec.Name
	}

	if registry == "" {
		registry = DefaultImageRegistry
	}

	tag := imageSpec.Tag
	// If JMXEnabled, then proactively trim JMX suffix to prevent duplicate suffixes
	if imageSpec.JMXEnabled {
		tag = strings.TrimSuffix(imageSpec.Tag, JMXTagSuffix)
	}

	img := newImage(registry, imageSpec.Name, tag, imageSpec.JMXEnabled, false, false)

	return img.ToString()
}

// OverrideAgentImage takes an existing image reference and potentially overrides portions of it based on the provided image configuration
func OverrideAgentImage(currentImage string, overrideImageSpec *v2alpha1.AgentImageConfig) string {
	if overrideImageSpec == nil {
		return currentImage
	}
	image := FromString(currentImage)
	overrideImage := fromImageConfig(overrideImageSpec)

	image.WithRegistry(overrideImage.registry).
		WithName(overrideImage.name).
		WithTag(overrideImage.tag).
		WithJMX(overrideImage.isJMX)

	// If an override tag (whether from the tag or name) is provided, then the FIPS and full suffixes present in this tag
	// should take precedence over the current image suffixes. If it's not provided, then preserve the original
	if overrideImage.tag != "" {
		image.WithFIPS(overrideImage.isFIPS).
			WithFull(overrideImage.isFull)
	}

	return image.ToString()
}

// OverrideImageVersion applies only the version of a component-level Agent image override to an image
// that is not the Agent image (e.g. ddot-ebpf), keeping it in sync with the Agent version.
// The override is ignored when it sets a Name, since that targets the Agent image itself. Only the version
// is taken from the override tag: its variant suffixes (-jmx, -fips, -full) and JMXEnabled are ignored, and
// the current image keeps its own registry, name and variants.
//
// TODO: once ddot-ebpf publishes -fips variants, let FIPS follow the override tag (as in OverrideAgentImage)
// and use this helper for both ddot-ebpf and ddot-collector (OtelAgent).
func OverrideImageVersion(currentImage string, overrideImageSpec *v2alpha1.AgentImageConfig) string {
	if overrideImageSpec == nil || overrideImageSpec.Name != "" || overrideImageSpec.Tag == "" {
		return currentImage
	}
	// fromImageConfig strips the variant suffixes from the tag; only the version is kept.
	return FromString(currentImage).WithTag(fromImageConfig(overrideImageSpec).Version()).ToString()
}

// Version returns the Agent tag without image variant suffixes.
func (i *Image) Version() string {
	return strings.TrimSuffix(i.tag, WindowsServerCoreTagSuffix)
}

// ToString returns the string representation of an image.
func (i *Image) ToString() string {
	suffix := ""
	// FIPS is a global setting, JMX is an override setting and Full is a feature setting.
	// Order of priority is JMX -> FIPS -> Full
	if i.isJMX {
		if i.isFIPS && i.isFull {
			// JMX + FIPS + Full: Full image includes JMX, so use -fips-full
			suffix = FIPSTagSuffix + FullTagSuffix
		} else if i.isFIPS {
			suffix = FIPSTagSuffix + JMXTagSuffix
		} else if i.isFull {
			// Since JMX is compatible with the Full image, iff isJMX and isFull are true then use the Full suffix
			suffix = FullTagSuffix
		} else {
			suffix = JMXTagSuffix
		}
	} else if i.isFIPS && i.isFull {
		suffix = FIPSTagSuffix + FullTagSuffix
	} else if i.isFIPS {
		suffix = FIPSTagSuffix
	} else if i.isFull {
		suffix = FullTagSuffix
	}

	return fmt.Sprintf("%s/%s:%s%s", i.registry, i.name, i.tag, suffix)
}

// parseTagSuffixes extracts FIPS, JMX, and Full suffix flags from a tag string.
// Suffixes are parsed right to left: Full -> JMX -> FIPS, matching the order they appear in the tag.
func parseTagSuffixes(tag string) (baseTag string, isJMX, isFIPS, isFull bool) {
	isFull = strings.HasSuffix(tag, FullTagSuffix)
	if isFull {
		tag = strings.TrimSuffix(tag, FullTagSuffix)
	}
	isJMX = strings.HasSuffix(tag, JMXTagSuffix)
	if isJMX {
		tag = strings.TrimSuffix(tag, JMXTagSuffix)
	}
	isFIPS = strings.HasSuffix(tag, FIPSTagSuffix)
	if isFIPS {
		tag = strings.TrimSuffix(tag, FIPSTagSuffix)
	}
	return tag, isJMX, isFIPS, isFull
}

// IsJMXImage reports whether the image config resolves to an Agent JMX image.
func IsJMXImage(imageConfig *v2alpha1.AgentImageConfig) bool {
	if imageConfig == nil {
		return false
	}

	img := fromImageConfig(imageConfig)

	return img.isJMX || img.isFull
}

// FromString translates a string Image in the format registry/name:tag to an Image object
func FromString(stringImage string) *Image {
	slash := strings.LastIndexByte(stringImage, '/')
	name, tag, _ := strings.Cut(stringImage[slash+1:], ":")
	tag, isJMX, isFIPS, isFull := parseTagSuffixes(tag)

	return newImage(stringImage[:max(slash, 0)], name, tag, isJMX, isFIPS, isFull)
}

// fromImageConfig creates an Image instance from the AgentImageConfig spec object
// We accept the imageConfig.name in the following formats:
// - name
// - name:tag
// - registry/name:tag
// - registry:port/name
// Note that if the name includes a tag, then we ignore imageConfig.tag and imageConfig.JMXEnabled
func fromImageConfig(imageConfig *v2alpha1.AgentImageConfig) *Image {
	if imageNameContainsTag(imageConfig.Name) {
		return FromString(imageConfig.Name)
	}

	var registry string
	name := imageConfig.Name
	// A port belongs to the registry even when the image name has no tag.
	if slash := strings.LastIndexByte(name, '/'); slash >= 0 && strings.Contains(name[:slash], ":") {
		registry, name = name[:slash], name[slash+1:]
	}

	imageTag, isJMX, isFIPS, isFull := parseTagSuffixes(imageConfig.Tag)
	isJMX = isJMX || imageConfig.JMXEnabled

	return newImage(registry, name, imageTag, isJMX, isFIPS, isFull)
}

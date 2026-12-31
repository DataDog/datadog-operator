// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package comparison

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/DataDog/datadog-operator/pkg/constants"
)

// trimTrailingNewlineWriter forwards bytes to h while omitting a single
// trailing '\n' (appended by json.Encoder.Encode) so hashes stay identical to
// json.Marshal without copying the encoded JSON into a separate buffer.
type trimTrailingNewlineWriter struct {
	h         hash.Hash
	pendingNL bool
}

func (w *trimTrailingNewlineWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if w.pendingNL {
		_, _ = w.h.Write([]byte{'\n'})
		w.pendingNL = false
	}
	if p[len(p)-1] == '\n' {
		w.pendingNL = true
		_, _ = w.h.Write(p[:len(p)-1])
	} else {
		_, _ = w.h.Write(p)
	}
	return len(p), nil
}

// IsSameSpecMD5Hash used to compare the DatadogAgent.spec md5 hash with the one set in annotations
func IsSameSpecMD5Hash(hash string, annotations map[string]string) bool {
	return IsSameMD5Hash(hash, annotations, constants.MD5AgentDeploymentAnnotationKey)
}

// IsSameMD5Hash used to compare a md5 hash with the one set in annotations
func IsSameMD5Hash(hash string, annotations map[string]string, annotationKey string) bool {
	if val, ok := annotations[annotationKey]; ok && val == hash {
		return true
	}

	return false
}

// GenerateMD5ForSpec used to generate MD5 hashes for the Agent and Cluster Agent specs
func GenerateMD5ForSpec(spec any) (string, error) {
	/* #nosec */
	w := trimTrailingNewlineWriter{h: md5.New()}
	if err := json.NewEncoder(&w).Encode(spec); err != nil {
		return "", err
	}
	var sum [md5.Size]byte
	return hex.EncodeToString(w.h.Sum(sum[:0])), nil
}

// SetMD5DatadogAgentGenerationAnnotation is used to set the md5 annotation key/value from spec
func SetMD5DatadogAgentGenerationAnnotation(obj *metav1.ObjectMeta, spec any) (string, error) {
	return SetMD5GenerationAnnotation(obj, spec, constants.MD5AgentDeploymentAnnotationKey)
}

// SetMD5GenerationAnnotation is used to set the md5 annotation key/value from spec
func SetMD5GenerationAnnotation(obj *metav1.ObjectMeta, spec any, annotationKey string) (string, error) {
	hash, err := GenerateMD5ForSpec(spec)
	if err != nil {
		return "", fmt.Errorf("unable to generate the spec MD5, %w", err)
	}

	if obj.Annotations == nil {
		obj.SetAnnotations(map[string]string{})
	}
	obj.Annotations[annotationKey] = hash

	return hash, nil
}

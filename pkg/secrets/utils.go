// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package secrets

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
)

// extractHandles returns handles used to get secrets
// extractHandles returns an error if one element doesn't respect the format ENC[<handle>]
func extractHandles(encData []string) ([]string, error) {
	handles := []string{}
	for _, str := range encData {
		handle, err := extractHandle(str)
		if err != nil {
			return nil, err
		}
		handles = append(handles, handle)
	}

	return handles, nil
}

// ParseEnc returns the handle of an ENC[<handle>] reference, ignoring
// leading/trailing spaces and tabs. Mirrors IsEnc in the Agent's
// comp/core/secrets/utils package; keep the two in sync.
func ParseEnc(str string) (string, bool) {
	str = strings.Trim(str, " \t")
	if strings.HasPrefix(str, "ENC[") && strings.HasSuffix(str, "]") {
		return str[4 : len(str)-1], true
	}

	return "", false
}

// IsEnc returns true if a string respects the ENC[<handle>] format
func IsEnc(str string) bool {
	_, ok := ParseEnc(str)
	return ok
}

// extractHandle returns the handle of a secret
func extractHandle(str string) (string, error) {
	if handle, ok := ParseEnc(str); ok {
		return handle, nil
	}

	return "", fmt.Errorf("wrong format, want ENC[<handle>], got: %s", str)
}

var errOutputTooLong = errors.New("command output exceeded size limit")

type limitBuffer struct {
	max int
	buf *bytes.Buffer
}

func (b *limitBuffer) Write(p []byte) (n int, err error) {
	if len(p)+b.buf.Len() > b.max {
		return 0, fmt.Errorf("%w: exceeded %d bytes", errOutputTooLong, b.max)
	}

	return b.buf.Write(p)
}

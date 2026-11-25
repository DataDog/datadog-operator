// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package flare

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"sigs.k8s.io/yaml"
)

const (
	// ManifestFile is the name of the manifest file at the root of the archive.
	ManifestFile = "manifest.json"
)

var (
	// ErrArchiveClosed is returned when a collector writes after the archive
	// was closed, for example after its time limit.
	ErrArchiveClosed = errors.New("flare archive already closed")
)

// Archive builds a flare zip archive in a temporary file, so that a flare
// doesn't hold its files in memory. Every file is scrubbed before it is
// written. The archive has no total size limit: collectors bound what they
// collect (lines and bytes per log, objects per kind). Archive is safe for
// concurrent use.
type Archive struct {
	mu       sync.Mutex
	file     *os.File
	err      error
	zw       *zip.Writer
	root     string
	scrubber *Scrubber
	written  int64
	files    []FileInfo
	paths    map[string]struct{}
	closed   bool
	now      func() time.Time
}

// FileInfo describes a file of the archive in the manifest.
type FileInfo struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// ArchiveOptions configures an Archive.
type ArchiveOptions struct {
	// Root is the directory of the archive every file is written into.
	Root string
	// Now returns the file modification time. time.Now if nil.
	Now func() time.Time
	// Dir is the directory of the temporary zip file. os.TempDir() if "".
	Dir string
}

// NewArchive returns an empty Archive. If its temporary file can't be
// created, writes and Close return the error.
func NewArchive(opts ArchiveOptions) *Archive {
	a := &Archive{
		root:     strings.Trim(opts.Root, "/"),
		scrubber: NewScrubber(),
		paths:    map[string]struct{}{},
		now:      opts.Now,
	}
	if a.now == nil {
		a.now = time.Now
	}
	a.file, a.err = os.CreateTemp(opts.Dir, "datadog-operator-flare-*.zip")
	if a.err != nil {
		a.err = fmt.Errorf("unable to create the flare archive: %w", a.err)
		a.zw = zip.NewWriter(io.Discard)
		return a
	}
	a.zw = zip.NewWriter(a.file)
	return a
}

// Scrubber returns the scrubber of the archive.
func (a *Archive) Scrubber() *Scrubber {
	return a.scrubber
}

// AddText scrubs data and writes it to name.
func (a *Archive) AddText(name string, data []byte) error {
	return a.write(name, a.scrubber.ScrubBytes(data))
}

// AddYAML redacts and scrubs obj and writes it as YAML to name.
func (a *Archive) AddYAML(name string, obj any) error {
	redactedObj, err := RedactObject(obj)
	if err != nil {
		return fmt.Errorf("unable to serialize %s: %w", name, err)
	}
	data, err := yaml.Marshal(redactedObj)
	if err != nil {
		return fmt.Errorf("unable to serialize %s: %w", name, err)
	}
	return a.AddText(name, data)
}

func (a *Archive) write(name string, data []byte) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return ErrArchiveClosed
	}
	if a.err != nil {
		return a.err
	}

	name = a.uniquePath(name)

	w, err := a.zw.CreateHeader(&zip.FileHeader{
		Name:     path.Join(a.root, name),
		Method:   zip.Deflate,
		Modified: a.now(),
	})
	if err != nil {
		return err
	}
	if _, err := w.Write(data); err != nil {
		return err
	}
	a.written += int64(len(data))
	a.files = append(a.files, FileInfo{Path: name, Size: int64(len(data))})
	return nil
}

// uniquePath returns a clean, relative path that is not used yet.
func (a *Archive) uniquePath(name string) string {
	name = strings.TrimLeft(path.Clean("/"+name), "/")
	candidate := name
	for i := 1; ; i++ {
		if _, used := a.paths[candidate]; !used {
			a.paths[candidate] = struct{}{}
			return candidate
		}
		ext := path.Ext(name)
		candidate = fmt.Sprintf("%s-%d%s", strings.TrimSuffix(name, ext), i, ext)
	}
}

// Close writes the manifest and returns the path of the zip archive, which the
// caller removes. On error, the archive is removed. Writes after Close fail
// with ErrArchiveClosed.
func (a *Archive) Close(manifest *Manifest) (archivePath string, err error) {
	defer func() {
		if err != nil && !errors.Is(err, ErrArchiveClosed) {
			a.Discard()
		}
	}()
	if manifest != nil {
		a.mu.Lock()
		manifest.Files = append([]FileInfo(nil), a.files...)
		sort.Slice(manifest.Files, func(i, j int) bool { return manifest.Files[i].Path < manifest.Files[j].Path })
		manifest.TotalBytes = a.written
		a.mu.Unlock()

		data, err := json.MarshalIndent(manifest, "", "  ")
		if err != nil {
			return "", err
		}
		if err := a.write(ManifestFile, a.scrubber.ScrubBytes(data)); err != nil {
			return "", err
		}
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return "", ErrArchiveClosed
	}
	a.closed = true
	if a.err != nil {
		return "", a.err
	}
	if err := a.zw.Close(); err != nil {
		return "", err
	}
	if err := a.file.Close(); err != nil {
		return "", err
	}
	return a.file.Name(), nil
}

// Discard closes and removes the archive file. Use it when the archive is
// not closed, for example after a failure.
func (a *Archive) Discard() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.closed = true
	if a.file != nil {
		_ = a.file.Close()
		_ = os.Remove(a.file.Name())
	}
}

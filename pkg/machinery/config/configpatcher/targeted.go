// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package configpatcher

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	jsonpatch "github.com/evanphx/json-patch"
	"go.yaml.in/yaml/v4"

	coreconfig "github.com/siderolabs/talos/pkg/machinery/config"
	"github.com/siderolabs/talos/pkg/machinery/config/config"
	"github.com/siderolabs/talos/pkg/machinery/config/configloader"
	"github.com/siderolabs/talos/pkg/machinery/config/container"
	"github.com/siderolabs/talos/pkg/machinery/config/encoder"
)

// TargetedJSONPatch is a JSON Patch for one document of the machine configuration.
type TargetedJSONPatch struct {
	target documentTarget
	ops    jsonpatch.Patch
}

// documentTarget selects a document. The name is empty if the kind is enough.
type documentTarget struct {
	kind, name string
}

func (t documentTarget) String() string {
	if t.name == "" {
		return t.kind
	}

	return t.kind + "/" + t.name
}

func (t documentTarget) matches(doc config.Document) bool {
	if doc.Kind() != t.kind {
		return false
	}

	if t.name == "" {
		return true
	}

	named, ok := doc.(config.NamedDocument)

	return ok && named.Name() == t.name
}

type targetSpec struct {
	Kind string    `yaml:"kind"`
	Name yaml.Node `yaml:"name"`
}

func (t targetSpec) parse() (documentTarget, error) {
	if t.Kind == "" {
		return documentTarget{}, errors.New("targeted JSON Patch requires target.kind")
	}

	// An unset template variable must not select a document that the user did not name.
	if !t.Name.IsZero() && (t.Name.Value == "" || t.Name.ShortTag() == "!!null") {
		return documentTarget{}, fmt.Errorf("target.name for %q is empty: set it, or leave it out to patch the only document of this kind", t.Kind)
	}

	return documentTarget{kind: t.Kind, name: t.Name.Value}, nil
}

func loadTargetedPatch(data []byte) (TargetedJSONPatch, bool, error) {
	var spec struct {
		Target *targetSpec `yaml:"target"`
		Patch  patch       `yaml:"patch"`
	}

	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)

	err := dec.Decode(&spec)
	if spec.Target == nil && spec.Patch == nil {
		return TargetedJSONPatch{}, false, nil
	}

	if err != nil {
		return TargetedJSONPatch{}, true, fmt.Errorf("a JSON Patch for one document consists of target.kind, an optional target.name and a patch array: %w", err)
	}

	if spec.Target == nil || spec.Patch == nil {
		return TargetedJSONPatch{}, true, errors.New("targeted JSON Patch requires target.kind and a patch array")
	}

	target, err := spec.Target.parse()
	if err != nil {
		return TargetedJSONPatch{}, true, err
	}

	if err = dec.Decode(new(yaml.Node)); !errors.Is(err, io.EOF) {
		return TargetedJSONPatch{}, true, errors.New("use a separate patch argument for each targeted JSON Patch")
	}

	raw, err := json.Marshal(spec.Patch)
	if err != nil {
		return TargetedJSONPatch{}, true, fmt.Errorf("encoding JSON Patch for %q: %w", target, err)
	}

	ops, err := jsonpatch.DecodePatch(raw)
	if err != nil {
		return TargetedJSONPatch{}, true, fmt.Errorf("decoding JSON Patch for %q: %w", target, err)
	}

	return TargetedJSONPatch{target: target, ops: ops}, true, nil
}

func (p TargetedJSONPatch) apply(cfg coreconfig.Provider) (coreconfig.Provider, error) {
	docs := cfg.Documents()
	selected := -1

	for i, doc := range docs {
		if !p.target.matches(doc) {
			continue
		}

		if selected >= 0 {
			return nil, fmt.Errorf("JSON Patch target %q matches multiple documents, specify a unique name", p.target)
		}

		selected = i
	}

	if selected < 0 {
		return nil, fmt.Errorf("no document matches JSON Patch target %q", p.target)
	}

	patched, err := p.update(docs[selected])
	if err != nil {
		return nil, fmt.Errorf("patching %q: %w", p.target, err)
	}

	docs[selected] = patched

	result, err := container.New(docs...)
	if err != nil {
		return nil, fmt.Errorf("replacing %q with the patched document: %w", p.target, err)
	}

	return result, nil
}

// update starts from the typed document, not from the YAML text. In the text, a label can be a plain
// 1.30 or 2026-12-31, which JSON would turn into 1.3 or a timestamp.
func (p TargetedJSONPatch) update(doc config.Document) (config.Document, error) {
	data, err := encoder.NewEncoder(doc, encoder.WithComments(encoder.CommentsDisabled)).Encode()
	if err != nil {
		return nil, fmt.Errorf("encoding the document: %w", err)
	}

	// Decode with the same YAML version used by the machine configuration
	// loader. YAML 1.1 would turn strings such as "on" into booleans.
	var fields map[string]any
	if err = yaml.Unmarshal(data, &fields); err != nil {
		return nil, fmt.Errorf("reading the document: %w", err)
	}

	raw, err := json.Marshal(fields)
	if err != nil {
		return nil, fmt.Errorf("converting the document to JSON: %w", err)
	}

	patched, err := p.ops.Apply(raw)
	if err != nil {
		return nil, fmt.Errorf("applying JSON Patch: %w", err)
	}

	// JSON is a subset of YAML
	result, err := configloader.NewFromBytes(patched)
	if err != nil {
		return nil, fmt.Errorf("loading the patched document: %w", err)
	}

	if documents := result.Documents(); len(documents) == 1 {
		return documents[0], nil
	}

	return nil, errors.New("the patch leaves no document")
}

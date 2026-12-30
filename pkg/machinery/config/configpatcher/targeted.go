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
)

type documentTarget struct {
	Kind string `yaml:"kind"`
	Name string `yaml:"name,omitempty"`
}

type targetedPatch struct {
	target documentTarget
	ops    jsonpatch.Patch
}

func loadTargetedPatch(data []byte) (targetedPatch, bool, error) {
	var spec struct {
		Target *documentTarget `yaml:"target"`
		Patch  patch           `yaml:"patch"`
	}

	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)

	err := dec.Decode(&spec)
	if spec.Target == nil && spec.Patch == nil {
		return targetedPatch{}, false, nil
	}

	if err != nil {
		return targetedPatch{}, true, fmt.Errorf("decoding targeted JSON Patch: %w", err)
	}

	if spec.Target == nil || spec.Target.Kind == "" || spec.Patch == nil {
		return targetedPatch{}, true, errors.New("targeted JSON Patch requires target.kind and a patch array")
	}

	if err = dec.Decode(new(yaml.Node)); !errors.Is(err, io.EOF) {
		return targetedPatch{}, true, errors.New("use a separate patch argument for each targeted JSON Patch")
	}

	raw, err := json.Marshal(spec.Patch)
	if err != nil {
		return targetedPatch{}, true, fmt.Errorf("encoding JSON Patch for %q: %w", spec.Target.Kind, err)
	}

	ops, err := jsonpatch.DecodePatch(raw)
	if err != nil {
		return targetedPatch{}, true, fmt.Errorf("decoding JSON Patch for %q: %w", spec.Target.Kind, err)
	}

	return targetedPatch{target: *spec.Target, ops: ops}, true, nil
}

func (t documentTarget) matches(doc *yaml.Node) (bool, error) {
	var identity struct {
		documentTarget `yaml:",inline"`
		Version        string `yaml:"version"`
	}

	if err := doc.Decode(&identity); err != nil {
		return false, fmt.Errorf("reading JSON Patch document identity at line %d: %w", doc.Line, err)
	}

	if identity.Kind == "" && (identity.Version == "v1alpha1" || hasLegacyFields(doc)) {
		identity.Kind = "v1alpha1"
	}

	return identity.Kind == t.Kind && (t.Name == "" || identity.Name == t.Name), nil
}

// The configuration decoder also accepts a legacy document without version.
func hasLegacyFields(doc *yaml.Node) bool {
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return false
	}

	for i := 0; i < len(root.Content); i += 2 {
		switch root.Content[i].Value {
		case "machine", "cluster", "debug", "persist":
			return true
		}
	}

	return false
}

func (p targetedPatch) apply(data []byte) ([]byte, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))

	var docs []*yaml.Node
	var selected *yaml.Node

	for {
		doc := new(yaml.Node)
		if err := dec.Decode(doc); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, fmt.Errorf("reading documents for JSON Patch: %w", err)
		}

		docs = append(docs, doc)

		match, err := p.target.matches(doc)
		if err != nil {
			return nil, err
		}

		if !match {
			continue
		}

		if selected != nil {
			return nil, fmt.Errorf("JSON Patch target %s/%s matches multiple documents, specify a unique name", p.target.Kind, p.target.Name)
		}

		selected = doc
	}

	if selected == nil {
		return nil, fmt.Errorf("no document matches JSON Patch target %s/%s", p.target.Kind, p.target.Name)
	}

	if err := p.update(selected); err != nil {
		return nil, fmt.Errorf("patching %s/%s: %w", p.target.Kind, p.target.Name, err)
	}

	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)

	for _, doc := range docs {
		if err := enc.Encode(doc); err != nil {
			return nil, fmt.Errorf("encoding document at line %d: %w", doc.Line, err)
		}
	}

	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("finishing patched configuration: %w", err)
	}

	return out.Bytes(), nil
}

func (p targetedPatch) update(doc *yaml.Node) error {
	// Decode with the same YAML version used by the machine configuration
	// loader. YAML 1.1 would turn strings such as "on" into booleans.
	var fields map[string]any
	if err := doc.Decode(&fields); err != nil {
		return fmt.Errorf("reading selected document: %w", err)
	}

	raw, err := json.Marshal(fields)
	if err != nil {
		return fmt.Errorf("encoding selected document: %w", err)
	}

	patched, err := p.ops.Apply(raw)
	if err != nil {
		return fmt.Errorf("applying JSON Patch: %w", err)
	}

	var result map[string]any
	if err := yaml.Unmarshal(patched, &result); err != nil {
		return fmt.Errorf("decoding patched document: %w", err)
	}

	if err := doc.Content[0].Encode(result); err != nil {
		return fmt.Errorf("encoding patched document: %w", err)
	}

	return nil
}

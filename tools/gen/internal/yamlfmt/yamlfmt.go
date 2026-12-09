// Package yamlfmt re-encodes YAML documents in the canonical form used for
// api/openapi.yaml: yaml.v3 Node round trip, 2-space indent, key order and
// comments preserved. The generator edits the spec through the same Node
// API, so a spec kept in this form produces minimal diffs when edited.
package yamlfmt

import (
	"bytes"
	"errors"
	"fmt"
	"io"

	"gopkg.in/yaml.v3"
)

// Indent is the canonical indentation width.
const Indent = 2

// Format returns src in canonical form. Format(Format(x)) == Format(x).
func Format(src []byte) ([]byte, error) {
	dec := yaml.NewDecoder(bytes.NewReader(src))
	var docs []*yaml.Node
	for {
		var n yaml.Node
		err := dec.Decode(&n)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("yamlfmt: decode: %w", err)
		}
		docs = append(docs, &n)
	}
	return Encode(docs...)
}

// Encode writes nodes in canonical form.
func Encode(docs ...*yaml.Node) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(Indent)
	for _, d := range docs {
		if err := enc.Encode(d); err != nil {
			return nil, fmt.Errorf("yamlfmt: encode: %w", err)
		}
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("yamlfmt: encode: %w", err)
	}
	return buf.Bytes(), nil
}

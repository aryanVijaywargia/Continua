package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"gopkg.in/yaml.v3"
)

// yamlToJSON converts one YAML document to JSON with the keys in order. It takes only what
// means the same in both, because a policy must not say something else than its file: a number
// has to be a JSON number and keeps its digits, and on, yes and dates are strings. It refuses
// 010, 0x1F and 1_000, which YAML reads as other numbers, a key that is there twice, and
// anchors, merges and tags. JSON is YAML too.
func yamlToJSON(text []byte) (json.RawMessage, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(text))
	var document yaml.Node
	if err := decoder.Decode(&document); errors.Is(err, io.EOF) {
		return nil, errors.New("the file is empty")
	} else if err != nil {
		return nil, err
	}
	if err := decoder.Decode(new(yaml.Node)); err == nil {
		return nil, errors.New("the file has more than one YAML document")
	} else if !errors.Is(err, io.EOF) {
		return nil, err
	}
	var out bytes.Buffer
	if err := writeJSONNode(&out, document.Content[0]); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func writeJSONNode(out *bytes.Buffer, n *yaml.Node) error {
	switch {
	case n.Kind == yaml.AliasNode || n.Anchor != "":
		return fmt.Errorf("line %d: anchors and aliases are not supported", n.Line)
	case n.Style&yaml.TaggedStyle != 0:
		return fmt.Errorf("line %d: the tag %s is not supported", n.Line, n.Tag)
	}
	switch n.Kind {
	case yaml.MappingNode:
		return writeJSONObject(out, n)
	case yaml.SequenceNode:
		out.WriteByte('[')
		for i, element := range n.Content {
			if i > 0 {
				out.WriteByte(',')
			}
			if err := writeJSONNode(out, element); err != nil {
				return err
			}
		}
		out.WriteByte(']')
		return nil
	}
	plain := n.Style&(yaml.SingleQuotedStyle|yaml.DoubleQuotedStyle|yaml.LiteralStyle|yaml.FoldedStyle) == 0
	var number json.Number
	if plain && json.Unmarshal([]byte(n.Value), &number) == nil && number != "" {
		out.WriteString(n.Value)
		return nil
	}
	switch n.ShortTag() {
	case "!!null":
		out.WriteString("null")
	case "!!bool":
		out.WriteString(strings.ToLower(n.Value))
	case "!!int", "!!float":
		return fmt.Errorf("line %d: write the number %s as in JSON, or in quotes for a text", n.Line, n.Value)
	default:
		return writeJSONText(out, n.Value)
	}
	return nil
}

func writeJSONObject(out *bytes.Buffer, n *yaml.Node) error {
	out.WriteByte('{')
	seen := map[string]bool{}
	for i := 0; i < len(n.Content); i += 2 {
		key, value := n.Content[i], n.Content[i+1]
		switch {
		case key.Kind != yaml.ScalarNode || key.Tag == "!!merge" || key.Anchor != "" || key.Style&yaml.TaggedStyle != 0:
			return fmt.Errorf("line %d: a key must be a plain text", key.Line)
		case seen[key.Value]:
			return fmt.Errorf("line %d: the key %q is there twice", key.Line, key.Value)
		}
		seen[key.Value] = true
		if i > 0 {
			out.WriteByte(',')
		}
		if err := writeJSONText(out, key.Value); err != nil {
			return err
		}
		out.WriteByte(':')
		if err := writeJSONNode(out, value); err != nil {
			return err
		}
	}
	out.WriteByte('}')
	return nil
}

func writeJSONText(out *bytes.Buffer, text string) error {
	encoded, err := json.Marshal(text)
	if err != nil {
		return err
	}
	out.Write(encoded)
	return nil
}

// jsonToYAML converts JSON to YAML that yamlToJSON reads back as the same JSON.
func jsonToYAML(text json.RawMessage) ([]byte, error) {
	var document yaml.Node
	if err := yaml.Unmarshal(text, &document); err != nil {
		return nil, fmt.Errorf("convert the policy to YAML: %w", err)
	}
	blockStyle(&document)
	var out bytes.Buffer
	encoder := yaml.NewEncoder(&out)
	encoder.SetIndent(2)
	if err := encoder.Encode(&document); err != nil {
		return nil, fmt.Errorf("convert the policy to YAML: %w", err)
	}
	return out.Bytes(), nil
}

// blockStyle drops the braces and brackets of JSON, and the quotes of the keys, which the
// encoder writes where a key needs them. The other texts keep their quotes, so that every YAML
// reader takes them as texts.
func blockStyle(n *yaml.Node) {
	n.Style &^= yaml.FlowStyle
	for i, child := range n.Content {
		if n.Kind == yaml.MappingNode && i%2 == 0 {
			child.Style = 0
		}
		blockStyle(child)
	}
}

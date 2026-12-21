package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestYAMLToJSON(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ in, want string }{
		{"b: 1\na: [x, \"y\"]\n", `{"b":1,"a":["x","y"]}`},
		{"on: on\nyes: no\n", `{"on":"on","yes":"no"}`},
		{"a: true\nb: False\nc: \"true\"\nd: 'null'\ne: ~\nf:\n", `{"a":true,"b":false,"c":"true","d":"null","e":null,"f":null}`},
		{"a: 9007199254740993\nb: 123456789012345678901234567890\nc: 1.10\nd: -1e400\n", `{"a":9007199254740993,"b":123456789012345678901234567890,"c":1.10,"d":-1e400}`},
		{"a: \"010\"\nb: 2026-12-22\nc: 1.2.3\nd: 30m\n", `{"a":"010","b":"2026-12-22","c":"1.2.3","d":"30m"}`},
		{"a: |\n  one\n  two\n123: x\n", `{"a":"one\ntwo\n","123":"x"}`},
		{`{"a": {"b": [1, "c"]}, "d": ">"}`, `{"a":{"b":[1,"c"]},"d":"\u003e"}`},
		{"---\na: {}\n", `{"a":{}}`},
	} {
		got, err := yamlToJSON([]byte(tt.in))
		require.NoError(t, err, tt.in)
		assert.Equal(t, tt.want, string(got), tt.in)
	}
	for _, tt := range []struct{ in, problem string }{
		{"", "is empty"},
		{"# only a comment\n", "is empty"},
		{"a: 1\n---\nb: 1\n", "more than one YAML document"},
		{"a: 1\nb: [\n", "yaml: "},
		{"a: 010\n", "line 1: write the number 010 as in JSON"},
		{"x: 1\na: 0x1F\n", "line 2: write the number 0x1F"},
		{"a: 1_000\n", "write the number 1_000"},
		{"a: +5\n", "write the number +5"},
		{"a: .inf\n", "write the number .inf"},
		{"a: 1\na: 2\n", `line 2: the key "a" is there twice`},
		{"a: {b: 1, b: 2}\n", `the key "b" is there twice`},
		{"a: &x 1\nb: *x\n", "line 1: anchors and aliases are not supported"},
		{"a: {<<: {b: 1}}\n", "a key must be a plain text"},
		{"? [a]\n: 1\n", "a key must be a plain text"},
		{"a: !!str 5\n", "the tag !!str is not supported"},
		{"a: !env HOME\n", "the tag !env is not supported"},
	} {
		_, err := yamlToJSON([]byte(tt.in))
		assert.ErrorContains(t, err, tt.problem, tt.in)
	}
}

func TestJSONToYAMLIsTheSameDocument(t *testing.T) {
	t.Parallel()
	const doc = `{"version":1,"servers":{"s":{"\u003c\u003c":{"a":1},"x":"😀 / \u2028\u0000","tools":[{"match":"*","on":"yes","n":9007199254740993,"f":1.10,"t":"010","b":true,"z":null,"e":[],"o":{},"true":1,"a: b":2,"":3,` +
		`"text":"a: b\n# c \u003c\u0026 \"é\" \\"}]},"010":{}}}`
	// The same document with escapes that YAML does not have.
	text, err := jsonToYAML([]byte(strings.NewReplacer("😀", `\ud83d\ude00`, "/", `\/`).Replace(doc)))
	require.NoError(t, err)
	got, err := yamlToJSON(text)
	require.NoError(t, err, string(text))
	assert.Equal(t, doc, string(got), string(text))
	assert.Contains(t, string(text), "\n  s:\n", "block style")
}

// What YAML cannot carry is printed as JSON, which apply sends as it is.
func TestThePolicyThatShowPrintsCanBeApplied(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		doc    string
		isJSON bool
	}{
		{`{"version": 1}`, false},
		{`{"` + strings.Repeat("k", 1100) + `": 1, "a": "\u0085\u007f"}`, false},
		{`{"a": 1, "a": 2}`, true}, // from another continua: Parse refuses it
	} {
		text := policyText([]byte(tt.doc))
		assert.Equal(t, tt.isJSON, json.Valid(text), string(text))
		read, err := readPolicyFile(bytes.NewReader(text), "-")
		require.NoError(t, err)
		if tt.isJSON {
			assert.Equal(t, string(text), string(read))
		} else {
			assert.JSONEq(t, tt.doc, string(read))
		}
	}
	// JSON with tabs and escapes is no YAML.
	const file = "{\n\t\"a\": \"\\ud83d\\ude00 \\/\"\n}\n"
	read, err := readPolicyFile(strings.NewReader(file), "-")
	require.NoError(t, err)
	assert.Equal(t, file, string(read))
}

// The commands work over HTTP on a running server, and say that the verdicts are not enforced.
func TestEnginePolicyCommands(t *testing.T) {
	setSQLiteServeTestEnv(t)
	_, server := startServerProcess(t)
	t.Setenv("CONTINUA_ENDPOINT", server)
	file := filepath.Join(t.TempDir(), "continua.policy.yaml")
	apply := func(text string) (string, error) {
		require.NoError(t, os.WriteFile(file, []byte(text), 0o600))
		return runCommand(t, nil, "engine", "policy", "apply", "-f", file)
	}
	const doc = `
version: 1
servers:
  payments:
    tools:
      - match: refund
        verdict: require_approval
        when: { path: $.id, op: "==", value: 9007199254740993 }
`
	out, err := apply(doc)
	require.NoError(t, err)
	assert.Contains(t, out, "Stored policy version 1.")
	assert.Contains(t, out, "warning: servers.payments.tools[0].verdict: Continua stores the verdict require_approval but does not enforce it yet")

	out, err = runCommand(t, nil, "engine", "policy", "test", "payments", "refund", `{"id": 9007199254740993}`)
	require.NoError(t, err)
	assert.Contains(t, out, "verdict: require_approval\neffect: write\nrule: servers.payments.tools[0]\npolicy version: 1\ngate timeout: 24h, then deny\n")
	assert.Contains(t, out, "does not enforce the verdicts yet")
	out, err = runCommand(t, nil, "engine", "policy", "test", "payments", "refund", `{"id": 9007199254740992}`)
	require.NoError(t, err)
	assert.Equal(t, "verdict: allow\neffect: write\nrule: none, a default decided\npolicy version: 1\n", out)

	shown, err := runCommand(t, nil, "engine", "policy", "show")
	require.NoError(t, err)
	out, err = runCommand(t, strings.NewReader(shown), "engine", "policy", "apply", "-f", "-")
	require.NoError(t, err, shown)
	assert.Contains(t, out, "No change: policy version 1 has this document.")

	_, err = apply(strings.Replace(doc, "verdict:", "verdct:", 1))
	assert.ErrorContains(t, err, "servers.payments.tools[0].verdct: unknown field")
	_, err = apply("a: 010")
	assert.ErrorContains(t, err, "continua.policy.yaml: line 1: write the number 010")
	var active activePolicy
	assert.Equal(t, http.StatusOK, engineRequest(t, http.MethodGet, server+"/v1/policy", "", &active))
	assert.Equal(t, int64(1), active.Version)
}

func TestEnginePolicyWithoutAServer(t *testing.T) {
	t.Setenv("CONTINUA_ENDPOINT", "http://127.0.0.1:1")
	_, err := runCommand(t, nil, "engine", "policy", "show")
	assert.ErrorContains(t, err, "no answer from Continua at http://127.0.0.1:1")
}

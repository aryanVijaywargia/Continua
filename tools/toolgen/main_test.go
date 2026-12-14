package main

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The checked-in registry is what the bundled spec generates (make generate).
func TestRegistryMatchesTheSpec(t *testing.T) {
	t.Parallel()
	spec, err := os.ReadFile("../../contracts/openapi/openapi.bundle.yaml")
	require.NoError(t, err)
	want, err := generate(spec)
	require.NoError(t, err)
	got, err := os.ReadFile("../../internal/tools/registry_gen.go")
	require.NoError(t, err)
	assert.Equal(t, string(want), string(got), "run make generate")
}

// specWith returns a spec with one tagged operation, POST /api/things/{id}, whose body
// property filter has the schema filter and whose answer is thingPage.
func specWith(filter string) []byte {
	return []byte(`openapi: 3.1.0
paths:
  /api/things/{id}:
    parameters:
      - name: id
        in: path
        required: true
        description: The thing's id.
        schema: {type: string, format: uuid}
    post:
      x-continua-tool:
        name: find_things
        description: Find things.
        readOnly: true
        maxResultBytes: 1000
      parameters:
        - $ref: '#/components/parameters/ProjectId'
        - name: kind
          in: query
          schema: {type: string, enum: [a, b], examples: [a]}
      requestBody:
        content:
          application/json:
            schema:
              type: object
              required: [filter]
              properties:
                filter:
` + indent(filter, "                  ") + `
      responses:
        '200':
          content:
            application/json:
              schema: {$ref: '#/components/schemas/ThingPage'}
components:
  parameters:
    ProjectId: {name: project_id, in: query, schema: {type: string}}
  schemas:
` + indent(thingPage, "    "))
}

func indent(text, prefix string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	for i := range lines {
		lines[i] = prefix + lines[i]
	}
	return strings.Join(lines, "\n")
}

// filters is a body property in the shape of the search filters: an array of flat
// objects whose value takes any JSON.
const filters = `type: array
items:
  type: object
  required: [field, op]
  properties:
    field: {type: string, enum: [status, name]}
    op: {type: string, enum: [eq, in]}
    value: {description: Any JSON value.}`

// thingPage is an answer with entities and payloads through a $ref, an allOf, the items
// of an array and a recursive schema.
const thingPage = `ThingPage:
  type: object
  properties:
    things: {type: array, items: {$ref: '#/components/schemas/Thing'}}
    detail:
      allOf:
        - $ref: '#/components/schemas/Span'
        - type: object
          properties:
            output: {x-continua-untrusted: span.output}
Thing:
  type: object
  x-continua-entity: trace
  properties:
    id: {type: string}
    children: {type: array, items: {$ref: '#/components/schemas/Thing'}}
Span:
  type: object
  x-continua-entity: span
  properties:
    trace_id: {type: string}
    span_id: {type: string}`

func TestParse(t *testing.T) {
	t.Parallel()
	tools, err := parse(specWith(filters))
	require.NoError(t, err)
	require.Len(t, tools, 1)
	got := tools[0]
	assert.Equal(t, "find_things", got.name)
	assert.Equal(t, "POST", got.method)
	assert.Equal(t, "/api/things/{id}", got.path)
	assert.Equal(t, []string{"id"}, got.pathParams)
	assert.Equal(t, []string{"kind"}, got.queryParams, "project_id is no input")
	assert.Equal(t, []string{"filter"}, got.bodyParams)
	assert.JSONEq(t, `{
		"type": "object", "additionalProperties": false, "required": ["filter", "id"],
		"properties": {
			"id": {"type": "string", "format": "uuid", "description": "The thing's id."},
			"kind": {"type": "string", "enum": ["a", "b"]},
			"filter": {"type": "array", "items": {
				"type": "object", "additionalProperties": false, "required": ["field", "op"],
				"properties": {
					"field": {"type": "string", "enum": ["status", "name"]},
					"op": {"type": "string", "enum": ["eq", "in"]},
					"value": {"description": "Any JSON value."}
				}
			}}
		}
	}`, string(got.inputSchema))
	assert.Equal(t, []located{
		{label: "span", path: []string{"detail"}},
		{label: "trace", path: []string{"things", "*"}},
	}, got.entities, "the walk of a recursive schema ends at its first repeat")
	assert.Equal(t, []located{{label: "span.output", path: []string{"detail", "output"}}}, got.untrusted)
}

// A tool input must be flat, and the extension complete; an entity must carry the ids
// of its link.
func TestParse_Rejects(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, spec, wantErr string
	}{
		{
			name:    "oneOf",
			spec:    string(specWith("oneOf: [{type: string}, {type: integer}]")),
			wantErr: "oneOf makes a poor tool input",
		},
		{
			name:    "an object inside an object",
			spec:    string(specWith("type: object\nproperties:\n  range: {type: object, properties: {from: {type: string}}}")),
			wantErr: "an object inside an object",
		},
		{
			name:    "a map",
			spec:    string(specWith("type: object\nadditionalProperties: {type: string}")),
			wantErr: "a map",
		},
		{
			name:    "a header parameter",
			spec:    strings.Replace(string(specWith(filters)), "in: query\n          schema: {type: string, enum", "in: header\n          schema: {type: string, enum", 1),
			wantErr: "a header parameter cannot be a tool input",
		},
		{
			name:    "an object in the query string",
			spec:    strings.Replace(string(specWith(filters)), "schema: {type: string, enum: [a, b], examples: [a]}", "schema: {type: object}", 1),
			wantErr: "a query parameter must be a scalar",
		},
		{
			name:    "a missing field",
			spec:    strings.Replace(string(specWith(filters)), "        readOnly: true\n", "", 1),
			wantErr: "needs name, description, readOnly and maxResultBytes",
		},
		{
			name:    "an unknown field",
			spec:    strings.Replace(string(specWith(filters)), "readOnly: true\n", "readOnly: true\n        hidden: true\n", 1),
			wantErr: `unknown field "hidden"`,
		},
		{
			name:    "a name that is not snake_case",
			spec:    strings.Replace(string(specWith(filters)), "name: find_things", "name: Find-Things", 1),
			wantErr: "not snake_case",
		},
		{
			name:    "two inputs of one name",
			spec:    strings.Replace(string(specWith(filters)), "filter:\n", "kind:\n", 1),
			wantErr: `two inputs are named "kind"`,
		},
		{
			name:    "a span without its span_id",
			spec:    strings.Replace(string(specWith(filters)), "    span_id: {type: string}", "", 1),
			wantErr: "a span entity needs the property span_id",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := parse([]byte(tc.spec))
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestParse_RejectsTwoOperationsOfOneName(t *testing.T) {
	t.Parallel()
	spec := string(specWith(filters))
	op := spec[strings.Index(spec, "    post:"):strings.Index(spec, "components:")]
	spec = strings.Replace(spec, "components:", strings.Replace(op, "    post:", "    put:", 1)+"components:", 1)
	_, err := parse([]byte(spec))
	require.Error(t, err)
	assert.Contains(t, err.Error(), `two operations are the tool "find_things"`)
}

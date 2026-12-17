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

// thingPage is an answer with entities and payloads through a $ref, an allOf and the
// items of an array.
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
    metadata: {type: object, x-continua-untrusted: thing.metadata}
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
	}, got.entities)
	assert.Equal(t, []located{
		{label: "span.output", path: []string{"detail", "output"}},
		{label: "thing.metadata", path: []string{"things", "*", "metadata"}},
	}, got.untrusted)
	assert.Empty(t, got.paging)
}

// The names of the inputs say how a tool pages. An offset without a limit, such as the
// character offset of a payload window, is no page.
func TestParse_Paging(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		inputs []string
		want   string
	}{
		{inputs: []string{"limit", "offset"}, want: "offset"},
		{inputs: []string{"limit", "after"}, want: "cursor"},
		{inputs: []string{"limit", "cursor"}, want: "cursor"},
		{inputs: []string{"offset", "max_chars"}, want: ""},
		{inputs: []string{"limit"}, want: ""},
	} {
		var params strings.Builder
		for _, name := range tc.inputs {
			params.WriteString("        - {name: " + name + ", in: query, schema: {type: string}}\n")
		}
		spec := strings.Replace(string(specWith(filters)), "      parameters:\n        - $ref", "      parameters:\n"+params.String()+"        - $ref", 1)
		tools, err := parse([]byte(spec))
		require.NoError(t, err)
		assert.Equal(t, tc.want, tools[0].paging, tc.inputs)

		// The dispatcher adds next_offset to an offset page only.
		spec = strings.Replace(spec, "things: {type: array", "next_offset: {type: integer}\n        things: {type: array", 1)
		_, err = parse([]byte(spec))
		if tc.want == "offset" {
			require.ErrorContains(t, err, "the answer has the property next_offset")
		} else {
			require.NoError(t, err)
		}
	}
}

// x-continua-payload-free names the values of an input that read no payload text.
func TestParse_PayloadInputs(t *testing.T) {
	t.Parallel()
	spec := strings.Replace(string(specWith(filters)), "          schema: {type: string, enum: [a, b], examples: [a]}\n", `          x-continua-payload-free: []
          schema: {type: string}
        - name: fields
          in: query
          x-continua-payload-free: [a]
          schema: {type: array, items: {type: string, enum: [a, b]}}
`, 1)
	tools, err := parse([]byte(spec))
	require.NoError(t, err)
	assert.Equal(t, []payloadInput{{name: "fields", free: []string{"a"}}, {name: "kind", free: []string{}}}, tools[0].payloadInputs)
	code, err := render(tools)
	require.NoError(t, err)
	assert.Contains(t, string(code), `{Name: "fields", Free: []string{"a"}},`)
	assert.Contains(t, string(code), `{Name: "kind"},`)
}

// x-continua-tool-value is a query argument that the tool always sends, and no input.
func TestParse_FixedValues(t *testing.T) {
	t.Parallel()
	const kind = "          schema: {type: string, enum: [a, b], examples: [a]}\n"
	spec := strings.Replace(string(specWith(filters)), kind, kind+`        - name: brief
          in: query
          x-continua-tool-value: true
          schema: {type: boolean}
`, 1)
	tools, err := parse([]byte(spec))
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"brief": "true"}, tools[0].fixed)
	assert.NotContains(t, string(tools[0].inputSchema), "brief")
	code, err := render(tools)
	require.NoError(t, err)
	assert.Contains(t, string(code), `"brief": "true",`)

	_, err = parse([]byte(strings.Replace(string(specWith(filters)), "        in: path\n", "        in: path\n        x-continua-tool-value: x\n", 1)))
	require.ErrorContains(t, err, "x-continua-tool-value needs a scalar query parameter")
}

// A tool input must be flat and name no project, and the extension complete. An entity
// must carry the ids of its link, free-form answer data must be marked untrusted, and
// an answer must leave the dispatcher's own fields free.
func TestParse_Rejects(t *testing.T) {
	t.Parallel()
	const (
		kind     = "schema: {type: string, enum: [a, b], examples: [a]}"
		metadata = "metadata: {type: object, x-continua-untrusted: thing.metadata}"
		things   = "things: {type: array"
	)
	for _, tc := range []struct {
		name string
		// filter is the schema of the body property, filters by default.
		filter string
		// old is replaced with new once in the spec.
		old, new string
		wantErr  string
	}{
		{name: "oneOf", filter: "oneOf: [{type: string}, {type: integer}]", wantErr: "oneOf is not a flat tool input"},
		{name: "patternProperties", filter: "{type: object, patternProperties: {'^x': {type: string}}}", wantErr: "patternProperties is not a flat tool input"},
		{name: "an object inside an object", filter: "{type: object, properties: {range: {type: object, properties: {from: {type: string}}}}}", wantErr: "an object inside an object"},
		{name: "a map", filter: "{type: object, additionalProperties: {type: string}}", wantErr: "a map"},
		{name: "a free-form object", filter: "{type: object}", wantErr: "an object without properties"},
		{name: "a header parameter", old: "name: kind\n          in: query", new: "name: kind\n          in: header", wantErr: "a header parameter cannot be a tool input"},
		{name: "an object in the query string", old: kind, new: "schema: {type: object, properties: {a: {type: string}}}", wantErr: "a query parameter must be a scalar"},
		{name: "objects in the query string", old: kind, new: "schema: {type: array, items: {type: object, properties: {a: {type: string}}}}", wantErr: "a query parameter must be a scalar"},
		{name: "project_id in the body", old: "                filter:\n", new: "                project_id: {type: string}\n                filter:\n", wantErr: "an input cannot be named project_id"},
		{name: "project_id in the path", old: "- name: id\n", new: "- name: project_id\n", wantErr: "an input cannot be named project_id"},
		{name: "include_payload", old: "- name: id\n", new: "- name: include_payload\n", wantErr: "an input cannot be named include_payload"},
		{name: "payload-free values that are no list", old: kind, new: kind + "\n          x-continua-payload-free: true", wantErr: "input kind: x-continua-payload-free: want a list of values"},
		{name: "payload-free values that are empty", old: kind, new: kind + "\n          x-continua-payload-free:", wantErr: "input kind: x-continua-payload-free: want a list of values"},
		{name: "payload-free values of a scalar", old: kind, new: kind + "\n          x-continua-payload-free: [a]", wantErr: "a is not a string in the enum of an array input"},
		{name: "a payload-free value outside the enum", old: kind, new: "schema: {type: array, items: {type: string, enum: [a, b]}}\n          x-continua-payload-free: [a, c]", wantErr: "c is not a string in the enum of an array input"},
		{name: "a required input without a payload-free value", old: "                filter:\n", new: "                filter:\n                  x-continua-payload-free: []\n", wantErr: "input filter: x-continua-payload-free: a required input needs a value"},
		{name: "two inputs of one name", old: "filter:\n", new: "kind:\n", wantErr: `two inputs are named "kind"`},
		{name: "a missing field", old: "        readOnly: true\n", wantErr: "needs name, description, readOnly and maxResultBytes"},
		{name: "an unknown field", old: "readOnly: true\n", new: "readOnly: true\n        hidden: true\n", wantErr: `unknown field "hidden"`},
		{name: "a name that is not snake_case", old: "name: find_things", new: "name: Find-Things", wantErr: "not snake_case"},
		{name: "a span without its span_id", old: "    span_id: {type: string}", wantErr: "a span entity needs the property span_id"},
		{name: "a run without its trace_id", old: "x-continua-entity: trace", new: "x-continua-entity: run", wantErr: "a run entity needs the property trace_id"},
		{name: "an unmarked object", old: metadata, new: "metadata: {type: object}", wantErr: "things.*.metadata holds free-form data"},
		{name: "an unmarked open object", old: metadata, new: "metadata: {type: object, properties: {a: {type: string}}, additionalProperties: true}", wantErr: "things.*.metadata holds free-form data"},
		{name: "an unmarked value of any type", old: metadata, new: "metadata: {description: Any JSON.}", wantErr: "things.*.metadata holds free-form data"},
		{name: "an unmarked open composition", old: metadata, new: "metadata: {allOf: [{type: object, properties: {a: {type: string}}}], additionalProperties: true}", wantErr: "things.*.metadata holds free-form data"},
		{name: "an unmarked object with open names", old: metadata, new: "metadata: {type: object, properties: {a: {type: string}}, patternProperties: {'^x': {type: string}}}", wantErr: "things.*.metadata holds free-form data"},
		{name: "an unmarked array of any items", old: metadata, new: "metadata: {type: array, items: true}", wantErr: "things.*.metadata holds free-form data"},
		{name: "an unmarked property of any type", old: metadata, new: "metadata: true", wantErr: "things.*.metadata holds free-form data"},
		{name: "a mark that names no source", old: metadata, new: "metadata: {type: object, x-continua-untrusted: true}", wantErr: "x-continua-untrusted must name the source"},
		{name: "a mark with an empty source", old: metadata, new: "metadata: {type: object, x-continua-untrusted: ''}", wantErr: "x-continua-untrusted must name the source"},
		{name: "an unmarked second answer", old: "components:\n", new: "        '202':\n          content:\n            application/json:\n              schema: {type: object}\ncomponents:\n", wantErr: "the answer field (the root) holds free-form data"},
		{name: "an array as the answer", old: "schema: {$ref: '#/components/schemas/ThingPage'}", new: "schema: {type: array, items: {$ref: '#/components/schemas/Thing'}}", wantErr: "the answer must be an object"},
		{name: "an answer that is not JSON", old: "components:\n", new: "        '206':\n          content:\n            text/csv: {schema: {type: string}}\ncomponents:\n", wantErr: "the 206 answer must be application/json only"},
		{name: "not at the body root", old: "              required: [filter]\n", new: "              required: [filter]\n              not: {required: [other]}\n", wantErr: "the request body must be one object"},
		{name: "patternProperties at the body root", old: "              required: [filter]\n", new: "              required: [filter]\n              patternProperties: {'^x': {type: string}}\n", wantErr: "the request body must be one object"},
		{name: "a read-only PUT", old: "    post:\n", new: "    put:\n", wantErr: "a PUT operation cannot be readOnly"},
		{name: "a read-only PATCH", old: "    post:\n", new: "    patch:\n", wantErr: "a PATCH operation cannot be readOnly"},
		{name: "a read-only DELETE", old: "    post:\n", new: "    delete:\n", wantErr: "a DELETE operation cannot be readOnly"},
		{name: "a recursive answer", old: metadata, new: "children: {type: array, items: {$ref: '#/components/schemas/Thing'}}", wantErr: "things.*.children.* is recursive"},
		{name: "truncated in the answer", old: things, new: "truncated: {type: boolean}\n        " + things, wantErr: "the answer has the property truncated"},
		{name: "content_trust in the answer", old: things, new: "content_trust: {type: string}\n        " + things, wantErr: "the answer has the property content_trust"},
		{name: "url on an entity", old: metadata, new: "url: {type: string}", wantErr: "a trace entity has the property url"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			filter := tc.filter
			if filter == "" {
				filter = filters
			}
			spec := string(specWith(filter))
			require.Contains(t, spec, tc.old)
			_, err := parse([]byte(strings.Replace(spec, tc.old, tc.new, 1)))
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}

func TestParse_RejectsTwoOperationsOfOneName(t *testing.T) {
	t.Parallel()
	spec := string(specWith(filters))
	op := spec[strings.Index(spec, "    post:"):strings.Index(spec, "components:")]
	spec = strings.Replace(spec, "components:", strings.NewReplacer("    post:", "    put:", "readOnly: true", "readOnly: false").Replace(op)+"components:", 1)
	_, err := parse([]byte(spec))
	require.Error(t, err)
	assert.Contains(t, err.Error(), `two operations are the tool "find_things"`)
}

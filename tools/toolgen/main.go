// Command toolgen writes the tool registry, internal/tools/registry_gen.go, from the
// bundled OpenAPI spec. make generate runs it after it bundles the spec:
//
//	go run ./tools/toolgen contracts/openapi/openapi.bundle.yaml internal/tools/registry_gen.go
//
// An operation becomes a tool when it carries x-continua-tool:
//
//	x-continua-tool:
//	  name: list_spans       # snake_case, unique, at most 64 characters
//	  description: ...       # what the tool returns, written for a model
//	  readOnly: true         # GET or POST only
//	  maxResultBytes: 32000  # the cap on a shaped result
//
// The tool's input is one object: the operation's path and query parameters, and the
// properties of its JSON request body. The project_id query parameter is no input,
// because the dispatcher sets the project, and no other input may be named project_id or
// include_payload, which the MCP server adds. Generation fails when the input is not
// flat: a composition (oneOf, anyOf, allOf, not, if) or a pattern keyword anywhere in
// it, an object inside an object, an object without properties, a map
// (additionalProperties), an object in the path or the query string, or a header or
// cookie parameter.
//
// x-continua-tool-value on a query parameter is the value that the tool always sends. The
// parameter is no input then.
//
// x-continua-payload-free on a parameter or a body property marks an input that reads
// payload text. It lists the values that read none: some of the enum of an array, or []
// for an input that a caller without payloads cannot use, which cannot be a required one.
// Generation cannot tell which inputs read payload text: mark those by hand.
//
// A tool that takes limit and offset pages by offset; one that takes limit and after or
// cursor pages by cursor. The dispatcher continues a cut page with them.
//
// Two schema extensions shape the answers. x-continua-entity (trace, span, session or run)
// on a schema marks the objects that get a url deep link: a trace or a session needs an
// id property, a span trace_id and span_id, and an engine run id and trace_id.
// x-continua-untrusted on a property names the source of ingested data, such as
// span.output, which reaches a model in an envelope that marks it untrusted. A source that ends in .error or .error_message is error text:
// MCP returns the start of it, and leaves every other marked field out until a client
// asks for payloads. Generation checks every 2xx answer, and fails when one is not
// application/json; when it is recursive, because a path cannot name every level of it;
// when it holds free-form data (an object without properties or with additional ones, or
// a value of any type) that is not marked untrusted; or when it has a field that the
// dispatcher adds: truncated, content_trust and omitted_payloads at the root, next_offset
// at the root of a tool that pages by offset, url on an entity. It cannot tell which
// plain strings hold free text, such as an error message: mark those by hand.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/format"
	"maps"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: toolgen <bundled OpenAPI spec> <output Go file>")
		os.Exit(2)
	}
	if err := run(os.Args[1], os.Args[2]); err != nil {
		fmt.Fprintln(os.Stderr, "toolgen:", err)
		os.Exit(1)
	}
}

func run(specPath, outPath string) error {
	spec, err := os.ReadFile(specPath)
	if err != nil {
		return err
	}
	code, err := generate(spec)
	if err != nil {
		return err
	}
	return os.WriteFile(outPath, code, 0o644)
}

type node = map[string]any

// tool is one registry entry, as tools.Tool holds it.
type tool struct {
	name, description   string
	readOnly            bool
	maxResultBytes      int
	method, path        string
	pathParams          []string
	queryParams         []string
	fixed               map[string]string
	bodyParams          []string
	inputSchema         []byte
	paging              string
	payloadInputs       []payloadInput
	entities, untrusted []located
}

// payloadInput is an input that reads payload text, with the values that read none.
type payloadInput struct {
	name string
	free []string
}

// located is an entity kind or an untrusted source, and where the answer holds it.
type located struct {
	label string
	path  []string
}

// generate returns the Go source of the registry for the bundled spec.
func generate(spec []byte) ([]byte, error) {
	tools, err := parse(spec)
	if err != nil {
		return nil, err
	}
	return render(tools)
}

// parse returns the spec's tools, sorted by name.
func parse(spec []byte) ([]tool, error) {
	var root node
	if err := yaml.Unmarshal(spec, &root); err != nil {
		return nil, fmt.Errorf("parse the spec: %w", err)
	}
	d := &doc{root: root}
	paths, _ := root["paths"].(node)
	var tools []tool
	for _, path := range slices.Sorted(maps.Keys(paths)) {
		item, _ := paths[path].(node)
		for _, method := range []string{"get", "put", "post", "delete", "patch"} {
			op, ok := item[method].(node)
			if !ok || op["x-continua-tool"] == nil {
				continue
			}
			t, err := d.tool(path, method, item, op)
			if err != nil {
				return nil, fmt.Errorf("%s %s: %w", strings.ToUpper(method), path, err)
			}
			tools = append(tools, t)
		}
	}
	slices.SortFunc(tools, func(a, b tool) int { return strings.Compare(a.name, b.name) })
	for i := 1; i < len(tools); i++ {
		if tools[i].name == tools[i-1].name {
			return nil, fmt.Errorf("two operations are the tool %q", tools[i].name)
		}
	}
	return tools, nil
}

// doc is the parsed spec.
type doc struct{ root node }

// deref follows a $ref to its target. Keys beside the $ref, such as a description,
// override the target's.
func (d *doc) deref(n node) (node, error) {
	for {
		ref, ok := n["$ref"].(string)
		if !ok {
			return n, nil
		}
		target, err := d.pointer(ref)
		if err != nil {
			return nil, err
		}
		merged := maps.Clone(target)
		for k, v := range n {
			if k != "$ref" {
				merged[k] = v
			}
		}
		n = merged
	}
}

// pointer returns the node that a local $ref such as #/components/schemas/Trace names.
func (d *doc) pointer(ref string) (node, error) {
	rest, ok := strings.CutPrefix(ref, "#/")
	if !ok {
		return nil, fmt.Errorf("$ref %s: only local references are supported", ref)
	}
	n := d.root
	for _, part := range strings.Split(rest, "/") {
		part = strings.NewReplacer("~1", "/", "~0", "~").Replace(part)
		next, ok := n[part].(node)
		if !ok {
			return nil, fmt.Errorf("$ref %s: no such node", ref)
		}
		n = next
	}
	return n, nil
}

var toolName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

func (d *doc) tool(path, method string, item, op node) (tool, error) {
	t, err := parseExtension(op["x-continua-tool"])
	if err != nil {
		return tool{}, err
	}
	t.method, t.path = strings.ToUpper(method), path
	// A read-only POST is a query with a body, such as a search.
	if t.readOnly && method != "get" && method != "post" {
		return tool{}, fmt.Errorf("tool %s: a %s operation cannot be readOnly", t.name, t.method)
	}
	if err := d.input(&t, item, op); err != nil {
		return tool{}, fmt.Errorf("tool %s: %w", t.name, err)
	}
	t.paging = paging(&t)
	if err := d.answer(&t, op); err != nil {
		return tool{}, fmt.Errorf("tool %s: %w", t.name, err)
	}
	return t, nil
}

// parseExtension reads x-continua-tool. Every field is required, and no other.
func parseExtension(v any) (tool, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return tool{}, fmt.Errorf("x-continua-tool: %w", err)
	}
	var ext struct {
		Name           *string `json:"name"`
		Description    *string `json:"description"`
		ReadOnly       *bool   `json:"readOnly"`
		MaxResultBytes *int    `json:"maxResultBytes"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&ext); err != nil {
		return tool{}, fmt.Errorf("x-continua-tool: %w", err)
	}
	switch {
	case ext.Name == nil || ext.Description == nil || ext.ReadOnly == nil || ext.MaxResultBytes == nil:
		return tool{}, errors.New("x-continua-tool needs name, description, readOnly and maxResultBytes")
	case !toolName.MatchString(*ext.Name):
		return tool{}, fmt.Errorf("x-continua-tool: name %q is not snake_case of at most 64 characters", *ext.Name)
	case strings.TrimSpace(*ext.Description) == "":
		return tool{}, errors.New("x-continua-tool: the description is empty")
	case *ext.MaxResultBytes <= 0:
		return tool{}, errors.New("x-continua-tool: maxResultBytes must be positive")
	}
	return tool{
		name:           *ext.Name,
		description:    strings.TrimSpace(*ext.Description),
		readOnly:       *ext.ReadOnly,
		maxResultBytes: *ext.MaxResultBytes,
	}, nil
}

// input builds the tool's input schema from the parameters and the JSON request body.
func (d *doc) input(t *tool, item, op node) error {
	properties := node{}
	var required []string
	add := func(name string, schema node, isRequired bool, input node) error {
		if name == "project_id" {
			return errors.New("an input cannot be named project_id: the dispatcher sets the project")
		}
		if name == "include_payload" {
			return errors.New("an input cannot be named include_payload: the MCP server adds it")
		}
		if _, ok := properties[name]; ok {
			return fmt.Errorf("two inputs are named %q", name)
		}
		properties[name] = schema
		if isRequired {
			required = append(required, name)
		}
		payloadFree, marked := input["x-continua-payload-free"]
		if !marked {
			return nil
		}
		free, err := freeValues(payloadFree, schema, isRequired)
		if err != nil {
			return fmt.Errorf("input %s: x-continua-payload-free: %w", name, err)
		}
		t.payloadInputs = append(t.payloadInputs, payloadInput{name: name, free: free})
		return nil
	}

	params, err := d.parameters(item, op)
	if err != nil {
		return err
	}
	for _, p := range params {
		name, _ := p["name"].(string)
		in, _ := p["in"].(string)
		raw, _ := p["schema"].(node)
		schema, err := d.flat(raw, false)
		if err != nil {
			return fmt.Errorf("parameter %s: %w", name, err)
		}
		items, _ := schema["items"].(node)
		if isObject(schema) || isObject(items) || (in == "path" && hasType(schema, "array")) {
			return fmt.Errorf("parameter %s: a %s parameter must be a scalar", name, in)
		}
		if description, ok := p["description"].(string); ok {
			schema["description"] = strings.TrimSpace(description)
		}
		if value, ok := p["x-continua-tool-value"]; ok {
			if in != "query" || isObject(schema) || hasType(schema, "array") {
				return fmt.Errorf("parameter %s: x-continua-tool-value needs a scalar query parameter", name)
			}
			if t.fixed == nil {
				t.fixed = map[string]string{}
			}
			t.fixed[name] = fmt.Sprint(value)
			continue
		}
		switch in {
		case "path":
			t.pathParams = append(t.pathParams, name)
		case "query":
			t.queryParams = append(t.queryParams, name)
		default:
			return fmt.Errorf("parameter %s: a %s parameter cannot be a tool input", name, in)
		}
		isRequired, _ := p["required"].(bool)
		if err := add(name, schema, isRequired || in == "path", p); err != nil {
			return err
		}
	}

	props, bodyRequired, err := d.body(op)
	if err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(props)) {
		raw, _ := props[name].(node)
		schema, err := d.flat(raw, false)
		if err != nil {
			return fmt.Errorf("body property %s: %w", name, err)
		}
		t.bodyParams = append(t.bodyParams, name)
		if err := add(name, schema, slices.Contains(bodyRequired, any(name)), raw); err != nil {
			return err
		}
	}

	slices.Sort(t.pathParams)
	slices.Sort(t.queryParams)
	slices.Sort(required)
	slices.SortFunc(t.payloadInputs, func(a, b payloadInput) int { return strings.Compare(a.name, b.name) })
	schema := node{"type": "object", "properties": properties, "additionalProperties": false}
	if len(required) > 0 {
		schema["required"] = required
	}
	t.inputSchema, err = json.Marshal(schema)
	return err
}

// freeValues reads x-continua-payload-free of the input with the given schema.
func freeValues(v any, schema node, isRequired bool) ([]string, error) {
	list, ok := v.([]any)
	if !ok {
		return nil, errors.New("want a list of values")
	}
	if len(list) == 0 && isRequired {
		return nil, errors.New("a required input needs a value that reads no payload text")
	}
	items, _ := schema["items"].(node)
	free := make([]string, len(list))
	for i, value := range list {
		name, isString := value.(string)
		if !isString || !hasType(schema, "array") || !slices.Contains(asList(items["enum"]), value) {
			return nil, fmt.Errorf("%v is not a string in the enum of an array input", value)
		}
		free[i] = name
	}
	return free, nil
}

// parameters returns the operation's parameters and those of its path item that the
// operation does not override, without project_id: the dispatcher sets the project.
func (d *doc) parameters(item, op node) ([]node, error) {
	var params []node
	seen := map[string]bool{}
	for _, list := range [][]any{asList(op["parameters"]), asList(item["parameters"])} {
		for _, raw := range list {
			ref, _ := raw.(node)
			p, err := d.deref(ref)
			if err != nil {
				return nil, err
			}
			name, _ := p["name"].(string)
			in, _ := p["in"].(string)
			if seen[in+" "+name] || (in == "query" && name == "project_id") {
				continue
			}
			seen[in+" "+name] = true
			params = append(params, p)
		}
	}
	return params, nil
}

// body returns the properties of the operation's JSON request body, each one an
// input, and the names of the required ones. An operation without a body has none.
func (d *doc) body(op node) (properties node, required []any, err error) {
	ref, ok := op["requestBody"].(node)
	if !ok {
		return nil, nil, nil
	}
	requestBody, err := d.deref(ref)
	if err != nil {
		return nil, nil, err
	}
	content, _ := requestBody["content"].(node)
	media, ok := content["application/json"].(node)
	if !ok || len(content) != 1 {
		return nil, nil, errors.New("the request body must be application/json only")
	}
	raw, _ := media["schema"].(node)
	schema, err := d.deref(raw)
	if err != nil {
		return nil, nil, err
	}
	properties, hasProps := schema["properties"].(node)
	extra, hasExtra := schema["additionalProperties"]
	composed := slices.ContainsFunc(notFlat, func(k string) bool { return schema[k] != nil })
	if !hasProps || composed || (hasExtra && extra != false) {
		return nil, nil, errors.New("the request body must be one object with properties")
	}
	return properties, asList(schema["required"]), nil
}

// paging returns how the tool pages, from the names of its inputs: "offset", "cursor"
// or "" for none.
func paging(t *tool) string {
	takes := func(name string) bool {
		return slices.Contains(t.queryParams, name) || slices.Contains(t.bodyParams, name)
	}
	switch {
	case takes("limit") && takes("offset"):
		return "offset"
	case takes("limit") && (takes("after") || takes("cursor")):
		return "cursor"
	}
	return ""
}

// inputKeywords are the JSON Schema keywords that an input keeps besides items and
// properties. The others, such as examples or deprecated, only document the API.
var inputKeywords = []string{
	"type", "format", "enum", "const", "default", "description",
	"minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum",
	"minLength", "maxLength", "pattern", "minItems", "maxItems", "uniqueItems",
}

// flat returns the input form of schema and fails when it is not flat. inObject
// reports that schema is inside an object, where no further object may nest.
func (d *doc) flat(schema node, inObject bool) (node, error) {
	if schema == nil {
		return nil, errors.New("no schema")
	}
	schema, err := d.deref(schema)
	if err != nil {
		return nil, err
	}
	for _, k := range notFlat {
		if _, ok := schema[k]; ok {
			return nil, fmt.Errorf("%s is not a flat tool input: use one flat type with an enum", k)
		}
	}
	out := node{}
	for _, k := range inputKeywords {
		if v, ok := schema[k]; ok {
			out[k] = v
		}
	}
	if items, ok := schema["items"].(node); ok {
		if out["items"], err = d.flat(items, inObject); err != nil {
			return nil, err
		}
	}
	if !isObject(schema) {
		return out, nil
	}
	if inObject {
		return nil, errors.New("an object inside an object is too deep for a tool input")
	}
	if extra, ok := schema["additionalProperties"]; ok && extra != false {
		return nil, errors.New("a map (additionalProperties) is not a flat tool input")
	}
	props, hasProps := schema["properties"].(node)
	if !hasProps {
		return nil, errors.New("an object without properties is not a flat tool input")
	}
	properties := node{}
	for _, name := range slices.Sorted(maps.Keys(props)) {
		child, _ := props[name].(node)
		if properties[name], err = d.flat(child, true); err != nil {
			return nil, fmt.Errorf("property %s: %w", name, err)
		}
	}
	out["properties"] = properties
	out["additionalProperties"] = false
	if required, ok := schema["required"]; ok {
		out["required"] = required
	}
	return out, nil
}

// notFlat are the JSON Schema keywords that make an input more than one flat type.
var notFlat = []string{
	"oneOf", "anyOf", "allOf", "not", "if", "patternProperties", "prefixItems",
	"dependentSchemas", "propertyNames", "unevaluatedProperties", "unevaluatedItems", "contains",
}

// isObject reports whether schema is an object: its type says so, or it has properties.
func isObject(schema node) bool {
	_, hasProps := schema["properties"]
	return hasProps || hasType(schema, "object")
}

// freeForm reports whether schema leaves its data's shape open: an object without
// properties or with additional ones, an array without one schema for its items, or a
// value of no type. The walker checks the members of a composition.
func freeForm(schema node) bool {
	for _, k := range []string{"additionalProperties", "unevaluatedProperties"} {
		if extra, ok := schema[k]; ok && extra != false {
			return true
		}
	}
	for _, k := range []string{"patternProperties", "prefixItems"} {
		if _, ok := schema[k]; ok {
			return true
		}
	}
	_, hasItems := schema["items"].(node)
	if _, ok := schema["items"]; ok && !hasItems {
		return true
	}
	for _, k := range []string{"allOf", "oneOf", "anyOf", "enum", "const"} {
		if _, ok := schema[k]; ok {
			return false
		}
	}
	if isObject(schema) {
		_, hasProps := schema["properties"]
		return !hasProps
	}
	if hasType(schema, "array") {
		return !hasItems
	}
	_, typed := schema["type"]
	return !typed
}

// hasType reports whether schema's type, a name or a list of names, includes name.
func hasType(schema node, name string) bool {
	switch t := schema["type"].(type) {
	case string:
		return t == name
	case []any:
		return slices.Contains(t, any(name))
	}
	return false
}

func asList(v any) []any {
	list, _ := v.([]any)
	return list
}

// answer finds the entities and the untrusted data in the 2xx JSON answers.
func (d *doc) answer(t *tool, op node) error {
	w := &walker{doc: d, onPath: map[string]bool{}}
	found := false
	responses, _ := op["responses"].(node)
	for _, code := range slices.Sorted(maps.Keys(responses)) {
		if !strings.HasPrefix(code, "2") {
			continue
		}
		raw, _ := responses[code].(node)
		response, err := d.deref(raw)
		if err != nil {
			return err
		}
		content, _ := response["content"].(node)
		if len(content) == 0 {
			continue
		}
		media, ok := content["application/json"].(node)
		if !ok || len(content) != 1 {
			return fmt.Errorf("the %s answer must be application/json only", code)
		}
		schema, _ := media["schema"].(node)
		if err := w.checkRoot(schema, t.paging); err != nil {
			return err
		}
		if err := w.walk(schema, nil); err != nil {
			return err
		}
		found = true
	}
	if !found {
		return errors.New("the operation has no 2xx JSON answer")
	}
	t.entities, t.untrusted = sortLocated(w.entities), sortLocated(w.untrusted)
	return nil
}

// walker collects the entities and untrusted fields of an answer schema.
type walker struct {
	doc *doc
	// onPath holds the $refs being walked, to find a recursive schema.
	onPath              map[string]bool
	entities, untrusted []located
}

// entityFields are the properties that the url of each entity kind needs.
var entityFields = map[string][]string{
	"trace":   {"id"},
	"session": {"id"},
	"span":    {"trace_id", "span_id"},
	"run":     {"id", "trace_id"},
}

// checkRoot fails when the root of an answer is not an object, which the dispatcher
// shapes, or has a field that the dispatcher adds.
func (w *walker) checkRoot(schema node, paging string) error {
	root, err := w.doc.deref(schema)
	if err != nil {
		return err
	}
	props, err := w.properties(root)
	if err != nil {
		return err
	}
	if !isObject(root) && len(props) == 0 {
		return errors.New("the answer must be an object")
	}
	added := []string{"truncated", "content_trust", "omitted_payloads"}
	if paging == "offset" {
		added = append(added, "next_offset")
	}
	for _, name := range added {
		if props[name] {
			return fmt.Errorf("the answer has the property %s, which the dispatcher adds", name)
		}
	}
	return nil
}

func (w *walker) walk(schema node, path []string) error {
	if ref, ok := schema["$ref"].(string); ok {
		if w.onPath[ref] {
			return fmt.Errorf("the answer field %s is recursive (%s)", fieldName(path), ref)
		}
		w.onPath[ref] = true
		defer delete(w.onPath, ref)
	}
	schema, err := w.doc.deref(schema)
	if err != nil {
		return err
	}
	if kind, ok := schema["x-continua-entity"]; ok {
		fields, known := entityFields[fmt.Sprint(kind)]
		if !known {
			return fmt.Errorf("x-continua-entity %v: want trace, span, session or run", kind)
		}
		props, err := w.properties(schema)
		if err != nil {
			return err
		}
		for _, field := range fields {
			if !props[field] {
				return fmt.Errorf("a %s entity needs the property %s", kind, field)
			}
		}
		if props["url"] {
			return fmt.Errorf("a %s entity has the property url, which the dispatcher adds", kind)
		}
		w.entities = append(w.entities, located{label: fmt.Sprint(kind), path: path})
	}
	if mark, ok := schema["x-continua-untrusted"]; ok {
		source, _ := mark.(string)
		if source == "" {
			return fmt.Errorf("the answer field %s: x-continua-untrusted must name the source, such as span.output", fieldName(path))
		}
		w.untrusted = append(w.untrusted, located{label: source, path: path})
		return nil
	}
	if freeForm(schema) {
		return fmt.Errorf("the answer field %s holds free-form data: mark it with x-continua-untrusted", fieldName(path))
	}
	for _, k := range []string{"allOf", "oneOf", "anyOf"} {
		for _, member := range asList(schema[k]) {
			// A member or a property that is the schema true is an empty node here, and
			// so free-form.
			child, _ := member.(node)
			if err := w.walk(child, path); err != nil {
				return err
			}
		}
	}
	props, _ := schema["properties"].(node)
	for _, name := range slices.Sorted(maps.Keys(props)) {
		child, _ := props[name].(node)
		if err := w.walk(child, append(slices.Clip(path), name)); err != nil {
			return err
		}
	}
	if items, ok := schema["items"].(node); ok {
		return w.walk(items, append(slices.Clip(path), "*"))
	}
	return nil
}

// properties returns the property names of schema and of its allOf members.
func (w *walker) properties(schema node) (map[string]bool, error) {
	names := map[string]bool{}
	props, _ := schema["properties"].(node)
	for name := range props {
		names[name] = true
	}
	for _, member := range asList(schema["allOf"]) {
		raw, _ := member.(node)
		resolved, err := w.doc.deref(raw)
		if err != nil {
			return nil, err
		}
		more, err := w.properties(resolved)
		if err != nil {
			return nil, err
		}
		maps.Copy(names, more)
	}
	return names, nil
}

// fieldName names the answer field at path, such as traces.*.metadata.
func fieldName(path []string) string {
	if len(path) == 0 {
		return "(the root)"
	}
	return strings.Join(path, ".")
}

func sortLocated(list []located) []located {
	key := func(l located) string { return strings.Join(l.path, "/") + " " + l.label }
	slices.SortFunc(list, func(a, b located) int { return strings.Compare(key(a), key(b)) })
	return slices.CompactFunc(list, func(a, b located) bool { return key(a) == key(b) })
}

// render writes the registry's Go source.
func render(tools []tool) ([]byte, error) {
	var b strings.Builder
	b.WriteString(`// Code generated by tools/toolgen from contracts/openapi/openapi.bundle.yaml. DO NOT EDIT.

package tools

import "encoding/json"

// Registry holds the operations of contracts/openapi/openapi.yaml that carry
// x-continua-tool, sorted by name.
var Registry = []Tool{
`)
	for i := range tools {
		t := &tools[i]
		fmt.Fprintf(&b, "{\nName: %q,\nDescription: %q,\nReadOnly: %t,\nMaxResultBytes: %d,\n",
			t.name, t.description, t.readOnly, t.maxResultBytes)
		fmt.Fprintf(&b, "Method: %q,\nPath: %q,\n", t.method, t.path)
		if t.paging != "" {
			fmt.Fprintf(&b, "Paging: %q,\n", t.paging)
		}
		for _, f := range []struct {
			field string
			list  []string
		}{{"PathParams", t.pathParams}, {"QueryParams", t.queryParams}, {"BodyParams", t.bodyParams}} {
			if len(f.list) > 0 {
				fmt.Fprintf(&b, "%s: %s,\n", f.field, goStrings(f.list))
			}
		}
		if len(t.fixed) > 0 {
			b.WriteString("Fixed: map[string]string{\n")
			for _, name := range slices.Sorted(maps.Keys(t.fixed)) {
				fmt.Fprintf(&b, "%q: %q,\n", name, t.fixed[name])
			}
			b.WriteString("},\n")
		}
		fmt.Fprintf(&b, "InputSchema: json.RawMessage(%q),\n", t.inputSchema)
		if len(t.payloadInputs) > 0 {
			b.WriteString("PayloadInputs: []PayloadInput{\n")
			for _, in := range t.payloadInputs {
				if len(in.free) == 0 {
					fmt.Fprintf(&b, "{Name: %q},\n", in.name)
				} else {
					fmt.Fprintf(&b, "{Name: %q, Free: %s},\n", in.name, goStrings(in.free))
				}
			}
			b.WriteString("},\n")
		}
		renderLocated(&b, "Entities", "Entity", "Kind", t.entities)
		renderLocated(&b, "Untrusted", "UntrustedField", "Source", t.untrusted)
		b.WriteString("},\n")
	}
	b.WriteString("}\n")
	return format.Source([]byte(b.String()))
}

// renderLocated writes the field of a list of located values, unless it is empty.
func renderLocated(b *strings.Builder, field, typ, label string, list []located) {
	if len(list) == 0 {
		return
	}
	fmt.Fprintf(b, "%s: []%s{\n", field, typ)
	for _, l := range list {
		if len(l.path) == 0 {
			fmt.Fprintf(b, "{%s: %q},\n", label, l.label)
		} else {
			fmt.Fprintf(b, "{%s: %q, Path: %s},\n", label, l.label, goStrings(l.path))
		}
	}
	b.WriteString("},\n")
}

// goStrings returns the Go literal of a non-empty list.
func goStrings(list []string) string {
	quoted := make([]string, len(list))
	for i, s := range list {
		quoted[i] = strconv.Quote(s)
	}
	return "[]string{" + strings.Join(quoted, ", ") + "}"
}

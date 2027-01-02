package browser

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
)

// MCPSchemas returns the contract tool schemas projected for tools/list: JSON Schema unions are flattened into plain
// objects, and a few fields get descriptions that older MCP renderers need.
func MCPSchemas() (map[string]any, error) {
	schemas, err := Schemas()
	if err != nil {
		return nil, err
	}
	value, err := deepCopy(schemas)
	if err != nil {
		return nil, err
	}
	flattenUnions(value)
	describeTimeouts(value)
	// Flattening drops the unions, so the constraints they carried are stated in descriptions.
	describeLocators(value)
	setPath(value, "browser_tabs", "properties", "action", "description",
		"select and close also require page_id.")
	setPath(value, "browser_wait_for", "description",
		"Wait for a duration, locator state, visible text or disappearing text within one deadline. "+
			"At least one of locator, text, text_gone or time is required; there is no load-state condition "+
			"(use browser_navigate wait_until).")
	setPath(value, "browser_fill_form", "properties", "fields", "description",
		"Fields use {locator,type,value}: textbox=string, checkbox=boolean, radio=true, combobox=string array.")
	setPath(value, "browser_file_upload", "properties", "files", "description",
		"Each file is either {path} or {name,mime_type,content_base64}.")
	setPath(value, "browser_verify_value", "properties", "value", "description",
		"Expected string, boolean checked state, or selected string array.")
	return value, nil
}

func deepCopy(value map[string]any) (map[string]any, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.UseNumber()
	var out map[string]any
	if err := decoder.Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

// setPath writes value at keys, creating intermediate objects the way the Rust index assignment did.
func setPath(root map[string]any, keys ...any) {
	current := root
	for i := 0; i < len(keys)-2; i++ {
		key := keys[i].(string)
		next, ok := current[key].(map[string]any)
		if !ok {
			next = map[string]any{}
			current[key] = next
		}
		current = next
	}
	current[keys[len(keys)-2].(string)] = keys[len(keys)-1]
}

func describeTimeouts(value map[string]any) {
	for _, schema := range value {
		object, ok := schema.(map[string]any)
		if !ok {
			continue
		}
		properties, _ := object["properties"].(map[string]any)
		if timeout, ok := properties["timeout_ms"].(map[string]any); ok {
			timeout["description"] = "Action deadline in milliseconds; range 100..25000."
		}
	}
	setPath(value, "browser_wait_for", "properties", "time", "description",
		"Seconds to wait; range 0..25. Without timeout_ms, the deadline expands to this duration.")
}

const locatorShapes = "Exactly one shape: {css}, {role,name?,exact?}, {label,exact?}, {placeholder,exact?}, " +
	"{text,exact?} or {test_id}. Do not combine them (use {role,name}, not {role,text})."

// describeLocators states on every locator property which field combinations the contract accepts.
func describeLocators(value any) {
	switch v := value.(type) {
	case []any:
		for _, item := range v {
			describeLocators(item)
		}
	case map[string]any:
		for name, child := range v {
			if object, ok := child.(map[string]any); ok && strings.HasSuffix(name, "locator") && object["type"] == "object" {
				object["description"] = locatorShapes
			}
			describeLocators(child)
		}
	}
}

func flattenUnions(value any) {
	switch v := value.(type) {
	case []any:
		for _, item := range v {
			flattenUnions(item)
		}
	case map[string]any:
		for _, key := range []string{"oneOf", "anyOf"} {
			raw, present := v[key]
			if !present {
				continue
			}
			delete(v, key)
			branches, ok := raw.([]any)
			if !ok {
				continue
			}
			for _, branch := range branches {
				flattenUnions(branch)
			}
			mergeUnion(v, branches)
		}
		for _, child := range v {
			flattenUnions(child)
		}
	}
}

func mergeUnion(target map[string]any, branches []any) {
	if target["type"] == "object" {
		if _, ok := target["properties"].(map[string]any); ok {
			return
		}
	}
	objects := make([]map[string]any, 0, len(branches))
	for _, branch := range branches {
		if object, ok := branch.(map[string]any); ok {
			objects = append(objects, object)
		}
	}
	if len(objects) != len(branches) {
		delete(target, "type")
		return
	}
	for _, object := range objects {
		if object["type"] != "object" {
			delete(target, "type")
			return
		}
	}
	if _, ok := target["type"]; !ok {
		target["type"] = "object"
	}
	if _, ok := target["required"]; !ok {
		target["required"] = requiredIntersection(objects)
	}
	allClosed := true
	for _, object := range objects {
		if object["additionalProperties"] != false {
			allClosed = false
			break
		}
	}
	if allClosed {
		target["additionalProperties"] = false
	}
	mergeProperties(target, objects)
}

func mergeProperties(target map[string]any, branches []map[string]any) {
	properties, ok := target["properties"].(map[string]any)
	if !ok {
		properties = map[string]any{}
		target["properties"] = properties
	}
	for _, branch := range branches {
		branchProperties, _ := branch["properties"].(map[string]any)
		for name, schema := range branchProperties {
			existing, exists := properties[name]
			if !exists {
				properties[name] = schema
				continue
			}
			if existingObject, ok := existing.(map[string]any); ok {
				if sourceObject, ok := schema.(map[string]any); ok {
					mergeSchema(existingObject, sourceObject)
				}
			}
		}
	}
}

// requiredIntersection is the names required by every branch, sorted.
func requiredIntersection(branches []map[string]any) []any {
	names := map[string]bool{}
	if len(branches) > 0 {
		for _, name := range requiredNames(branches[0]) {
			names[name] = true
		}
	}
	for _, branch := range branches[1:] {
		current := requiredNames(branch)
		for name := range names {
			if !slices.Contains(current, name) {
				delete(names, name)
			}
		}
	}
	sorted := make([]string, 0, len(names))
	for name := range names {
		sorted = append(sorted, name)
	}
	slices.Sort(sorted)
	out := make([]any, 0, len(sorted))
	for _, name := range sorted {
		out = append(out, name)
	}
	return out
}

func requiredNames(object map[string]any) []string {
	raw, _ := object["required"].([]any)
	var names []string
	for _, entry := range raw {
		if name, ok := entry.(string); ok {
			names = append(names, name)
		}
	}
	return names
}

// mergeSchema folds a same-named property from another branch into target. Differing types drop the constraints.
func mergeSchema(target, source map[string]any) {
	if reflect.DeepEqual(target, source) {
		return
	}
	if target["type"] != source["type"] {
		delete(target, "type")
		delete(target, "const")
		delete(target, "enum")
		return
	}
	values, _ := target["enum"].([]any)
	sourceValues, _ := source["enum"].([]any)
	for _, value := range sourceValues {
		if !containsJSON(values, value) {
			values = append(values, value)
		}
	}
	if len(values) > 0 {
		target["enum"] = values
	}
}

func containsJSON(values []any, value any) bool {
	for _, existing := range values {
		if sameJSON(existing, value) {
			return true
		}
	}
	return false
}

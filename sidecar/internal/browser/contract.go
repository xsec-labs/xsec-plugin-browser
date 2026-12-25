package browser

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"sync"
)

// browserContractJSON is the browser v3 contract shared with the official browser plugin. The bytes are the same
// file the Rust crate compiled in, so ContractDigest matches the digest the Host expects.
//
//go:embed browser_contract_v3.json
var browserContractJSON []byte

// ContractVersion and ContractID identify the browser contract this sidecar implements.
const (
	ContractVersion = 3
	ContractID      = "browser-contract-v3"
)

// legacyToolNames are retired names. They are never executable; calling one asks for a new session.
var legacyToolNames = []string{
	"xsec_browser_session_create",
	"xsec_browser_session_get",
	"xsec_browser_session_close",
	"xsec_browser_screenshot",
	"xsec_browser_select",
	"xsec_browser_wait",
}

var (
	contractOnce sync.Once
	contractDoc  map[string]any
	contractErr  error
)

func loadContract() (map[string]any, error) {
	contractOnce.Do(func() {
		decoder := json.NewDecoder(bytes.NewReader(browserContractJSON))
		decoder.UseNumber()
		contractErr = decoder.Decode(&contractDoc)
	})
	return contractDoc, contractErr
}

// ContractDigest is the SHA-256 of the contract file, hex encoded.
func ContractDigest() string {
	sum := sha256.Sum256(browserContractJSON)
	return hex.EncodeToString(sum[:])
}

// Schemas returns the tool schemas keyed by tool name, as the contract declares them.
func Schemas() (map[string]any, error) {
	doc, err := loadContract()
	if err != nil {
		return nil, fmt.Errorf("compiled browser v3 contract must be valid JSON: %w", err)
	}
	tools, ok := doc["tools"].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("browser v3 contract has no tools object")
	}
	return tools, nil
}

// ValidateTool checks one tool call's arguments against the contract. Legacy names and unknown tools are refused.
func ValidateTool(method string, args map[string]any) error {
	for _, legacy := range legacyToolNames {
		if method == legacy {
			return fmt.Errorf("contract_upgrade_required: browser contract v3 requires a new browser session")
		}
	}
	schemas, err := Schemas()
	if err != nil {
		return err
	}
	schema, ok := schemas[method].(map[string]any)
	if !ok {
		return fmt.Errorf("unknown browser tool: %s", method)
	}
	return validateValue(schema, args, "arguments")
}

func validateValue(schema map[string]any, value any, path string) error {
	if choices, ok := schema["anyOf"].([]any); ok {
		matched := false
		for _, choice := range choices {
			if branch, ok := choice.(map[string]any); ok && validateValue(branch, value, path) == nil {
				matched = true
				break
			}
		}
		if !matched {
			return fmt.Errorf("%s: at least one supported condition required", path)
		}
	}
	if choices, ok := schema["oneOf"].([]any); ok {
		matches := 0
		for _, choice := range choices {
			if branch, ok := choice.(map[string]any); ok && validateValue(branch, value, path) == nil {
				matches++
			}
		}
		if matches != 1 {
			return fmt.Errorf("%s: expected exactly one supported shape", path)
		}
	}
	if expected, ok := schema["const"]; ok && !sameJSON(value, expected) {
		return fmt.Errorf("%s: must equal %v", path, expected)
	}
	if choices, ok := schema["enum"].([]any); ok {
		found := false
		for _, choice := range choices {
			if sameJSON(choice, value) {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("%s: unsupported value", path)
		}
	}
	if err := validateType(schema, value, path); err != nil {
		return err
	}
	if err := validateBounds(schema, value, path); err != nil {
		return err
	}
	if object, ok := value.(map[string]any); ok {
		if err := validateObject(schema, object, path); err != nil {
			return err
		}
	}
	if items, ok := value.([]any); ok {
		if itemSchema, ok := schema["items"].(map[string]any); ok {
			for index, item := range items {
				if err := validateValue(itemSchema, item, fmt.Sprintf("%s[%d]", path, index)); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func validateType(schema map[string]any, value any, path string) error {
	kind, typed := schema["type"].(string)
	if !typed {
		return nil
	}
	var valid bool
	switch kind {
	case "string":
		_, valid = value.(string)
	case "boolean":
		_, valid = value.(bool)
	case "number":
		_, valid = asFloat(value)
	case "integer":
		valid = isInteger(value)
	case "object":
		_, valid = value.(map[string]any)
	case "array":
		_, valid = value.([]any)
	default:
		return fmt.Errorf("unsupported contract type: %s", kind)
	}
	if !valid {
		return fmt.Errorf("%s: invalid type", path)
	}
	return nil
}

func validateBounds(schema map[string]any, value any, path string) error {
	type measure struct {
		value    float64
		ok       bool
		min, max string
	}
	number, isNumber := asFloat(value)
	text, isText := value.(string)
	items, isArray := value.([]any)
	measures := []measure{
		{number, isNumber, "minimum", "maximum"},
		{float64(len(text)), isText, "minLength", "maxLength"},
		{float64(len(items)), isArray, "minItems", "maxItems"},
	}
	for _, m := range measures {
		if !m.ok {
			continue
		}
		if lower, ok := asFloat(schema[m.min]); ok && m.value < lower {
			return fmt.Errorf("%s: outside supported bounds", path)
		}
		if upper, ok := asFloat(schema[m.max]); ok && m.value > upper {
			return fmt.Errorf("%s: outside supported bounds", path)
		}
	}
	return nil
}

func validateObject(schema map[string]any, object map[string]any, path string) error {
	if required, ok := schema["required"].([]any); ok {
		for _, entry := range required {
			key, isString := entry.(string)
			if !isString {
				continue
			}
			if _, present := object[key]; !present {
				return fmt.Errorf("%s.%s: required", path, key)
			}
		}
	}
	properties, _ := schema["properties"].(map[string]any)
	for key, value := range object {
		if child, ok := properties[key].(map[string]any); ok {
			if err := validateValue(child, value, path+"."+key); err != nil {
				return err
			}
		} else if schema["additionalProperties"] == false {
			return fmt.Errorf("%s.%s: unknown field", path, key)
		}
	}
	return nil
}

// sameJSON compares two decoded JSON values by their canonical encoding.
func sameJSON(a, b any) bool {
	if reflect.DeepEqual(a, b) {
		return true
	}
	left, errA := json.Marshal(a)
	right, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(left, right)
}

func asFloat(value any) (float64, bool) {
	switch v := value.(type) {
	case json.Number:
		parsed, err := v.Float64()
		return parsed, err == nil
	case float64:
		return v, true
	case int64:
		return float64(v), true
	case int:
		return float64(v), true
	}
	return 0, false
}

// isInteger accepts JSON numbers written without a fraction or exponent that fit in 64 bits, as serde_json's
// is_i64 and is_u64 do.
func isInteger(value any) bool {
	number, ok := value.(json.Number)
	if !ok {
		return false
	}
	text := number.String()
	if _, err := strconv.ParseInt(text, 10, 64); err == nil {
		return true
	}
	_, err := strconv.ParseUint(text, 10, 64)
	return err == nil
}

// ToolNames returns the canonical tool names of the embedded browser contract. Retired names are not in it, so a caller
// that checks membership here never accepts a legacy name.
func ToolNames() (map[string]bool, error) {
	doc, err := loadContract()
	if err != nil {
		return nil, err
	}
	tools, ok := doc["tools"].(map[string]any)
	if !ok {
		return nil, errors.New("browser contract has no tools object")
	}
	names := make(map[string]bool, len(tools))
	for name := range tools {
		names[name] = true
	}
	return names, nil
}

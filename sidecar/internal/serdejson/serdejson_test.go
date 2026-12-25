package serdejson

import (
	"strings"
	"testing"
)

// The texts are serde_json 1.0.150's (Cargo.lock), recorded through the Rust
// oracle by the verify package's corpus (inspect-rules.jsonl, json-* cases);
// the inputs here are the same bytes with the same positions. The verify
// package replays the full corpus; these pin the parser itself.
const head = `{"name":"com.example.corpus","version":"1.0.0",`

func TestValueSyntaxErrorsMatchSerdeJSON(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"recursion-limit", head + `"x":` + strings.Repeat("[", 200) + strings.Repeat("]", 200) + `}`, "recursion limit exceeded at line 1 column 178"},
		{"recursion-limit-objects", head + `"x":` + strings.Repeat(`{"a":`, 200) + `1` + strings.Repeat("}", 200) + `}`, "recursion limit exceeded at line 1 column 682"},
		{"number-out-of-range", head + `"x":1e999}`, "number out of range at line 1 column 56"},
		{"number-leading-zero", head + `"x":01}`, "invalid number at line 1 column 53"},
		{"number-minus-only", head + `"x":-}`, "invalid number at line 1 column 53"},
		{"number-fraction-missing", head + `"x":1.}`, "invalid number at line 1 column 54"},
		{"number-exponent-missing", head + `"x":1e}`, "invalid number at line 1 column 54"},
		{"lone-leading-surrogate", head + `"x":"\ud800"}`, "unexpected end of hex escape at line 1 column 59"},
		{"lone-trailing-surrogate", head + `"x":"\udc00"}`, "lone leading surrogate in hex escape at line 1 column 58"},
		{"surrogate-bad-follow", head + `"x":"\ud800\u0041"}`, "lone leading surrogate in hex escape at line 1 column 64"},
		{"invalid-escape", head + `"x":"\q"}`, "invalid escape at line 1 column 54"},
		{"short-hex-escape", head + `"x":"\u12"}`, "invalid escape at line 1 column 58"},
		{"control-character", head + "\"x\":\"a\tb\"}", `control character (\u0000-\u001F) found while parsing a string at line 1 column 54`},
		{"trailing-comma", head[:len(head)-1] + `,}`, "trailing comma at line 1 column 48"},
		{"trailing-comma-array", head + `"x":[1,]}`, "trailing comma at line 1 column 55"},
		{"trailing-characters", head[:len(head)-1] + `} x`, "trailing characters at line 1 column 49"},
		{"key-not-string", `{1:2}`, "key must be a string at line 1 column 2"},
		{"missing-colon", `{"name" "x"}`, "expected `:` at line 1 column 9"},
		{"eof-in-object", `{"name":"com.example.corpus"`, "EOF while parsing an object at line 1 column 28"},
		{"eof-in-string", `{"name":"com.example`, "EOF while parsing a string at line 1 column 20"},
		{"empty", ``, "EOF while parsing a value at line 1 column 0"},
		{"whitespace-only", " \n\t ", "EOF while parsing a value at line 2 column 2"},
		{"literal-typo", head + `"x":tru}`, "expected ident at line 1 column 55"},
		{"nan", head + `"x":NaN}`, "expected value at line 1 column 52"},
		{"bom", "\xef\xbb\xbf{}", "expected value at line 1 column 1"},
		{"invalid-utf8", head + "\"x\":\"\xff\xfe\"}", "invalid unicode code point at line 1 column 55"},
		{"overlong-utf8", head + "\"x\":\"\xc0\x80\"}", "invalid unicode code point at line 1 column 55"},
	}
	for _, tc := range cases {
		_, err := FromSlice([]byte(tc.in), Value)
		if err == nil || err.Error() != tc.want {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
		}
	}
}

func TestValueAcceptsWhatSerdeJSONAccepts(t *testing.T) {
	for name, in := range map[string]string{
		"surrogate-pair":    head + `"x":"\ud83d\ude00"}`,
		"large-integer":     head + `"x":123456789012345678901234567890}`,
		"recursion-edge":    head + `"x":` + strings.Repeat("[", 126) + strings.Repeat("]", 126) + `}`,
		"leading-space":     " \n" + head + `"x":1}`,
		"escaped-solidus":   head + `"x":"\/"}`,
		"exponent-negative": head + `"x":1E-2}`,
	} {
		if _, err := FromSlice([]byte(in), Value); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestValueDuplicateKeysKeepTheLast(t *testing.T) {
	v, err := FromSlice([]byte(`{"a":1,"a":2}`), Value)
	if err != nil {
		t.Fatal(err)
	}
	n := v.(*Node)
	if len(n.Map) != 1 || n.Map[0].Key != "a" || n.Map[0].Val.U != 2 {
		t.Fatalf("got %+v", n)
	}
}

// A variant error of an internally tagged enum is raised while the buffered Content is deserialized, after the
// enum's own deserialize_any returned; serde_json therefore attaches the position in the enclosing map / struct /
// sequence frame (after its closing bracket is consumed), and a top-level enum has no position at all.
// Texts recorded from serde_json 1.0.150 with `#[serde(tag = "t")] enum E { #[serde(rename = "x")] X { f: u32 } }`.
func TestTaggedVariantErrorPositionIsTheEnclosingFrames(t *testing.T) {
	e := &TaggedEnum{Name: "E", Tag: "t", Variants: []TaggedVariant{
		{Name: "x", Struct: &Struct{Name: "E::X", Fields: []Field{{Name: "f", T: U32}}}},
	}}
	// The plugin host's shape: the enum is a struct field, and the struct is a map value.
	s := &Struct{Name: "S", Fields: []Field{{Name: "a", T: e.T()}}}
	cases := []struct {
		name, in string
		t        T
		want     string
	}{
		{"struct-field", `{"a":{"t":"x"}, "b":2}`, s.T(), "missing field `f` at line 1 column 14"},
		{"struct-field-in-map", `{"k":{"a":{"t":"x"}}}`, Map(s.T()), "missing field `f` at line 1 column 20"},
		{"struct-field-in-map-then-more", `{"k":{"a":{"t":"x"},"z":1}}`, Map(s.T()), "missing field `f` at line 1 column 19"},
		{"top-level", `{"t":"x"}`, e.T(), "missing field `f`"},
		{"map-value", `{"a":{"t":"x"}}`, Map(e.T()), "missing field `f` at line 1 column 15"},
		{"seq-element", `[{"t":"x"}]`, Vec(e.T()), "missing field `f` at line 1 column 11"},
		{"seq-element-then-more", `[{"t":"x"},1]`, Vec(e.T()), "missing field `f` at line 1 column 11"},
		{"map-value-then-more", `{"a":{"t":"x"}, "b": 1}`, Map(e.T()), "missing field `f` at line 1 column 14"},
	}
	for _, tc := range cases {
		_, err := FromSlice([]byte(tc.in), tc.t)
		if err == nil || err.Error() != tc.want {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
		}
	}
}

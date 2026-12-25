package serdejson

import "fmt"

// Field is one field of a #[derive(Deserialize)] struct.
type Field struct {
	Name string
	T    T
	// Default is #[serde(default)]; nil when the attribute is absent.
	Default func() any
	// Opt marks an Option<_> field: serde's missing_field helper turns a
	// missing key into None instead of an error.
	Opt bool
	// Aliases are #[serde(alias = "...")]: further key spellings accepted for the field.
	Aliases []string
}

// Struct describes a derived struct deserializer.
type Struct struct {
	Name   string
	Fields []Field
	// Deny is #[serde(deny_unknown_fields)].
	Deny bool
	// Flatten is true for a struct whose last field is
	// #[serde(flatten)] BTreeMap<String, Value>; the entries land under
	// the empty key of the Obj as a map Node. Such structs go through
	// deserialize_map and buffer unknown entries as Content.
	Flatten bool
}

// Obj is the decoded form of a struct: field name to value. Absent optional
// fields are not present.
type Obj map[string]any

// FlattenKey is the Obj key holding the flattened map Node.
const FlattenKey = ""

// T returns the Deserialize impl for the struct.
func (s *Struct) T() T {
	if s.Flatten {
		return s.FlattenT()
	}
	return func(d Deserializer) (any, error) {
		v := &structVisitor{VisitorBase: VisitorBase{"struct " + s.Name}, s: s}
		return d.Struct(v)
	}
}

type structVisitor struct {
	VisitorBase
	s *Struct
}

func (s *Struct) names() []string {
	out := make([]string, len(s.Fields))
	for i, f := range s.Fields {
		out[i] = f.Name
	}
	return out
}

type fieldVisitor struct {
	VisitorBase
	s *Struct
}

const fieldOther = -1

func (f fieldVisitor) VisitStr(v string) (any, error) {
	for i, fld := range f.s.Fields {
		if fld.Name == v {
			return i, nil
		}
		for _, a := range fld.Aliases {
			if a == v {
				return i, nil
			}
		}
	}
	if f.s.Deny {
		return nil, UnknownField(v, f.s.names())
	}
	return fieldOther, nil
}

func (f fieldVisitor) VisitU64(v uint64) (any, error) {
	if v < uint64(len(f.s.Fields)) {
		return int(v), nil
	}
	return nil, InvalidValue(Unexpected{Kind: UUnsigned, U: v},
		fmt.Sprintf("field index 0 <= i < %d", len(f.s.Fields)))
}

func (s *Struct) fieldIdent(d Deserializer) (any, error) {
	return d.Str(fieldVisitor{VisitorBase{"field identifier"}, s})
}

func (v *structVisitor) VisitMap(a MapAccess) (any, error) {
	s := v.s
	vals := make([]any, len(s.Fields))
	set := make([]bool, len(s.Fields))
	for {
		key, ok, err := a.NextKey(s.fieldIdent)
		if err != nil {
			return nil, err
		}
		if !ok {
			break
		}
		idx := key.(int)
		if idx == fieldOther {
			if _, err := a.NextValue(Ignored); err != nil {
				return nil, err
			}
			continue
		}
		if set[idx] {
			return nil, DuplicateField(s.Fields[idx].Name)
		}
		val, err := a.NextValue(s.Fields[idx].T)
		if err != nil {
			return nil, err
		}
		vals[idx], set[idx] = val, true
	}
	return s.finish(vals, set, nil)
}

func (s *Struct) finish(vals []any, set []bool, extra []NodeEntry) (any, error) {
	out := Obj{}
	for i, f := range s.Fields {
		switch {
		case set[i]:
			if vals[i] != nil {
				out[f.Name] = vals[i]
			}
		case f.Default != nil:
			if d := f.Default(); d != nil {
				out[f.Name] = d
			}
		case f.Opt:
		default:
			return nil, MissingField(f.Name)
		}
	}
	if s.Flatten {
		out[FlattenKey] = &Node{Kind: KMap, Map: SortedMap(extra)}
	}
	return out, nil
}

func (v *structVisitor) VisitSeq(a SeqAccess) (any, error) {
	s := v.s
	vals := make([]any, len(s.Fields))
	set := make([]bool, len(s.Fields))
	for i, f := range s.Fields {
		val, ok, err := a.NextElement(f.T)
		if err != nil {
			return nil, err
		}
		if !ok {
			if f.Default != nil {
				continue
			}
			plural := "s"
			if len(s.Fields) == 1 {
				plural = ""
			}
			return nil, InvalidLength(i, fmt.Sprintf("%s with %d element%s", v.Exp, len(s.Fields), plural))
		}
		vals[i], set[i] = val, true
	}
	return s.finish(vals, set, nil)
}

// ---- flatten --------------------------------------------------------------

// flattenKeyVisitor is the field identifier visitor of a flatten struct:
// unknown names become __other(Content::String).
type flattenKeyVisitor struct {
	VisitorBase
	s *Struct
}

type otherKey struct{ name string }

func (f flattenKeyVisitor) VisitStr(v string) (any, error) {
	for i, fld := range f.s.Fields {
		if fld.Name == v {
			return i, nil
		}
	}
	return otherKey{v}, nil
}

// flattenVisitor implements derive's visit_map for a struct with a
// flattened map field.
type flattenVisitor struct {
	VisitorBase
	s *Struct
}

func (v flattenVisitor) VisitMap(a MapAccess) (any, error) {
	s := v.s
	vals := make([]any, len(s.Fields))
	set := make([]bool, len(s.Fields))
	var collected []NodeEntry
	ident := func(d Deserializer) (any, error) {
		return d.Str(flattenKeyVisitor{VisitorBase{"field identifier"}, s})
	}
	for {
		key, ok, err := a.NextKey(ident)
		if err != nil {
			return nil, err
		}
		if !ok {
			break
		}
		if o, isOther := key.(otherKey); isOther {
			val, err := a.NextValue(Content)
			if err != nil {
				return nil, err
			}
			collected = append(collected, NodeEntry{o.name, val.(*Node)})
			continue
		}
		idx := key.(int)
		if set[idx] {
			return nil, DuplicateField(s.Fields[idx].Name)
		}
		val, err := a.NextValue(s.Fields[idx].T)
		if err != nil {
			return nil, err
		}
		vals[idx], set[idx] = val, true
	}
	for i := range collected {
		collected[i].Val = ToValue(collected[i].Val)
	}
	return s.finish(vals, set, collected)
}

// FlattenT returns the Deserialize impl for a struct built with Flatten.
func (s *Struct) FlattenT() T {
	return func(d Deserializer) (any, error) {
		return d.Map(flattenVisitor{VisitorBase{"struct " + s.Name}, s})
	}
}

// ---- unit-variant enums ---------------------------------------------------

// UnitEnum is a derived Deserialize for an enum whose variants are all unit
// variants.
type UnitEnum struct {
	Name     string
	Variants []string
}

type variantIdentVisitor struct {
	VisitorBase
	variants []string
}

func (v variantIdentVisitor) VisitStr(s string) (any, error) {
	for _, n := range v.variants {
		if n == s {
			return s, nil
		}
	}
	return nil, UnknownVariant(s, v.variants)
}

func (v variantIdentVisitor) VisitU64(n uint64) (any, error) {
	if n < uint64(len(v.variants)) {
		return v.variants[n], nil
	}
	return nil, InvalidValue(Unexpected{Kind: UUnsigned, U: n},
		fmt.Sprintf("variant index 0 <= i < %d", len(v.variants)))
}

// identifierDeserializer is deserialize_identifier where it differs from deserialize_str: serde's ContentDeserializer
// (TreeDe with C) hands an unsigned integer to visit_u64, which a derived identifier visitor reads as a variant index.
type identifierDeserializer interface {
	Identifier(v Visitor) (any, error)
}

func variantIdent(variants []string) T {
	return func(d Deserializer) (any, error) {
		v := variantIdentVisitor{VisitorBase{"variant identifier"}, variants}
		if id, ok := d.(identifierDeserializer); ok {
			return id.Identifier(v)
		}
		return d.Str(v)
	}
}

type enumVisitor struct {
	VisitorBase
	e *UnitEnum
}

func (v enumVisitor) VisitEnum(a EnumAccess) (any, error) {
	name, va, err := a.Variant(variantIdent(v.e.Variants))
	if err != nil {
		return nil, err
	}
	if err := va.UnitVariant(); err != nil {
		return nil, err
	}
	return name, nil
}

// T returns the Deserialize impl; the result is the variant name.
func (e *UnitEnum) T() T {
	return func(d Deserializer) (any, error) {
		return d.Enum(enumVisitor{VisitorBase{"enum " + e.Name}, e})
	}
}

// ---- internally tagged enums ----------------------------------------------

// TaggedVariant is one struct variant of an internally tagged enum.
type TaggedVariant struct {
	Name   string
	Struct *Struct
	// Newtype is set for a newtype variant `Name(Inner)`: serde runs Inner's Deserialize on the buffered content
	// (ContentDeserializer) instead of a struct visitor. The result is Tagged.Obj{FlattenKey: value}.
	Newtype T
}

// TaggedEnum is #[serde(tag = "...")] on an enum of struct variants.
type TaggedEnum struct {
	Name     string
	Tag      string
	Variants []TaggedVariant
}

// Tagged is the decoded form of a TaggedEnum.
type Tagged struct {
	Variant string
	Obj     Obj
}

type taggedVisitor struct {
	VisitorBase
	e *TaggedEnum
}

type tagOrContent struct {
	isTag bool
	key   string
}

type tagOrContentVisitor struct {
	VisitorBase
	tag string
}

func (t tagOrContentVisitor) VisitStr(s string) (any, error) {
	return tagOrContent{isTag: s == t.tag, key: s}, nil
}

func (e *TaggedEnum) names() []string {
	out := make([]string, len(e.Variants))
	for i, v := range e.Variants {
		out[i] = v.Name
	}
	return out
}

func (v taggedVisitor) VisitMap(a MapAccess) (any, error) {
	e := v.e
	var tag any
	haveTag := false
	var content []NodeEntry
	seed := func(d Deserializer) (any, error) {
		return d.Any(tagOrContentVisitor{VisitorBase{"a map key"}, e.Tag})
	}
	for {
		k, ok, err := a.NextKey(seed)
		if err != nil {
			return nil, err
		}
		if !ok {
			break
		}
		toc := k.(tagOrContent)
		if toc.isTag {
			if haveTag {
				return nil, DuplicateField(e.Tag)
			}
			t, err := a.NextValue(variantIdent(e.names()))
			if err != nil {
				return nil, err
			}
			tag, haveTag = t, true
			continue
		}
		val, err := a.NextValue(Content)
		if err != nil {
			return nil, err
		}
		content = append(content, NodeEntry{toc.key, val.(*Node)})
	}
	if !haveTag {
		return nil, MissingField(e.Tag)
	}
	return taggedContent{tag.(string), &Node{Kind: KMap, Map: content}}, nil
}

func (v taggedVisitor) VisitSeq(a SeqAccess) (any, error) {
	e := v.e
	tag, ok, err := a.NextElement(variantIdent(e.names()))
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, MissingField(e.Tag)
	}
	rest := &Node{Kind: KSeq, Seq: []*Node{}}
	for {
		el, ok, err := a.NextElement(Content)
		if err != nil {
			return nil, err
		}
		if !ok {
			break
		}
		rest.Seq = append(rest.Seq, el.(*Node))
	}
	return taggedContent{tag.(string), rest}, nil
}

// taggedContent is what serde's TaggedContentVisitor hands back: the tag and the buffered rest of the value.
type taggedContent struct {
	tag     string
	content *Node
}

func (e *TaggedEnum) dispatch(tag string, content *Node) (any, error) {
	for _, v := range e.Variants {
		if v.Name != tag {
			continue
		}
		if v.Newtype != nil {
			inner, err := v.Newtype(TreeDe{N: content, C: true})
			if err != nil {
				return nil, err
			}
			return Tagged{Variant: tag, Obj: Obj{FlattenKey: inner}}, nil
		}
		sv := &structVisitor{VisitorBase: VisitorBase{"struct variant " + v.Struct.Name}, s: v.Struct}
		obj, err := TreeDe{N: content, C: true}.Any(sv)
		if err != nil {
			return nil, err
		}
		return Tagged{Variant: tag, Obj: obj.(Obj)}, nil
	}
	return nil, UnknownVariant(tag, e.names())
}

// T returns the Deserialize impl for the enum.
//
// The variant is deserialized from the buffered Content after the Deserializer's own deserialize_any has returned,
// exactly as serde's derive does (ContentDeserializer runs outside the deserialize_any call). That decides which
// frame attaches the "at line L column C" position to a variant error: the enclosing map / struct / sequence,
// after it has consumed its closing bracket, not this value's own closing bracket.
func (e *TaggedEnum) T() T {
	return func(d Deserializer) (any, error) {
		v, err := d.Any(taggedVisitor{VisitorBase{"internally tagged enum " + e.Name}, e})
		if err != nil {
			return nil, err
		}
		tc := v.(taggedContent)
		return e.dispatch(tc.tag, tc.content)
	}
}

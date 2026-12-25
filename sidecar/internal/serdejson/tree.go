package serdejson

import (
	"fmt"
	"sort"
)

// Kind enumerates the shapes of a Node.
type Kind uint8

const (
	KNull Kind = iota
	KBool
	KU64
	KI64
	KF64
	KStr
	KSeq
	KMap
)

// Node is a parsed JSON value. It serves both as serde_json::Value (maps
// sorted by key, duplicate keys collapsed) and as serde's private Content
// buffer (maps keep document order and duplicates).
type Node struct {
	Kind Kind
	B    bool
	U    uint64
	I    int64
	F    float64
	S    string
	Seq  []*Node
	Map  []NodeEntry
}

// NodeEntry is a key/value pair of a map Node.
type NodeEntry struct {
	Key string
	Val *Node
}

// Get returns the value for key in a map node.
func (n *Node) Get(key string) (*Node, bool) {
	if n == nil || n.Kind != KMap {
		return nil, false
	}
	for _, e := range n.Map {
		if e.Key == key {
			return e.Val, true
		}
	}
	return nil, false
}

// Str returns the string payload of a string node.
func (n *Node) Str() (string, bool) {
	if n == nil || n.Kind != KStr {
		return "", false
	}
	return n.S, true
}

func (n *Node) unexpected() Unexpected {
	switch n.Kind {
	case KNull:
		return Unexpected{Kind: UUnit}
	case KBool:
		return Unexpected{Kind: UBool, B: n.B}
	case KU64:
		return Unexpected{Kind: UUnsigned, U: n.U}
	case KI64:
		return Unexpected{Kind: USigned, I: n.I}
	case KF64:
		return Unexpected{Kind: UFloat, F: n.F}
	case KStr:
		return Unexpected{Kind: UStr, S: n.S}
	case KSeq:
		return Unexpected{Kind: USeq}
	default:
		return Unexpected{Kind: UMap}
	}
}

// SortedMap returns a copy of entries sorted by key with later duplicates
// replacing earlier ones (BTreeMap::insert semantics).
func SortedMap(entries []NodeEntry) []NodeEntry {
	out := make([]NodeEntry, 0, len(entries))
	idx := map[string]int{}
	for _, e := range entries {
		if i, ok := idx[e.Key]; ok {
			out[i].Val = e.Val
			continue
		}
		idx[e.Key] = len(out)
		out = append(out, e)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// ---- Deserialize for Node ---------------------------------------------------

type nodeVisitor struct {
	VisitorBase
	sorted bool
}

func (nodeVisitor) VisitBool(v bool) (any, error) { return &Node{Kind: KBool, B: v}, nil }
func (nodeVisitor) VisitI64(v int64) (any, error) {
	if v >= 0 {
		return &Node{Kind: KU64, U: uint64(v)}, nil
	}
	return &Node{Kind: KI64, I: v}, nil
}
func (nodeVisitor) VisitU64(v uint64) (any, error) { return &Node{Kind: KU64, U: v}, nil }
func (nodeVisitor) VisitF64(v float64) (any, error) {
	if v != v || v > 1.7976931348623157e308 || v < -1.7976931348623157e308 {
		return &Node{Kind: KNull}, nil
	}
	return &Node{Kind: KF64, F: v}, nil
}
func (nodeVisitor) VisitStr(v string) (any, error) { return &Node{Kind: KStr, S: v}, nil }
func (nodeVisitor) VisitNone() (any, error)        { return &Node{Kind: KNull}, nil }
func (nodeVisitor) VisitUnit() (any, error)        { return &Node{Kind: KNull}, nil }
func (n nodeVisitor) VisitSome(d Deserializer) (any, error) {
	return d.Any(n)
}

func (n nodeVisitor) VisitSeq(a SeqAccess) (any, error) {
	out := &Node{Kind: KSeq, Seq: []*Node{}}
	for {
		v, ok, err := a.NextElement(n.deserialize)
		if err != nil {
			return nil, err
		}
		if !ok {
			return out, nil
		}
		out.Seq = append(out.Seq, v.(*Node))
	}
}

func (n nodeVisitor) VisitMap(a MapAccess) (any, error) {
	out := &Node{Kind: KMap}
	for {
		k, ok, err := a.NextKey(String)
		if err != nil {
			return nil, err
		}
		if !ok {
			break
		}
		v, err := a.NextValue(n.deserialize)
		if err != nil {
			return nil, err
		}
		out.Map = append(out.Map, NodeEntry{k.(string), v.(*Node)})
	}
	if n.sorted {
		out.Map = SortedMap(out.Map)
	}
	return out, nil
}

func (n nodeVisitor) deserialize(d Deserializer) (any, error) { return d.Any(n) }

// Value is <serde_json::Value as Deserialize>: deserialize_any with sorted
// objects.
func Value(d Deserializer) (any, error) {
	return d.Any(nodeVisitor{VisitorBase{"any valid JSON value"}, true})
}

// Content is <serde::__private::de::Content as Deserialize>: like Value but
// maps keep document order and duplicates.
func Content(d Deserializer) (any, error) {
	return d.Any(nodeVisitor{VisitorBase{"any value"}, false})
}

// ToValue converts a Content tree (ordered maps) to Value semantics.
func ToValue(n *Node) *Node {
	switch n.Kind {
	case KSeq:
		out := &Node{Kind: KSeq, Seq: make([]*Node, len(n.Seq))}
		for i, e := range n.Seq {
			out.Seq[i] = ToValue(e)
		}
		return out
	case KMap:
		entries := make([]NodeEntry, len(n.Map))
		for i, e := range n.Map {
			entries[i] = NodeEntry{e.Key, ToValue(e.Val)}
		}
		return &Node{Kind: KMap, Map: SortedMap(entries)}
	}
	return n
}

// ---- Deserializer over a Node ---------------------------------------------

// TreeDe deserializes out of an already parsed Node (serde_json::from_value
// and serde's ContentDeserializer). Errors never carry a position.
type TreeDe struct {
	N *Node
	// C selects serde's ContentDeserializer: it finishes sequences and maps
	// with SeqDeserializer::end / MapDeserializer::end, whose messages differ
	// from serde_json::Value's.
	C bool
}

// FromValue mirrors serde_json::from_value for a given T::deserialize.
func FromValue(n *Node, t T) (any, error) { return t(TreeDe{N: n}) }

func (t TreeDe) invalidType(v Visitor) error { return InvalidType(t.N.unexpected(), v.Expecting()) }

func (t TreeDe) Any(v Visitor) (any, error) {
	n := t.N
	switch n.Kind {
	case KNull:
		return v.VisitUnit()
	case KBool:
		return v.VisitBool(n.B)
	case KU64:
		return v.VisitU64(n.U)
	case KI64:
		return v.VisitI64(n.I)
	case KF64:
		return v.VisitF64(n.F)
	case KStr:
		return v.VisitStr(n.S)
	case KSeq:
		return t.visitSeq(v)
	default:
		return t.visitMap(v)
	}
}

func (t TreeDe) visitSeq(v Visitor) (any, error) {
	a := &treeSeq{items: t.N.Seq, c: t.C}
	ret, err := v.VisitSeq(a)
	if err != nil {
		return nil, err
	}
	if a.pos == len(a.items) {
		return ret, nil
	}
	if t.C {
		return nil, InvalidLength(len(a.items), expectedIn(a.pos, "element", "elements", "sequence"))
	}
	return nil, InvalidLength(len(a.items), "fewer elements in array")
}

func (t TreeDe) visitMap(v Visitor) (any, error) {
	a := &treeMap{items: t.N.Map, c: t.C}
	ret, err := v.VisitMap(a)
	if err != nil {
		return nil, err
	}
	if a.pos == len(a.items) {
		return ret, nil
	}
	if t.C {
		return nil, InvalidLength(len(a.items), expectedIn(a.pos, "entry", "entries", "map"))
	}
	return nil, InvalidLength(len(a.items), "fewer elements in map")
}

func (t TreeDe) Bool(v Visitor) (any, error) {
	if t.N.Kind == KBool {
		return v.VisitBool(t.N.B)
	}
	return nil, t.invalidType(v)
}

func (t TreeDe) Number(v Visitor) (any, error) {
	switch t.N.Kind {
	case KU64, KI64, KF64:
		return t.Any(v)
	}
	return nil, t.invalidType(v)
}

func (t TreeDe) Str(v Visitor) (any, error) {
	if t.N.Kind == KStr {
		return v.VisitStr(t.N.S)
	}
	return nil, t.invalidType(v)
}

// Identifier is deserialize_identifier: serde_json::Value forwards it to deserialize_str, ContentDeserializer also takes an
// unsigned integer (visit_u64).
func (t TreeDe) Identifier(v Visitor) (any, error) {
	if t.C && t.N.Kind == KU64 {
		return v.VisitU64(t.N.U)
	}
	return t.Str(v)
}

func (t TreeDe) Option(v Visitor) (any, error) {
	if t.N.Kind == KNull {
		return v.VisitNone()
	}
	return v.VisitSome(t)
}

func (t TreeDe) Unit(v Visitor) (any, error) {
	if t.N.Kind == KNull {
		return v.VisitUnit()
	}
	return nil, t.invalidType(v)
}

func (t TreeDe) Seq(v Visitor) (any, error) {
	if t.N.Kind == KSeq {
		return t.visitSeq(v)
	}
	return nil, t.invalidType(v)
}

func (t TreeDe) Map(v Visitor) (any, error) {
	if t.N.Kind == KMap {
		return t.visitMap(v)
	}
	return nil, t.invalidType(v)
}

func (t TreeDe) Struct(v Visitor) (any, error) {
	switch t.N.Kind {
	case KSeq:
		return t.visitSeq(v)
	case KMap:
		return t.visitMap(v)
	}
	return nil, t.invalidType(v)
}

func (t TreeDe) Enum(v Visitor) (any, error) {
	switch t.N.Kind {
	case KStr:
		return v.VisitEnum(treeEnum{variant: t.N.S})
	case KMap:
		if len(t.N.Map) != 1 {
			return nil, InvalidValue(Unexpected{Kind: UMap}, "map with a single key")
		}
		e := t.N.Map[0]
		return v.VisitEnum(treeEnum{variant: e.Key, val: e.Val})
	}
	return nil, InvalidType(t.N.unexpected(), "string or map")
}

func (t TreeDe) Ignored() error { return nil }

// expectedIn is serde's ExpectedInSeq / ExpectedInMap.
func expectedIn(n int, one, many, container string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s in %s", one, container)
	}
	return fmt.Sprintf("%d %s in %s", n, many, container)
}

type treeSeq struct {
	items []*Node
	pos   int
	c     bool
}

func (s *treeSeq) NextElement(seed T) (any, bool, error) {
	if s.pos >= len(s.items) {
		return nil, false, nil
	}
	n := s.items[s.pos]
	s.pos++
	v, err := seed(TreeDe{N: n, C: s.c})
	if err != nil {
		return nil, false, err
	}
	return v, true, nil
}

type treeMap struct {
	items []NodeEntry
	pos   int
	val   *Node
	c     bool
}

func (m *treeMap) NextKey(seed T) (any, bool, error) {
	if m.pos >= len(m.items) {
		return nil, false, nil
	}
	e := m.items[m.pos]
	m.pos++
	m.val = e.Val
	k, err := seed(TreeDe{N: &Node{Kind: KStr, S: e.Key}, C: m.c})
	if err != nil {
		return nil, false, err
	}
	return k, true, nil
}

func (m *treeMap) NextValue(seed T) (any, error) {
	return seed(TreeDe{N: m.val, C: m.c})
}

type treeEnum struct {
	variant string
	val     *Node
}

func (e treeEnum) Variant(seed T) (any, VariantAccess, error) {
	v, err := seed(TreeDe{N: &Node{Kind: KStr, S: e.variant}})
	if err != nil {
		return nil, nil, err
	}
	return v, e, nil
}

func (e treeEnum) UnitVariant() error {
	if e.val == nil {
		return nil
	}
	_, err := TreeDe{N: e.val}.Unit(unitVisitor{VisitorBase{"unit"}})
	return err
}

func (e treeEnum) NewtypeVariant(seed T) (any, error) {
	if e.val == nil {
		return nil, InvalidType(Unexpected{Kind: UUnitVariant}, "newtype variant")
	}
	return seed(TreeDe{N: e.val})
}

func (e treeEnum) StructVariant(v Visitor) (any, error) {
	if e.val == nil {
		return nil, InvalidType(Unexpected{Kind: UUnitVariant}, "struct variant")
	}
	return TreeDe{N: e.val}.Struct(v)
}

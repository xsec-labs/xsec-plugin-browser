package serdejson

// T is "T::deserialize": it pulls one value of some Rust type out of a
// Deserializer. Values are returned as any (see the typed helpers below).
type T func(d Deserializer) (any, error)

// Visitor is serde::de::Visitor. Every method has the serde default (an
// invalid_type error) in VisitorBase; concrete visitors embed it.
type Visitor interface {
	Expecting() string
	VisitBool(v bool) (any, error)
	VisitI64(v int64) (any, error)
	VisitU64(v uint64) (any, error)
	VisitF64(v float64) (any, error)
	VisitStr(v string) (any, error)
	VisitNone() (any, error)
	VisitSome(d Deserializer) (any, error)
	VisitUnit() (any, error)
	VisitSeq(a SeqAccess) (any, error)
	VisitMap(a MapAccess) (any, error)
	VisitEnum(a EnumAccess) (any, error)
}

// Deserializer is serde::Deserializer reduced to the entry points the
// plugin-host types use.
type Deserializer interface {
	Any(v Visitor) (any, error)
	Bool(v Visitor) (any, error)
	Number(v Visitor) (any, error)
	// Str serves deserialize_str, deserialize_string and deserialize_identifier.
	Str(v Visitor) (any, error)
	Option(v Visitor) (any, error)
	Seq(v Visitor) (any, error)
	Map(v Visitor) (any, error)
	Struct(v Visitor) (any, error)
	Enum(v Visitor) (any, error)
	Unit(v Visitor) (any, error)
	// Ignored is deserialize_ignored_any with IgnoredAny.
	Ignored() error
}

// SeqAccess is serde::de::SeqAccess.
type SeqAccess interface {
	NextElement(seed T) (v any, ok bool, err error)
}

// MapAccess is serde::de::MapAccess.
type MapAccess interface {
	NextKey(seed T) (k any, ok bool, err error)
	NextValue(seed T) (any, error)
}

// EnumAccess is serde::de::EnumAccess followed by VariantAccess::unit_variant
// being the only variant shape the host uses.
type EnumAccess interface {
	Variant(seed T) (v any, va VariantAccess, err error)
}

// VariantAccess is serde::de::VariantAccess.
type VariantAccess interface {
	UnitVariant() error
	NewtypeVariant(seed T) (any, error)
	StructVariant(v Visitor) (any, error)
}

// VisitorBase supplies the default Visitor methods. Exp is Expecting().
type VisitorBase struct{ Exp string }

func (b VisitorBase) Expecting() string { return b.Exp }
func (b VisitorBase) VisitBool(v bool) (any, error) {
	return nil, InvalidType(Unexpected{Kind: UBool, B: v}, b.Exp)
}
func (b VisitorBase) VisitI64(v int64) (any, error) {
	return nil, InvalidType(Unexpected{Kind: USigned, I: v}, b.Exp)
}
func (b VisitorBase) VisitU64(v uint64) (any, error) {
	return nil, InvalidType(Unexpected{Kind: UUnsigned, U: v}, b.Exp)
}
func (b VisitorBase) VisitF64(v float64) (any, error) {
	return nil, InvalidType(Unexpected{Kind: UFloat, F: v}, b.Exp)
}
func (b VisitorBase) VisitStr(v string) (any, error) {
	return nil, InvalidType(Unexpected{Kind: UStr, S: v}, b.Exp)
}
func (b VisitorBase) VisitNone() (any, error) {
	return nil, InvalidType(Unexpected{Kind: UOption}, b.Exp)
}
func (b VisitorBase) VisitSome(Deserializer) (any, error) {
	return nil, InvalidType(Unexpected{Kind: UOption}, b.Exp)
}
func (b VisitorBase) VisitUnit() (any, error) {
	return nil, InvalidType(Unexpected{Kind: UUnit}, b.Exp)
}
func (b VisitorBase) VisitSeq(SeqAccess) (any, error) {
	return nil, InvalidType(Unexpected{Kind: USeq}, b.Exp)
}
func (b VisitorBase) VisitMap(MapAccess) (any, error) {
	return nil, InvalidType(Unexpected{Kind: UMap}, b.Exp)
}
func (b VisitorBase) VisitEnum(EnumAccess) (any, error) {
	return nil, InvalidType(Unexpected{Kind: UEnum}, b.Exp)
}

// ---- primitive Deserialize impls -----------------------------------------

type stringVisitor struct{ VisitorBase }

func (stringVisitor) VisitStr(v string) (any, error) { return v, nil }

// String is <String as Deserialize>.
func String(d Deserializer) (any, error) {
	return d.Str(stringVisitor{VisitorBase{"a string"}})
}

type boolVisitor struct{ VisitorBase }

func (boolVisitor) VisitBool(v bool) (any, error) { return v, nil }

// Bool is <bool as Deserialize>.
func Bool(d Deserializer) (any, error) { return d.Bool(boolVisitor{VisitorBase{"a boolean"}}) }

type uintVisitor struct {
	VisitorBase
	max uint64
}

func (v uintVisitor) VisitU64(n uint64) (any, error) {
	if n <= v.max {
		return n, nil
	}
	return nil, InvalidValue(Unexpected{Kind: UUnsigned, U: n}, v.Exp)
}

func (v uintVisitor) VisitI64(n int64) (any, error) {
	if n >= 0 && uint64(n) <= v.max {
		return uint64(n), nil
	}
	return nil, InvalidValue(Unexpected{Kind: USigned, I: n}, v.Exp)
}

// U32 is <u32 as Deserialize>; the result is a uint64.
func U32(d Deserializer) (any, error) {
	return d.Number(uintVisitor{VisitorBase{"u32"}, 1<<32 - 1})
}

// U64 is <u64 as Deserialize>.
func U64(d Deserializer) (any, error) {
	return d.Number(uintVisitor{VisitorBase{"u64"}, 1<<64 - 1})
}

type f64Visitor struct{ VisitorBase }

func (f64Visitor) VisitF64(v float64) (any, error) { return v, nil }
func (f64Visitor) VisitU64(v uint64) (any, error)  { return float64(v), nil }
func (f64Visitor) VisitI64(v int64) (any, error)   { return float64(v), nil }

// F64 is <f64 as Deserialize>.
func F64(d Deserializer) (any, error) { return d.Number(f64Visitor{VisitorBase{"f64"}}) }

type optionVisitor struct {
	VisitorBase
	inner T
}

func (o optionVisitor) VisitNone() (any, error) { return nil, nil }
func (o optionVisitor) VisitUnit() (any, error) { return nil, nil }
func (o optionVisitor) VisitSome(d Deserializer) (any, error) {
	return o.inner(d)
}

// Option is <Option<U> as Deserialize>; None is returned as nil.
func Option(inner T) T {
	return func(d Deserializer) (any, error) {
		return d.Option(optionVisitor{VisitorBase{"option"}, inner})
	}
}

type vecVisitor struct {
	VisitorBase
	inner T
}

func (v vecVisitor) VisitSeq(a SeqAccess) (any, error) {
	out := []any{}
	for {
		el, ok, err := a.NextElement(v.inner)
		if err != nil {
			return nil, err
		}
		if !ok {
			return out, nil
		}
		out = append(out, el)
	}
}

// Vec is <Vec<U> as Deserialize>; the result is []any.
func Vec(inner T) T {
	return func(d Deserializer) (any, error) {
		return d.Seq(vecVisitor{VisitorBase{"a sequence"}, inner})
	}
}

// Entry is one key/value pair of a decoded map.
type Entry struct {
	Key string
	Val any
}

// MapValue is the result of decoding a map: entries sorted by key with later
// duplicates replacing earlier ones, which is what both BTreeMap and a
// HashMap observed through sorted iteration look like.
type MapValue []Entry

type mapVisitor struct {
	VisitorBase
	val T
}

func (m mapVisitor) VisitMap(a MapAccess) (any, error) {
	var out MapValue
	for {
		k, ok, err := a.NextKey(String)
		if err != nil {
			return nil, err
		}
		if !ok {
			return out, nil
		}
		v, err := a.NextValue(m.val)
		if err != nil {
			return nil, err
		}
		out = out.set(k.(string), v)
	}
}

func (m MapValue) set(key string, v any) MapValue {
	lo, hi := 0, len(m)
	for lo < hi {
		mid := (lo + hi) / 2
		if m[mid].Key < key {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	if lo < len(m) && m[lo].Key == key {
		m[lo].Val = v
		return m
	}
	m = append(m, Entry{})
	copy(m[lo+1:], m[lo:])
	m[lo] = Entry{key, v}
	return m
}

// Get returns the value stored under key.
func (m MapValue) Get(key string) (any, bool) {
	for _, e := range m {
		if e.Key == key {
			return e.Val, true
		}
	}
	return nil, false
}

// Map is <BTreeMap<String, U> as Deserialize> (and HashMap<String, U>).
func Map(val T) T {
	return func(d Deserializer) (any, error) {
		return d.Map(mapVisitor{VisitorBase{"a map"}, val})
	}
}

// Ignored is serde::de::IgnoredAny.
func Ignored(d Deserializer) (any, error) { return nil, d.Ignored() }

type ignoredAnyVisitor struct{ VisitorBase }

func (ignoredAnyVisitor) VisitBool(bool) (any, error)   { return nil, nil }
func (ignoredAnyVisitor) VisitI64(int64) (any, error)   { return nil, nil }
func (ignoredAnyVisitor) VisitU64(uint64) (any, error)  { return nil, nil }
func (ignoredAnyVisitor) VisitF64(float64) (any, error) { return nil, nil }
func (ignoredAnyVisitor) VisitStr(string) (any, error)  { return nil, nil }
func (ignoredAnyVisitor) VisitNone() (any, error)       { return nil, nil }
func (ignoredAnyVisitor) VisitUnit() (any, error)       { return nil, nil }

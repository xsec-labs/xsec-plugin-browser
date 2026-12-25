package serdejson

// peekInvalidType is Deserializer::peek_invalid_type: it consumes a scalar so
// that the position points at its last byte, then builds invalid_type.
func (d *De) peekInvalidType(exp string) error {
	var err error
	switch c := d.peekOrNull(); {
	case c == 'n':
		d.eat()
		if e := d.parseIdent("ull"); e != nil {
			return e
		}
		err = InvalidType(Unexpected{Kind: UUnit}, exp)
	case c == 't':
		d.eat()
		if e := d.parseIdent("rue"); e != nil {
			return e
		}
		err = InvalidType(Unexpected{Kind: UBool, B: true}, exp)
	case c == 'f':
		d.eat()
		if e := d.parseIdent("alse"); e != nil {
			return e
		}
		err = InvalidType(Unexpected{Kind: UBool, B: false}, exp)
	case c == '-':
		d.eat()
		n, e := d.parseInteger(false)
		if e != nil {
			return e
		}
		err = n.invalidType(exp)
	case c >= '0' && c <= '9':
		n, e := d.parseInteger(true)
		if e != nil {
			return e
		}
		err = n.invalidType(exp)
	case c == '"':
		d.eat()
		s, e := d.parseStr()
		if e != nil {
			return e
		}
		err = InvalidType(Unexpected{Kind: UStr, S: s}, exp)
	case c == '[':
		err = InvalidType(Unexpected{Kind: USeq}, exp)
	case c == '{':
		err = InvalidType(Unexpected{Kind: UMap}, exp)
	default:
		err = d.peekErr(msgExpectedValue)
	}
	return d.fixPosition(err)
}

func (d *De) checkRecursion() error {
	d.depth--
	if d.depth == 0 {
		return d.peekErr(msgRecursion)
	}
	return nil
}

func (d *De) finishSeq(v Visitor) (any, error) {
	if err := d.checkRecursion(); err != nil {
		return nil, err
	}
	d.eat()
	ret, rerr := v.VisitSeq(&seqAccess{de: d, first: true})
	d.depth++
	eerr := d.endSeq()
	if rerr != nil {
		return nil, rerr
	}
	return ret, eerr
}

func (d *De) finishMap(v Visitor) (any, error) {
	if err := d.checkRecursion(); err != nil {
		return nil, err
	}
	d.eat()
	ret, rerr := v.VisitMap(&mapAccess{de: d, first: true})
	d.depth++
	eerr := d.endMap()
	if rerr != nil {
		return nil, rerr
	}
	return ret, eerr
}

func (d *De) fixed(v any, err error) (any, error) {
	if err != nil {
		return nil, d.fixPosition(err)
	}
	return v, nil
}

// Any is deserialize_any.
func (d *De) Any(v Visitor) (any, error) {
	peek, ok := d.parseWhitespace()
	if !ok {
		return nil, d.peekErr(msgEOFValue)
	}
	var (
		val any
		err error
	)
	switch {
	case peek == 'n':
		d.eat()
		if err = d.parseIdent("ull"); err != nil {
			return nil, err
		}
		val, err = v.VisitUnit()
	case peek == 't':
		d.eat()
		if err = d.parseIdent("rue"); err != nil {
			return nil, err
		}
		val, err = v.VisitBool(true)
	case peek == 'f':
		d.eat()
		if err = d.parseIdent("alse"); err != nil {
			return nil, err
		}
		val, err = v.VisitBool(false)
	case peek == '-':
		d.eat()
		n, e := d.parseInteger(false)
		if e != nil {
			return nil, e
		}
		val, err = n.visit(v)
	case peek >= '0' && peek <= '9':
		n, e := d.parseInteger(true)
		if e != nil {
			return nil, e
		}
		val, err = n.visit(v)
	case peek == '"':
		d.eat()
		s, e := d.parseStr()
		if e != nil {
			return nil, e
		}
		val, err = v.VisitStr(s)
	case peek == '[':
		val, err = d.finishSeq(v)
	case peek == '{':
		val, err = d.finishMap(v)
	default:
		err = d.peekErr(msgExpectedValue)
	}
	return d.fixed(val, err)
}

// Bool is deserialize_bool.
func (d *De) Bool(v Visitor) (any, error) {
	peek, ok := d.parseWhitespace()
	if !ok {
		return nil, d.peekErr(msgEOFValue)
	}
	var (
		val any
		err error
	)
	switch peek {
	case 't':
		d.eat()
		if err = d.parseIdent("rue"); err != nil {
			return nil, err
		}
		val, err = v.VisitBool(true)
	case 'f':
		d.eat()
		if err = d.parseIdent("alse"); err != nil {
			return nil, err
		}
		val, err = v.VisitBool(false)
	default:
		err = d.peekInvalidType(v.Expecting())
	}
	return d.fixed(val, err)
}

// Number is deserialize_{i,u,f}*.
func (d *De) Number(v Visitor) (any, error) {
	peek, ok := d.parseWhitespace()
	if !ok {
		return nil, d.peekErr(msgEOFValue)
	}
	var (
		val any
		err error
	)
	switch {
	case peek == '-':
		d.eat()
		n, e := d.parseInteger(false)
		if e != nil {
			return nil, e
		}
		val, err = n.visit(v)
	case peek >= '0' && peek <= '9':
		n, e := d.parseInteger(true)
		if e != nil {
			return nil, e
		}
		val, err = n.visit(v)
	default:
		err = d.peekInvalidType(v.Expecting())
	}
	return d.fixed(val, err)
}

// Str is deserialize_str / string / identifier.
func (d *De) Str(v Visitor) (any, error) {
	peek, ok := d.parseWhitespace()
	if !ok {
		return nil, d.peekErr(msgEOFValue)
	}
	var (
		val any
		err error
	)
	if peek == '"' {
		d.eat()
		s, e := d.parseStr()
		if e != nil {
			return nil, e
		}
		val, err = v.VisitStr(s)
	} else {
		err = d.peekInvalidType(v.Expecting())
	}
	return d.fixed(val, err)
}

// Option is deserialize_option.
func (d *De) Option(v Visitor) (any, error) {
	if b, ok := d.parseWhitespace(); ok && b == 'n' {
		d.eat()
		if err := d.parseIdent("ull"); err != nil {
			return nil, err
		}
		return v.VisitNone()
	}
	return v.VisitSome(d)
}

// Unit is deserialize_unit.
func (d *De) Unit(v Visitor) (any, error) {
	peek, ok := d.parseWhitespace()
	if !ok {
		return nil, d.peekErr(msgEOFValue)
	}
	var (
		val any
		err error
	)
	if peek == 'n' {
		d.eat()
		if err = d.parseIdent("ull"); err != nil {
			return nil, err
		}
		val, err = v.VisitUnit()
	} else {
		err = d.peekInvalidType(v.Expecting())
	}
	return d.fixed(val, err)
}

// Seq is deserialize_seq.
func (d *De) Seq(v Visitor) (any, error) {
	peek, ok := d.parseWhitespace()
	if !ok {
		return nil, d.peekErr(msgEOFValue)
	}
	var (
		val any
		err error
	)
	if peek == '[' {
		val, err = d.finishSeq(v)
	} else {
		err = d.peekInvalidType(v.Expecting())
	}
	return d.fixed(val, err)
}

// Map is deserialize_map.
func (d *De) Map(v Visitor) (any, error) {
	peek, ok := d.parseWhitespace()
	if !ok {
		return nil, d.peekErr(msgEOFValue)
	}
	var (
		val any
		err error
	)
	if peek == '{' {
		val, err = d.finishMap(v)
	} else {
		err = d.peekInvalidType(v.Expecting())
	}
	return d.fixed(val, err)
}

// Struct is deserialize_struct.
func (d *De) Struct(v Visitor) (any, error) {
	peek, ok := d.parseWhitespace()
	if !ok {
		return nil, d.peekErr(msgEOFValue)
	}
	var (
		val any
		err error
	)
	switch peek {
	case '[':
		val, err = d.finishSeq(v)
	case '{':
		val, err = d.finishMap(v)
	default:
		err = d.peekInvalidType(v.Expecting())
	}
	return d.fixed(val, err)
}

// Enum is deserialize_enum.
func (d *De) Enum(v Visitor) (any, error) {
	b, ok := d.parseWhitespace()
	switch {
	case ok && b == '{':
		if err := d.checkRecursion(); err != nil {
			return nil, err
		}
		d.eat()
		ret, err := v.VisitEnum(&variantAccess{de: d})
		d.depth++
		if err != nil {
			return nil, err
		}
		b2, ok2 := d.parseWhitespace()
		switch {
		case ok2 && b2 == '}':
			d.eat()
			return ret, nil
		case ok2:
			return nil, d.errAt(msgExpectedValue)
		}
		return nil, d.errAt(msgEOFObject)
	case ok && b == '"':
		return v.VisitEnum(&unitVariantAccess{de: d})
	case ok:
		return nil, d.peekErr(msgExpectedValue)
	}
	return nil, d.peekErr(msgEOFValue)
}

// Ignored is deserialize_ignored_any.
func (d *De) Ignored() error { return d.ignoreValue() }

// ---- SeqAccess / MapAccess -----------------------------------------------

type seqAccess struct {
	de    *De
	first bool
}

func (s *seqAccess) NextElement(seed T) (any, bool, error) {
	d := s.de
	peek, ok := d.parseWhitespace()
	if !ok {
		return nil, false, d.peekErr(msgEOFList)
	}
	switch {
	case peek == ']':
		return nil, false, nil
	case s.first:
		s.first = false
	case peek == ',':
		d.eat()
		b, ok := d.parseWhitespace()
		switch {
		case ok && b == ']':
			return nil, false, d.peekErr(msgTrailingComma)
		case !ok:
			return nil, false, d.peekErr(msgEOFValue)
		}
	default:
		return nil, false, d.peekErr(msgExpectedListCE)
	}
	v, err := seed(d)
	if err != nil {
		return nil, false, err
	}
	return v, true, nil
}

type mapAccess struct {
	de    *De
	first bool
}

func (m *mapAccess) NextKey(seed T) (any, bool, error) {
	d := m.de
	peek, ok := d.parseWhitespace()
	if !ok {
		return nil, false, d.peekErr(msgEOFObject)
	}
	switch {
	case peek == '}':
		return nil, false, nil
	case m.first:
		m.first = false
		if peek != '"' {
			return nil, false, d.peekErr(msgKeyMustBeStr)
		}
	case peek == ',':
		d.eat()
		b, ok := d.parseWhitespace()
		switch {
		case !ok:
			return nil, false, d.peekErr(msgEOFValue)
		case b == '}':
			return nil, false, d.peekErr(msgTrailingComma)
		case b != '"':
			return nil, false, d.peekErr(msgKeyMustBeStr)
		}
	default:
		return nil, false, d.peekErr(msgExpectedObjCE)
	}
	k, err := seed(mapKey{d})
	if err != nil {
		return nil, false, err
	}
	return k, true, nil
}

func (m *mapAccess) NextValue(seed T) (any, error) {
	if err := m.de.parseObjectColon(); err != nil {
		return nil, err
	}
	return seed(m.de)
}

// ---- enums ---------------------------------------------------------------

type variantAccess struct{ de *De }

func (a *variantAccess) Variant(seed T) (any, VariantAccess, error) {
	d := a.de
	b, ok := d.parseWhitespace()
	switch {
	case !ok:
		return nil, nil, d.peekErr(msgEOFObject)
	case b == '}':
		return nil, nil, d.peekErr(msgExpectedValue)
	case b != '"':
		return nil, nil, d.peekErr(msgKeyMustBeStr)
	}
	val, err := seed(mapKey{d})
	if err != nil {
		return nil, nil, d.fixPosition(err)
	}
	if err := d.parseObjectColon(); err != nil {
		return nil, nil, err
	}
	return val, a, nil
}

func (a *variantAccess) UnitVariant() error {
	_, err := a.de.Unit(unitVisitor{VisitorBase{"unit"}})
	return err
}

func (a *variantAccess) NewtypeVariant(seed T) (any, error) { return seed(a.de) }

func (a *variantAccess) StructVariant(v Visitor) (any, error) { return a.de.Struct(v) }

type unitVariantAccess struct{ de *De }

func (a *unitVariantAccess) Variant(seed T) (any, VariantAccess, error) {
	v, err := seed(a.de)
	if err != nil {
		return nil, nil, err
	}
	return v, a, nil
}

func (a *unitVariantAccess) UnitVariant() error { return nil }

func (a *unitVariantAccess) NewtypeVariant(T) (any, error) {
	return nil, InvalidType(Unexpected{Kind: UUnitVariant}, "newtype variant")
}

func (a *unitVariantAccess) StructVariant(Visitor) (any, error) {
	return nil, InvalidType(Unexpected{Kind: UUnitVariant}, "struct variant")
}

type unitVisitor struct{ VisitorBase }

func (unitVisitor) VisitUnit() (any, error) { return nil, nil }

// ---- map keys -------------------------------------------------------------

// mapKey is serde_json's MapKey: only used after peeking a '"'.
type mapKey struct{ de *De }

func (k mapKey) Any(v Visitor) (any, error) {
	k.de.eat()
	s, err := k.de.parseStr()
	if err != nil {
		return nil, err
	}
	return v.VisitStr(s)
}

func (k mapKey) Number(v Visitor) (any, error) {
	d := k.de
	d.eat()
	if b, ok := d.peek(); !ok || !((b >= '0' && b <= '9') || b == '-') {
		return nil, d.errAt("invalid value: expected key to be a number in quotes")
	}
	val, err := d.Number(v)
	if err != nil {
		return nil, err
	}
	if b, ok := d.peek(); !ok || b != '"' {
		return nil, d.peekErr("expected `\"`")
	}
	d.eat()
	return val, nil
}

func (k mapKey) Bool(v Visitor) (any, error) {
	d := k.de
	d.eat()
	b, ok := d.next()
	if !ok {
		return nil, d.peekErr(msgEOFValue)
	}
	var (
		val any
		err error
	)
	switch b {
	case 't':
		if err = d.parseIdent("rue\""); err != nil {
			return nil, err
		}
		val, err = v.VisitBool(true)
	case 'f':
		if err = d.parseIdent("alse\""); err != nil {
			return nil, err
		}
		val, err = v.VisitBool(false)
	default:
		s, e := d.parseStr()
		if e != nil {
			return nil, e
		}
		err = InvalidType(Unexpected{Kind: UStr, S: s}, v.Expecting())
	}
	return d.fixed(val, err)
}

func (k mapKey) Option(v Visitor) (any, error) { return v.VisitSome(k) }
func (k mapKey) Str(v Visitor) (any, error)    { return k.Any(v) }
func (k mapKey) Seq(v Visitor) (any, error)    { return k.Any(v) }
func (k mapKey) Map(v Visitor) (any, error)    { return k.Any(v) }
func (k mapKey) Struct(v Visitor) (any, error) { return k.Any(v) }
func (k mapKey) Unit(v Visitor) (any, error)   { return k.Any(v) }
func (k mapKey) Enum(v Visitor) (any, error)   { return k.de.Enum(v) }
func (k mapKey) Ignored() error {
	_, err := k.Any(ignoredAnyVisitor{})
	return err
}

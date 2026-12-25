package serdejson

import (
	"bytes"
	"math"
	"strconv"
	"unicode/utf8"
)

// De is serde_json::Deserializer<SliceRead>.
type De struct {
	data    []byte
	idx     int
	scratch []byte
	depth   uint8
}

// NewDe mirrors Deserializer::from_slice.
func NewDe(data []byte) *De { return &De{data: data, depth: 128} }

// FromSlice mirrors serde_json::from_slice for a given T::deserialize.
func FromSlice(data []byte, t T) (any, error) {
	d := NewDe(data)
	v, err := t(d)
	if err != nil {
		return nil, err
	}
	if err := d.End(); err != nil {
		return nil, err
	}
	return v, nil
}

// End is Deserializer::end.
func (d *De) End() error {
	if _, ok := d.parseWhitespace(); ok {
		return d.peekErr(msgTrailingChars)
	}
	return nil
}

func positionOfIndex(data []byte, i int) (line, col int) {
	if i > len(data) {
		i = len(data)
	}
	head := data[:i]
	start := bytes.LastIndexByte(head, '\n') + 1
	return 1 + bytes.Count(data[:start], []byte{'\n'}), i - start
}

func (d *De) position() (int, int) { return positionOfIndex(d.data, d.idx) }
func (d *De) peekPosition() (int, int) {
	i := d.idx + 1
	if i > len(d.data) {
		i = len(d.data)
	}
	return positionOfIndex(d.data, i)
}

func (d *De) errAt(msg string) error {
	l, c := d.position()
	return syntax(msg, l, c)
}

func (d *De) peekErr(msg string) error {
	l, c := d.peekPosition()
	return syntax(msg, l, c)
}

func (d *De) fixPosition(err error) error {
	if e, ok := err.(*Error); ok && e.Line == 0 {
		return d.errAt(e.Msg)
	}
	return err
}

func (d *De) peek() (byte, bool) {
	if d.idx < len(d.data) {
		return d.data[d.idx], true
	}
	return 0, false
}

func (d *De) peekOrNull() byte {
	b, _ := d.peek()
	return b
}

func (d *De) eat() { d.idx++ }

func (d *De) next() (byte, bool) {
	if d.idx < len(d.data) {
		b := d.data[d.idx]
		d.idx++
		return b, true
	}
	return 0, false
}

func (d *De) nextOrNull() byte {
	b, _ := d.next()
	return b
}

func (d *De) parseWhitespace() (byte, bool) {
	for {
		b, ok := d.peek()
		if ok && (b == ' ' || b == '\n' || b == '\t' || b == '\r') {
			d.eat()
			continue
		}
		return b, ok
	}
}

func (d *De) parseIdent(ident string) error {
	for i := 0; i < len(ident); i++ {
		b, ok := d.next()
		if !ok {
			return d.errAt(msgEOFValue)
		}
		if b != ident[i] {
			return d.errAt(msgExpectedIdent)
		}
	}
	return nil
}

// ---- numbers --------------------------------------------------------------

type numKind uint8

const (
	numF64 numKind = iota
	numU64
	numI64
)

type parserNumber struct {
	kind numKind
	f    float64
	u    uint64
	i    int64
}

func (n parserNumber) visit(v Visitor) (any, error) {
	switch n.kind {
	case numF64:
		return v.VisitF64(n.f)
	case numU64:
		return v.VisitU64(n.u)
	default:
		return v.VisitI64(n.i)
	}
}

func (n parserNumber) invalidType(exp string) error {
	switch n.kind {
	case numF64:
		return InvalidType(Unexpected{Kind: UFloat, F: n.f}, exp)
	case numU64:
		return InvalidType(Unexpected{Kind: UUnsigned, U: n.u}, exp)
	default:
		return InvalidType(Unexpected{Kind: USigned, I: n.i}, exp)
	}
}

func overflowU64(sig, digit uint64) bool {
	const c = math.MaxUint64
	return sig >= c/10 && (sig > c/10 || digit > c%10)
}

func overflowI32(exp, digit int32) bool {
	const c = math.MaxInt32
	return exp >= c/10 && (exp > c/10 || digit > c%10)
}

func (d *De) parseInteger(positive bool) (parserNumber, error) {
	next, ok := d.next()
	if !ok {
		return parserNumber{}, d.errAt(msgEOFValue)
	}
	switch {
	case next == '0':
		if c := d.peekOrNull(); c >= '0' && c <= '9' {
			return parserNumber{}, d.peekErr(msgInvalidNumber)
		}
		return d.parseNumber(positive, 0)
	case next >= '1' && next <= '9':
		sig := uint64(next - '0')
		for {
			c := d.peekOrNull()
			if c < '0' || c > '9' {
				return d.parseNumber(positive, sig)
			}
			digit := uint64(c - '0')
			if overflowU64(sig, digit) {
				f, err := d.parseLongInteger(positive, sig)
				if err != nil {
					return parserNumber{}, err
				}
				return parserNumber{kind: numF64, f: f}, nil
			}
			d.eat()
			sig = sig*10 + digit
		}
	default:
		return parserNumber{}, d.errAt(msgInvalidNumber)
	}
}

func (d *De) parseNumber(positive bool, sig uint64) (parserNumber, error) {
	switch d.peekOrNull() {
	case '.':
		f, err := d.parseDecimal(positive, sig, 0)
		return parserNumber{kind: numF64, f: f}, err
	case 'e', 'E':
		f, err := d.parseExponent(positive, sig, 0)
		return parserNumber{kind: numF64, f: f}, err
	}
	if positive {
		return parserNumber{kind: numU64, u: sig}, nil
	}
	neg := -int64(sig) // wrapping_neg
	if neg >= 0 {
		return parserNumber{kind: numF64, f: -float64(sig)}, nil
	}
	return parserNumber{kind: numI64, i: neg}, nil
}

func (d *De) parseDecimal(positive bool, sig uint64, expBefore int32) (float64, error) {
	d.eat()
	var expAfter int32
	for {
		c := d.peekOrNull()
		if c < '0' || c > '9' {
			break
		}
		digit := uint64(c - '0')
		if overflowU64(sig, digit) {
			return d.parseDecimalOverflow(positive, sig, expBefore+expAfter)
		}
		d.eat()
		sig = sig*10 + digit
		expAfter--
	}
	if expAfter == 0 {
		if _, ok := d.peek(); ok {
			return 0, d.peekErr(msgInvalidNumber)
		}
		return 0, d.peekErr(msgEOFValue)
	}
	exp := expBefore + expAfter
	switch d.peekOrNull() {
	case 'e', 'E':
		return d.parseExponent(positive, sig, exp)
	}
	return d.f64FromParts(positive, sig, exp)
}

func (d *De) parseExponent(positive bool, sig uint64, startingExp int32) (float64, error) {
	d.eat()
	positiveExp := true
	switch d.peekOrNull() {
	case '+':
		d.eat()
	case '-':
		d.eat()
		positiveExp = false
	}
	next, ok := d.next()
	if !ok {
		return 0, d.errAt(msgEOFValue)
	}
	if next < '0' || next > '9' {
		return 0, d.errAt(msgInvalidNumber)
	}
	exp := int32(next - '0')
	for {
		c := d.peekOrNull()
		if c < '0' || c > '9' {
			break
		}
		d.eat()
		digit := int32(c - '0')
		if overflowI32(exp, digit) {
			return d.parseExponentOverflow(positive, sig == 0, positiveExp)
		}
		exp = exp*10 + digit
	}
	var final int32
	if positiveExp {
		final = satAdd(startingExp, exp)
	} else {
		final = satSub(startingExp, exp)
	}
	return d.f64FromParts(positive, sig, final)
}

func satAdd(a, b int32) int32 {
	s := int64(a) + int64(b)
	if s > math.MaxInt32 {
		return math.MaxInt32
	}
	if s < math.MinInt32 {
		return math.MinInt32
	}
	return int32(s)
}

func satSub(a, b int32) int32 { return satAdd(a, -b) }

var pow10 = func() [309]float64 {
	var t [309]float64
	for i := range t {
		t[i], _ = strconv.ParseFloat("1e"+strconv.Itoa(i), 64)
	}
	return t
}()

func (d *De) f64FromParts(positive bool, sig uint64, exponent int32) (float64, error) {
	f := float64(sig)
	for {
		var pow float64
		have := false
		if exponent != math.MinInt32 {
			abs := exponent
			if abs < 0 {
				abs = -abs
			}
			if int(abs) < len(pow10) {
				pow, have = pow10[abs], true
			}
		}
		if have {
			if exponent >= 0 {
				f *= pow
				if math.IsInf(f, 0) {
					return 0, d.errAt(msgOutOfRange)
				}
			} else {
				f /= pow
			}
			break
		}
		if f == 0 {
			break
		}
		if exponent >= 0 {
			return 0, d.errAt(msgOutOfRange)
		}
		f /= 1e308
		exponent += 308
	}
	if positive {
		return f, nil
	}
	return -f, nil
}

func (d *De) parseLongInteger(positive bool, sig uint64) (float64, error) {
	var exponent int32
	for {
		switch c := d.peekOrNull(); {
		case c >= '0' && c <= '9':
			d.eat()
			exponent++
		case c == '.':
			return d.parseDecimal(positive, sig, exponent)
		case c == 'e' || c == 'E':
			return d.parseExponent(positive, sig, exponent)
		default:
			return d.f64FromParts(positive, sig, exponent)
		}
	}
}

func (d *De) parseDecimalOverflow(positive bool, sig uint64, exponent int32) (float64, error) {
	for c := d.peekOrNull(); c >= '0' && c <= '9'; c = d.peekOrNull() {
		d.eat()
	}
	switch d.peekOrNull() {
	case 'e', 'E':
		return d.parseExponent(positive, sig, exponent)
	}
	return d.f64FromParts(positive, sig, exponent)
}

func (d *De) parseExponentOverflow(positive, zeroSig, positiveExp bool) (float64, error) {
	if !zeroSig && positiveExp {
		return 0, d.errAt(msgOutOfRange)
	}
	for c := d.peekOrNull(); c >= '0' && c <= '9'; c = d.peekOrNull() {
		d.eat()
	}
	if positive {
		return 0, nil
	}
	return math.Copysign(0, -1), nil
}

// ---- strings --------------------------------------------------------------

func isEscape(b byte) bool { return b == '"' || b == '\\' || b < 0x20 }

func (d *De) skipToEscape() {
	for d.idx < len(d.data) && !isEscape(d.data[d.idx]) {
		d.idx++
	}
}

// parseStr is SliceRead::parse_str (validate = true). The opening quote has
// already been consumed.
func (d *De) parseStr() (string, error) {
	d.scratch = d.scratch[:0]
	start := d.idx
	for {
		d.skipToEscape()
		if d.idx == len(d.data) {
			return "", d.errAt(msgEOFString)
		}
		switch d.data[d.idx] {
		case '"':
			var s []byte
			if len(d.scratch) == 0 {
				s = d.data[start:d.idx]
			} else {
				d.scratch = append(d.scratch, d.data[start:d.idx]...)
				s = d.scratch
			}
			d.idx++
			if !utf8.Valid(s) {
				return "", d.errAt(msgInvalidUnicode)
			}
			return string(s), nil
		case '\\':
			d.scratch = append(d.scratch, d.data[start:d.idx]...)
			d.idx++
			if err := d.parseEscape(); err != nil {
				return "", err
			}
			start = d.idx
		default:
			d.idx++
			return "", d.errAt(msgControlChar)
		}
	}
}

func (d *De) nextOrEOF() (byte, error) {
	b, ok := d.next()
	if !ok {
		return 0, d.errAt(msgEOFString)
	}
	return b, nil
}

func (d *De) peekOrEOF() (byte, error) {
	b, ok := d.peek()
	if !ok {
		return 0, d.errAt(msgEOFString)
	}
	return b, nil
}

func (d *De) parseEscape() error {
	ch, err := d.nextOrEOF()
	if err != nil {
		return err
	}
	switch ch {
	case '"':
		d.scratch = append(d.scratch, '"')
	case '\\':
		d.scratch = append(d.scratch, '\\')
	case '/':
		d.scratch = append(d.scratch, '/')
	case 'b':
		d.scratch = append(d.scratch, 0x08)
	case 'f':
		d.scratch = append(d.scratch, 0x0c)
	case 'n':
		d.scratch = append(d.scratch, '\n')
	case 'r':
		d.scratch = append(d.scratch, '\r')
	case 't':
		d.scratch = append(d.scratch, '\t')
	case 'u':
		return d.parseUnicodeEscape()
	default:
		return d.errAt(msgInvalidEscape)
	}
	return nil
}

func hexVal(b byte) int {
	switch {
	case b >= '0' && b <= '9':
		return int(b - '0')
	case b >= 'a' && b <= 'f':
		return int(b-'a') + 10
	case b >= 'A' && b <= 'F':
		return int(b-'A') + 10
	}
	return -1
}

func (d *De) decodeHexEscape() (uint16, error) {
	if len(d.data)-d.idx < 4 {
		d.idx = len(d.data)
		return 0, d.errAt(msgEOFString)
	}
	a, b, c, e := hexVal(d.data[d.idx]), hexVal(d.data[d.idx+1]), hexVal(d.data[d.idx+2]), hexVal(d.data[d.idx+3])
	d.idx += 4
	if a < 0 || b < 0 || c < 0 || e < 0 {
		return 0, d.errAt(msgInvalidEscape)
	}
	return uint16(a<<12 | b<<8 | c<<4 | e), nil
}

func (d *De) pushCodepoint(n uint32) {
	d.scratch = utf8.AppendRune(d.scratch, rune(n))
}

func (d *De) parseUnicodeEscape() error {
	n, err := d.decodeHexEscape()
	if err != nil {
		return err
	}
	if n >= 0xDC00 && n <= 0xDFFF {
		return d.errAt(msgLoneSurrogate)
	}
	for {
		if n < 0xD800 || n > 0xDBFF {
			d.pushCodepoint(uint32(n))
			return nil
		}
		n1 := n
		b, err := d.peekOrEOF()
		if err != nil {
			return err
		}
		if b != '\\' {
			d.eat()
			return d.errAt(msgUnexpectedEnd)
		}
		d.eat()
		b, err = d.peekOrEOF()
		if err != nil {
			return err
		}
		if b != 'u' {
			d.eat()
			return d.errAt(msgUnexpectedEnd)
		}
		d.eat()
		n2, err := d.decodeHexEscape()
		if err != nil {
			return err
		}
		if n2 < 0xDC00 || n2 > 0xDFFF {
			return d.errAt(msgLoneSurrogate)
		}
		d.pushCodepoint(((uint32(n1) - 0xD800) << 10) | (uint32(n2) - 0xDC00) + 0x10000)
		return nil
	}
}

func (d *De) ignoreStr() error {
	for {
		d.skipToEscape()
		if d.idx == len(d.data) {
			return d.errAt(msgEOFString)
		}
		switch d.data[d.idx] {
		case '"':
			d.idx++
			return nil
		case '\\':
			d.idx++
			ch, err := d.nextOrEOF()
			if err != nil {
				return err
			}
			switch ch {
			case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
			case 'u':
				if _, err := d.decodeHexEscape(); err != nil {
					return err
				}
			default:
				return d.errAt(msgInvalidEscape)
			}
		default:
			return d.errAt(msgControlChar)
		}
	}
}

// ---- structure ------------------------------------------------------------

func (d *De) parseObjectColon() error {
	b, ok := d.parseWhitespace()
	switch {
	case ok && b == ':':
		d.eat()
		return nil
	case ok:
		return d.peekErr(msgExpectedColon)
	}
	return d.peekErr(msgEOFObject)
}

func (d *De) endSeq() error {
	b, ok := d.parseWhitespace()
	switch {
	case !ok:
		return d.peekErr(msgEOFList)
	case b == ']':
		d.eat()
		return nil
	case b == ',':
		d.eat()
		if b2, ok2 := d.parseWhitespace(); ok2 && b2 == ']' {
			return d.peekErr(msgTrailingComma)
		}
		return d.peekErr(msgTrailingChars)
	}
	return d.peekErr(msgTrailingChars)
}

func (d *De) endMap() error {
	b, ok := d.parseWhitespace()
	switch {
	case !ok:
		return d.peekErr(msgEOFObject)
	case b == '}':
		d.eat()
		return nil
	case b == ',':
		return d.peekErr(msgTrailingComma)
	}
	return d.peekErr(msgTrailingChars)
}

func (d *De) ignoreInteger() error {
	switch c := d.nextOrNull(); {
	case c == '0':
		if p := d.peekOrNull(); p >= '0' && p <= '9' {
			return d.peekErr(msgInvalidNumber)
		}
	case c >= '1' && c <= '9':
		for p := d.peekOrNull(); p >= '0' && p <= '9'; p = d.peekOrNull() {
			d.eat()
		}
	default:
		return d.errAt(msgInvalidNumber)
	}
	switch d.peekOrNull() {
	case '.':
		return d.ignoreDecimal()
	case 'e', 'E':
		return d.ignoreExponent()
	}
	return nil
}

func (d *De) ignoreDecimal() error {
	d.eat()
	atLeastOne := false
	for p := d.peekOrNull(); p >= '0' && p <= '9'; p = d.peekOrNull() {
		d.eat()
		atLeastOne = true
	}
	if !atLeastOne {
		return d.peekErr(msgInvalidNumber)
	}
	if p := d.peekOrNull(); p == 'e' || p == 'E' {
		return d.ignoreExponent()
	}
	return nil
}

func (d *De) ignoreExponent() error {
	d.eat()
	if p := d.peekOrNull(); p == '+' || p == '-' {
		d.eat()
	}
	if c := d.nextOrNull(); c < '0' || c > '9' {
		return d.errAt(msgInvalidNumber)
	}
	for p := d.peekOrNull(); p >= '0' && p <= '9'; p = d.peekOrNull() {
		d.eat()
	}
	return nil
}

// ignoreValue is Deserializer::ignore_value (iterative, no recursion limit).
func (d *De) ignoreValue() error {
	var stack []byte
	var enclosing byte
	for {
		peek, ok := d.parseWhitespace()
		if !ok {
			return d.peekErr(msgEOFValue)
		}
		var frame byte
		switch {
		case peek == 'n':
			d.eat()
			if err := d.parseIdent("ull"); err != nil {
				return err
			}
		case peek == 't':
			d.eat()
			if err := d.parseIdent("rue"); err != nil {
				return err
			}
		case peek == 'f':
			d.eat()
			if err := d.parseIdent("alse"); err != nil {
				return err
			}
		case peek == '-':
			d.eat()
			if err := d.ignoreInteger(); err != nil {
				return err
			}
		case peek >= '0' && peek <= '9':
			if err := d.ignoreInteger(); err != nil {
				return err
			}
		case peek == '"':
			d.eat()
			if err := d.ignoreStr(); err != nil {
				return err
			}
		case peek == '[' || peek == '{':
			if enclosing != 0 {
				stack = append(stack, enclosing)
				enclosing = 0
			}
			d.eat()
			frame = peek
		default:
			return d.peekErr(msgExpectedValue)
		}

		var acceptComma bool
		if frame != 0 {
			acceptComma = false
		} else if enclosing != 0 {
			frame, enclosing, acceptComma = enclosing, 0, true
		} else if n := len(stack); n > 0 {
			frame, stack, acceptComma = stack[n-1], stack[:n-1], true
		} else {
			return nil
		}

		for {
			b, ok := d.parseWhitespace()
			if !ok {
				if frame == '[' {
					return d.peekErr(msgEOFList)
				}
				return d.peekErr(msgEOFObject)
			}
			if b == ',' && acceptComma {
				d.eat()
				break
			}
			if (b == ']' && frame == '[') || (b == '}' && frame == '{') {
				// close the frame below
			} else if acceptComma {
				if frame == '[' {
					return d.peekErr(msgExpectedListCE)
				}
				return d.peekErr(msgExpectedObjCE)
			} else {
				break
			}
			d.eat()
			n := len(stack)
			if n == 0 {
				return nil
			}
			frame, stack = stack[n-1], stack[:n-1]
			acceptComma = true
		}

		if frame == '{' {
			b, ok := d.parseWhitespace()
			switch {
			case ok && b == '"':
				d.eat()
			case ok:
				return d.peekErr(msgKeyMustBeStr)
			default:
				return d.peekErr(msgEOFObject)
			}
			if err := d.ignoreStr(); err != nil {
				return err
			}
			b, ok = d.parseWhitespace()
			switch {
			case ok && b == ':':
				d.eat()
			case ok:
				return d.peekErr(msgExpectedColon)
			default:
				return d.peekErr(msgEOFObject)
			}
		}
		enclosing = frame
	}
}

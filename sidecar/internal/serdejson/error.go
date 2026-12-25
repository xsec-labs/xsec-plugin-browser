package serdejson

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode"
)

// Error mirrors serde_json::Error. Line == 0 means "position unknown", the
// state serde-raised (custom) errors start in until an enclosing
// deserialize_* call fills the position in.
type Error struct {
	Msg    string
	Line   int
	Column int
}

func (e *Error) Error() string {
	if e.Line == 0 {
		return e.Msg
	}
	return fmt.Sprintf("%s at line %d column %d", e.Msg, e.Line, e.Column)
}

// Custom mirrors de::Error::custom, including serde_json's quirk of parsing a
// trailing " at line N column M" back into a position.
func Custom(msg string) *Error {
	if idx := strings.LastIndex(msg, " at line "); idx >= 0 {
		rest := msg[idx+len(" at line "):]
		lineEnd := 0
		for lineEnd < len(rest) && rest[lineEnd] >= '0' && rest[lineEnd] <= '9' {
			lineEnd++
		}
		if strings.HasPrefix(rest[lineEnd:], " column ") {
			colStart := lineEnd + len(" column ")
			colEnd := colStart
			for colEnd < len(rest) && rest[colEnd] >= '0' && rest[colEnd] <= '9' {
				colEnd++
			}
			if colEnd == len(rest) {
				line, e1 := strconv.ParseUint(rest[:lineEnd], 10, 64)
				col, e2 := strconv.ParseUint(rest[colStart:colEnd], 10, 64)
				if e1 == nil && e2 == nil {
					return &Error{Msg: msg[:idx], Line: int(line), Column: int(col)}
				}
			}
		}
	}
	return &Error{Msg: msg}
}

func syntax(msg string, line, col int) *Error { return &Error{Msg: msg, Line: line, Column: col} }

// ErrorCode messages (serde_json::error::ErrorCode Display).
const (
	msgEOFList        = "EOF while parsing a list"
	msgEOFObject      = "EOF while parsing an object"
	msgEOFString      = "EOF while parsing a string"
	msgEOFValue       = "EOF while parsing a value"
	msgExpectedColon  = "expected `:`"
	msgExpectedListCE = "expected `,` or `]`"
	msgExpectedObjCE  = "expected `,` or `}`"
	msgExpectedIdent  = "expected ident"
	msgExpectedValue  = "expected value"
	msgInvalidEscape  = "invalid escape"
	msgInvalidNumber  = "invalid number"
	msgOutOfRange     = "number out of range"
	msgInvalidUnicode = "invalid unicode code point"
	msgControlChar    = "control character (\\u0000-\\u001F) found while parsing a string"
	msgKeyMustBeStr   = "key must be a string"
	msgLoneSurrogate  = "lone leading surrogate in hex escape"
	msgTrailingComma  = "trailing comma"
	msgTrailingChars  = "trailing characters"
	msgUnexpectedEnd  = "unexpected end of hex escape"
	msgRecursion      = "recursion limit exceeded"
)

// UnexpectedKind enumerates serde::de::Unexpected variants this port needs.
type UnexpectedKind uint8

const (
	UBool UnexpectedKind = iota
	UUnsigned
	USigned
	UFloat
	UStr
	UUnit
	UOption
	USeq
	UMap
	UEnum
	UUnitVariant
	UOther
)

// Unexpected is serde::de::Unexpected.
type Unexpected struct {
	Kind UnexpectedKind
	B    bool
	U    uint64
	I    int64
	F    float64
	S    string
}

// String renders the value the way serde_json::error::JsonUnexpected does.
func (u Unexpected) String() string {
	switch u.Kind {
	case UBool:
		return fmt.Sprintf("boolean `%t`", u.B)
	case UUnsigned:
		return fmt.Sprintf("integer `%d`", u.U)
	case USigned:
		return fmt.Sprintf("integer `%d`", u.I)
	case UFloat:
		return "floating point `" + FormatFloat(u.F) + "`"
	case UStr:
		return "string " + rustDebugStr(u.S)
	case UUnit:
		return "null"
	case UOption:
		return "Option value"
	case USeq:
		return "sequence"
	case UMap:
		return "map"
	case UEnum:
		return "enum"
	case UUnitVariant:
		return "unit variant"
	default:
		return u.S
	}
}

// InvalidType is de::Error::invalid_type.
func InvalidType(u Unexpected, exp string) *Error {
	return Custom("invalid type: " + u.String() + ", expected " + exp)
}

// InvalidValue is de::Error::invalid_value.
func InvalidValue(u Unexpected, exp string) *Error {
	return Custom("invalid value: " + u.String() + ", expected " + exp)
}

// InvalidLength is de::Error::invalid_length.
func InvalidLength(n int, exp string) *Error {
	return Custom(fmt.Sprintf("invalid length %d, expected %s", n, exp))
}

// UnknownField is de::Error::unknown_field.
func UnknownField(field string, expected []string) *Error {
	if len(expected) == 0 {
		return Custom("unknown field `" + field + "`, there are no fields")
	}
	return Custom("unknown field `" + field + "`, expected " + oneOf(expected))
}

// UnknownVariant is de::Error::unknown_variant.
func UnknownVariant(variant string, expected []string) *Error {
	if len(expected) == 0 {
		return Custom("unknown variant `" + variant + "`, there are no variants")
	}
	return Custom("unknown variant `" + variant + "`, expected " + oneOf(expected))
}

// MissingField is de::Error::missing_field.
func MissingField(field string) *Error { return Custom("missing field `" + field + "`") }

// DuplicateField is de::Error::duplicate_field.
func DuplicateField(field string) *Error { return Custom("duplicate field `" + field + "`") }

func oneOf(names []string) string {
	switch len(names) {
	case 1:
		return "`" + names[0] + "`"
	case 2:
		return "`" + names[0] + "` or `" + names[1] + "`"
	}
	var b strings.Builder
	b.WriteString("one of ")
	for i, n := range names {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString("`" + n + "`")
	}
	return b.String()
}

// FormatFloat reproduces zmij::Buffer::format for finite doubles: shortest
// round-trip digits, fixed notation for decimal exponents in [-5, 15], and
// "d.ddde+X" otherwise.
func FormatFloat(f float64) string {
	if math.IsNaN(f) {
		return "NaN"
	}
	if math.IsInf(f, 1) {
		return "inf"
	}
	if math.IsInf(f, -1) {
		return "-inf"
	}
	neg := math.Signbit(f)
	if neg {
		f = -f
	}
	var out string
	if f == 0 {
		out = "0.0"
	} else {
		sci := strconv.FormatFloat(f, 'e', -1, 64)
		mant, expStr, _ := strings.Cut(sci, "e")
		exp, _ := strconv.Atoi(expStr)
		digits := strings.Replace(mant, ".", "", 1)
		switch {
		case exp >= -5 && exp < 16:
			out = fixedDigits(digits, exp)
		default:
			var b strings.Builder
			b.WriteByte(digits[0])
			if len(digits) > 1 {
				b.WriteByte('.')
				b.WriteString(digits[1:])
			}
			b.WriteByte('e')
			if exp >= 0 {
				b.WriteByte('+')
			}
			b.WriteString(strconv.Itoa(exp))
			out = b.String()
		}
	}
	if neg {
		return "-" + out
	}
	return out
}

func fixedDigits(digits string, exp int) string {
	if exp < 0 {
		return "0." + strings.Repeat("0", -exp-1) + digits
	}
	if len(digits) <= exp+1 {
		return digits + strings.Repeat("0", exp+1-len(digits)) + ".0"
	}
	return digits[:exp+1] + "." + digits[exp+1:]
}

// rustDebugStr reproduces <str as Debug>::fmt.
func rustDebugStr(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case 0:
			b.WriteString(`\0`)
		case '\t':
			b.WriteString(`\t`)
		case '\r':
			b.WriteString(`\r`)
		case '\n':
			b.WriteString(`\n`)
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		default:
			if !unicode.IsPrint(r) || isGraphemeExtend(r) {
				fmt.Fprintf(&b, `\u{%x}`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

func isGraphemeExtend(r rune) bool {
	return unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) || r == 0x200c
}

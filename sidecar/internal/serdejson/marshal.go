package serdejson

import (
	"strconv"
	"strings"
)

// Marshal renders n like serde_json::to_string(&Value): compact, objects in
// stored order (sorted for Value semantics), floats in zmij notation.
func (n *Node) Marshal() string {
	var b strings.Builder
	n.write(&b)
	return b.String()
}

func (n *Node) write(b *strings.Builder) {
	switch n.Kind {
	case KNull:
		b.WriteString("null")
	case KBool:
		b.WriteString(strconv.FormatBool(n.B))
	case KU64:
		b.WriteString(strconv.FormatUint(n.U, 10))
	case KI64:
		b.WriteString(strconv.FormatInt(n.I, 10))
	case KF64:
		b.WriteString(FormatFloat(n.F))
	case KStr:
		writeJSONString(b, n.S)
	case KSeq:
		b.WriteByte('[')
		for i, e := range n.Seq {
			if i > 0 {
				b.WriteByte(',')
			}
			e.write(b)
		}
		b.WriteByte(']')
	case KMap:
		b.WriteByte('{')
		for i, e := range n.Map {
			if i > 0 {
				b.WriteByte(',')
			}
			writeJSONString(b, e.Key)
			b.WriteByte(':')
			e.Val.write(b)
		}
		b.WriteByte('}')
	}
}

func writeJSONString(b *strings.Builder, s string) {
	const hex = "0123456789abcdef"
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"':
			b.WriteString(`\"`)
		case c == '\\':
			b.WriteString(`\\`)
		case c == '\b':
			b.WriteString(`\b`)
		case c == '\f':
			b.WriteString(`\f`)
		case c == '\n':
			b.WriteString(`\n`)
		case c == '\r':
			b.WriteString(`\r`)
		case c == '\t':
			b.WriteString(`\t`)
		case c < 0x20:
			b.WriteString(`\u00`)
			b.WriteByte(hex[c>>4])
			b.WriteByte(hex[c&0xf])
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
}

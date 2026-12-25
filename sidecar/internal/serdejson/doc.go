// Package serdejson is a line-by-line Go port of the parts of Rust's
// serde_json 1.0.150 (and the serde derive output used by xsec-plugin-host)
// that decide what an invalid plugin manifest looks like.
//
// The Rust installer reports serde errors verbatim to the user and to the
// differential oracle, including "at line L column C" positions, so a port
// that merely rejects the same inputs is not enough: the text has to match.
// The package therefore mirrors serde's architecture (Deserializer, Visitor,
// SeqAccess, MapAccess) instead of wrapping encoding/json, and the error
// positions follow serde_json's rules for next()/peek() positions.
//
// Scope: SliceRead input, serde_json::Value with sorted (BTreeMap) objects,
// float_roundtrip disabled, arbitrary_precision disabled.
package serdejson

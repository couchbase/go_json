//  Copyright (c) 2026 Couchbase, Inc.
//  Licensed under the Apache License, Version 2.0 (the "License"); you may not use this file
//  except in compliance with the License. You may obtain a copy of the License at
//    http://www.apache.org/licenses/LICENSE-2.0
//  Unless required by applicable law or agreed to in writing, software distributed under the
//  License is distributed on an "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND,
//  either express or implied. See the License for the specific language governing permissions
//  and limitations under the License.

package json

import (
	"bytes"
)

// A top-level field found by FindKeys
type KeyValue struct {
	Key   int    // index in the keys passed to FindKeys
	Value []byte // the value, as ScanState.NextValue returns it
}

// FindKeys finds the values of top-level fields of the JSON object in data, for documents already known to be
// valid JSON (e.g. flagged as JSON by KV). It reads the object's fields in turn, as ScanState.ScanKeys does, and
// gives each key in keys the value ScanState.NextValue would, as a caller that loops over the fields until it has
// every key does: each key counts once, and it stops at the field that gives it the last key it needs, or at the end
// of the object. A key repeated before then takes its later value; a repeat after then isn't read, so it can differ
// from the value a decode of the whole document gives (the last one). It jumps over the values it does not need
// instead of running them through the scanner.
//
// It checks the structure as far as it reads: brackets and braces must pair up, commas must separate fields, and a
// top-level value that isn't an object, an array or a string must be a number, true, false or null. It does not
// check the numbers, literals and strings inside objects and arrays.
//
// It stores the matches in out, in the order the keys are first found, and returns how many there are. keys must
// not repeat, and there can be at most 64 of them.
// ok is false when it cannot be sure to give the same results as ScanState: data is not an object; a key has an
// escape or a control character (whether or not it could be one of keys); a key has a non-ASCII character and one of
// keys has one too (when keys are all ASCII, such a key can't be one of them, and is skipped); the structure is not
// as expected; objects and arrays nest more than 64 deep; or out is too small. The caller must then use ScanState,
// and ignore out.
func FindKeys(data []byte, keys []string, out []KeyValue) (n int, ok bool) {
	if len(keys) > 64 {
		return 0, false
	}
	var found uint64 // the keys matched so far

	// a document key with a non-ASCII character can't be any of keys when they are all ASCII: it is skipped
	asciiKeys := true
	for _, k := range keys {
		for j := 0; j < len(k) && asciiKeys; j++ {
			asciiKeys = k[j] < 0x80
		}
	}
	l := len(data)
	i := skipSpaces(data, 0)
	if i >= l || data[i] != '{' {
		return 0, false
	}
	i++
	for first := true; n < len(keys); first = false {
		i = skipSpaces(data, i)
		if i >= l {
			return 0, false
		}

		// an empty object ends here; one that has fields ends after a value, below (not after a comma)
		if data[i] == '}' {
			if !first {
				return 0, false
			}
			break
		}
		if data[i] != '"' {
			return 0, false
		}

		// the key: plain ASCII, so that it compares as ScanKeys would unquote it, or with non-ASCII characters when
		// keys are all ASCII, so that it can't be one of them
		start := i + 1
		i = start
		other := false
		for i < l && data[i] != '"' {
			c := data[i]
			if c == '\\' || c < 0x20 {
				return 0, false
			}
			if c >= 0x80 {
				if !asciiKeys {
					return 0, false
				}
				other = true
			}
			i++
		}
		if i >= l {
			return 0, false
		}
		key := data[start:i]
		i = skipSpaces(data, i+1)
		if i >= l || data[i] != ':' {
			return 0, false
		}
		i++

		// NextValue skips at most one space before the value
		vStart := i
		if vStart < l && isSpace(data[vStart]) {
			vStart++
		}
		i = skipSpaces(data, i)
		vEnd, next := skipValue(data, i)
		if next < 0 {
			return 0, false
		}

		for k := range keys {
			if !other && keys[k] == string(key) {
				if found&(1<<k) != 0 {
					// a key repeated in the document: the later value wins
					for j := range out[:n] {
						if out[j].Key == k {
							out[j].Value = data[vStart:vEnd]
							break
						}
					}
				} else {
					if n >= len(out) {
						return 0, false
					}
					out[n] = KeyValue{Key: k, Value: data[vStart:vEnd]}
					n++
					found |= 1 << k
				}
				break
			}
		}

		i = skipSpaces(data, next)
		if i >= l {
			return 0, false
		}
		switch data[i] {
		case ',':
			i++
		case '}':
			return n, true
		default:
			return 0, false
		}
	}
	return n, true
}

func skipSpaces(data []byte, i int) int {
	for i < len(data) && isSpace(data[i]) {
		i++
	}
	return i
}

// skipValue returns the end of the value starting at i, and where to carry on scanning, or -1 if it cannot
// find the end
func skipValue(data []byte, i int) (int, int) {
	l := len(data)
	if i >= l {
		return -1, -1
	}
	switch data[i] {
	case '"':
		e := skipString(data, i+1)
		return e, e
	case '{', '[':
		// the open brackets, innermost last: a set bit for a brace
		var open uint64
		depth := 0
		for i < l {
			switch c := data[i]; c {
			case '"':
				i = skipString(data, i+1)
				if i < 0 {
					return -1, -1
				}
				continue
			case '{', '[':
				if depth == 64 {
					return -1, -1
				}
				open <<= 1
				if c == '{' {
					open |= 1
				}
				depth++
			case '}', ']':
				if depth == 0 || (open&1 == 1) != (c == '}') {
					return -1, -1
				}
				open >>= 1
				depth--
				if depth == 0 {
					return i + 1, i + 1
				}
			}
			i++
		}
		return -1, -1
	case ',', '}', ']', ':':
		return -1, -1
	default:
		// number, true, false or null
		s := i
		for i < l {
			c := data[i]
			if c == ',' || c == '}' || c == ']' || isSpace(c) {
				break
			}
			if c == '"' || c == '{' || c == '[' || c == ':' {
				return -1, -1
			}
			i++
		}
		if i == s || i >= l || !isScalar(data[s:i]) {
			return -1, -1
		}
		return i, i
	}
}

// whether v is a number, true, false or null
func isScalar(v []byte) bool {
	switch v[0] {
	case 't':
		return string(v) == "true"
	case 'f':
		return string(v) == "false"
	case 'n':
		return string(v) == "null"
	}

	// -?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][+-]?[0-9]+)?
	i := 0
	if v[i] == '-' {
		i++
	}
	if i < len(v) && v[i] == '0' {
		i++
	} else if j := skipDigits(v, i); j > i {
		i = j
	} else {
		return false
	}
	if i < len(v) && v[i] == '.' {
		j := skipDigits(v, i+1)
		if j == i+1 {
			return false
		}
		i = j
	}
	if i < len(v) && (v[i] == 'e' || v[i] == 'E') {
		i++
		if i < len(v) && (v[i] == '+' || v[i] == '-') {
			i++
		}
		j := skipDigits(v, i)
		if j == i {
			return false
		}
		i = j
	}
	return i == len(v)
}

func skipDigits(v []byte, i int) int {
	for i < len(v) && v[i] >= '0' && v[i] <= '9' {
		i++
	}
	return i
}

// skipString returns the offset after the quote closing the string whose contents start at i, or -1
func skipString(data []byte, i int) int {
	for {
		j := bytes.IndexByte(data[i:], '"')
		if j < 0 {
			return -1
		}
		i += j

		// the quote is escaped if an odd number of backslashes precede it
		b := i - 1
		for data[b] == '\\' {
			b--
		}
		i++
		if (i-2-b)%2 == 0 {
			return i
		}
	}
}

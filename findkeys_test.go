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
	stdjson "encoding/json"
	"fmt"
	"strings"
	"testing"
)

// what a caller gets by looking for keys with ScanState: each key counts once, and a repeated one replaces its
// earlier value
func scanStateKeys(data []byte, keys []string) []KeyValue {
	var rv []KeyValue
	var scan ScanState
	SetScanState(&scan, data)
	defer scan.Release()
	at := map[int]int{}
proj:
	for len(at) < len(keys) {
		k, err := scan.ScanKeys()
		if err != nil || k == nil {
			break
		}
		for i := range keys {
			if keys[i] == string(k) {
				v, err := scan.NextValue()
				if err != nil {
					break proj
				}
				if j, ok := at[i]; ok {
					rv[j].Value = v
				} else {
					at[i] = len(rv)
					rv = append(rv, KeyValue{Key: i, Value: v})
				}
				break
			}
		}
	}
	return rv
}

// checks FindKeys against ScanState; reports whether FindKeys handled data
func checkFindKeys(t *testing.T, data []byte, keys []string) bool {
	t.Helper()
	var out [16]KeyValue
	n, ok := FindKeys(data, keys, out[:])

	// documents either encoding/json or the go_json scanner (which accepts e.g. \' in strings) takes as valid
	if !ok || (!stdjson.Valid(data) && syntaxError(data) != nil) {
		return ok
	}
	want := scanStateKeys(data, keys)
	got := out[:n]
	same := len(got) == len(want)
	for i := 0; same && i < len(got); i++ {
		same = got[i].Key == want[i].Key && bytes.Equal(got[i].Value, want[i].Value)
	}
	if !same {
		t.Fatalf("FindKeys(%q, %q):\n got %s\nwant %s", data, keys, fmtKV(got), fmtKV(want))
	}
	return ok
}

func fmtKV(kv []KeyValue) string {
	var b strings.Builder
	for _, e := range kv {
		fmt.Fprintf(&b, "[%d %q] ", e.Key, e.Value)
	}
	return b.String()
}

var findKeysDocs = []string{
	`{"name":"ecdb3e e921c9","email":"3e@321c9.com","street":"21c9 Ecdb Street","coins":213.54,"category":1,` +
		`"achievements":[1,20,178],"gmtime":[1972,3,3,0],"year":1989,"body":"ecdb3ee921c9","capped_small":"n1ql_100_1",` +
		`"topics":[]}`,
	`{}`,
	` { } `,
	`{"a":1}`,
	`{"a" : 1 , "b" :  2 ,"c":   3}`,
	"{\n\t\"a\":\n\t\t\"x\",\r\n\"b\":\t[ 1 , 2 ]\n}",
	`{"a":"q\"uo\\","b":"\\\\","c":"\\\"","d":"é\n"}`,
	`{"a":{"a":1,"b":{"c":[{"d":"}]"}]}},"b":"]}","c":[["[",{"}":"{"}]]}`,
	`{"a":true,"b":false,"c":null,"d":-1.5e+10,"e":0,"f":"","g":[],"h":{}}`,
	`{"a":1,"a":2,"b":3,"a":4}`,
	`{"a":1,"b":2,"a":3}`,
	`{"name":1,"name":2}`,
	`{"é":1,"name":2}`,
	`{"":1,"name":2}`,
	`[{"name":1}]`,
	`"name"`,
	`12`,
	`{"name":"日本語","street":"x"}`,
	`{"x":{"name":1},"name":2}`,
	`{"a":[1,2,{"name":3}],"name":[4]}`,
	`{"a":"x\'y","name":1}`,
	`{"名前":1,"name":2,"a":3}`,
	`{"a":[{"b":[]},{}],"name":[[{}]]}`,
}

var findKeysKeys = [][]string{
	{"name", "street", "capped_small"},
	{"a"},
	{"a", "b"},
	{"b", "a"},
	{"c", "a", "b", "d"},
	{"name"},
	{"zz"},
	{""},
	{"a", "b", "c", "d", "e", "f", "g", "h"},
}

func TestFindKeys(t *testing.T) {
	handled := 0
	for _, d := range findKeysDocs {
		for _, k := range findKeysKeys {
			if checkFindKeys(t, []byte(d), k) {
				handled++
			}
		}
	}
	if handled == 0 {
		t.Fatal("FindKeys handled nothing")
	}

	// invalid documents, which must go back to ScanState
	var out [4]KeyValue
	for _, d := range []string{`[{"name":1}]`, `"name"`, `{"a":1`, `{"a":"x`, `{"a"}`, `{"a":}`, `{"a":1 "b":2}`,
		`{"a":[1,2}`, `{"a":[1,2},"b":3}`, `{"a":{"b":1]}`, `{"a":]`, `{"a":tru}`, `{"a":nulll}`, `{"a":01}`,
		`{"a":1.}`, `{"a":-}`, `{"a":1e}`, `{"a":1e+}`, `{"a":.5}`, `{"a":+1}`, `{"a":0x1}`, `{"a":1,}`, `{"x":1,}`,
		`{,}`, `{"x":1,,"a":2}`, ``, `{`} {
		if _, ok := FindKeys([]byte(d), []string{"name", "a"}, out[:]); ok {
			t.Errorf("FindKeys(%q) handled invalid input", d)
		}
	}

	// valid documents that FindKeys can't be sure to read as ScanState does, and must leave to it
	deep := strings.Repeat("[", 65) + strings.Repeat("]", 65)
	for _, c := range []struct {
		doc  string
		keys []string
	}{
		{`{"n\u0061me":1}`, []string{"name"}},             // an escape, which ScanKeys unquotes
		{`{"a\"b":1,"name":2}`, []string{"name"}},         // an escaped quote
		{`{"é":1,"name":2}`, []string{"é", "name"}},       // a non-ASCII key, one of keys being non-ASCII
		{`{"a":` + deep + `,"name":1}`, []string{"name"}}, // nesting deeper than 64
	} {
		if !stdjson.Valid([]byte(c.doc)) {
			t.Fatalf("%q isn't valid", c.doc)
		}
		if _, ok := FindKeys([]byte(c.doc), c.keys, out[:]); ok {
			t.Errorf("FindKeys(%q, %q) didn't leave it to ScanState", c.doc, c.keys)
		}
	}

	// valid documents FindKeys must handle, not leave to ScanState (which would only be slower)
	deep64 := strings.Repeat("[", 64) + strings.Repeat("]", 64)
	for _, c := range []struct {
		doc  string
		keys []string
	}{
		{findKeysDocs[0], findKeysKeys[0]},
		{`{}`, []string{"name"}},
		{`{"a":` + deep64 + `,"name":1}`, []string{"name"}}, // nesting 64 deep
		{`{"名前":1,"name":2}`, []string{"name"}},             // a non-ASCII key that can't be one of keys
		{`{"a":"x\u00e9\"y","name":1}`, []string{"name"}},   // escapes in values
		{`{"a":-0.5e-3,"b":true,"c":null,"name":[{"x":"]"}]}`, []string{"name"}},
	} {
		if !stdjson.Valid([]byte(c.doc)) {
			t.Fatalf("%q isn't valid", c.doc)
		}
		if _, ok := FindKeys([]byte(c.doc), c.keys, out[:]); !ok {
			t.Errorf("FindKeys(%q, %q) left it to ScanState", c.doc, c.keys)
		}
		checkFindKeys(t, []byte(c.doc), c.keys)
	}

	// a key with non-ASCII characters can't be one of keys when they are all ASCII: it is skipped
	n, ok := FindKeys([]byte(`{"名前":1,"éé":2,"name":3}`), []string{"name"}, out[:])
	if !ok || n != 1 || string(out[0].Value) != "3" {
		t.Errorf("FindKeys past non-ASCII keys: %v %s", ok, fmtKV(out[:n]))
	}
	if _, ok := FindKeys([]byte(`{"a":1,"b":2}`), []string{"a", "b"}, out[:1]); ok {
		t.Error("FindKeys did not report a short out")
	}

	// a repeated key counts once: the other keys are still found, and the later value wins
	n, ok = FindKeys([]byte(`{"a":1,"a":2,"b":3,"a":4}`), []string{"a", "b"}, out[:])
	if !ok || n != 2 || string(out[0].Value) != "2" || out[1].Key != 1 || string(out[1].Value) != "3" {
		t.Errorf("FindKeys with a repeated key: %v %s", ok, fmtKV(out[:n]))
	}

	// the plain document must not fall back
	if _, ok := FindKeys([]byte(findKeysDocs[0]), findKeysKeys[0], out[:]); !ok {
		t.Error("FindKeys fell back on a plain document")
	}
}

func FuzzFindKeys(f *testing.F) {
	for _, d := range findKeysDocs {
		f.Add([]byte(d), "name,a,b")
	}
	f.Fuzz(func(t *testing.T, data []byte, keys string) {
		// keys must not repeat
		var k []string
		seen := map[string]bool{}
		for _, s := range strings.Split(keys, ",") {
			if !seen[s] && len(k) < 16 {
				seen[s] = true
				k = append(k, s)
			}
		}
		checkFindKeys(t, data, k)
	})
}

func BenchmarkFindKeys(b *testing.B) {
	doc := []byte(`{"name":"ecdb3e e921c9","email":"3e@321c9.com","alt_email":"cdb3e@e921c.com","street":"21c9 Ecdb Street",` +
		`"city":"e921c9","county":"e921c9","state":"WY","full_state":"Wyoming","country":"e921c9","realm":"21c93e",` +
		`"coins":213.54,"category":1,"achievements":[1,20,178,33,111,93],"gmtime":[1972,3,3,0,0,0,4,63,0],"year":1989,` +
		`"body":"` + strings.Repeat("ecdb3ee921c9ecdb3ee921c9e921c9ab", 18) + `","capped_small":"n1ql_100_123","topics":[]}`)
	keys := []string{"capped_small", "name", "street"}

	// as query's doFetch loop does without FindKeys: a mask of the keys seen, and a fixed array for the values
	b.Run("ScanState", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(doc)))
		var out [16]KeyValue
		var at [16]int
		for b.Loop() {
			var scan ScanState
			SetScanState(&scan, doc)
			var seen uint64
			n := 0
		proj:
			for found := 0; found < len(keys); {
				k, err := scan.ScanKeys()
				if err != nil || k == nil {
					break
				}
				for i := range keys {
					if keys[i] == string(k) {
						v, err := scan.NextValue()
						if err != nil {
							break proj
						}
						// a repeated key takes its later value, and counts once
						if seen&(1<<i) == 0 {
							seen |= 1 << i
							at[i] = n
							out[n] = KeyValue{Key: i, Value: v}
							n++
							found++
						} else {
							out[at[i]].Value = v
						}
						break
					}
				}
			}
			scan.Release()
		}
	})
	b.Run("FindKeys", func(b *testing.B) {
		b.ReportAllocs()
		var out [16]KeyValue
		b.SetBytes(int64(len(doc)))
		for b.Loop() {
			FindKeys(doc, keys, out[:])
		}
	})
}

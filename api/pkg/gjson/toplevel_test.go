package gjson

import "testing"

var topLevelTestKeys = []string{"model", "stream", "prompt_cache_key", "speed", "service_tier"}

func assertTopLevelMatchesGet(t *testing.T, json []byte) {
	t.Helper()
	borrowed := GetTopLevel(string(json), topLevelTestKeys...)
	copied := GetTopLevelBytes(json, topLevelTestKeys...)
	for i, key := range topLevelTestKeys {
		want := GetBytes(json, key)
		for _, g := range []Result{borrowed[i], copied[i]} {
			if g.Type != want.Type || g.Raw != want.Raw || g.Str != want.Str || g.Num != want.Num && !(g.Num != g.Num && want.Num != want.Num) {
				t.Fatalf("top-level lookup of %q in %q = %#v, want %#v", key, json, g, want)
			}
		}
	}
}

func TestGetTopLevelBytesMatchesGet(t *testing.T) {
	for _, json := range []string{
		``,
		`{}`,
		`{"model":"m","stream":true,"prompt_cache_key":"k","speed":"fast","service_tier":"flex"}`,
		`{"messages":[{"model":"inner"}],"model":"outer","stream":false}`,
		`{"model":"first","model":"second"}`,
		`{"model":"escaped","stream":null,"speed":1.5e3}`,
		`{"model":{"a":[1,{"b":"}"}]},"stream":"true"}`,
		`{"a":"\\\"model\\\"","model":"m"}`,
		"\xef\xbb\xbf{\"model\":\"bom\"}",
		`garbage {"model":"x"}`,
		`[{"model":"array"}]`,
		`{"model":"trunc`,
		`{""A"""model"0000`,
		`{"a" "model":"missing-colon"}`,
		`{"a":tru, "model":"bad-literal"}`,
		`{"speed":NaN,"service_tier":-Infinity}`,
	} {
		assertTopLevelMatchesGet(t, []byte(json))
	}
}

func TestTopLevelBytesResultsSurviveReuse(t *testing.T) {
	input := []byte(`{"model":"plain","speed":"fa\u0073t","data":{"a":1}}`)
	fields := GetTopLevelBytes(input, "model", "speed", "data")
	clear(input)
	if fields[0].Raw != `"plain"` || fields[0].Str != "plain" || fields[1].Str != "fast" || fields[2].Raw != `{"a":1}` {
		t.Fatalf("retained a borrowed buffer: %+v", fields)
	}
}

func FuzzGetTopLevelBytesMatchesGet(f *testing.F) {
	f.Add([]byte(`{"messages":[{"content":"x"}],"model":"m","stream":true,"prompt_cache_key":"k"}`))
	f.Add([]byte(`{""A"""model"0000`))
	f.Add([]byte(`{"a":"\\","model":"x","speed":"fast"}`))
	f.Fuzz(func(t *testing.T, json []byte) {
		assertTopLevelMatchesGet(t, json)
	})
}

// A member a caller acts on must occur once, spelled exactly: decoders disagree
// on which occurrence wins, and Go's encoding/json also takes a member whose
// name differs only in letter case.
func TestGetTopLevelBytesUniqueFlagsRepeatedMembers(t *testing.T) {
	for json, ambiguous := range map[string]bool{
		`{"model":"m","stream":true}`:                      false,
		`{"messages":[{"model":"inner"}],"model":"outer"}`: false,
		`{"models":"m","model_name":"n"}`:                  false,
		`{"model":"a","model":"b"}`:                        true,
		`{"Model":"m"}`:                                    true,
		`{"model":"","MODEL":"b"}`:                         true,
		`{"mod\u0065l":"a","model":"b"}`:                   true,
		`{"stream":false,"ſtream":true}`:                   true,
		`{"model":"m","stream":true,"prompt_cache_key":"k","speed":"s","service_tier":"t","model":"late"}`: true,
	} {
		if _, got := GetTopLevelBytesUnique([]byte(json), topLevelTestKeys...); got != ambiguous {
			t.Fatalf("GetTopLevelBytesUnique(%q) ambiguous = %v, want %v", json, got, ambiguous)
		}
	}
	if got, _ := GetTopLevelBytesUnique([]byte(`{"model":"a","model":"b"}`), "model"); got[0].String() != "a" {
		t.Fatalf("the first occurrence must still win, got %q", got[0].String())
	}
}

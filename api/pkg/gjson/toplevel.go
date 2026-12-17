package gjson

import (
	"strconv"
	"strings"
	"unsafe"
)

// GetTopLevel looks up several members of the top-level JSON object in
// one pass over json. Each key must be a distinct plain member name without
// path syntax; results[i] then equals Get(json, keys[i]) apart from Index,
// the first occurrence of a member winning. Results may refer to json.
func GetTopLevel(json string, keys ...string) []Result {
	results := make([]Result, len(keys))
	getTopLevel(json, keys, results, false)
	return results
}

// GetTopLevelBytes is GetTopLevel for a byte slice. Results are copied, as
// GetBytes copies its result.
func GetTopLevelBytes(json []byte, keys ...string) []Result {
	results, _ := getTopLevelBytes(json, keys, false)
	return results
}

// GetTopLevelBytesUnique is GetTopLevelBytes for a body the caller acts on.
// Decoders disagree on which of two occurrences of a member wins, and Go's
// encoding/json also takes a member whose name differs only in letter case,
// so the bool reports a wanted member that occurs twice or under another
// case: the caller and an upstream decoder might then read different values.
func GetTopLevelBytesUnique(json []byte, keys ...string) ([]Result, bool) {
	return getTopLevelBytes(json, keys, true)
}

func getTopLevelBytes(json []byte, keys []string, unique bool) ([]Result, bool) {
	var view string
	if len(json) > 0 {
		view = unsafe.String(unsafe.SliceData(json), len(json))
	}
	results := make([]Result, len(keys))
	ambiguous := getTopLevel(view, keys, results, unique)
	for i := range results {
		r := &results[i]
		raw := strings.Clone(r.Raw)
		// A plain string's Str slices Raw, so it moves into the copy; an
		// unescaped one is already a fresh string.
		if n := len(r.Str); n > 0 {
			base := uintptr(unsafe.Pointer(unsafe.StringData(r.Raw)))
			if p := uintptr(unsafe.Pointer(unsafe.StringData(r.Str))); p >= base && p+uintptr(n) <= base+uintptr(len(r.Raw)) {
				off := int(p - base)
				r.Str = raw[off : off+n]
			}
		}
		r.Raw = raw
	}
	return results, ambiguous
}

// getTopLevel walks the object with the same scanning rules as parseObject, so
// malformed input yields what Get yields; it records each wanted member instead
// of returning at the first one. With unique set the walk runs to the end of
// the object and reports a wanted member that repeats, in any letter case.
func getTopLevel(json string, keys []string, results []Result, unique bool) bool {
	var ambiguous bool
	i := 0
	for ; i < len(json); i++ {
		if json[i] == '{' {
			break
		}
		if json[i] == '[' {
			for k, key := range keys {
				results[k] = Get(json, key)
			}
			return ambiguous
		}
	}
	i++
	remaining := len(keys)
	for i < len(json) && (remaining > 0 || unique) {
		var key string
		var kesc, ok bool
		for ; i < len(json); i++ {
			if json[i] == '"' {
				i++
				var s = i
				for ; i < len(json); i++ {
					if json[i] > '\\' {
						continue
					}
					if json[i] == '"' {
						i, key, kesc, ok = i+1, json[s:i], false, true
						goto parse_key_string_done
					}
					if json[i] == '\\' {
						i++
						for ; i < len(json); i++ {
							if json[i] > '\\' {
								continue
							}
							if json[i] == '"' {
								// look for an escaped slash
								if json[i-1] == '\\' {
									n := 0
									for j := i - 2; j > 0; j-- {
										if json[j] != '\\' {
											break
										}
										n++
									}
									if n%2 == 0 {
										continue
									}
								}
								i, key, kesc, ok = i+1, json[s:i], true, true
								goto parse_key_string_done
							}
						}
						break
					}
				}
				key, kesc, ok = json[s:], false, false
			parse_key_string_done:
				break
			}
			if json[i] == '}' {
				return ambiguous
			}
		}
		if !ok {
			return ambiguous
		}
		if kesc {
			key = unescape(key)
		}
		slot := -1
		for k := range keys {
			if keys[k] == key {
				if results[k].Raw == "" {
					slot = k
				} else if unique {
					ambiguous = true
				}
				break
			}
			if unique && strings.EqualFold(keys[k], key) {
				ambiguous = true
				break
			}
		}
		hit := slot >= 0
		if hit {
			remaining--
		}
		var val string
		var vesc bool
		for ; i < len(json); i++ {
			var num bool
			switch json[i] {
			default:
				continue
			case '"':
				i++
				i, val, vesc, ok = parseString(json, i)
				if !ok {
					return ambiguous
				}
				if hit {
					if vesc {
						results[slot].Str = unescape(val[1 : len(val)-1])
					} else {
						results[slot].Str = val[1 : len(val)-1]
					}
					results[slot].Raw = val
					results[slot].Type = String
				}
			case '{', '[':
				i, val = parseSquash(json, i)
				if hit {
					results[slot].Raw = val
					results[slot].Type = JSON
				}
			case 'n':
				if i+1 < len(json) && json[i+1] != 'u' {
					num = true
					break
				}
				fallthrough
			case 't', 'f':
				vc := json[i]
				i, val = parseLiteral(json, i)
				if hit {
					results[slot].Raw = val
					switch vc {
					case 't':
						results[slot].Type = True
					case 'f':
						results[slot].Type = False
					}
				}
			case '+', '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9',
				'i', 'I', 'N':
				num = true
			}
			if num {
				i, val = parseNumber(json, i)
				if hit {
					results[slot].Raw = val
					results[slot].Type = Number
					results[slot].Num, _ = strconv.ParseFloat(val, 64)
				}
			}
			break
		}
	}
	return ambiguous
}

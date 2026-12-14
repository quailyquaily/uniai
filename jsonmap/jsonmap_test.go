package jsonmap

import "testing"

func TestJSONMapAccessorsAndMutators(t *testing.T) {
	var nilMap JSONMap
	if nilMap.HasKey("missing") {
		t.Fatal("expected nil map not to have key")
	}
	if got := nilMap.GetString("missing"); got != "" {
		t.Fatalf("expected empty string, got %q", got)
	}
	if got := nilMap.GetInt64("missing"); got != 0 {
		t.Fatalf("expected 0, got %d", got)
	}
	if nilMap.GetBool("missing") {
		t.Fatal("expected false")
	}

	m := NewJSONMap()
	m.SetValue("str", "hello")
	m.SetValue("obj_as_str", map[string]any{"a": 1})
	m.SetValue("int", 42)
	m.SetValue("float", 3.5)
	m.SetValue("num_str", "128")
	m.SetValue("flag", true)
	m.SetValue("nested", map[string]any{"k": "v"})
	m.SetValue("arr", []any{"x", 2})
	m.SetValue("str_slice", []string{"a", "b"})
	m.SetValue("ints", []any{float64(10), 20})

	if !m.HasKey("str") {
		t.Fatal("expected key str")
	}
	if got := m.GetString("str"); got != "hello" {
		t.Fatalf("GetString(str) = %q", got)
	}
	if got := m.GetString("obj_as_str"); got != `{"a":1}` {
		t.Fatalf("GetString(obj_as_str) = %q", got)
	}
	if got := m.GetInt64("int"); got != 42 {
		t.Fatalf("GetInt64(int) = %d", got)
	}
	if got := m.GetInt64("float"); got != 3 {
		t.Fatalf("GetInt64(float) = %d", got)
	}
	if got := m.GetInt64("num_str"); got != 128 {
		t.Fatalf("GetInt64(num_str) = %d", got)
	}
	if got := m.GetFloat64("float"); got != 3.5 {
		t.Fatalf("GetFloat64(float) = %v", got)
	}
	if !m.GetBool("flag") {
		t.Fatal("GetBool(flag) = false")
	}
	nested := m.GetMap("nested")
	if nested == nil || nested.GetString("k") != "v" {
		t.Fatalf("unexpected nested map: %#v", nested)
	}
	if arr := m.GetArray("arr"); len(arr) != 2 {
		t.Fatalf("unexpected array: %#v", arr)
	}
	if strs := m.GetStringArray("arr"); len(strs) != 2 || strs[0] != "x" || strs[1] != "2" {
		t.Fatalf("unexpected GetStringArray(arr): %#v", strs)
	}
	if strs := m.GetStringArray("str_slice"); len(strs) != 2 || strs[0] != "a" || strs[1] != "b" {
		t.Fatalf("unexpected GetStringArray(str_slice): %#v", strs)
	}
	if ints := m.GetInt64Array("ints"); len(ints) != 2 || ints[0] != 10 || ints[1] != 20 {
		t.Fatalf("unexpected GetInt64Array(ints): %#v", ints)
	}

	var merged JSONMap
	merged.Merge(JSONMap{"x": 1})
	if merged.GetInt64("x") != 1 {
		t.Fatalf("expected merged x=1, got %d", merged.GetInt64("x"))
	}
	merged.Delete("x")
	if merged.HasKey("x") {
		t.Fatal("expected x to be deleted")
	}

	parsed := NewFromJSONString(`{"b":2,"a":1}`)
	if parsed == nil || parsed.Size() != 2 || parsed.GetInt64("a") != 1 {
		t.Fatalf("unexpected NewFromJSONString result: %#v", parsed)
	}
	parsed.SortByKey()
	if parsed.Dump() == "" {
		t.Fatal("expected non-empty Dump()")
	}

	var scanned JSONMap
	if err := scanned.Scan([]byte(`{"ok":true}`)); err != nil || !scanned.GetBool("ok") {
		t.Fatalf("Scan failed: err=%v, map=%#v", err, scanned)
	}
}

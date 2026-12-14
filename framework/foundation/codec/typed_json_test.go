package codec

import (
	"bytes"
	"testing"
	"time"
)

func TestTypedJSON_RoundTripPreservesTypes(t *testing.T) {
	now := time.Date(2026, 12, 13, 17, 45, 0, 123456000, time.UTC)
	input := map[string]any{
		"int":    int(5),
		"int64":  int64(9007199254740993),
		"str":    "hello",
		"bool":   true,
		"bytes":  []byte{0xde, 0xad, 0xbe, 0xef},
		"time":   now,
		"nested": map[string]any{"count": int(42), "flag": false},
	}

	raw, err := MarshalTypedMap(input)
	if err != nil {
		t.Fatalf("MarshalTypedMap failed: %v", err)
	}

	got, err := UnmarshalTypedMap(raw)
	if err != nil {
		t.Fatalf("UnmarshalTypedMap failed: %v", err)
	}

	if v, ok := got["int"].(int); !ok || v != 5 {
		t.Fatalf("expected int(5), got %T(%v)", got["int"], got["int"])
	}
	if v, ok := got["int64"].(int64); !ok || v != 9007199254740993 {
		t.Fatalf("expected int64(9007199254740993), got %T(%v)", got["int64"], got["int64"])
	}
	if v, ok := got["str"].(string); !ok || v != "hello" {
		t.Fatalf("expected string, got %T(%v)", got["str"], got["str"])
	}
	if v, ok := got["bool"].(bool); !ok || !v {
		t.Fatalf("expected bool(true), got %T(%v)", got["bool"], got["bool"])
	}
	if v, ok := got["bytes"].([]byte); !ok || !bytes.Equal(v, []byte{0xde, 0xad, 0xbe, 0xef}) {
		t.Fatalf("expected []byte, got %T(%v)", got["bytes"], got["bytes"])
	}
	if v, ok := got["time"].(time.Time); !ok || !v.Equal(now) {
		t.Fatalf("expected time.Time(%v), got %T(%v)", now, got["time"], got["time"])
	}
	nested, ok := got["nested"].(map[string]any)
	if !ok {
		t.Fatalf("expected nested map[string]any, got %T", got["nested"])
	}
	if c, ok := nested["count"].(int); !ok || c != 42 {
		t.Fatalf("expected nested int(42), got %T(%v)", nested["count"], nested["count"])
	}
}

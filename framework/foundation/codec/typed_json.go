// Package codec provides type-preserving JSON serialization for dynamic values
// stored in Redis caches and session stores (SEC-44).
package codec

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"time"
)

type typedEnvelope struct {
	Type  string          `json:"__t"`
	Value json.RawMessage `json:"v"`
}

// MarshalTyped encodes v into JSON while preserving Go scalar types
// (int, int64, uint, uint64, float64, bool, string, []byte, time.Time, slices, and maps).
func MarshalTyped(v any) ([]byte, error) {
	wrapped, err := wrapValue(v)
	if err != nil {
		return nil, err
	}
	return json.Marshal(wrapped)
}

// UnmarshalTyped decodes JSON produced by MarshalTyped back into its original Go types.
// Plain JSON (without typed envelopes) falls back to standard json.Unmarshal.
func UnmarshalTyped(data []byte) (any, error) {
	var raw any
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	return unwrapValue(raw)
}

// MarshalTypedMap encodes a string-keyed map with full value type preservation.
func MarshalTypedMap(m map[string]any) ([]byte, error) {
	if m == nil {
		return MarshalTyped(map[string]any{})
	}
	return MarshalTyped(m)
}

// UnmarshalTypedMap decodes a map previously encoded with MarshalTypedMap.
func UnmarshalTypedMap(data []byte) (map[string]any, error) {
	val, err := UnmarshalTyped(data)
	if err != nil {
		return nil, err
	}
	if val == nil {
		return map[string]any{}, nil
	}
	m, ok := val.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("codec: expected map[string]any, got %T", val)
	}
	return m, nil
}

func wrapValue(v any) (any, error) {
	switch x := v.(type) {
	case nil, bool, string:
		return x, nil
	case int:
		b, _ := json.Marshal(strconv.Itoa(x))
		return typedEnvelope{Type: "int", Value: b}, nil
	case int64:
		b, _ := json.Marshal(strconv.FormatInt(x, 10))
		return typedEnvelope{Type: "int64", Value: b}, nil
	case uint:
		b, _ := json.Marshal(strconv.FormatUint(uint64(x), 10))
		return typedEnvelope{Type: "uint", Value: b}, nil
	case uint64:
		b, _ := json.Marshal(strconv.FormatUint(x, 10))
		return typedEnvelope{Type: "uint64", Value: b}, nil
	case float32:
		b, _ := json.Marshal(float64(x))
		return typedEnvelope{Type: "float32", Value: b}, nil
	case float64:
		b, _ := json.Marshal(x)
		return typedEnvelope{Type: "float64", Value: b}, nil
	case []byte:
		b, _ := json.Marshal(base64.StdEncoding.EncodeToString(x))
		return typedEnvelope{Type: "bytes", Value: b}, nil
	case time.Time:
		b, _ := json.Marshal(x.UTC().Format(time.RFC3339Nano))
		return typedEnvelope{Type: "time", Value: b}, nil
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			w, err := wrapValue(val)
			if err != nil {
				return nil, err
			}
			out[k] = w
		}
		return out, nil
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			w, err := wrapValue(val)
			if err != nil {
				return nil, err
			}
			out[i] = w
		}
		return out, nil
	default:
		return x, nil
	}
}

func unwrapValue(raw any) (any, error) {
	switch x := raw.(type) {
	case map[string]any:
		if tName, ok := x["__t"].(string); ok && len(x) == 2 {
			vRaw, hasV := x["v"]
			if hasV {
				return unwrapEnvelope(tName, vRaw)
			}
		}
		out := make(map[string]any, len(x))
		for k, val := range x {
			u, err := unwrapValue(val)
			if err != nil {
				return nil, err
			}
			out[k] = u
		}
		return out, nil
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			u, err := unwrapValue(val)
			if err != nil {
				return nil, err
			}
			out[i] = u
		}
		return out, nil
	default:
		return raw, nil
	}
}

func unwrapEnvelope(tName string, vRaw any) (any, error) {
	switch tName {
	case "int":
		s, ok := vRaw.(string)
		if !ok {
			return nil, fmt.Errorf("codec: invalid int payload %T", vRaw)
		}
		return strconv.Atoi(s)
	case "int64":
		s, ok := vRaw.(string)
		if !ok {
			return nil, fmt.Errorf("codec: invalid int64 payload %T", vRaw)
		}
		return strconv.ParseInt(s, 10, 64)
	case "uint":
		s, ok := vRaw.(string)
		if !ok {
			return nil, fmt.Errorf("codec: invalid uint payload %T", vRaw)
		}
		u, err := strconv.ParseUint(s, 10, 64)
		return uint(u), err
	case "uint64":
		s, ok := vRaw.(string)
		if !ok {
			return nil, fmt.Errorf("codec: invalid uint64 payload %T", vRaw)
		}
		return strconv.ParseUint(s, 10, 64)
	case "float32":
		f, ok := vRaw.(float64)
		if !ok {
			return nil, fmt.Errorf("codec: invalid float32 payload %T", vRaw)
		}
		return float32(f), nil
	case "float64":
		f, ok := vRaw.(float64)
		if !ok {
			return nil, fmt.Errorf("codec: invalid float64 payload %T", vRaw)
		}
		return f, nil
	case "bytes":
		s, ok := vRaw.(string)
		if !ok {
			return nil, fmt.Errorf("codec: invalid bytes payload %T", vRaw)
		}
		return base64.StdEncoding.DecodeString(s)
	case "time":
		s, ok := vRaw.(string)
		if !ok {
			return nil, fmt.Errorf("codec: invalid time payload %T", vRaw)
		}
		return time.Parse(time.RFC3339Nano, s)
	default:
		return vRaw, nil
	}
}

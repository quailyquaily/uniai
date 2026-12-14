package jsonmap

import (
	"database/sql/driver"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
)

// JSONMap represents an arbitrary JSON object as a string-keyed map with typed accessors.
type JSONMap map[string]any

// NewJSONMap creates an empty JSONMap.
func NewJSONMap() JSONMap {
	return make(JSONMap)
}

// New creates an empty JSONMap.
func New() JSONMap {
	return make(JSONMap)
}

// NewFromMap copies entries from a map[string]any into a new JSONMap.
func NewFromMap(m map[string]any) JSONMap {
	a := NewJSONMap()
	for k, v := range m {
		a[k] = v
	}
	return a
}

// NewFromJSONString parses a JSON object string into a JSONMap, returning nil on error.
func NewFromJSONString(jsonString string) JSONMap {
	var m map[string]any
	if err := json.Unmarshal([]byte(jsonString), &m); err != nil {
		return nil
	}
	return NewFromMap(m)
}

func (a JSONMap) Value() (driver.Value, error) {
	return json.Marshal(a)
}

func (a *JSONMap) Scan(value any) error {
	switch v := value.(type) {
	case []byte:
		return json.Unmarshal(v, a)
	case string:
		return json.Unmarshal([]byte(v), a)
	default:
		return errors.New("type assertion to []byte failed")
	}
}

func (a JSONMap) HasKey(key string) bool {
	_, ok := a[key]
	return ok
}

func (a JSONMap) GetString(key string) string {
	val, ok := a[key]
	if !ok {
		return ""
	}
	if strVal, ok := val.(string); ok {
		return strVal
	}
	if jsonBytes, err := json.Marshal(val); err == nil {
		return string(jsonBytes)
	}
	return ""
}

func (a JSONMap) GetInt64(key string) int64 {
	val, ok := a[key]
	if !ok {
		return 0
	}
	switch v := val.(type) {
	case float64:
		return int64(v)
	case float32:
		return int64(v)
	case int64:
		return v
	case int:
		return int64(v)
	case int32:
		return int64(v)
	case int16:
		return int64(v)
	case int8:
		return int64(v)
	case uint64:
		return int64(v)
	case uint:
		return int64(v)
	case uint32:
		return int64(v)
	case uint16:
		return int64(v)
	case uint8:
		return int64(v)
	case json.Number:
		if num, err := v.Int64(); err == nil {
			return num
		}
		if f, err := v.Float64(); err == nil {
			return int64(f)
		}
	case string:
		if num, err := strconv.ParseInt(v, 10, 64); err == nil {
			return num
		}
	}
	return 0
}

func (a JSONMap) GetBool(key string) bool {
	if val, ok := a[key]; ok {
		if boolVal, ok := val.(bool); ok {
			return boolVal
		}
	}
	return false
}

func (a JSONMap) GetMap(key string) *JSONMap {
	ret := NewJSONMap()
	if val, ok := a[key]; ok {
		switch mapVal := val.(type) {
		case JSONMap:
			ret = mapVal
		case map[string]any:
			ret = NewFromMap(mapVal)
		}
	}
	return &ret
}

func (a JSONMap) GetFloat64(key string) float64 {
	val, ok := a[key]
	if !ok {
		return 0
	}
	switch v := val.(type) {
	case float64:
		return v
	case float32:
		return float64(v)
	case int:
		return float64(v)
	case int64:
		return float64(v)
	case json.Number:
		if f, err := v.Float64(); err == nil {
			return f
		}
	}
	return 0
}

func (a JSONMap) GetArray(key string) []any {
	if val, ok := a[key]; ok {
		if arrVal, ok := val.([]any); ok {
			return arrVal
		}
	}
	return nil
}

func (a JSONMap) GetInt64Array(key string) []int64 {
	if val, ok := a[key]; ok {
		if arrVal, ok := val.([]any); ok {
			ret := make([]int64, len(arrVal))
			for i, v := range arrVal {
				switch n := v.(type) {
				case float64:
					ret[i] = int64(n)
				case int64:
					ret[i] = n
				case int:
					ret[i] = int64(n)
				}
			}
			return ret
		}
	}
	return nil
}

func (a JSONMap) GetStringArray(key string) []string {
	if val, ok := a[key]; ok {
		switch arrVal := val.(type) {
		case []string:
			out := make([]string, len(arrVal))
			copy(out, arrVal)
			return out
		case []any:
			ret := make([]string, len(arrVal))
			for i, v := range arrVal {
				if strVal, ok := v.(string); ok {
					ret[i] = strVal
				} else if jsonBytes, err := json.Marshal(v); err == nil {
					ret[i] = string(jsonBytes)
				}
			}
			return ret
		}
	}
	return nil
}

func (a *JSONMap) SetValue(key string, value any) {
	if *a == nil {
		*a = make(JSONMap)
	}
	(*a)[key] = value
}

func (a *JSONMap) Delete(key string) {
	if *a == nil {
		return
	}
	delete(*a, key)
}

func (a JSONMap) Dump() string {
	b, err := json.Marshal(a)
	if err != nil {
		return ""
	}
	return string(b)
}

func (a JSONMap) Size() int {
	return len(a)
}

func (a JSONMap) Split(size int) []JSONMap {
	if size <= 0 {
		return []JSONMap{a}
	}
	totalEntries := a.Size()
	if totalEntries == 0 {
		return []JSONMap{}
	}

	numMaps := (totalEntries + size - 1) / size
	result := make([]JSONMap, 0, numMaps)

	currentMap := NewJSONMap()
	currentSize := 0

	for key, value := range a {
		currentMap[key] = value
		currentSize++
		if currentSize >= size {
			result = append(result, currentMap)
			currentMap = NewJSONMap()
			currentSize = 0
		}
	}
	if currentSize > 0 {
		result = append(result, currentMap)
	}
	return result
}

func (a *JSONMap) Merge(b JSONMap) {
	if len(b) == 0 {
		return
	}
	if *a == nil {
		*a = make(JSONMap, len(b))
	}
	for k, v := range b {
		(*a)[k] = v
	}
}

func (a *JSONMap) SortByKey() {
	if *a == nil {
		return
	}
	*a = sortMapKeys(map[string]any(*a)).(JSONMap)
}

func sortMapKeys(data any) any {
	switch m := data.(type) {
	case JSONMap:
		return sortStringAnyMap(map[string]any(m), true)
	case map[string]any:
		return sortStringAnyMap(m, true)
	default:
		return data
	}
}

func sortStringAnyMap(m map[string]any, asJSONMap bool) any {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	if asJSONMap {
		result := make(JSONMap, len(m))
		for _, key := range keys {
			result[key] = sortMapKeys(m[key])
		}
		return result
	}
	result := make(map[string]any, len(m))
	for _, key := range keys {
		result[key] = sortMapKeys(m[key])
	}
	return result
}

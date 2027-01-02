package truncation

import (
	"encoding/json"
)

// Default maximum payload size (64KB).
const DefaultMaxBytes = 64 * 1024

// TruncateReason describes why a payload was truncated.
type TruncateReason string

const (
	TruncateReasonSize TruncateReason = "size_limit"
	TruncateReasonNone TruncateReason = ""
)

// TruncateResult contains the result of truncating a payload.
type TruncateResult struct {
	Data              []byte
	Truncated         bool
	OriginalSizeBytes int64
	Reason            TruncateReason
}

// TruncateWithLimit truncates a JSON payload to fit within maxBytes, which is above 0.
// If the payload is already within the limit, it returns the payload unchanged.
// For objects and arrays, it attempts to preserve the structure by truncating
// nested content. As a fallback, it returns only a marker.
func TruncateWithLimit(data []byte, maxBytes int) TruncateResult {
	originalSize := int64(len(data))

	if len(data) <= maxBytes {
		return TruncateResult{
			Data:              data,
			Truncated:         false,
			OriginalSizeBytes: originalSize,
			Reason:            TruncateReasonNone,
		}
	}

	// Attempt smart truncation for JSON objects
	var parsed interface{}
	if err := json.Unmarshal(data, &parsed); err == nil {
		if truncated := truncateValue(parsed, maxBytes); truncated != nil {
			if result, err := json.Marshal(truncated); err == nil && len(result) <= maxBytes {
				return TruncateResult{
					Data:              result,
					Truncated:         true,
					OriginalSizeBytes: originalSize,
					Reason:            TruncateReasonSize,
				}
			}
		}
	}

	marker := []byte(`{"_truncated":true}`)
	return TruncateResult{
		Data:              marker[:min(len(marker), maxBytes)],
		Truncated:         true,
		OriginalSizeBytes: originalSize,
		Reason:            TruncateReasonSize,
	}
}

// truncateValue attempts to truncate a JSON value to fit within the size limit.
// It recursively truncates nested structures.
func truncateValue(v interface{}, maxBytes int) interface{} {
	switch val := v.(type) {
	case map[string]interface{}:
		return truncateObject(val, maxBytes)
	case []interface{}:
		return truncateArray(val, maxBytes)
	case string:
		if len(val) > maxBytes {
			// Truncate long strings
			truncLen := maxBytes - 20 // Leave room for "...[truncated]"
			if truncLen < 0 {
				truncLen = 0
			}
			return val[:truncLen] + "...[truncated]"
		}
		return val
	default:
		return val
	}
}

// truncateObject truncates a JSON object by limiting the number of keys
// and recursively truncating values.
func truncateObject(obj map[string]interface{}, maxBytes int) map[string]interface{} {
	result := make(map[string]interface{})

	// Estimate current size
	currentSize := 2 // {}
	for key, value := range obj {
		// Add key and some overhead for structure
		keySize := len(key) + 4 // "key":
		valBytes, _ := json.Marshal(value)
		valSize := len(valBytes)

		if currentSize+keySize+valSize > maxBytes {
			// Try to fit a truncated version
			truncated := truncateValue(value, maxBytes-currentSize-keySize-50)
			if truncated != nil {
				truncBytes, _ := json.Marshal(truncated)
				if currentSize+keySize+len(truncBytes) <= maxBytes {
					result[key] = truncated
					currentSize += keySize + len(truncBytes) + 1 // +1 for comma
					continue
				}
			}
			// Add truncation marker and stop
			result["_truncated"] = true
			break
		}

		result[key] = value
		currentSize += keySize + valSize + 1 // +1 for comma
	}

	return result
}

// truncateArray truncates a JSON array by limiting the number of elements.
func truncateArray(arr []interface{}, maxBytes int) []interface{} {
	result := make([]interface{}, 0, len(arr))

	currentSize := 2 // []
	for _, value := range arr {
		valBytes, _ := json.Marshal(value)
		valSize := len(valBytes)

		if currentSize+valSize > maxBytes {
			// Try to fit a truncated version
			truncated := truncateValue(value, maxBytes-currentSize-50)
			if truncated != nil {
				truncBytes, _ := json.Marshal(truncated)
				if currentSize+len(truncBytes) <= maxBytes {
					result = append(result, truncated)
					break
				}
			}
			// Add truncation marker
			result = append(result, map[string]interface{}{"_truncated": true})
			break
		}

		result = append(result, value)
		currentSize += valSize + 1 // +1 for comma
	}

	return result
}

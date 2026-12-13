package provider

import (
	"encoding/json"
	"strconv"
	"strings"
)

// The helpers here convert the loose scalars JSON providers emit (a numeric ID
// may arrive as a number, a numeric string or null) into Go values.

// parseInt parses an integer the way Python's int() accepts a bare numeric
// string: surrounding whitespace is ignored and a float-looking value is
// truncated. Anything else is an error.
func parseInt(value string) (int, error) {
	trimmed := strings.TrimSpace(value)
	parsed, err := strconv.ParseInt(trimmed, 10, 64)
	if err == nil {
		return int(parsed), nil
	}
	asFloat, floatErr := strconv.ParseFloat(trimmed, 64)
	if floatErr != nil {
		return 0, err
	}
	return int(asFloat), nil
}

// rawInt parses a JSON scalar that may be a number, a numeric string or null.
// ok is false for null, an empty string, or anything unparseable.
func rawInt(raw json.RawMessage) (value int, ok bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return 0, false
	}
	var number json.Number
	if err := json.Unmarshal(raw, &number); err == nil {
		if parsed, err := parseInt(number.String()); err == nil {
			return parsed, true
		}
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		if parsed, err := parseInt(text); err == nil {
			return parsed, true
		}
	}
	return 0, false
}

// rawString parses a JSON scalar that may be a string, a number or null.
func rawString(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return text
	}
	var number json.Number
	if err := json.Unmarshal(raw, &number); err == nil {
		return number.String()
	}
	return ""
}

// optionalID renders a provider ID pointer as the string sync.Item carries.
// Python emits the number itself; sync.Item stores *string, so the conversion
// happens here once.
func optionalID(value *int) *string {
	if value == nil {
		return nil
	}
	return stringPtr(strconv.Itoa(*value))
}

// optionalIDValue is optionalID for a plain int where 0 means absent.
func optionalIDValue(value int) *string {
	if value == 0 {
		return nil
	}
	return stringPtr(strconv.Itoa(value))
}

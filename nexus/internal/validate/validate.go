// Package validate provides request validation helpers for HTTP handlers.
// Zero external dependencies — uses only the standard library.
//
// Ceiling-level design: every validation returns a structured error with
// field path, constraint tag, and human-readable message so the caller
// can produce consistent JSON error responses.
package validate

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
)

// ── Structured error ──

// FieldError describes a single field that failed validation.
type FieldError struct {
	Field   string `json:"field"`
	Tag     string `json:"tag"`
	Message string `json:"message"`
	Value   any    `json:"value,omitempty"`
}

// Errors is the structured validation result.
type Errors struct {
	Passed bool         `json:"passed"`
	Fields []FieldError `json:"fields,omitempty"`
}

func (ve Errors) Error() string {
	if ve.Passed {
		return "validation passed"
	}
	var b strings.Builder
	b.WriteString("validation failed: ")
	for i, fe := range ve.Fields {
		if i > 0 {
			b.WriteString("; ")
		}
		b.WriteString(fe.Field)
		b.WriteString(": ")
		b.WriteString(fe.Message)
	}
	return b.String()
}

// ── Validation rules ──

// Rule represents a single validation constraint.
type Rule func(name string, value any) *FieldError

// Required checks that the value is non-zero for its type.
func Required(name string, value any) *FieldError {
	if value == nil {
		return &FieldError{Field: name, Tag: "required", Message: "is required", Value: value}
	}
	switch v := value.(type) {
	case string:
		if v == "" {
			return &FieldError{Field: name, Tag: "required", Message: "is required", Value: value}
		}
	case int, int8, int16, int32, int64:
		if v == 0 {
			return &FieldError{Field: name, Tag: "required", Message: "is required", Value: value}
		}
	case float32, float64:
		if v == 0.0 {
			return &FieldError{Field: name, Tag: "required", Message: "is required", Value: value}
		}
	case []byte:
		if len(v) == 0 {
			return &FieldError{Field: name, Tag: "required", Message: "is required", Value: value}
		}
	case []any:
		if len(v) == 0 {
			return &FieldError{Field: name, Tag: "required", Message: "is required", Value: value}
		}
	}
	return nil
}

// MinString checks minimum string length.
func MinString(minLen int) Rule {
	return func(name string, value any) *FieldError {
		s, ok := value.(string)
		if !ok {
			return &FieldError{Field: name, Tag: "min", Message: "must be a string", Value: value}
		}
		if len(s) < minLen {
			return &FieldError{Field: name, Tag: "min", Message: fmt.Sprintf("must be at least %d characters", minLen), Value: value}
		}
		return nil
	}
}

// MaxString checks maximum string length.
func MaxString(maxLen int) Rule {
	return func(name string, value any) *FieldError {
		s, ok := value.(string)
		if !ok {
			return &FieldError{Field: name, Tag: "max", Message: "must be a string", Value: value}
		}
		if len(s) > maxLen {
			return &FieldError{Field: name, Tag: "max", Message: fmt.Sprintf("must be at most %d characters", maxLen), Value: value}
		}
		return nil
	}
}

// MinNumeric checks numeric minimum (works with int and float).
func MinNumeric(min float64) Rule {
	return func(name string, value any) *FieldError {
		switch v := value.(type) {
		case int:
			if float64(v) < min {
				return &FieldError{Field: name, Tag: "min", Message: fmt.Sprintf("must be >= %v", min), Value: value}
			}
		case int64:
			if float64(v) < min {
				return &FieldError{Field: name, Tag: "min", Message: fmt.Sprintf("must be >= %v", min), Value: value}
			}
		case float64:
			if v < min {
				return &FieldError{Field: name, Tag: "min", Message: fmt.Sprintf("must be >= %v", min), Value: value}
			}
		}
		return nil
	}
}

// MaxNumeric checks numeric maximum.
func MaxNumeric(max float64) Rule {
	return func(name string, value any) *FieldError {
		switch v := value.(type) {
		case int:
			if float64(v) > max {
				return &FieldError{Field: name, Tag: "max", Message: fmt.Sprintf("must be <= %v", max), Value: value}
			}
		case int64:
			if float64(v) > max {
				return &FieldError{Field: name, Tag: "max", Message: fmt.Sprintf("must be <= %v", max), Value: value}
			}
		case float64:
			if v > max {
				return &FieldError{Field: name, Tag: "max", Message: fmt.Sprintf("must be <= %v", max), Value: value}
			}
		}
		return nil
	}
}

var emailRegex = regexp.MustCompile(`^[a-zA-Z0-9._%+\-]+@[a-zA-Z0-9.\-]+\.[a-zA-Z]{2,}$`)

// Email validates an email address format.
func Email(name string, value any) *FieldError {
	s, ok := value.(string)
	if !ok {
		return &FieldError{Field: name, Tag: "email", Message: "must be a string", Value: value}
	}
	if !emailRegex.MatchString(s) {
		return &FieldError{Field: name, Tag: "email", Message: "must be a valid email address", Value: value}
	}
	return nil
}

var hexColorRegex = regexp.MustCompile(`^#([0-9a-fA-F]{3}|[0-9a-fA-F]{6})$`)

// HexColor validates a hex color code.
func HexColor(name string, value any) *FieldError {
	s, ok := value.(string)
	if !ok {
		return &FieldError{Field: name, Tag: "hexcolor", Message: "must be a string", Value: value}
	}
	if !hexColorRegex.MatchString(s) {
		return &FieldError{Field: name, Tag: "hexcolor", Message: "must be a valid hex color (#xxx or #xxxxxx)", Value: value}
	}
	return nil
}

// OneOf checks that the string value is one of the allowed values.
func OneOf(allowed ...string) Rule {
	allowedSet := make(map[string]bool, len(allowed))
	for _, a := range allowed {
		allowedSet[a] = true
	}
	return func(name string, value any) *FieldError {
		s, ok := value.(string)
		if !ok {
			return &FieldError{Field: name, Tag: "oneof", Message: "must be a string", Value: value}
		}
		if !allowedSet[s] {
			return &FieldError{
				Field:   name,
				Tag:     "oneof",
				Message: fmt.Sprintf("must be one of: %s", strings.Join(allowed, ", ")),
				Value:   value,
			}
		}
		return nil
	}
}

// ── Validator ──

// Validator holds field-level validation rules.
type Validator map[string][]Rule

// Validate runs all rules against the given values map and returns Errors.
func (v Validator) Validate(values map[string]any) Errors {
	var errs Errors
	errs.Passed = true
	for field, rules := range v {
		val := values[field]
		for _, rule := range rules {
			if fe := rule(field, val); fe != nil {
				errs.Fields = append(errs.Fields, *fe)
				errs.Passed = false
			}
		}
	}
	return errs
}

// ── HTTP helper ──

// DecodeAndValidate decodes a JSON request body and runs validation rules.
// Returns the validated fields as a map, or writes an error response and returns nil.
func DecodeAndValidate(w http.ResponseWriter, r *http.Request, v Validator, maxBytes int64) map[string]any {
	if r.Body == nil {
		writeError(w, http.StatusBadRequest, "request body is required")
		return nil
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)

	var raw map[string]any
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&raw); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return nil
	}

	// Check for trailing data
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		writeError(w, http.StatusBadRequest, "request body contains trailing data")
		return nil
	}

	if v == nil {
		return raw
	}

	errs := v.Validate(raw)
	if !errs.Passed {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnprocessableEntity)
		json.NewEncoder(w).Encode(map[string]any{
			"error":  "validation failed",
			"fields": errs.Fields,
		})
		return nil
	}

	return raw
}

// ExtractString extracts a string value from the validated map.
func ExtractString(m map[string]any, key string) (string, bool) {
	if m == nil {
		return "", false
	}
	v, ok := m[key]
	if !ok {
		return "", false
	}
	s, ok := v.(string)
	return s, ok
}

// ExtractFloat extracts a float64 value from the validated map.
func ExtractFloat(m map[string]any, key string) (float64, bool) {
	if m == nil {
		return 0, false
	}
	v, ok := m[key]
	if !ok {
		return 0, false
	}
	f, ok := v.(float64)
	return f, ok
}

// ExtractInt extracts an int from the validated map (JSON numbers decode as float64).
func ExtractInt(m map[string]any, key string) (int, bool) {
	f, ok := ExtractFloat(m, key)
	if !ok {
		return 0, false
	}
	return int(f), true
}

func writeError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

package validate

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRequired(t *testing.T) {
	tests := []struct {
		name  string
		value any
		want  bool // true = error expected
	}{
		{"nil", nil, true},
		{"empty string", "", true},
		{"non-empty string", "hello", false},
		{"zero int", 0, true},
		{"non-zero int", 42, false},
		{"zero float", 0.0, true},
		{"non-zero float", 3.14, false},
		{"empty slice", []any{}, true},
		{"non-empty slice", []any{"a"}, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Required("field", tt.value)
			if tt.want && err == nil {
				t.Errorf("Required(%v) expected error, got nil", tt.value)
			}
			if !tt.want && err != nil {
				t.Errorf("Required(%v) unexpected error: %v", tt.value, err)
			}
		})
	}
}

func TestMinString(t *testing.T) {
	rule := MinString(3)
	tests := []struct {
		value string
		want  bool
	}{
		{"ab", true},    // too short
		{"abc", false},  // exactly min
		{"abcd", false}, // longer
	}

	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			err := rule("field", tt.value)
			if tt.want && err == nil {
				t.Errorf("MinString(3)(%q) expected error", tt.value)
			}
			if !tt.want && err != nil {
				t.Errorf("MinString(3)(%q) unexpected error: %v", tt.value, err)
			}
		})
	}
}

func TestMaxString(t *testing.T) {
	rule := MaxString(5)
	tests := []struct {
		value string
		want  bool
	}{
		{"hello", false}, // exactly max
		{"hi", false},    // under
		{"hello!", true}, // over
	}

	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			err := rule("field", tt.value)
			if tt.want && err == nil {
				t.Errorf("MaxString(5)(%q) expected error", tt.value)
			}
			if !tt.want && err != nil {
				t.Errorf("MaxString(5)(%q) unexpected error: %v", tt.value, err)
			}
		})
	}
}

func TestEmail(t *testing.T) {
	tests := []struct {
		value string
		want  bool
	}{
		{"user@example.com", false},
		{"", true},
		{"not-an-email", true},
		{"user@", true},
		{"@domain.com", true},
	}

	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			err := Email("field", tt.value)
			if tt.want && err == nil {
				t.Errorf("Email(%q) expected error", tt.value)
			}
			if !tt.want && err != nil {
				t.Errorf("Email(%q) unexpected error: %v", tt.value, err)
			}
		})
	}
}

func TestOneOf(t *testing.T) {
	rule := OneOf("admin", "member", "guest")
	tests := []struct {
		value string
		want  bool
	}{
		{"admin", false},
		{"member", false},
		{"guest", false},
		{"owner", true},
		{"", true},
	}

	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			err := rule("field", tt.value)
			if tt.want && err == nil {
				t.Errorf("OneOf(%q) expected error", tt.value)
			}
			if !tt.want && err != nil {
				t.Errorf("OneOf(%q) unexpected error: %v", tt.value, err)
			}
		})
	}
}

func TestValidator(t *testing.T) {
	v := Validator{
		"name":  {Required, MinString(2), MaxString(100)},
		"email": {Required, Email},
		"role":  {Required, OneOf("admin", "member")},
	}

	// All valid
	errs := v.Validate(map[string]any{
		"name":  "John",
		"email": "john@example.com",
		"role":  "admin",
	})
	if !errs.Passed {
		t.Errorf("expected valid, got errors: %v", errs)
	}

	// Missing fields (nil values)
	errs = v.Validate(map[string]any{
		"name":  "",
		"email": "",
		"role":  "admin",
	})
	if errs.Passed {
		t.Error("expected validation errors, got passed")
	}
	if len(errs.Fields) < 1 {
		t.Error("expected at least 1 field error")
	}
}

func TestDecodeAndValidate(t *testing.T) {
	v := Validator{
		"name": {Required},
		"age":  {Required, MinNumeric(0), MaxNumeric(150)},
	}

	body := bytes.NewReader([]byte(`{"name":"Alice","age":30}`))
	r := httptest.NewRequest(http.MethodPost, "/test", body)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	result := DecodeAndValidate(w, r, v, 4096)
	if result == nil {
		t.Fatal("expected non-nil result")
	}
	if name, ok := ExtractString(result, "name"); !ok || name != "Alice" {
		t.Errorf("expected name=Alice, got name=%v ok=%v", name, ok)
	}
	if age, ok := ExtractInt(result, "age"); !ok || age != 30 {
		t.Errorf("expected age=30, got age=%v ok=%v", age, ok)
	}
}

func TestDecodeAndValidate_InvalidJSON(t *testing.T) {
	body := bytes.NewReader([]byte(`{invalid json}`))
	r := httptest.NewRequest(http.MethodPost, "/test", body)
	w := httptest.NewRecorder()

	result := DecodeAndValidate(w, r, nil, 4096)
	if result != nil {
		t.Error("expected nil result for invalid JSON")
	}
	if w.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", w.Code)
	}
	var resp map[string]string
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("Decode response: %v", err)
	}
	if resp["error"] == "" {
		t.Error("expected error message in response")
	}
}

func TestDecodeAndValidate_ValidationFail(t *testing.T) {
	v := Validator{
		"name": {Required},
	}

	body := bytes.NewReader([]byte(`{"name":""}`))
	r := httptest.NewRequest(http.MethodPost, "/test", body)
	w := httptest.NewRecorder()

	result := DecodeAndValidate(w, r, v, 4096)
	if result != nil {
		t.Error("expected nil result for validation failure")
	}
	if w.Code != http.StatusUnprocessableEntity {
		t.Errorf("expected 422, got %d", w.Code)
	}
}

func TestExtractFunctions(t *testing.T) {
	m := map[string]any{
		"name":  "test",
		"count": float64(42),
		"price": 99.99,
	}

	s, ok := ExtractString(m, "name")
	if !ok || s != "test" {
		t.Errorf("ExtractString: expected test, got %v/%v", s, ok)
	}

	i, ok := ExtractInt(m, "count")
	if !ok || i != 42 {
		t.Errorf("ExtractInt: expected 42, got %v/%v", i, ok)
	}

	f, ok := ExtractFloat(m, "price")
	if !ok || f != 99.99 {
		t.Errorf("ExtractFloat: expected 99.99, got %v/%v", f, ok)
	}

	// Missing key
	_, ok = ExtractString(m, "missing")
	if ok {
		t.Error("ExtractString: expected ok=false for missing key")
	}
}

func TestHexColor(t *testing.T) {
	tests := []struct {
		value string
		want  bool
	}{
		{"#fff", false},
		{"#ffffff", false},
		{"#FFF", false},
		{"#123456", false},
		{"#12", true},
		{"xyz", true},
		{"", true},
	}

	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			err := HexColor("field", tt.value)
			if tt.want && err == nil {
				t.Errorf("HexColor(%q) expected error", tt.value)
			}
			if !tt.want && err != nil {
				t.Errorf("HexColor(%q) unexpected error: %v", tt.value, err)
			}
		})
	}
}

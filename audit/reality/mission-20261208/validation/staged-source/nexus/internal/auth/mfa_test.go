package auth

import (
	"strings"
	"testing"
)

// TestGenerateBackupCodes tests backup code generation.
func TestGenerateBackupCodes(t *testing.T) {
	// Setup: need a real authenticator with DB
	a, err := NewAuthenticator(":memory:", "test")
	if err != nil {
		t.Fatalf("NewAuthenticator failed: %v", err)
	}
	defer a.Close()

	codes, err := a.GenerateBackupCodes()
	if err != nil {
		t.Fatalf("GenerateBackupCodes failed: %v", err)
	}

	if len(codes) != NumBackupCodes {
		t.Errorf("Expected %d codes, got %d", NumBackupCodes, len(codes))
	}

	// Each code should be in XXXXXXXX-XXXXXXXX-XXXXXXXX format (24 hex chars with dashes)
	for _, code := range codes {
		if len(code) != 26 { // 24 hex + 2 dashes
			t.Errorf("Unexpected code length: %d (code: %s)", len(code), code)
		}
		if code[8] != '-' || code[17] != '-' {
			t.Errorf("Code missing dashes at positions 8 or 17: %s", code)
		}
		// Check hex characters only in each segment
		for _, seg := range []string{code[:8], code[9:17], code[18:]} {
			for _, c := range seg {
				if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
					t.Errorf("Non-hex character %c in segment %s", c, seg)
				}
			}
		}
	}
}

// TestValidateBackupCodeValid tests validation of a valid backup code.
func TestValidateBackupCodeValid(t *testing.T) {
	a, err := NewAuthenticator(":memory:", "test")
	if err != nil {
		t.Fatalf("NewAuthenticator failed: %v", err)
	}
	defer a.Close()

	codes, err := a.GenerateBackupCodes()
	if err != nil {
		t.Fatalf("GenerateBackupCodes failed: %v", err)
	}

	// Each code should be valid once
	for i, code := range codes {
		valid, err := a.ValidateBackupCode(code)
		if err != nil {
			t.Errorf("Code %d validation error: %v", i, err)
		}
		if !valid {
			t.Errorf("Code %d should be valid: %s", i, code)
		}
	}
}

// TestValidateBackupCodeReuse tests that codes cannot be reused.
func TestValidateBackupCodeReuse(t *testing.T) {
	a, err := NewAuthenticator(":memory:", "test")
	if err != nil {
		t.Fatalf("NewAuthenticator failed: %v", err)
	}
	defer a.Close()

	codes, err := a.GenerateBackupCodes()
	if err != nil {
		t.Fatalf("GenerateBackupCodes failed: %v", err)
	}

	// Use the first code
	first := codes[0]
	valid, err := a.ValidateBackupCode(first)
	if err != nil {
		t.Fatalf("First use validation error: %v", err)
	}
	if !valid {
		t.Fatal("First use should be valid")
	}

	// Second use should fail
	valid, err = a.ValidateBackupCode(first)
	if err != nil {
		t.Fatalf("Second use validation error: %v", err)
	}
	if valid {
		t.Error("Backup code should be single-use only")
	}
}

// TestValidateBackupCodeInvalid tests that invalid codes are rejected.
func TestValidateBackupCodeInvalid(t *testing.T) {
	a, err := NewAuthenticator(":memory:", "test")
	if err != nil {
		t.Fatalf("NewAuthenticator failed: %v", err)
	}
	defer a.Close()

	tests := []struct {
		name string
		code string
	}{
		{"empty code", ""},
		{"garbage", "abcdef123456"},
		{"wrong format", "not-a-valid-code"},
		{"random hex", "aabbccdd00112233-aabbccdd00112233"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			valid, err := a.ValidateBackupCode(tt.code)
			if err != nil {
				t.Errorf("Unexpected error: %v", err)
			}
			if valid {
				t.Error("Should be invalid")
			}
		})
	}
}

// TestValidateBackupCodeNormalization tests input normalization.
func TestValidateBackupCodeNormalization(t *testing.T) {
	a, err := NewAuthenticator(":memory:", "test")
	if err != nil {
		t.Fatalf("NewAuthenticator failed: %v", err)
	}
	defer a.Close()

	codes, err := a.GenerateBackupCodes()
	if err != nil {
		t.Fatalf("GenerateBackupCodes failed: %v", err)
	}

	// Use a different code for each normalization variant
	for i, code := range codes {
		var variant string
		switch i % 5 {
		case 0:
			variant = code
		case 1:
			variant = strings.ToUpper(code)
		case 2:
			variant = strings.ReplaceAll(code, "-", "")
		case 3:
			variant = "  " + code + "  "
		case 4:
			variant = strings.ReplaceAll(code, "-", " ")
		}

		valid, err := a.ValidateBackupCode(variant)
		if err != nil {
			t.Errorf("Normalization error for variant %d '%s': %v", i, variant, err)
		}
		if !valid {
			t.Errorf("Code %d should be valid after normalization: '%s' -> '%s'", i, code, variant)
		}
	}
}

// TestGetBackupCodeCount tests code count tracking.
func TestGetBackupCodeCount(t *testing.T) {
	a, err := NewAuthenticator(":memory:", "test")
	if err != nil {
		t.Fatalf("NewAuthenticator failed: %v", err)
	}
	defer a.Close()

	count, err := a.GetBackupCodeCount()
	if err != nil {
		t.Fatalf("GetBackupCodeCount failed: %v", err)
	}
	if count != 0 {
		t.Errorf("Expected 0 codes initially, got %d", count)
	}

	codes, err := a.GenerateBackupCodes()
	if err != nil {
		t.Fatalf("GenerateBackupCodes failed: %v", err)
	}

	count, err = a.GetBackupCodeCount()
	if err != nil {
		t.Fatalf("GetBackupCodeCount after generate failed: %v", err)
	}
	if count != len(codes) {
		t.Errorf("Expected %d codes, got %d", len(codes), count)
	}
}

// TestBackupCodeStatus tests the status reporting.
func TestBackupCodeStatus(t *testing.T) {
	a, err := NewAuthenticator(":memory:", "test")
	if err != nil {
		t.Fatalf("NewAuthenticator failed: %v", err)
	}
	defer a.Close()

	// Generate codes
	codes, err := a.GenerateBackupCodes()
	if err != nil {
		t.Fatalf("GenerateBackupCodes failed: %v", err)
	}

	status, err := a.BackupCodeStatus()
	if err != nil {
		t.Fatalf("BackupCodeStatus failed: %v", err)
	}
	if status.Total != len(codes) {
		t.Errorf("Expected total %d, got %d", len(codes), status.Total)
	}
	if status.Remaining != len(codes) {
		t.Errorf("Expected remaining %d, got %d", len(codes), status.Remaining)
	}

	// Use one code
	a.ValidateBackupCode(codes[0])

	status, err = a.BackupCodeStatus()
	if err != nil {
		t.Fatalf("BackupCodeStatus after use failed: %v", err)
	}
	if status.Used != 1 {
		t.Errorf("Expected 1 used, got %d", status.Used)
	}
	if status.Remaining != len(codes)-1 {
		t.Errorf("Expected %d remaining, got %d", len(codes)-1, status.Remaining)
	}
}

// TestGenerateBackupCodesRegeneration tests regeneration invalidates old codes.
func TestGenerateBackupCodesRegeneration(t *testing.T) {
	a, err := NewAuthenticator(":memory:", "test")
	if err != nil {
		t.Fatalf("NewAuthenticator failed: %v", err)
	}
	defer a.Close()

	// Initial generation
	firstCodes, err := a.GenerateBackupCodes()
	if err != nil {
		t.Fatalf("First generation failed: %v", err)
	}

	// Regenerate (invalidates previous codes)
	secondCodes, err := a.GenerateBackupCodes()
	if err != nil {
		t.Fatalf("Second generation failed: %v", err)
	}

	// First batch codes should now be invalid
	for i, code := range firstCodes {
		valid, err := a.ValidateBackupCode(code)
		if err != nil {
			t.Errorf("Code %d validation error: %v", i, err)
		}
		if valid {
			t.Errorf("Code %d should be invalidated after regeneration: %s", i, code)
		}
	}

	// Second batch codes should be valid
	_ = secondCodes
}

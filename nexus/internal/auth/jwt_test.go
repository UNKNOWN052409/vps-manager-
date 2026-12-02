package auth

import (
	"strings"
	"testing"
	"time"
)

// TestGenerateHMACSecret tests HMAC secret generation.
func TestGenerateHMACSecret(t *testing.T) {
	secret, err := GenerateHMACSecret()
	if err != nil {
		t.Fatalf("GenerateHMACSecret failed: %v", err)
	}
	if len(secret) != 32 {
		t.Errorf("Expected 32 bytes, got %d", len(secret))
	}
}

// TestGenerateRSAKeyPair tests RSA key pair generation.
func TestGenerateRSAKeyPair(t *testing.T) {
	privPEM, pubPEM, err := GenerateRSAKeyPair(2048)
	if err != nil {
		t.Fatalf("GenerateRSAKeyPair failed: %v", err)
	}
	if len(privPEM) == 0 || len(pubPEM) == 0 {
		t.Error("Generated empty keys")
	}

	// Verify keys can be loaded
	_, err = LoadRSAPrivateKey(privPEM)
	if err != nil {
		t.Errorf("Failed to load private key: %v", err)
	}
	_, err = LoadRSAPublicKey(pubPEM)
	if err != nil {
		t.Errorf("Failed to load public key: %v", err)
	}
}

// TestNewJWTManagerHS256 tests HS256 JWT manager creation.
func TestNewJWTManagerHS256(t *testing.T) {
	secret := []byte("test-secret-32-bytes-long-12345")
	jm := NewJWTManager(secret, "test-issuer", "test-audience")
	if jm == nil {
		t.Fatal("NewJWTManager returned nil")
	}
	if jm.algorithm != "HS256" {
		t.Errorf("Expected HS256, got %s", jm.algorithm)
	}
}

// TestGenerateTokenPairHS256 tests JWT token pair generation with HS256.
func TestGenerateTokenPairHS256(t *testing.T) {
	secret := []byte("test-secret-32-bytes-long-12345")
	jm := NewJWTManager(secret, "test-issuer", "test-audience")

	tokenPair, err := jm.GenerateTokenPair("testuser", "admin", "session123", []string{"read", "write"})
	if err != nil {
		t.Fatalf("GenerateTokenPair failed: %v", err)
	}

	if tokenPair.AccessToken == "" {
		t.Error("Access token is empty")
	}
	if tokenPair.RefreshToken == "" {
		t.Error("Refresh token is empty")
	}
	if tokenPair.TokenType != "Bearer" {
		t.Errorf("Expected Bearer, got %s", tokenPair.TokenType)
	}
	if tokenPair.ExpiresIn != int64(AccessTokenExpiry.Seconds()) {
		t.Errorf("Expected %d, got %d", int64(AccessTokenExpiry.Seconds()), tokenPair.ExpiresIn)
	}

	// Verify token format (header.payload.signature)
	if strings.Count(tokenPair.AccessToken, ".") != 2 {
		t.Error("Invalid JWT format")
	}
}

// TestValidateTokenHS256 tests JWT token validation with HS256.
func TestValidateTokenHS256(t *testing.T) {
	secret := []byte("test-secret-32-bytes-long-12345")
	jm := NewJWTManager(secret, "test-issuer", "test-audience")

	// Generate token
	tokenPair, err := jm.GenerateTokenPair("testuser", "admin", "session123", []string{"read", "write"})
	if err != nil {
		t.Fatalf("GenerateTokenPair failed: %v", err)
	}

	// Validate access token
	claims, err := jm.ValidateToken(tokenPair.AccessToken)
	if err != nil {
		t.Fatalf("ValidateToken failed: %v", err)
	}

	if claims.Subject != "testuser" {
		t.Errorf("Expected testuser, got %s", claims.Subject)
	}
	if claims.Role != "admin" {
		t.Errorf("Expected admin, got %s", claims.Role)
	}
	if claims.TokenType != "access" {
		t.Errorf("Expected access, got %s", claims.TokenType)
	}
	if claims.SessionID != "session123" {
		t.Errorf("Expected session123, got %s", claims.SessionID)
	}
}

// TestTokenExpiration tests that expired tokens are rejected.
func TestTokenExpiration(t *testing.T) {
	secret := []byte("test-secret-32-bytes-long-12345")
	jm := NewJWTManager(secret, "test-issuer", "test-audience")

	// Generate token with past expiration
	claims := &JWTClaims{
		Issuer:    "test-issuer",
		Subject:   "testuser",
		Audience:  "test-audience",
		ExpiresAt: time.Now().Add(-1 * time.Hour).Unix(), // Expired 1 hour ago
		NotBefore: time.Now().Add(-2 * time.Hour).Unix(),
		IssuedAt:  time.Now().Add(-2 * time.Hour).Unix(),
		JWTID:     "test-jti",
		UserLabel: "testuser",
		Role:      "admin",
		TokenType: "access",
		SessionID: "session123",
	}

	token, err := jm.signToken(claims)
	if err != nil {
		t.Fatalf("signToken failed: %v", err)
	}

	// Validation should fail due to expiration
	_, err = jm.ValidateToken(token)
	if err == nil {
		t.Error("Expected validation to fail for expired token")
	}
	if !strings.Contains(err.Error(), "expired") {
		t.Errorf("Expected expiration error, got: %v", err)
	}
}

// TestInvalidSignature tests that tokens with invalid signatures are rejected.
func TestInvalidSignature(t *testing.T) {
	secret1 := []byte("secret1-32-bytes-long-1234567")
	secret2 := []byte("secret2-32-bytes-long-1234567")

	jm1 := NewJWTManager(secret1, "test-issuer", "test-audience")
	jm2 := NewJWTManager(secret2, "test-issuer", "test-audience")

	// Generate token with jm1
	tokenPair, err := jm1.GenerateTokenPair("testuser", "admin", "session123", []string{"read"})
	if err != nil {
		t.Fatalf("GenerateTokenPair failed: %v", err)
	}

	// Try to validate with jm2 (different secret)
	_, err = jm2.ValidateToken(tokenPair.AccessToken)
	if err == nil {
		t.Error("Expected validation to fail for invalid signature")
	}
	if !strings.Contains(err.Error(), "signature") {
		t.Errorf("Expected signature error, got: %v", err)
	}
}

// TestRefreshAccessToken tests token refresh functionality.
func TestRefreshAccessToken(t *testing.T) {
	secret := []byte("test-secret-32-bytes-long-12345")
	jm := NewJWTManager(secret, "test-issuer", "test-audience")

	// Generate initial token pair
	tokenPair1, err := jm.GenerateTokenPair("testuser", "admin", "session123", []string{"read", "write"})
	if err != nil {
		t.Fatalf("GenerateTokenPair failed: %v", err)
	}

	// Wait a bit to ensure different IssuedAt
	time.Sleep(10 * time.Millisecond)

	// Refresh using refresh token
	tokenPair2, err := jm.RefreshAccessToken(tokenPair1.RefreshToken)
	if err != nil {
		t.Fatalf("RefreshAccessToken failed: %v", err)
	}

	// New tokens should be different
	if tokenPair2.AccessToken == tokenPair1.AccessToken {
		t.Error("New access token same as old")
	}
	if tokenPair2.RefreshToken == tokenPair1.RefreshToken {
		t.Error("New refresh token same as old")
	}

	// New access token should be valid
	claims, err := jm.ValidateToken(tokenPair2.AccessToken)
	if err != nil {
		t.Fatalf("New access token validation failed: %v", err)
	}
	if claims.Subject != "testuser" {
		t.Errorf("Expected testuser, got %s", claims.Subject)
	}
}

// TestRefreshWithAccessToken tests that access tokens cannot be used for refresh.
func TestRefreshWithAccessToken(t *testing.T) {
	secret := []byte("test-secret-32-bytes-long-12345")
	jm := NewJWTManager(secret, "test-issuer", "test-audience")

	tokenPair, err := jm.GenerateTokenPair("testuser", "admin", "session123", []string{"read"})
	if err != nil {
		t.Fatalf("GenerateTokenPair failed: %v", err)
	}

	// Try to refresh with access token (should fail)
	_, err = jm.RefreshAccessToken(tokenPair.AccessToken)
	if err == nil {
		t.Error("Expected refresh to fail with access token")
	}
	if !strings.Contains(err.Error(), "not a refresh token") {
		t.Errorf("Expected refresh token error, got: %v", err)
	}
}

// TestTokenRevocation tests token revocation list.
func TestTokenRevocation(t *testing.T) {
	trl := NewTokenRevocationList()

	jti := "test-jti-12345"

	// Token should not be revoked initially
	if trl.IsRevoked(jti) {
		t.Error("Token should not be revoked initially")
	}

	// Revoke token
	trl.RevokeToken(jti)

	// Token should now be revoked
	if !trl.IsRevoked(jti) {
		t.Error("Token should be revoked after RevokeToken")
	}

	// Cleanup
	trl.Cleanup(1 * time.Hour)

	// Token should still be revoked (not old enough)
	if !trl.IsRevoked(jti) {
		t.Error("Token should still be revoked after cleanup")
	}
}

// TestExtractTokenFromHeader tests Authorization header parsing.
func TestExtractTokenFromHeader(t *testing.T) {
	tests := []struct {
		name    string
		header  string
		want    string
		wantErr bool
	}{
		{
			name:    "valid Bearer token",
			header:  "Bearer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.test",
			want:    "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.test",
			wantErr: false,
		},
		{
			name:    "empty header",
			header:  "",
			want:    "",
			wantErr: true,
		},
		{
			name:    "invalid format",
			header:  "InvalidFormat",
			want:    "",
			wantErr: true,
		},
		{
			name:    "non-Bearer token",
			header:  "Basic dXNlcjpwYXNz",
			want:    "",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ExtractTokenFromHeader(tt.header)
			if (err != nil) != tt.wantErr {
				t.Errorf("ExtractTokenFromHeader() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if got != tt.want {
				t.Errorf("ExtractTokenFromHeader() = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestBase64URLEncode tests base64url encoding.
func TestBase64URLEncode(t *testing.T) {
	data := []byte("test data")
	encoded := base64URLEncode(data)

	// Should not contain standard base64 characters
	if strings.Contains(encoded, "+") || strings.Contains(encoded, "/") || strings.Contains(encoded, "=") {
		t.Error("base64url should not contain +, /, or =")
	}

	// Decode should work
	decoded, err := base64URLDecode(encoded)
	if err != nil {
		t.Fatalf("base64URLDecode failed: %v", err)
	}

	if string(decoded) != string(data) {
		t.Errorf("Expected %s, got %s", data, decoded)
	}
}

// TestGenerateJTI tests JWT ID generation.
func TestGenerateJTI(t *testing.T) {
	jti1, err := generateJTI()
	if err != nil {
		t.Fatalf("generateJTI failed: %v", err)
	}
	if len(jti1) != 32 { // 16 bytes hex-encoded = 32 characters
		t.Errorf("Expected 32 characters, got %d", len(jti1))
	}

	// Generate another and verify they're different
	jti2, err := generateJTI()
	if err != nil {
		t.Fatalf("generateJTI failed: %v", err)
	}
	if jti1 == jti2 {
		t.Error("JTIs should be unique")
	}
}

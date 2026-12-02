// Package auth provides JWT-based authentication with refresh tokens.
// Implements OAuth 2.0 / OIDC-style JWT tokens with automatic rotation.
package auth

import (
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"
)

// JWT configuration constants
const (
	// Access token lifetime (short-lived for security)
	AccessTokenExpiry = 15 * time.Minute

	// Refresh token lifetime (longer-lived)
	RefreshTokenExpiry = 7 * 24 * time.Hour // 7 days

	// JWT issuer claim
	DefaultIssuer = "fabric-by-fancide"

	// JWT audience claim
	DefaultAudience = "fabric-core"

	// Environment variable names for JWT secret configuration
	EnvHMACSecret    = "JWT_HMAC_SECRET"     // Hex-encoded 32-byte HMAC secret
	EnvRSAPrivateKey = "JWT_RSA_PRIVATE_KEY" // PEM-encoded RSA private key
	EnvRSAPublicKey  = "JWT_RSA_PUBLIC_KEY"  // PEM-encoded RSA public key
)

// JWTManager handles JWT token generation and validation.
type JWTManager struct {
	// HMAC secret for HS256 signing (symmetric)
	hmacSecret []byte

	// RSA keys for RS256 signing (asymmetric)
	rsaPrivateKey *rsa.PrivateKey
	rsaPublicKey  *rsa.PublicKey

	// Default issuer and audience
	issuer   string
	audience string

	// Signing algorithm: "HS256" or "RS256"
	algorithm string
}

// JWTClaims represents the JWT payload (standard + custom claims).
type JWTClaims struct {
	// Standard claims (RFC 7519)
	Issuer    string `json:"iss"` // Issuer
	Subject   string `json:"sub"` // Subject (user ID)
	Audience  string `json:"aud"` // Audience
	ExpiresAt int64  `json:"exp"` // Expiration time (Unix timestamp)
	NotBefore int64  `json:"nbf"` // Not before time
	IssuedAt  int64  `json:"iat"` // Issued at time
	JWTID     string `json:"jti"` // JWT ID (unique identifier)

	// Custom claims
	UserLabel string   `json:"user_label"`       // "admin", "member", "guest-xyz"
	Role      string   `json:"role"`             // "admin", "member", "guest"
	Scopes    []string `json:"scopes,omitempty"` // ["read", "write", "execute"]
	TokenType string   `json:"token_type"`       // "access" or "refresh"
	SessionID string   `json:"session_id"`       // Link to session record
}

// JWTHeader represents the JWT header.
type JWTHeader struct {
	Algorithm string `json:"alg"`           // "HS256" or "RS256"
	Type      string `json:"typ"`           // "JWT"
	KeyID     string `json:"kid,omitempty"` // Key ID for key rotation
}

// TokenPair represents an access token + refresh token pair.
type TokenPair struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	TokenType    string    `json:"token_type"` // "Bearer"
	ExpiresIn    int64     `json:"expires_in"` // Seconds until access token expires
	ExpiresAt    time.Time `json:"expires_at"` // Absolute expiration time
}

// NewJWTManager creates a JWT manager with HS256 (HMAC-SHA256) signing.
// For production, use NewJWTManagerRS256 with RSA keys for better security.
func NewJWTManager(hmacSecret []byte, issuer, audience string) *JWTManager {
	if issuer == "" {
		issuer = DefaultIssuer
	}
	if audience == "" {
		audience = DefaultAudience
	}
	return &JWTManager{
		hmacSecret: hmacSecret,
		issuer:     issuer,
		audience:   audience,
		algorithm:  "HS256",
	}
}

// NewJWTManagerRS256 creates a JWT manager with RS256 (RSA-SHA256) signing.
// This is more secure for public APIs as the private key never leaves the server.
func NewJWTManagerRS256(privateKey *rsa.PrivateKey, issuer, audience string) *JWTManager {
	if issuer == "" {
		issuer = DefaultIssuer
	}
	if audience == "" {
		audience = DefaultAudience
	}
	return &JWTManager{
		rsaPrivateKey: privateKey,
		rsaPublicKey:  &privateKey.PublicKey,
		issuer:        issuer,
		audience:      audience,
		algorithm:     "RS256",
	}
}

// GenerateTokenPair creates an access token + refresh token pair.
func (jm *JWTManager) GenerateTokenPair(userLabel, role, sessionID string, scopes []string) (*TokenPair, error) {
	now := time.Now()

	// Generate unique JTI for each token
	accessJTI, err := generateJTI()
	if err != nil {
		return nil, fmt.Errorf("generate access JTI: %w", err)
	}
	refreshJTI, err := generateJTI()
	if err != nil {
		return nil, fmt.Errorf("generate refresh JTI: %w", err)
	}

	// Create access token claims
	accessClaims := &JWTClaims{
		Issuer:    jm.issuer,
		Subject:   userLabel,
		Audience:  jm.audience,
		ExpiresAt: now.Add(AccessTokenExpiry).Unix(),
		NotBefore: now.Unix(),
		IssuedAt:  now.Unix(),
		JWTID:     accessJTI,
		UserLabel: userLabel,
		Role:      role,
		Scopes:    scopes,
		TokenType: "access",
		SessionID: sessionID,
	}

	// Create refresh token claims (longer expiry, no scopes)
	refreshClaims := &JWTClaims{
		Issuer:    jm.issuer,
		Subject:   userLabel,
		Audience:  jm.audience,
		ExpiresAt: now.Add(RefreshTokenExpiry).Unix(),
		NotBefore: now.Unix(),
		IssuedAt:  now.Unix(),
		JWTID:     refreshJTI,
		UserLabel: userLabel,
		Role:      role,
		TokenType: "refresh",
		SessionID: sessionID,
	}

	// Sign tokens
	accessToken, err := jm.signToken(accessClaims)
	if err != nil {
		return nil, fmt.Errorf("sign access token: %w", err)
	}

	refreshToken, err := jm.signToken(refreshClaims)
	if err != nil {
		return nil, fmt.Errorf("sign refresh token: %w", err)
	}

	return &TokenPair{
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
		TokenType:    "Bearer",
		ExpiresIn:    int64(AccessTokenExpiry.Seconds()),
		ExpiresAt:    now.Add(AccessTokenExpiry),
	}, nil
}

// signToken creates a JWT string (header.payload.signature).
func (jm *JWTManager) signToken(claims *JWTClaims) (string, error) {
	// Create header
	header := &JWTHeader{
		Algorithm: jm.algorithm,
		Type:      "JWT",
	}

	// Encode header (base64url)
	headerJSON, err := json.Marshal(header)
	if err != nil {
		return "", fmt.Errorf("marshal header: %w", err)
	}
	headerEncoded := base64URLEncode(headerJSON)

	// Encode payload (base64url)
	payloadJSON, err := json.Marshal(claims)
	if err != nil {
		return "", fmt.Errorf("marshal claims: %w", err)
	}
	payloadEncoded := base64URLEncode(payloadJSON)

	// Create signing input
	signingInput := headerEncoded + "." + payloadEncoded

	// Sign
	var signature []byte
	switch jm.algorithm {
	case "HS256":
		signature, err = jm.signHS256([]byte(signingInput))
	case "RS256":
		signature, err = jm.signRS256([]byte(signingInput))
	default:
		return "", fmt.Errorf("unsupported algorithm: %s", jm.algorithm)
	}
	if err != nil {
		return "", fmt.Errorf("sign: %w", err)
	}

	// Encode signature (base64url)
	signatureEncoded := base64URLEncode(signature)

	// Return complete JWT: header.payload.signature
	return signingInput + "." + signatureEncoded, nil
}

// signHS256 signs data using HMAC-SHA256 (symmetric).
func (jm *JWTManager) signHS256(data []byte) ([]byte, error) {
	if jm.hmacSecret == nil {
		return nil, fmt.Errorf("HMAC secret not configured")
	}

	mac := hmac.New(sha256.New, jm.hmacSecret)
	mac.Write(data)
	return mac.Sum(nil), nil
}

// signRS256 signs data using RSA-SHA256 (asymmetric).
func (jm *JWTManager) signRS256(data []byte) ([]byte, error) {
	if jm.rsaPrivateKey == nil {
		return nil, fmt.Errorf("RSA private key not configured")
	}

	// Hash the data
	hashed := sha256.Sum256(data)

	// Sign with RSA private key
	signature, err := rsa.SignPKCS1v15(rand.Reader, jm.rsaPrivateKey, crypto.SHA256, hashed[:])
	if err != nil {
		return nil, fmt.Errorf("RSA sign: %w", err)
	}

	return signature, nil
}

// base64URLEncode encodes data to base64url (RFC 4648) without padding.
// Standard base64 uses +/ and =, but JWT uses -_ and no padding for URL safety.
func base64URLEncode(data []byte) string {
	encoded := base64.RawURLEncoding.EncodeToString(data)
	return encoded
}

// base64URLDecode decodes base64url data.
func base64URLDecode(encoded string) ([]byte, error) {
	// Add padding if needed (base64url omits padding)
	if l := len(encoded) % 4; l > 0 {
		encoded += strings.Repeat("=", 4-l)
	}
	return base64.URLEncoding.DecodeString(encoded)
}

// generateJTI creates a unique JWT ID (random 16 bytes, hex-encoded).
func generateJTI() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate JTI: %w", err)
	}
	return fmt.Sprintf("%x", b), nil
}

// GenerateHMACSecret creates a cryptographically secure HMAC secret.
// Use this for HS256 signing. Store securely (environment variable, KMS, etc.).
func GenerateHMACSecret() ([]byte, error) {
	secret := make([]byte, 32) // 256 bits
	if _, err := rand.Read(secret); err != nil {
		return nil, fmt.Errorf("generate HMAC secret: %w", err)
	}
	return secret, nil
}

// GenerateRSAKeyPair creates an RSA key pair for RS256 signing.
// Returns PEM-encoded private and public keys.
func GenerateRSAKeyPair(bits int) (privateKeyPEM, publicKeyPEM []byte, err error) {
	if bits < 2048 {
		bits = 2048 // Minimum safe key size
	}

	// Generate private key
	privateKey, err := rsa.GenerateKey(rand.Reader, bits)
	if err != nil {
		return nil, nil, fmt.Errorf("generate RSA key: %w", err)
	}

	// Encode private key to PEM
	privateKeyBytes := x509.MarshalPKCS1PrivateKey(privateKey)
	privateKeyPEM = pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: privateKeyBytes,
	})

	// Encode public key to PEM
	publicKeyBytes, err := x509.MarshalPKIXPublicKey(&privateKey.PublicKey)
	if err != nil {
		return nil, nil, fmt.Errorf("marshal public key: %w", err)
	}
	publicKeyPEM = pem.EncodeToMemory(&pem.Block{
		Type:  "PUBLIC KEY",
		Bytes: publicKeyBytes,
	})

	return privateKeyPEM, publicKeyPEM, nil
}

// LoadRSAPrivateKey loads an RSA private key from PEM bytes.
func LoadRSAPrivateKey(pemData []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(pemData)
	if block == nil {
		return nil, fmt.Errorf("failed to decode PEM block")
	}

	privateKey, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse private key: %w", err)
	}

	return privateKey, nil
}

// LoadRSAPublicKey loads an RSA public key from PEM bytes.
func LoadRSAPublicKey(pemData []byte) (*rsa.PublicKey, error) {
	block, _ := pem.Decode(pemData)
	if block == nil {
		return nil, fmt.Errorf("failed to decode PEM block")
	}

	pub, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse public key: %w", err)
	}

	rsaPub, ok := pub.(*rsa.PublicKey)
	if !ok {
		return nil, fmt.Errorf("not an RSA public key")
	}

	return rsaPub, nil
}

// ── JWT Validation & Verification ──

// ValidateToken validates a JWT token and returns the claims.
// Checks signature, expiration, and standard claims.
func (jm *JWTManager) ValidateToken(tokenString string) (*JWTClaims, error) {
	// Split token into parts
	parts := strings.Split(tokenString, ".")
	if len(parts) != 3 {
		return nil, fmt.Errorf("invalid JWT format: expected 3 parts, got %d", len(parts))
	}

	headerEncoded := parts[0]
	payloadEncoded := parts[1]
	signatureEncoded := parts[2]

	// Decode and parse header
	headerJSON, err := base64URLDecode(headerEncoded)
	if err != nil {
		return nil, fmt.Errorf("decode header: %w", err)
	}

	var header JWTHeader
	if err := json.Unmarshal(headerJSON, &header); err != nil {
		return nil, fmt.Errorf("parse header: %w", err)
	}

	// Verify algorithm matches expected
	if header.Algorithm != jm.algorithm {
		return nil, fmt.Errorf("algorithm mismatch: expected %s, got %s", jm.algorithm, header.Algorithm)
	}

	// Decode payload
	payloadJSON, err := base64URLDecode(payloadEncoded)
	if err != nil {
		return nil, fmt.Errorf("decode payload: %w", err)
	}

	var claims JWTClaims
	if err := json.Unmarshal(payloadJSON, &claims); err != nil {
		return nil, fmt.Errorf("parse claims: %w", err)
	}

	// Verify signature
	signingInput := headerEncoded + "." + payloadEncoded
	signature, err := base64URLDecode(signatureEncoded)
	if err != nil {
		return nil, fmt.Errorf("decode signature: %w", err)
	}

	switch header.Algorithm {
	case "HS256":
		err = jm.verifyHS256([]byte(signingInput), signature)
	case "RS256":
		err = jm.verifyRS256([]byte(signingInput), signature)
	default:
		return nil, fmt.Errorf("unsupported algorithm: %s", header.Algorithm)
	}
	if err != nil {
		return nil, fmt.Errorf("signature verification failed: %w", err)
	}

	// Verify standard claims
	now := time.Now().Unix()

	// Check expiration (exp)
	if claims.ExpiresAt <= now {
		return nil, fmt.Errorf("token expired at %v", time.Unix(claims.ExpiresAt, 0))
	}

	// Check not before (nbf)
	if claims.NotBefore > now {
		return nil, fmt.Errorf("token not valid until %v", time.Unix(claims.NotBefore, 0))
	}

	// Verify issuer
	if claims.Issuer != jm.issuer {
		return nil, fmt.Errorf("issuer mismatch: expected %s, got %s", jm.issuer, claims.Issuer)
	}

	// Verify audience
	if claims.Audience != jm.audience {
		return nil, fmt.Errorf("audience mismatch: expected %s, got %s", jm.audience, claims.Audience)
	}

	return &claims, nil
}

// verifyHS256 verifies HMAC-SHA256 signature.
func (jm *JWTManager) verifyHS256(data, signature []byte) error {
	if jm.hmacSecret == nil {
		return fmt.Errorf("HMAC secret not configured")
	}

	mac := hmac.New(sha256.New, jm.hmacSecret)
	mac.Write(data)
	expected := mac.Sum(nil)

	if !hmac.Equal(signature, expected) {
		return fmt.Errorf("HMAC signature mismatch")
	}
	return nil
}

// verifyRS256 verifies RSA-SHA256 signature.
func (jm *JWTManager) verifyRS256(data, signature []byte) error {
	if jm.rsaPublicKey == nil {
		return fmt.Errorf("RSA public key not configured")
	}

	hashed := sha256.Sum256(data)
	err := rsa.VerifyPKCS1v15(jm.rsaPublicKey, crypto.SHA256, hashed[:], signature)
	if err != nil {
		return fmt.Errorf("RSA signature verification failed: %w", err)
	}
	return nil
}

// ── Refresh Token Support ──

// RefreshAccessToken generates a new access token from a valid refresh token.
func (jm *JWTManager) RefreshAccessToken(refreshToken string) (*TokenPair, error) {
	claims, err := jm.ValidateToken(refreshToken)
	if err != nil {
		return nil, fmt.Errorf("invalid refresh token: %w", err)
	}
	if claims.TokenType != "refresh" {
		return nil, fmt.Errorf("token is not a refresh token")
	}
	return jm.GenerateTokenPair(claims.UserLabel, claims.Role, claims.SessionID, claims.Scopes)
}

// ── Token Revocation ──

type TokenRevocationList struct {
	revokedTokens map[string]time.Time
}

func NewTokenRevocationList() *TokenRevocationList {
	return &TokenRevocationList{revokedTokens: make(map[string]time.Time)}
}

func (trl *TokenRevocationList) RevokeToken(jti string) {
	trl.revokedTokens[jti] = time.Now()
}

func (trl *TokenRevocationList) IsRevoked(jti string) bool {
	_, revoked := trl.revokedTokens[jti]
	return revoked
}

func (trl *TokenRevocationList) Cleanup(maxAge time.Duration) {
	cutoff := time.Now().Add(-maxAge)
	for jti, revokedAt := range trl.revokedTokens {
		if revokedAt.Before(cutoff) {
			delete(trl.revokedTokens, jti)
		}
	}
}

// ── Helper Functions ──

func ExtractTokenFromHeader(authHeader string) (string, error) {
	if authHeader == "" {
		return "", fmt.Errorf("authorization header is empty")
	}
	parts := strings.SplitN(authHeader, " ", 2)
	if len(parts) != 2 || parts[0] != "Bearer" {
		return "", fmt.Errorf("invalid authorization header format")
	}
	return parts[1], nil
}

func ParseTokenWithoutValidation(tokenString string) (*JWTClaims, error) {
	parts := strings.Split(tokenString, ".")
	if len(parts) != 3 {
		return nil, fmt.Errorf("invalid JWT format")
	}
	payloadJSON, err := base64URLDecode(parts[1])
	if err != nil {
		return nil, fmt.Errorf("decode payload: %w", err)
	}
	var claims JWTClaims
	if err := json.Unmarshal(payloadJSON, &claims); err != nil {
		return nil, fmt.Errorf("parse claims: %w", err)
	}
	return &claims, nil
}

func GetTokenExpiry(tokenString string) (time.Time, error) {
	claims, err := ParseTokenWithoutValidation(tokenString)
	if err != nil {
		return time.Time{}, err
	}
	return time.Unix(claims.ExpiresAt, 0), nil
}

func IsTokenExpired(tokenString string) bool {
	expiry, err := GetTokenExpiry(tokenString)
	if err != nil {
		return true
	}
	return time.Now().After(expiry)
}

// ── Secret Persistence ──

// getOrGenerateHMACSecret loads the HMAC secret from environment or generates a new one.
// Priority:
//  1. JWT_HMAC_SECRET env var (hex-encoded 32 bytes)
//  2. Generate random secret (warns about non-persistence)
//
// For production, always set JWT_HMAC_SECRET to ensure tokens survive restarts.
func getOrGenerateHMACSecret() ([]byte, error) {
	envSecret := os.Getenv(EnvHMACSecret)
	if envSecret != "" {
		secret, err := hex.DecodeString(envSecret)
		if err != nil {
			return nil, fmt.Errorf("invalid JWT_HMAC_SECRET: must be hex-encoded 32 bytes: %w", err)
		}
		if len(secret) != 32 {
			return nil, fmt.Errorf("invalid JWT_HMAC_SECRET length: got %d bytes, need 32", len(secret))
		}
		slog.Info("Using HMAC secret from environment variable", "env_var", EnvHMACSecret)
		return secret, nil
	}

	// No env var set — generate random secret for this session
	secret, err := GenerateHMACSecret()
	if err != nil {
		return nil, err
	}
	slog.Warn("No HMAC secret set, generated ephemeral secret", "env_var", EnvHMACSecret)
	slog.Info("To persist HMAC secret", "env_var", EnvHMACSecret, "secret_hex", secret)
	return secret, nil
}

// getRS256KeyPair loads RSA key pair from environment variables.
// Returns (nil, nil) if no env vars are set (use HS256 instead).
func getRS256KeyPair() (*rsa.PrivateKey, error) {
	privPEM := os.Getenv(EnvRSAPrivateKey)
	if privPEM == "" {
		return nil, nil // No RSA keys configured
	}

	privKey, err := LoadRSAPrivateKey([]byte(privPEM))
	if err != nil {
		return nil, fmt.Errorf("load RSA private key from %s: %w", EnvRSAPrivateKey, err)
	}
	slog.Info("Loaded RSA private key", "env_var", EnvRSAPrivateKey)
	return privKey, nil
}

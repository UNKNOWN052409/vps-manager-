// R23 adapters: declarations for unused HTTP/session code, not real auth wiring.
package auth
import ("database/sql"; "sync"; "time")
type Authenticator struct { db *sql.DB; mu sync.Mutex; sessions map[string]*Session; jwtManager *r23JWT }
type Session struct { Token, UserLabel string; CreatedAt, ExpiresAt time.Time }
type r23Pair struct { AccessToken string; ExpiresAt time.Time }
type r23JWT struct{}
func (*r23JWT) GenerateTokenPair(user, role, id string, permissions []string) (*r23Pair,error) { return &r23Pair{},nil }

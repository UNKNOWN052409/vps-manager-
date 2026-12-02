# Part 12: Security Engine Specification

## Overview
The Security Engine handles session management, rate limiting, nonce tracking, secure logging, and capability-based access control for the bandwidth merger.

## Package Location
`internal/bandwidth_merger/security/`

## Test Coverage: 96.1%
- **Functions at <100%**: GenerateToken (75%), GenerateSessionID (75%), evict (75%), Create (87.5%), Allow (85.7%), Cleanup (84.6%), Log (92.3%), TryAcquire (91.7%)
- **Remaining gaps**: Mostly crypto/rand error paths (near-impossible to trigger) and eviction edge cases

## Key Components

### SessionManager
- `Create(userID, ip, userAgent, capabilities)` → returns `(*Session, *SecurityContext, error)`
- `Lookup(sessionID)` → returns `(*Session, *SecurityContext)`
- `Revoke(sessionID)` → invalidate session
- `RevokeUser(userID)` → invalidate all sessions for user
- `Cleanup()` → remove expired sessions
- `Count()` → active session count
- TTL-based expiry with per-user session limit

### SecurityContext
- Immutable after creation
- `Valid()` checks `Authenticated && !Expired()`
- Carries capability flags for authorization

### RateLimiter
- Per-IP and per-user rate limiting
- `AllowIP(ip)`, `AllowUser(userID)`, `Allow(ip, userID)`
- 1-second sliding window
- `Cleanup()` removes stale entries

### NonceTracker
- Replay attack prevention
- `Seen(nonce)` returns true if already seen (replay detected)
- Automatic eviction of entries older than 5 minutes

### SecureLogger
- Ring-buffer storage (max 1000 events)
- `Log(type, severity, message, fields)` for structured security events
- `AuthSuccess`, `AuthFailure` convenience methods
- Callback support via `OnEvent()`

## Edge Cases
- Crypto/rand failure → returns error (near-impossible to test)
- Session with past expiry → `Lookup()` returns nil
- Rate limit exceeded → `Allow()` returns false
- Nonce replay → `Seen()` returns true on second call
- Empty nonce → not tracked (returns false)

## Roadmap Reference
- Part 12: Security Engine
- See `nexus/internal/bandwidth_merger/security/security.go`

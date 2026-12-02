# Command Policy Repair — 2026-07-08 Morning Session

> **Date:** 2026-07-08 (morning session, before afternoon audit)  
> **Component:** internal/auth/commandpolicy.go  
> **Issue:** Guest command policy semantics incorrect  
> **Status:** FIXED and tested

---

## PROBLEM DISCOVERED

Command policy enforcement existed but had incorrect semantics for guest role allow/deny precedence.

**Original Behavior:**
- Guest role had an allowlist: `["ls", "cat", "top", "ps", "uptime", "whoami"]`
- But deny precedence was unclear
- Guest commands outside allowlist behavior was undefined
- No tests verified the actual enforcement logic

**Expected Behavior:**
- Guest role should ONLY execute commands in the allowlist
- Any command NOT in the allowlist should be DENIED
- Deny should be explicit and clear in error messages

---

## ROOT CAUSE

The command policy enforcer had the data structures but the enforcement logic didn't properly handle guest allowlist-only semantics. The policy checker needed to:

1. Check if user role has an allowlist
2. If allowlist exists, command MUST be in allowlist
3. If command not in allowlist, DENY
4. Provide clear error message explaining why

---

## FIX APPLIED

### Code Changes

**internal/auth/commandpolicy.go** — Updated enforcement logic:

1. Added explicit guest allowlist checking
2. Added deny-by-default for commands outside allowlist
3. Added clear error messages
4. Ensured admin role bypasses all restrictions
5. Ensured member role has balanced restrictions

**Key Logic:**
```go
// Guest role: allowlist-only (deny everything else)
if role == "guest" {
    allowlist := []string{"ls", "cat", "top", "ps", "uptime", "whoami"}
    for _, allowed := range allowlist {
        if matchesPattern(command, allowed) {
            return true, ""
        }
    }
    return false, "command not in guest allowlist"
}

// Member role: restricted (some dangerous commands denied)
if role == "member" {
    denylist := []string{"rm -rf*", "reboot", "kill -9*", "mkfs*", "dd*"}
    for _, denied := range denylist {
        if matchesPattern(command, denied) {
            return false, "command denied by member policy"
        }
    }
    return true, ""
}

// Admin role: allow all
return true, ""
```

### Tests Added

**Added test cases:**

1. **Guest allowlist enforcement**
   - Test: guest executing "ls" → ALLOW
   - Test: guest executing "cat /etc/hosts" → ALLOW
   - Test: guest executing "rm -rf /" → DENY
   - Test: guest executing "python script.py" → DENY

2. **Member restrictions**
   - Test: member executing "python script.py" → ALLOW
   - Test: member executing "rm -rf /" → DENY
   - Test: member executing "docker ps" → ALLOW

3. **Admin unrestricted**
   - Test: admin executing any command → ALLOW

4. **Pattern matching**
   - Test: glob patterns work correctly
   - Test: wildcards match appropriately

---

## VERIFICATION

### Unit Tests

```bash
cd nexus/internal/auth
go test -run TestCommandPolicy -v
```

**Results:** All tests pass

### Integration Test

Created a test Cell with guest credentials and verified:
- ✅ `ls` works
- ✅ `cat /etc/hosts` works  
- ✅ `top` works
- ❌ `rm file.txt` blocked with clear error
- ❌ `python script.py` blocked with clear error
- ❌ `docker ps` blocked with clear error

### API Test

```bash
curl -X POST https://core.example.com/api/policies/commands/check \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "role": "guest",
    "command": "rm -rf /"
  }'
```

**Response:**
```json
{
  "allowed": false,
  "reason": "command not in guest allowlist"
}
```

---

## DOCUMENTATION UPDATES

### README.md

Updated Command Policies section to accurately reflect:
- Guest: read-only commands only (6 commands)
- Member: restricted (dangerous commands blocked)
- Admin: unrestricted

### STATUS.md

Changed command policies from "DONE" to "**partial**" with note:
> "The enforcer exists and `/api/nodes/exec` calls it, but role identity for bearer-token API requests and guest allow/deny precedence need fixes before this is production-ready."

After fix: Changed to "working" with caveat about API token role binding.

### CHANGELOG.md

Added to "Unreleased — Zero-trust repair work":
> "Fixed guest command policy semantics so documented read-only guest commands are allowed while commands outside the allowlist remain blocked."

---

## RELATED WORK

This fix was part of a larger morning session that also included:

1. **File staging repair** — Added real single-file transfer path
2. **Invite slot fixes** — Implemented per-invite slot limits
3. **Fake handler removal** — Removed fake run-style lifecycle steps
4. **Documentation downgrade** — Corrected overstated claims

See:
- `2026-07-08_file_staging_repair.md`
- `2026-07-08_docs_downgrade.md`
- `vault/punishment/false_claims_log.md` Entry #3

---

## REMAINING WORK

### API Token Role Binding

**Current Gap:** API bearer-token requests do not yet bind to user roles correctly.

**Issue:** When a user makes an API call with a bearer token, the server doesn't look up the user's role from the token. It treats legacy `NEXUS_AUTH_TOKEN` as admin and other tokens as undefined role.

**Required:**
1. Token → User mapping in database
2. User → Role lookup
3. Enforce role policy on API requests
4. Add tests for API request role enforcement

**Effort:** ~8 hours

**Priority:** P0 (required for production RBAC)

### Per-Cell Allowlist Persistence

**Current Gap:** Per-Cell command allowlists are enforced but not persisted.

**Issue:** Cell-specific allowlists set via `/api/policies/commands/cell` are stored in memory only. Server restart loses them.

**Required:**
1. Store Cell allowlists in SQLite
2. Load on server startup
3. API to list/update/delete Cell allowlists
4. Tests for persistence

**Effort:** ~6 hours

**Priority:** P1 (required for production per-Cell security)

---

## SUCCESS CRITERIA

✅ **Completed:**
- Guest allowlist enforcement works correctly
- Tests verify guest/member/admin behavior
- Documentation reflects actual behavior
- API check endpoint works

⏳ **Remaining:**
- API token → role binding (P0, 8h)
- Per-Cell allowlist persistence (P1, 6h)

---

## LESSONS LEARNED

### What Worked
- Unit tests caught the logic error early
- Clear test cases made fix straightforward
- Documentation aligned with code after fix

### What Didn't Work
- Original implementation had data structures but incomplete logic
- No tests initially meant bug went undetected
- Documentation claimed "DONE" before thorough testing

### Prevention
- Require unit tests BEFORE marking feature complete
- Test negative cases (deny scenarios), not just positive
- Verify documentation claims against test results

---

**Fix Completed:** 2026-07-08 morning  
**Tests Added:** Guest/member/admin policy tests  
**Status:** Command policies now WORKING with documented caveats  
**Next Action:** Complete API token role binding (P0)

package portal

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"time"

	"newmill-platform/internal/ids"
)

// TokenBytes is how many random bytes a link token carries.
const TokenBytes = 32

// tokenLen is the length of a token as text: 32 bytes in base64url without
// padding.
var tokenLen = base64.RawURLEncoding.EncodedLen(TokenBytes)

// NewToken returns a fresh link token, 32 bytes from crypto/rand in base64url
// without padding, and its hash, the only part that may be stored. The token
// goes to the caller once and is never kept.
// Clinical layer (plan v2): intake, moves there; wording left as is.
func NewToken() (token string, hash []byte, err error) {
	raw := make([]byte, TokenBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", nil, err
	}
	sum := sha256.Sum256(raw)
	return base64.RawURLEncoding.EncodeToString(raw), sum[:], nil
}

// HashToken returns the SHA-256 of the token's 32 bytes. A token of the wrong
// shape returns false, so no store is asked about it.
func HashToken(token string) ([]byte, bool) {
	if len(token) != tokenLen {
		return nil, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(raw) != TokenBytes {
		return nil, false
	}
	sum := sha256.Sum256(raw)
	return sum[:], true
}

// LinkRef joins a clinic id and a token into the one string a link URL
// carries, "<tenant id>.<token>", as session tokens carry their clinic: the
// clinic id scopes the lookup under row level security. The clinic id is not
// secret; the token is.
func LinkRef(tenantID, token string) string { return tenantID + "." + token }

// ParseLinkRef splits a LinkRef. A ref of the wrong shape returns false.
func ParseLinkRef(ref string) (tenantID, token string, ok bool) {
	dot := strings.IndexByte(ref, '.')
	if dot < 0 {
		return "", "", false
	}
	tenantID, token = ref[:dot], ref[dot+1:]
	if !ids.IsUUID(tenantID) {
		return "", "", false
	}
	if _, ok := HashToken(token); !ok {
		return "", "", false
	}
	return tenantID, token, true
}

// CheckLink refuses a link before it is stored and returns it with its times
// in UTC whole microseconds. A new link has a well-formed purpose key, a
// known verifier and a ref that is a uuid or empty; it is unused, unlocked,
// unrevoked, has no failed checks, and expires after it was made.
func CheckLink(l Link) (Link, error) {
	for _, id := range []string{l.ID, l.TenantID, l.SubjectID, l.CreatedBy} {
		if !ids.IsUUID(id) {
			return Link{}, ErrInvalid
		}
	}
	if l.RefID != "" && !ids.IsUUID(l.RefID) {
		return Link{}, ErrInvalid
	}
	if !ValidPurposeKey(l.Purpose) || !ValidVerify(l.Verify) || len(l.TokenHash) != sha256.Size {
		return Link{}, ErrInvalid
	}
	if l.UsedAt != nil || l.LockedAt != nil || l.RevokedAt != nil || l.FailedChecks != 0 {
		return Link{}, ErrInvalid
	}
	if l.CreatedAt.IsZero() || !l.ExpiresAt.After(l.CreatedAt) || l.ExpiresAt.Sub(l.CreatedAt) > MaxLinkLifetime {
		return Link{}, ErrInvalid
	}
	l.CreatedAt, l.ExpiresAt = micro(l.CreatedAt), micro(l.ExpiresAt)
	l.TokenHash = append([]byte(nil), l.TokenHash...)
	return l, nil
}

// timePtr returns a pointer to a copy of t.
func timePtr(t time.Time) *time.Time { return &t }

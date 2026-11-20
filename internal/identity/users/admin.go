package users

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"strings"
	"time"
)

// Staff sign-up and staff management (Nicky, 2026-11-20). An admin adds a
// staff member, who gets a one-time setup code; with it the staff member
// sets up their authenticator app and their own password. An admin can
// disable and enable staff and reset a lost phone or key.

// InviteTTL is how long a setup code works.
const InviteTTL = 72 * time.Hour

var (
	// ErrInviteInvalid is returned for a setup code that is wrong, used,
	// replaced or expired. All four look the same to the caller.
	ErrInviteInvalid = errors.New("users: setup code not valid")
	// ErrNotEnrolling is returned when enrollment is completed for a user
	// who is disabled or already has a second factor.
	ErrNotEnrolling = errors.New("users: user is not waiting to enroll")
)

// Admin is what staff management needs of a store beyond Store.
type Admin interface {
	// SetDisabled disables the user at at, or enables them when at is nil.
	SetDisabled(ctx context.Context, tenantID, userID string, at *time.Time) error
	// ResetSecondFactor clears the user's authenticator secret, so they
	// must enroll again.
	ResetSecondFactor(ctx context.Context, tenantID, userID string) error
	// CompleteEnrollment sets the user's password hash and sealed TOTP
	// secret and turns MFA on, only while the user is enabled and has no
	// second factor yet.
	CompleteEnrollment(ctx context.Context, tenantID, userID, passwordHash string, totpSealed []byte) error
	// AddInvite replaces any open setup code of the user with a new one.
	AddInvite(ctx context.Context, inv Invite) error
	// UseInvite marks the open setup code matching hash used at at, and
	// returns the user id. A missing, used or expired code is
	// ErrInviteInvalid.
	UseInvite(ctx context.Context, tenantID, userID string, hash []byte, at time.Time) error
	// CheckInvite reports whether hash matches the user's open, unexpired
	// setup code at at, without using it.
	CheckInvite(ctx context.Context, tenantID, userID string, hash []byte, at time.Time) (bool, error)
	// OpenInvite reports whether the user has an unexpired setup code.
	OpenInvite(ctx context.Context, tenantID, userID string, at time.Time) (bool, error)
}

// Invite is one setup code, kept only as a hash.
type Invite struct {
	ID        string
	TenantID  string
	UserID    string
	CodeHash  []byte
	CreatedBy string
	CreatedAt time.Time
	ExpiresAt time.Time
}

// setupAlphabet is Crockford's base32 without look-alikes: no I, L, O, U.
const setupAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// NewSetupCode returns a fresh 12-character setup code shown as
// XXXX-XXXX-XXXX (60 bits from crypto/rand).
func NewSetupCode() (string, error) {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	out := make([]byte, 0, 14)
	for i, v := range b {
		if i == 4 || i == 8 {
			out = append(out, '-')
		}
		out = append(out, setupAlphabet[int(v)%len(setupAlphabet)])
	}
	return string(out), nil
}

// NormalizeSetupCode upper-cases a typed code, drops spaces and dashes and
// reads the look-alikes O as 0 and I or L as 1.
func NormalizeSetupCode(s string) string {
	s = strings.ToUpper(s)
	var b strings.Builder
	for _, r := range s {
		switch r {
		case ' ', '-':
			continue
		case 'O':
			r = '0'
		case 'I', 'L':
			r = '1'
		}
		b.WriteRune(r)
	}
	return b.String()
}

// HashSetupCode binds a code to its clinic and user before hashing, so a
// hash is of no use for another account.
func HashSetupCode(tenantID, userID, code string) []byte {
	h := sha256.Sum256([]byte("user_invites.code:" + tenantID + ":" + userID + ":" + NormalizeSetupCode(code)))
	return h[:]
}

// sameHash compares two code hashes in constant time.
func sameHash(a, b []byte) bool { return subtle.ConstantTimeCompare(a, b) == 1 }

// MinPasswordRunes is the shortest password a staff member may choose.
const MinPasswordRunes = 12

// --- MemoryStore.

type memInvite struct {
	Invite
	usedAt *time.Time
}

func (s *MemoryStore) inviteList() *[]memInvite {
	if s.invites == nil {
		s.invites = &[]memInvite{}
	}
	return s.invites
}

var _ Admin = (*MemoryStore)(nil)

// SetDisabled implements Admin.
func (s *MemoryStore) SetDisabled(ctx context.Context, tenantID, userID string, at *time.Time) error {
	return s.update(tenantID, userID, func(u *User) error { u.DisabledAt = at; return nil })
}

// ResetSecondFactor implements Admin.
func (s *MemoryStore) ResetSecondFactor(ctx context.Context, tenantID, userID string) error {
	err := s.update(tenantID, userID, func(u *User) error { u.TOTPSecretEnc, u.MFAEnabled = nil, false; return nil })
	if err == nil {
		s.mu.Lock()
		s.lastSteps[scopedKey(tenantID, userID)] = 0
		s.mu.Unlock()
	}
	return err
}

// CompleteEnrollment implements Admin.
func (s *MemoryStore) CompleteEnrollment(ctx context.Context, tenantID, userID, passwordHash string, totpSealed []byte) error {
	if passwordHash == "" || len(totpSealed) == 0 {
		return ErrInvalidUser
	}
	return s.update(tenantID, userID, func(u *User) error {
		if u.DisabledAt != nil || u.MFAEnabled {
			return ErrNotEnrolling
		}
		u.PasswordHash, u.TOTPSecretEnc, u.MFAEnabled = passwordHash, append([]byte(nil), totpSealed...), true
		return nil
	})
}

func (s *MemoryStore) update(tenantID, userID string, f func(u *User) error) error {
	if !isCanonicalUUID(tenantID) || !isCanonicalUUID(userID) {
		return ErrInvalidID
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := scopedKey(tenantID, userID)
	u, ok := s.byID[key]
	if !ok {
		return ErrNotFound
	}
	if err := f(&u); err != nil {
		return err
	}
	s.byID[key] = u
	return nil
}

// AddInvite implements Admin.
func (s *MemoryStore) AddInvite(ctx context.Context, inv Invite) error {
	if !isCanonicalUUID(inv.ID) || !isCanonicalUUID(inv.TenantID) || !isCanonicalUUID(inv.UserID) || len(inv.CodeHash) != 32 {
		return ErrInvalidID
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.byID[scopedKey(inv.TenantID, inv.UserID)]; !ok {
		return ErrNotFound
	}
	list := s.inviteList()
	for i := range *list {
		x := &(*list)[i]
		if x.TenantID == inv.TenantID && x.UserID == inv.UserID && x.usedAt == nil {
			t := inv.CreatedAt
			x.usedAt = &t
		}
	}
	*list = append(*list, memInvite{Invite: inv})
	return nil
}

func (s *MemoryStore) findInvite(tenantID, userID string, hash []byte, at time.Time) *memInvite {
	list := s.inviteList()
	for i := range *list {
		x := &(*list)[i]
		if x.TenantID == tenantID && x.UserID == userID && x.usedAt == nil && at.Before(x.ExpiresAt) && sameHash(x.CodeHash, hash) {
			return x
		}
	}
	return nil
}

// CheckInvite implements Admin.
func (s *MemoryStore) CheckInvite(ctx context.Context, tenantID, userID string, hash []byte, at time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.findInvite(tenantID, userID, hash, at) != nil, nil
}

// UseInvite implements Admin.
func (s *MemoryStore) UseInvite(ctx context.Context, tenantID, userID string, hash []byte, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	x := s.findInvite(tenantID, userID, hash, at)
	if x == nil {
		return ErrInviteInvalid
	}
	x.usedAt = &at
	return nil
}

// OpenInvite implements Admin.
func (s *MemoryStore) OpenInvite(ctx context.Context, tenantID, userID string, at time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, x := range *s.inviteList() {
		if x.TenantID == tenantID && x.UserID == userID && x.usedAt == nil && at.Before(x.ExpiresAt) {
			return true, nil
		}
	}
	return false, nil
}

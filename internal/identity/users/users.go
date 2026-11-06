package users

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"newmill-platform/internal/authz"
)

var (
	ErrNotFound       = errors.New("users: not found")
	ErrDuplicateEmail = errors.New("users: duplicate email")
	ErrInvalidID      = errors.New("users: invalid id")
	ErrInvalidUser    = errors.New("users: invalid user")
)

type User struct {
	ID            string
	TenantID      string
	Email         string
	DisplayName   string
	Role          authz.Role
	PasswordHash  string `json:"-"`
	TOTPSecretEnc []byte `json:"-"`
	MFAEnabled    bool
	DisabledAt    *time.Time
	Synthetic     bool
}

func (u User) String() string {
	return fmt.Sprintf("User{ID:%s, TenantID:%s, Role:%s}", u.ID, u.TenantID, u.Role)
}

func (u User) GoString() string {
	return fmt.Sprintf("users.User{ID:%q, TenantID:%q, Role:%q}", u.ID, u.TenantID, u.Role)
}

func (u User) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", u.ID),
		slog.String("tenant_id", u.TenantID),
		slog.String("role", string(u.Role)),
	)
}

func NormalizeEmail(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

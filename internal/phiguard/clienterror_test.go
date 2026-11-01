package phiguard

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestClientOfUnknownErrorKeepsOnlyInternalCode(t *testing.T) {
	secretText := "SYNTH-connection-string-with-SYNTH-password"
	err := fmt.Errorf("SYNTH dial failed: %w", errors.New("password="+secretText))
	got := ClientOf(err)
	if got == nil {
		t.Fatal("ClientOf returned nil for a non-nil error")
	}
	if got.Code != ErrInternal {
		t.Errorf("ClientOf(...).Code = %q, want %q", got.Code, ErrInternal)
	}
	if got.Error() != string(ErrInternal) {
		t.Errorf("ClientOf(...).Error() = %q, want only the code", got.Error())
	}
	if strings.Contains(got.Error(), "SYNTH") {
		t.Error("client error leaked the wrapped error's text")
	}
}

func TestClientOfDirectClientError(t *testing.T) {
	got := ClientOf(&ClientError{Code: ErrNotFound})
	if got == nil {
		t.Fatal("ClientOf returned nil for a non-nil error")
	}
	if got.Code != ErrNotFound {
		t.Errorf("ClientOf(...).Code = %q, want %q", got.Code, ErrNotFound)
	}
	if got.Error() != string(ErrNotFound) {
		t.Errorf("ClientOf(...).Error() = %q, want %q", got.Error(), ErrNotFound)
	}
}

func TestClientOfKeepsCodeFromWrappedClientError(t *testing.T) {
	codes := []Code{ErrUnauthenticated, ErrForbidden, ErrNotFound, ErrInvalid, ErrInternal}
	for _, code := range codes {
		err := fmt.Errorf("SYNTH context: %w", &ClientError{Code: code})
		got := ClientOf(err)
		if got == nil {
			t.Fatal("ClientOf returned nil for a non-nil error")
		}
		if got.Code != code {
			t.Errorf("ClientOf(...).Code = %q, want %q", got.Code, code)
		}
		if got.Error() != string(code) {
			t.Errorf("ClientOf(...).Error() = %q, want %q", got.Error(), code)
		}
		if strings.Contains(got.Error(), "SYNTH") {
			t.Error("client error leaked the wrapped error's text")
		}
	}
}

func TestClientOfNil(t *testing.T) {
	if got := ClientOf(nil); got != nil {
		t.Errorf("ClientOf(nil) = %v, want nil", got)
	}
}

func TestClientErrorCodesAreDistinct(t *testing.T) {
	codes := []Code{ErrUnauthenticated, ErrForbidden, ErrNotFound, ErrInvalid, ErrInternal}
	seen := make(map[Code]bool, len(codes))
	for _, c := range codes {
		if seen[c] {
			t.Errorf("duplicate code %q", c)
		}
		seen[c] = true
	}
}

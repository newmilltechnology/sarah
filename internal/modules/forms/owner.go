package forms

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
)

var (
	ownerTypeRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,30}(\.[a-z][a-z0-9_]{0,30})?$`)
	ownerIDRE   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
)

// ValidOwner reports whether ownerType and ownerID have the shapes the
// documents module's owners use: a type such as "customer" or
// "property.unit", and an id of letters, digits, "_" and "-".
func ValidOwner(ownerType, ownerID string) bool {
	return ownerTypeRE.MatchString(ownerType) && ValidOwnerID(ownerID)
}

// ValidOwnerID reports whether id has the shape of an owner or document id.
func ValidOwnerID(id string) bool { return ownerIDRE.MatchString(id) }

// strictDecode reads exactly one JSON value into dst, refusing unknown
// fields and trailing data.
func strictDecode(b []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return ErrInvalid
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return ErrInvalid
	}
	return nil
}

// ParseAnswers reads Answers.Canonical's bytes back.
func ParseAnswers(b []byte) (Answers, error) {
	var a map[string]string
	if err := strictDecode(b, &a); err != nil || a == nil {
		return nil, ErrInvalid
	}
	return Answers(a), nil
}

// ParseMark reads Mark.Canonical's bytes back and checks the mark.
func ParseMark(b []byte) (Mark, error) {
	var m Mark
	if err := strictDecode(b, &m); err != nil {
		return Mark{}, ErrInvalid
	}
	return CheckMark(m)
}

// ParseDefinition reads a stored definition back and checks it.
func ParseDefinition(b []byte) (Definition, error) {
	var d Definition
	if err := strictDecode(b, &d); err != nil {
		return Definition{}, ErrInvalid
	}
	return CheckDefinition(d)
}

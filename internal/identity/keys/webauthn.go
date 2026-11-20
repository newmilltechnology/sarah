package keys

import (
	"errors"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"newmill-platform/internal/identity/users"
	"newmill-platform/internal/ids"
)

// RPDisplayName is the relying party name a key's own prompt may show.
const RPDisplayName = "Bedstone"

// RelyingParty is the module's configured relying party, built once by
// NewRelyingParty.
type RelyingParty struct {
	*webauthn.WebAuthn
	rpID string
}

// RPID returns the relying party id the party was built with.
func (rp *RelyingParty) RPID() string { return rp.rpID }

// NewRelyingParty builds the module's configuration once: the relying party
// id and origins given, display name "Bedstone", no attestation, a
// cross-platform key, no resident key, and user verification discouraged
// (no PIN, for now; Nicky, D5).
func NewRelyingParty(rpID string, origins []string) (*RelyingParty, error) {
	if rpID == "" || len(origins) == 0 {
		return nil, errors.New("keys: relying party id and origins are required")
	}
	w, err := webauthn.New(&webauthn.Config{
		RPID:                  rpID,
		RPDisplayName:         RPDisplayName,
		RPOrigins:             append([]string(nil), origins...),
		AttestationPreference: protocol.PreferNoAttestation,
		AuthenticatorSelection: protocol.AuthenticatorSelection{
			AuthenticatorAttachment: protocol.CrossPlatform,
			ResidentKey:             protocol.ResidentKeyRequirementDiscouraged,
			UserVerification:        protocol.VerificationDiscouraged,
		},
	})
	if err != nil {
		return nil, errors.New("keys: relying party configuration refused")
	}
	return &RelyingParty{WebAuthn: w, rpID: rpID}, nil
}

// WebAuthnUser wraps a user and their active keys as the module's User.
type WebAuthnUser struct {
	User users.User
	Keys []Key
}

var _ webauthn.User = WebAuthnUser{}

// WebAuthnID returns the 16 raw bytes of the user's uuid, or nil for an id
// that does not parse.
func (u WebAuthnUser) WebAuthnID() []byte {
	b, err := ids.ParseUUID(u.User.ID)
	if err != nil {
		return nil
	}
	return b[:]
}

// WebAuthnName returns the user's email.
func (u WebAuthnUser) WebAuthnName() string { return u.User.Email }

// WebAuthnDisplayName returns the user's display name.
func (u WebAuthnUser) WebAuthnDisplayName() string { return u.User.DisplayName }

// WebAuthnCredentials returns the user's active keys as the module's
// credentials, with the flags the module checks filled from the stored key.
func (u WebAuthnUser) WebAuthnCredentials() []webauthn.Credential {
	out := make([]webauthn.Credential, 0, len(u.Keys))
	for _, k := range u.Keys {
		out = append(out, Credential(k))
	}
	return out
}

// Credential turns a stored key into the module's credential.
func Credential(k Key) webauthn.Credential {
	return webauthn.Credential{
		ID:        append([]byte(nil), k.CredentialID...),
		PublicKey: append([]byte(nil), k.PublicKey...),
		Flags: webauthn.CredentialFlags{
			BackupEligible: k.BackupEligible,
			BackupState:    k.BackupState,
		},
		Authenticator: webauthn.Authenticator{
			AAGUID:    append([]byte(nil), k.AAGUID...),
			SignCount: k.SignCount,
		},
	}
}

// Descriptors returns the keys as the module's credential descriptors, for
// an allow list or an exclude list.
func Descriptors(list []Key) []protocol.CredentialDescriptor {
	creds := make(webauthn.Credentials, 0, len(list))
	for _, k := range list {
		creds = append(creds, Credential(k))
	}
	return creds.CredentialDescriptors()
}

// FindByCredentialID returns the key in list with that credential id.
func FindByCredentialID(list []Key, credentialID []byte) (Key, bool) {
	for _, k := range list {
		if string(k.CredentialID) == string(credentialID) {
			return k, true
		}
	}
	return Key{}, false
}

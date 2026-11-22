package portal

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"newmill-platform/internal/fieldcrypt"
	"newmill-platform/internal/ids"
)

// Submission is a client's answers to one version of a form, made through one
// link. Answers are stored sealed as one blob and never printed or logged.
// Clinical layer (plan v2): intake, moves there; wording left as is.
type Submission struct {
	ID          string
	TenantID    string
	LinkID      string
	ClientID    string
	FormID      string
	FormVersion int
	Answers     Answers `json:"-"`
	SubmittedAt time.Time
	Synthetic   bool
}

// String shows ids only.
func (s Submission) String() string {
	return fmt.Sprintf("Submission{ID:%s, TenantID:%s}", s.ID, s.TenantID)
}

// GoString shows ids only.
func (s Submission) GoString() string {
	return fmt.Sprintf("portal.Submission{ID:%q, TenantID:%q}", s.ID, s.TenantID)
}

// LogValue shows ids only.
func (s Submission) LogValue() slog.Value {
	return slog.GroupValue(slog.String("id", s.ID), slog.String("tenant_id", s.TenantID))
}

// CheckSubmission refuses a bad submission before it is stored and returns it
// with SubmittedAt in UTC whole microseconds. Its answers must already have
// passed Form.Validate; here they must only be present.
func CheckSubmission(s Submission) (Submission, error) {
	for _, id := range []string{s.ID, s.TenantID, s.LinkID, s.ClientID, s.FormID} {
		if !ids.IsUUID(id) {
			return Submission{}, ErrInvalid
		}
	}
	if s.FormVersion < 1 || s.FormVersion > MaxFormVersion || len(s.Answers) == 0 || s.SubmittedAt.IsZero() {
		return Submission{}, ErrInvalid
	}
	s.SubmittedAt = micro(s.SubmittedAt)
	return s, nil
}

// AnswersAAD binds sealed answers to their clinic, client and submission.
func AnswersAAD(tenantID, clientID, submissionID string) []byte {
	return []byte("portal_submissions.answers_enc:" + tenantID + ":" + clientID + ":" + submissionID)
}

// RequesterNameAAD binds a sealed requester name to its tenant and request.
func RequesterNameAAD(tenantID, requestID string) []byte {
	return []byte("portal_booking_requests.requester_name_enc:" + tenantID + ":" + requestID)
}

// RequesterContactAAD binds a sealed requester contact to its tenant and
// request.
func RequesterContactAAD(tenantID, requestID string) []byte {
	return []byte("portal_booking_requests.requester_contact_enc:" + tenantID + ":" + requestID)
}

var errSeal = errors.New("portal: sealing failed")

// SealAnswers seals a submission's answers as one blob with the field key.
// Clinical layer (plan v2): intake, moves there; wording left as is.
func SealAnswers(key []byte, s Submission) ([]byte, error) {
	plain, err := json.Marshal(map[string]string(s.Answers))
	if err != nil {
		return nil, errSeal
	}
	sealed, err := fieldcrypt.Seal(key, plain, AnswersAAD(s.TenantID, s.ClientID, s.ID))
	if err != nil {
		return nil, errSeal
	}
	return sealed, nil
}

// OpenAnswers opens answers sealed by SealAnswers for the same submission.
// Clinical layer (plan v2): intake, moves there; wording left as is.
func OpenAnswers(key, sealed []byte, tenantID, clientID, submissionID string) (Answers, error) {
	plain, err := fieldcrypt.Open(key, sealed, AnswersAAD(tenantID, clientID, submissionID))
	if err != nil {
		return nil, errSeal
	}
	var a map[string]string
	if err := json.Unmarshal(plain, &a); err != nil {
		return nil, errSeal
	}
	return Answers(a), nil
}

// SealRequester seals a request's name and contact with the field key.
func SealRequester(key []byte, b BookingRequest) (name, contact []byte, err error) {
	name, err = fieldcrypt.Seal(key, []byte(b.RequesterName), RequesterNameAAD(b.TenantID, b.ID))
	if err != nil {
		return nil, nil, errSeal
	}
	contact, err = fieldcrypt.Seal(key, []byte(b.RequesterContact), RequesterContactAAD(b.TenantID, b.ID))
	if err != nil {
		return nil, nil, errSeal
	}
	return name, contact, nil
}

// OpenRequester opens a name and contact sealed by SealRequester into b.
func OpenRequester(key, name, contact []byte, b *BookingRequest) error {
	n, err := fieldcrypt.Open(key, name, RequesterNameAAD(b.TenantID, b.ID))
	if err != nil {
		return errSeal
	}
	c, err := fieldcrypt.Open(key, contact, RequesterContactAAD(b.TenantID, b.ID))
	if err != nil {
		return errSeal
	}
	b.RequesterName, b.RequesterContact = string(n), string(c)
	return nil
}

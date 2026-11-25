package coreclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// The data and security-key calls. Each needs a signed-in session (past MFA,
// except the key MFA calls, which finish it). Types here mirror the server's
// wire forms; the window never imports server packages.

const (
	maxDataRequestBytes  = 131072
	maxDataResponseBytes = 4 << 20
)

// Staff is one of the clinic's enabled users.
type Staff struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
	Role        string `json:"role"`
}

// ClientSummary is one row of the client list.
type ClientSummary struct {
	ID            string `json:"id"`
	DisplayName   string `json:"display_name"`
	Status        string `json:"status"`
	LegalName     string `json:"legal_name"`
	PreferredName string `json:"preferred_name"`
	DateOfBirth   string `json:"date_of_birth"`
}

// FullName is the legal name, with the preferred name in brackets when it
// differs: what staff need to tell two clients apart.
func (c ClientSummary) FullName() string {
	name := c.LegalName
	if name == "" {
		name = c.DisplayName
	}
	if c.PreferredName != "" && c.PreferredName != name {
		name += " (" + c.PreferredName + ")"
	}
	return name
}

// Label is FullName with the date of birth: unique in practice even when
// two clients share a name.
func (c ClientSummary) Label() string {
	if c.DateOfBirth == "" {
		return c.FullName()
	}
	return c.FullName() + ", born " + c.DateOfBirth
}

// ClientRecord is a client's whole record. It is PHI: never log it.
type ClientRecord struct {
	ID                    string   `json:"id,omitempty"`
	LegalName             string   `json:"legal_name"`
	PreferredName         string   `json:"preferred_name"`
	Pronouns              string   `json:"pronouns"`
	DateOfBirth           string   `json:"date_of_birth"`
	Phone                 string   `json:"phone"`
	Email                 string   `json:"email"`
	AddressLine1          string   `json:"address_line1"`
	AddressLine2          string   `json:"address_line2"`
	City                  string   `json:"city"`
	Region                string   `json:"region"`
	PostalCode            string   `json:"postal_code"`
	ReminderChannels      []string `json:"reminder_channels"`
	AllowVoicemail        bool     `json:"allow_voicemail"`
	EmergencyName         string   `json:"emergency_name"`
	EmergencyRelationship string   `json:"emergency_relationship"`
	EmergencyPhone        string   `json:"emergency_phone"`
	Status                string   `json:"status,omitempty"`
	Synthetic             bool     `json:"synthetic"`
}

// Note is one clinical note. Body is clinical PHI: never log it.
type Note struct {
	ID           string    `json:"id"`
	AuthorUserID string    `json:"author_user_id"`
	Kind         string    `json:"kind"`
	AmendsNoteID string    `json:"amends_note_id,omitempty"`
	SessionDate  string    `json:"session_date"`
	Body         string    `json:"body"`
	CreatedAt    time.Time `json:"created_at"`
}

// Member is one care-team membership; Pending is true until its record is
// in the audit chain.
type Member struct {
	ID          string     `json:"id"`
	ClinicianID string     `json:"clinician_id"`
	ClientID    string     `json:"client_id"`
	StartedAt   time.Time  `json:"started_at"`
	EndedAt     *time.Time `json:"ended_at"`
	Pending     bool       `json:"pending"`
}

// Appointment is one appointment.
type Appointment struct {
	ID          string    `json:"id"`
	ClinicianID string    `json:"clinician_id"`
	ClientID    string    `json:"client_id"`
	TypeID      string    `json:"type_id"`
	Start       time.Time `json:"start"`
	End         time.Time `json:"end"`
	Status      string    `json:"status"`
}

// Busy is a block of a colleague's time a clinician may not see in full.
type Busy struct {
	ClinicianID string    `json:"clinician_id"`
	Start       time.Time `json:"start"`
	End         time.Time `json:"end"`
}

// Schedule is a range of the schedule.
type Schedule struct {
	Appointments []Appointment `json:"appointments"`
	Busy         []Busy        `json:"busy"`
}

// AppointmentType is one kind of appointment.
type AppointmentType struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Minutes int    `json:"minutes"`
}

// KeyInfo is one of the user's security keys: never its credential.
type KeyInfo struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
}

type idReply struct {
	ID string `json:"id"`
}

// call sends one request with the session token and decodes the answer into
// out when out is not nil. raw, when set, is sent as the body as it is.
func (c *Client) call(ctx context.Context, method, route string, in any, raw json.RawMessage, out any) error {
	if c.token == "" {
		return ErrNotSignedIn
	}
	var body []byte
	switch {
	case raw != nil:
		body = raw
	case in != nil:
		b, err := json.Marshal(in)
		if err != nil {
			return errors.New("coreclient: encode request")
		}
		body = b
	}
	if len(body) > maxDataRequestBytes {
		return errors.New("coreclient: request body too large")
	}
	resp, err := c.do(ctx, method, route, body, true)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxDataResponseBytes+1))
	if err != nil {
		return errors.New("coreclient: read response")
	}
	if len(data) > maxDataResponseBytes {
		return errors.New("coreclient: response body too large")
	}
	if !is2xx(resp.StatusCode) {
		return newAPIError(resp, data)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("coreclient: %s: invalid response", route)
	}
	return nil
}

// Staff lists the clinic's enabled staff.
func (c *Client) Staff(ctx context.Context) ([]Staff, error) {
	var out []Staff
	return out, c.call(ctx, http.MethodGet, "/v1/staff", nil, nil, &out)
}

// Clients lists the clients the user may see.
func (c *Client) Clients(ctx context.Context) ([]ClientSummary, error) {
	var out []ClientSummary
	return out, c.call(ctx, http.MethodGet, "/v1/customers", nil, nil, &out)
}

// GetClient reads one client's record.
func (c *Client) GetClient(ctx context.Context, id string) (ClientRecord, error) {
	var out ClientRecord
	return out, c.call(ctx, http.MethodGet, "/v1/customers/"+url.PathEscape(id), nil, nil, &out)
}

// CreateClient creates a client and returns its id.
func (c *Client) CreateClient(ctx context.Context, rec ClientRecord) (string, error) {
	rec.ID = ""
	var out idReply
	return out.ID, c.call(ctx, http.MethodPost, "/v1/customers", rec, nil, &out)
}

// UpdateClient saves a client's details.
func (c *Client) UpdateClient(ctx context.Context, rec ClientRecord) error {
	return c.call(ctx, http.MethodPost, "/v1/customers/"+url.PathEscape(rec.ID), rec, nil, nil)
}

// SetClientStatus moves a client to active, discharged or archived.
func (c *Client) SetClientStatus(ctx context.Context, id, status string) error {
	return c.call(ctx, http.MethodPost, "/v1/customers/"+url.PathEscape(id)+"/status", map[string]string{"status": status}, nil, nil)
}

// Notes lists a client's notes, oldest first.
func (c *Client) Notes(ctx context.Context, clientID string) ([]Note, error) {
	var out []Note
	return out, c.call(ctx, http.MethodGet, "/v1/customers/"+url.PathEscape(clientID)+"/notes", nil, nil, &out)
}

// WriteNote saves a note (kind "session", or "addendum" with amends) and
// returns its id. sessionDate is YYYY-MM-DD.
func (c *Client) WriteNote(ctx context.Context, clientID, kind, amends, sessionDate, body string) (string, error) {
	var out idReply
	return out.ID, c.call(ctx, http.MethodPost, "/v1/customers/"+url.PathEscape(clientID)+"/notes",
		map[string]string{"kind": kind, "amends_note_id": amends, "session_date": sessionDate, "body": body}, nil, &out)
}

// CareTeam lists a client's care team, pending members included.
func (c *Client) CareTeam(ctx context.Context, clientID string) ([]Member, error) {
	var out []Member
	return out, c.call(ctx, http.MethodGet, "/v1/customers/"+url.PathEscape(clientID)+"/care-team", nil, nil, &out)
}

// AddToCareTeam puts a clinician on a client's care team.
func (c *Client) AddToCareTeam(ctx context.Context, clientID, clinicianID string) (string, error) {
	var out idReply
	return out.ID, c.call(ctx, http.MethodPost, "/v1/customers/"+url.PathEscape(clientID)+"/care-team",
		map[string]string{"clinician_id": clinicianID}, nil, &out)
}

// EndCareTeam ends a membership.
func (c *Client) EndCareTeam(ctx context.Context, memberID string) error {
	return c.call(ctx, http.MethodPost, "/v1/care-team/end", map[string]string{"member_id": memberID}, nil, nil)
}

// PendingCareTeam lists care-team changes whose record is not yet in the
// audit chain.
func (c *Client) PendingCareTeam(ctx context.Context) ([]Member, error) {
	var out []Member
	return out, c.call(ctx, http.MethodGet, "/v1/care-team/pending", nil, nil, &out)
}

// ScheduleRange lists appointments overlapping [from, to), for one
// clinician or, with clinicianID "", the whole clinic.
func (c *Client) ScheduleRange(ctx context.Context, clinicianID string, from, to time.Time) (Schedule, error) {
	q := url.Values{}
	q.Set("from", from.UTC().Format(time.RFC3339))
	q.Set("to", to.UTC().Format(time.RFC3339))
	if clinicianID != "" {
		q.Set("clinician", clinicianID)
	}
	var out Schedule
	return out, c.call(ctx, http.MethodGet, "/v1/appointments?"+q.Encode(), nil, nil, &out)
}

// Book books an appointment.
func (c *Client) Book(ctx context.Context, clinicianID, clientID, typeID string, start, end time.Time) (Appointment, error) {
	var out Appointment
	return out, c.call(ctx, http.MethodPost, "/v1/appointments", map[string]any{
		"clinician_id": clinicianID, "client_id": clientID, "type_id": typeID, "start": start.UTC(), "end": end.UTC(),
	}, nil, &out)
}

// Move moves an appointment.
func (c *Client) Move(ctx context.Context, id string, start, end time.Time) (Appointment, error) {
	var out Appointment
	return out, c.call(ctx, http.MethodPost, "/v1/appointments/"+url.PathEscape(id)+"/move",
		map[string]any{"start": start.UTC(), "end": end.UTC()}, nil, &out)
}

// Cancel cancels an appointment.
func (c *Client) Cancel(ctx context.Context, id string) (Appointment, error) {
	var out Appointment
	return out, c.call(ctx, http.MethodPost, "/v1/appointments/"+url.PathEscape(id)+"/cancel", nil, nil, &out)
}

// MarkAttendance records whether the client came.
func (c *Client) MarkAttendance(ctx context.Context, id string, attended bool) (Appointment, error) {
	var out Appointment
	return out, c.call(ctx, http.MethodPost, "/v1/appointments/"+url.PathEscape(id)+"/attendance",
		map[string]bool{"attended": attended}, nil, &out)
}

// AppointmentTypes lists the clinic's appointment types.
func (c *Client) AppointmentTypes(ctx context.Context) ([]AppointmentType, error) {
	var out []AppointmentType
	return out, c.call(ctx, http.MethodGet, "/v1/appointment-types", nil, nil, &out)
}

// KeyMFABegin starts a security-key sign-in after the password step and
// returns the options to hand to the page's navigator.credentials.get.
func (c *Client) KeyMFABegin(ctx context.Context) (json.RawMessage, error) {
	var out json.RawMessage
	return out, c.call(ctx, http.MethodPost, "/v1/mfa/key/begin", nil, nil, &out)
}

// KeyMFAFinish sends the key's answer; on success the session has passed
// MFA.
func (c *Client) KeyMFAFinish(ctx context.Context, assertion json.RawMessage) error {
	return c.call(ctx, http.MethodPost, "/v1/mfa/key/finish", nil, assertion, nil)
}

// KeyRegisterBegin starts adding a key and returns the creation options.
func (c *Client) KeyRegisterBegin(ctx context.Context) (json.RawMessage, error) {
	var out json.RawMessage
	return out, c.call(ctx, http.MethodPost, "/v1/keys/register/begin", nil, nil, &out)
}

// KeyRegisterFinish saves the new key under name and returns its id.
func (c *Client) KeyRegisterFinish(ctx context.Context, name string, credential json.RawMessage) (string, error) {
	var out idReply
	return out.ID, c.call(ctx, http.MethodPost, "/v1/keys/register/finish",
		map[string]any{"name": name, "credential": credential}, nil, &out)
}

// Keys lists the user's keys.
func (c *Client) Keys(ctx context.Context) ([]KeyInfo, error) {
	var out []KeyInfo
	return out, c.call(ctx, http.MethodGet, "/v1/keys", nil, nil, &out)
}

// RemoveKey removes one of the user's keys.
func (c *Client) RemoveKey(ctx context.Context, id string) error {
	return c.call(ctx, http.MethodPost, "/v1/keys/remove", map[string]string{"id": id}, nil, nil)
}

// BackupResult is the outcome of one backup run.
type BackupResult struct {
	At   time.Time `json:"at"`
	File string    `json:"file"`
	OK   bool      `json:"ok"`
}

// BackupStatus is the admin's view of backups: no key, no connection.
type BackupStatus struct {
	Dir       string        `json:"dir"`
	IsDefault bool          `json:"is_default"`
	Last      *BackupResult `json:"last"`
	Copies    []string      `json:"copies"`
}

// Backup reports the backup folder, the last run and the copies (admin).
func (c *Client) Backup(ctx context.Context) (BackupStatus, error) {
	var out BackupStatus
	return out, c.call(ctx, http.MethodGet, "/v1/admin/backup", nil, nil, &out)
}

// BackupNow makes a copy now (admin).
func (c *Client) BackupNow(ctx context.Context) (BackupStatus, error) {
	var out BackupStatus
	return out, c.call(ctx, http.MethodPost, "/v1/admin/backup/now", nil, nil, &out)
}

// SetBackupFolder chooses where copies go (admin).
func (c *Client) SetBackupFolder(ctx context.Context, dir string) (BackupStatus, error) {
	var out BackupStatus
	return out, c.call(ctx, http.MethodPost, "/v1/admin/backup/folder", map[string]string{"dir": dir}, nil, &out)
}

// --- staff sign-up and staff management.

// EnrollStart is the answer to a setup code: the new authenticator secret,
// as text and as the link a QR code carries. The secret is shown once.
type EnrollStart struct {
	Ticket     string `json:"ticket"`
	OTPAuthURI string `json:"otpauth_uri"`
	Secret     string `json:"secret"`
}

// StartEnrollment trades a setup code for a new authenticator secret. It
// needs no session.
func (c *Client) StartEnrollment(ctx context.Context, tenantID, email, setupCode string) (EnrollStart, error) {
	var out EnrollStart
	return out, c.callOpen(ctx, http.MethodPost, "/v1/enroll/start",
		map[string]string{"tenant_id": tenantID, "email": email, "setup_code": setupCode}, &out)
}

// FinishEnrollment confirms the secret with one code and sets the password.
func (c *Client) FinishEnrollment(ctx context.Context, ticket, code, password string) error {
	return c.callOpen(ctx, http.MethodPost, "/v1/enroll/finish",
		map[string]string{"ticket": ticket, "code": code, "password": password}, nil)
}

// callOpen is call without a session token.
func (c *Client) callOpen(ctx context.Context, method, route string, in, out any) error {
	b, err := json.Marshal(in)
	if err != nil {
		return errors.New("coreclient: encode request")
	}
	resp, err := c.do(ctx, method, route, b, false)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxDataResponseBytes+1))
	if err != nil || len(data) > maxDataResponseBytes {
		return errors.New("coreclient: read response")
	}
	if !is2xx(resp.StatusCode) {
		return newAPIError(resp, data)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("coreclient: %s: invalid response", route)
	}
	return nil
}

// StaffMember is one staff member as an admin sees them.
type StaffMember struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
	Email       string `json:"email"`
	Role        string `json:"role"`
	Status      string `json:"status"`
	Keys        int    `json:"keys"`
}

// SetupCode is a one-time setup code, shown once.
type SetupCode struct {
	ID        string    `json:"id"`
	SetupCode string    `json:"setup_code"`
	ExpiresAt time.Time `json:"expires_at"`
}

// StaffList lists the clinic's staff (admin).
func (c *Client) StaffList(ctx context.Context) ([]StaffMember, error) {
	var out []StaffMember
	return out, c.call(ctx, http.MethodGet, "/v1/admin/staff", nil, nil, &out)
}

// AddStaff adds a staff member and returns their setup code (admin).
func (c *Client) AddStaff(ctx context.Context, name, email, role string) (SetupCode, error) {
	var out SetupCode
	return out, c.call(ctx, http.MethodPost, "/v1/admin/staff", map[string]string{"display_name": name, "email": email, "role": role}, nil, &out)
}

// StaffAction runs disable, enable, reset or invite on a staff member
// (admin). reset and invite return a new setup code.
func (c *Client) StaffAction(ctx context.Context, id, action string) (*SetupCode, error) {
	var out SetupCode
	route := "/v1/admin/staff/" + url.PathEscape(id) + "/" + url.PathEscape(action)
	if action == "reset" || action == "invite" {
		return &out, c.call(ctx, http.MethodPost, route, nil, nil, &out)
	}
	return nil, c.call(ctx, http.MethodPost, route, nil, nil, nil)
}

// SetSwitch moves one of the clinic's security switches (admin).
func (c *Client) SetSwitch(ctx context.Context, name, level string) error {
	return c.call(ctx, http.MethodPost, "/v1/admin/switches", map[string]string{"switch": name, "level": level}, nil, nil)
}

// SwitchState is the clinic's switches as the Settings page needs them.
type SwitchState struct {
	HIPAACovered bool              `json:"hipaa_covered"`
	Switches     map[string]string `json:"switches"`
	Locked       []string          `json:"locked"`
}

// SwitchSettings reads the switches with their locks (admin).
func (c *Client) SwitchSettings(ctx context.Context) (SwitchState, error) {
	var out SwitchState
	return out, c.call(ctx, http.MethodGet, "/v1/admin/switches", nil, nil, &out)
}

// ModuleSetting is one setting a module declared, with the clinic's value.
type ModuleSetting struct {
	Key     string   `json:"key"`
	Module  string   `json:"module"`
	Label   string   `json:"label"`
	Help    string   `json:"help"`
	Kind    string   `json:"kind"`
	Value   string   `json:"value"`
	Default string   `json:"default"`
	Choices []string `json:"choices"`
	Min     int      `json:"min"`
	Max     int      `json:"max"`
	Locked  bool     `json:"locked"`
}

// ModuleSettings lists every module setting (admin).
func (c *Client) ModuleSettings(ctx context.Context) ([]ModuleSetting, error) {
	var out []ModuleSetting
	return out, c.call(ctx, http.MethodGet, "/v1/admin/settings", nil, nil, &out)
}

// SetModuleSetting changes one module setting (admin).
func (c *Client) SetModuleSetting(ctx context.Context, key, value string) error {
	return c.call(ctx, http.MethodPost, "/v1/admin/settings", map[string]string{"key": key, "value": value}, nil, nil)
}

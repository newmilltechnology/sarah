// Package custhttp is the customer record's staff API: customers only, for a
// caller who has passed MFA. It moved out of the core server (plan v2 step 2,
// 2026-11-22) so a build without the customer record has none of it; notes
// and the care team are the clinical module's (clinicalhttp). The service
// decides who may do what and audits it; these handlers only turn HTTP into
// calls and errors into codes.
package custhttp

import (
	"net/http"
	"time"

	"newmill-platform/internal/apihttp"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/customers"
	"newmill-platform/internal/modules/customers/custapi"
	"newmill-platform/internal/modules/customers/custsvc"
	"newmill-platform/internal/phiguard"
)

// Deps are the services behind the routes.
type Deps struct {
	Customers *custsvc.Service
}

type handlers struct{ d Deps }

// Routes are the customer record's routes; none when the service is not set.
func Routes(d Deps) []apihttp.Route {
	h := &handlers{d: d}
	var out []apihttp.Route
	if d.Customers != nil {
		out = append(out,
			apihttp.Route{Pattern: "GET /v1/customers", Handler: h.handleCustomersList},
			apihttp.Route{Pattern: "POST /v1/customers", Handler: h.handleCustomerCreate},
			apihttp.Route{Pattern: "GET /v1/customers/{id}", Handler: h.handleCustomerGet},
			apihttp.Route{Pattern: "POST /v1/customers/{id}", Handler: h.handleCustomerUpdate},
			apihttp.Route{Pattern: "POST /v1/customers/{id}/status", Handler: h.handleCustomerStatus})
	}
	return out
}

// writeErr turns the service's error into a status and a code.
func writeErr(w http.ResponseWriter, err error) {
	apihttp.WriteServiceError(w, err)
}

// --- customers.

type summaryJSON struct {
	ID            string `json:"id"`
	DisplayName   string `json:"display_name"`
	Status        string `json:"status"`
	LegalName     string `json:"legal_name"`
	PreferredName string `json:"preferred_name"`
	DateOfBirth   string `json:"date_of_birth"`
}

// CustomerJSON is the wire form of a customer record.
type CustomerJSON struct {
	ID                    string   `json:"id,omitempty"`
	LegalName             string   `json:"legal_name"`
	GivenName             string   `json:"given_name"`
	MiddleName            string   `json:"middle_name"`
	FamilyName            string   `json:"family_name"`
	Suffix                string   `json:"suffix"`
	PreferredName         string   `json:"preferred_name"`
	Pronouns              string   `json:"pronouns"`
	DateOfBirth           string   `json:"date_of_birth"` // YYYY-MM-DD or ""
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

const dateLayout = "2006-01-02"

func customerToJSON(c customers.Customer) CustomerJSON {
	out := CustomerJSON{
		ID: c.ID, LegalName: c.LegalName, GivenName: c.GivenName, MiddleName: c.MiddleName,
		FamilyName: c.FamilyName, Suffix: c.Suffix, PreferredName: c.PreferredName, Pronouns: c.Pronouns,
		Phone: c.Phone, Email: c.Email, AddressLine1: c.AddressLine1, AddressLine2: c.AddressLine2,
		City: c.City, Region: c.Region, PostalCode: c.PostalCode,
		AllowVoicemail: c.ContactPrefs.AllowVoicemail, EmergencyName: c.EmergencyContact.Name,
		EmergencyRelationship: c.EmergencyContact.Relationship, EmergencyPhone: c.EmergencyContact.Phone,
		Status: string(c.Status), Synthetic: c.Synthetic, ReminderChannels: []string{},
	}
	if !c.DateOfBirth.IsZero() {
		out.DateOfBirth = c.DateOfBirth.Format(dateLayout)
	}
	for _, ch := range c.ContactPrefs.Channels {
		out.ReminderChannels = append(out.ReminderChannels, string(ch))
	}
	return out
}

func customerFromJSON(in CustomerJSON) (customers.Customer, bool) {
	c := customers.Customer{
		ID: in.ID, LegalName: in.LegalName, GivenName: in.GivenName, MiddleName: in.MiddleName,
		FamilyName: in.FamilyName, Suffix: in.Suffix, PreferredName: in.PreferredName, Pronouns: in.Pronouns,
		Phone: in.Phone, Email: in.Email, AddressLine1: in.AddressLine1, AddressLine2: in.AddressLine2,
		City: in.City, Region: in.Region, PostalCode: in.PostalCode,
		ContactPrefs: customers.ContactPrefs{AllowVoicemail: in.AllowVoicemail},
		EmergencyContact: customers.EmergencyContact{
			Name: in.EmergencyName, Relationship: in.EmergencyRelationship, Phone: in.EmergencyPhone,
		},
		// Synthetic data only, whatever the request says (Synthetic-Data
		// Rule v1).
		Synthetic: true,
	}
	if in.DateOfBirth != "" {
		dob, err := time.Parse(dateLayout, in.DateOfBirth)
		if err != nil {
			return customers.Customer{}, false
		}
		c.DateOfBirth = dob
	}
	for _, ch := range in.ReminderChannels {
		switch custapi.Channel(ch) {
		case custapi.ChannelEmail, custapi.ChannelSMS:
			c.ContactPrefs.Channels = append(c.ContactPrefs.Channels, custapi.Channel(ch))
		default:
			return customers.Customer{}, false
		}
	}
	return c, true
}

func (h *handlers) handleCustomersList(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	list, err := h.d.Customers.ListSummaries(r.Context(), a.TenantID, a)
	if err != nil {
		writeErr(w, err)
		return
	}
	out := make([]summaryJSON, 0, len(list))
	for _, c := range list {
		row := summaryJSON{ID: c.ID, DisplayName: c.DisplayName, Status: string(c.Status), LegalName: c.LegalName, PreferredName: c.PreferredName}
		if !c.DateOfBirth.IsZero() {
			row.DateOfBirth = c.DateOfBirth.Format(dateLayout)
		}
		out = append(out, row)
	}
	apihttp.WriteJSON(w, http.StatusOK, out)
}

func (h *handlers) handleCustomerGet(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	c, err := h.d.Customers.GetCustomer(r.Context(), a.TenantID, a, id)
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, customerToJSON(c))
}

func (h *handlers) handleCustomerCreate(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	var body CustomerJSON
	if !apihttp.DecodeJSON(w, r, &body, apihttp.DefaultBodyBytes) {
		apihttp.WriteError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	body.ID = ""
	c, ok := customerFromJSON(body)
	if !ok {
		apihttp.WriteError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	id, err := h.d.Customers.CreateCustomer(r.Context(), a.TenantID, a, c)
	if err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteJSON(w, http.StatusCreated, apihttp.IDResponse{ID: id})
}

func (h *handlers) handleCustomerUpdate(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var body CustomerJSON
	if !apihttp.DecodeJSON(w, r, &body, apihttp.DefaultBodyBytes) {
		apihttp.WriteError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	body.ID = id
	c, ok := customerFromJSON(body)
	if !ok {
		apihttp.WriteError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	if err := h.d.Customers.UpdateDetails(r.Context(), a.TenantID, a, c); err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteNoContent(w)
}

type statusBody struct {
	Status string `json:"status"`
}

func (h *handlers) handleCustomerStatus(w http.ResponseWriter, r *http.Request, a authz.Actor) {
	id, ok := apihttp.PathID(w, r)
	if !ok {
		return
	}
	var body statusBody
	if !apihttp.DecodeJSON(w, r, &body, apihttp.DefaultBodyBytes) {
		apihttp.WriteError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	to := customers.Status(body.Status)
	switch to {
	case customers.StatusActive, customers.StatusInactive, customers.StatusArchived:
	default:
		apihttp.WriteError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	if err := h.d.Customers.SetStatus(r.Context(), a.TenantID, a, id, to); err != nil {
		writeErr(w, err)
		return
	}
	apihttp.WriteNoContent(w)
}

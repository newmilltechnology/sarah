package customers

import (
	"errors"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/modules/customers/custapi"
)

const (
	synthID       = "3f2504e0-4f89-41d3-9a0c-0305e82c3301"
	synthTenantID = "9c5a9f3e-1b3d-4c8e-9a7b-2f6d1e0a4b5c"
)

// validClient returns a record that passes Validate. Every invented value it
// holds starts with SYNTH, per the Synthetic-Data Rule v1, and the record
// carries Synthetic = true.
func validClient() Customer {
	archivedAt := time.Date(2026, time.November, 2, 0, 0, 0, 0, time.UTC)
	return Customer{
		ID:            synthID,
		TenantID:      synthTenantID,
		LegalName:     "Amara SYNTH-Alder",
		PreferredName: "Amara SYNTH-A",
		Pronouns:      "she/her",
		DateOfBirth:   time.Date(1985, time.March, 7, 0, 0, 0, 0, time.UTC),
		Phone:         "+1-555-555-0111",
		Email:         "amara.synth-alder@example.test",
		AddressLine1:  "12 SYNTH Beacon Street",
		AddressLine2:  "Apt SYNTH 3",
		City:          "SYNTH City",
		Region:        "SYNTH",
		PostalCode:    "00000",
		ContactPrefs: ContactPrefs{
			Channels:       []custapi.Channel{custapi.ChannelEmail, custapi.ChannelSMS},
			AllowVoicemail: true,
		},
		EmergencyContact: EmergencyContact{
			Name:         "Bede SYNTH-Birch",
			Relationship: "brother",
			Phone:        "+1-555-555-0122",
		},
		Status:     StatusActive,
		CreatedAt:  time.Date(2026, time.January, 12, 0, 0, 0, 0, time.UTC),
		UpdatedAt:  time.Date(2026, time.October, 30, 0, 0, 0, 0, time.UTC),
		ArchivedAt: &archivedAt,
		Synthetic:  true,
	}
}

func TestValidClientPasses(t *testing.T) {
	if err := Validate(validClient()); err != nil {
		t.Errorf("Validate(a well formed record) = %v, want nil", err)
	}
}

func TestValidateUUIDFields(t *testing.T) {
	valid := []string{
		synthID,
		"00000000-0000-0000-0000-000000000000",
		"3F2504E0-4F89-41D3-9A0C-0305E82C3301",
	}
	invalid := []string{
		"",
		"SYNTH-NOT-A-UUID",
		"3f2504e0-4f89-41d3-9a0c-0305e82c330",
		"3f2504e0-4f89-41d3-9a0c-0305e82c33011",
		"3f2504e04f8941d39a0c0305e82c3301",
		"{3f2504e0-4f89-41d3-9a0c-0305e82c3301}",
		"urn:uuid:3f2504e0-4f89-41d3-9a0c-0305e82c3301",
		"3f2504e0_4f89_41d3_9a0c_0305e82c3301",
		"3f2504e0-4f89-41d3-9a0c-0305e82g3301",
		"3f2504e0-4f89-41d3-9a0c0305e82c3301",
	}
	for _, s := range valid {
		if !isUUID(s) {
			t.Errorf("isUUID(%q) = false, want true", s)
		}
	}
	for _, s := range invalid {
		if isUUID(s) {
			t.Errorf("isUUID(%q) = true, want false", s)
		}
	}
	for _, s := range invalid {
		c := validClient()
		c.ID = s
		if err := Validate(c); !errors.Is(err, ErrInvalidCustomer) {
			t.Errorf("Validate with field id %q = %v, want ErrInvalidCustomer", s, err)
		}
		c = validClient()
		c.TenantID = s
		if err := Validate(c); !errors.Is(err, ErrInvalidCustomer) {
			t.Errorf("Validate with field tenant_id %q = %v, want ErrInvalidCustomer", s, err)
		}
	}
	for _, s := range valid {
		c := validClient()
		c.ID = s
		c.TenantID = s
		if err := Validate(c); err != nil {
			t.Errorf("Validate with field id and tenant_id %q = %v, want nil", s, err)
		}
	}
}

func TestValidateRefusesEmptyLegalName(t *testing.T) {
	c := validClient()
	c.LegalName = ""
	err := Validate(c)
	if !errors.Is(err, ErrInvalidCustomer) {
		t.Fatalf("Validate with an empty legal_name = %v, want ErrInvalidCustomer", err)
	}
	if !strings.Contains(err.Error(), "legal_name") {
		t.Errorf("Validate with an empty legal_name = %q, want it to name field legal_name", err.Error())
	}
}

func TestValidateEmail(t *testing.T) {
	ok := []string{"", "amara@example.test", "a@b"}
	bad := []string{"amara.example.test", "amara@example@test", "@amara@example.test"}
	for _, e := range ok {
		c := validClient()
		c.Email = e
		if err := Validate(c); err != nil {
			t.Errorf("Validate with email set to %q = %v, want nil", e, err)
		}
	}
	for _, e := range bad {
		c := validClient()
		c.Email = e
		err := Validate(c)
		if !errors.Is(err, ErrInvalidCustomer) {
			t.Errorf("Validate with email set to %q = %v, want ErrInvalidCustomer", e, err)
			continue
		}
		if !strings.Contains(err.Error(), "email") {
			t.Errorf("Validate with email set to %q = %q, want it to name field email", e, err.Error())
		}
		if strings.Contains(err.Error(), e) {
			t.Errorf("Validate with email set to %q leaked the value into %q", e, err.Error())
		}
	}
}

func TestValidateRefusesSyntheticFalse(t *testing.T) {
	c := validClient()
	c.Synthetic = false
	err := Validate(c)
	if !errors.Is(err, ErrInvalidCustomer) {
		t.Fatalf("Validate with synthetic false = %v, want ErrInvalidCustomer", err)
	}
	if !strings.Contains(err.Error(), "synthetic") {
		t.Errorf("Validate with synthetic false = %q, want it to name field synthetic", err.Error())
	}
}

// TestValidateErrorsCarryNoValues checks the PHI rule: a validation error names
// the field and never repeats a value, so an invented SYNTH value cannot ride
// into a log or a client error.
func TestValidateErrorsCarryNoValues(t *testing.T) {
	badID := "SYNTH-NOT-A-UUID"
	badEmail := "SYNTH.TWO.ATS@example.test@"
	cases := []struct {
		name  string
		value string
		bad   func(c *Customer)
	}{
		{"id", badID, func(c *Customer) { c.ID = badID }},
		{"tenant_id", badID, func(c *Customer) { c.TenantID = badID }},
		{"legal_name", "SYNTH-EMPTY", func(c *Customer) { c.LegalName = "" }},
		{"email", badEmail, func(c *Customer) { c.Email = badEmail }},
		{"synthetic", "SYNTH-FALSE", func(c *Customer) { c.Synthetic = false }},
	}
	for _, tc := range cases {
		c := validClient()
		tc.bad(&c)
		err := Validate(c)
		if !errors.Is(err, ErrInvalidCustomer) {
			t.Errorf("%s: Validate = %v, want ErrInvalidCustomer", tc.name, err)
			continue
		}
		msg := err.Error()
		if !strings.Contains(msg, tc.name) {
			t.Errorf("%s: error %q does not name the field", tc.name, msg)
		}
		values := []string{
			c.ID, c.TenantID, c.LegalName, c.PreferredName, c.Pronouns,
			c.Phone, c.Email, c.AddressLine1, c.AddressLine2, c.City, c.Region,
			c.PostalCode, c.EmergencyContact.Name, c.EmergencyContact.Relationship,
			c.EmergencyContact.Phone, string(c.Status), tc.value,
		}
		for _, v := range values {
			if v == "" || v == string(StatusActive) {
				continue
			}
			if strings.Contains(msg, v) {
				t.Errorf("%s: error %q carries the value %q", tc.name, msg, v)
			}
		}
	}
}

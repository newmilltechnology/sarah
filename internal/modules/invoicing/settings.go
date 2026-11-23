package invoicing

import "newmill-platform/internal/settings"

// The keys of the invoicing settings. The core stores, locks and audits the
// values; this module declares and reads them. There is no on/off switch: a
// build that carries the module has it.
const (
	KeyInvoicePrefix   = "invoicing.invoice_prefix"
	KeyQuotePrefix     = "invoicing.quote_prefix"
	KeyDueDays         = "invoicing.due_days"
	KeyQuoteValidDays  = "invoicing.quote_valid_days"
	KeyBusinessName    = "invoicing.business_name"
	KeyBusinessAddress = "invoicing.business_address"
	KeyPaper           = "invoicing.paper"
)

// The paper sizes of the PDF.
const (
	PaperLetter = "letter"
	PaperA4     = "a4"
)

// MaxPrefix is the longest number prefix.
const MaxPrefix = 12

// Settings declares the invoicing settings, in a fixed order.
func Settings() []settings.Def {
	return []settings.Def{
		{Key: KeyInvoicePrefix, Label: "Invoice number prefix", Help: "Put before every invoice number, such as INV-. Letters, digits and - only, up to 12.",
			Kind: settings.Text, Default: "INV-"},
		{Key: KeyQuotePrefix, Label: "Quote number prefix", Help: "Put before every quote number, such as Q-. Letters, digits and - only, up to 12.",
			Kind: settings.Text, Default: "Q-"},
		{Key: KeyDueDays, Label: "Days until an invoice is due", Help: "Used when an invoice is issued without its own due date. 0 means due on issue.",
			Kind: settings.Int, Default: "30", Min: 0, Max: 365},
		{Key: KeyQuoteValidDays, Label: "Days a quote stays open", Help: "Used when a quote is sent without its own expiry date.",
			Kind: settings.Int, Default: "30", Min: 1, Max: 365},
		{Key: KeyBusinessName, Label: "Business name on quotes and invoices", Help: "Printed at the top of every PDF.",
			Kind: settings.Text, Default: ""},
		{Key: KeyBusinessAddress, Label: "Business address on quotes and invoices", Help: "Printed under the name. Separate lines with a | sign.",
			Kind: settings.Text, Default: ""},
		{Key: KeyPaper, Label: "Paper size of the PDF", Kind: settings.Choice, Default: PaperLetter, Choices: []string{PaperLetter, PaperA4}},
	}
}

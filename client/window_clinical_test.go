//go:build !assembly || m_clinical

package main

import (
	"net/http"
	"strings"
	"testing"
)

// With the clinical part the page shows both of its sections.
func TestChartWithClinicalPart(t *testing.T) {
	h, _ := signedIn(t, "clinician")
	body := send(h, http.MethodGet, "/clients/"+fakeClient, nil).Body.String()
	if !strings.Contains(body, "Session notes") || !strings.Contains(body, "Care team") {
		t.Fatal("the clinical part's sections are missing")
	}
	if chartBodyLimit("/clients/"+fakeClient+"/notes") != noteBodyLimit || chartBodyLimit("/clients/x") != 0 || chartBodyLimit("/other/x/notes") != 0 {
		t.Fatal("chart body limits")
	}
}

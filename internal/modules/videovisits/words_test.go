package videovisits

import "testing"

func TestWordsValid(t *testing.T) {
	for _, w := range []Words{NeutralWords, {Host: "clinician"}, {Host: "property manager"}} {
		if !w.Valid() {
			t.Errorf("%q should be valid", w.Host)
		}
	}
	for _, h := range []string{"", "Host", " host", "host<script>", "a-very-long-word-that-goes-on-and-on"} {
		if (Words{Host: h}).Valid() {
			t.Errorf("%q should be refused", h)
		}
	}
}

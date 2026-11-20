package x12

import (
	"strings"
	"testing"
	"time"
)

func env() Envelope {
	return Envelope{
		Separators: DefaultSeparators, SenderQualifier: "ZZ", SenderID: "SYNTHSEND",
		ReceiverQualifier: "ZZ", ReceiverID: "SYNTHRECV", AppSenderCode: "SYNTHSEND",
		AppReceiverCode: "SYNTHRECV", FunctionalID: "HC", Version: "005010X222A1",
		InterchangeControl: 42, GroupControl: 7, At: time.Date(2026, 11, 20, 9, 30, 0, 0, time.UTC),
	}
}

func build(t *testing.T, e Envelope, sets int) []byte {
	t.Helper()
	w, err := NewWriter(e)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < sets; i++ {
		w.Begin("837", i+1)
		w.Seg("BHT", "0019", "00", "SYNTH", "20261120", "0930", "CH")
		w.Seg("NM1", "41", "2", "SYNTH SUBMITTER", "", "", "", "", "46", "SYNTH1")
		w.End()
	}
	out, err := w.Finish()
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestWriteAndParseRoundTrip(t *testing.T) {
	out := build(t, env(), 2)
	s := string(out)
	if !strings.HasPrefix(s, "ISA*00*          *00*          *ZZ*SYNTHSEND      *ZZ*SYNTHRECV      *261120*0930*^*00501*000000042*0*T*:~") {
		t.Fatalf("ISA = %q", s[:120])
	}
	if !strings.Contains(s, "SE*4*0001~") || !strings.Contains(s, "SE*4*0002~") ||
		!strings.HasSuffix(s, "GE*2*7~IEA*1*000000042~") {
		t.Fatalf("trailers wrong: %q", s)
	}
	if len(strings.SplitN(s, "~", 2)[0])+1 != 106 {
		t.Fatal("ISA is not 106 characters")
	}
	ic, err := Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(ic.Groups) != 1 || len(ic.Groups[0].Sets) != 2 || ic.Groups[0].Version() != "005010X222A1" {
		t.Fatalf("parsed shape wrong")
	}
	if got := ic.Groups[0].Sets[1].Body[1].El(3); got != "SYNTH SUBMITTER" {
		t.Fatalf("element = %q", got)
	}
	if ic.UsageProduction() {
		t.Fatal("test usage read as production")
	}
}

func TestCustomSeparatorsAndLineBreaks(t *testing.T) {
	e := env()
	e.Separators = Separators{Element: '|', Component: '>', Repetition: '!', Segment: '\n'}
	out := build(t, e, 1)
	if !strings.Contains(string(out), "SE|4|0001\n") {
		t.Fatalf("%q", out)
	}
	ic, err := Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	if ic.Separators != e.Separators {
		t.Fatalf("separators = %+v", ic.Separators)
	}
	e = env()
	e.LineBreak = true
	if _, err := Parse(build(t, e, 3)); err != nil {
		t.Fatal(err)
	}
}

func TestWriterRefusesSeparatorInContent(t *testing.T) {
	w, err := NewWriter(env())
	if err != nil {
		t.Fatal(err)
	}
	w.Begin("837", 1)
	w.Seg("NM1", "41", "2", "SYNTH*BAD")
	w.End()
	_, err = w.Finish()
	if CodeOf(err) != CodeContent {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "SYNTH") {
		t.Fatal("error carries content")
	}
	w, _ = NewWriter(env())
	w.Begin("837", 1)
	w.Seg("SV1", w.Comp("HC", "908:37"))
	w.End()
	if _, err := w.Finish(); CodeOf(err) != CodeContent {
		t.Fatalf("component separator in a component: %v", err)
	}
}

func TestWriterEnvelopeErrors(t *testing.T) {
	bad := []func(*Envelope){
		func(e *Envelope) { e.InterchangeControl = 0 },
		func(e *Envelope) { e.GroupControl = 1_000_000_000 },
		func(e *Envelope) { e.SenderID = strings.Repeat("S", 16) },
		func(e *Envelope) { e.At = time.Time{} },
		func(e *Envelope) { e.Separators.Component = '*' },
		func(e *Envelope) { e.Separators.Segment = 'A' },
	}
	for i, f := range bad {
		e := env()
		f(&e)
		if _, err := NewWriter(e); err == nil {
			t.Errorf("case %d: no error", i)
		}
	}
	w, _ := NewWriter(env())
	if _, err := w.Finish(); CodeOf(err) != CodeEnvelope {
		t.Errorf("no sets: %v", err)
	}
	w, _ = NewWriter(env())
	w.Seg("BHT", "x")
	if _, err := w.Finish(); CodeOf(err) != CodeEnvelope {
		t.Errorf("segment outside a set: %v", err)
	}
	w, _ = NewWriter(env())
	w.Begin("837", 1)
	if _, err := w.Finish(); CodeOf(err) != CodeEnvelope {
		t.Errorf("open set: %v", err)
	}
}

func TestParseRejectsMalformedEnvelopes(t *testing.T) {
	good := string(build(t, env(), 2))
	cases := map[string]struct {
		in   string
		code Code
	}{
		"empty":            {"", CodeEnvelope},
		"not isa":          {"GS*HC~", CodeEnvelope},
		"short isa":        {good[:80], CodeEnvelope},
		"se count":         {strings.Replace(good, "SE*4*0001", "SE*5*0001", 1), CodeCount},
		"se control":       {strings.Replace(good, "SE*4*0001", "SE*4*0009", 1), CodeControlNumber},
		"ge count":         {strings.Replace(good, "GE*2*7", "GE*3*7", 1), CodeCount},
		"ge control":       {strings.Replace(good, "GE*2*7", "GE*2*8", 1), CodeControlNumber},
		"iea count":        {strings.Replace(good, "IEA*1*", "IEA*2*", 1), CodeCount},
		"iea control":      {strings.Replace(good, "IEA*1*000000042", "IEA*1*000000043", 1), CodeControlNumber},
		"no iea":           {strings.TrimSuffix(good, "IEA*1*000000042~"), CodeEnvelope},
		"trailing segment": {good + "NM1*X~", CodeEnvelope},
		"no se":            {strings.Replace(good, "SE*4*0002~", "", 1), CodeEnvelope},
		"bad segment id":   {strings.Replace(good, "BHT*", "b!*", 1), CodeSyntax},
		"empty group":      {strings.Replace(good, good[strings.Index(good, "ST*"):strings.Index(good, "GE*")], "", 1), CodeEnvelope},
		"bad version":      {strings.Replace(good, "*00501*", "*00401*", 1), CodeEnvelope},
	}
	for name, c := range cases {
		_, err := Parse([]byte(c.in))
		if CodeOf(err) != c.code {
			t.Errorf("%s: err = %v, want %s", name, err, c.code)
		}
		if err != nil && strings.Contains(err.Error(), "SYNTH") {
			t.Errorf("%s: error carries content", name)
		}
	}
}

func TestCents(t *testing.T) {
	for cents, s := range map[int64]string{0: "0", 1: "0.01", 10: "0.1", 2550: "25.5", 15000: "150", 15099: "150.99", -1250: "-12.5"} {
		if got := FormatCents(cents); got != s {
			t.Errorf("FormatCents(%d) = %q, want %q", cents, got, s)
		}
		if got, ok := ParseCents(s); !ok || got != cents {
			t.Errorf("ParseCents(%q) = %d %v", s, got, ok)
		}
	}
	for s, want := range map[string]int64{"150.00": 15000, ".5": 50, "12.": -1} {
		got, ok := ParseCents(s)
		if want < 0 {
			if ok {
				t.Errorf("ParseCents(%q) accepted", s)
			}
			continue
		}
		if !ok || got != want {
			t.Errorf("ParseCents(%q) = %d %v", s, got, ok)
		}
	}
	for _, bad := range []string{"", "-", "1.234", "1e3", "abc", "1,000", "+5", "1.2.3"} {
		if _, ok := ParseCents(bad); ok {
			t.Errorf("ParseCents(%q) accepted", bad)
		}
	}
}

func TestSegmentHelpers(t *testing.T) {
	s := Segment{"CLP", "A", "1"}
	if s.ID() != "CLP" || s.El(2) != "1" || s.El(9) != "" || (Segment{}).ID() != "" {
		t.Fatal("Segment helpers")
	}
	e := &Error{Code: CodeSyntax}
	if e.Error() != "x12: syntax" || CodeOf(nil) != "" {
		t.Fatal("Error text")
	}
}

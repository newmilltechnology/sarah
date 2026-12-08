package recordkit

import (
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"newmill-platform/internal/ids"
)

// Default lengths.
const (
	DefaultText     = 200
	DefaultLongText = 4000
	dateLayout      = "2006-01-02"
)

var moneyRE = regexp.MustCompile(`^\d{1,9}(\.\d{1,2})?$`)

// cleanText trims a value and refuses invalid text and control characters
// (a new line only in long text).
func cleanText(v string, max int, lines bool) (string, bool) {
	if !utf8.ValidString(v) {
		return "", false
	}
	v = strings.TrimSpace(v)
	if lines {
		v = strings.ReplaceAll(v, "\r\n", "\n")
	}
	for _, r := range v {
		if unicode.IsControl(r) && !(lines && (r == '\n' || r == '\t')) {
			return "", false
		}
	}
	return v, utf8.RuneCountInString(v) <= max
}

// ParseDate reads YYYY-MM-DD between 1900 and 2199.
func ParseDate(v string) (time.Time, bool) {
	t, err := time.Parse(dateLayout, v)
	if err != nil || t.Format(dateLayout) != v || t.Year() < 1900 || t.Year() > 2199 {
		return time.Time{}, false
	}
	return t, true
}

// ParseMoney reads a stored money value ("12.30") as hundredths.
func ParseMoney(v string) (int64, bool) {
	if !moneyRE.MatchString(v) {
		return 0, false
	}
	whole, frac, _ := strings.Cut(v, ".")
	w, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return 0, false
	}
	for len(frac) < 2 {
		frac += "0"
	}
	f, _ := strconv.ParseInt(frac, 10, 64)
	return w*100 + f, true
}

// MoneyText writes hundredths with two places.
func MoneyText(h int64) string {
	sign := ""
	if h < 0 {
		sign, h = "-", -h
	}
	f := strconv.FormatInt(h%100, 10)
	if len(f) == 1 {
		f = "0" + f
	}
	return sign + strconv.FormatInt(h/100, 10) + "." + f
}

// normalize checks one value against its field and returns it as stored.
// An empty value is "" (refused when the field is required).
func normalize(f Field, v string) (string, bool) {
	if f.Type != LongText {
		v = strings.TrimSpace(v)
	}
	if v == "" || (f.Type == LongText && strings.TrimSpace(v) == "") {
		return "", !f.Required
	}
	switch f.Type {
	case Text:
		max := f.Max
		if max <= 0 {
			max = DefaultText
		}
		return cleanText(v, int(max), false)
	case LongText:
		max := f.Max
		if max <= 0 {
			max = DefaultLongText
		}
		return cleanText(v, int(max), true)
	case Date:
		_, ok := ParseDate(v)
		return v, ok
	case Int:
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < f.Min || n > f.Max {
			return "", false
		}
		return strconv.FormatInt(n, 10), true
	case Money:
		h, ok := ParseMoney(v)
		if !ok {
			return "", false
		}
		return MoneyText(h), true
	case Choice:
		for _, c := range f.Choices {
			if c == v {
				return v, true
			}
		}
		return "", false
	case Bool:
		switch strings.ToLower(v) {
		case "yes", "true", "on", "1":
			return "yes", true
		case "no", "false", "off", "0":
			return "", !f.Required
		}
		return "", false
	case Ref:
		return v, ids.IsUUID(v)
	}
	return "", false
}

// Normalize checks a kind's input: only its own keys, each value as its
// field allows, every required field there. It returns the values to save,
// without empty ones.
func (k Kind) Normalize(in map[string]string) (map[string]string, bool) {
	out := map[string]string{}
	for key := range in {
		if _, ok := k.field(key); !ok {
			return nil, false
		}
	}
	for _, f := range k.Fields {
		v, ok := normalize(f, in[f.Key])
		if !ok {
			return nil, false
		}
		if v != "" {
			out[f.Key] = v
		}
	}
	// An end date needs its start date: the table keeps no end without a
	// day, so an end alone is refused here, not by the database.
	if k.EndField != "" && out[k.EndField] != "" && (out[k.DayField] == "" || out[k.EndField] < out[k.DayField]) {
		return nil, false
	}
	return out, true
}

// Int is a record's whole-number field, 0 when empty.
func (r Record) Int(key string) int64 {
	n, _ := strconv.ParseInt(r.Fields[key], 10, 64)
	return n
}

// Money is a record's money field in hundredths, 0 when empty.
func (r Record) Money(key string) int64 {
	h, _ := ParseMoney(r.Fields[key])
	return h
}

// AddDays is a date plus n days, "" for a bad date.
func AddDays(day string, n int) string {
	t, ok := ParseDate(day)
	if !ok {
		return ""
	}
	return t.AddDate(0, 0, n).Format(dateLayout)
}

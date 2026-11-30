package main

import (
	"strconv"
	"strings"
)

// Money as the window shows and reads it, for every module that takes
// amounts (estimates, property).

// money shows cents as dollars.
func money(cents int64) string {
	neg := cents < 0
	if neg {
		cents = -cents
	}
	s := "$" + strconv.FormatInt(cents/100, 10) + "." + strconv.FormatInt(cents%100/10, 10) + strconv.FormatInt(cents%10, 10)
	if neg {
		return "-" + s
	}
	return s
}

// parseCents reads dollars ("170", "170.5", "170.00", "$1,170.00") as cents.
func parseCents(s string) (int64, bool) {
	s = strings.ReplaceAll(strings.TrimPrefix(strings.TrimSpace(s), "$"), ",", "")
	if s == "" {
		return 0, false
	}
	whole, frac, _ := strings.Cut(s, ".")
	if len(frac) > 2 || whole == "" && frac == "" {
		return 0, false
	}
	for len(frac) < 2 {
		frac += "0"
	}
	w, err1 := strconv.ParseInt(nonEmpty(whole), 10, 64)
	f, err2 := strconv.ParseInt(frac, 10, 64)
	if err1 != nil || err2 != nil || w < 0 || f < 0 || w > 10_000_000 {
		return 0, false
	}
	return w*100 + f, true
}

func nonEmpty(s string) string {
	if s == "" {
		return "0"
	}
	return s
}

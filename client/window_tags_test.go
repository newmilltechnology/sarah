package main

import (
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"newmill-platform/internal/assembly/builds"
)

// fileTag reads a Go file's build line, "//go:build !assembly || m_<x>",
// and returns "m_<x>", or "" for a file with no build line (the window's
// core). Any other build line is an error.
func fileTag(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	first, _, _ := strings.Cut(string(b), "\n")
	first = strings.TrimSpace(first)
	if !strings.HasPrefix(first, "//go:build") {
		return ""
	}
	// A line about the operating system only (installed_other.go's
	// "!windows") is the window's core, split by platform.
	if expr := strings.TrimSpace(strings.TrimPrefix(first, "//go:build")); !strings.Contains(expr, "assembly") && !strings.Contains(expr, "m_") {
		return ""
	}
	tag, ok := strings.CutPrefix(first, "//go:build !assembly || ")
	if !ok || !strings.HasPrefix(tag, "m_") || strings.ContainsAny(tag, " |&!()") {
		t.Errorf("%s: build line %q is not \"//go:build !assembly || m_<module>\"", path, first)
		return ""
	}
	return tag
}

// windowFiles is every Go file of the window and its API client, with
// its module tag ("" for core).
func windowFiles(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, dir := range []string{".", "coreclient"} {
		names, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range names {
			out[filepath.ToSlash(n)] = fileTag(t, n)
		}
	}
	return out
}

// moduleWords are the words a file's name carries when it is a module's,
// with the tag that file must have.
var moduleWords = map[string]string{
	"ai": "m_ai", "estimates": "m_estimates", "forms": "m_forms", "messaging": "m_messaging",
	"portal": "m_portal", "property": "m_property", "scanning": "m_scanning", "scanpdf": "m_property",
	"stafftime": "m_stafftime", "tasks": "m_tasks", "visit": "m_videovisits", "videovisits": "m_videovisits",
	"telehealth": "m_videovisits", "scheduling": "m_scheduling", "customers": "m_customers",
	"clinical": "m_clinical", "construction": "m_construction", "mileage": "m_mileage",
	// The suites' record modules (suites build, 2026-12-07).
	"vehicles": "m_vehicles", "inspections": "m_inspections", "parts": "m_parts", "exercises": "m_exercises",
	"deadlines": "m_deadlines", "conflicts": "m_conflicts", "injectables": "m_injectables", "equipment": "m_equipment",
	"kennels": "m_kennels", "workouts": "m_workouts", "credentials": "m_credentials", "druglog": "m_druglog",
	"volunteers": "m_volunteers",
	"swim":       "m_swim",
}

// TestWindowFilesTagged: a file named for a module carries that module's
// tag, so it can never join a build that lacks the module; every tag
// names a module some assembly carries.
func TestWindowFilesTagged(t *testing.T) {
	carried := map[string]bool{}
	for _, b := range builds.All() {
		for _, tg := range b.Tags() {
			carried[tg] = true
		}
	}
	for path, tag := range windowFiles(t) {
		base := strings.TrimSuffix(filepath.Base(path), ".go")
		base = strings.TrimSuffix(base, "_test")
		for _, part := range strings.Split(base, "_") {
			if want, ok := moduleWords[part]; ok && tag != want {
				t.Errorf("%s: tag %q, want %q", path, tag, want)
			}
		}
		if tag != "" && !carried[tag] {
			t.Errorf("%s: %s is in no assembly", path, tag)
		}
	}
}

// TestWindowFilesPerAssembly lists, for each assembly, the window files
// whose module it lacks: those are left out of its build.
func TestWindowFilesPerAssembly(t *testing.T) {
	files := windowFiles(t)
	for _, b := range builds.All() {
		name, tags := b.Name, b.Tags()
		var out []string
		for path, tag := range files {
			if tag != "" && !slices.Contains(tags, tag) {
				out = append(out, path)
			}
		}
		sort.Strings(out)
		t.Logf("%s build leaves out %d files: %s", name, len(out), strings.Join(out, " "))
		if name == "clinic" && !slices.Contains(out, "window_property.go") {
			t.Error("the clinic build carries the property window")
		}
		if !slices.Contains(tags, "m_swim") && !slices.Contains(out, "window_swim.go") {
			t.Errorf("the %s build carries the swim window", name)
		}
		if name == "swimschool" && (slices.Contains(out, "window_swim.go") || !slices.Contains(out, "window_property.go")) {
			t.Error("the swim school build lacks the swim window or carries the property window")
		}
		if !slices.Contains(tags, "m_videovisits") && !slices.Contains(out, "live_visit.go") {
			t.Errorf("the %s build carries the video visit window", name)
		}
	}
}

// Command tags prints the build tags of one assembly, joined by commas,
// for packaging/windows/build-installer.ps1: the module list comes from
// the Go assembly, never from a second hand-kept list.
//
//	go run ./internal/assembly/cmd/tags -build clinic
package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"newmill-platform/internal/assembly/clinic"
	"newmill-platform/internal/assembly/construction"
	"newmill-platform/internal/assembly/neutral"
	"newmill-platform/internal/assembly/property"
	"newmill-platform/internal/assembly/swimschool"
)

// tagsFor is the tags of the assembly name; false for no such assembly.
func tagsFor(name string) ([]string, bool) {
	switch name {
	case "neutral":
		return neutral.Tags(), true
	case "clinic":
		return clinic.Tags(), true
	case "construction":
		return construction.Tags(), true
	case "property":
		return property.Tags(), true
	case "swimschool":
		return swimschool.Tags(), true
	}
	return nil, false
}

func main() {
	build := flag.String("build", "", "the assembly: neutral, clinic, property, construction or swimschool")
	flag.Parse()
	tags, ok := tagsFor(*build)
	if !ok {
		fmt.Fprintln(os.Stderr, "usage: tags -build neutral|clinic|property|construction|swimschool")
		os.Exit(2)
	}
	fmt.Print(strings.Join(tags, ","))
}

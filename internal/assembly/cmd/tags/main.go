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

	"newmill-platform/internal/assembly/builds"
)

// tagsFor is the tags of the assembly name; false for no such assembly.
func tagsFor(name string) ([]string, bool) {
	b, ok := builds.Find(name)
	if !ok {
		return nil, false
	}
	return b.Tags(), true
}

func main() {
	build := flag.String("build", "", "the assembly: "+builds.Names(", "))
	flag.Parse()
	tags, ok := tagsFor(*build)
	if !ok {
		fmt.Fprintln(os.Stderr, "usage: tags -build "+builds.Names("|"))
		os.Exit(2)
	}
	fmt.Print(strings.Join(tags, ","))
}

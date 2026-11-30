//go:build !assembly || a_clinic

// Command seedclinic creates one synthetic clinic ready to try in the window:
// an admin, a front desk and a clinician login (each a password plus an
// authenticator-app secret), appointment types, the clinician's schedule,
// synthetic clients, the clinician's care team, a week of appointments and a
// few session notes. Everything is invented and marked SYNTH; nothing comes
// from a real person.
//
// The clinic is made the way staff would make it: clients, the care team,
// appointments and notes go through the same services the server uses, so
// every one of those changes is in the clinic's audit chain.
//
// It writes the three logins to a credentials file it creates (never
// overwrites), and prints only that file's path: never a password, secret or
// connection string.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"
)

func main() {
	envPath := flag.String("env", ".env", "path to the environment file")
	outPath := flag.String("out", "dev/seed-clinic-credentials.txt", "path to the credentials file it creates")
	zone := flag.String("tz", "America/Chicago", "the clinic's IANA time zone")
	flag.Parse()
	loc, err := time.LoadLocation(*zone)
	if err != nil {
		fmt.Fprintln(os.Stderr, "failed: time zone")
		os.Exit(1)
	}
	if err := run(context.Background(), *envPath, *outPath, loc, time.Now(), os.Stdout); err != nil {
		os.Exit(1)
	}
}

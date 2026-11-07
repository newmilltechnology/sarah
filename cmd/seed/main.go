// Command seed creates one synthetic clinic and one admin login in the
// development database and writes the login to a credentials file. It prints
// only the path of that file and never a password, secret or connection string.
package main

import (
	"context"
	"flag"
	"os"
)

func main() {
	envPath := flag.String("env", ".env", "path to the environment file")
	outPath := flag.String("out", "dev/seed-credentials.txt", "path to the credentials file")
	flag.Parse()
	if err := run(context.Background(), *envPath, *outPath, os.Stdout, &pgseed{}); err != nil {
		os.Exit(1)
	}
}

// Command bedstone-setup prepares a Windows machine to run Bedstone from its
// installer: a private PostgreSQL 18 cluster (the bundled EnterpriseDB
// binaries) listening on 127.0.0.1 only, as the Windows service BedstoneDB,
// with Bedstone's roles, database and every migration; the server's
// configuration, TLS certificate and its own service; the backup folder and
// the recovery sheet; and, on a first install, one synthetic clinic to try.
// The installer runs it elevated. It prints step names only, never a
// password, key or connection string.
//
//	bedstone-setup install   -pg DIR -data DIR -server EXE
//	bedstone-setup uninstall -pg DIR -data DIR
//	bedstone-setup restore   -pg DIR -data DIR -file COPY [-recovery SHEET]
//
// install is safe to run again: when the data directory already holds a
// configuration it only starts the database and applies any new migrations,
// so an upgrade keeps every record. uninstall stops and removes the services
// and leaves the data directory in place. restore puts an encrypted copy
// back; with the recovery sheet it works on a new machine.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: bedstone-setup install|uninstall|restore -pg DIR -data DIR")
		os.Exit(2)
	}
	fs := flag.NewFlagSet(os.Args[1], flag.ContinueOnError)
	pg := fs.String("pg", "", "the bundled PostgreSQL directory (holds bin, lib, share)")
	data := fs.String("data", "", "the data directory (C:\\ProgramData\\Bedstone)")
	service := fs.Bool("service", true, "run PostgreSQL as the BedstoneDB Windows service; false starts it with pg_ctl (tests)")
	port := fs.Int("port", defaultPort, "the PostgreSQL port on 127.0.0.1")
	server := fs.String("server", "", "the installed bedstone-server.exe, run as the BedstoneServer service")
	file := fs.String("file", "", "restore: the backup copy (.bsbk)")
	recovery := fs.String("recovery", "", "restore: the recovery sheet, on a new machine")
	hipaa := fs.Bool("hipaa", false, "install: a clinic build; its clinic is HIPAA-covered (the core demo is not)")
	locked := fs.String("locked", "", "install: the security switches a clinic build locks (all, or names joined by commas)")
	if err := fs.Parse(os.Args[2:]); err != nil || *pg == "" || *data == "" {
		fmt.Fprintln(os.Stderr, "usage: bedstone-setup install|uninstall|restore -pg DIR -data DIR")
		os.Exit(2)
	}
	_ = os.MkdirAll(*data, 0o755)
	s := &setup{pgDir: *pg, dataDir: *data, service: *service, serverExe: *server, hipaa: *hipaa, locked: *locked, port: *port,
		run: execRunner{log: filepath.Join(*data, "setup.log")}, out: os.Stdout}
	var err error
	switch os.Args[1] {
	case "install":
		err = s.install(context.Background())
	case "uninstall":
		err = s.uninstall()
	case "restore":
		if *file == "" {
			fmt.Fprintln(os.Stderr, "usage: bedstone-setup restore -pg DIR -data DIR -file COPY [-recovery SHEET]")
			os.Exit(2)
		}
		err = s.restore(context.Background(), *file, *recovery)
	default:
		fmt.Fprintln(os.Stderr, "usage: bedstone-setup install|uninstall|restore -pg DIR -data DIR")
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stdout, "failed: "+err.Error())
		os.Exit(1)
	}
}

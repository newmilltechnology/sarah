//go:build !assembly || a_clinic

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/allmigrations"
	"newmill-platform/internal/config"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/seeddemo"
)

const envOwnerDSNKey = "NEWMILL_OWNER_DB_DSN"

func writeNewFile(path, content string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(content); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// run seeds one clinic. On failure it prints one line naming the step,
// never a value.
func run(ctx context.Context, envPath, outPath string, loc *time.Location, now time.Time, out io.Writer) error {
	fail := func(step string) error {
		fmt.Fprintln(out, "failed: "+step)
		return errors.New(step)
	}
	if _, err := os.Stat(outPath); err == nil {
		fmt.Fprintln(out, "refused: "+outPath+" already exists")
		return errors.New("output exists")
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fail("check output file")
	}
	env, err := config.Load(envPath)
	if err != nil {
		return fail("load env file")
	}
	if err := config.Require(env, envOwnerDSNKey, config.EnvDBDSN, config.EnvFieldKey); err != nil {
		return fail("env file is missing a required key")
	}
	cfg, err := config.FromMap(env)
	if err != nil {
		return fail("field key")
	}

	// Migrations as the owner.
	owner, err := pgx.Connect(ctx, env[envOwnerDSNKey])
	if err != nil {
		return fail("connect as owner")
	}
	all, err := allmigrations.FS()
	if err != nil {
		_ = owner.Close(ctx)
		return fail("merge migrations")
	}
	err = migrate.Up(ctx, owner, all)
	_ = owner.Close(ctx)
	if err != nil {
		return fail("apply migrations")
	}

	pool, err := pgxpool.New(ctx, cfg.DBDSN)
	if err != nil {
		return fail("open app pool")
	}
	defer pool.Close()

	_, creds, err := seeddemo.Clinic(ctx, pool, cfg.FieldKey, loc, now)
	if err != nil {
		return fail(err.Error())
	}
	if err := writeNewFile(outPath, creds); err != nil {
		return fail("write credentials file")
	}
	fmt.Fprintf(out, "seeded a synthetic clinic; logins written to %s\n", outPath)
	return nil
}

// seedClinic makes the clinic, its staff and its data. Its errors name a
// step only.

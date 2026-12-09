// Package db embeds the Postgres migrations so that every binary and test
// applies exactly the files in db/migrations. (A cmd/ file cannot embed
// ../../db, so the embed lives next to the files.)
package db

import (
	"embed"
	"io/fs"
)

// all: keeps .gitkeep, so the package compiles before the first migration
// exists. Files that are not NNNNNN_name.(up|down).sql are ignored by the
// runner and rejected by tools/lint/migrationlint.
//
//go:embed all:migrations
var migrations embed.FS

// Migrations returns the migration files, at the root of the returned FS.
func Migrations() fs.FS {
	sub, err := fs.Sub(migrations, "migrations")
	if err != nil {
		panic(err) // unreachable: "migrations" is a valid, embedded path
	}
	return sub
}

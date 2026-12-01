// Command acp is the thin CLI client for the ACP Prod /v1 API. Every command
// maps to a public /v1 endpoint; `acp db ...` calls the local maintenance entry
// points. The exit codes are the stable, script-facing contract from
// detailed-design/cli.md §3/§7.
//
// Configuration is taken from the environment (never argv, so tokens stay out of
// `ps`): ACP_PROD_API_URL selects the control plane, ACP_PROD_TOKEN / a 0600
// token file authenticate, and ACP_PROD_DB enables `acp db backup|check|migrate`.
package main

import (
	"context"
	"os"

	"acpprod/internal/cli"
	"acpprod/internal/platform/db"
)

func main() {
	runner := cli.New(envOr("ACP_PROD_API_URL", "http://127.0.0.1:8080"), "")
	if dbPath := os.Getenv("ACP_PROD_DB"); dbPath != "" {
		// The cli package never imports storage; this binary is the composition
		// root that injects the local maintenance entry points (CLI6).
		runner = runner.WithMaintenance(cli.DBMaintenance{
			Backup: func(ctx context.Context, dst string) error {
				return db.Backup(ctx, dbPath, dst)
			},
			Check: func(ctx context.Context) error {
				return db.IntegrityCheck(ctx, dbPath)
			},
			Migrate: func(ctx context.Context) error {
				return db.MigratePath(ctx, dbPath)
			},
		})
	}
	code, _ := runner.Run(context.Background(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	os.Exit(int(code))
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

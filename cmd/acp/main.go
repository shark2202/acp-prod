// Command acp is the thin CLI client for the ACP Prod /v1 API. Every command
// maps to a public /v1 endpoint; `acp db ...` calls the local maintenance entry
// points. The exit codes are the stable, script-facing contract from
// detailed-design/cli.md §3/§7.
//
// Configuration is taken from flags, the environment (never argv, so tokens
// stay out of `ps`) and an optional profile file: ACP_PROD_PROFILE / --profile
// select a profiles.<name> entry in ~/.config/acp-prod/config.json (or
// --config / ACP_PROD_CONFIG), while ACP_PROD_API_URL and ACP_PROD_TOKEN
// override the profile. The token itself is never stored in the profile; a
// profile names a 0600 token_file, and ACP_PROD_TOKEN_FILE points at one
// directly. ACP_PROD_DB enables `acp db backup|check|migrate|vacuum|shell
// --read-only`.
package main

import (
	"context"
	"os"

	"acpprod/internal/cli"
	"acpprod/internal/platform/db"
)

func main() {
	runner := cli.New("", "").WithProfiles()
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
			Vacuum: func(ctx context.Context) error {
				return db.VacuumPath(ctx, dbPath)
			},
			ShellReadOnly: func(ctx context.Context, query string) (cli.DBQueryResult, error) {
				res, err := db.QueryReadOnlyPath(ctx, dbPath, query)
				if err != nil {
					return cli.DBQueryResult{}, err
				}
				return cli.DBQueryResult{Columns: res.Columns, Rows: res.Rows}, nil
			},
		})
	}
	code, _ := runner.Run(context.Background(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	os.Exit(int(code))
}

// Command server runs the headless ACP Prod v1 access plane. The integrated
// CLI + WebUI binary lives at ./app; both share internal/appserver so their
// wiring cannot drift.
package main

import (
	"context"
	"log"
	"os"

	"acpprod/internal/appserver"
)

func main() {
	cfg, err := appserver.ParseConfig(os.Args[1:], os.Getenv)
	if err != nil {
		log.Fatalf("server: %v", err)
	}
	if err := appserver.Run(context.Background(), cfg, nil, log.Default()); err != nil {
		log.Fatalf("server: %v", err)
	}
}

# ACP Prod — A0 architecture baseline gates.
# Every target is a reproducible command (OPCTEAM.md 准则 1/4).

.PHONY: a0 build vet fmt-check test deps migrate-check acceptance acceptance-list

# Full A0 gate: A0-1 (build/vet) + fmt + A0-2/A0-3 (deps) + A0-4/A0-5/A0-6 (tests).
a0: build vet fmt-check deps test
	@echo "A0 GATE: PASS"

build:
	CGO_ENABLED=0 go build ./...

vet:
	go vet ./...

fmt-check:
	@out=$$(gofmt -l internal cmd); if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi
	@echo "gofmt OK"

test:
	go test ./...

deps:
	bash scripts/check_deps.sh

# Apply the schema to a throwaway DB via the SQLite CLI (D4 literal check).
migrate-check:
	sqlite3 :memory: < internal/platform/migrate/sql/0001_init.up.sql
	@echo "migrate-check: DDL applied to :memory: with zero errors"

# Independent black-box acceptance suite. Every run writes an HTML report under
# acceptance/reports/ (timestamped + latest.html), including failures/blockers.
acceptance:
	python3 acceptance/run.py --repo .

acceptance-list:
	python3 acceptance/run.py --repo . --list

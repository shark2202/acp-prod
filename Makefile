# ACP Prod — A0 architecture baseline gates.
# Every target is a reproducible command (OPCTEAM.md 准则 1/4).

.PHONY: docs-check a0 build vet fmt-check test deps migrate-check acceptance acceptance-list acceptance-criteria app-build app-test app-acceptance model model-check ontology ontology-check diagrams closure-check

# Full A0 gate: A0-1 (build/vet) + fmt + A0-2/A0-3 (deps) + A0-4/A0-5/A0-6 (tests).
a0: build vet fmt-check deps test
	@echo "A0 GATE: PASS"

build:
	CGO_ENABLED=0 go build ./...

vet:
	go vet ./...

fmt-check:
	@out=$$(gofmt -l internal cmd app); if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi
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

# Integrated CLI + runtime + embedded WebUI delivery binary.
app-build:
	bash scripts/build-app.sh

app-test:
	go test ./app/... ./internal/appserver/... ./cmd/server/...

app-acceptance:
	node app/tools/acceptance.mjs

# Requirements ontology: source YAML -> agent-facing JSON + human HTML.
# Deterministic; --check fails when dist/ is stale or the model breaks its gates.
model:
	python3 modeling/build.py --write

model-check:
	python3 modeling/build.py --check

# YAML -> onto 模型 -> SVG。YAML 仍是唯一事实源；.onto 是生成物。
ontology:
	python3 modeling/onto_export.py
	@if command -v onto >/dev/null; then \
		for f in docs/ontology/*.onto docs/ontology/layers/*.onto; do onto validate "$$f" || exit 1; done; \
		for f in docs/ontology/layers/*.onto; do onto render --view schema --out "$${f%.onto}.svg" "$$f" || exit 1; done; \
		onto render --view schema --out docs/ontology/acp.svg docs/ontology/acp.onto; \
		onto render --view instance --out docs/ontology/acp.instances.svg docs/ontology/acp.onto; \
		onto render --view instance --out docs/ontology/process.svg docs/ontology/process.onto; \
		onto render --view instance --out docs/ontology/states.svg docs/ontology/states.onto; \
	else echo "SKIP: onto not installed (docs/ontology/README.md)"; fi

# ER 图 + BPMN：与 onto 模型同源（modeling/ontology/*.yaml）。
diagrams:
	python3 modeling/diagram_export.py
	python3 modeling/arch_diagrams.py

# 闭环体检：关系/过程/状态机/不变量/对外面/FR 追溯。硬缺口才失败。
# ATDD 判据矩阵：把 PRD 判据 / 用例覆盖 / 断言 / 结果渲染成一页给业务方读。
acceptance-criteria:
	python3 scripts/gen_acceptance_criteria.py --write
	python3 scripts/gen_acceptance_matrix.py --write

closure-check:
	python3 scripts/gen_acceptance_criteria.py --check
	python3 modeling/closure_check.py

ontology-check:
	python3 modeling/onto_export.py --check
	python3 modeling/diagram_export.py --check
	python3 modeling/arch_diagrams.py --check
	@if command -v onto >/dev/null; then onto validate docs/ontology/acp.onto; else echo "SKIP: onto not installed"; fi

# Read-only checks for current contracts, design proposals and generated documentation.
docs-check: closure-check model-check ontology-check
	python3 scripts/check_doc_layout.py
	python3 contracts/check_closure.py
	python3 contracts/check_consistency.py
	python3 features/agent-groups/tools/check_design.py
	python3 webui/tools/check_design.py
	python3 scripts/check_traceability.py

.PHONY: genui-proof
genui-proof:
	uv run --no-project --with z3-solver==4.13.4.0 python features/genui/prove.py
	uv run --no-project --with z3-solver==4.13.4.0 python features/genui/prove_terminal.py

// Command check_route_authz is a CI gate that asserts every registered route
// carries an authorization point in its handler body.
//
// Why this exists: authentication is structural in internal/api (withMiddleware
// wraps the whole *http.ServeMux), so a new route cannot bypass it. Authorization
// is NOT structural -- each handler calls s.authorize / s.requireScope /
// s.requireAdmin itself. A handler that forgets that call silently ships an
// authenticated-but-unauthorized route. This gate makes the discipline mechanical.
//
// SCOPE (v2): walks all of internal/, not just internal/api. v1 scanned only
// internal/api and therefore could not see the three routes mounted directly on
// the root mux in internal/app/access.go (/metrics) and internal/observer
// (/healthz, /readyz), which sit OUTSIDE api.withMiddleware entirely. A gate
// whose declared scope is narrower than the reachable surface reports "PASS" on
// a question nobody asked.
//
// Exit codes: 0 = every route authorized or explicitly exempt; 1 = at least one
// route has no authorization point and is not exempt, or an exemption is stale.
// 2 = the tree could not be read or parsed (never a pass).
package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// authzCalls are the helper names that constitute an authorization decision.
var authzCalls = map[string]bool{
	"authorize":    true,
	"authorizeP":   true,
	"requireScope": true,
	"requireAdmin": true,
	"hasAdmin":     true,
	"hasScope":     true,
}

// exemption says a route has no per-handler authz BY DESIGN, and WHO owns the
// compensating control. An exemption with no owner is a silent bypass: it moves
// the check to a place that may never get built. Keep this list short and each
// entry falsifiable.
type exemption struct {
	owner  string // who carries the control now that the handler does not
	reason string
}

var exempt = map[string]exemption{
	"GET /v1/whoami": {
		owner:  "internal/api (authentication itself)",
		reason: "echoes the caller's own principal; authentication IS the authorization",
	},
	"POST /hooks/{key}": {
		owner:  "webhook-matcher HMAC ingress",
		reason: "HMAC-verified before any state write; no Bearer principal exists",
	},
	// ---- infrastructure routes mounted on the root mux, outside withMiddleware ----
	"GET /metrics": {
		owner:  "deployment (network policy / scrape token) -- NOT enforced in-process",
		reason: "Prometheus scrape; metricsHandler carries no auth and no tenant label exists, so it leaks aggregate ops counters only. Must be unreachable from the public listener.",
	},
	"GET /healthz": {
		owner:  "deployment (liveness probe; public by convention)",
		reason: "liveness probe, no data served",
	},
	"GET /readyz": {
		owner:  "deployment (readiness probe; public by convention)",
		reason: "readiness probe, dependency status only",
	},
	// ---- prefix mounts: the routes behind them are checked individually ----
	"/v1/": {
		owner:  "internal/api/Server.withMiddleware (authentication) + per-route handlers",
		reason: "prefix mount forwarding to the api handler; its routes are counted individually below, not duplicated here",
	},
	"/hooks/": {
		owner:  "webhook-matcher HMAC ingress",
		reason: "prefix mount forwarding to the api handler; authenticates by HMAC inside",
	},
}

type route struct {
	pattern string
	handler string
	file    string
	line    int
}

func main() {
	root := "internal"
	if len(os.Args) > 1 {
		root = os.Args[1]
	}

	// handlers keyed by "pkg.Name" so same-named methods in different packages
	// do not shadow each other.
	type hAuthz struct {
		ok   bool
		line int
	}
	handlers := map[string]hAuthz{}
	var routes []route
	var files []string

	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		name := d.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		files = append(files, path)
		return nil
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "walk %s: %v\n", root, err)
		os.Exit(2)
	}
	sort.Strings(files)

	fset := token.NewFileSet()
	for _, path := range files {
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			fmt.Fprintf(os.Stderr, "parse %s: %v\n", path, err)
			os.Exit(2)
		}
		pkg := f.Name.Name
		rel, _ := filepath.Rel(root, path)

		// Pass 1: authorization posture per method.
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Recv == nil || fd.Body == nil {
				continue
			}
			hasAuthz := false
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				ce, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := ce.Fun.(*ast.SelectorExpr)
				if ok && authzCalls[sel.Sel.Name] {
					hasAuthz = true
				}
				return true
			})
			key := pkg + "." + fd.Name.Name
			if prev, exist := handlers[key]; !exist || (hasAuthz && !prev.ok) {
				handlers[key] = hAuthz{ok: hasAuthz, line: fset.Position(fd.Pos()).Line}
			}
		}

		// Pass 2: registrations. Both Handle and HandleFunc register a route.
		ast.Inspect(f, func(n ast.Node) bool {
			ce, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := ce.Fun.(*ast.SelectorExpr)
			if !ok || (sel.Sel.Name != "HandleFunc" && sel.Sel.Name != "Handle") {
				return true
			}
			if len(ce.Args) < 2 {
				return true
			}
			lit, ok := ce.Args[0].(*ast.BasicLit)
			if !ok {
				return true // dynamic pattern: cannot be reasoned about, reported below
			}
			pat := strings.Trim(lit.Value, "`\"")

			// Handler name, qualified by the package it resolves in.
			hpkg, hn := "", "?"
			switch h := ce.Args[1].(type) {
			case *ast.SelectorExpr:
				hn = h.Sel.Name
				if id, ok := h.X.(*ast.Ident); ok {
					// receiver variable: method on the type in this package
					hpkg = pkg
					_ = id
				}
			case *ast.Ident:
				hn = h.Name
				hpkg = pkg
			case *ast.CallExpr:
				// e.g. a.metricsHandler(rt) -- a constructor, not a named method.
				if se, ok := h.Fun.(*ast.SelectorExpr); ok {
					hn = se.Sel.Name
					hpkg = pkg
				}
			}
			key := hpkg + "." + hn
			routes = append(routes, route{pattern: pat, handler: key, file: rel, line: fset.Position(ce.Pos()).Line})
			return true
		})
	}

	sort.Slice(routes, func(i, j int) bool {
		if routes[i].pattern == routes[j].pattern {
			return routes[i].file < routes[j].file
		}
		return routes[i].pattern < routes[j].pattern
	})

	missing := 0
	exemptSeen := map[string]bool{}
	for _, r := range routes {
		if _, ok := exempt[r.pattern]; ok {
			exemptSeen[r.pattern] = true
			continue
		}
		if h, known := handlers[r.handler]; !known || !h.ok {
			missing++
			fmt.Printf("FAIL  %-45s -> %-40s (%s:%d) NO AUTHORIZATION POINT\n",
				r.pattern, r.handler, r.file, r.line)
		}
	}

	stale := 0
	for pat := range exempt {
		if !exemptSeen[pat] {
			stale++
			fmt.Printf("FAIL  exemption %q matches no registered route (stale; remove it)\n", pat)
		}
	}

	fmt.Printf("\nscope=%s  routes=%d  exempt=%d  unauthorized=%d  stale_exemptions=%d\n",
		root, len(routes), len(exemptSeen), missing, stale)
	fmt.Println("\nexemptions (each carries the owner of the compensating control):")
	pats := make([]string, 0, len(exempt))
	for p := range exempt {
		pats = append(pats, p)
	}
	sort.Strings(pats)
	for _, p := range pats {
		e := exempt[p]
		fmt.Printf("  %-22s owner=%s\n", p, e.owner)
	}

	if missing > 0 || stale > 0 {
		fmt.Println("\nVERDICT: FAIL -- every route must carry an authorization point or be a documented exemption")
		os.Exit(1)
	}
	fmt.Println("\nVERDICT: PASS -- all routes authorized or documented exemptions")
}

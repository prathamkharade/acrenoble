package server

// Endpoint coverage meter (M10c-B9). Every request the API e2e tests send is
// matched to its route; when the whole package runs against a database,
// TestMain fails if a route was never called and is not listed in
// notCovered with a reason. Full report: ROUTE_COVERAGE_OUT=<file>.

import (
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/gofiber/fiber/v3"
)

// notCovered lists routes no API e2e test calls, each with the reason.
var notCovered = map[string]string{}

type routeKey struct{ method, path string }

var (
	covMu     sync.Mutex
	covRoutes []routeKey
	covHits   = map[routeKey]bool{}
)

// hit records which route a test request reaches.
func hit(app *fiber.App, method, path string) {
	covMu.Lock()
	defer covMu.Unlock()
	if covRoutes == nil {
		seen := map[routeKey]bool{}
		for _, r := range app.GetRoutes(true) {
			p := strings.TrimSuffix(r.Path, "/")
			if p == "" {
				p = "/"
			}
			k := routeKey{r.Method, p}
			if r.Method == "HEAD" || r.Method == "OPTIONS" || seen[k] {
				continue
			}
			seen[k] = true
			covRoutes = append(covRoutes, k)
		}
	}
	if i := strings.IndexByte(path, '?'); i >= 0 {
		path = path[:i]
	}
	// Prefer the most literal match (/v1/tasks/board before /v1/tasks/:id).
	best, bestScore := routeKey{}, -1
	for _, r := range covRoutes {
		if r.method != method {
			continue
		}
		if s, ok := matchRoute(r.path, path); ok && s > bestScore {
			best, bestScore = r, s
		}
	}
	if bestScore >= 0 {
		covHits[best] = true
	}
}

// matchRoute matches a Fiber pattern; the score counts literal segments.
func matchRoute(pattern, path string) (int, bool) {
	ps := strings.Split(strings.Trim(pattern, "/"), "/")
	xs := strings.Split(strings.Trim(path, "/"), "/")
	score := 0
	for i, p := range ps {
		if p == "*" || p == "+" {
			return score, true
		}
		if i >= len(xs) {
			return 0, strings.HasSuffix(p, "?")
		}
		switch {
		case strings.HasPrefix(p, ":"):
		case p == xs[i]:
			score++
		default:
			return 0, false
		}
	}
	return score, len(ps) == len(xs)
}

func TestMain(m *testing.M) {
	flag.Parse()
	code := m.Run()
	runFlag := flag.Lookup("test.run")
	full := runFlag == nil || runFlag.Value.String() == ""
	if code == 0 && full && os.Getenv("TEST_DATABASE_URL") != "" && covRoutes != nil {
		var missing, lines []string
		for _, r := range covRoutes {
			k := r.method + " " + r.path
			switch {
			case covHits[r]:
				lines = append(lines, "ok    "+k)
			case notCovered[k] != "":
				lines = append(lines, "skip  "+k+"  ("+notCovered[k]+")")
			default:
				lines = append(lines, "MISS  "+k)
				missing = append(missing, k)
			}
		}
		sort.Strings(lines)
		if out := os.Getenv("ROUTE_COVERAGE_OUT"); out != "" {
			_ = os.WriteFile(out, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
		}
		if len(missing) > 0 {
			sort.Strings(missing)
			fmt.Fprintf(os.Stderr, "route coverage: %d of %d routes never called by an API e2e test:\n  %s\n",
				len(missing), len(covRoutes), strings.Join(missing, "\n  "))
			code = 1
		}
	}
	os.Exit(code)
}

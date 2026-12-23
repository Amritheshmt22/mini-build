package runner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Amritheshmt22/mini-build/internal/cache"
	"github.com/Amritheshmt22/mini-build/internal/graph"
)

// harness builds a runner in a temp directory. Commands run with that directory
// as their working directory, so a test can use relative paths.
type harness struct {
	t     *testing.T
	dir   string
	cache *cache.Cache
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	dir := t.TempDir()
	c, err := cache.New(filepath.Join(dir, ".cache"))
	if err != nil {
		t.Fatal(err)
	}
	return &harness{t: t, dir: dir, cache: c}
}

func (h *harness) write(path, content string) {
	h.t.Helper()
	full := filepath.Join(h.dir, path)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) read(path string) string {
	h.t.Helper()
	content, err := os.ReadFile(filepath.Join(h.dir, path))
	if err != nil {
		return ""
	}
	return string(content)
}

func (h *harness) run(targets []*graph.Target, names []string, jobs int) []Result {
	h.t.Helper()
	g, err := graph.New(targets)
	if err != nil {
		h.t.Fatal(err)
	}
	r := &Runner{Graph: g, Cache: h.cache, Jobs: jobs, Dir: h.dir, Log: h.t.Logf}
	results, err := r.Run(names)
	if err != nil {
		h.t.Fatal(err)
	}
	return results
}

func statusOf(results []Result) map[string]Status {
	out := make(map[string]Status, len(results))
	for _, r := range results {
		out[r.Target] = r.Status
	}
	return out
}

func TestRunsInDependencyOrder(t *testing.T) {
	h := newHarness(t)
	results := h.run([]*graph.Target{
		{Name: "first", Outputs: []string{"first.out"}, Command: "echo first >> order.txt && echo 1 > first.out"},
		{Name: "second", Deps: []string{"first"}, Outputs: []string{"second.out"}, Command: "echo second >> order.txt && echo 2 > second.out"},
		{Name: "third", Deps: []string{"second"}, Outputs: []string{"third.out"}, Command: "echo third >> order.txt && echo 3 > third.out"},
	}, nil, 4)

	order := strings.Fields(h.read("order.txt"))
	want := []string{"first", "second", "third"}
	if strings.Join(order, ",") != strings.Join(want, ",") {
		t.Fatalf("order = %v, want %v", order, want)
	}
	for _, r := range results {
		if r.Status != Ran {
			t.Fatalf("%s status = %s", r.Target, r.Status)
		}
	}
}

func TestSecondRunIsFullyCached(t *testing.T) {
	h := newHarness(t)
	h.write("input.txt", "one")
	targets := []*graph.Target{
		{Name: "build", Inputs: []string{"input.txt"}, Outputs: []string{"out.txt"},
			Command: "cat input.txt > out.txt && echo x >> runs.txt"},
	}

	first := h.run(targets, nil, 2)
	if statusOf(first)["build"] != Ran {
		t.Fatalf("first run status = %s", statusOf(first)["build"])
	}
	if runs := strings.Count(h.read("runs.txt"), "x"); runs != 1 {
		t.Fatalf("command ran %d times on the first run", runs)
	}

	second := h.run(targets, nil, 2)
	if statusOf(second)["build"] != Cached {
		t.Fatalf("second run status = %s, want cached", statusOf(second)["build"])
	}
	if runs := strings.Count(h.read("runs.txt"), "x"); runs != 1 {
		t.Fatalf("command ran again on a cached build: %d", runs)
	}
}

func TestChangingAnInputRebuilds(t *testing.T) {
	h := newHarness(t)
	h.write("input.txt", "one")
	targets := []*graph.Target{
		{Name: "build", Inputs: []string{"input.txt"}, Outputs: []string{"out.txt"},
			Command: "cat input.txt > out.txt && echo x >> runs.txt"},
	}
	h.run(targets, nil, 2)
	h.write("input.txt", "two")

	results := h.run(targets, nil, 2)
	if statusOf(results)["build"] != Ran {
		t.Fatalf("status = %s, want ran", statusOf(results)["build"])
	}
	if got := h.read("out.txt"); got != "two" {
		t.Fatalf("output = %q, want two", got)
	}
}

func TestChangingACommandRebuilds(t *testing.T) {
	h := newHarness(t)
	targets := []*graph.Target{
		{Name: "build", Outputs: []string{"out.txt"}, Command: "echo one > out.txt"},
	}
	h.run(targets, nil, 2)

	targets[0].Command = "echo two > out.txt"
	results := h.run(targets, nil, 2)
	if statusOf(results)["build"] != Ran {
		t.Fatalf("status = %s, want ran", statusOf(results)["build"])
	}
	if got := h.read("out.txt"); got != "two\n" {
		t.Fatalf("output = %q", got)
	}
}

func TestChangingAnUpstreamInputRebuildsDependents(t *testing.T) {
	h := newHarness(t)
	h.write("source.txt", "alpha")
	targets := []*graph.Target{
		{Name: "compile", Inputs: []string{"source.txt"}, Outputs: []string{"compiled.txt"},
			Command: "cp source.txt compiled.txt"},
		{Name: "link", Deps: []string{"compile"}, Outputs: []string{"linked.txt"},
			Command: "cp compiled.txt linked.txt && echo x >> links.txt"},
	}
	h.run(targets, nil, 2)
	if links := strings.Count(h.read("links.txt"), "x"); links != 1 {
		t.Fatalf("link ran %d times", links)
	}

	h.write("source.txt", "beta")
	results := h.run(targets, nil, 2)
	statuses := statusOf(results)
	if statuses["compile"] != Ran || statuses["link"] != Ran {
		t.Fatalf("statuses = %v, want both to rebuild", statuses)
	}
	if got := h.read("linked.txt"); got != "beta" {
		t.Fatalf("linked output = %q, want beta", got)
	}
}

func TestFailureSkipsDependents(t *testing.T) {
	h := newHarness(t)
	results := h.run([]*graph.Target{
		{Name: "broken", Outputs: []string{"broken.out"}, Command: "exit 3"},
		{Name: "dependent", Deps: []string{"broken"}, Outputs: []string{"dep.out"}, Command: "echo ran > dep.out"},
		{Name: "independent", Outputs: []string{"ind.out"}, Command: "echo ran > ind.out"},
	}, nil, 2)

	statuses := statusOf(results)
	if statuses["broken"] != Failed {
		t.Fatalf("broken status = %s", statuses["broken"])
	}
	if statuses["dependent"] != Skipped {
		t.Fatalf("dependent status = %s, want skipped", statuses["dependent"])
	}
	if statuses["independent"] != Ran {
		t.Fatalf("independent status = %s, want ran", statuses["independent"])
	}
	for _, r := range results {
		if r.Target == "broken" && r.Err == nil {
			t.Fatal("a failed target has no error")
		}
	}
	if _, err := os.Stat(filepath.Join(h.dir, "dep.out")); err == nil {
		t.Fatal("a skipped target produced its output")
	}
}

func TestCachedOutputsAreRestored(t *testing.T) {
	h := newHarness(t)
	targets := []*graph.Target{
		{Name: "build", Outputs: []string{"out.txt"}, Command: "echo content > out.txt"},
	}
	h.run(targets, nil, 1)
	if err := os.Remove(filepath.Join(h.dir, "out.txt")); err != nil {
		t.Fatal(err)
	}

	results := h.run(targets, nil, 1)
	if statusOf(results)["build"] != Cached {
		t.Fatalf("status = %s, want cached", statusOf(results)["build"])
	}
	if got := h.read("out.txt"); got != "content\n" {
		t.Fatalf("restored output = %q", got)
	}
}

func TestIndependentTargetsRunInParallel(t *testing.T) {
	h := newHarness(t)
	start := time.Now()
	h.run([]*graph.Target{
		{Name: "a", Outputs: []string{"a.out"}, Command: "sleep 0.3 && echo a > a.out"},
		{Name: "b", Outputs: []string{"b.out"}, Command: "sleep 0.3 && echo b > b.out"},
		{Name: "c", Outputs: []string{"c.out"}, Command: "sleep 0.3 && echo c > c.out"},
	}, nil, 3)
	elapsed := time.Since(start)
	t.Logf("three 300ms targets with 3 jobs took %s", elapsed.Round(time.Millisecond))
	if elapsed > 600*time.Millisecond {
		t.Fatalf("independent targets did not run in parallel: %s", elapsed)
	}
}

func TestJobsOfOneIsSerial(t *testing.T) {
	h := newHarness(t)
	start := time.Now()
	h.run([]*graph.Target{
		{Name: "a", Outputs: []string{"a.out"}, Command: "sleep 0.15 && echo a > a.out"},
		{Name: "b", Outputs: []string{"b.out"}, Command: "sleep 0.15 && echo b > b.out"},
	}, nil, 1)
	elapsed := time.Since(start)
	if elapsed < 250*time.Millisecond {
		t.Fatalf("with one job the targets should run one after another, took %s", elapsed)
	}
}

func TestSelectingATargetBuildsOnlyItsDependencies(t *testing.T) {
	h := newHarness(t)
	results := h.run([]*graph.Target{
		{Name: "base", Outputs: []string{"base.out"}, Command: "echo b > base.out"},
		{Name: "wanted", Deps: []string{"base"}, Outputs: []string{"wanted.out"}, Command: "echo w > wanted.out"},
		{Name: "unrelated", Outputs: []string{"unrelated.out"}, Command: "echo u > unrelated.out"},
	}, []string{"wanted"}, 2)

	statuses := statusOf(results)
	if len(results) != 2 {
		t.Fatalf("ran %d targets, want 2: %v", len(results), statuses)
	}
	if _, ok := statuses["unrelated"]; ok {
		t.Fatal("an unrelated target was built")
	}
}

func TestUnknownTargetIsAnError(t *testing.T) {
	h := newHarness(t)
	g, err := graph.New([]*graph.Target{{Name: "a", Command: "true"}})
	if err != nil {
		t.Fatal(err)
	}
	r := &Runner{Graph: g, Cache: h.cache, Jobs: 1, Dir: h.dir}
	if _, err := r.Run([]string{"nope"}); err == nil {
		t.Fatal("selecting an unknown target succeeded")
	}
}

func TestTargetWithoutOutputsAlwaysRuns(t *testing.T) {
	h := newHarness(t)
	targets := []*graph.Target{
		{Name: "sideeffect", Command: "echo x >> side.txt"},
	}
	h.run(targets, nil, 1)
	results := h.run(targets, nil, 1)
	if statusOf(results)["sideeffect"] != Ran {
		t.Fatalf("status = %s, want ran", statusOf(results)["sideeffect"])
	}
	if got := strings.Count(h.read("side.txt"), "x"); got != 2 {
		t.Fatalf("side effect ran %d times, want 2", got)
	}
}

// A failure has to stop the whole chain, not just the targets directly above it.
func TestFailureStopsTheWholeChain(t *testing.T) {
	h := newHarness(t)
	h.write("source.txt", "x")
	results := h.run([]*graph.Target{
		{Name: "compile", Inputs: []string{"source.txt"}, Outputs: []string{"c.out"},
			Command: "exit 3"},
		{Name: "link", Deps: []string{"compile"}, Outputs: []string{"l.out"},
			Command: "echo link > l.out"},
		{Name: "package", Deps: []string{"link"}, Outputs: []string{"p.out"},
			Command: "echo package > p.out"},
	}, []string{"package"}, 2)

	statuses := statusOf(results)
	if statuses["compile"] != Failed {
		t.Fatalf("compile status = %s, want failed", statuses["compile"])
	}
	if statuses["link"] != Skipped {
		t.Fatalf("link status = %s, want skipped", statuses["link"])
	}
	if statuses["package"] != Skipped {
		t.Fatalf("package status = %s, want skipped (its dependency never built)", statuses["package"])
	}
	if h.read("p.out") != "" {
		t.Fatal("package produced an output even though the chain failed")
	}
}

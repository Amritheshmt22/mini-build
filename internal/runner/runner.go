// Package runner executes a build graph: it decides what is ready, runs what it
// must, reuses what it can, and stops cleanly when something fails.
package runner

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Amritheshmt22/mini-build/internal/cache"
	"github.com/Amritheshmt22/mini-build/internal/graph"
)

// Status is what happened to one target.
type Status string

const (
	// Ran means the command executed.
	Ran Status = "ran"
	// Cached means the outputs were restored from the cache instead.
	Cached Status = "cached"
	// Skipped means a dependency failed, so this target could not run.
	Skipped Status = "skipped"
	// Failed means the command ran and returned an error.
	Failed Status = "failed"
)

// Result is the outcome for one target.
type Result struct {
	Target   string
	Status   Status
	Duration time.Duration
	Key      string
	Err      error
}

// Runner holds everything needed to execute a graph.
type Runner struct {
	Graph *graph.Graph
	Cache *cache.Cache
	Jobs  int
	Dir   string
	Log   func(format string, args ...any)
}

// Run executes the named targets and everything they depend on. An empty list
// means every target in the graph.
func (r *Runner) Run(names []string) ([]Result, error) {
	selected, err := r.selectTargets(names)
	if err != nil {
		return nil, err
	}
	if r.Jobs <= 0 {
		r.Jobs = 1
	}
	if r.Log == nil {
		r.Log = func(string, ...any) {}
	}

	var mu sync.Mutex
	results := make(map[string]*Result, len(selected))
	keys := make(map[string]string, len(selected))
	done := make(map[string]chan struct{}, len(selected))
	for _, name := range selected {
		done[name] = make(chan struct{})
	}

	// Only command execution takes a slot. Waiting for dependencies does not,
	// or a deep graph would deadlock with a small Jobs value.
	sem := make(chan struct{}, r.Jobs)
	var wg sync.WaitGroup

	for _, name := range selected {
		target, _ := r.Graph.Get(name)
		wg.Add(1)
		go func(target *graph.Target) {
			defer wg.Done()
			defer close(done[target.Name])

			// Wait for dependencies, in order, and remember their keys.
			depKeys := make([]string, 0, len(target.Deps))
			blocked := ""
			for _, dep := range target.Deps {
				if _, tracked := done[dep]; !tracked {
					continue // dependency outside the selection: already built
				}
				<-done[dep]
				mu.Lock()
				depResult := results[dep]
				depKey := keys[dep]
				mu.Unlock()
				// A skipped dependency blocks just as hard as a failed one.
				// Checking only for Failed let a failure propagate exactly one
				// level: a skipped target reported itself as "not failed", so
				// its own dependents ran against outputs that were never built.
				if depResult != nil && (depResult.Status == Failed || depResult.Status == Skipped) {
					blocked = dep
					break
				}
				depKeys = append(depKeys, depKey)
			}

			if blocked != "" {
				mu.Lock()
				results[target.Name] = &Result{Target: target.Name, Status: Skipped,
					Err: fmt.Errorf("dependency %q did not build", blocked)}
				mu.Unlock()
				r.Log("%-12s skipped (dependency %s did not build)", target.Name, blocked)
				return
			}

			key, err := cache.Key(target.Command, r.resolveAll(target.Inputs), depKeys)
			if err != nil {
				mu.Lock()
				results[target.Name] = &Result{Target: target.Name, Status: Failed, Err: err}
				mu.Unlock()
				return
			}

			mu.Lock()
			keys[target.Name] = key
			mu.Unlock()

			// A target with no declared outputs has nothing to store, so it is
			// always run. Caching it would mean "never run again", which is
			// wrong for a target whose effect is somewhere else.
			if len(target.Outputs) > 0 && r.Cache.Has(key) {
				if _, err := r.Cache.Restore(key); err == nil {
					mu.Lock()
					results[target.Name] = &Result{Target: target.Name, Status: Cached, Key: key}
					mu.Unlock()
					r.Log("%-12s cached", target.Name)
					return
				}
				// A broken cache entry is not fatal: fall through and rebuild.
				r.Log("%-12s cache entry unreadable, rebuilding", target.Name)
			}

			sem <- struct{}{}
			start := time.Now()
			err = r.execute(target)
			duration := time.Since(start)
			<-sem

			if err != nil {
				mu.Lock()
				results[target.Name] = &Result{Target: target.Name, Status: Failed, Key: key, Duration: duration, Err: err}
				mu.Unlock()
				r.Log("%-12s failed in %s: %s", target.Name, duration.Round(time.Millisecond), firstLine(err))
				return
			}

			if len(target.Outputs) > 0 {
				if err := r.Cache.Store(key, r.resolveAll(target.Outputs)); err != nil {
					mu.Lock()
					results[target.Name] = &Result{Target: target.Name, Status: Failed, Key: key, Duration: duration, Err: err}
					mu.Unlock()
					r.Log("%-12s could not cache outputs: %v", target.Name, err)
					return
				}
			}

			mu.Lock()
			results[target.Name] = &Result{Target: target.Name, Status: Ran, Key: key, Duration: duration}
			mu.Unlock()
			r.Log("%-12s ran in %s", target.Name, duration.Round(time.Millisecond))
		}(target)
	}
	wg.Wait()

	out := make([]Result, 0, len(results))
	for _, name := range r.Graph.Order() {
		if res, ok := results[name]; ok {
			out = append(out, *res)
		}
	}
	// Targets outside the graph order (should not happen) are appended sorted,
	// so nothing is silently dropped from the report.
	if len(out) != len(results) {
		seen := make(map[string]bool, len(out))
		for _, res := range out {
			seen[res.Target] = true
		}
		extra := make([]string, 0)
		for name := range results {
			if !seen[name] {
				extra = append(extra, name)
			}
		}
		sort.Strings(extra)
		for _, name := range extra {
			out = append(out, *results[name])
		}
	}
	return out, nil
}

// firstLine keeps a failing compiler's output readable in the live log; the
// whole error is still reported in the summary and in Result.Err.
func firstLine(err error) string {
	s := err.Error()
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// resolve turns a path from the build file into a path on disk.
//
// Paths in a build file are relative to the build directory, not to whatever
// directory the build happened to be started from. Getting this wrong is silent
// and expensive: the first version hashed input paths against the process's own
// working directory, so every input looked missing, every key was the same, and
// a change to a source file would never have invalidated anything.
func (r *Runner) resolve(path string) string {
	if r.Dir == "" || filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(r.Dir, path)
}

func (r *Runner) resolveAll(paths []string) []string {
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = r.resolve(p)
	}
	return out
}

// execute runs one target's command.
func (r *Runner) execute(t *graph.Target) error {
	cmd := exec.Command("sh", "-c", t.Command)
	if r.Dir != "" {
		cmd.Dir = r.Dir
	}
	output, err := cmd.CombinedOutput()
	if err != nil {
		trimmed := strings.TrimSpace(string(output))
		if trimmed != "" {
			return fmt.Errorf("%w: %s", err, trimmed)
		}
		return err
	}
	return nil
}

// selectTargets resolves names to the set to run: the named targets plus every
// dependency, transitively.
func (r *Runner) selectTargets(names []string) ([]string, error) {
	if len(names) == 0 {
		return r.Graph.Order(), nil
	}

	seen := make(map[string]bool)
	var visit func(string) error
	visit = func(name string) error {
		if seen[name] {
			return nil
		}
		target, ok := r.Graph.Get(name)
		if !ok {
			return fmt.Errorf("no such target: %q", name)
		}
		seen[name] = true
		for _, dep := range target.Deps {
			if err := visit(dep); err != nil {
				return err
			}
		}
		return nil
	}
	for _, name := range names {
		if err := visit(name); err != nil {
			return nil, err
		}
	}

	out := make([]string, 0, len(seen))
	for _, name := range r.Graph.Order() {
		if seen[name] {
			out = append(out, name)
		}
	}
	return out, nil
}

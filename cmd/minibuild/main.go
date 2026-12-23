// Command minibuild runs a build graph described by a JSON build file.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/Amritheshmt22/mini-build/internal/cache"
	"github.com/Amritheshmt22/mini-build/internal/graph"
	"github.com/Amritheshmt22/mini-build/internal/runner"
)

func main() {
	fs := flag.NewFlagSet("minibuild", flag.ExitOnError)
	buildFile := fs.String("f", "build.json", "build file to run")
	dir := fs.String("dir", ".", "directory the build runs in")
	cacheDir := fs.String("cache", ".minibuild", "cache directory, relative to -dir")
	jobs := fs.Int("j", runtime.NumCPU(), "number of targets to run at once")
	list := fs.Bool("list", false, "print the target order and exit")
	quiet := fs.Bool("q", false, "only print the summary")
	fs.Parse(os.Args[1:])

	if err := run(*buildFile, *dir, *cacheDir, *jobs, *list, *quiet, fs.Args()); err != nil {
		fmt.Fprintln(os.Stderr, "minibuild:", err)
		os.Exit(1)
	}
}

func run(buildFile, dir, cacheDir string, jobs int, list, quiet bool, targets []string) error {
	path := buildFile
	if !strings.HasPrefix(path, "/") {
		path = dir + "/" + buildFile
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var bf graph.BuildFile
	if err := json.Unmarshal(raw, &bf); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	g, err := graph.New(bf.Targets)
	if err != nil {
		return err
	}

	if list {
		for _, name := range g.Order() {
			t, _ := g.Get(name)
			fmt.Printf("%-16s deps=%v inputs=%v outputs=%v\n", name, t.Deps, t.Inputs, t.Outputs)
		}
		return nil
	}

	cachePath := cacheDir
	if !strings.HasPrefix(cachePath, "/") {
		cachePath = dir + "/" + cacheDir
	}
	c, err := cache.New(cachePath)
	if err != nil {
		return err
	}

	logf := func(format string, args ...any) {
		if !quiet {
			fmt.Printf("  "+format+"\n", args...)
		}
	}

	r := &runner.Runner{Graph: g, Cache: c, Jobs: jobs, Dir: dir, Log: logf}

	start := time.Now()
	results, err := r.Run(targets)
	if err != nil {
		return err
	}
	elapsed := time.Since(start)

	ran, cached, skipped, failed := 0, 0, 0, 0
	for _, res := range results {
		switch res.Status {
		case runner.Ran:
			ran++
		case runner.Cached:
			cached++
		case runner.Skipped:
			skipped++
		case runner.Failed:
			failed++
		}
	}

	fmt.Printf("\n%d targets: %d ran, %d cached, %d skipped, %d failed in %s\n",
		len(results), ran, cached, skipped, failed, elapsed.Round(time.Millisecond))

	if failed > 0 {
		for _, res := range results {
			if res.Status == runner.Failed {
				fmt.Printf("  %s: %v\n", res.Target, res.Err)
			}
		}
		return fmt.Errorf("%d target(s) failed", failed)
	}
	return nil
}

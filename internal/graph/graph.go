// Package graph is the dependency graph of a build: targets, what each one
// needs, and the order they can run in.
//
// A build system is a graph algorithm with a shell attached. Everything hard
// about it is here: knowing the order, refusing to run a cycle, and telling the
// scheduler which targets are ready at any moment.
package graph

import (
	"fmt"
	"sort"
)

// Target is one unit of work.
type Target struct {
	Name    string   `json:"name"`
	Deps    []string `json:"deps"`    // other targets that must finish first
	Inputs  []string `json:"inputs"`  // files whose content affects the result
	Outputs []string `json:"outputs"` // files the command produces
	Command string   `json:"command"`
}

// Graph is a validated set of targets.
type Graph struct {
	targets map[string]*Target
	order   []string
}

// BuildFile is the on-disk form.
type BuildFile struct {
	Targets []*Target `json:"targets"`
}

// New validates a list of targets and computes a run order.
func New(targets []*Target) (*Graph, error) {
	g := &Graph{targets: make(map[string]*Target, len(targets))}
	for _, t := range targets {
		if t.Name == "" {
			return nil, fmt.Errorf("a target has no name")
		}
		if _, exists := g.targets[t.Name]; exists {
			return nil, fmt.Errorf("duplicate target %q", t.Name)
		}
		if t.Command == "" {
			return nil, fmt.Errorf("target %q has no command", t.Name)
		}
		g.targets[t.Name] = t
	}
	for _, t := range targets {
		for _, dep := range t.Deps {
			if _, ok := g.targets[dep]; !ok {
				return nil, fmt.Errorf("target %q depends on unknown target %q", t.Name, dep)
			}
		}
	}
	order, err := g.topologicalOrder()
	if err != nil {
		return nil, err
	}
	g.order = order
	return g, nil
}

// Get returns a target by name.
func (g *Graph) Get(name string) (*Target, bool) {
	t, ok := g.targets[name]
	return t, ok
}

// Targets returns every target in name order, for stable output.
func (g *Graph) Targets() []*Target {
	names := make([]string, 0, len(g.targets))
	for name := range g.targets {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]*Target, len(names))
	for i, name := range names {
		out[i] = g.targets[name]
	}
	return out
}

// Order returns a valid run order.
func (g *Graph) Order() []string { return g.order }

// topologicalOrder is Kahn's algorithm: repeatedly take a target whose
// dependencies are all already taken.
//
// It also gives cycle detection for free. If the loop finishes with targets
// left over, every remaining target has an unmet dependency, which can only
// happen inside a cycle, and the leftover set is the cycle to report.
func (g *Graph) topologicalOrder() ([]string, error) {
	remaining := make(map[string]int, len(g.targets))
	dependents := make(map[string][]string, len(g.targets))
	for name, t := range g.targets {
		remaining[name] = len(t.Deps)
		for _, dep := range t.Deps {
			dependents[dep] = append(dependents[dep], name)
		}
	}

	ready := make([]string, 0, len(g.targets))
	for name, count := range remaining {
		if count == 0 {
			ready = append(ready, name)
		}
	}
	sort.Strings(ready)

	order := make([]string, 0, len(g.targets))
	for len(ready) > 0 {
		name := ready[0]
		ready = ready[1:]
		order = append(order, name)

		next := dependents[name]
		sort.Strings(next)
		for _, dep := range next {
			remaining[dep]--
			if remaining[dep] == 0 {
				ready = append(ready, dep)
				sort.Strings(ready)
			}
		}
	}

	if len(order) != len(g.targets) {
		stuck := make([]string, 0)
		for name, count := range remaining {
			if count > 0 {
				stuck = append(stuck, name)
			}
		}
		sort.Strings(stuck)
		return nil, fmt.Errorf("dependency cycle among: %v", stuck)
	}
	return order, nil
}

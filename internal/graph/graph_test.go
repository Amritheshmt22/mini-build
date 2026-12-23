package graph

import (
	"strings"
	"testing"
)

func target(name string, deps ...string) *Target {
	return &Target{Name: name, Deps: deps, Command: "true"}
}

func TestOrderRespectsDependencies(t *testing.T) {
	g, err := New([]*Target{
		target("link", "compile", "assets"),
		target("compile", "generate"),
		target("generate"),
		target("assets"),
	})
	if err != nil {
		t.Fatal(err)
	}
	position := map[string]int{}
	for i, name := range g.Order() {
		position[name] = i
	}
	if position["generate"] > position["compile"] {
		t.Fatalf("generate must run before compile: %v", g.Order())
	}
	if position["compile"] > position["link"] || position["assets"] > position["link"] {
		t.Fatalf("link must run last: %v", g.Order())
	}
}

func TestOrderIsStable(t *testing.T) {
	// Independent targets must come out in a deterministic order, or a build
	// log cannot be compared between runs.
	makeGraph := func() []string {
		g, err := New([]*Target{target("c"), target("a"), target("b")})
		if err != nil {
			t.Fatal(err)
		}
		return g.Order()
	}
	first := makeGraph()
	for i := 0; i < 20; i++ {
		got := makeGraph()
		if strings.Join(got, ",") != strings.Join(first, ",") {
			t.Fatalf("order changed between runs: %v then %v", first, got)
		}
	}
	if strings.Join(first, ",") != "a,b,c" {
		t.Fatalf("order = %v, want a,b,c", first)
	}
}

func TestCycleIsDetected(t *testing.T) {
	_, err := New([]*Target{
		target("a", "b"),
		target("b", "c"),
		target("c", "a"),
	})
	if err == nil {
		t.Fatal("a cycle was accepted")
	}
	if !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("wrong error: %v", err)
	}
	for _, name := range []string{"a", "b", "c"} {
		if !strings.Contains(err.Error(), name) {
			t.Fatalf("error does not name %q: %v", name, err)
		}
	}
}

func TestSelfDependencyIsACycle(t *testing.T) {
	if _, err := New([]*Target{target("a", "a")}); err == nil {
		t.Fatal("a target depending on itself was accepted")
	}
}

func TestValidation(t *testing.T) {
	cases := []struct {
		name    string
		targets []*Target
		want    string
	}{
		{"unknown dependency", []*Target{target("a", "nope")}, "unknown target"},
		{"duplicate name", []*Target{target("a"), target("a")}, "duplicate"},
		{"missing name", []*Target{{Command: "true"}}, "no name"},
		{"missing command", []*Target{{Name: "a"}}, "no command"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := New(c.targets)
			if err == nil {
				t.Fatalf("%s was accepted", c.name)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error = %v, want it to mention %q", err, c.want)
			}
		})
	}
}

func TestTargetsAreSortedByName(t *testing.T) {
	g, err := New([]*Target{target("z"), target("m"), target("a")})
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, tg := range g.Targets() {
		names = append(names, tg.Name)
	}
	if strings.Join(names, ",") != "a,m,z" {
		t.Fatalf("targets = %v", names)
	}
}

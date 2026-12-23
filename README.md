# mini-build

A small build system in Go. You describe what depends on what in a JSON file, and it works out
the order, runs the commands in parallel, and skips anything whose inputs have not changed since
the last successful build.

It is the idea behind `make`, `ninja` and `bazel` cut down to something you can read in one
sitting: a dependency graph, a content-addressed cache, and a scheduler that respects both.

```
$ minibuild -f build.json -dir examples
  compile-util ran in 12ms
  compile-main ran in 13ms
  link         ran in 12ms
  package      ran in 2ms

4 targets: 4 ran, 0 cached, 0 skipped, 0 failed in 27ms

$ minibuild -f build.json -dir examples      # nothing changed
  compile-main cached
  compile-util cached
  link         cached
  package      cached

4 targets: 0 ran, 4 cached, 0 skipped, 0 failed in 1ms
```

## What it does

- **Ordering.** Targets name their dependencies. The graph is checked for cycles and duplicate
  names before anything runs, and targets are launched as soon as their own dependencies are done,
  not in waves.
- **Caching.** Each target gets a key: a hash of its command, the contents of its declared inputs,
  and the keys of its dependencies. If an entry for that key is in the cache, the stored outputs
  are copied back and the command never runs. A change to a source file changes its hash, which
  changes every key downstream, so exactly the affected targets rebuild.
- **Parallelism.** `-j` sets how many commands may run at once. Waiting on a dependency does not
  take a slot, so a deep graph cannot deadlock with a small `-j`.
- **Failure handling.** A failed command stops its whole chain. Everything above it is reported as
  skipped rather than run against outputs that were never built.
- **Honest status.** Every target ends as `ran`, `cached`, `skipped` or `failed`, with a duration,
  and the process exits non-zero if anything failed.

## How it works

Three packages, each with its own tests:

```
internal/graph   parse and validate the build file, topological order
internal/cache   content-addressed store on disk: put, get, restore
internal/runner  scheduling, parallelism, failure propagation
cmd/minibuild    the command line
```

**The graph** (`internal/graph`) does a depth-first walk to produce a topological order and reports
a cycle as an error naming the targets in it, rather than looping forever or silently dropping a
target. Unknown dependencies are rejected at load time, not halfway through a build.

**The cache** (`internal/cache`) keeps one directory per key:

```
.minibuild/
  <key>/
    meta.json        command, key, and the output paths with their sizes
    files/0, files/1 ...
```

`Store` copies each output in and records its size. `Restore` copies them back to the paths they
came from. An entry is only written after the command exits zero, so a half-finished build is never
cached. A damaged entry is treated as a miss and rebuilt instead of failing the build.

**The runner** (`internal/runner`) starts one goroutine per target. Each waits on its dependencies'
channels, then either restores from the cache or takes a job slot and runs `sh -c <command>` with
the build directory as the working directory. The cache key is computed before the run so that
dependents can be keyed off it even when the target itself was a cache hit.

## Build file format

```json
{
  "targets": [
    {
      "name": "compile-main",
      "inputs": ["src/main.c"],
      "outputs": ["build/main.o"],
      "command": "mkdir -p build && cc -c -o build/main.o src/main.c"
    },
    {
      "name": "link",
      "deps": ["compile-main", "compile-util"],
      "outputs": ["build/app"],
      "command": "cc -o build/app build/main.o build/util.o"
    }
  ]
}
```

| field | meaning |
| --- | --- |
| `name` | unique target name |
| `command` | shell command, run with the build directory as its working directory |
| `deps` | targets that must finish first |
| `inputs` | files whose contents are part of the cache key |
| `outputs` | files saved on success and restored on a cache hit |

A target with no `outputs` is always run. There is nothing to store, and caching it would mean
"never run again", which is wrong for a target whose effect is somewhere else, like deploying.

## Run it

```bash
go build -o minibuild ./cmd/minibuild

./minibuild -f build.json -dir examples -list   # print the order and each target's fields
./minibuild -f build.json -dir examples         # build everything
./minibuild -f build.json -dir examples link    # build only what link needs
```

| flag | default | meaning |
| --- | --- | --- |
| `-f` | `build.json` | build file, relative to `-dir` |
| `-dir` | `.` | directory commands run in |
| `-cache` | `.minibuild` | cache directory, relative to `-dir` |
| `-j` | CPU count | how many commands may run at once |
| `-list` | off | print the target order and exit |
| `-q` | off | print only the summary line |

The example builds a two-file C program through four targets (two compiles, a link, a tar), so the
whole pipeline including the cache can be seen in a few seconds.

```bash
go test ./...          # 25 tests
go test -race ./...    # also clean
```

## Real output

Touching one source file rebuilds that file's target and everything downstream of it, and nothing
else:

```
$ echo "/* touched */" >> examples/src/util.c
$ minibuild -f build.json -dir examples
  compile-main cached
  compile-util ran in 12ms
  link         ran in 13ms
  package      ran in 2ms

4 targets: 3 ran, 1 cached, 0 skipped, 0 failed in 28ms
```

Breaking that same file stops the chain:

```
$ echo "this is not C" >> examples/src/util.c
$ minibuild -f build.json -dir examples
  compile-main cached
  compile-util failed in 7ms: exit status 1: src/util.c:4:1: error: unknown type name 'this'
  link         skipped (dependency compile-util did not build)
  package      skipped (dependency link did not build)

4 targets: 0 ran, 1 cached, 2 skipped, 1 failed in 7ms
minibuild: 1 target(s) failed
$ echo $?
1
```

Parallelism, with 40 independent targets that each sleep 100 ms (`-q`, cold cache each time):

| `-j` | wall time | speedup |
| --- | --- | --- |
| 1 | 4.113s | 1.0x |
| 4 | 1.040s | 4.0x |
| 8 | 0.527s | 7.8x |
| 16 | 0.322s | 12.8x |

## Two bugs this caught in itself

Both were found by running the thing, not by reading it.

**1. The cache key hashed the wrong paths.** Paths in a build file are relative to the build
directory. The first version hashed inputs relative to whatever directory `minibuild` was started
from. Every input then looked missing, every target got the same "missing input" hash, and a change
to a source file would never have invalidated anything: the build would have reported `cached` on
stale output forever. Six tests failed on the first run with `output out.txt: open out.txt: no such
file or directory`, which is what a wrong working directory looks like from the cache's side. The
fix is a `resolve` helper that joins every input and output path onto the build directory, plus a
comment saying why, because the failure mode is silent.

**2. A failure only stopped one level.** The scheduler checked whether a dependency was `failed`
but not whether it was `skipped`. So a three-target chain `compile -> link -> package` failed at
`compile`, skipped `link`, and then ran `package` anyway against a binary that did not exist. The
first version of the test suite did not catch it either, because every failure test had only one
level. The fix treats `skipped` as blocking too, and `TestFailureStopsTheWholeChain` now pins it.

## Limits

- No glob patterns and no output-based discovery: inputs and outputs are listed by hand.
- The cache is never pruned. A real build system needs a size budget and eviction.
- No timestamps are consulted at all, so a clock skew cannot cause a missed rebuild. The other side
  of that is that a change to a tool outside the declared inputs (a compiler upgrade, say) is not
  noticed unless it is listed as an input.
- `outputs` must be files; a target that writes a whole directory tree is not handled.
- The cache key does not include the environment, so `CFLAGS`-style changes are invisible to it.

## What I learned

- Hashing inputs is easy; getting the *paths* right is where the bug was. The interesting failure
  modes in a cache are all quiet: it does not crash, it just keeps serving old bytes.
- Propagating failure is a two-word fix (`|| skipped`) and the test that catches it needs three
  targets, not two. Testing one level deep hid the bug completely.
- Computing the key before the run is what makes the cache compose: dependents need their
  dependency's key whether that dependency ran or was restored, so the key cannot be an output of
  the run.
- Channels plus a semaphore got parallel scheduling without a scheduler loop: each goroutine waits
  for its own dependencies and the semaphore does the throttling.

## AI assistance

This project was built with an AI coding agent (Instinct), directed and reviewed by
Amrithesh Mt: the design, the build file format, the tests and this README were produced in a
session with the agent, and the output above is copied from real runs of the code in this
repository. It is not a copy of an existing project. The two bugs described above were real
failures hit while building it, kept in the README instead of being tidied away.

---
name: mygostack-oracles
description: Author, audit, and maintain Go-native model-based Oracles (*_oracle_test.go) in MyGo Stack using internal/oracle, testing.F, and testing/synctest. Use whenever adding stateful features, fixing bugs Oracle-First (RED -> fix -> GREEN), or modifying owned packages in mygostack.
---

# MyGo Stack Model-Based Oracles (`internal/oracle`)

An Oracle encodes an explicit behavioral **Law**, generates multi-step operation histories (`testing.F` + deterministic `ChaCha8` campaigns), drives the real public API, and compares recorded public observations against a small, pure **Independent Reference Model**. Oracles serve as executable decision memory so optimizations and refactors never silently break subtle invariants.

## 1. Non-Negotiable Architecture & Dependency Rules

1. **Zero `go.mod` Pollution**: Never add third-party test libraries (`rapid`, `gopter`, `testify`) to `go.mod`. Import only `github.com/Cyenoch/mygostack/internal/oracle`, `github.com/egoist/mygo/...`, the package under test, and the Go 1.27 standard library.
2. **Zero Reflection & Zero Regexp**: Never import `reflect` or `regexp` in `internal/oracle` or `*_oracle_test.go`. Use `oracle.Differs`, `oracle.DiffersSlice`, `oracle.DiffersFunc`, and explicit typed `FormatOp` / `DigestObs` functions.
3. **Strict WASM Isolation**: Only `*_oracle_test.go` files may import `internal/oracle`. Production `*.go` files must never import `internal/oracle`, `testing`, or `testing/synctest`.
4. **100% English**: Keep all law blocks, comments, state names, calibration names, and test identifiers in crisp English.

## 2. Five Distinguishable Oracle Responsibilities

Every `*_oracle_test.go` file separates five roles inside `oracle.Property[Op, Obs, Expected]`:

1. **`Law` (`ID`, `Statement`, `Authority`, `Limits`) + File Law Block**:
   - Open every `*_oracle_test.go` file with a succinct prose law block naming what public entry points the file owns and a 3-5 line `call // -> result` contract overview.
   - **Production output is evidence, never authority.** Cite GoDoc contracts, RFC sections, or explicit owner decisions (`Decision by <Name>, YYYY-MM-DD: <rule>`). Never copy buggy production behavior into a model ("model hacking"); isolate undecided edge cases in `Limits` and ask the owner.
2. **Independent Reference `Model` (`oracle.FoldModel` or pure slice function)**:
   - Compute expected outputs the naive, obvious way (e.g., plain ordered slice or `map` recomputed from scratch) in 20-50 lines.
   - Never call or duplicate production's optimized incremental/index/trie/memoization machinery inside `Model`.
   - `Model` must be pure and total over every prefix of `[]Op`.
3. **Plain-Data Histories & Declared Reach (`States` + `Constructed`)**:
   - Represent operations as a flat value struct `Op` (discriminated union via `Kind` enum) decoded from `*oracle.ByteStream`.
   - Random bytes explore *around* edge states; they do not reliably *reach* multi-step corners. Declare every critical boundary condition in `States` and provide a `Constructed` builder that deterministically enters it.
   - Pair every `TestOracle_<Name>(t *testing.T)` (`prop.RunTest(t)`) with `FuzzOracle_<Name>(f *testing.F)` (`prop.RunFuzz(f)`).
4. **`Driver` & Virtual-Clock Concurrency (`SyncTest` + `GatePool`)**:
   - Exercise real public APIs and record public facts via `observe(step, checkpoint, plainValue)`.
   - **Drivers never call `t.Fatal` or `t.Error`**; record errors/states as observations so `Check` judges prefix violations first and `shrinkOps` can run hundreds of reduction probes cleanly.
   - Set `SyncTest: true` for concurrent/timed packages (`query`, `fsm`, `pace`, `db`, headless `form`) to run inside `testing/synctest` bubbles (`env.Advance(d)`, `env.Settle()`, `env.NewGatePool()`). Any leaked goroutine or deadlock panics the bubble and shrinks automatically under `no-leaked-goroutines`.
   - Keep `ui.Tester` / `apptest` window-loop drivers outside `synctest` (`SyncTest: false`), driving virtual frame time via `tt.Advance(d)` and asserting clean reactive hygiene (`OwnedWrites`, `Untracked`, `StaticEffects`).
5. **`Check` & Mandatory `Calibrations`**:
   - `Check` is the sole place returning `oracle.Verdict` (`oracle.OK()` or `oracle.Violate(...)`).
   - Every property must include at least one `Calibration` (`Corrupt` trace or `MutantDriver`) bound to a clean `Constructed` or `Fixed` history, proving `Check` rejects a plausible wrong result under the exact `Law.ID`.

## 3. Oracle-First Bug-Fixing Workflow (`RED -> fix -> GREEN`)

Whenever a bug is reported or discovered by probes/fuzzing:

1. **RED First**: Encode the violated contract in the owning `oracle.Property` (adding a `Constructed` or `Fixed` witness if needed) and run `go test` on **unchanged** production code. Capture the shrunken minimal Go counterexample.
2. **Minimal Production Fix**: Fix the root cause in production code without weakening `Law`, `Model`, `Check`, or generator domain.
3. **GREEN + Regression Pin**: Pin the minimal shrunken witness in `Property.Fixed`, rerun `go test -race` and bounded `go test -fuzz=FuzzOracle -fuzztime=5s`, and verify WASM `go list -deps` hygiene.

## 4. Disk-Clean AST Mutant-Schemata Gap Audit (`internal/cmd/oraclegaps`)

Whenever adding or changing stateful runtime logic, audit Oracle sensitivity with the zero-disk-write `-overlay` mutant runner:

```sh
GOWORK=off go run ./internal/cmd/oraclegaps -pkg ./<package>
```

Inspect any `survived` or unexpected `branch-never-taken` / `unreached` sites and close genuine behavioral gaps via `Constructed` reach or stronger `Check` projections without copying production shortcuts into `Model`.

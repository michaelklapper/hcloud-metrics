---
paths:
  - "**/*.go"
---

# Write Go the way Effective Go describes

All Go in this repository follows https://go.dev/doc/effective_go. Read it
when in doubt; the points below are the ones that come up here. Tools enforce
some of them (`make check`); the rest are on you.

## Formatting and comments

- gofmt decides layout. Never hand-align or argue with it.
- Every exported name has a doc comment that starts with the name and is a
  full sentence: `// Token returns the stored token for project.`
- Every package has a package comment (`// Package store keeps …`), in one
  file only.
- Comments say why, not what the next line obviously does.

## Names

- Package names: short, lower case, one word, no underscores (`store`,
  `syncer`). Do not repeat the package in exported names: `store.Open`, not
  `store.OpenStore`.
- MixedCaps, never underscores. Initialisms keep one case: `ID`, `URL`,
  `HTTP`, `serverID`, `CloudBase`.
- Getters have no `Get`: `Token()`, not `GetToken()`. One-method interfaces
  end in `-er` (`Reader`, `Writer`).
- The shorter the scope, the shorter the name: `i`, `s`, `c` in a few lines;
  descriptive names for package-level identifiers.

## Control flow

- Handle the error and return early; keep the happy path unindented. No
  `else` after a `return`.
- Use the `if v, err := f(); err != nil {` form when `v` is needed only there.
- Prefer `switch` with no expression to long `if`/`else if` chains.
- `for … range` for slices, maps, strings and channels.

## Functions and data

- Return `(value, error)`; errors are the last result. Name results only when
  it documents them.
- Use `defer` to release what was just acquired (`defer f.Close()`,
  `defer rows.Close()`, `defer cancel()`).
- Make the zero value useful (`selector.Selector{}` matches everything).
- Composite literals over field-by-field setup. `make` for slices, maps and
  channels; `new` rarely.
- Accept interfaces, return concrete types. Define an interface where it is
  used, not next to its implementation, and only when there are two uses.

## Errors

- Error strings are lower case, without a trailing period, and say what
  failed: `fmt.Errorf("open %s: %w", path, err)`.
- Wrap with `%w` to keep the cause; compare with `errors.Is` / `errors.As`,
  never with `==` on a wrapped error or by matching text.
- Messages for the user say what to do next (see `describeErr`,
  `keychainErr`).
- `panic` only for programmer errors that cannot happen; never for input,
  network or API failures. No `recover` to hide bugs.

## Concurrency

- Share memory by communicating; when a mutex is simpler, use it and keep it
  next to the data it guards.
- Every goroutine has a clear end: a `context.Context` or a closed channel.
- Pass `ctx` as the first parameter; never store it in a struct.

## Project-specific

- Only `GET` reaches Hetzner (`internal/hetzner/client.go`). Never add another
  HTTP method.
- Tokens stay inside `internal/creds`; never log, print or wrap one in an
  error.
- Tests come first (red, then green) and run with `go test -race`.

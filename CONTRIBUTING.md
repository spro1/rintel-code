# Contributing

[한국어](CONTRIBUTING.ko.md)

Issues and pull requests are welcome, from a typo to a new language. This page says how to get set up, what a change
must keep true, and how it gets merged.

## Ways to help

- **Report a wrong answer.** A missing or wrong caller, a false finding, a crash. The smallest code that shows it is
  worth more than a long description. Use the *Bug report* template.
- **Ask for a language or framework.** Use the *Language or framework* template with a small example of the pattern.
- **Pick an issue.** Issues labelled [`good first issue`](https://github.com/spro1/rintel-code/labels/good%20first%20issue)
  are small and self-contained; [`help wanted`](https://github.com/spro1/rintel-code/labels/help%20wanted) are
  bigger. Say in the issue that you are on it, so two people do not do the same work.
- **Improve the docs.** English and Korean pages are kept in step; changing one without the other is fine, say so in
  the pull request and someone will follow up.
- **Questions and ideas** go to [Discussions](https://github.com/spro1/rintel-code/discussions).

## Set up

You need Go (the version in `go.mod`) and Node.js 18+. To run every language's tests, also a JDK 17+, Python 3.8+ and,
optionally, a .NET SDK; a language's tests are skipped when its toolchain is missing, so install the ones your change
touches. [docs/install.md](docs/install.md) has the commands per system.

```sh
git clone https://github.com/<you>/rintel-code && cd rintel-code
make build && ./rintel doctor   # builds ./rintel and shows which toolchains it found
make test                       # go vet + go test ./...
```

Try a change on a real repository with `./rintel stats`, `./rintel callers <name>` or `./rintel report --open` in
that repository.

## Before you send a change

```sh
gofmt -l cmd   # must print nothing
make test      # go vet + go test
make vuln      # govulncheck must print "No vulnerabilities found."
make notices   # only when a dependency changed; CI fails if THIRD_PARTY_NOTICES is out of date
```

Add a test for what you changed. Most tests scan a fixture under `cmd/rintel/testdata/` and query the index, so a
new case is usually a few lines in a fixture and an assertion on an edge or a symbol.

## What a change must keep true

- **Incremental equals full.** After any edit, an incremental scan must give exactly what a full scan gives. The
  `equalAfter` tests check this for each language; add a step there when you add a kind of relation.
- **Nothing from the analyzed repository runs, and nothing is downloaded.** No build tool, no package script, no
  import of the analyzed code. See [SECURITY.md](SECURITY.md) for the full list.
- **Facts and inferences stay apart.** A relation not established by the language's own resolution is `heuristic`
  and names its rule; what cannot be resolved is recorded as unresolved with a reason, not dropped.
- **IDs are stable.** A symbol's ID is the same whichever adapter produced it (for example Java with or without a
  JDK), because baselines, links and agents keep them.
- **Dependencies** are added only when the standard library cannot do the job, and only in versions with no known
  vulnerabilities.

## Layout

| Path | What is there |
|---|---|
| `cmd/rintel/` | the CLI, the scanner, the SQLite index, queries, metrics, checks, the MCP server and the report |
| `cmd/rintel/goadapter.go` | the Go adapter (in-process, `go/types`) |
| `cmd/rintel/adapter/` | adapters run as separate processes: Java (`Adapter.java`), TypeScript (`ts-adapter.js`), Python (`py_adapter.py`), Kotlin and C# compiler tiers, and the bundled TypeScript and tree-sitter archives |
| `cmd/rintel/adapter/tree-adapter.js` | the tree-sitter reader shared by every syntax-level language |
| `cmd/rintel/adapter/tree/<lang>.js` | one module per language: how its declarations, calls and control flow look in its grammar |
| `cmd/rintel/testdata/` | one small fixture repository per language |
| `docs/` | guides (English, `docs/ko/` Korean) and the website served by GitHub Pages |
| `skills/`, `.claude-plugin/`, `hooks/` | the Claude Code plugin |

Every adapter writes the same JSON Lines IR (symbols, references, unresolved places, file metrics); the Go core knows
no language. [cmd/rintel/adapter/README.md](cmd/rintel/adapter/README.md) describes the adapters and the bundled
third-party code.

## Adding a language

A language with a tree-sitter grammar is mostly one file:

1. Bundle its grammar: the `.wasm` from the grammar's npm package goes into `tree-sitter-0.27.2.tar.gz` under
   `grammars/`, its licence under `licenses/`, and its package and tarball hash into `manifest.json`, `NOTICE` and the
   table in `cmd/rintel/adapter/README.md`. It must be MIT or similarly permissive and load in web-tree-sitter 0.27.
2. Write `cmd/rintel/adapter/tree/<lang>.js`. `kotlin.js` is the reference: `declare` (classes, functions, fields),
   `call`, `block` and `control` are required, the rest are optional hooks. Compare nodes by `.id`, never with `===`.
3. Map its extensions to the `tree` family in `scan.go` (`analyzedLanguages`) and `adapters.go` (`family`).
4. Add a fixture `cmd/rintel/testdata/<x>demo/` (two packages, an interface and an implementation, a constructor
   call, a call across packages, one method with branches and a loop) and `cmd/rintel/tree_<lang>_test.go` that
   asserts the key edges with their evidence, one method's complexity and the start of one flow.
5. Measure it on two or three real open-source projects with `rintel stats` and put the numbers in the pull request.

## Pull requests

- One topic per pull request. Small ones are reviewed fastest.
- CI (`.github/workflows/ci.yml`) must pass: vet, tests with every toolchain, govulncheck, third-party notices.
- Commit messages are a short sentence in the imperative saying what changes for the user, e.g. "Resolve Kotlin
  calls with the Kotlin compiler from the cache". Explain the why in the body when it is not obvious.
- Add a line to `CHANGELOG.md` under *Unreleased* when users would notice the change.
- A deliberate simplification is marked with a `shortcut:` comment that says what the limit is and when to replace it.
- By sending a pull request you agree that your contribution is licensed under the [Apache License 2.0](LICENSE).

## Releases

Maintainers release by pushing a tag: `git tag v0.x.y && git push origin v0.x.y`. The `release` workflow tests the
tagged commit, builds the archives for every system with `make dist` and publishes them with their SHA-256 sums.

## Conduct

Be kind and assume good faith; see [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md). Security problems are reported
privately, as [SECURITY.md](SECURITY.md) explains, never in a public issue.

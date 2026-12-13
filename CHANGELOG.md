# Changelog

Notable changes to rintel. Versions follow [semantic versioning](https://semver.org); before 1.0, a minor version
may change behavior.

## Unreleased

### Added

- `check --vulns` reads `yarn.lock` (yarn 1 and 2+) and `pnpm-lock.yaml` (lockfile 5 to 9). Packages from a private
  registry, workspaces, and git, file and tarball dependencies are not sent. pnpm and yarn 2+ locks do not record the
  registry, so when one is configured in `.npmrc` or `.yarnrc.yml` the lock is left out and named (`skipped` in the
  JSON) instead of looked up.
- A baseline for `rintel check`: `--update-baseline` writes the current findings to `.ri/baseline.json`, and from then
  on `check` (and the MCP `get_checks` tool) reports and fails only on findings that are not in it, saying how many
  were left out and how many accepted ones have been fixed since. Findings are matched by rule and symbol, not by
  line. `--no-baseline` shows everything; the debt grade and the report always count everything.
- Go: route-group prefixes are part of the endpoint path (`r.Group("/api")` in gin, echo and fiber, gorilla's
  `PathPrefix(...).Subrouter()`, chi's `Route` and `Group`), followed through chained calls, local variables and the
  router parameter of a function literal, inside one function. With the Go toolchain only; read from syntax, the
  paths are as before.
- `rintel help <command>` and `rintel <command> --help` print that command's part of the usage.

### Changed

- Scans are faster in repositories with more than one language: the language adapters run side by side instead of one
  after another. rintel's own repository (Go, Java, JavaScript, Python, C#): a full scan went from 4.4 to 1.7 seconds,
  with the same results.
- Large repositories, measured on five Kubernetes modules together (5,049 Go files, 92,000 symbols, 442,000 edges),
  results unchanged: full scan 12.6 to 7.2 seconds (modules of one language run four at a time, `RINTEL_JOBS` changes
  that; the index is written with prepared statements), `callers` 0.72 to 0.28 seconds and `stats` 0.66 to 0.19 (an
  index under the counts every answer shows), `check` 4.6 to 2.9, `metrics` 2.2 to 1.4, `report` 9.2 to 5.0 (metrics
  computed once, security rules read files side by side). The index format changed: the first run rebuilds it.
- Report: the dependency matrix shows the 60 most connected packages (those in a cycle first) when there are more,
  with a note. With 881 packages it was 800,000 cells: opening the Dependencies tab went from 1.8 to 0.4 seconds.
- `rintel report` says so when the page is over 250 MB, and how to narrow it.
- `RINTEL_PROFILE=<file>` writes a CPU profile of the command.
- The duration a scan reports covers the whole scan. It used to leave out the earlier rounds when the Java classpath
  was widened and the scan started over.

### Fixed
- Report: long package paths, symbol names and lines of code no longer run out of their pane or under the next column. They wrap in place; the metrics table scrolls inside its own box with the column titles and the name column kept in view; on a narrow screen a table scrolls sideways instead of crushing its columns; scrollbars follow the dark theme.
- `check --vulns`: fetching vulnerability details read and wrote one map from several goroutines at once, which could
  crash the lookup.

## 0.2.0 (2026-12-01)

### Added

- Eight more languages, read from their syntax with a bundled tree-sitter (web-tree-sitter 0.27.2 and prebuilt MIT
  grammars): Kotlin, C#, Rust, Ruby, PHP, C, C++ and Scala. Names resolve through declarations, imports, declared
  types and the return types of repository functions; the rest is marked as inferred or left unrecorded. Metrics,
  control-flow charts, checks, the debt grade, impact and the report work as for the other languages; Spring
  annotations in Kotlin give endpoints. Needs Node.js. Measured on eight open-source projects: 95.6 to 100% of
  repository calls resolve.
- The secret, credential and SQL-concatenation rules run on those languages too.
- Kotlin at compiler level: when the Kotlin compiler is in the local Gradle or Maven cache, its front end resolves
  Kotlin calls and property uses (library calls included) and unresolved imports are reported as missing libraries;
  otherwise Kotlin stays syntax-only. Tested with Kotlin 2.0.21 and 2.4.21.
- C# at compiler level: with a .NET SDK installed, Roslyn (from the SDK) resolves C# calls and member uses against
  the framework's reference assemblies, ASP.NET's for web projects, and the packages of the last restore
  (`obj/project.assets.json`) or of the NuGet cache; unresolved `using`s are reported as missing libraries.
- Java, Go and Python are read from syntax when their toolchain is missing (no JDK, Go or `python3`), instead of being
  skipped: Node.js is now the only requirement. Symbol IDs are the ones the compiler adapters write (Lombok members,
  records and Spring endpoints included), so results do not change shape when a toolchain is installed later; the
  scan's warning and `rintel doctor` say which languages were read this way. Not covered from syntax: Java local
  classes and Go HTTP handlers registered as function literals. spring-petclinic read without a JDK still resolves
  100% of its calls and shows all 17 endpoints.
- Release archives for macOS, Linux and Windows (amd64 and arm64) with SHA-256 sums, built by `make dist` and
  published by a workflow on every `v*` tag: installing no longer needs Go.
- An install guide per system and per language (`docs/install.md`, `docs/ko/install.md`).

- Technical debt ratio and grade (S/A/B/C/D) for the whole repository, from methods and classes over the limits,
  packages depending on each other both ways and the other findings: the last line of `rintel check`, `debt` in its
  JSON, and a card with the parts and the hotspots on the report's overview. Minutes per line in `.ri/config.json`
  under `debt`.
- `god-class` rule (PMD's GodClass), with two new class metrics: ATFD (other classes' fields used) and TCC (method
  pairs sharing a field).
- Every rule has a domain: security, complexity, design, dead-code or testing.
- Control-flow flowchart of every method in the report's Structure tab, for all four languages.
- `rintel impact` shows, for each changed method, the fewest test cases that run every branch (`min_tests`).
- The report has an icon and a reworked look.
- `rintel doctor` prints the install command for each missing toolchain (Homebrew, apt or winget), the optional
  compiler level for Kotlin and C#, and a closing summary of what can and cannot be analyzed; the READMEs and the
  website list the requirements in one place.
- Guides, website and the petclinic demo updated for the above; a second live report analyzes rintel itself, and
  the READMEs show how its own debt grade went from B to S.

- TypeScript/JavaScript: `require("./file")` (CommonJS) is a use of that repository file instead of an unresolved
  call.

### Changed

- `untested-class`: a class is tested when a test reaches it through calls and uses, not only when a test names it.
- `class-cycle` leaves out Go source files; cycles between Go types are still reported.

### Fixed

- Java: a class with two Lombok logger annotations got its `log` field from a different one on each run.
- Widening the classpath no longer panics on a cached jar whose path does not name its coordinates.

### Internal

- The analyzer's own largest functions and classes are split up, with output unchanged; its technical debt ratio
  went from 5.6% to 0.1%.
- Unit tests for each language adapter in its own language (Java, TypeScript, Python), run by `go test`, and a test
  that calls every MCP tool.

## 0.1.0 (2026-11-27)

First public version.

### Analysis

- Java (Spring, Lombok), Go, TypeScript/JavaScript (React, Vue) and Python: calls, type and field uses,
  inheritance, overrides, dependency injection and REST endpoints, each with an evidence level (declared,
  resolved, heuristic) and unresolved references kept with a reason.
- Incremental scans that equal a full scan after every edit.
- Java libraries are found in the local Gradle and Maven caches in the versions the build declares.

### Commands

- `callers`, `callees`, `refs`, `find`, `api`, `stats`, `metrics`, `deps`.
- `impact`: what a change affects, the endpoints involved and the tests that reach it; Markdown output for
  pull-request comments.
- `check`: 8 security rules with CWE ids and 14 quality rules, each with a fix; `--category`,
  `--changed-since`, SARIF output; `.ri/config.json` for excludes, limits and disabled rules.
- `check --vulns`: known vulnerabilities in pinned dependencies through osv.dev, off by default.
- `report`: one self-contained HTML page with overview, metrics, dependencies, structure, API, checks and
  unresolved references, in English and Korean.

### Coding agents

- MCP server (`rintel mcp`) with ten tools.
- Claude Code plugin with three skills: `rintel`, `impact`, `security`.

### Security

- Nothing from the analyzed repository is executed and symbolic links are not followed.
- Control characters in names and strings are replaced before output.
- Findings do not quote source lines.

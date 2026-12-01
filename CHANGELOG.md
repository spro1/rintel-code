# Changelog

Notable changes to rintel. Versions follow [semantic versioning](https://semver.org); before 1.0, a minor version
may change behavior.

## Unreleased

### Added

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

### Fixed

- Java: a class with two Lombok logger annotations got its `log` field from a different one on each run.

### Internal

- The analyzer's own largest functions and classes are split up, with output unchanged; its technical debt ratio
  went from 5.6% to 0.4%.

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

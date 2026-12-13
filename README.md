<h1 align="center">rintel</h1>

<p align="center">
  <b>Repository Intelligence.</b> Who calls what, what a change breaks, and what to fix,<br>
  answered by static analysis, with the evidence for every answer.
</p>

<p align="center">
  <a href="https://github.com/spro1/rintel-code/actions/workflows/ci.yml"><img src="https://github.com/spro1/rintel-code/actions/workflows/ci.yml/badge.svg" alt="ci"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-blue.svg" alt="license: Apache-2.0"></a>
  <img src="https://img.shields.io/badge/go-1.27%2B-00ADD8.svg" alt="Go 1.27+">
  <img src="https://img.shields.io/badge/analyzes-12%20languages-informational.svg" alt="analyzes 12 languages">
</p>

<p align="center">
  <a href="https://spro1.github.io/rintel-code/">Website</a> ·
  <a href="https://spro1.github.io/rintel-code/demo/petclinic.html">Live demo report</a> ·
  <a href="https://spro1.github.io/rintel-code/demo/rintel.html">rintel on rintel</a> ·
  <a href="docs/README.md">Guides</a> ·
  English · <a href="README.ko.md">한국어</a>
</p>

![Structure view: callers of a repository method, grouped by file](docs/img/structure.png)

rintel reads a repository once, keeps a local index, and answers questions that text search gets wrong: overloads,
interfaces, dependency injection, and the difference between production code and tests. Use it from the terminal,
from a coding agent, or as a single HTML report.

```
$ rintel callers OwnerRepository.findById
OwnerRepository.findById(Integer)                    owner/OwnerRepository.java:60
  ← OwnerController.findOwner(Integer)               owner/OwnerController.java:67
  ← OwnerController.showOwner(int)                   owner/OwnerController.java:181
  ← PetController.findOwner(int)                     owner/PetController.java:69
  ...
```

**New here?** Start with the [guides](docs/README.md): [getting started](docs/getting-started.md), [reviewing a change](docs/code-review.md), [CI](docs/ci.md), [Claude Code](docs/claude-code.md). Changes are in the [changelog](CHANGELOG.md).

## Contents

- [Why rintel](#why-rintel)
- [Install](#install)
- [Requirements](#requirements)
- [Quick start](#quick-start)
- [What you can ask](#what-you-can-ask)
- [Security and quality checks](#security-and-quality-checks)
- [The HTML report](#the-html-report)
- [Use it from a coding agent](#use-it-from-a-coding-agent)
- [Languages](#languages)
- [Configuration](#configuration)
- [How to read the results](#how-to-read-the-results)
- [Scope and limits](#scope-and-limits)
- [rintel on rintel](#rintel-on-rintel)
- [Roadmap](#roadmap)
- [Contributing](#contributing)

## Why rintel

- **Local and inert.** Nothing leaves the machine and nothing from the repository runs: no build tool, no
  annotation processor, no `go list`, nothing from `node_modules`, no Python import. Symbolic links are not
  followed. It is built to be pointed at code you do not trust; [SECURITY.md](SECURITY.md) says exactly what that
  covers. The one network feature, `check --vulns`, is off until you ask for it.
- **Evidence on every answer.** A fact read from the code is unmarked. A guess names the rule that made it. A
  place analysis could not see through is recorded as *unresolved* with a reason, so an empty answer can be told
  apart from a blind spot.
- **Findings come with a fix.** Every security and quality rule says what to change, in the terminal, in JSON and
  SARIF, and to an agent.
- **One index, three ways in.** A CLI, an [MCP](https://modelcontextprotocol.io) server with skills for coding
  agents, and a self-contained HTML report.

## Install

Download the archive for your system (macOS, Linux, Windows; amd64 or arm64) from the
[releases page](https://github.com/spro1/rintel-code/releases/latest) and put `rintel` on your `PATH`, for example:

```sh
curl -L https://github.com/spro1/rintel-code/releases/latest/download/rintel_darwin_arm64.tar.gz | tar xz
sudo mv rintel_darwin_arm64/rintel /usr/local/bin/
```

With Go 1.27.4+: `go install github.com/spro1/rintel-code/cmd/rintel@latest`. From source:
`git clone https://github.com/spro1/rintel-code && cd rintel-code && make build`.
[docs/install.md](docs/install.md) has every system, checksum verification, and the setup of each language.

## Requirements

rintel is a single binary, and **Node.js 18+ is the only other requirement**: with it every supported language is
analyzed, the ones below without their toolchain from syntax. A language's toolchain makes its analysis deeper.
`rintel doctor` checks this machine and prints the install command for anything missing;
[docs/install.md](docs/install.md) is the guide per language.

| To | You need |
|---|---|
| Analyze any supported language | Node.js 18+ |
| *Deeper:* Java at compiler level | a JDK 17+ with `javac` (without it: read from syntax) |
| *Deeper:* Go at compiler level | the Go toolchain (without it: read from syntax) |
| *Deeper:* Python with its own parser | `python3` 3.8+ (without it: read from syntax) |
| *Deeper:* Kotlin at compiler level | a JDK, and any Kotlin project built once with Gradle or Maven (that caches the compiler) |
| *Deeper:* C# at compiler level | a .NET SDK |
| *Optional:* library calls resolved (Java, Kotlin, C#) | the project built or restored once, so its libraries are in the Gradle, Maven or NuGet cache |
| *Optional:* `check --vulns` | network access to osv.dev |

In practice: **Node.js, plus the toolchain of the language you work in for the deepest analysis.** A machine that already builds the project
usually has everything. Nothing else is involved: no server, database, IDE or account. rintel downloads nothing
(except the `--vulns` lookup) and never runs the repository's build or code.

| Tool | macOS | Debian, Ubuntu | Windows |
|---|---|---|---|
| JDK | `brew install openjdk@21` | `sudo apt install openjdk-21-jdk` | `winget install EclipseAdoptium.Temurin.21.JDK` |
| Go | `brew install go` | `sudo apt install golang-go` | `winget install GoLang.Go` |
| Node.js | `brew install node` | `sudo apt install nodejs` | `winget install OpenJS.NodeJS.LTS` |
| Python | `brew install python` | `sudo apt install python3` | `winget install Python.Python.3.12` |
| .NET SDK | `brew install --cask dotnet-sdk` | `sudo apt install dotnet-sdk-8.0` | `winget install Microsoft.DotNet.SDK.8` |

```
$ rintel doctor
ok   javac  /usr/bin/javac
ok   Java analysis ready (adapter compiled)
--   go     not found on PATH
--   Go at compiler level unavailable: needs the Go toolchain (its standard library sources are read)
     install: brew install go
     meanwhile Go files are read from syntax (Node.js): declarations, metrics and most calls
...
Ready:     Java; Go (syntax only); TypeScript/JavaScript/Vue; Python; Kotlin, C#, Rust, Ruby, PHP, C, C++, Scala
```

## Quick start

```sh
cd your-repository
rintel doctor          # which languages can be analyzed on this machine
rintel stats           # scans, then says how much was resolved
rintel report --open   # the HTML report
```

There is no separate scan step. Every command refreshes the index when files changed. The index lives in
`.ri/cache/`, which rintel git-ignores by itself.

## What you can ask

| Question | Command |
|---|---|
| Who calls this? | `rintel callers UserService.createUser --depth 2` |
| What does it call? | `rintel callees UserService.createUser` |
| Where is this type or field used? | `rintel refs UserDto` |
| What is it called, exactly? | `rintel find User` |
| What does my change affect? Which tests should I run? | `rintel impact --base origin/main` |
| Which REST endpoints exist? | `rintel api --prefix /users` |
| Is anything insecure or badly structured? | `rintel check` |
| Where is the complexity? | `rintel metrics method --top 20` |
| How do the packages depend on each other? | `rintel deps` |
| How much could analysis see? | `rintel stats` |

<details>
<summary>All commands and flags</summary>

| Command | What it does |
|---|---|
| `rintel callers <symbol>` | who calls it, as a tree (`--depth 1..3`) |
| `rintel callees <symbol>` | what it calls, in source order |
| `rintel refs <symbol>` | everything that references it: calls, type and field uses, injection, overrides |
| `rintel find <name>` | search classes, methods and fields |
| `rintel api` | REST endpoints with their handlers (`--prefix`) |
| `rintel metrics [class\|method\|package\|file]` | complexity, size, coupling, cohesion (`--top N`, `--tests`) |
| `rintel deps` | package dependencies and cycles (`--format dot\|mermaid` for a diagram) |
| `rintel check` | security and quality findings; exits 1 on warnings |
| `rintel impact` | what a change affects (`--base REF`, `--depth 1..6`, `--format md`) |
| `rintel stats` | how much was resolved, and what was not |
| `rintel report` | the HTML report (`--open`, `--out file`, `--source`) |
| `rintel scan` | refresh the index by hand (`--full` rebuilds it) |
| `rintel mcp` | MCP server on stdio |
| `rintel doctor` | which languages can be analyzed on this machine |
| `rintel help [command]` | the usage, or one command's part of it (`rintel check --help` does the same) |

- **Symbols** are written the way rintel prints them: `UserService.createUser`,
  `"UserService.createUser(String)"`, `web.Server.handle` (Go: package), `service.UserService.create`
  (TypeScript, Python: file), or a full id. A typo gets a suggestion.
- **Output**: `--format json` everywhere, `--format csv` for metrics. JSON and MCP responses share one schema.
- **Language**: `--lang en|ko`, or `RINTEL_LANG`, else the system locale.
- **Switched-off rules** are listed at the end of `rintel check`, so a disabled gate does not look like a passed one.
- **Other flags**: `-C <dir>` sets the repository root; `--no-scan` answers from the existing index.
- **Large repositories**: modules of one language are analyzed four at a time; `RINTEL_JOBS=1` uses less memory and
  takes longer, a higher number the reverse. `RINTEL_PROFILE=cpu.prof rintel <command>` writes a CPU profile
  (`go tool pprof`) to attach when something is slow. The HTML report holds every symbol and edge: a 76 MB one
  (5,000 files) opens in about a second, and past 250 MB `rintel report` suggests narrowing it with `exclude` in
  `.ri/config.json`. Its dependency matrix shows the 60 most connected packages when there are more.
- **Exit codes**: 0 ok, 1 symbol not found or check failed, 2 usage error, 3 analysis error.

</details>

## Security and quality checks

`rintel check` runs 23 rules and prints a fix under each one that fired.

```sh
rintel check                                   # fail the build on any warning
rintel check --category security               # one group: security or quality
rintel check --changed-since origin/main       # only files this branch touched
rintel check --update-baseline                 # accept today's findings (.ri/baseline.json): from now on only new ones fail
rintel check --format sarif > rintel.sarif     # for a code-scanning dashboard
rintel impact --base origin/main --format md   # a pull-request comment
```

**Security rules** (all of them in Java, Go, TypeScript/JavaScript and Python; in the syntax-read languages, the
secret, credential and SQL rules)

| Rule | Finds | Level | CWE |
|---|---|---|---|
| `hardcoded-secret` | passwords, keys and tokens in source and tracked settings files | warning | 798 |
| `sql-concatenation` | SQL built by joining strings with values | warning | 89 |
| `tls-verification-disabled` | certificate or host name checks switched off | warning | 295 |
| `unsafe-deserialization` | loaders that can run code from their input | warning | 502 |
| `dynamic-code` | `eval`, `exec`, `new Function` | warning | 95 |
| `weak-crypto` | MD5, SHA-1, DES, RC4, ECB | note | 327 |
| `command-execution` | external commands | note | 78 |
| `html-injection` | `innerHTML`, `v-html`, `template.HTML` | note | 79 |

A **warning** fails the build. A **note** is a place to review and does not.

> [!NOTE]
> Security rules match source text line by line (a multi-line template string is read as one piece). They find
> candidates, not proofs, and they do not follow data across functions. Confirm a finding before changing code: SQL assembled
> from fixed fragments with bound parameters is reported the same way as an injectable statement. A finding never
> quotes the line, so a report does not spread the secret it found.

<details>
<summary>Quality rules</summary>

Eleven **warnings**: complex, long, deeply nested or many-parameter methods; large, highly coupled or low-cohesion
classes; god classes (PMD's rule: complexity sum 47 or more, more than 5 fields of other classes used, under a third of
method pairs sharing a field); package and class dependency cycles; a lower layer depending on a higher one.

Four **notes**: controllers that skip the service layer, and candidates for unreferenced, test-only and untested
code. Notes come from static relations only, so a framework, reflection or template call can make them wrong. A class
counts as tested when a test reaches it, directly or through the calls and uses of what the test runs; code a test
starts as a separate process is not followed. Class cycles leave out Go source files, since in Go the package is the
unit.

Limits are set in [`.ri/config.json`](#configuration). Every rule belongs to a domain (security, complexity, design,
dead-code, testing), in the JSON output and the report.

</details>

<details>
<summary>Technical debt ratio and grade</summary>

The last line of `rintel check` (and `debt` in its JSON) rates the whole repository's production code:
ratio = time to fix / time to write the code anew × 100, the SQALE definition.

| Grade | Ratio | What to do |
|---|---|---|
| S | under 3% | keep it there: reviews and the check gate are enough |
| A | under 5% | fix the hotspots when you touch them |
| B | under 10% | plan debt work in every sprint |
| C | under 20% | find the causes and plan a focused cleanup |
| D | 20% or more | structure first: split god classes, untangle packages |

- **Structure**: methods and classes over the check limits, by how far over (0 at the limit, 1 at twice it) × their
  lines × 10 minutes per line; a god class adds half its lines again. The method and the class view are averaged. A Go,
  TypeScript or Python file is not counted as a class.
- **Package cycles**: package pairs that depend on each other both ways, as a share of the pairs with any dependency,
  × code lines × 10 minutes × 0.9.
- **Other findings**: 30 minutes per warning, 10 per note, security × 1.2.
- **Development cost**: code lines × 30 minutes.

The minutes are defaults, not measurements; change them under `debt` in `.ri/config.json`.

</details>

<details>
<summary>Vulnerable dependencies: <code>rintel check --vulns</code> (off by default, uses the network)</summary>

Looks up the pinned dependency versions at [osv.dev](https://osv.dev) and reports each known vulnerability with the
version that fixes it.

- **What is sent**: package names and versions, nothing else. rintel says so before it sends anything. Go modules
  matching `GOPRIVATE` and npm packages from a private registry are not sent.
- **Without a network**: the other checks still run, a message says the dependency check was not done, and the exit
  code is 3, so a CI gate does not pass on an unchecked build.
- **What is read**: `go.mod`, `package-lock.json`, `yarn.lock`, `pnpm-lock.yaml`, `requirements*.txt`, `poetry.lock`, `uv.lock`, and the artifacts
  named in Maven and Gradle build files.
- **pnpm and yarn 2+ locks** do not record which registry a package came from. When an npm registry is configured
  (`.npmrc` or `.yarnrc.yml` next to the lock, at the root or in your home directory) the lock is not looked up, and
  rintel names it (`skipped` in the JSON), so private package names are never sent by mistake.
- **Not covered**: version ranges, transitive Java dependencies.
- A hit means the version is affected, not that the vulnerable code is reached.

</details>

## The HTML report

`rintel report --open` writes one static HTML file with no external references and no third-party JavaScript. It
opens offline and can be passed around as a file.

![Overview: technical debt grade, its parts and the size of the repository](docs/img/overview.png)

![Control flow of a method drawn as a flowchart](docs/img/flow.png)

| Tab | Shows |
|---|---|
| Overview | technical debt grade with its parts and hotspots; packages with size, warnings and resolution rate; the package graph; most depended-on classes |
| Metrics | a treemap (area = lines, colour = highest complexity) and sortable tables |
| Dependencies | package graph, dependency matrix, coupling per package |
| Structure | package tree, members, and for each symbol its callers, call graph, inheritance and, for a method, its control flow as a flowchart |
| API | endpoints with their handlers |
| Checks | the same findings as `rintel check`, with the fix for each rule |
| Unresolved | every place analysis could not see through |

`--source` also embeds the source code and adds a Source tab. It is off by default because the report then contains
the code itself. Symbol names, file paths and the statements of each method's control flow (string values hidden) are always in the
report, so check before sharing it outside.

## Use it from a coding agent

rintel ships **skills** (when to reach for which command, and how to act on the result) and an **MCP server** (the
same data as typed tool calls). Both need the `rintel` binary on `PATH`.

**Claude Code**

```
/plugin install rintel --marketplace spro1/rintel-code
```

| Skill | Use it for |
|---|---|
| `rintel` | who calls this, where is it used, is it safe to delete |
| `/rintel:impact` | what a change affects, which tests to run, new warnings |
| `/rintel:security` | a security review that checks each finding against the code |

The plugin also registers the MCP server and tells you at session start if the binary is missing.
On Claude Code older than 2.1.275, run `/plugin marketplace add spro1/rintel-code` and then
`/plugin install rintel@rintel`.

**MCP only, or another agent**

```sh
claude mcp add rintel -- rintel mcp
```

The server analyzes the repository it is started in, so one registration works for every project (`-C <dir>` pins
it to one). Each skill is a plain Markdown file under [`skills/`](skills/) that only uses the command line, so it
can be given to any agent.

<details>
<summary>MCP tools</summary>

`get_overview`, `search_symbols`, `get_symbol`, `get_neighbors`, `get_api_spec`, `get_metrics`, `get_dependencies`,
`get_checks`, `analyze_impact`, `scan_repository`.

Every response carries a `scan` block. When `scan.stale` is true the working tree changed since the scan, and
`scan_repository` refreshes it. Responses contain identifiers and locations, never source text.

</details>

## Languages

| Language | Needs | Libraries are read from |
|---|---|---|
| Java (Spring, Lombok) | JDK 17+ with `javac` | the local Gradle and Maven caches, found automatically |
| Go | the Go toolchain and a `go.mod` | the module cache (`GOMODCACHE`) |
| TypeScript, JavaScript, Vue | Node.js 18+ | the repository's `node_modules`; the compiler is bundled |
| Python | `python3` 3.8+ | nothing: third-party imports are recorded by name |
| Kotlin | Node.js 18+; for compiler-level calls also a JDK and the Kotlin compiler in the Gradle or Maven cache | the local Gradle and Maven caches, like Java |
| C# | Node.js 18+; for compiler-level calls also a .NET SDK (Roslyn ships in it) | what the last restore resolved (`obj/project.assets.json`), else the NuGet cache by the `.csproj` versions |
| Rust, Ruby, PHP, C, C++, Scala | Node.js 18+ | nothing: read from syntax, with a bundled tree-sitter |

A repository may mix languages. Java, Go or Python whose toolchain is missing is read from syntax like the languages
below, with a warning saying so; without Node.js as well, it is skipped. The symbol IDs are the same either way. Read
without a JDK, spring-petclinic still resolves 100% of its calls and shows all 17 endpoints; rintel's own code (Go,
Java, Python, JavaScript) resolves 83.8% with no toolchain but Node.js against 84.4% with all of them.

The first four languages are resolved by their own compilers, so a call's target is known from its types. So is
Kotlin when its compiler is in the local Gradle or Maven cache, which building any Kotlin project once puts there:
rintel then runs the compiler's front end (no code generation, nothing from the repository) on the project's Kotlin
files and libraries, and `rintel doctor` names the compiler it uses. C# works the same way with an installed .NET SDK:
Roslyn, which ships inside it, builds the compilation in memory. The other languages, and Kotlin and C# without their
compiler, are read from their syntax (tree-sitter 0.27.2 and prebuilt grammars, bundled): a name resolves through the
declarations in scope, the imports, the declared types of fields, parameters and variables, and the declared return
types of repository functions. When the receiver's type cannot be read off the code, a call is linked to the
repository classes that define a method of that name if there are at most three, marked as inferred. Calls to names
nothing in the repository declares (the standard library, other libraries) are not recorded, so the resolution rate
below measures repository calls only. Metrics, control-flow charts, checks and the debt grade work the same as for
the other languages.

> [!TIP]
> rintel downloads nothing. If a library is not on the machine, calls through its types stay unresolved and
> `rintel stats` names the missing packages. **Build the project once**, then scan again.

| Repository | Language | Files | Calls resolved | Full scan |
|---|---|---|---|---|
| spring-petclinic | Java | 50 | 100% (99.5% before the first build) | 0.7 s |
| spring-boot-realworld-example-app | Java | 144 | 100% (76.4% before the first build) | 1.0 s |
| k8s.io/client-go | Go | 2,453 | 98.7% | about 4 s, 620 MB |

On client-go a rescan with no changes takes 0.3 seconds, and about 1.5 seconds after editing one file.

The syntax-read languages, measured on the files of that language only (the repositories also hold JavaScript):

| Repository | Language | Files | Calls resolved | Of those, inferred | Full scan |
|---|---|---|---|---|---|
| spring-petclinic-kotlin | Kotlin | 39 | 100% | 2% | 0.8 s |
| eShopOnWeb | C# | 254 | 99.5% | 10% | 0.7 s |
| ripgrep | Rust | 105 | 95.6% | 13% | 1.5 s |
| rails-realworld-example-app | Ruby | 50 | 100% | 4% | 0.4 s |
| laravel-realworld-example-app | PHP | 107 | 99.6% | 61% | 1.1 s |
| jq | C | 49 | 100% | 0% | 1.0 s |
| leveldb | C++ | 132 | 98.7% | 9% | 0.9 s |
| gitbucket | Scala | 269 | 96.7% | 23% | 16.1 s (with 527 JavaScript files) |

These are syntax-level numbers. With the Kotlin compiler or a .NET SDK present but the project never built, library
calls are counted too and stay unresolved until the libraries are in the local cache (eShopOnWeb: 28% before a
restore), and `rintel stats` lists the missing ones, as for Java.

Spring annotations work in Kotlin as in Java: spring-petclinic-kotlin shows its 15 endpoints. Swift and Dart are
counted but not analyzed yet: no grammar built for this tree-sitter runtime is published.

## Configuration

Optional, in `.ri/config.json`. An unknown key is an error, not ignored.

```json
{
  "exclude": ["**/*.pb.go", "legacy/**"],
  "thresholds": {
    "cc": 15, "method_loc": 80, "nesting": 4, "params": 5,
    "wmc": 50, "class_loc": 500, "cbo": 14, "lcom": 1
  },
  "disable": ["untested-class"],
  "debt": { "dev_minutes_per_loc": 30, "refactor_minutes_per_loc": 10 }
}
```

`exclude` leaves paths out of the analysis, `thresholds` changes the limits of the quality rules, and `disable`
switches rules off by id. `debt` sets the minutes behind the technical debt ratio.

## How to read the results

| Evidence | Meaning | Shown as |
|---|---|---|
| declared | written in the code: an annotation, an `import`, a route registration | no mark |
| resolved | established by type resolution: `repo.save()` → `CrudRepository.save` | no mark |
| heuristic | inferred by a named rule: several beans fit, or any implementation may be the target | `~inferred: rule-name` |

What analysis could not see is kept as an unresolved reference with a reason: `missing-classpath`,
`missing-module`, `missing-type`, `dynamic-call` or `reflection`. `rintel stats` shows the share.

Java, Go and TypeScript are resolved by their own type checkers. Python has no static types, so a call is
*resolved* only when the name is bound by a `def`, `class` or `import`, or the receiver's class is known from a
type hint, a constructor call or `self`. Otherwise it is *heuristic* (when at most three classes define a method
of that name) or unresolved.

<details>
<summary>Metric definitions</summary>

| Metric | Definition here |
|---|---|
| CC | cyclomatic complexity: 1 + `if`, loops, `case`, `catch`, `?:`, `&&`, `\|\|` |
| Nesting | deepest nesting of control structures |
| WMC | sum of the CC of a class's methods |
| CBO | other repository classes the class references or is referenced by |
| RFC | the class's methods plus the distinct methods they call |
| DIT / NOC | inheritance depth / direct subclasses and implementers |
| LCOM | LCOM4: groups of methods (accessors excluded) that share no field and do not call each other; 1 is cohesive |
| Ca / Ce | classes outside a package that depend on it / that it depends on |
| Instability | Ce / (Ca + Ce) |
| Abstractness, Distance | (interfaces + abstract classes) / classes, and \|A + I − 1\| |

Definitions differ between tools (whether CBO counts libraries, what a line is), so compare numbers with that in
mind. Lombok-generated and compiler-generated members are excluded. Outside Java, a "class" is a named type or the
top-level declarations of one file, and a "package" is a Go package or a directory.

</details>

## Scope and limits

<details>
<summary>Java</summary>

- Covered: calls, type and field uses, inheritance, overrides; Lombok accessors, constructors, builders and
  loggers (member stubs are added in memory, the processor is not run); Spring beans, injection (`@Autowired`,
  constructors, `@Qualifier`, `@Primary`, `@Bean`) and MVC endpoints.
- Not yet: MyBatis XML, JPA mapping, custom stereotype annotations, `@Singular`, `@With`, `@Delegate`.
- Library versions follow what the build declares: coordinates in `build.gradle` and `pom.xml`, Gradle version
  catalogs and variables, Maven properties, and what the Spring Boot version manages. Version ranges are not
  followed, and a library with no declared version is taken in the newest cached version.
- For exact versions, write the build tool's classpath to `.ri/classpath`
  (`mvn dependency:build-classpath -Dmdep.outputFile=.ri/classpath` works as is).

</details>

<details>
<summary>Go</summary>

- Covered: calls, type and field uses, interface satisfaction, embedding; routes for `net/http`, gin, echo, chi,
  gorilla/mux, fiber and httprouter.
- An interface call links to the interface method (a fact) and, when five or fewer types implement it, to their
  methods as well (inferred).
- Calls through function values are `dynamic-call`.
- Route groups (`Group("/api")`, `PathPrefix`, chi's `Route`) are joined into the endpoint path when the group and
  its routes are in one function; a group handed to another function registers there without its prefix.
- `vendor/` and `testdata/` are skipped; cgo-only files are not read.

</details>

<details>
<summary>TypeScript, JavaScript, Vue</summary>

- Covered: calls (including JSX component use), type and member uses, `extends` and `implements`, overrides;
  routes for Hono, Express, Fastify and Koa routers.
- Analyzed with the bundled TypeScript 5.9.3 compiler whatever version the project uses; `tsconfig.json` options
  it does not know are ignored.
- In `.vue` files only the `<script>` blocks are analyzed, not what the template references.
- Calls through callback parameters and `any` are `dynamic-call`.

</details>

<details>
<summary>Python</summary>

- Covered: functions, classes, methods, fields assigned on `self`, inheritance, overrides; FastAPI and Flask route
  decorators (matched by shape, so marked as inferred).
- Not modelled: decorators that replace functions, metaclasses, `getattr`.

</details>

<details>
<summary>Kotlin, C#, Rust, Ruby, PHP, C, C++, Scala</summary>

- Kotlin with a cached compiler (2.0 and later tested): calls and property uses come from the compiler's resolver,
  library calls included; unresolved imports are listed as missing libraries, as for Java. Scripts (`.kts`) stay
  syntax-only.
- C# with a .NET SDK (11 tested): calls, constructor calls and property, field and event uses come from Roslyn's
  semantic model, framework and package calls included; unresolved `using` namespaces are listed as missing
  libraries. rintel restores nothing: build or restore the solution once so the packages are in the NuGet cache.
- Covered: classes, interfaces, traits, structs, enums, modules and objects; methods, constructors and free
  functions; fields and properties; inheritance and overrides; calls, field uses and type uses, resolved as described
  under [Languages](#languages); annotations and attributes; metrics and control flow.
- Kotlin: extension functions belong to their receiver type, companion objects to their class. C#: `using`
  namespaces, aliases, `base.`. Rust: `impl` blocks and traits, `Self::`, module paths. Ruby: `include` as a
  supertype, `attr_*` and `@ivar` fields, `Class.new`. PHP: namespaces, `use` aliases, `$this->`, `self::`,
  `static::`, `parent::`. C++: a method defined outside its class (`A::f`) is one symbol with the class; a `.h`
  that reads like C++ is parsed as C++. Scala: companion objects, case classes, Scala 3 syntax, parameterless
  methods called without parentheses.
- Not modelled: macros (Rust, C, C++), generics beyond their first bound, Ruby and PHP dynamic dispatch, Scala
  implicits and `given`, C# extension methods and `partial` classes split across files, code that only the
  preprocessor or the build would produce.

</details>

<details>
<summary>Everything else</summary>

- **Generated code** (`build/generated*`, `target/generated-*`, `generated/`, `*.pb.go`, `*_gen.go`, `*.gen.ts`,
  `*_pb2.py`) is analyzed so calls into it resolve, but like test code it is left out of metrics, checks and graphs
  unless asked for (`--tests`, or the checkbox in the report).
- **Other languages** (Swift, Dart) are counted and reported as not analyzed.
- **Candidate lists** ("unreferenced methods", "no test touches") come from static relations only. Framework,
  reflection and template calls are invisible, so treat them as starting points.
- **Platforms**: developed and tested on macOS; CI runs on Linux. Windows is untested.

</details>

## rintel on rintel

rintel checks its own repository: the Go core and the Java, TypeScript and Python adapters. Its
[self-analysis report](https://spro1.github.io/rintel-code/demo/rintel.html) is published next to the demo.

The technical debt grade was added in this release, and its first run on rintel itself found what it was built to
find: a handful of functions with hundreds of lines and complexity over 100. Splitting them, with every step compared
against the previous binary so no output changed, moved the grade like this:

| Step | Debt ratio | Grade | To fix | Warnings |
|---|---|---|---|---|
| First run | 5.6% | B | 30 days | 167 |
| CLI, scan, enrichment, metrics and checks split | 3.5% | A | 20 days | – |
| Adapters split, the Java adapter into focused classes | 2.3% | S | 13.5 days | 132 |
| Everything over the limits split | 0.4% | S | 2.4 days | – |
| Untested code tested, rules made more precise | 0.1% | S | 3.4 hours | 40 |
| Eight languages added through tree-sitter | 0.3% | S | 1.9 days | – |
| Kotlin and C# at compiler level | 0.6% | S | 5.1 days | – |
| Java, Go and Python readable from syntax | 0.7% | S | 6.1 days | – |

The last step was not only refactoring. The `untested-class` notes it raised led to a test that calls every MCP tool
and to unit tests for each adapter in its own language, and to two rule changes: a class counts as tested when a test
reaches it through calls, and Go source files no longer form class cycles. What remains is listed in the report:
mostly large files, which the grade does not count, and two cycles that are the design (a graph's nodes and edges). The tree-sitter adapter added after that brought its
own hotspots (call resolution, the flow builder), and the Kotlin and C# compiler adapters are each one large class,
as the Java adapter was before it was split: they are the next to split.

## Roadmap

- [ ] Release binaries, so Go is not needed to install
- [ ] A packaged Codex plugin (today: `codex mcp add rintel -- rintel mcp`, and the skill files by hand)
- [ ] `--vulns`: transitive Java dependencies
- [x] `--vulns`: yarn and pnpm locks
- [ ] MyBatis mapper XML and JPA entities
- [ ] Windows verification
- [x] Kotlin, C#, Rust, Ruby, PHP, C, C++ and Scala, from syntax
- [ ] Swift and Dart (no grammar is published for the bundled tree-sitter runtime yet)
- [x] Compiler-level resolution for Kotlin (the Kotlin compiler from the Gradle cache) and C# (Roslyn from the .NET SDK)

## Contributing

Issues and pull requests are welcome, from a wrong caller reported with a small example to a new language (mostly
one module describing its grammar). [CONTRIBUTING.md](CONTRIBUTING.md) covers setup, what a change must keep true,
adding a language and how pull requests are merged. Good starting points are labelled
[`good first issue`](https://github.com/spro1/rintel-code/labels/good%20first%20issue); questions go to
[Discussions](https://github.com/spro1/rintel-code/discussions); vulnerabilities are reported privately as
[SECURITY.md](SECURITY.md) explains.

```sh
make test     # go vet + go test
make vuln     # govulncheck; must print "No vulnerabilities found."
```

Each language's tests need its toolchain and are skipped without it. The suite's core guarantee is that an
incremental scan equals a full scan after every edit, for every language.

**Dependency policy.** Only versions with no known vulnerabilities. Two direct Go dependencies (`modernc.org/sqlite` and
the official MCP Go SDK; 18 modules in the build with what they pull in, under MIT and BSD-style licences; SQLite itself is public domain) and one bundled compiler (TypeScript 5.9.3, Apache-2.0, unmodified; provenance in
[cmd/rintel/adapter/README.md](cmd/rintel/adapter/README.md)). The Java and Python adapters and the report use no
libraries at all. Places where a simpler approach was chosen on purpose carry a `shortcut:` comment that says when
to replace it.

## License

Apache-2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).

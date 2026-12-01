# Installing rintel and what each language needs

[한국어](ko/install.md)

rintel is one binary. **The only other thing it needs is Node.js**: with rintel and Node.js, every supported language
is analyzed. A language's own toolchain makes its analysis deeper (calls resolved by its compiler instead of read from
syntax), and it is worth installing for the languages you work in. Most developer machines already have it.

`rintel doctor` checks all of this and prints the install command for whatever is missing.

## 1. rintel

**Release binary** (no Go needed). Download the archive for your system from the
[releases page](https://github.com/spro1/rintel-code/releases/latest) and put `rintel` on your `PATH`:

```sh
# macOS (Apple silicon: darwin_arm64, Intel: darwin_amd64), Linux (linux_amd64, linux_arm64)
curl -LO https://github.com/spro1/rintel-code/releases/latest/download/rintel_darwin_arm64.tar.gz
curl -LO https://github.com/spro1/rintel-code/releases/latest/download/checksums.txt
shasum -a 256 -c checksums.txt --ignore-missing     # Linux: sha256sum -c checksums.txt --ignore-missing
tar xzf rintel_darwin_arm64.tar.gz
sudo mv rintel_darwin_arm64/rintel /usr/local/bin/   # or any directory on your PATH, e.g. ~/.local/bin
```

On Windows, download `rintel_windows_amd64.zip` (or `_arm64`), unzip it, and put the folder holding `rintel.exe` on
your `PATH` (Settings → System → About → Advanced system settings → Environment Variables).

On macOS, a binary downloaded with a browser is quarantined and refused at first start ("cannot be opened because
the developer cannot be verified"). Downloading with `curl` as above avoids it; otherwise run
`xattr -d com.apple.quarantine /usr/local/bin/rintel` once.

**With Go** (1.27.4+): `go install github.com/spro1/rintel-code/cmd/rintel@latest` puts it in `$(go env GOPATH)/bin`.

**From source**: `git clone https://github.com/spro1/rintel-code && cd rintel-code && make build`.

Check: `rintel version`.

## 2. Node.js: the one requirement

Node.js 18 or newer runs the bundled TypeScript compiler and the bundled tree-sitter parsers.

| macOS | Debian, Ubuntu | Fedora, RHEL | Windows |
|---|---|---|---|
| `brew install node` | `sudo apt install nodejs` | `sudo dnf install nodejs` | `winget install OpenJS.NodeJS.LTS` |

An old distribution may ship a Node.js older than 18 (`node --version`); then take the current LTS from
[nodejs.org](https://nodejs.org) or a version manager such as `nvm`.

## 3. Per language

Each row: what rintel reads the language with, and what makes it deeper. "Syntax" means declarations, metrics,
control flow, security rules and most calls, each reference marked with its evidence; "compiler" means calls,
overloads, interfaces and field uses resolved by the language's own compiler.

| Language | With Node.js only | Deeper with | Install |
|---|---|---|---|
| Java | syntax | a **JDK 17+** with `javac`: compiler level | see [Java](#java) |
| Kotlin | syntax | a JDK and a Kotlin compiler in the Gradle or Maven cache: compiler level | see [Kotlin](#kotlin) |
| Go | syntax | the **Go toolchain**: compiler level | see [Go](#go) |
| TypeScript, JavaScript, Vue | compiler (bundled TypeScript) | nothing | — |
| Python | syntax | **python3** 3.8+: Python's own parser, resolution of imports and `self` | see [Python](#python) |
| C# | syntax | a **.NET SDK**: compiler level (Roslyn) | see [C#](#c) |
| Rust, Ruby, PHP, C, C++, Scala | syntax | nothing | — |

### Java

| macOS | Debian, Ubuntu | Fedora, RHEL | Windows |
|---|---|---|---|
| `brew install openjdk@21` | `sudo apt install openjdk-21-jdk` | `sudo dnf install java-21-openjdk-devel` | `winget install EclipseAdoptium.Temurin.21.JDK` |

Check: `javac -version` prints 17 or newer. A JRE is not enough; it has no `javac`. With Homebrew, `brew info
openjdk@21` prints the one `ln -sfn` line that makes macOS find it.

Library calls (Spring, JPA, …) resolve once the project has been built once with Gradle or Maven, so its libraries
are in `~/.gradle` or `~/.m2`. rintel only reads those caches; it never runs the build.

### Kotlin

Kotlin is read from syntax with Node.js alone. For compiler level rintel uses the Kotlin compiler that Gradle or Maven
already downloaded: build any Kotlin project once (`./gradlew build` or `mvn compile`) and have a JDK as above. rintel
downloads nothing itself. `rintel doctor` names the compiler it found.

### Go

| macOS | Debian, Ubuntu | Fedora, RHEL | Windows |
|---|---|---|---|
| `brew install go` | `sudo apt install golang-go` | `sudo dnf install golang` | `winget install GoLang.Go` |

Distribution packages may lag behind; [go.dev/dl](https://go.dev/dl) has the current release. Check: `go version`.
Calls into dependencies resolve when they are in the module cache (`go mod download` in the project).

### Python

| macOS | Debian, Ubuntu | Fedora, RHEL | Windows |
|---|---|---|---|
| `brew install python` | `sudo apt install python3` | `sudo dnf install python3` | `winget install Python.Python.3.12` |

Check: `python3 --version` prints 3.8 or newer. On Windows, if `python3` opens the Microsoft Store, turn off the
"App execution aliases" for Python in Settings, or install from [python.org](https://python.org) with "Add to PATH".
rintel runs it isolated (`-I`) and only to parse; nothing from the project is imported.

### C#

| macOS | Debian, Ubuntu | Fedora, RHEL | Windows |
|---|---|---|---|
| `brew install --cask dotnet-sdk` | `sudo apt install dotnet-sdk-8.0` | `sudo dnf install dotnet-sdk-8.0` | `winget install Microsoft.DotNet.SDK.8` |

Check: `dotnet --list-sdks`. The Homebrew cask asks for your password, so run it in a terminal of your own. Package
calls resolve after `dotnet restore` (or a build) has put the packages in the NuGet cache.

## 4. Check

```sh
rintel doctor
```

It lists each tool, says for every language whether it is read at compiler level, from syntax, or not at all, and
prints the install command for this system next to anything missing. A scan says the same in its warnings, e.g.
"Java files were read from syntax only: no JDK with javac on PATH".

## Uninstall

Delete the `rintel` binary, the `.ri/` folder in each analyzed repository, and rintel's cache (adapters it unpacked or
compiled): `~/Library/Caches/rintel` on macOS, `~/.cache/rintel` on Linux, `%LocalAppData%\rintel` on Windows.

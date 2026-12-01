# Adapters

One adapter per language family. Each reads source files and writes the same JSON Lines IR; the Go core knows no language.

| File | Language | Runs with |
|---|---|---|
| `Adapter.java` | Java | the user's JDK (`javac` API); compiled once into the user cache |
| `../goadapter.go` | Go | in-process (`go/parser`, `go/types`) |
| `ts-adapter.js` | TypeScript, JavaScript, Vue | the user's Node.js and the bundled TypeScript compiler |
| `py_adapter.py` | Python | the user's `python3` (`ast` only, run with `-I`) |
| `KtAdapter.java` | Kotlin calls at compiler level | the user's JDK and the Kotlin compiler (`kotlin-compiler-embeddable`) from the Gradle or Maven cache, front end only; compiled once per compiler into the user cache |
| `CsAdapter.cs` | C# calls at compiler level | the user's .NET SDK: compiled once per SDK with its `csc.dll`, run with its Roslyn |
| `tree-adapter.js` + `tree/*.js` | Kotlin, C#, Rust, Ruby, PHP, C, C++, Scala (syntax only); Java, Go and Python when their toolchain is missing | the user's Node.js and the bundled web-tree-sitter with prebuilt grammars |

## Bundled third-party code: web-tree-sitter 0.27.2 and grammars

`tree-sitter-0.27.2.tar.gz` contains, unmodified, `web-tree-sitter.cjs` and `web-tree-sitter.wasm` from the npm package
`web-tree-sitter@0.27.2`, and the `tree-sitter-<language>.wasm` file shipped in each grammar's npm package, renamed to
`grammars/<language>.wasm`. All are MIT-licensed; their `LICENSE` files are under `licenses/`. `manifest.json` lists
each package with the SHA-256 of the npm tarball it came from:

| Grammar | npm package |
|---|---|
| c | `tree-sitter-c@0.24.1` |
| cpp | `tree-sitter-cpp@0.23.4` |
| c_sharp | `tree-sitter-c-sharp@0.24.0` |
| rust | `tree-sitter-rust@0.24.0` |
| ruby | `tree-sitter-ruby@0.23.1` |
| php | `tree-sitter-php@0.24.2` |
| scala | `tree-sitter-scala@0.24.0` |
| kotlin | `@tree-sitter-grammars/tree-sitter-kotlin@1.1.0` |
| java | `tree-sitter-java@0.23.5` |
| go | `tree-sitter-go@0.25.0` |
| python | `tree-sitter-python@0.25.0` |

Swift and Dart are not included: no grammar built for this runtime's module format is published (the ones in older
bundles target web-tree-sitter 0.20 and fail to load here).

To rebuild the archive:

```sh
npm pack web-tree-sitter@0.27.2 tree-sitter-c@0.24.1 tree-sitter-cpp@0.23.4 tree-sitter-c-sharp@0.24.0 \
  tree-sitter-rust@0.24.0 tree-sitter-ruby@0.23.1 tree-sitter-php@0.24.2 tree-sitter-scala@0.24.0 \
  @tree-sitter-grammars/tree-sitter-kotlin@1.1.0 tree-sitter-java@0.23.5 tree-sitter-go@0.25.0 \
  tree-sitter-python@0.25.0                           # compare each tarball's SHA-256 with manifest.json
mkdir -p tree-sitter/grammars tree-sitter/licenses
# from web-tree-sitter: web-tree-sitter.cjs, web-tree-sitter.wasm -> tree-sitter/, LICENSE -> licenses/web-tree-sitter-LICENSE
# from each grammar: tree-sitter-<l>.wasm -> grammars/<l>.wasm, LICENSE -> licenses/<l>-LICENSE
COPYFILE_DISABLE=1 tar -czf tree-sitter-0.27.2.tar.gz tree-sitter
```

Upgrading means replacing the archive and the `//go:embed` line in `../adapters.go`. A grammar must be built for the
runtime's ABI (web-tree-sitter 0.25+ loads ABI 13 to 15); check that it loads before bundling it.

## Bundled third-party code: TypeScript 5.9.3

`typescript-5.9.3.tar.gz` contains `lib/typescript.js`, the `lib/lib*.d.ts` standard library declarations, `LICENSE.txt` and
`ThirdPartyNoticeText.txt` from the npm package `typescript@5.9.3` (Apache-2.0, © Microsoft Corporation). Nothing in it is modified.

- Source: `https://registry.npmjs.org/typescript/-/typescript-5.9.3.tgz`
- SHA-256 of that tarball: `10e108c9cf7d5f2879053dff18515fb405abf2ccef63eaaf017d9c571687a1d3`
- Vulnerability check: `osv-scanner` on `typescript@5.9.3` reports no known issues (checked 2026-11-26).

It is bundled so that analysis never executes anything from the analyzed repository's `node_modules`, and so that a project on
any TypeScript version (including 7, which no longer has this compiler API) is analyzed the same way.

To rebuild the archive from a fresh download:

```sh
npm pack typescript@5.9.3 && shasum -a 256 typescript-5.9.3.tgz   # compare with the hash above
tar xzf typescript-5.9.3.tgz
mkdir -p typescript/lib && cp package/lib/typescript.js package/lib/lib*.d.ts typescript/lib/
cp package/LICENSE.txt package/ThirdPartyNoticeText.txt typescript/
node -e "const p=require('./package/package.json');require('fs').writeFileSync('typescript/package.json',JSON.stringify({name:p.name,version:p.version,license:p.license,main:'lib/typescript.js'},null,1))"
COPYFILE_DISABLE=1 tar -czf typescript-5.9.3.tar.gz typescript
```

Upgrading means replacing the archive, the `//go:embed` line in `../adapters.go`, and re-running the vulnerability check.

package main

import (
	_ "embed"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// Kotlin at compiler level. The tree-sitter adapter reads Kotlin's declarations, metrics and control flow; when the
// Kotlin compiler is in the local Gradle or Maven cache (any Kotlin project built with Gradle or Maven puts it there)
// its front end resolves the calls and field uses instead, the way javac does for Java. rintel downloads nothing: no
// compiler in the cache means syntax-only Kotlin, with a note in `rintel doctor`.

//go:embed adapter/KtAdapter.java
var ktAdapterSrc []byte

// The compiler and what it needs at run time. Only kotlin-compiler-embeddable and kotlin-stdlib are required.
var ktCompilerDeps = []struct{ group, artifact string }{
	{"org.jetbrains.kotlin", "kotlin-stdlib"}, {"org.jetbrains.kotlin", "kotlin-script-runtime"}, {"org.jetbrains.kotlin", "kotlin-reflect"},
	{"org.jetbrains.kotlin", "kotlin-daemon-embeddable"}, {"org.jetbrains.kotlin", "kotlin-build-tools-api"},
	{"org.jetbrains.intellij.deps", "trove4j"}, {"org.jetbrains.kotlinx", "kotlinx-coroutines-core-jvm"}, {"org.jetbrains", "annotations"},
}

// cachedArtifact finds group:artifact in the Gradle and Maven caches: the jar of the given version if there is one,
// else of the highest cached version. "" when there is none.
func cachedArtifact(group, artifact, version string) (jar, found string) {
	type hit struct{ v, path string }
	var hits []hit
	for _, root := range jarRoots() {
		for _, dir := range []string{filepath.Join(root, group, artifact), filepath.Join(root, filepath.FromSlash(strings.ReplaceAll(group, ".", "/")), artifact)} {
			versions, _ := os.ReadDir(dir)
			for _, v := range versions {
				name := artifact + "-" + v.Name() + ".jar"
				if p := filepath.Join(dir, v.Name(), name); fileExists(p) { // Maven layout
					hits = append(hits, hit{v.Name(), p})
				}
				hashes, _ := os.ReadDir(filepath.Join(dir, v.Name())) // Gradle layout: one directory per file hash
				for _, h := range hashes {
					if p := filepath.Join(dir, v.Name(), h.Name(), name); h.IsDir() && fileExists(p) {
						hits = append(hits, hit{v.Name(), p})
					}
				}
			}
		}
	}
	sort.Slice(hits, func(i, j int) bool { return versionLess(hits[j].v, hits[i].v) }) // newest first
	for _, h := range hits {
		if h.v == version {
			return h.path, h.v
		}
	}
	if len(hits) == 0 {
		return "", ""
	}
	return hits[0].path, hits[0].v
}

// kotlinCompiler returns the newest cached Kotlin compiler with its run-time jars, and its version.
func kotlinCompiler() (jars []string, version string) {
	jar, version := cachedArtifact("org.jetbrains.kotlin", "kotlin-compiler-embeddable", "")
	if jar == "" {
		return nil, ""
	}
	jars = []string{jar}
	for _, d := range ktCompilerDeps {
		if j, _ := cachedArtifact(d.group, d.artifact, version); j != "" {
			jars = append(jars, j)
		} else if d.artifact == "kotlin-stdlib" {
			return nil, "" // the compiler cannot start without it
		}
	}
	return jars, version
}

// kotlinVersion is the cached compiler's version, "" without one: part of the scan version, so that a compiler
// appearing in the cache later makes the next scan re-read Kotlin at compiler level.
func kotlinVersion() string {
	_, v := kotlinCompiler()
	return v
}

// ktAdapterDir compiles the Kotlin adapter against this compiler once; a compiler whose API it does not fit fails here.
func ktAdapterDir(jars []string) (string, error) {
	dir, err := cacheDir("kt-" + hashOf(append(append([]byte{}, ktAdapterSrc...), jars[0]...))[:12])
	if err != nil {
		return "", err
	}
	if fileExists(filepath.Join(dir, "KtAdapter.class")) {
		return dir, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	src := filepath.Join(dir, "KtAdapter.java")
	if err := os.WriteFile(src, ktAdapterSrc, 0o644); err != nil {
		return "", err
	}
	if out, err := exec.Command("javac", "-nowarn", "-d", dir, "-cp", strings.Join(jars, string(os.PathListSeparator)), src).CombinedOutput(); err != nil {
		os.Remove(filepath.Join(dir, "KtAdapter.class"))
		return "", fmt.Errorf("the Kotlin compiler in the cache (%s) does not fit: %s", filepath.Base(jars[0]), firstLine(string(out)))
	}
	return dir, nil
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}

// failure says why an adapter process failed: its exit status and the exception it died of, not the whole trace.
func failure(err error) string {
	lines := strings.Split(err.Error(), "\n")
	why := ""
	for _, l := range lines[1:] {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "Caused by: ") {
			why = strings.TrimPrefix(l, "Caused by: ") // the innermost cause is the last one
		} else if why == "" && (strings.Contains(l, "Exception") || strings.Contains(l, "Error")) && !strings.HasPrefix(l, "at ") {
			why = l
		}
	}
	if why == "" {
		return lines[0]
	}
	return lines[0] + ": " + why
}

// isKotlin is a Kotlin source file. Scripts (.kts: build files, settings) need script definitions the front end does
// not have here; they stay with the tree-sitter adapter.
func isKotlin(f string) bool { return strings.HasSuffix(f, ".kt") }

func kotlinOnly(files []string) []string {
	var out []string
	for _, f := range files {
		if isKotlin(f) {
			out = append(out, f)
		}
	}
	return out
}

// kotlinAdapter runs the compiler adapter on a module's Kotlin files. classpath is the module's libraries (the same
// jars the Java adapter gets), javaRoots its Java source roots, so Kotlin calls into Java code resolve.
func kotlinAdapter(root string, files, emit, classpath, javaRoots []string) ([]irLine, error) {
	jars, _ := kotlinCompiler()
	if jars == nil {
		return nil, nil
	}
	dir, err := ktAdapterDir(jars)
	if err != nil {
		return nil, err
	}
	cp := append([]string{jars[1]}, classpath...) // kotlin-stdlib first: the analyzed code sees the standard library
	run := strings.Join(append([]string{dir}, jars...), string(os.PathListSeparator))
	return runProcess("Kotlin", map[string]any{"protocol": 1, "root": root, "files": files, "emit": emit, "classpath": cp, "java_roots": javaRoots},
		"java", "-Xmx4g", "-cp", run, "KtAdapter")
}

// mergeKotlin replaces what the tree-sitter adapter guessed about Kotlin calls and field uses with what the compiler
// resolved. A compiler edge to a Kotlin declaration of this run that the tree-sitter adapter did not declare means the
// two disagree on an ID: it is left out and counted, so the disagreement shows instead of creating a phantom symbol.
func mergeKotlin(tree, kt []irLine, emit []string) (merged []irLine, mismatched int) {
	declared, bases := map[string]bool{}, map[string]bool{}
	for _, l := range tree {
		if l.Kind == "symbol" {
			declared[l.ID] = true
		}
	}
	for _, f := range emit {
		bases["kt:"+strings.TrimSuffix(f, filepath.Ext(f))] = true
	}
	// kt:src/a/User.User#name -> kt:src/a/User: the file part ends at the first dot after the last slash
	inRun := func(id string) bool {
		if !strings.HasPrefix(id, "kt:") || strings.HasPrefix(id, "kt:lib/") {
			return false
		}
		i := strings.LastIndex(id, "/") + 1
		if j := strings.Index(id[i:], "."); j >= 0 {
			return bases[id[:i+j]]
		}
		return false
	}
	for _, l := range tree {
		if isKotlin(l.File) && (l.Kind == "unresolved" || l.Kind == "ref" && (l.Relation == "calls" || l.Relation == "uses" && strings.Contains(l.To, "#"))) {
			continue
		}
		merged = append(merged, l)
	}
	for _, l := range kt {
		switch l.Kind {
		case "ref":
			if inRun(l.To) && !declared[l.To] || inRun(l.From) && !declared[l.From] {
				mismatched++
				continue
			}
			merged = append(merged, l)
		case "unresolved", "missing":
			merged = append(merged, l)
		}
	}
	return merged, mismatched
}

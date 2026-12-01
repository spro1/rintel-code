package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// C# at compiler level. The tree-sitter adapter reads C#'s declarations, metrics and control flow; when a .NET SDK is
// installed, Roslyn (which ships inside it) resolves the calls and member uses instead. Libraries come from what the
// build resolved (obj/project.assets.json) or, before a build, from the NuGet cache by the versions the .csproj names.
// rintel restores and downloads nothing: no SDK means syntax-only C#, with a note in `rintel doctor`.

//go:embed adapter/CsAdapter.cs
var csAdapterSrc []byte

// dotnetRoot is the .NET installation: the directory of `dotnet` on PATH, else the installers' default places.
func dotnetRoot() string {
	var cands []string
	if p, err := exec.LookPath("dotnet"); err == nil {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			cands = append(cands, filepath.Dir(r))
		}
	}
	home, _ := os.UserHomeDir()
	cands = append(cands, os.Getenv("DOTNET_ROOT"), "/usr/local/share/dotnet", "/usr/share/dotnet", "/usr/lib/dotnet", filepath.Join(home, ".dotnet"), `C:\Program Files\dotnet`)
	for _, c := range cands {
		if c != "" && fileExists(filepath.Join(c, dotnetExe())) {
			return c
		}
	}
	return ""
}

func dotnetExe() string {
	if filepath.Separator == '\\' {
		return "dotnet.exe"
	}
	return "dotnet"
}

// newestDir is the subdirectory of dir with the highest version name that holds rel, or "".
func newestDir(dir, rel string) string {
	entries, _ := os.ReadDir(dir)
	var vs []string
	for _, e := range entries {
		if e.IsDir() && fileExists(filepath.Join(dir, e.Name(), rel)) {
			vs = append(vs, e.Name())
		}
	}
	sort.Slice(vs, func(i, j int) bool { return versionLess(vs[i], vs[j]) })
	if len(vs) == 0 {
		return ""
	}
	return filepath.Join(dir, vs[len(vs)-1])
}

// dotnetSDK is the newest installed SDK whose Roslyn has the C# compiler, with its version; "" without one.
func dotnetSDK() (sdk, version string) {
	root := dotnetRoot()
	if root == "" {
		return "", ""
	}
	sdk = newestDir(filepath.Join(root, "sdk"), filepath.Join("Roslyn", "bincore", "Microsoft.CodeAnalysis.CSharp.dll"))
	if sdk == "" {
		return "", ""
	}
	return sdk, filepath.Base(sdk)
}

// refPack lists the reference assemblies of a targeting pack (Microsoft.NETCore.App.Ref, Microsoft.AspNetCore.App.Ref).
func refPack(name string) []string {
	root := dotnetRoot()
	pack := newestDir(filepath.Join(root, "packs", name), "ref")
	if pack == "" {
		return nil
	}
	tfm := newestDir(filepath.Join(pack, "ref"), "")
	dlls, _ := filepath.Glob(filepath.Join(tfm, "*.dll"))
	return dlls
}

// csAdapterDir compiles the C# adapter with the SDK's own compiler once per SDK, next to copies of its Roslyn.
func csAdapterDir() (string, error) {
	sdk, version := dotnetSDK()
	if sdk == "" {
		return "", nil
	}
	dir, err := cacheDir("cs-" + hashOf(append(append([]byte{}, csAdapterSrc...), sdk...))[:12])
	if err != nil {
		return "", err
	}
	if fileExists(filepath.Join(dir, "CsAdapter.dll")) {
		return dir, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	bincore := filepath.Join(sdk, "Roslyn", "bincore")
	var rsp strings.Builder
	for _, r := range append(refPack("Microsoft.NETCore.App.Ref"), filepath.Join(bincore, "Microsoft.CodeAnalysis.dll"), filepath.Join(bincore, "Microsoft.CodeAnalysis.CSharp.dll")) {
		fmt.Fprintf(&rsp, "-r:%q\n", r)
		if strings.HasPrefix(filepath.Base(r), "Microsoft.CodeAnalysis") { // the adapter loads Roslyn from its own directory
			b, err := os.ReadFile(r)
			if err != nil {
				return "", err
			}
			if err := os.WriteFile(filepath.Join(dir, filepath.Base(r)), b, 0o644); err != nil {
				return "", err
			}
		}
	}
	files := map[string][]byte{
		"CsAdapter.cs":                 csAdapterSrc,
		"refs.rsp":                     []byte(rsp.String()),
		"CsAdapter.runtimeconfig.json": []byte(`{"runtimeOptions":{"tfm":"net8.0","rollForward":"LatestMajor","framework":{"name":"Microsoft.NETCore.App","version":"8.0.0"}}}`),
	}
	for name, b := range files {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
			return "", err
		}
	}
	cmd := exec.Command(filepath.Join(dotnetRoot(), dotnetExe()), "exec", filepath.Join(bincore, "csc.dll"), "-nologo", "-nowarn:CS8632,CS1701,CS1702", "-target:exe",
		"-out:"+filepath.Join(dir, "CsAdapter.dll"), "@"+filepath.Join(dir, "refs.rsp"), filepath.Join(dir, "CsAdapter.cs"))
	if out, err := cmd.CombinedOutput(); err != nil {
		os.Remove(filepath.Join(dir, "CsAdapter.dll"))
		return "", fmt.Errorf("the .NET SDK %s could not build the C# adapter: %s", version, firstLine(string(out)))
	}
	return dir, nil
}

var (
	csprojSdk      = regexp.MustCompile(`(?i)<Project[^>]*\bSdk="([^"]+)"`)
	csprojWebFw    = regexp.MustCompile(`(?i)<FrameworkReference\s+Include="Microsoft\.AspNetCore\.App"`)
	csprojPackage  = regexp.MustCompile(`(?is)<PackageReference\s+Include="([^"]+)"(?:\s+Version="([^"]*)")?\s*(?:/>|>(.*?)</PackageReference>)`)
	csprojVersion  = regexp.MustCompile(`(?is)<Version>\s*([^<\s]+)\s*</Version>`)
	centralVersion = regexp.MustCompile(`(?i)<PackageVersion\s+Include="([^"]+)"\s+Version="([^"]+)"`)
)

// csReferences are the assemblies a module's C# compiles against: the framework's reference assemblies, ASP.NET's
// for a web project, and the NuGet packages, as the last build resolved them or else as the .csproj names them.
func csReferences(root, module string) (refs []string) {
	refs = refPack("Microsoft.NETCore.App.Ref")
	web := false
	seen := map[string]bool{}
	add := func(p string) {
		if !seen[p] && fileExists(p) {
			seen[p] = true
			refs = append(refs, p)
		}
	}
	central := map[string]string{}
	if b, err := os.ReadFile(filepath.Join(root, "Directory.Packages.props")); err == nil {
		for _, m := range centralVersion.FindAllStringSubmatch(string(b), -1) {
			central[strings.ToLower(m[1])] = m[2]
		}
	}
	filepath.WalkDir(filepath.Join(root, module), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if n := d.Name(); p != filepath.Join(root, module) && (strings.HasPrefix(n, ".") || n == "node_modules" || n == "bin" || n == "obj") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".csproj") {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		text := string(b)
		if m := csprojSdk.FindStringSubmatch(text); m != nil && (strings.Contains(m[1], ".Web") || strings.Contains(m[1], "Razor")) || csprojWebFw.MatchString(text) {
			web = true
		}
		if assets := assetsReferences(filepath.Join(filepath.Dir(p), "obj", "project.assets.json")); assets != nil {
			for _, a := range assets {
				add(a)
			}
			return nil // the build resolved everything, transitive packages included
		}
		for _, m := range csprojPackage.FindAllStringSubmatch(text, -1) {
			v := m[2]
			if v == "" {
				if mv := csprojVersion.FindStringSubmatch(m[3]); mv != nil {
					v = mv[1]
				} else {
					v = central[strings.ToLower(m[1])]
				}
			}
			for _, dll := range nugetDlls(m[1], v) {
				add(dll)
			}
		}
		return nil
	})
	if web {
		refs = append(refs, refPack("Microsoft.AspNetCore.App.Ref")...)
	}
	return refs
}

func nugetRoot() string {
	if r := os.Getenv("NUGET_PACKAGES"); r != "" {
		return r
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".nuget", "packages")
}

// nugetDlls are a cached package's assemblies for the newest framework it targets: the version asked for, else the
// newest cached one.
func nugetDlls(id, version string) []string {
	dir := filepath.Join(nugetRoot(), strings.ToLower(id))
	v := filepath.Join(dir, strings.ToLower(version))
	if version == "" || !fileExists(v) {
		if v = newestDir(dir, "lib"); v == "" {
			return nil
		}
	}
	lib := filepath.Join(v, "lib")
	entries, _ := os.ReadDir(lib)
	best, rank := "", -1
	for _, e := range entries {
		if r := tfmRank(e.Name()); r > rank {
			best, rank = e.Name(), r
		}
	}
	if best == "" {
		return nil
	}
	dlls, _ := filepath.Glob(filepath.Join(lib, best, "*.dll"))
	return dlls
}

// tfmRank orders target frameworks a modern .NET can load: netX.Y highest, then netcoreapp, then netstandard.
func tfmRank(t string) int {
	var a, b int
	switch {
	case strings.HasPrefix(t, "netstandard"):
		fmt.Sscanf(t, "netstandard%d.%d", &a, &b)
		return 100 + a*10 + b
	case strings.HasPrefix(t, "netcoreapp"):
		fmt.Sscanf(t, "netcoreapp%d.%d", &a, &b)
		return 200 + a*10 + b
	case strings.HasPrefix(t, "net") && !strings.Contains(t, "-") && len(t) > 3 && strings.Contains(t, "."):
		fmt.Sscanf(t, "net%d.%d", &a, &b)
		return 300 + a*10 + b
	}
	return -1
}

// assetsReferences reads the compile assemblies NuGet resolved in the last restore; nil without that file.
func assetsReferences(path string) []string {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var a struct {
		Targets map[string]map[string]struct {
			Type    string
			Compile map[string]any
		}
		Libraries      map[string]struct{ Path string }
		PackageFolders map[string]any
	}
	if json.Unmarshal(b, &a) != nil {
		return nil
	}
	var folders []string
	for f := range a.PackageFolders {
		folders = append(folders, f)
	}
	var out []string
	for _, name := range sortedKeys(a.Targets) { // one framework is enough: the first, in name order for a stable result
		for lib, entry := range a.Targets[name] {
			if entry.Type != "package" {
				continue
			}
			for file := range entry.Compile {
				if !strings.HasSuffix(file, ".dll") {
					continue // "_._": a package with nothing to compile against
				}
				for _, f := range folders {
					if p := filepath.Join(f, a.Libraries[lib].Path, filepath.FromSlash(file)); fileExists(p) {
						out = append(out, p)
						break
					}
				}
			}
		}
		break
	}
	sort.Strings(out)
	return out
}

// dotnetVersion is the SDK Roslyn comes from, "" without one: part of the scan version, so installing .NET later
// makes the next scan re-read C# at compiler level.
func dotnetVersion() string {
	_, v := dotnetSDK()
	return v
}

func isCSharp(f string) bool { return strings.HasSuffix(f, ".cs") }

func onlyFiles(files []string, keep func(string) bool) []string {
	var out []string
	for _, f := range files {
		if keep(f) {
			out = append(out, f)
		}
	}
	return out
}

// csharpAdapter runs Roslyn on a module's C# files; nil, nil when no .NET SDK is installed.
func csharpAdapter(root, module string, files, emit []string) ([]irLine, error) {
	dir, err := csAdapterDir()
	if err != nil || dir == "" {
		return nil, err
	}
	return runProcess("C#", map[string]any{"protocol": 1, "root": root, "files": files, "emit": emit, "references": csReferences(root, module)},
		filepath.Join(dotnetRoot(), dotnetExe()), filepath.Join(dir, "CsAdapter.dll"))
}

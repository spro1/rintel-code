package main

import (
	"os"
	"path/filepath"
	"testing"
)

// With a .NET SDK installed, Roslyn resolves C# calls and member uses on the IDs the tree-sitter adapter declares.
func TestCSharpCompiler(t *testing.T) {
	if sdk, _ := dotnetSDK(); sdk == "" {
		t.Skip("no .NET SDK")
	}
	dir := copyDemo(t, "testdata/csdemo")
	db := mustScan(t, dir, false)
	var warnings string
	db.QueryRow(`SELECT COALESCE(json_extract(stats_json, '$.warnings'), '') FROM scans ORDER BY id DESC LIMIT 1`).Scan(&warnings)
	if warnings != "" {
		t.Errorf("warnings: %s", warnings)
	}
	const users, ctl = "cs:src/Users/", "cs:src/Orders/OrderController."
	edge := func(from, to, rel string) bool {
		var n int
		db.QueryRow(`SELECT COUNT(*) FROM dependencies WHERE src=? AND dst=? AND relation=? AND evidence_level='resolved'`, from, to, rel).Scan(&n)
		return n > 0
	}
	for _, c := range []struct{ from, to, rel string }{
		{users + "UserService.UserService#Create", users + "UserRepository.IUserRepository#Save", "calls"},
		{users + "UserService.UserService#Create", users + "User.User#constructor", "calls"},
		{ctl + "OrderController#Place", users + "UserService.UserService#Create", "calls"},
		{ctl + "OrderController#Place", ctl + "Audit#Log", "calls"},
		{ctl + "OrderController#Place", users + "User.User#Name", "uses"},
		// the framework's reference assemblies are on the compilation: its calls are facts too
		{ctl + "OrderController#Place", "cs:lib/System.String#IsNullOrEmpty", "calls"},
	} {
		if !edge(c.from, c.to, c.rel) {
			t.Errorf("missing %s %s -> %s", c.rel, c.from, c.to)
		}
	}
	var guesses int
	db.QueryRow(`SELECT COUNT(*) FROM dependencies WHERE file LIKE '%.cs' AND relation='calls' AND evidence_level='heuristic' AND COALESCE(rule,'')<>'class-hierarchy'`).Scan(&guesses)
	if guesses != 0 {
		t.Errorf("%d syntax guesses left among C# calls", guesses)
	}
}

// Libraries come from the last restore when there is one, else from the NuGet cache by the .csproj's versions.
func TestCSharpReferences(t *testing.T) {
	if r := tfmRank("net8.0"); r <= tfmRank("netstandard2.1") || r <= tfmRank("netcoreapp3.1") || tfmRank("net8.0") >= tfmRank("net9.0") || tfmRank("net48-windows") != -1 {
		t.Error("framework order")
	}
	nuget := t.TempDir()
	t.Setenv("NUGET_PACKAGES", nuget)
	write := func(p string) {
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte("x"), 0o644)
	}
	write(filepath.Join(nuget, "mediatr", "12.0.0", "lib", "netstandard2.0", "MediatR.dll"))
	write(filepath.Join(nuget, "mediatr", "12.0.0", "lib", "net8.0", "MediatR.dll"))
	write(filepath.Join(nuget, "mediatr", "11.0.0", "lib", "net6.0", "MediatR.dll"))
	if got := nugetDlls("MediatR", "12.0.0"); len(got) != 1 || filepath.Base(filepath.Dir(got[0])) != "net8.0" {
		t.Errorf("declared version: %v", got)
	}
	if got := nugetDlls("MediatR", "9.9.9"); len(got) != 1 || !filepath.IsAbs(got[0]) || filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(got[0])))) != "12.0.0" {
		t.Errorf("not cached: the newest cached version, got %v", got)
	}

	repo := t.TempDir()
	write(filepath.Join(repo, "App", "App.csproj"))
	os.WriteFile(filepath.Join(repo, "App", "App.csproj"), []byte(`<Project Sdk="Microsoft.NET.Sdk.Web"><ItemGroup><PackageReference Include="MediatR" Version="12.0.0" /></ItemGroup></Project>`), 0o644)
	has := func(refs []string, name string) bool {
		for _, r := range refs {
			if filepath.Base(r) == name {
				return true
			}
		}
		return false
	}
	if refs := csReferences(repo, "."); !has(refs, "MediatR.dll") {
		t.Errorf("PackageReference not resolved: %d refs", len(refs))
	}
	// after a restore, project.assets.json is the truth: transitive packages included
	write(filepath.Join(nuget, "automapper", "13.0.1", "lib", "net6.0", "AutoMapper.dll"))
	write(filepath.Join(repo, "App", "obj", "project.assets.json"))
	os.WriteFile(filepath.Join(repo, "App", "obj", "project.assets.json"), []byte(`{
	  "targets": {"net8.0": {"AutoMapper/13.0.1": {"type": "package", "compile": {"lib/net6.0/AutoMapper.dll": {}}},
	                         "Empty/1.0.0": {"type": "package", "compile": {"lib/net8.0/_._": {}}},
	                         "Other/1.0.0": {"type": "project"}}},
	  "libraries": {"AutoMapper/13.0.1": {"path": "automapper/13.0.1"}},
	  "packageFolders": {"`+filepath.ToSlash(nuget)+`/": {}}}`), 0o644)
	if refs := csReferences(repo, "."); !has(refs, "AutoMapper.dll") || has(refs, "MediatR.dll") {
		t.Errorf("assets file not used: %v", refs[len(refs)-3:])
	}
}

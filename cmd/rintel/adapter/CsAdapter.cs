// rintel C# compiler adapter (protocol 1). The tree-sitter adapter reads C#'s declarations, metrics and control flow;
// this one replaces its call and member-use edges with Roslyn's semantic model, using the Roslyn that ships in the
// user's .NET SDK. It builds a compilation in memory (nothing is emitted) and runs nothing from the repository. IDs
// follow the tree-sitter adapter exactly (file path, class nesting, overload types), so its edges land on the same
// symbols. Reads one JSON request on stdin, writes JSON Lines IR on stdout.
using System;
using System.Collections.Generic;
using System.IO;
using System.Linq;
using System.Text;
using System.Text.Json;
using Microsoft.CodeAnalysis;
using Microsoft.CodeAnalysis.CSharp;
using Microsoft.CodeAnalysis.CSharp.Syntax;

static class CsAdapter
{
    static readonly StringBuilder Out = new();
    static readonly HashSet<SyntaxTree> OurTrees = new();
    static readonly HashSet<string> Used = new(); // one uses edge per pair, as the other adapters write

    static int Main()
    {
        using var doc = JsonDocument.Parse(Console.In.ReadToEnd());
        var req = doc.RootElement;
        string root = req.GetProperty("root").GetString()!;
        List<string> Strings(string k) => req.TryGetProperty(k, out var v) && v.ValueKind == JsonValueKind.Array ? v.EnumerateArray().Select(x => x.GetString()!).ToList() : new();
        var emit = Strings("emit").ToHashSet();
        var trees = new List<SyntaxTree>();
        foreach (var f in Strings("files"))
        {
            string text;
            try { text = File.ReadAllText(Path.Combine(root, f)); } catch (IOException) { continue; }
            var t = CSharpSyntaxTree.ParseText(text.Replace("\r\n", "\n"), new CSharpParseOptions(LanguageVersion.Preview), path: f);
            trees.Add(t);
            OurTrees.Add(t);
        }
        var refs = Strings("references").Where(File.Exists).Select(p => (MetadataReference)MetadataReference.CreateFromFile(p)).ToList();
        var comp = CSharpCompilation.Create("rintel", trees, refs, new CSharpCompilationOptions(OutputKind.DynamicallyLinkedLibrary, nullableContextOptions: NullableContextOptions.Enable));
        Put($"{{\"kind\":\"header\",\"protocol\":1,\"adapter\":\"csharp\",\"version\":{Q(typeof(CSharpCompilation).Assembly.GetName().Version!.ToString())}}}");
        var missing = new SortedSet<string>(StringComparer.Ordinal);
        foreach (var t in trees.Where(t => emit.Contains(t.FilePath)))
        {
            var model = comp.GetSemanticModel(t);
            foreach (var node in t.GetRoot().DescendantNodes())
            {
                switch (node)
                {
                    case UsingDirectiveSyntax u when u.Alias == null && u.StaticKeyword.IsKind(SyntaxKind.None) && u.NamespaceOrType != null:
                        if (model.GetSymbolInfo(u.NamespaceOrType).Symbol == null) missing.Add(u.NamespaceOrType.ToString());
                        break;
                    case InvocationExpressionSyntax inv: Invocation(model, inv); break;
                    case BaseObjectCreationExpressionSyntax oc: Creation(model, oc); break;
                    case SimpleNameSyntax name: MemberUse(model, name); break;
                }
            }
        }
        foreach (var p in missing) Put($"{{\"kind\":\"missing\",\"text\":{Q(p)}}}");
        Console.Out.Write(Out);
        return 0;
    }

    // ---- edges
    static void Invocation(SemanticModel model, InvocationExpressionSyntax inv)
    {
        var from = Enclosing(inv);
        if (from == null) return;
        var info = model.GetSymbolInfo(inv);
        if (info.Symbol is not IMethodSymbol m)
        {
            // no method and no candidates: a type or member from a library that is not referenced
            if (info.Symbol == null && info.CandidateSymbols.IsEmpty && !IsLocalCallable(model, inv.Expression)) Unresolved(from, inv, "missing-classpath");
            return;
        }
        if (m.MethodKind == MethodKind.DelegateInvoke || m.MethodKind == MethodKind.LocalFunction || m.MethodKind == MethodKind.AnonymousFunction) return;
        m = (m.ReducedFrom ?? m).OriginalDefinition;
        var to = Target(m);
        if (to != null) Ref(from, to, "calls", inv);
    }

    static bool IsLocalCallable(SemanticModel model, ExpressionSyntax e) =>
        model.GetSymbolInfo(e).Symbol is ILocalSymbol or IParameterSymbol;

    static void Creation(SemanticModel model, BaseObjectCreationExpressionSyntax oc)
    {
        var from = Enclosing(oc);
        if (from == null) return;
        var info = model.GetSymbolInfo(oc);
        if (info.Symbol is not IMethodSymbol ctor)
        {
            if (info.Symbol == null && info.CandidateSymbols.IsEmpty) Unresolved(from, oc, "missing-classpath");
            return;
        }
        ctor = ctor.OriginalDefinition;
        var decl = Ours(ctor).OfType<ConstructorDeclarationSyntax>().FirstOrDefault();
        if (decl != null) { var id = CtorId(decl); if (id != null) Ref(from, id, "calls", oc); return; }
        var type = ctor.ContainingType;
        var td = Ours(type).OfType<BaseTypeDeclarationSyntax>().FirstOrDefault();
        Ref(from, td != null ? ClassId(td) : "cs:lib/" + Fq(type), "uses", oc);
    }

    /** A property, field or event read or written, or a primary-constructor parameter used as state. */
    static void MemberUse(SemanticModel model, SimpleNameSyntax name)
    {
        if (name.Parent is InvocationExpressionSyntax || name.Parent is MemberAccessExpressionSyntax ma && ma.Name == name && ma.Parent is InvocationExpressionSyntax inv && inv.Expression == ma) return;
        var s = model.GetSymbolInfo(name).Symbol;
        if (s is not (IPropertySymbol or IFieldSymbol or IEventSymbol or IParameterSymbol)) return;
        string? to = null;
        foreach (var d in Ours(s.OriginalDefinition))
        {
            to = d switch
            {
                PropertyDeclarationSyntax p => p.Parent is TypeDeclarationSyntax c ? ClassId(c) + "#" + p.Identifier.Text : null,
                VariableDeclaratorSyntax v when v.Parent?.Parent is BaseFieldDeclarationSyntax f && f.Parent is TypeDeclarationSyntax c => ClassId(c) + "#" + v.Identifier.Text,
                ParameterSyntax p when p.Parent?.Parent is TypeDeclarationSyntax c => ClassId(c) + "#" + p.Identifier.Text, // records, primary constructors
                _ => null,
            };
            if (to != null) break;
        }
        var from = Enclosing(name);
        if (to != null && from != null && from != to) Ref(from, to, "uses", name);
    }

    /** The ID of a method: a repository declaration's own, or a library one under cs:lib/. */
    static string? Target(IMethodSymbol m)
    {
        foreach (var d in Ours(m))
            return d switch { MethodDeclarationSyntax md => MethodId(md), ConstructorDeclarationSyntax cd => CtorId(cd), _ => null };
        if (m.DeclaringSyntaxReferences.Length > 0) return null; // declared in source we were not given
        return "cs:lib/" + Fq(m.ContainingType) + "#" + m.Name;
    }

    static IEnumerable<SyntaxNode> Ours(ISymbol s) =>
        s.DeclaringSyntaxReferences.Where(r => OurTrees.Contains(r.SyntaxTree)).Select(r => r.GetSyntax());

    static string Fq(INamedTypeSymbol t)
    {
        var outer = t.ContainingType != null ? Fq(t.ContainingType) : t.ContainingNamespace is { IsGlobalNamespace: false } ns ? ns.ToDisplayString() : "";
        return outer == "" ? t.Name : outer + "." + t.Name;
    }

    // ---- IDs, exactly as the tree-sitter adapter makes them (tree-adapter.js Cls/link, tree/csharp.js)
    static string Base(SyntaxTree t) => "cs:" + NoExt(t.FilePath);
    static string NoExt(string p) { var i = p.LastIndexOf('.'); return i > p.LastIndexOf('/') ? p[..i] : p; }

    static string ClassId(BaseTypeDeclarationSyntax t) =>
        t.Parent is BaseTypeDeclarationSyntax outer ? ClassId(outer) + "." + t.Identifier.Text : Base(t.SyntaxTree) + "." + t.Identifier.Text;

    static string? MethodId(MethodDeclarationSyntax m)
    {
        if (m.Parent is not TypeDeclarationSyntax c) return null;
        var n = c.Members.OfType<MethodDeclarationSyntax>().Count(x => x.Identifier.Text == m.Identifier.Text);
        return ClassId(c) + "#" + m.Identifier.Text + (n > 1 ? Sig(m.ParameterList) : "");
    }

    static string? CtorId(ConstructorDeclarationSyntax k)
    {
        if (k.Parent is not TypeDeclarationSyntax c) return null;
        var n = c.Members.OfType<ConstructorDeclarationSyntax>().Count();
        return ClassId(c) + "#constructor" + (n > 1 ? Sig(k.ParameterList) : "");
    }

    static string Sig(ParameterListSyntax ps) => "(" + string.Join(",", ps.Parameters.Select(p => SimpleType(p.Type?.ToString() ?? ""))) + ")";

    /** The tree-sitter adapter's simpleType: `List<User>?` → List, `Acme.User` → User. */
    static string SimpleType(string t)
    {
        if (t.Length == 0) return "";
        var lt = t.IndexOf('<'); if (lt >= 0) t = t[..lt];
        var sq = t.IndexOf('['); if (sq >= 0) t = t[..sq];
        t = System.Text.RegularExpressions.Regex.Replace(t, "[?*&!]", " ");
        t = System.Text.RegularExpressions.Regex.Replace(t, @"\b(mut|const|dyn|impl|ref|out|in|readonly|volatile|struct|class|enum|unsigned|signed)\b", " ").Trim();
        var parts = System.Text.RegularExpressions.Regex.Split(t, @"::|\.|\\|\s+").Where(s => s.Length > 0).ToArray();
        return parts.Length == 0 ? "" : parts[^1];
    }

    /** The symbol a piece of code belongs to: its method, constructor or property, else its type, else its file. */
    static string? Enclosing(SyntaxNode n)
    {
        for (var p = n.Parent; p != null; p = p.Parent)
        {
            switch (p)
            {
                case LocalFunctionStatementSyntax: continue; // not a symbol: its calls are its method's
                case MethodDeclarationSyntax m: return MethodId(m);
                case ConstructorDeclarationSyntax c: return CtorId(c);
                case PropertyDeclarationSyntax pr when pr.Parent is TypeDeclarationSyntax t: return ClassId(t) + "#" + pr.Identifier.Text;
                case BaseTypeDeclarationSyntax t: return ClassId(t);
                case CompilationUnitSyntax: return "cs:" + n.SyntaxTree.FilePath;
            }
        }
        return null;
    }

    // ---- output
    static void Ref(string from, string to, string relation, SyntaxNode at)
    {
        if (from == to || relation == "uses" && !Used.Add(from + "|" + to)) return;
        Put($"{{\"kind\":\"ref\",\"from\":{Q(from)},\"to\":{Q(to)},\"relation\":{Q(relation)},\"evidence\":\"resolved\",\"file\":{Q(at.SyntaxTree.FilePath)},\"range\":{Range(at)}}}");
    }

    static void Unresolved(string from, SyntaxNode at, string reason)
    {
        var t = System.Text.RegularExpressions.Regex.Replace(at.ToString(), @"\s+", " ");
        if (t.Length > 120) t = t[..120];
        Put($"{{\"kind\":\"unresolved\",\"from\":{Q(from)},\"text\":{Q(t)},\"reason\":{Q(reason)},\"file\":{Q(at.SyntaxTree.FilePath)},\"range\":{Range(at)}}}");
    }

    static string Range(SyntaxNode n)
    {
        var s = n.SyntaxTree.GetLineSpan(n.Span);
        return $"[{s.StartLinePosition.Line + 1},{s.StartLinePosition.Character + 1},{s.EndLinePosition.Line + 1},{s.EndLinePosition.Character + 1}]";
    }

    static void Put(string s) => Out.Append(s).Append('\n');
    static string Q(string s) => JsonSerializer.Serialize(s);
}

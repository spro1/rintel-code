import java.io.*;
import java.lang.reflect.*;
import java.nio.charset.StandardCharsets;
import java.nio.file.*;
import java.util.*;
import org.jetbrains.kotlin.cli.common.CLIConfigurationKeys;
import org.jetbrains.kotlin.cli.common.messages.MessageCollector;
import org.jetbrains.kotlin.cli.jvm.compiler.*;
import org.jetbrains.kotlin.cli.jvm.config.JvmContentRootsKt;
import org.jetbrains.kotlin.com.intellij.openapi.Disposable;
import org.jetbrains.kotlin.com.intellij.openapi.project.Project;
import org.jetbrains.kotlin.com.intellij.openapi.util.Disposer;
import org.jetbrains.kotlin.com.intellij.psi.*;
import org.jetbrains.kotlin.com.intellij.testFramework.LightVirtualFile;
import org.jetbrains.kotlin.config.*;
import org.jetbrains.kotlin.descriptors.*;
import org.jetbrains.kotlin.idea.KotlinFileType;
import org.jetbrains.kotlin.psi.*;
import org.jetbrains.kotlin.resolve.*;
import org.jetbrains.kotlin.resolve.calls.model.ResolvedCall;

/**
 * rintel Kotlin compiler adapter (protocol 1). The tree-sitter adapter reads Kotlin's declarations, metrics and
 * control flow; this one replaces its call and field-use edges with what the Kotlin compiler's resolver says, using
 * the compiler the project already has in the Gradle cache. It runs the front end only (no code generation) and runs
 * nothing from the repository. IDs follow the tree-sitter adapter exactly, so its edges land on the same symbols.
 */
public class KtAdapter {
    static final StringBuilder OUT = new StringBuilder();
    static final Set<String> used = new HashSet<>(); // one uses edge per pair, as the other adapters write
    static Map<PsiFile, String> rel = new HashMap<>();
    static Map<String, int[]> lineStarts = new HashMap<>();
    static BindingContext bc;

    public static void main(String[] a) throws Exception {
        Map<String, Object> req = Json.object(new String(System.in.readAllBytes(), StandardCharsets.UTF_8));
        String root = (String) req.get("root");
        List<String> files = Json.strings(req.get("files")), emit = Json.strings(req.get("emit")), cp = Json.strings(req.get("classpath")), javaRoots = Json.strings(req.get("java_roots"));
        // the IntelliJ code inside older compilers cannot parse a four-part JDK version such as 25.0.4.1
        for (String k : new String[]{"java.runtime.version", "java.version"}) {
            String v = System.getProperty(k);
            // and a 2.0 compiler knows no JDK after 21: it only asks whether the JDK is 9 or later
            if (v != null) System.setProperty(k, Integer.parseInt(v.replaceAll("^(\\d+).*$", "$1")) > 21 ? "21.0.0" : v.replaceAll("^(\\d+(?:\\.\\d+){0,2}).*$", "$1"));
        }
        Disposable disposable = Disposer.newDisposable();
        CompilerConfiguration cfg = new CompilerConfiguration();
        cfg.put(CommonConfigurationKeys.MODULE_NAME, "rintel");
        cfg.put(CLIConfigurationKeys.MESSAGE_COLLECTOR_KEY, MessageCollector.Companion.getNONE());
        cfg.put(JVMConfigurationKeys.JDK_HOME, new File(System.getProperty("java.home")));
        List<File> roots = new ArrayList<>();
        for (String j : cp) roots.add(new File(j));
        JvmContentRootsKt.addJvmClasspathRoots(cfg, roots);
        List<File> java = new ArrayList<>();
        for (String r : javaRoots) java.add(new File(r));
        JvmContentRootsKt.addJavaSourceRoots(cfg, java, null); // Kotlin calling the repository's Java code
        try { // newer compilers look up compiler plugins here; there are none
            Class<?> storage = Class.forName("org.jetbrains.kotlin.compiler.plugin.CompilerPluginRegistrar$ExtensionStorage");
            Class.forName("org.jetbrains.kotlin.cli.FrontendConfigurationKeysKt").getMethod("setExtensionsStorage", CompilerConfiguration.class, storage)
                .invoke(null, cfg, storage.getConstructor().newInstance());
        } catch (ClassNotFoundException | NoSuchMethodException e) { /* an older compiler: nothing to register */ }
        KotlinCoreEnvironment env = (KotlinCoreEnvironment) callStatic(KotlinCoreEnvironment.class, "createForProduction", disposable, cfg, EnvironmentConfigFiles.JVM_CONFIG_FILES);
        Project project = env.getProject();
        List<KtFile> kts = new ArrayList<>();
        Set<String> emitSet = new HashSet<>(emit);
        List<KtFile> toEmit = new ArrayList<>();
        for (String f : files) {
            String text;
            try { text = Files.readString(Path.of(root, f)); } catch (IOException e) { continue; }
            text = text.replace("\r\n", "\n");
            KtFile kt = (KtFile) PsiManager.getInstance(project).findFile(new LightVirtualFile(f, KotlinFileType.INSTANCE, text));
            if (kt == null) continue;
            kts.add(kt);
            rel.put(kt, f);
            lineStarts.put(f, starts(text));
            if (emitSet.contains(f)) toEmit.add(kt);
        }
        bc = analyze(project, kts, cfg, env);
        put("{\"kind\":\"header\",\"protocol\":1,\"adapter\":\"kotlin\",\"version\":" + q(KotlinCompilerVersionName()) + "}");
        Set<String> missing = new TreeSet<>();
        for (KtFile f : toEmit) for (KtImportDirective d : f.getImportDirectives()) missingImport(d, missing);
        for (String p : missing) put("{\"kind\":\"missing\",\"text\":" + q(p) + "}");
        for (KtFile f : toEmit) f.accept(new KtTreeVisitorVoid() {
            @Override public void visitCallExpression(KtCallExpression e) { call(e); super.visitCallExpression(e); }
            @Override public void visitSimpleNameExpression(KtSimpleNameExpression e) { use(e); super.visitSimpleNameExpression(e); }
        });
        System.out.print(OUT);
        System.out.flush();
        System.exit(0); // the compiler keeps non-daemon threads
    }

    static String KotlinCompilerVersionName() {
        try { return (String) Class.forName("org.jetbrains.kotlin.config.KotlinCompilerVersion").getField("VERSION").get(null); } catch (Exception e) { return "?"; }
    }

    /** The K1 front end, called by reflection: its parameter list changes between compiler versions. */
    static BindingContext analyze(Project project, List<KtFile> files, CompilerConfiguration cfg, KotlinCoreEnvironment env) throws Exception {
        Object trace;
        try { trace = NoScopeRecordCliBindingTrace.class.getConstructor(Project.class).newInstance(project); }
        catch (NoSuchMethodException e) { trace = NoScopeRecordCliBindingTrace.class.getConstructor().newInstance(); }
        kotlin.jvm.functions.Function1<Object, Object> parts = scope -> {
            try {
                for (Method m : env.getClass().getMethods())
                    if (m.getName().equals("createPackagePartProvider") && m.getParameterCount() == 1) return m.invoke(env, scope);
            } catch (Exception e) { throw new RuntimeException(e); }
            throw new IllegalStateException("no createPackagePartProvider");
        };
        Method best = null; // the shortest overload: the rest are default arguments
        for (Method m : TopDownAnalyzerFacadeForJVM.class.getMethods())
            if (m.getName().equals("analyzeFilesWithJavaIntegration") && (best == null || m.getParameterCount() < best.getParameterCount())) best = m;
        for (Method m : best == null ? new Method[0] : new Method[]{best}) {
            Object target = Modifier.isStatic(m.getModifiers()) ? null : TopDownAnalyzerFacadeForJVM.INSTANCE;
            Object[] args = new Object[m.getParameterCount()];
            Class<?>[] types = m.getParameterTypes();
            for (int i = 0; i < args.length; i++) {
                Class<?> t = types[i];
                if (t == Project.class) args[i] = project;
                else if (t == Collection.class || t == List.class) args[i] = files;
                else if (t.isInstance(trace)) args[i] = trace;
                else if (t == CompilerConfiguration.class) args[i] = cfg;
                else if (t == kotlin.jvm.functions.Function1.class) args[i] = parts;
                else if (t == boolean.class) args[i] = false;
                else if (t == int.class) args[i] = 0;
                else args[i] = null;
            }
            Object res = m.invoke(target, args);
            return (BindingContext) res.getClass().getMethod("getBindingContext").invoke(res);
        }
        throw new IllegalStateException("this Kotlin compiler has no analyzeFilesWithJavaIntegration");
    }

    static Object callStatic(Class<?> c, String name, Object... args) throws Exception {
        for (Method m : c.getMethods()) if (fits(m, name, args) && Modifier.isStatic(m.getModifiers())) return m.invoke(null, args);
        Object companion = c.getField("Companion").get(null);
        for (Method m : companion.getClass().getMethods()) if (fits(m, name, args)) return m.invoke(companion, args);
        throw new NoSuchMethodException(name);
    }

    static boolean fits(Method m, String name, Object[] args) {
        if (!m.getName().equals(name) || m.getParameterCount() != args.length) return false;
        for (int i = 0; i < args.length; i++) if (args[i] != null && !m.getParameterTypes()[i].isInstance(args[i])) return false;
        return true;
    }

    /** The package of an import that does not resolve: a library missing from the classpath, as `rintel stats` reports. */
    static void missingImport(KtImportDirective d, Set<String> missing) {
        KtExpression ref = d.getImportedReference();
        if (ref instanceof KtDotQualifiedExpression) ref = ((KtDotQualifiedExpression) ref).getSelectorExpression();
        if (!(ref instanceof KtSimpleNameExpression) || d.getImportedFqName() == null) return;
        if (bc.get(BindingContext.REFERENCE_TARGET, (KtSimpleNameExpression) ref) != null) return;
        if (d.isAllUnder()) { missing.add(d.getImportedFqName().asString()); return; }
        String fq = d.getImportedFqName().asString();
        if (fq.contains(".")) missing.add(fq.substring(0, fq.lastIndexOf('.')));
    }

    // ---- edges
    static void call(KtCallExpression e) {
        KtExpression callee = e.getCalleeExpression();
        if (callee == null) return;
        String from = enclosing(e);
        if (from == null) return;
        Call c = bc.get(BindingContext.CALL, callee);
        ResolvedCall<?> rc = c == null ? null : bc.get(BindingContext.RESOLVED_CALL, c);
        if (rc == null) {
            if (callee instanceof KtNameReferenceExpression && bc.get(BindingContext.REFERENCE_TARGET, (KtNameReferenceExpression) callee) == null) unresolved(from, e, "missing-classpath");
            return;
        }
        CallableDescriptor d = rc.getResultingDescriptor().getOriginal();
        if (d instanceof CallableMemberDescriptor && ((CallableMemberDescriptor) d).getKind() == CallableMemberDescriptor.Kind.SYNTHESIZED) return; // data class copy(), componentN()
        if (d instanceof VariableDescriptor && !(d instanceof PropertyDescriptor)) return; // a function value: `f()`, `block()`
        if (d instanceof ConstructorDescriptor) {
            PsiElement decl = DescriptorToSourceUtils.descriptorToDeclaration(d);
            if (decl instanceof KtSecondaryConstructor) { String to = idOf(decl); if (to != null) ref(from, to, "calls", e); return; }
            ClassDescriptor cls = ((ConstructorDescriptor) d).getConstructedClass();
            PsiElement cd = DescriptorToSourceUtils.descriptorToDeclaration(cls);
            String to = cd instanceof KtClassOrObject && rel.containsKey(cd.getContainingFile()) ? classId((KtClassOrObject) cd) : "kt:lib/" + DescriptorUtils.getFqName(cls).asString();
            ref(from, to, "uses", e);
            return;
        }
        String to = target(d);
        if (to != null) ref(from, to, "calls", e);
    }

    static void use(KtSimpleNameExpression e) {
        if (e.getParent() instanceof KtCallExpression && ((KtCallExpression) e.getParent()).getCalleeExpression() == e) return;
        DeclarationDescriptor d = bc.get(BindingContext.REFERENCE_TARGET, e);
        if (!(d instanceof PropertyDescriptor)) return;
        PsiElement decl = DescriptorToSourceUtils.descriptorToDeclaration(d);
        if (decl == null || !rel.containsKey(decl.getContainingFile())) return;
        String to = idOf(decl), from = enclosing(e);
        if (to != null && from != null) ref(from, to, "uses", e);
    }

    /** The ID of a callable: a repository declaration's own, or a library one under kt:lib/. */
    static String target(CallableDescriptor d) {
        PsiElement decl = DescriptorToSourceUtils.descriptorToDeclaration(d);
        if (decl != null && rel.containsKey(decl.getContainingFile())) return idOf(decl);
        if (decl instanceof PsiMethod && decl.getContainingFile() instanceof PsiJavaFile) return javaId((PsiMethod) decl);
        DeclarationDescriptor owner = d.getContainingDeclaration();
        if (owner instanceof ClassDescriptor) return "kt:lib/" + DescriptorUtils.getFqName(owner).asString() + "#" + d.getName().asString();
        return "kt:lib/" + DescriptorUtils.getFqName(d).asString();
    }

    /** A Java method of the repository, as the Java adapter names it: java:pkg.Class#name(SimpleParamTypes). */
    static String javaId(PsiMethod m) {
        PsiClass c = m.getContainingClass();
        if (c == null || c.getQualifiedName() == null) return null;
        StringJoiner j = new StringJoiner(",", "(", ")");
        for (PsiParameter p : m.getParameterList().getParameters()) j.add(p.getType().getPresentableText().replaceAll("<.*>", ""));
        return "java:" + c.getQualifiedName() + "#" + (m.isConstructor() ? "<init>" : m.getName()) + j;
    }

    // ---- IDs, exactly as the tree-sitter adapter makes them (tree-adapter.js: Cls, link)
    static String base(PsiFile f) { String r = rel.get(f); return "kt:" + r.replaceAll("\\.[^./]+$", ""); }

    static String classId(KtClassOrObject c) {
        if (c instanceof KtObjectDeclaration && ((KtObjectDeclaration) c).isCompanion()) {
            KtClassOrObject outer = outer(c);
            return outer == null ? null : classId(outer);
        }
        KtClassOrObject outer = outer(c);
        if (outer != null) { String o = classId(outer); return o == null ? null : o + "." + c.getName(); }
        if (!(c.getParent() instanceof KtFile)) return null; // a local class: not a symbol
        return base(c.getContainingFile()) + "." + c.getName();
    }

    /** The class whose body declares c, or null. */
    static KtClassOrObject outer(KtClassOrObject c) {
        return c.getParent() instanceof KtClassBody ? (KtClassOrObject) c.getParent().getParent() : null;
    }

    /** The class a declaration's members belong to: companion objects merge into their class. */
    static KtClassOrObject holder(KtDeclaration d) {
        KtClassOrObject c = d.getParent() instanceof KtClassBody ? (KtClassOrObject) d.getParent().getParent() : null;
        if (c instanceof KtObjectDeclaration && ((KtObjectDeclaration) c).isCompanion()) c = outer(c);
        return c;
    }

    static String idOf(PsiElement e) {
        if (e instanceof KtClassOrObject) return classId((KtClassOrObject) e);
        if (e instanceof KtParameter) { // `val x` in a primary constructor
            KtClassOrObject c = PsiTreeUtilParent(e, KtClassOrObject.class);
            return c == null ? null : classId(c) + "#" + ((KtParameter) e).getName();
        }
        if (e instanceof KtProperty) {
            KtClassOrObject c = holder((KtProperty) e);
            return c == null ? null : classId(c) + "#" + ((KtProperty) e).getName();
        }
        if (e instanceof KtSecondaryConstructor) {
            KtClassOrObject c = holder((KtSecondaryConstructor) e);
            if (c == null) return null;
            List<KtSecondaryConstructor> all = c.getSecondaryConstructors();
            return classId(c) + "#constructor" + (all.size() > 1 ? sig(((KtSecondaryConstructor) e).getValueParameters()) : "");
        }
        if (e instanceof KtNamedFunction) {
            KtNamedFunction f = (KtNamedFunction) e;
            if (f.isLocal()) return null;
            KtClassOrObject c = holder(f);
            if (c == null && f.getReceiverTypeReference() != null) c = repoClass(f.getReceiverTypeReference());
            if (c != null) {
                String id = classId(c);
                return id == null ? null : id + "#" + f.getName() + (methodCount(c, f.getName()) > 1 ? sig(f.getValueParameters()) : "");
            }
            int free = 0;
            for (KtDeclaration d : ((KtFile) f.getContainingFile()).getDeclarations())
                if (d instanceof KtNamedFunction && f.getName().equals(d.getName()) && ((KtNamedFunction) d).getReceiverTypeReference() == null) free++;
            return base(f.getContainingFile()) + "." + f.getName() + (free > 1 && f.getReceiverTypeReference() == null ? sig(f.getValueParameters()) : "");
        }
        return null;
    }

    static <T> T PsiTreeUtilParent(PsiElement e, Class<T> type) {
        for (PsiElement p = e.getParent(); p != null; p = p.getParent()) if (type.isInstance(p)) return type.cast(p);
        return null;
    }

    /** The repository class an extension function's receiver names, if any. */
    static KtClassOrObject repoClass(KtTypeReference t) {
        org.jetbrains.kotlin.types.KotlinType kt = bc.get(BindingContext.TYPE, t);
        ClassifierDescriptor cd = kt == null ? null : kt.getConstructor().getDeclarationDescriptor();
        PsiElement decl = cd == null ? null : DescriptorToSourceUtils.descriptorToDeclaration(cd);
        return decl instanceof KtClassOrObject && rel.containsKey(decl.getContainingFile()) ? (KtClassOrObject) decl : null;
    }

    /** Methods named so on a class as the tree-sitter adapter counts them: in its body, its companion, and extensions. */
    static int methodCount(KtClassOrObject c, String name) {
        int n = 0;
        List<KtDeclaration> decls = new ArrayList<>(c.getDeclarations());
        for (KtObjectDeclaration o : c.getCompanionObjects()) decls.addAll(o.getDeclarations());
        for (KtDeclaration d : decls) if (d instanceof KtNamedFunction && name.equals(d.getName())) n++;
        for (PsiFile f : rel.keySet())
            for (KtDeclaration d : ((KtFile) f).getDeclarations())
                if (d instanceof KtNamedFunction && name.equals(d.getName()) && ((KtNamedFunction) d).getReceiverTypeReference() != null
                        && repoClass(((KtNamedFunction) d).getReceiverTypeReference()) == c) n++;
        return n;
    }

    static String sig(List<KtParameter> ps) {
        StringJoiner j = new StringJoiner(",", "(", ")");
        for (KtParameter p : ps) j.add(simpleType(p.getTypeReference() == null ? "" : p.getTypeReference().getText()));
        return j.toString();
    }

    /** The tree-sitter adapter's simpleType: `List<User>?` → List, `com.acme.User` → User. */
    static String simpleType(String t) {
        if (t == null || t.isEmpty()) return "";
        t = t.replaceAll("(?s)<.*$", "").replaceAll("(?s)\\[.*$", "").replaceAll("[?*&!]", " ")
             .replaceAll("\\b(mut|const|dyn|impl|ref|out|in|readonly|volatile|struct|class|enum|unsigned|signed)\\b", " ").trim();
        String[] parts = Arrays.stream(t.split("::|\\.|\\\\|\\s+")).filter(s -> !s.isEmpty()).toArray(String[]::new);
        return parts.length == 0 ? "" : parts[parts.length - 1];
    }

    /** The symbol a piece of code belongs to: its function, else its class, else its file. */
    static String enclosing(PsiElement e) {
        for (PsiElement p = e.getParent(); p != null; p = p.getParent()) {
            if (p instanceof KtNamedFunction && !((KtNamedFunction) p).isLocal()) return idOf(p);
            if (p instanceof KtSecondaryConstructor) return idOf(p);
            if (p instanceof KtClassOrObject) { String id = classId((KtClassOrObject) p); if (id != null) return id; }
            if (p instanceof KtFile) return "kt:" + rel.get(p);
        }
        return null;
    }

    // ---- output
    static void ref(String from, String to, String relation, PsiElement at) {
        if (relation.equals("uses") && !used.add(from + "|" + to)) return;
        put("{\"kind\":\"ref\",\"from\":" + q(from) + ",\"to\":" + q(to) + ",\"relation\":" + q(relation) + ",\"evidence\":\"resolved\",\"file\":" + q(rel.get(at.getContainingFile())) + ",\"range\":" + range(at) + "}");
    }
    static void unresolved(String from, PsiElement at, String reason) {
        String t = at.getText().replaceAll("\\s+", " ");
        if (t.length() > 120) t = t.substring(0, 120);
        put("{\"kind\":\"unresolved\",\"from\":" + q(from) + ",\"text\":" + q(t) + ",\"reason\":" + q(reason) + ",\"file\":" + q(rel.get(at.getContainingFile())) + ",\"range\":" + range(at) + "}");
    }
    static String range(PsiElement e) {
        int[] ls = lineStarts.get(rel.get(e.getContainingFile()));
        int a = e.getTextRange().getStartOffset(), b = e.getTextRange().getEndOffset();
        return "[" + line(ls, a) + "," + col(ls, a) + "," + line(ls, b) + "," + col(ls, b) + "]";
    }
    static int[] starts(String s) {
        List<Integer> l = new ArrayList<>(List.of(0));
        for (int i = 0; i < s.length(); i++) if (s.charAt(i) == '\n') l.add(i + 1);
        return l.stream().mapToInt(Integer::intValue).toArray();
    }
    static int line(int[] ls, int off) { int i = Arrays.binarySearch(ls, off); return (i >= 0 ? i : -i - 2) + 1; }
    static int col(int[] ls, int off) { return off - ls[line(ls, off) - 1] + 1; }
    static void put(String s) { OUT.append(s).append('\n'); }
    static String q(String s) {
        if (s == null) return "null";
        StringBuilder b = new StringBuilder("\"");
        for (char c : s.toCharArray()) {
            if (c == '"' || c == '\\') b.append('\\').append(c);
            else if (c < 0x20) b.append(String.format("\\u%04x", (int) c));
            else b.append(c);
        }
        return b.append('"').toString();
    }
}

/** Just enough JSON for the request: objects, arrays, strings, numbers, booleans, null. */
class Json {
    final String s; int i;
    Json(String s) { this.s = s; }
    @SuppressWarnings("unchecked") static Map<String, Object> object(String s) { return (Map<String, Object>) new Json(s).value(); }
    @SuppressWarnings("unchecked") static List<String> strings(Object o) { return o == null ? List.of() : (List<String>) (List<?>) o; }
    void ws() { while (i < s.length() && Character.isWhitespace(s.charAt(i))) i++; }
    Object value() {
        ws();
        char c = s.charAt(i);
        if (c == '{') { i++; Map<String, Object> m = new LinkedHashMap<>(); ws(); if (s.charAt(i) == '}') { i++; return m; }
            while (true) { ws(); String k = (String) value(); ws(); i++; m.put(k, value()); ws(); if (s.charAt(i++) == '}') return m; } }
        if (c == '[') { i++; List<Object> l = new ArrayList<>(); ws(); if (s.charAt(i) == ']') { i++; return l; }
            while (true) { l.add(value()); ws(); if (s.charAt(i++) == ']') return l; } }
        if (c == '"') { i++; StringBuilder b = new StringBuilder();
            while (true) { char ch = s.charAt(i++);
                if (ch == '"') return b.toString();
                if (ch == '\\') { char e = s.charAt(i++);
                    switch (e) { case 'n': b.append('\n'); break; case 't': b.append('\t'); break; case 'r': b.append('\r'); break; case 'b': b.append('\b'); break; case 'f': b.append('\f'); break;
                        case 'u': b.append((char) Integer.parseInt(s.substring(i, i + 4), 16)); i += 4; break; default: b.append(e); } }
                else b.append(ch); } }
        int j = i;
        while (i < s.length() && "{}[],: \t\r\n".indexOf(s.charAt(i)) < 0) i++;
        String w = s.substring(j, i);
        return w.equals("null") ? null : w.equals("true") ? Boolean.TRUE : w.equals("false") ? Boolean.FALSE : Double.valueOf(w);
    }
}

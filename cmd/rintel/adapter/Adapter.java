import com.sun.source.tree.*;
import com.sun.source.util.*;
import java.io.*;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.util.*;
import javax.lang.model.element.*;
import javax.lang.model.type.*;
import javax.lang.model.util.Elements;
import javax.lang.model.util.Types;
import javax.tools.*;

/**
 * rintel Java adapter (protocol 1). Reads one JSON request on stdin, writes JSON Lines IR on stdout.
 * Type resolution is done by javac itself; nothing from the repository is executed (-proc:none).
 * Lombok is handled by handing javac sources with member stubs added in memory (see AdapterDelombok).
 * The helper classes are top-level so each stands alone; the Adapter prefix keeps their names off a user's default package,
 * which javac can see here (the adapter's directory is the default classpath).
 */
public class Adapter {
    public static void main(String[] a) throws Exception {
        Map<String, Object> req = (Map<String, Object>) new AdapterJson(new String(System.in.readAllBytes(), StandardCharsets.UTF_8)).value();
        AdapterEnv.base = (String) req.get("root");
        List<String> emit = (List<String>) req.get("emit");
        AdapterOut.OUT.println("{\"kind\":\"header\",\"protocol\":1,\"adapter\":\"java\"}");

        AdapterEnv.compiler = ToolProvider.getSystemJavaCompiler();
        AdapterEnv.std = AdapterEnv.compiler.getStandardFileManager(d -> {}, null, StandardCharsets.UTF_8);
        List<String> opts = options(req);
        List<JavaFileObject> units = new ArrayList<>();
        for (String f : emit) for (JavaFileObject o : AdapterEnv.std.getJavaFileObjects(new File(AdapterEnv.base, f))) units.add(new AdapterSource(o));
        java.util.regex.Pattern noClass = java.util.regex.Pattern.compile("class file for ([\\w.$]+) not found");
        JavacTask task = (JavacTask) AdapterEnv.compiler.getTask(null, new AdapterSources(AdapterEnv.std), d -> {
            java.util.regex.Matcher m = noClass.matcher(d.getMessage(Locale.ENGLISH)); // a supertype living in a jar nobody imports
            if (m.find()) AdapterEnv.notFound.add(m.group(1)); // looked up after analysis: Elements is unusable while javac is still entering
        }, opts, null, units);
        task.setLocale(Locale.ENGLISH);
        AdapterEnv.trees = Trees.instance(task);
        AdapterEnv.types = task.getTypes();
        AdapterEnv.els = task.getElements();
        List<CompilationUnitTree> cus = new ArrayList<>();
        for (CompilationUnitTree cu : task.parse()) cus.add(cu);
        try { task.analyze(); } catch (Throwable t) { System.err.println("analyze: " + t); }
        for (String cls : AdapterEnv.notFound) AdapterEnv.missingClass(cls);
        for (CompilationUnitTree cu : cus) {
            emitFile(cu);
            checkImports(cu);
        }
        for (String pkg : AdapterEnv.missing) AdapterOut.OUT.println("{\"kind\":\"missing\",\"text\":" + AdapterOut.q(pkg) + "}");
        AdapterOut.OUT.flush();
    }

    static List<String> options(Map<String, Object> req) {
        List<String> opts = new ArrayList<>(List.of("-proc:none", "-implicit:none", "-Xlint:none",
                // keep attributing after errors: missing classpath must degrade, not abort
                "-XDshould-stop.ifError=FLOW", "-XDshould-stop.at=FLOW",
                "-sourcepath", String.join(File.pathSeparator, (List<String>) req.get("source_roots"))));
        List<String> cp = (List<String>) req.get("classpath");
        if (cp != null && !cp.isEmpty()) { opts.add("-classpath"); opts.add(String.join(File.pathSeparator, cp)); }
        return opts;
    }

    /** Symbols and references of one compilation unit, then its file record. A unit that fails is reported and skipped. */
    static void emitFile(CompilationUnitTree cu) {
        try {
            AdapterScan sc = new AdapterScan(cu);
            sc.scan(cu, null);
            JavaFileObject f = cu.getSourceFile();
            AdapterOut.OUT.println("{\"kind\":\"file\",\"file\":" + AdapterOut.q(sc.file) + "," + AdapterLines.count((f instanceof AdapterSource s ? s.raw() : f).getCharContent(true)) + "}");
        } catch (Throwable t) { System.err.println(cu.getSourceFile().getName() + ": " + t); }
    }

    /** Records the packages of imports javac could not find. */
    static void checkImports(CompilationUnitTree cu) {
        for (ImportTree i : cu.getImports()) {
            String q = i.getQualifiedIdentifier().toString();
            boolean star = q.endsWith(".*");
            if (star) q = q.substring(0, q.length() - 2);
            if (i.isStatic() && !star) q = q.substring(0, q.lastIndexOf('.'));
            if (star && !i.isStatic()) { if (AdapterEnv.els.getPackageElement(q) == null && AdapterEnv.els.getTypeElement(q) == null) AdapterEnv.missing.add(q); }
            else if (AdapterEnv.els.getTypeElement(q) == null) AdapterEnv.missingClass(q);
        }
    }
}

/** The javac session and what it could not find, shared by every helper. Depends on no other adapter class. */
class AdapterEnv {
    static JavaCompiler compiler;
    static StandardJavaFileManager std;
    static Trees trees;
    static Types types;
    static Elements els;
    static String base; // repo root; emitted paths are relative to it
    static final Set<String> notFound = new TreeSet<>();
    static final Set<String> missing = new TreeSet<>(); // packages javac could not find: the core maps them to jars

    /**
     * a.b.Outer.Inner is ambiguous: report the longest lowercase-led prefix as the package.
     * The package existing on the classpath proves nothing: another jar may hold the same package without this class.
     */
    static void missingClass(String q) {
        for (int i = q.lastIndexOf('.'); i > 0; i = q.lastIndexOf('.', i - 1)) {
            String pkg = q.substring(0, i);
            if (Character.isLowerCase(pkg.charAt(pkg.lastIndexOf('.') + 1))) { missing.add(pkg); break; }
        }
    }
}

/** The JSON Lines output stream and JSON string writers. Depends on no other adapter class. */
class AdapterOut {
    static final PrintStream OUT = new PrintStream(new FileOutputStream(FileDescriptor.out), false, StandardCharsets.UTF_8);

    static String q(String s) {
        StringBuilder b = new StringBuilder("\"");
        for (char ch : s.toCharArray()) {
            switch (ch) {
                case '"' -> b.append("\\\"");
                case '\\' -> b.append("\\\\");
                case '\n' -> b.append("\\n");
                case '\r' -> b.append("\\r");
                case '\t' -> b.append("\\t");
                default -> { if (ch < 0x20) b.append(String.format("\\u%04x", (int) ch)); else b.append(ch); }
            }
        }
        return b.append('"').toString();
    }
    static String arr(Collection<String> xs) {
        StringJoiner j = new StringJoiner(",", "[", "]");
        for (String x : xs) j.add(q(x));
        return j.toString();
    }
}

/** Lines of a source file by kind. A line with both code and a comment counts as code. */
class AdapterLines {
    int lines, code, comment, blank;
    boolean inBlock, hasCode, hasComment;
    char str;

    static String count(CharSequence src) {
        AdapterLines c = new AdapterLines();
        for (String line : src.toString().split("\n", -1)) c.line(line);
        if (src.length() > 0 && src.charAt(src.length() - 1) == '\n') { c.lines--; c.blank--; } // the final newline does not start a line
        return "\"lines\":" + c.lines + ",\"code\":" + c.code + ",\"comment\":" + c.comment + ",\"blank\":" + c.blank;
    }

    void line(String line) {
        lines++;
        hasCode = false;
        hasComment = inBlock;
        str = 0;
        for (int i = 0; i < line.length(); ) i = step(line, i);
        if (hasCode) code++; else if (hasComment) comment++; else blank++;
    }

    /** Classifies the character at i and returns the index to continue at. */
    int step(String line, int i) {
        char ch = line.charAt(i), nx = i + 1 < line.length() ? line.charAt(i + 1) : 0;
        if (inBlock) { inBlock = !(ch == '*' && nx == '/'); return inBlock ? i + 1 : i + 2; }
        if (str != 0) { if (ch == str) str = 0; return ch == '\\' ? i + 2 : i + 1; }
        return code(line, ch, nx, i);
    }

    /** A character outside comments and string literals. */
    int code(String line, char ch, char nx, int i) {
        if (ch == '/' && nx == '/') { hasComment = true; return line.length(); }
        if (ch == '/' && nx == '*') { inBlock = true; hasComment = true; return i + 2; }
        if (ch == '"' || ch == '\'') str = ch;
        if (!Character.isWhitespace(ch)) hasCode = true;
        return i + 1;
    }
}

/** Cyclomatic complexity, deepest nesting and statement count of one method body. Nested classes are not part of it. */
class AdapterComplexity extends TreeScanner<Void, Void> {
    int cc = 1, nest, max, stmts;
    void nested(Tree t) { nest++; max = Math.max(max, nest); scan(t, null); nest--; }
    @Override public Void scan(Tree t, Void v) {
        if (t instanceof StatementTree && !(t instanceof BlockTree)) stmts++;
        return t instanceof ClassTree ? null : super.scan(t, v);
    }
    @Override public Void visitIf(IfTree t, Void v) {
        cc++; scan(t.getCondition(), null); nested(t.getThenStatement());
        if (t.getElseStatement() instanceof IfTree) scan(t.getElseStatement(), null); // else-if is a sibling branch, not a deeper one
        else if (t.getElseStatement() != null) nested(t.getElseStatement());
        return null;
    }
    @Override public Void visitForLoop(ForLoopTree t, Void v) { cc++; scan(t.getInitializer(), null); scan(t.getCondition(), null); scan(t.getUpdate(), null); nested(t.getStatement()); return null; }
    @Override public Void visitEnhancedForLoop(EnhancedForLoopTree t, Void v) { cc++; scan(t.getExpression(), null); nested(t.getStatement()); return null; }
    @Override public Void visitWhileLoop(WhileLoopTree t, Void v) { cc++; scan(t.getCondition(), null); nested(t.getStatement()); return null; }
    @Override public Void visitDoWhileLoop(DoWhileLoopTree t, Void v) { cc++; nested(t.getStatement()); scan(t.getCondition(), null); return null; }
    @Override public Void visitCase(CaseTree t, Void v) { if (!t.toString().trim().startsWith("default")) cc++; return super.visitCase(t, v); }
    @Override public Void visitSwitch(SwitchTree t, Void v) { scan(t.getExpression(), null); nest++; max = Math.max(max, nest); scan(t.getCases(), null); nest--; return null; }
    @Override public Void visitCatch(CatchTree t, Void v) { cc++; nested(t.getBlock()); return null; }
    @Override public Void visitConditionalExpression(ConditionalExpressionTree t, Void v) { cc++; return super.visitConditionalExpression(t, v); }
    @Override public Void visitBinary(BinaryTree t, Void v) { if (t.getKind() == Tree.Kind.CONDITIONAL_AND || t.getKind() == Tree.Kind.CONDITIONAL_OR) cc++; return super.visitBinary(t, v); }
    @Override public Void visitLambdaExpression(LambdaExpressionTree t, Void v) { scan(t.getParameters(), null); nested(t.getBody()); return null; }
}

/** Source text of one compilation unit, shortened for statement labels. */
class AdapterFlowText {
    final CompilationUnitTree cu; final String src; final SourcePositions sp = AdapterEnv.trees.getSourcePositions();
    AdapterFlowText(CompilationUnitTree cu) {
        this.cu = cu;
        try { src = cu.getSourceFile().getCharContent(true).toString(); } catch (IOException e) { throw new UncheckedIOException(e); }
    }
    long start(Tree t) { return sp.getStartPosition(cu, t); }
    String text(long s, long e) {
        if (s < 0 || e < s || e > src.length()) return "";
        String x = src.substring((int) s, (int) e).replaceAll("\\s+", " ").trim();
        if (x.endsWith(";")) x = x.substring(0, x.length() - 1).trim();
        return x.length() > 120 ? x.substring(0, 120) + "…" : x;
    }
    String text(Tree t) { return text(start(t), sp.getEndPosition(cu, t)); }
}

/** Control-flow outline of one method body as JSON: statements with their nested bodies. Lambdas and local classes stay statement text. */
class AdapterFlow extends AdapterFlowText {
    static final Map<Tree.Kind, String> JUMPS = Map.of(Tree.Kind.RETURN, "return", Tree.Kind.THROW, "throw", Tree.Kind.BREAK, "break", Tree.Kind.CONTINUE, "continue");
    int n; boolean capped;
    AdapterFlow(CompilationUnitTree cu) { super(cu); }
    static Tree unparen(Tree t) { return t instanceof ParenthesizedTree p ? p.getExpression() : t; }
    String obj(String k, Tree at, String t, String... kv) {
        StringBuilder b = new StringBuilder("{");
        if (k != null) b.append("\"k\":").append(AdapterOut.q(k)).append(',');
        b.append("\"l\":").append(cu.getLineMap().getLineNumber(start(at)));
        if (t != null && !t.isEmpty()) b.append(",\"t\":").append(AdapterOut.q(t));
        for (int i = 0; i < kv.length; i += 2) if (kv[i + 1] != null && !kv[i + 1].equals("[]")) b.append(",\"").append(kv[i]).append("\":").append(kv[i + 1]);
        return b.append('}').toString();
    }
    String list(List<? extends Tree> ss) {
        StringJoiner j = new StringJoiner(",", "[", "]");
        for (Tree s : ss) {
            if (s instanceof EmptyStatementTree || sp.getEndPosition(cu, s) < 0) continue; // implicit super()
            if (n >= 400) { if (!capped) j.add("{\"k\":\"s\",\"t\":\"…\"}"); capped = true; break; }
            n++;
            j.add(node(s));
        }
        return j.toString();
    }
    String body(Tree s) { return s == null ? "[]" : s instanceof BlockTree b ? list(b.getStatements()) : list(List.of(s)); }
    /** A statement whose label is its source up to the nested body. */
    String headed(String k, Tree t, Tree inner) { return obj(k, t, text(start(t), start(inner)), "b", body(inner)); }
    String node(Tree s) {
        return switch (s.getKind()) {
            case IF -> { IfTree t = (IfTree) s; yield obj("if", t, text(unparen(t.getCondition())), "b", body(t.getThenStatement()), "e", body(t.getElseStatement())); }
            case FOR_LOOP -> headed("loop", s, ((ForLoopTree) s).getStatement());
            case ENHANCED_FOR_LOOP -> headed("loop", s, ((EnhancedForLoopTree) s).getStatement());
            case WHILE_LOOP -> headed("loop", s, ((WhileLoopTree) s).getStatement());
            case DO_WHILE_LOOP -> { DoWhileLoopTree t = (DoWhileLoopTree) s; yield obj("loop", t, "do … while " + text(t.getCondition()), "b", body(t.getStatement())); }
            case SWITCH -> switchNode((SwitchTree) s);
            case TRY -> tryNode((TryTree) s);
            case SYNCHRONIZED, LABELED_STATEMENT, BLOCK -> block(s);
            default -> obj(JUMPS.getOrDefault(s.getKind(), "s"), s, text(s));
        };
    }
    String block(Tree s) {
        if (s instanceof SynchronizedTree t) return headed("block", t, t.getBlock());
        if (s instanceof LabeledStatementTree t) return obj("block", t, t.getLabel() + ":", "b", body(t.getStatement()));
        return obj("block", s, null, "b", list(((BlockTree) s).getStatements()));
    }
    String switchNode(SwitchTree t) {
        StringJoiner cs = new StringJoiner(",", "[", "]");
        for (CaseTree c : t.getCases()) {
            if (n >= 400) break;
            n++;
            boolean rule = c.getCaseKind() == CaseTree.CaseKind.RULE;
            Tree first = rule ? c.getBody() : c.getStatements().isEmpty() ? null : c.getStatements().get(0);
            String label = text(start(c), first == null ? sp.getEndPosition(cu, c) : start(first)).replaceAll("\\s*(:|->)$", "");
            String b = !rule ? list(c.getStatements()) : first instanceof BlockTree bt ? list(bt.getStatements()) : list(List.of(first));
            cs.add(obj(null, c, label.startsWith("default") ? "default" : label, "b", b));
        }
        return obj("switch", t, text(unparen(t.getExpression())), "c", cs.toString());
    }
    String tryNode(TryTree t) {
        StringJoiner cs = new StringJoiner(",", "[", "]");
        for (CatchTree c : t.getCatches()) {
            if (n >= 400) break;
            n++;
            cs.add(obj(null, c, "catch (" + text(c.getParameter()) + ")", "b", body(c.getBlock())));
        }
        return obj("try", t, null, "b", body(t.getBlock()), "c", cs.toString(), "f", body(t.getFinallyBlock()));
    }
}

// ---- sources as javac sees them: the file on disk plus Lombok member stubs ----

class AdapterSource extends ForwardingJavaFileObject<JavaFileObject> {
    String text;
    AdapterSource(JavaFileObject o) { super(o); }
    JavaFileObject raw() { return fileObject; }
    @Override public CharSequence getCharContent(boolean ignore) throws IOException {
        if (text == null) text = AdapterDelombok.apply(fileObject.getCharContent(ignore).toString());
        return text;
    }
}

/** Wraps every source javac loads (compilation units and sourcepath lookups alike). */
class AdapterSources extends ForwardingJavaFileManager<StandardJavaFileManager> {
    AdapterSources(StandardJavaFileManager fm) { super(fm); }
    static JavaFileObject wrap(JavaFileObject o) { return o != null && o.getKind() == JavaFileObject.Kind.SOURCE && !(o instanceof AdapterSource) ? new AdapterSource(o) : o; }
    static FileObject raw(FileObject o) { return o instanceof AdapterSource s ? s.raw() : o; }
    @Override public Iterable<JavaFileObject> list(Location l, String pkg, Set<JavaFileObject.Kind> kinds, boolean recurse) throws IOException {
        List<JavaFileObject> out = new ArrayList<>();
        for (JavaFileObject o : super.list(l, pkg, kinds, recurse)) out.add(wrap(o));
        return out;
    }
    @Override public JavaFileObject getJavaFileForInput(Location l, String cls, JavaFileObject.Kind k) throws IOException { return wrap(super.getJavaFileForInput(l, cls, k)); }
    @Override public String inferBinaryName(Location l, JavaFileObject f) { return super.inferBinaryName(l, (JavaFileObject) raw(f)); }
    @Override public boolean isSameFile(FileObject a, FileObject b) { return super.isSameFile(raw(a), raw(b)); }
    @Override public boolean contains(Location l, FileObject f) throws IOException { return super.contains(l, raw(f)); }
}

/**
 * Adds the members Lombok would generate, as stubs, right before each class's closing brace.
 * Same line as the brace, so no line number moves. Bodies are irrelevant: only signatures feed attribution.
 * shortcut: @Singular, @With, @Delegate, @Accessors(fluent) and @Builder on methods/constructors are not expanded; calls to those stay unresolved.
 */
class AdapterDelombok {
    static String apply(String src) {
        if (!src.contains("lombok")) return src;
        try {
            JavaFileObject so = new SimpleJavaFileObject(URI.create("string:///Delombok.java"), JavaFileObject.Kind.SOURCE) {
                @Override public CharSequence getCharContent(boolean ignore) { return src; }
            };
            JavacTask t = (JavacTask) AdapterEnv.compiler.getTask(null, AdapterEnv.std, d -> {}, List.of("-proc:none"), null, List.of(so));
            CompilationUnitTree cu = t.parse().iterator().next();
            SourcePositions sp = Trees.instance(t).getSourcePositions();
            TreeMap<Integer, String> inserts = new TreeMap<>(Comparator.reverseOrder());
            new TreeScanner<Void, Void>() {
                @Override public Void visitClass(ClassTree ct, Void v) {
                    String stubs = stubs(ct);
                    int at = (int) sp.getEndPosition(cu, ct) - 1;
                    if (!stubs.isEmpty() && at > 0 && at < src.length() && src.charAt(at) == '}') inserts.put(at, stubs);
                    return super.visitClass(ct, v);
                }
            }.scan(cu, null);
            StringBuilder sb = new StringBuilder(src);
            for (Map.Entry<Integer, String> e : inserts.entrySet()) sb.insert(e.getKey(), e.getValue()); // last position first
            return sb.toString();
        } catch (Throwable t) {
            return src; // a file we cannot pre-parse is analyzed as written
        }
    }

    static String stubs(ClassTree ct) {
        Tree.Kind kind = ct.getKind();
        if (ct.getSimpleName().isEmpty() || (kind != Tree.Kind.CLASS && kind != Tree.Kind.ENUM && kind != Tree.Kind.RECORD)) return "";
        return new AdapterLombokStubs(ct).build();
    }
}

/** One class being stubbed: what it declares, its Lombok annotations, and the field accessors Lombok would add. */
class AdapterLombokClass {
    static final String G = "@lombok.Generated ";

    static String ann(ModifiersTree m, String... names) {
        for (AnnotationTree a : m.getAnnotations()) {
            String n = a.getAnnotationType().toString();
            n = n.substring(n.lastIndexOf('.') + 1);
            for (String x : names) if (n.equals(x)) return a.toString();
        }
        return null;
    }
    static String cap(String n) { return Character.toUpperCase(n.charAt(0)) + n.substring(1); }
    static boolean isPrefixed(String n) { return n.startsWith("is") && n.length() > 2 && Character.isUpperCase(n.charAt(2)); }

    final Tree.Kind kind;
    final String name, typeArgs, tpDecl, self, pub = G + "public ";
    final ModifiersTree cm;
    final boolean generic, value, data, chain;
    final List<VariableTree> fields = new ArrayList<>();
    final Set<String> declared = new HashSet<>(); // name/arity of explicit members; a stub must not collide with them
    boolean explicitCtor;
    final StringBuilder sb = new StringBuilder();

    AdapterLombokClass(ClassTree ct) {
        kind = ct.getKind();
        name = ct.getSimpleName().toString();
        cm = ct.getModifiers();
        StringJoiner decl = new StringJoiner(",", "<", ">"), use = new StringJoiner(",", "<", ">");
        for (TypeParameterTree tp : ct.getTypeParameters()) { decl.add(tp.toString()); use.add(tp.getName()); }
        generic = !ct.getTypeParameters().isEmpty();
        typeArgs = generic ? use.toString() : "";
        tpDecl = generic ? decl.toString() : "";
        self = name + typeArgs;
        value = ann(cm, "Value") != null;
        data = ann(cm, "Data") != null;
        String accessors = ann(cm, "Accessors");
        chain = accessors != null && accessors.contains("chain") && accessors.contains("true");
        for (Tree m : ct.getMembers()) member(m);
    }

    void member(Tree m) {
        if (m instanceof VariableTree f) {
            if (!f.getModifiers().getFlags().contains(Modifier.STATIC)) fields.add(f);
            declared.add(f.getName().toString());
        } else if (m instanceof MethodTree mt) {
            declared.add(mt.getName() + "/" + mt.getParameters().size());
            if (mt.getName().contentEquals("<init>")) explicitCtor = true;
        } else if (m instanceof ClassTree c) declared.add(c.getSimpleName().toString());
    }

    boolean isFinal(VariableTree f) { return f.getModifiers().getFlags().contains(Modifier.FINAL) || value; }

    /** An accessor is generated when the field or the class asks for it (or `implied`), unless the field turns it off with AccessLevel.NONE. */
    boolean wanted(String own, String annotation, boolean implied) {
        return own != null ? !own.contains("NONE") : implied || ann(cm, annotation) != null;
    }

    void getter(VariableTree f) {
        String n = f.getName().toString(), type = f.getType().toString(), g = ann(f.getModifiers(), "Getter");
        if (!wanted(g, "Getter", data || value)) return;
        String gn = type.equals("boolean") ? (isPrefixed(n) ? n : "is" + cap(n)) : "get" + cap(n);
        if (declared.add(gn + "/0")) sb.append(pub).append(type).append(' ').append(gn).append("(){return this.").append(n).append(";}");
    }

    void setter(VariableTree f) {
        String n = f.getName().toString(), type = f.getType().toString(), s = ann(f.getModifiers(), "Setter");
        if (!wanted(s, "Setter", data) || isFinal(f)) return;
        String sn = "set" + (type.equals("boolean") && isPrefixed(n) ? n.substring(2) : cap(n));
        if (declared.add(sn + "/1")) sb.append(pub).append(chain ? self : "void").append(' ').append(sn).append('(').append(type).append(' ').append(n)
                .append(chain ? "){return this;}" : "){}");
    }
}

/** The stubs of one class: its accessors, then the constructors, builder and logger Lombok would add. */
class AdapterLombokStubs extends AdapterLombokClass {
    // sorted: Map.of iterates in a different order every run
    static final Map<String, String> LOGS = new TreeMap<>(Map.of("Slf4j", "org.slf4j.Logger", "XSlf4j", "org.slf4j.ext.XLogger", "Log4j2", "org.apache.logging.log4j.Logger",
            "Log4j", "org.apache.log4j.Logger", "Log", "java.util.logging.Logger", "CommonsLog", "org.apache.commons.logging.Log", "JBossLog", "org.jboss.logging.Logger"));

    AdapterLombokStubs(ClassTree ct) { super(ct); }

    String build() {
        if (kind != Tree.Kind.RECORD) {
            for (VariableTree f : fields) { getter(f); setter(f); }
            constructors();
        }
        builder();
        logger();
        return sb.toString();
    }

    /** Constructor parameters: every field still to be assigned, or (required) only the final/@NonNull ones without an initializer. */
    List<String> params(boolean required) {
        List<String> out = new ArrayList<>();
        for (VariableTree f : fields) {
            boolean fin = isFinal(f), init = f.getInitializer() != null;
            if (required ? (fin || ann(f.getModifiers(), "NonNull") != null) && !init : !(fin && init)) out.add(f.getType() + " " + f.getName());
        }
        return out;
    }

    void constructors() {
        boolean noArgs = ann(cm, "NoArgsConstructor") != null, allArgs = ann(cm, "AllArgsConstructor") != null, reqArgs = ann(cm, "RequiredArgsConstructor") != null;
        if (noArgs) constructor(List.of());
        if (allArgs || ((value || ann(cm, "Builder", "SuperBuilder") != null) && noOtherCtor(noArgs, reqArgs))) constructor(params(false));
        if (reqArgs || (data && !value && noOtherCtor(noArgs, allArgs))) constructor(params(true));
    }

    /** @Value, @Builder and @Data imply a constructor only when the class writes none and asks for no other one. */
    boolean noOtherCtor(boolean a, boolean b) { return !explicitCtor && !a && !b; }

    void constructor(List<String> params) {
        if (declared.add("<init>/" + params.size()))
            sb.append(G).append(kind == Tree.Kind.ENUM ? "" : "public ").append(name).append('(').append(String.join(",", params)).append("){}");
    }

    void builder() {
        String b = ann(cm, "Builder", "SuperBuilder");
        if (b == null) return;
        String bn = name + "Builder", bself = bn + typeArgs;
        if (declared.add("builder/0")) sb.append(pub).append("static ").append(tpDecl).append(' ').append(bself).append(" builder(){return null;}");
        if (b.contains("toBuilder") && declared.add("toBuilder/0")) sb.append(pub).append(bself).append(" toBuilder(){return null;}");
        if (!declared.add(bn)) return; // a hand-written XBuilder class is left alone
        sb.append(pub).append("static class ").append(bn).append(tpDecl).append('{');
        for (VariableTree f : fields)
            sb.append(pub).append(bself).append(' ').append(f.getName()).append('(').append(f.getType()).append(' ').append(f.getName()).append("){return this;}");
        sb.append(pub).append(self).append(" build(){return null;}}");
    }

    void logger() {
        if (kind == Tree.Kind.ENUM && fields.isEmpty()) return;
        for (Map.Entry<String, String> l : LOGS.entrySet())
            if (ann(cm, l.getKey()) != null && declared.add("log")) sb.append(G).append("private static final ").append(l.getValue()).append(" log = null;");
    }
}

// ---- IR extraction ----

/** Walks one compilation unit: declarations go to AdapterDecls, references to AdapterRefs, both from the enclosing symbol in `owner`. */
class AdapterScan extends TreePathScanner<Void, Void> {
    final String file;
    final Deque<String> owner = new ArrayDeque<>();        // enclosing named symbol id
    final Deque<TypeElement> classes = new ArrayDeque<>();
    final AdapterNames names;
    final AdapterDecls decls;
    final AdapterRefs refs;

    AdapterScan(CompilationUnitTree cu) {
        file = new File(AdapterEnv.base).toURI().relativize(cu.getSourceFile().toUri()).getPath();
        names = new AdapterNames(cu);
        AdapterEmit out = new AdapterEmit(cu, file, owner);
        decls = new AdapterDecls(cu, names, out);
        refs = new AdapterRefs(names, out, classes);
    }

    // ---- declarations ----
    @Override public Void visitClass(ClassTree ct, Void v) {
        Element e = AdapterEnv.trees.getElement(getCurrentPath());
        if (!(e instanceof TypeElement te) || te.getQualifiedName().isEmpty()) return super.visitClass(ct, v); // anonymous/local: body belongs to the enclosing symbol
        String id = AdapterNames.typeId(te);
        decls.type(id, ct, getCurrentPath());
        owner.push(id);
        classes.push(te);
        decls.supertypes(ct, getCurrentPath());
        decls.recordAccessors(id, ct, te, getCurrentPath());
        super.visitClass(ct, v);
        classes.pop();
        owner.pop();
        return null;
    }

    @Override public Void visitMethod(MethodTree mt, Void v) {
        Element e = AdapterEnv.trees.getElement(getCurrentPath());
        String id = e instanceof ExecutableElement ee ? names.methodId(ee) : null;
        if (id == null) return super.visitMethod(mt, v);
        if (decls.implicit(id, mt, getCurrentPath())) return null;
        decls.method(id, mt, getCurrentPath());
        owner.push(id);
        decls.overrides((ExecutableElement) e, mt);
        super.visitMethod(mt, v);
        owner.pop();
        return null;
    }

    @Override public Void visitVariable(VariableTree vt, Void v) {
        if (getCurrentPath().getParentPath().getLeaf() instanceof ClassTree && !owner.isEmpty() && !classes.isEmpty()
                && owner.peek().equals(AdapterNames.typeId(classes.peek()))) decls.field(owner.peek(), vt, getCurrentPath());
        return super.visitVariable(vt, v);
    }

    // ---- references: each needs an enclosing symbol to start from ----
    void use(Tree t) { if (!owner.isEmpty()) refs.use(t, getCurrentPath()); }
    @Override public Void visitIdentifier(IdentifierTree t, Void v) { use(t); return super.visitIdentifier(t, v); }
    @Override public Void visitMemberSelect(MemberSelectTree t, Void v) { use(t); return super.visitMemberSelect(t, v); }

    @Override public Void visitMethodInvocation(MethodInvocationTree mi, Void v) {
        super.visitMethodInvocation(mi, v);
        if (!owner.isEmpty()) refs.invocation(mi, getCurrentPath());
        return null;
    }
    @Override public Void visitNewClass(NewClassTree nc, Void v) {
        super.visitNewClass(nc, v);
        // an anonymous class has no constructor of its own to point at; its type is a `uses` edge
        if (!owner.isEmpty() && nc.getClassBody() == null) refs.call(nc, AdapterEnv.trees.getElement(getCurrentPath()), null);
        return null;
    }
    @Override public Void visitMemberReference(MemberReferenceTree mr, Void v) {
        super.visitMemberReference(mr, v);
        if (!owner.isEmpty()) refs.call(mr, AdapterEnv.trees.getElement(getCurrentPath()), null);
        return null;
    }
}

/** Names of types, methods and annotations as javac resolved them, recovered from the imports when the classpath is missing. */
class AdapterNames {
    final CompilationUnitTree cu;
    AdapterNames(CompilationUnitTree cu) { this.cu = cu; }

    String qname(TypeMirror t) {
        if (t == null) return "";
        if (t.getKind() == TypeKind.ERROR) return viaImports(t.toString());
        t = AdapterEnv.types.erasure(t);
        if (t.getKind() == TypeKind.DECLARED) return ((TypeElement) ((DeclaredType) t).asElement()).getQualifiedName().toString();
        return t.toString();
    }
    /** Missing-classpath types only have the name as written; recover the FQN from the imports. */
    String viaImports(String name) {
        name = name.replaceAll("<.*", "");
        if (name.contains(".")) return name;
        for (ImportTree i : cu.getImports()) {
            String q = i.getQualifiedIdentifier().toString();
            if (q.endsWith("." + name)) return q;
        }
        return name;
    }
    String typeName(Tree typeTree, TreePath parent) {
        TypeMirror t = AdapterEnv.trees.getTypeMirror(new TreePath(parent, typeTree));
        return t == null || t.getKind() == TypeKind.ERROR ? viaImports(typeTree.toString()) : qname(t);
    }
    static String simple(String q) { return q.replaceAll("[\\w$]+\\.", ""); }
    static String typeId(TypeElement e) { return "java:" + e.getQualifiedName(); }
    String methodId(ExecutableElement m) {
        Element o = m.getEnclosingElement();
        if (!(o instanceof TypeElement te) || te.getQualifiedName().isEmpty()) return null;
        StringJoiner sig = new StringJoiner(",", "(", ")");
        for (VariableElement p : m.getParameters()) sig.add(simple(qname(p.asType())));
        return typeId(te) + "#" + m.getSimpleName() + sig;
    }

    List<String> annValue(ExpressionTree e, TreePath parent) {
        List<String> out = new ArrayList<>();
        if (e instanceof NewArrayTree na) {
            if (na.getInitializers() != null) for (ExpressionTree x : na.getInitializers()) out.addAll(annValue(x, parent));
        } else if (e instanceof LiteralTree l) {
            out.add(String.valueOf(l.getValue()));
        } else {
            Element el = AdapterEnv.trees.getElement(new TreePath(parent, e));
            if (el instanceof VariableElement v && v.getConstantValue() != null) out.add(String.valueOf(v.getConstantValue()));
            else if (e instanceof MemberSelectTree ms) out.add(ms.getIdentifier().toString()); // enum constant, X.class
            else out.add(e.toString());
        }
        return out;
    }
    /** Annotations of the declaration at `decl` (class, method, field or parameter path). */
    String annotations(ModifiersTree mods, TreePath decl) {
        StringJoiner j = new StringJoiner(",", "[", "]");
        for (AnnotationTree a : mods.getAnnotations()) {
            TreePath ap = new TreePath(new TreePath(decl, mods), a);
            StringJoiner args = new StringJoiner(",", "{", "}");
            for (ExpressionTree arg : a.getArguments()) {
                if (arg instanceof AssignmentTree as) args.add(AdapterOut.q(as.getVariable().toString()) + ":" + AdapterOut.arr(annValue(as.getExpression(), new TreePath(ap, as))));
                else args.add("\"value\":" + AdapterOut.arr(annValue(arg, ap)));
            }
            j.add("{\"name\":" + AdapterOut.q(typeName(a.getAnnotationType(), ap)) + ",\"args\":" + args + "}");
        }
        return j.toString();
    }
}

/** Writes the symbol, ref and unresolved records of one file; refs start at the enclosing symbol on top of `owner`. */
class AdapterEmit {
    final CompilationUnitTree cu;
    final String file;
    final Deque<String> owner;
    final Set<String> emitted = new HashSet<>();           // symbol ids and from|to pairs of `uses` edges already written

    AdapterEmit(CompilationUnitTree cu, String file, Deque<String> owner) { this.cu = cu; this.file = file; this.owner = owner; }

    static boolean generated(ModifiersTree m) {
        for (AnnotationTree a : m.getAnnotations()) if (a.getAnnotationType().toString().equals("lombok.Generated")) return true;
        return false;
    }
    static String mods(ModifiersTree m) {
        List<String> xs = new ArrayList<>();
        for (Modifier x : m.getFlags()) xs.add(x.toString());
        return AdapterOut.arr(xs) + (generated(m) ? ",\"synthetic\":\"lombok\"" : "");
    }

    String rangeJson(Tree t) {
        SourcePositions sp = AdapterEnv.trees.getSourcePositions();
        long s = sp.getStartPosition(cu, t), e = sp.getEndPosition(cu, t);
        if (s < 0) return "[0,0,0,0]";
        if (e < 0) e = s;
        LineMap lm = cu.getLineMap();
        return "[" + lm.getLineNumber(s) + "," + lm.getColumnNumber(s) + "," + lm.getLineNumber(e) + "," + lm.getColumnNumber(e) + "]";
    }
    /** The stub sits on the closing brace; the annotation that causes it is on the class. */
    static Tree lombokAnchor(Tree t, TreePath path) {
        for (TreePath p = path; p != null; p = p.getParentPath())
            if (p.getLeaf() instanceof ClassTree c && !(c == t) && !generated(c.getModifiers())) return c;
        return t;
    }
    void symbol(String id, String type, Tree t, String attrs, TreePath path) {
        if (!emitted.add(id)) return;
        if (attrs.contains("\"synthetic\":\"lombok\"")) t = lombokAnchor(t, path);
        AdapterOut.OUT.println("{\"kind\":\"symbol\",\"id\":" + AdapterOut.q(id) + ",\"type\":" + AdapterOut.q(type) + ",\"parent\":" + (owner.isEmpty() ? "null" : AdapterOut.q(owner.peek()))
                + ",\"file\":" + AdapterOut.q(file) + ",\"range\":" + rangeJson(t) + ",\"attrs\":{" + attrs + "}}");
    }
    /** True the first time the enclosing symbol reaches `to`: one `uses` edge (or missing type) per pair. */
    boolean firstUse(String to) { return emitted.add(owner.peek() + "|" + to); }
    void ref(String to, String via, String relation, String evidence, Tree at) {
        if (owner.isEmpty() || to == null) return;
        AdapterOut.OUT.println("{\"kind\":\"ref\",\"from\":" + AdapterOut.q(owner.peek()) + ",\"to\":" + AdapterOut.q(to) + (via != null && !via.isEmpty() ? ",\"via\":" + AdapterOut.q(via) : "")
                + ",\"relation\":" + AdapterOut.q(relation) + ",\"evidence\":" + AdapterOut.q(evidence) + ",\"file\":" + AdapterOut.q(file) + ",\"range\":" + rangeJson(at) + "}");
    }
    void unresolved(Tree t, String reason) {
        if (owner.isEmpty()) return;
        String text = t.toString();
        if (text.length() > 120) text = text.substring(0, 120);
        AdapterOut.OUT.println("{\"kind\":\"unresolved\",\"from\":" + AdapterOut.q(owner.peek()) + ",\"text\":" + AdapterOut.q(text) + ",\"reason\":" + AdapterOut.q(reason)
                + ",\"file\":" + AdapterOut.q(file) + ",\"range\":" + rangeJson(t) + "}");
    }
}

/** Symbols of declarations (classes, methods, fields) with their attributes, and the declared extends/implements/overrides edges. */
class AdapterDecls {
    final CompilationUnitTree cu;
    final AdapterNames names;
    final AdapterEmit out;
    AdapterDecls(CompilationUnitTree cu, AdapterNames names, AdapterEmit out) { this.cu = cu; this.names = names; this.out = out; }

    void type(String id, ClassTree ct, TreePath path) {
        out.symbol(id, "class", ct, "\"kind\":" + AdapterOut.q(ct.getKind().toString().toLowerCase()) + ",\"modifiers\":" + AdapterEmit.mods(ct.getModifiers())
                + ",\"annotations\":" + names.annotations(ct.getModifiers(), path), path);
    }
    void supertypes(ClassTree ct, TreePath path) {
        if (ct.getExtendsClause() != null) out.ref("java:" + names.typeName(ct.getExtendsClause(), path), null, "extends", "declared", ct.getExtendsClause());
        for (Tree i : ct.getImplementsClause())
            out.ref("java:" + names.typeName(i, path), null, ct.getKind() == Tree.Kind.INTERFACE ? "extends" : "implements", "declared", i);
    }
    /** Record accessors exist without a declaration. */
    void recordAccessors(String id, ClassTree ct, TypeElement te, TreePath path) {
        for (RecordComponentElement rc : te.getRecordComponents())
            if (ct.getMembers().stream().noneMatch(m -> m instanceof MethodTree mt && mt.getName().contentEquals(rc.getSimpleName())
                    && mt.getParameters().isEmpty() && AdapterEnv.trees.getSourcePositions().getEndPosition(cu, mt) >= 0))
                out.symbol(id + "#" + rc.getSimpleName() + "()", "method", ct, "\"synthetic\":\"implicit\"", path);
    }

    static String kind(MethodTree mt) { return mt.getName().contentEquals("<init>") ? "constructor" : "method"; }
    /** Compiler-generated members (default constructor, record members) have no source: emitted at their class, body not visited. */
    boolean implicit(String id, MethodTree mt, TreePath path) {
        if (AdapterEnv.trees.getSourcePositions().getEndPosition(cu, mt) >= 0) return false;
        out.symbol(id, kind(mt), path.getParentPath().getLeaf(), "\"synthetic\":\"implicit\"", path);
        return true;
    }
    void method(String id, MethodTree mt, TreePath path) {
        boolean ctor = mt.getName().contentEquals("<init>");
        out.symbol(id, kind(mt), mt, "\"modifiers\":" + AdapterEmit.mods(mt.getModifiers()) + ",\"annotations\":" + names.annotations(mt.getModifiers(), path)
                + ",\"params\":" + params(mt, path) + ",\"returns\":" + AdapterOut.q(ctor ? "void" : names.typeName(mt.getReturnType(), path)) + metrics(mt), path);
    }
    String params(MethodTree mt, TreePath path) {
        StringJoiner ps = new StringJoiner(",", "[", "]");
        for (VariableTree p : mt.getParameters()) {
            TreePath pp = new TreePath(path, p);
            ps.add("{\"name\":" + AdapterOut.q(p.getName().toString()) + ",\"type\":" + AdapterOut.q(names.typeName(p.getType(), pp)) + ",\"annotations\":" + names.annotations(p.getModifiers(), pp) + "}");
        }
        return ps.toString();
    }
    String metrics(MethodTree mt) {
        if (mt.getBody() == null || AdapterEmit.generated(mt.getModifiers())) return "";
        AdapterComplexity c = new AdapterComplexity();
        c.scan(mt.getBody(), null);
        return ",\"m\":{\"cc\":" + c.cc + ",\"nest\":" + c.max + ",\"stmts\":" + c.stmts + "},\"flow\":" + new AdapterFlow(cu).body(mt.getBody());
    }

    /** `overrides` edges of an instance method that is neither a constructor nor private. */
    void overrides(ExecutableElement m, MethodTree mt) {
        Set<Modifier> mods = m.getModifiers();
        if (mt.getName().contentEquals("<init>") || mods.contains(Modifier.STATIC) || mods.contains(Modifier.PRIVATE)) return;
        TypeElement own = (TypeElement) m.getEnclosingElement();
        Deque<TypeMirror> todo = new ArrayDeque<>(AdapterEnv.types.directSupertypes(own.asType()));
        Set<String> seen = new HashSet<>();
        while (!todo.isEmpty()) {
            TypeMirror t = todo.pop();
            if (t.getKind() != TypeKind.DECLARED || !seen.add(names.qname(t))) continue;
            overridden(m, own, (TypeElement) ((DeclaredType) t).asElement(), mt);
            todo.addAll(AdapterEnv.types.directSupertypes(t));
        }
    }
    void overridden(ExecutableElement m, TypeElement own, TypeElement st, Tree at) {
        for (Element x : st.getEnclosedElements())
            if (x instanceof ExecutableElement sm && sm.getSimpleName().equals(m.getSimpleName()) && AdapterEnv.els.overrides(m, sm, own))
                out.ref(names.methodId(sm), null, "overrides", "resolved", at);
    }

    void field(String parent, VariableTree vt, TreePath path) {
        out.symbol(parent + "#" + vt.getName(), "field", vt, "\"type\":" + AdapterOut.q(names.typeName(vt.getType(), path))
                + ",\"modifiers\":" + AdapterEmit.mods(vt.getModifiers()) + ",\"annotations\":" + names.annotations(vt.getModifiers(), path)
                + ",\"initialized\":" + (vt.getInitializer() != null), path);
    }
}

/** Resolves references (type and field uses, calls) to symbol ids. Callers make sure an enclosing symbol exists. */
class AdapterRefs {
    final AdapterNames names;
    final AdapterEmit out;
    final Deque<TypeElement> classes; // enclosing classes: mentioning them is not a `uses` edge
    AdapterRefs(AdapterNames names, AdapterEmit out, Deque<TypeElement> classes) { this.names = names; this.out = out; this.classes = classes; }

    /** `uses`: which symbols mention a type or touch a field. One edge per (from, to). */
    void use(Tree t, TreePath path) {
        Element e = AdapterEnv.trees.getElement(path);
        String to;
        if (e instanceof TypeElement te && !te.getQualifiedName().isEmpty()) {
            if (te.asType().getKind() != TypeKind.DECLARED) { missingType(t, path); return; }
            if (classes.contains(te)) return;
            to = AdapterNames.typeId(te);
        } else to = fieldId(e);
        if (to != null && !to.startsWith("java:java.") && out.firstUse(to)) out.ref(to, null, "uses", "resolved", t);
    }

    /** The field or enum constant `e` stands for, or null. X.class is a mention of the type, already recorded, not a field. */
    String fieldId(Element e) {
        if (!(e instanceof VariableElement) || (e.getKind() != ElementKind.FIELD && e.getKind() != ElementKind.ENUM_CONSTANT)
                || !(e.getEnclosingElement() instanceof TypeElement te) || te.getQualifiedName().isEmpty()) return null;
        Name n = e.getSimpleName();
        return n.contentEquals("this") || n.contentEquals("super") || n.contentEquals("class") ? null : AdapterNames.typeId(te) + "#" + n;
    }

    /**
     * A name javac could not resolve. Recorded so that an incremental scan revisits this file once the type exists.
     * Qualifiers and method selects are skipped: the enclosing name or call is reported instead.
     */
    void missingType(Tree t, TreePath path) {
        Tree parent = path.getParentPath().getLeaf();
        // `value`, `field`… of an annotation whose own type is missing: the annotation is reported, not each argument name
        if (parent instanceof AssignmentTree as && as.getVariable() == t && path.getParentPath().getParentPath().getLeaf() instanceof AnnotationTree) return;
        if (parent instanceof MemberSelectTree || (parent instanceof MethodInvocationTree mi && mi.getMethodSelect() == t)
                || t.toString().startsWith("lombok.") || !out.firstUse("?" + t)) return;
        out.unresolved(t, "missing-type");
        if (t.toString().contains(".")) AdapterEnv.missingClass(t.toString()); // written fully qualified, so no import names its package (e.g. the logger of @Slf4j)
    }

    void call(Tree t, Element e, String via) {
        if (e instanceof ExecutableElement ee && names.methodId(ee) != null) {
            out.ref(names.methodId(ee), via, "calls", "resolved", t);
            if (names.methodId(ee).equals("java:java.lang.reflect.Method#invoke(Object,Object[])")) out.unresolved(t, "reflection");
        } else out.unresolved(t, "missing-classpath");
    }

    void invocation(MethodInvocationTree mi, TreePath path) {
        Element e = AdapterEnv.trees.getElement(new TreePath(path, mi.getMethodSelect()));
        call(mi, e, via(mi, e, path));
    }

    /** Static type of the receiver when it differs from the declaring type (inherited methods), else null. */
    String via(MethodInvocationTree mi, Element e, TreePath path) {
        if (!(e instanceof ExecutableElement ee) || !(mi.getMethodSelect() instanceof MemberSelectTree ms)) return null;
        TypeMirror rt = AdapterEnv.trees.getTypeMirror(new TreePath(new TreePath(path, ms), ms.getExpression()));
        String r = rt == null || rt.getKind() != TypeKind.DECLARED ? "" : names.qname(rt);
        return !r.isEmpty() && !r.equals(((TypeElement) ee.getEnclosingElement()).getQualifiedName().toString()) ? "java:" + r : null;
    }
}

/** Minimal JSON reader for the request (the JDK has none). */
class AdapterJson {
    final String s; int i;
    AdapterJson(String s) { this.s = s; }
    void ws() { while (i < s.length() && Character.isWhitespace(s.charAt(i))) i++; }
    Object value() {
        ws();
        char c = s.charAt(i);
        if (c == '{') return object();
        if (c == '[') return array();
        if (c == '"') return str();
        return literal();
    }
    Map<String, Object> object() {
        Map<String, Object> m = new LinkedHashMap<>();
        i++; ws();
        if (s.charAt(i) == '}') { i++; return m; }
        while (true) {
            ws(); String k = str(); ws(); i++; // ':'
            m.put(k, value()); ws();
            if (s.charAt(i++) == '}') return m;
        }
    }
    List<Object> array() {
        List<Object> l = new ArrayList<>();
        i++; ws();
        if (s.charAt(i) == ']') { i++; return l; }
        while (true) { l.add(value()); ws(); if (s.charAt(i++) == ']') return l; }
    }
    Object literal() {
        int st = i;
        while (i < s.length() && ",]} \n\r\t".indexOf(s.charAt(i)) < 0) i++;
        String t = s.substring(st, i);
        return t.equals("null") ? null : t.equals("true") ? Boolean.TRUE : t.equals("false") ? Boolean.FALSE : (Object) Double.valueOf(t);
    }
    String str() {
        StringBuilder b = new StringBuilder();
        i++;
        while (s.charAt(i) != '"') {
            char c = s.charAt(i++);
            if (c != '\\') { b.append(c); continue; }
            c = s.charAt(i++);
            switch (c) {
                case 'n' -> b.append('\n'); case 't' -> b.append('\t'); case 'r' -> b.append('\r');
                case 'b' -> b.append('\b'); case 'f' -> b.append('\f');
                case 'u' -> { b.append((char) Integer.parseInt(s.substring(i, i + 4), 16)); i += 4; }
                default -> b.append(c);
            }
        }
        i++;
        return b.toString();
    }
}

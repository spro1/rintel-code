import com.sun.source.tree.*;
import com.sun.source.util.*;
import java.io.*;
import java.nio.charset.StandardCharsets;
import java.nio.file.*;
import java.util.*;
import javax.tools.*;

/**
 * Unit test of the Java adapter, run by adapter_java_test.go (javac Adapter.java AdapterTest.java; java AdapterTest).
 * AdapterOut writes straight to file descriptor 1, so the IR of a whole run comes from a child JVM (`AdapterTest child`).
 */
public class AdapterTest {
    static final String PERSON = """
            package demo;
            import lombok.Data;
            @Data
            public class Person {
                private String name;
                private boolean active;
            }
            """;
    static final String SERVICE = """
            package demo;
            public class Service implements Greeter {
                public String greet(Person p) { return "hi " + p.getName(); }
                int classify(int n) {
                    int s = 0;
                    for (int i = 0; i < n; i++) { if (i % 2 == 0) s += i; else s -= 1; }
                    switch (n) { case 0 -> s = -1; default -> s++; }
                    try { s /= n; } catch (ArithmeticException e) { return 0; }
                    return s;
                }
            }
            interface Greeter { String greet(Person p); }
            """;

    static void check(boolean ok, String what) { if (!ok) throw new AssertionError(what); }

    public static void main(String[] a) throws Exception {
        if (a.length > 0) { System.setIn(new FileInputStream(a[0])); Adapter.main(new String[0]); return; } // child: one adapter run
        // JSON writer and reader agree, including escapes
        String req = "{\"root\":" + AdapterOut.q("C:\\x\t\"y\"") + ",\"emit\":" + AdapterOut.arr(List.of("a", "b")) + ",\"n\":2,\"ok\":true,\"none\":null}";
        Map<?, ?> m = (Map<?, ?>) new AdapterJson(req).value();
        check(m.get("root").equals("C:\\x\t\"y\"") && m.get("emit").equals(List.of("a", "b")) && m.get("n").equals(2.0) && m.get("ok") == Boolean.TRUE && m.containsKey("none"), "json round trip: " + m);
        check(AdapterLines.count("int a; // x\n\n/* c\n c */\nint b;\n").equals("\"lines\":5,\"code\":2,\"comment\":2,\"blank\":1"), "line counts");
        AdapterEnv.missingClass("org.acme.Outer.Inner");
        check(AdapterEnv.missing.contains("org.acme"), "missing package: " + AdapterEnv.missing);
        check(AdapterNames.simple("java.util.Map").equals("Map") && AdapterLombokClass.cap("name").equals("Name"), "names");

        // Lombok stubs are added in memory, on the closing brace's line
        AdapterEnv.compiler = ToolProvider.getSystemJavaCompiler();
        AdapterEnv.std = AdapterEnv.compiler.getStandardFileManager(null, null, StandardCharsets.UTF_8);
        String stubbed = AdapterDelombok.apply(PERSON);
        check(stubbed.contains("public String getName(){return this.name;}") && stubbed.contains("public boolean isActive()")
                && stubbed.contains("void setName(String name)") && stubbed.contains("public Person(){}"), "lombok stubs: " + stubbed);
        check(stubbed.lines().count() == PERSON.lines().count(), "stubs move no line");

        // complexity and flow of one parsed method, in process
        JavacTask t = (JavacTask) AdapterEnv.compiler.getTask(null, null, null, List.of("-proc:none"), null,
                List.of(new SimpleJavaFileObject(java.net.URI.create("string:///Service.java"), JavaFileObject.Kind.SOURCE) {
                    @Override public CharSequence getCharContent(boolean ignore) { return SERVICE; }
                }));
        CompilationUnitTree cu = t.parse().iterator().next();
        AdapterEnv.trees = Trees.instance(t);
        MethodTree classify = (MethodTree) ((ClassTree) cu.getTypeDecls().get(0)).getMembers().get(1);
        AdapterComplexity c = new AdapterComplexity();
        c.scan(classify.getBody(), null);
        check(c.cc == 5 && c.max == 2, "complexity cc=" + c.cc + " nest=" + c.max);
        String flow = new AdapterFlow(cu).body(classify.getBody());
        for (String x : List.of("{\"k\":\"loop\",\"l\":6,\"t\":\"for (int i = 0; i < n; i++)\"", "{\"k\":\"if\",\"l\":6,\"t\":\"i % 2 == 0\"",
                "{\"k\":\"switch\",\"l\":7,\"t\":\"n\",\"c\":[{\"l\":7,\"t\":\"case 0\"", "{\"k\":\"try\",\"l\":8", "\"t\":\"catch (ArithmeticException e)\"",
                "{\"k\":\"return\",\"l\":9,\"t\":\"return s\"}"))
            check(flow.contains(x), "flow lacks " + x + ": " + flow);

        // a whole run: request on stdin, JSON Lines on stdout
        Path dir = Files.createTempDirectory("adapter-test"), demo = Files.createDirectories(dir.resolve("demo"));
        Files.writeString(demo.resolve("Person.java"), PERSON);
        Files.writeString(demo.resolve("Service.java"), SERVICE);
        Path in = Files.writeString(dir.resolve("req.json"), "{\"protocol\":1,\"root\":" + AdapterOut.q(dir.toString()) + ",\"source_roots\":" + AdapterOut.arr(List.of(dir.toString()))
                + ",\"classpath\":[],\"emit\":[\"demo/Person.java\",\"demo/Service.java\"]}");
        Process p = new ProcessBuilder("java", "-cp", System.getProperty("java.class.path"), "AdapterTest", in.toString()).redirectError(ProcessBuilder.Redirect.INHERIT).start();
        String out = new String(p.getInputStream().readAllBytes(), StandardCharsets.UTF_8);
        check(p.waitFor() == 0, "adapter exited " + p.exitValue());
        for (String x : List.of("{\"kind\":\"header\",\"protocol\":1,\"adapter\":\"java\"}",
                "{\"kind\":\"symbol\",\"id\":\"java:demo.Person\",\"type\":\"class\",\"parent\":null,\"file\":\"demo/Person.java\",\"range\":[3,1,7,",
                "\"attrs\":{\"kind\":\"class\",\"modifiers\":[\"public\"],\"annotations\":[{\"name\":\"lombok.Data\",\"args\":{}}]}}",
                "\"id\":\"java:demo.Person#getName()\",\"type\":\"method\",\"parent\":\"java:demo.Person\",\"file\":\"demo/Person.java\",\"range\":[3,1,7,", // the class: its stubs sit on the closing brace
                "\"synthetic\":\"lombok\"",
                "{\"kind\":\"ref\",\"from\":\"java:demo.Service#greet(Person)\",\"to\":\"java:demo.Person#getName()\",\"relation\":\"calls\",\"evidence\":\"resolved\"",
                "{\"kind\":\"ref\",\"from\":\"java:demo.Service\",\"to\":\"java:demo.Greeter\",\"relation\":\"implements\"",
                "{\"kind\":\"ref\",\"from\":\"java:demo.Service#greet(Person)\",\"to\":\"java:demo.Greeter#greet(Person)\",\"relation\":\"overrides\"",
                "\"m\":{\"cc\":5,\"nest\":2,", "{\"kind\":\"file\",\"file\":\"demo/Person.java\",\"lines\":7,\"code\":7,\"comment\":0,\"blank\":0}",
                "{\"kind\":\"missing\",\"text\":\"lombok\"}"))
            check(out.contains(x), "adapter output lacks " + x + "\n" + out);
        System.out.println("AdapterTest: ok");
    }
}

import com.sun.net.httpserver.HttpServer;
import java.net.InetSocketAddress;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.util.regex.Pattern;

// Offline fixture for the Windows/JVM process contract. Never loads a plugin.
public class LocalEngineProbe {
    public static void main(String[] args) throws Exception {
        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.createContext("/", request -> {
            String path = request.getRequestURI().getPath();
            String data = new String(request.getRequestBody().readAllBytes(), StandardCharsets.UTF_8);
            String response = "{\"status\":\"ok\",\"version\":\"test\"}";
            if (path.equals("/spider/call")) {
                var match = Pattern.compile("http://127[.]0[.]0[.]1:[0-9]+/[A-Z2-7]+/[a-f0-9]{64}[.]jar").matcher(data);
                if (!match.find()) throw new AssertionError();
                try (var in = URI.create(match.group()).toURL().openStream()) {
                    if (!new String(in.readAllBytes(), StandardCharsets.UTF_8).equals("fixture jar")) throw new AssertionError();
                }
                response = "{\"code\":0,\"data\":{\"list\":[{\"vod_id\":\"id\",\"vod_name\":\"fixture\"}]}}";
            }
            byte[] out = response.getBytes(StandardCharsets.UTF_8);
            request.sendResponseHeaders(200, out.length);
            request.getResponseBody().write(out);
            request.close();
            if (path.equals("/shutdown")) System.exit(0);
        });
        server.start();
        System.out.println("[COMPANION_READY] PORT=" + server.getAddress().getPort());
        while (System.in.read() != -1) {}
        server.stop(0);
    }
}

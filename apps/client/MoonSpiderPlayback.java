package dev.mygo;

import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.net.URI;
import java.net.URLDecoder;
import java.nio.charset.StandardCharsets;
import java.util.Base64;
import java.util.HashMap;
import java.util.Map;
import java.util.function.Function;
import java.util.function.Supplier;
import org.json.JSONArray;
import org.json.JSONObject;

/** A fresh isolated JAR cannot see instance fields set by an earlier detail call.
 * Rebuild them once on an empty reply, under the same time and network budgets. */
final class MoonSpiderPlayback {
    static String resolve(String id, Supplier<String> play, Function<String,String> detail) {
        String first = play.get();
        if (id == null || id.isEmpty() || id.length() > 2048 || !empty(first)) return first;
        if (empty(detail.apply(id))) return first;
        return play.get();
    }

    private static boolean empty(String reply) {
        if (reply == null) return true;
        String text = reply.trim();
        return text.isEmpty() || text.equals("{}") || text.equals("null");
    }

    // PG's dwnz response is text, not a media stream. Resolve it inside the
    // same isolated playerContent call, never by dialing a plugin-supplied port.
    static String controls(String reply, Function<Map<String,String>, Object[]> proxy) {
        if (empty(reply) || !reply.contains("127.0.0.1") && !reply.contains("localhost")) return reply;
        try {
            JSONObject root = new JSONObject(reply);
            JSONObject body = root.has("url") ? root : root.optJSONObject("data");
            if (body == null) return reply;
            Object urls = body.opt("url");
            JSONArray list = urls instanceof JSONArray ? (JSONArray) urls : null;
            int calls = 0;
            for (int i = 0; i < (list == null ? 1 : list.length()) && calls < 8; i++) {
                Object entry = list == null ? urls : list.opt(i);
                JSONObject row = entry instanceof JSONObject ? (JSONObject) entry : null;
                Object value = row == null ? entry : row.opt("url");
                if (!(value instanceof String)) continue;
                Map<String,String> params = controlParams((String) value, true);
                if (params == null) continue;
                calls++;
                String target = directLink(proxy, params);
                if (target == null) continue;
                if (row != null) row.put("url", target);
                else if (list != null) list.put(i, target);
                else body.put("url", target);
            }
            return calls == 0 ? reply : root.toString();
        } catch (Exception malformed) { return reply; }
    }

    private static String decode(String value) throws Exception {
        return URLDecoder.decode(value, "UTF-8");
    }

    private static String unbase64(String value) {
        return new String(Base64.getDecoder().decode(value.replace('-', '+').replace('_', '/')), StandardCharsets.UTF_8);
    }

    private static Map<String,String> controlParams(String raw, boolean allowWrapper) {
        if (raw.length() > 16384 || !raw.startsWith("http://")) return null;
        try {
            // The CatVod ABI uses -1 until a provider assigns a proxy port.
            URI uri = URI.create(raw.replace("127.0.0.1:-1/", "127.0.0.1/"));
            if (uri.getUserInfo() != null || !("127.0.0.1".equals(uri.getHost()) || "localhost".equals(uri.getHost()))) return null;
            String path = uri.getRawPath(), query = uri.getRawQuery();
            boolean wrapped = allowWrapper && (uri.getPort() == 10078 || uri.getPort() == 10079);
            if (wrapped && path.startsWith("/p/")) {
                String[] parts = path.split("/", 7);
                if (parts.length < 6) return null;
                return controlParams(unbase64(decode(parts[5].replace("+", "%2B"))), false);
            }
            if (path.startsWith("/proxy/") && query == null) query = unbase64(decode(path.substring(7).replace("+", "%2B")));
            else if (!path.equals("/proxy") && !(wrapped && path.startsWith("/dovi/"))) return null;
            if (query == null) return null;
            Map<String,String> params = new HashMap<>();
            for (String field : query.split("&")) {
                String[] pair = field.split("=", 2);
                if (pair.length == 2) params.put(decode(pair[0]), decode(pair[1]));
            }
            if (wrapped && path.startsWith("/dovi/")) return controlParams(params.getOrDefault("u", ""), false);
            return "dwnz".equalsIgnoreCase(params.get("type")) ? params : null;
        } catch (Exception malformed) { return null; }
    }

    private static String directLink(Function<Map<String,String>, Object[]> proxy, Map<String,String> params) {
        try {
            Object[] result = proxy.apply(params);
            if (result == null || result.length < 3 || !(result[2] instanceof InputStream)) return null;
            try (InputStream in = (InputStream) result[2]) {
                if (!(result[0] instanceof Number) || ((Number) result[0]).intValue() != 200) return null;
                ByteArrayOutputStream out = new ByteArrayOutputStream();
                byte[] buf = new byte[4096];
                for (int n; (n = in.read(buf)) > 0;) {
                    if (out.size() + n > 65536) return null;
                    out.write(buf, 0, n);
                }
                String text = out.toString("UTF-8").trim();
                return text.startsWith("https://") ? text : null;
            }
        } catch (Exception | LinkageError unsupported) { return null; }
    }
}

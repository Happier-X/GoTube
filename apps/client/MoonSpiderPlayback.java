package dev.mygo;

import java.io.ByteArrayInputStream;
import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.lang.reflect.Method;
import java.lang.reflect.Modifier;
import java.net.URI;
import java.net.URLDecoder;
import java.nio.ByteBuffer;
import java.nio.ByteOrder;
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
        if (empty(reply) || !reply.contains("127.0.0.1") && !reply.contains("localhost") &&
                !reply.toLowerCase(java.util.Locale.ROOT).contains("proxy:")) return reply;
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
                Map<String,String> params = controlParams(((String) value).trim(), true);
                if (params != null && !"dwnz".equalsIgnoreCase(params.get("type"))) continue;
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
        // CatVod also emits proxy://do=... and proxy://?do=... without a port.
        if (raw.regionMatches(true, 0, "proxy://", 0, 8)) {
            raw = "http://127.0.0.1/proxy?" + raw.substring(raw.startsWith("?", 8) ? 9 : 8);
        }
        if (raw.length() > 16384 || !raw.startsWith("http://")) return null;
        try {
            // The CatVod ABI uses -1 until a provider assigns a proxy port.
            URI uri = URI.create(raw.replace("127.0.0.1:-1/", "127.0.0.1/"));
            if (uri.getUserInfo() != null || uri.getRawFragment() != null ||
                    !("127.0.0.1".equals(uri.getHost()) || "localhost".equals(uri.getHost()))) return null;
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
                if (pair.length == 2 && params.put(decode(pair[0]), decode(pair[1])) != null) return null;
            }
            if (wrapped && path.startsWith("/dovi/")) return controlParams(params.getOrDefault("u", ""), false);
            return params.isEmpty() ? null : params;
        } catch (Exception malformed) { return null; }
    }

    // Only the original plugin query is retained. Never dial the address.
    static Map<String,String> mediaParams(String reply) {
        if (empty(reply)) return null;
        try {
            JSONObject body = new JSONObject(reply);
            if (!body.has("url")) body = body.getJSONObject("data");
            Object urls = body.get("url");
            JSONArray list = urls instanceof JSONArray ? (JSONArray) urls : new JSONArray().put(urls);
            for (int i = 0; i < Math.min(32, list.length()); i++) {
                Object v = list.get(i);
                if (v instanceof JSONObject) v = ((JSONObject)v).opt("url");
                if (!(v instanceof String)) continue;
                Map<String,String> params = controlParams(((String)v).trim(), true);
                if (params == null || "ck".equals(params.get("do"))) continue;
                params.keySet().removeIf(k -> k.equalsIgnoreCase("range") || k.equalsIgnoreCase("cookie")
                        || k.equalsIgnoreCase("authorization") || k.equalsIgnoreCase("proxy-authorization"));
                if (!params.isEmpty()) return params;
            }
        } catch (Exception ignored) { }
        return null;
    }

    // LocalSpider.serve (MyDouyin 224818d0): some providers only implement
    // the JAR's static Proxy. Never consult a different loader or open a port.
    static Object[] proxy(ClassLoader loader, Function<Map<String,String>,Object[]> instance,
                          Map<String,String> params) {
        Object[] result = instance.apply(new HashMap<>(params));
        if (result != null) return result;
        try {
            Class<?> type = loader.loadClass("com.github.catvod.spider.Proxy");
            if (type.getClassLoader() != loader) return null;
            Method method = type.getMethod("proxy", Map.class);
            if (!Modifier.isStatic(method.getModifiers())) return null;
            Object response = method.invoke(null, params);
            return response instanceof Object[] ? (Object[]) response : null;
        } catch (ReflectiveOperationException | LinkageError unsupported) { return null; }
    }

    private static final int CONTROL_LIMIT = 64 * 1024;

    // Match MyDouyin SpiderProxy's three body types without opening a loopback socket.
    private static InputStream controlBody(Object body) {
        if (body instanceof InputStream) return (InputStream) body;
        if (body instanceof String) {
            String text = (String) body;
            if (text.length() > CONTROL_LIMIT) return null;
            body = text.getBytes(StandardCharsets.UTF_8);
        }
        if (!(body instanceof byte[]) || ((byte[]) body).length > CONTROL_LIMIT) return null;
        return new ByteArrayInputStream((byte[]) body);
    }

    private static String directLink(Function<Map<String,String>, Object[]> proxy, Map<String,String> params) {
        try {
            Object[] result = proxy.apply(params);
            if (result == null || result.length < 3) return null;
            try (InputStream in = controlBody(result[2])) {
                if (!(result[0] instanceof Number)) return null;
                int status = ((Number) result[0]).intValue();
                if (status == 301 || status == 302 || status == 303 || status == 307 || status == 308) {
                    if (result.length < 4 || !(result[3] instanceof Map)) return null;
                    String location = null;
                    for (Map.Entry<?,?> entry : ((Map<?,?>) result[3]).entrySet()) {
                        if (!"Location".equalsIgnoreCase(String.valueOf(entry.getKey()))) continue;
                        if (location != null || !(entry.getValue() instanceof String)) return null;
                        location = ((String)entry.getValue()).trim();
                    }
                    return location != null && location.startsWith("https://") && location.length() <= 8192 ? location : null;
                }
                if (in == null || status != 200) return null;
                ByteArrayOutputStream out = new ByteArrayOutputStream();
                byte[] buf = new byte[4096];
                for (int n; (n = in.read(buf)) > 0;) {
                    if (out.size() + n > CONTROL_LIMIT) return null;
                    out.write(buf, 0, n);
                }
                String text = out.toString("UTF-8").trim();
                return text.startsWith("https://") ? text : null;
            }
        } catch (Exception | LinkageError unsupported) { return null; }
    }
}

// Adapted from MyDouyin 224818d0 SpiderJar.unwrap (Apache-2.0, internal/mytv/NOTICE).
// The digest covers the original download. ZipInputStream only needs the first
// local header, so neither the pinned bytes nor directory offsets are rewritten.
final class MoonSpiderArchive {
    static int start(byte[] raw) {
        ByteBuffer b = ByteBuffer.wrap(raw).order(ByteOrder.LITTLE_ENDIAN);
        int end = raw.length - 22;
        int limit = Math.max(0, end - 65535);
        while (end >= limit && (b.getInt(end) != 0x06054b50 ||
                end + 22 + Short.toUnsignedInt(b.getShort(end + 20)) != raw.length)) end--;
        if (end < limit || b.getInt(end + 4) != 0) return -1;
        int count = Short.toUnsignedInt(b.getShort(end + 10));
        int size = b.getInt(end + 12), offset = b.getInt(end + 16);
        if (count < 1 || count > 512 || count != b.getShort(end + 8) ||
                size < 46 || size > end || offset < 0 || offset > end - size) return -1;
        int directory = end - size, shift = directory - offset;
        int pos = directory, first = directory;
        for (int i = 0; i < count; i++) {
            if (pos > end - 46 || b.getInt(pos) != 0x02014b50) return -1;
            int local = b.getInt(pos + 42);
            if (local < 0 || local > offset - 30 || b.getInt(local + shift) != 0x04034b50) return -1;
            first = Math.min(first, local + shift);
            pos += 46 + Short.toUnsignedInt(b.getShort(pos + 28)) +
                    Short.toUnsignedInt(b.getShort(pos + 30)) + Short.toUnsignedInt(b.getShort(pos + 32));
        }
        return pos == end ? first : -1;
    }
}

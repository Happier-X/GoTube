package com.moontvplus.tv;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.net.Proxy;
import java.net.Socket;
import java.net.URI;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.security.cert.CertificateException;
import java.security.cert.X509Certificate;
import java.util.Locale;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.HashMap;
import java.util.Iterator;
import java.util.List;
import java.util.Map;
import javax.net.ssl.HttpsURLConnection;
import javax.net.ssl.SSLContext;
import javax.net.ssl.SSLSocket;
import javax.net.ssl.TrustManager;
import javax.net.ssl.X509TrustManager;

/** No browser callbacks, redirect handling or global TLS configuration. */
final class CompanionClient {
    static final class Rejected extends IOException {}
    static final int MAX_BYTES = 2 * 1024 * 1024;
    final String endpoint;
    final String pin;
    private final String token;
    private volatile HttpsURLConnection active;

    CompanionClient(String address, String pin, String token) {
        this.endpoint = address(address);
        this.pin = pin;
        this.token = token;
    }

    static String address(String raw) {
        String host = raw.trim().replaceFirst("^https://", "");
        if (!host.matches("[0-9.]+(:[0-9]{1,5})?")) throw new IllegalArgumentException();
        String[] parts = host.split(":");
        String[] octets = parts[0].split("\\.", -1);
        if (octets.length != 4) throw new IllegalArgumentException();
        for (String octet : octets) {
            if (!octet.matches("0|[1-9][0-9]{0,2}") || Integer.parseInt(octet) > 255)
                throw new IllegalArgumentException();
        }
        int a = Integer.parseInt(octets[0]), b = Integer.parseInt(octets[1]);
        if (!(a == 10 || (a == 172 && b >= 16 && b <= 31) || (a == 192 && b == 168)))
            throw new IllegalArgumentException();
        int port = parts.length == 1 ? 9979 : Integer.parseInt(parts[1]);
        if (port < 1 || port > 65535) throw new IllegalArgumentException();
        return parts[0] + ":" + port;
    }

    static boolean videoAddress(String value) {
        try {
            URI u = URI.create(value);
            String host = u.getHost();
            return value.length() <= 8192 && "https".equalsIgnoreCase(u.getScheme())
                    && u.getUserInfo() == null && u.getFragment() == null
                    && !value.matches(".*@[a-zA-Z][a-zA-Z0-9_-]*=.*")
                    && host != null && host.matches("(?i)[a-z0-9.-]+\\.[a-z]{2,}")
                    && !host.toLowerCase(Locale.ROOT).endsWith(".local")
                    && !host.toLowerCase(Locale.ROOT).endsWith(".localhost")
                    && (u.getPort() == -1 || u.getPort() == 443);
        } catch (IllegalArgumentException e) { return false; }
    }

    static boolean publicAddress(InetAddress address) {
        if (address.isLoopbackAddress() || address.isLinkLocalAddress() || address.isSiteLocalAddress()
                || address.isAnyLocalAddress() || address.isMulticastAddress()) return false;
        byte[] bytes = address.getAddress();
        if (bytes.length == 16) return (bytes[0] & 0xe0) == 0x20
                && !(bytes[0] == 0x20 && bytes[1] == 2) // 6to4
                && !(bytes[0] == 0x20 && bytes[1] == 1 && bytes[2] == 0 && bytes[3] == 0); // Teredo
        int first = bytes[0] & 255, second = bytes[1] & 255;
        return first > 0 && first < 224 && !(first == 100 && second >= 64 && second <= 127)
                && !(first == 198 && (second == 18 || second == 19));
    }

    static Map<String, String> mediaHeaders(JSONObject row) {
        Map<String, String> out = new HashMap<>();
        if (!row.has("headers")) return out;
        JSONObject headers = row.optJSONObject("headers");
        if (headers == null) return null;
        for (Iterator<String> keys = headers.keys(); keys.hasNext();) {
            String key = keys.next();
            Object raw = headers.opt(key);
            if (!(raw instanceof String)) return null;
            String value = (String) raw;
            if (value.isEmpty() || value.length() > 1024 || !value.equals(value.trim())
                    || !value.matches("[\\x20-\\x7e]+")) return null;
            if (key.equalsIgnoreCase("Referer")) {
                if (!videoAddress(value) || value.contains("?") || value.contains("@")) return null;
                key = "Referer";
            } else if (key.equalsIgnoreCase("User-Agent")) key = "User-Agent";
            else return null;
            if (out.put(key, value) != null) return null;
        }
        return out;
    }

    static List<JSONObject> streams(JSONObject result, String preferred) {
        JSONArray values = result.optJSONArray("streams");
        List<JSONObject> choices = new ArrayList<>();
        HashSet<String> seen = new HashSet<>();
        int preferredIndex = -1;
        for (int i = 0; i < (values == null ? 1 : values.length()) && choices.size() < 8; i++) {
            JSONObject row = values == null ? result : values.optJSONObject(i);
            if (row == null || !videoAddress(row.optString("url")) || mediaHeaders(row) == null
                    || !seen.add(row.optString("url"))) continue;
            if (!preferred.isEmpty() && preferred.equals(row.optString("name"))) {
                preferredIndex = preferredIndex == -1 ? choices.size() : -2;
            }
            choices.add(row);
        }
        if (preferredIndex > 0) choices.add(0, choices.remove(preferredIndex));
        return choices;
    }

    static List<JSONObject> subtitles(JSONObject result) {
        JSONArray rows = result.optJSONArray("subtitles");
        List<JSONObject> tracks = new ArrayList<>();
        HashSet<String> seen = new HashSet<>();
        for (int i = 0; rows != null && i < rows.length() && tracks.size() < 8; i++) {
            JSONObject row = rows.optJSONObject(i);
            if (row == null || !videoAddress(row.optString("url")) || row.has("headers")
                    || !row.optString("format").matches("srt|vtt|webvtt|ssa|ass")
                    || !seen.add(row.optString("url"))) continue;
            tracks.add(row);
        }
        return tracks;
    }

    private static String fingerprint(X509Certificate cert) throws CertificateException {
        try {
            byte[] hash = MessageDigest.getInstance("SHA-256").digest(cert.getEncoded());
            StringBuilder hex = new StringBuilder();
            for (byte b : hash) hex.append(String.format(Locale.ROOT, "%02X", b & 255));
            return hex.toString();
        } catch (Exception e) { throw new CertificateException(e); }
    }

    static String displayFingerprint(String pin) {
        return pin.replaceAll("(.{8})(?!$)", "$1 ");
    }

    static final class Identity implements X509TrustManager {
        final String expected;
        String seen;
        Identity(String expected) { this.expected = expected; }
        public X509Certificate[] getAcceptedIssuers() { return new X509Certificate[0]; }
        public void checkClientTrusted(X509Certificate[] chain, String type) throws CertificateException {
            throw new CertificateException();
        }
        public void checkServerTrusted(X509Certificate[] chain, String type) throws CertificateException {
            if (chain == null || chain.length == 0) throw new CertificateException();
            chain[0].checkValidity();
            String actual = fingerprint(chain[0]);
            seen = actual;
            if (!actual.equals(expected)) throw new CertificateException();
        }
        SSLContext context() throws Exception {
            SSLContext tls = SSLContext.getInstance("TLS");
            tls.init(null, new TrustManager[]{this}, null);
            return tls;
        }
    }

    // The server returns a path only. Never take the relay host from a plugin.
    String relayAddress(JSONObject stream) {
        String path = stream.optString("relay");
        if (token == null || token.isEmpty() || !path.matches("/v1/media/[A-Z2-7]{26}/stream([.]m3u8)?")) return null;
        return "https://" + endpoint + path;
    }

    String relayAuthorization(String prefix, String url) throws IOException {
        if (!prefix.startsWith("https://" + endpoint + "/v1/media/") || !url.startsWith(prefix)
                || !url.substring(prefix.length()).matches("[A-Za-z0-9_.-]{1,12000}")
                || token == null || token.isEmpty()) throw new IOException("Invalid relay route");
        return "Bearer " + token;
    }

    // First use only reads the peer certificate. Deliberately fail the TLS handshake.
    static String probe(String address) throws Exception {
        URL target = new URL("https://" + address(address));
        Identity probe = new Identity(null);
        try (Socket raw = new Socket(Proxy.NO_PROXY)) {
            raw.connect(new InetSocketAddress(target.getHost(), target.getPort()), 5000);
            raw.setSoTimeout(5000);
            try (SSLSocket socket = (SSLSocket) probe.context().getSocketFactory().createSocket(
                    raw, target.getHost(), target.getPort(), true)) {
                socket.startHandshake();
            } catch (IOException ignored) {
                if (probe.seen != null) return probe.seen;
            }
        }
        throw new IOException();
    }

    void cancel() {
        HttpsURLConnection conn = active;
        if (conn != null) conn.disconnect();
    }

    JSONObject post(String operation, JSONObject payload) throws Exception {
        boolean pairing = operation.equals("pair");
        if (pin == null || !pin.matches("[A-F0-9]{64}") || !operation.matches("[a-z]+")
                || (!pairing && (token == null || token.isEmpty()))) throw new IOException();
        URL url = new URL("https://" + endpoint + "/v1/" + operation);
        HttpsURLConnection conn = (HttpsURLConnection) url.openConnection(Proxy.NO_PROXY);
        active = conn;
        try {
            conn.setSSLSocketFactory(new Identity(pin).context().getSocketFactory());
            conn.setHostnameVerifier((host, session) -> {
                try {
                    return url.getHost().equals(host) &&
                            pin.equals(fingerprint((X509Certificate) session.getPeerCertificates()[0]));
                } catch (Exception e) { return false; }
            });
            conn.setConnectTimeout(6500);
            conn.setReadTimeout(operation.matches("play|search|detail|elsewhere") ? 95000 : 12000);
            conn.setInstanceFollowRedirects(false);
            conn.setUseCaches(false);
            conn.setRequestMethod("POST");
            conn.setRequestProperty("Content-Type", "application/json");
            if (!pairing) conn.setRequestProperty("Authorization", "Bearer " + token);
            conn.setDoOutput(true);
            byte[] body = payload.toString().getBytes(StandardCharsets.UTF_8);
            conn.setFixedLengthStreamingMode(body.length);
            try (OutputStream out = conn.getOutputStream()) { out.write(body); }
            int status = conn.getResponseCode();
            if (status == 401 || status == 403) throw new Rejected();
            if (status == 422 && operation.matches("play|elsewhere")) return new JSONObject();
            if (status < 200 || status >= 300) throw new IOException();
            try (InputStream in = conn.getInputStream()) {
                ByteArrayOutputStream out = new ByteArrayOutputStream();
                byte[] buf = new byte[8192];
                int count;
                while ((count = in.read(buf)) != -1) {
                    if (count + out.size() > MAX_BYTES) throw new IOException();
                    out.write(buf, 0, count);
                }
                return new JSONObject(out.toString("UTF-8"));
            }
        } finally {
            active = null;
            conn.disconnect();
        }
    }
}

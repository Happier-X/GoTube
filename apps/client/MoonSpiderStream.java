package dev.mygo;

import java.io.*;
import java.net.*;
import java.nio.charset.StandardCharsets;
import java.util.*;
import java.util.concurrent.*;
import java.util.regex.*;

// Based on MyDouyin SpiderProxy (Apache-2.0, internal/mytv/NOTICE).
// One URL per isolated binding. The HTTP client cannot select a provider,
// change query parameters or send credentials across the process boundary.
final class MoonSpiderStream implements Closeable {
    interface Source { InputStream open(String range) throws Exception; }
    private static final Deque<MoonSpiderStream> live = new ArrayDeque<>();
    private static final ScheduledThreadPoolExecutor timer = new ScheduledThreadPoolExecutor(1, r -> {
        Thread t = new Thread(r, "SpiderExpiry");
        t.setDaemon(true);
        return t;
    });
    static { timer.setRemoveOnCancelPolicy(true); }
    private final ServerSocket server;
    private final Source source;
    private final Runnable release;
    private final String path = "/" + UUID.randomUUID() + "/media.mp4";
    private final Set<Socket> clients = ConcurrentHashMap.newKeySet();
    private final Set<InputStream> pipes = ConcurrentHashMap.newKeySet();
    private volatile long activity = System.nanoTime();
    private final long start = activity;
    private ScheduledFuture<?> expiry;

    MoonSpiderStream(Source source, Runnable release) throws IOException {
        this.source = source;
        this.release = release;
        server = new ServerSocket(0, 4, InetAddress.getByAddress(new byte[]{127,0,0,1}));
    }

    private String url() { return "http://127.0.0.1:" + server.getLocalPort() + path; }

    static boolean active(String url, boolean revoke) {
        synchronized (live) {
            for (MoonSpiderStream stream : live) {
                if (stream.url().equals(url)) {
                    if (revoke) stream.close();
                    return !revoke;
                }
            }
            return false;
        }
    }

    String start() {
        synchronized (live) {
            while (live.size() >= 2) live.getFirst().close();
            live.addLast(this);
            expiry = timer.scheduleAtFixedRate(() -> {
                long now = System.nanoTime();
                if (now - activity > TimeUnit.SECONDS.toNanos(120) ||
                    now - start > TimeUnit.HOURS.toNanos(4)) close();
            }, 10, 10, TimeUnit.SECONDS);
        }
        Thread accept = new Thread(() -> {
            try {
                while (!server.isClosed()) {
                    Socket client = server.accept();
                    if (clients.size() >= 2) { client.close(); continue; }
                    clients.add(client);
                    if (server.isClosed()) { client.close(); break; }
                    new Thread(() -> {
                        try (Socket s = client) { answer(s); }
                        catch (Exception ignored) { }
                        finally { clients.remove(client); }
                    }, "SpiderMedia").start();
                }
            } catch (IOException ignored) { }
            finally { close(); }
        }, "SpiderListener");
        accept.setDaemon(true);
        accept.start();
        return url();
    }

    private static void stop(Closeable c) {
        try { c.close(); } catch (IOException ignored) { }
    }

    public void close() {
        synchronized (live) {
            if (!live.remove(this)) return;
            expiry.cancel(false);
            stop(server);
            clients.forEach(MoonSpiderStream::stop);
            pipes.forEach(MoonSpiderStream::stop);
            release.run();
        }
    }

    // Isolated side. Never buffer a whole InputStream or send media via Binder.
    static void write(Object[] response, OutputStream output) throws IOException {
        if (response == null || response.length < 3) throw new IOException();
        Object body = response[2];
        byte[] bytes = body instanceof byte[] ? (byte[])body :
                body instanceof String ? ((String)body).getBytes(StandardCharsets.UTF_8) : null;
        try (InputStream in = bytes != null ? new ByteArrayInputStream(bytes) :
                body instanceof InputStream ? (InputStream)body : null) {
            DataOutputStream out = new DataOutputStream(output);
            int status = ((Number)response[0]).intValue();
            if (in == null && status != 416) throw new IOException();
            String length = "", range = "";
            if (response.length > 3 && response[3] instanceof Map) {
                for (Map.Entry<?,?> e : ((Map<?,?>)response[3]).entrySet()) {
                    if ("Content-Length".equalsIgnoreCase(String.valueOf(e.getKey()))) length = String.valueOf(e.getValue());
                    if ("Content-Range".equalsIgnoreCase(String.valueOf(e.getKey()))) range = String.valueOf(e.getValue());
                }
            }
            out.writeInt(status);
            out.writeUTF(String.valueOf(response[1]));
            out.writeUTF(bytes == null ? length : Integer.toString(bytes.length));
            out.writeUTF(range);
            if (status == 416) return;
            byte[] buf = new byte[32768];
            for (int n; (n = in.read(buf)) > 0;) out.write(buf, 0, n);
        }
    }

    private static final Pattern RANGE = Pattern.compile("bytes=([0-9]{0,18})-([0-9]{0,18})");
    private static final Pattern PART = Pattern.compile("bytes ([0-9]{1,18})-([0-9]{1,18})/([0-9]{1,18}|\\*)");

    private void answer(Socket s) throws Exception {
        s.setSoTimeout(5000);
        InputStream input = new BufferedInputStream(s.getInputStream());
        StringBuilder head = new StringBuilder();
        while (head.length() < 8192) {
            int b = input.read();
            if (b < 0) return;
            head.append((char)b);
            if (b == 10 && head.toString().endsWith("\r\n\r\n")) break;
        }
        if (!head.toString().endsWith("\r\n\r\n")) return;
        String[] lines = head.toString().split("\r\n");
        boolean get = lines[0].startsWith("GET ");
        String request = (get ? "GET " : "HEAD ") + path + " HTTP/1.";
        OutputStream out = s.getOutputStream();
        if (!lines[0].equals(request+"0") && !lines[0].equals(request+"1")) {
            reply(out, 404, "", 0, "");
            return;
        }
        String range = "";
        for (String line : lines) {
            if (!line.regionMatches(true, 0, "range:", 0, 6)) continue;
            String value = line.substring(6).trim();
            Matcher m = RANGE.matcher(value);
            if (!range.isEmpty() || !m.matches() || value.equals("bytes=-") ||
                    m.group(1).isEmpty() && Long.parseLong(m.group(2)) == 0 ||
                    !m.group(1).isEmpty() && !m.group(2).isEmpty() &&
                            Long.parseLong(m.group(1)) > Long.parseLong(m.group(2))) {
                reply(out, 416, "", 0, "");
                return;
            }
            range = value;
        }
        try (InputStream pipe = source.open(range)) {
            pipes.add(pipe);
            try {
                if (!server.isClosed()) serve(new DataInputStream(pipe), out, range, get);
            } finally { pipes.remove(pipe); }
        }
    }

    private static void reply(OutputStream out, int status, String type, long length, String part) throws IOException {
        String headers = "HTTP/1.1 " + status + (status == 206 ? " Partial Content" : status == 200 ? " OK" : " Error")
                + "\r\nConnection: close\r\nCache-Control: no-store\r\nX-Content-Type-Options: nosniff\r\n"
                + (type.isEmpty() ? "" : "Content-Type: " + type + "\r\n")
                + (length < 0 ? "" : "Content-Length: " + length + "\r\n")
                + (part.isEmpty() ? "" : "Content-Range: " + part + "\r\n")
                + "Accept-Ranges: bytes\r\n\r\n";
        out.write(headers.getBytes(StandardCharsets.US_ASCII));
    }

    // Validate again in the host. Even the metadata frame is untrusted.
    private void serve(DataInputStream in, OutputStream out, String range, boolean get) throws IOException {
        int status = in.readInt();
        String type = in.readUTF().split(";", 2)[0].trim().toLowerCase(Locale.ROOT);
        String size = in.readUTF(), part = in.readUTF();
        if (status == 416) {
            reply(out, 416, "", 0, part.matches("bytes \\*/[0-9]{1,18}") ? part : "");
            return;
        }
        if (!type.matches("(video|audio)/[a-z0-9.+_-]{1,64}|application/octet-stream")) type = "application/octet-stream";
        long length = size.matches("[0-9]{1,18}") ? Long.parseLong(size) : -1;
        Matcher r = RANGE.matcher(range);
        boolean requested = r.matches();
        long first = requested && !r.group(1).isEmpty() ? Long.parseLong(r.group(1)) : -1;
        long last = requested && !r.group(2).isEmpty() ? Long.parseLong(r.group(2)) : -1;
        long skip = 0;
        if (status == 206 && requested) {
            Matcher p = PART.matcher(part);
            if (!p.matches()) throw new IOException();
            long a = Long.parseLong(p.group(1)), b = Long.parseLong(p.group(2));
            long total = p.group(3).equals("*") ? -1 : Long.parseLong(p.group(3));
            if (a > b || total >= 0 && b >= total || length >= 0 && length != b-a+1 ||
                    (first < 0 ? total < 0 || a != Math.max(0,total-last) || b != total-1 :
                    first != a || last >= 0 && b > last)) throw new IOException();
            length = b-a+1;
        } else if (status == 200 && part.isEmpty()) {
            if (requested && length >= 0) {
                long total = length;
                skip = first < 0 ? Math.max(0,total-last) : first;
                long end = first < 0 || last < 0 ? total-1 : Math.min(last,total-1);
                if (skip > end) { reply(out,416,"",0,"bytes */"+total); return; }
                status = 206;
                part = "bytes " + skip + "-" + end + "/" + total;
                length = end-skip+1;
            }
        } else throw new IOException();
        reply(out, status, type, length, part);
        activity = System.nanoTime();
        if (!get) return;
        byte[] buf = new byte[32768];
        while (skip > 0) {
            int n = in.read(buf,0,(int)Math.min(skip,buf.length));
            if (n < 0) throw new EOFException();
            skip -= n;
        }
        while (length != 0) {
            int n = in.read(buf,0,length < 0 ? buf.length : (int)Math.min(length,buf.length));
            if (n < 0) return;
            out.write(buf,0,n);
            activity = System.nanoTime();
            if (length > 0) length -= n;
        }
    }
}

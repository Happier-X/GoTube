package dev.mygo;

import android.app.Service;
import android.content.ComponentName;
import android.content.Context;
import android.content.Intent;
import android.content.ServiceConnection;
import android.os.Binder;
import android.os.Build;
import android.os.IBinder;
import android.os.Parcel;
import android.os.ParcelFileDescriptor;
import android.os.Process;

import com.github.catvod.crawler.Spider;
import dalvik.system.InMemoryDexClassLoader;
import org.json.JSONArray;
import org.json.JSONObject;

import java.io.*;
import java.net.*;
import java.nio.ByteBuffer;
import java.security.MessageDigest;
import java.security.cert.Certificate;
import java.util.*;
import java.util.concurrent.*;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.function.BiConsumer;
import java.util.zip.ZipEntry;
import java.util.zip.ZipInputStream;
import javax.net.ssl.HttpsURLConnection;
import okhttp3.OkHttpClient;
import okhttp3.Request;
import okhttp3.Response;

/**
 * One Android isolated UID per operation. Only open a verified read-only file
 * in the child. No site client, account, WebView, cookies or filesystem API is
 * delegated. A provider can ask for a bounded GET to an exact approved host.
 */
abstract class SpiderServiceBase extends Service {
    // Do not include messages, URLs or rule parameters in logs.
    private static void report(String stage, Throwable error) {
        android.util.Log.w("GoTubeSpider", stage + ": " + error.getClass().getSimpleName());
    }
    private static final int RUN = IBinder.FIRST_CALL_TRANSACTION, GET = RUN + 1, DONE = RUN + 2;

    /** Loopback endpoint port reported to plugins via com.github.catvod.Proxy. */
    private static volatile int loopbackPort = -1;
    private static synchronized int loopbackProxyPort() {
        if (loopbackPort > 0) return loopbackPort;
        try {
            final java.net.ServerSocket server = new java.net.ServerSocket(0, 64, java.net.InetAddress.getByName("127.0.0.1"));
            loopbackPort = server.getLocalPort();
            Thread acceptor = new Thread(() -> {
                while (!server.isClosed()) {
                    try (java.net.Socket s = server.accept()) {
                        s.setSoTimeout(2000);
                        java.io.OutputStream out = s.getOutputStream();
                        out.write("HTTP/1.1 404 Not Found\r\nContent-Length: 0\r\nConnection: close\r\n\r\n".getBytes(java.nio.charset.StandardCharsets.ISO_8859_1));
                        out.flush();
                    } catch (Exception ignored) { if (server.isClosed()) break; }
                }
            }, "spider-loopback");
            acceptor.setDaemon(true);
            acceptor.start();
            return loopbackPort;
        } catch (Exception e) {
            return -1;
        }
    }

    private static boolean hostSharedClass(String name) {
        if (name.startsWith("java.") || name.startsWith("javax.") || name.startsWith("android.") || name.startsWith("androidx.")
                || name.startsWith("dalvik.") || name.startsWith("org.json.") || name.startsWith("org.w3c.")
                || name.startsWith("org.xml.") || name.startsWith("org.xmlpull.")) return true;
        return name.equals("com.github.catvod.crawler.Spider")
                || name.equals("com.github.catvod.crawler.SpiderDebug")
                || name.equals("com.github.catvod.Proxy")
                || name.equals("com.github.catvod.spider.Init")
                || name.equals("com.github.catvod.spider.Proxy");
    }

    /** Child-first for plugin classes so bundled OkHttp/Kotlin versions win over the host. */
    private static final class ProviderClassLoader extends dalvik.system.DexClassLoader {
        ProviderClassLoader(String path, String optDir, ClassLoader parent) {
            super(path, optDir, null, parent);
        }
        @Override public Class<?> loadClass(String name, boolean resolve) throws ClassNotFoundException {
            if (hostSharedClass(name)) return super.loadClass(name, resolve);
            synchronized (this) {
                Class<?> loaded = findLoadedClass(name);
                if (loaded == null) {
                    try { loaded = findClass(name); } catch (ClassNotFoundException ignored) { }
                }
                if (loaded == null) loaded = super.loadClass(name, false);
                if (resolve) resolveClass(loaded);
                return loaded;
            }
        }
    }
    private static final int JAR_LIMIT = 8 << 20, RESPONSE_LIMIT = 192 << 10;
    private static final AtomicInteger serial = new AtomicInteger();
    private static final ThreadPoolExecutor workers = new ThreadPoolExecutor(2, 2, 30, TimeUnit.SECONDS,
            new ArrayBlockingQueue<>(4), new ThreadPoolExecutor.AbortPolicy());
    private static long nextSample;

    static int backgroundLimit(int cpus, long ramMiB, boolean constrained) {
        if (constrained || cpus <= 2 || ramMiB < 3072) return 1;
        return cpus >= 6 && ramMiB >= 6144 ? 3 : 2;
    }

    static synchronized int tuneWorkers(Context ctx) {
        long now = android.os.SystemClock.elapsedRealtime();
        if (now < nextSample) return workers.getCorePoolSize();
        nextSample = now + 3000;
        android.app.ActivityManager am = ctx.getSystemService(android.app.ActivityManager.class);
        android.os.PowerManager pm = ctx.getSystemService(android.os.PowerManager.class);
        if (am == null || pm == null) return workers.getCorePoolSize();
        android.app.ActivityManager.MemoryInfo memory = new android.app.ActivityManager.MemoryInfo();
        am.getMemoryInfo(memory);
        boolean constrained = am.isLowRamDevice() || memory.lowMemory || pm.isPowerSaveMode()
            || (Build.VERSION.SDK_INT >= 29 && pm.getCurrentThermalStatus() >= android.os.PowerManager.THERMAL_STATUS_MODERATE);
        int limit = backgroundLimit(Runtime.getRuntime().availableProcessors(), memory.totalMem >> 20, constrained);
        if (limit > workers.getMaximumPoolSize()) workers.setMaximumPoolSize(limit);
        if (limit != workers.getCorePoolSize()) workers.setCorePoolSize(limit);
        if (limit != workers.getMaximumPoolSize()) workers.setMaximumPoolSize(limit);
        return limit;
    }
    static int workerLimit() { return workers.getCorePoolSize(); }
    // A cold search can remain in native code after the caller has cancelled it.
    // Keep a separate bounded worker for the selected video's detail and play.
    private static final ExecutorService playback = new ThreadPoolExecutor(0, 1, 30, TimeUnit.SECONDS,
            new ArrayBlockingQueue<>(2), new ThreadPoolExecutor.AbortPolicy());
    private static final ExecutorService connections = Executors.newFixedThreadPool(2);
    private static final class Failure extends IOException {
        final String stage;
        Failure(String stage) { this.stage = stage; }
    }

    private static byte[] read(InputStream in, int cap) throws IOException {
        ByteArrayOutputStream data = new ByteArrayOutputStream();
        byte[] buf = new byte[8192];
        for (int n; (n = in.read(buf)) != -1; ) {
            if (data.size() + n > cap) throw new IOException();
            data.write(buf, 0, n);
        }
        return data.toByteArray();
    }

    private static boolean external(InetAddress ip) {
        if (ip.isSiteLocalAddress() || ip.isLoopbackAddress() || ip.isLinkLocalAddress() ||
                ip.isAnyLocalAddress() || ip.isMulticastAddress()) return false;
        byte[] b = ip.getAddress();
        int a = b[0] & 255, c = b[1] & 255;
        if (b.length == 16) return (a & 224) == 32 && !(a == 32 && c == 2);
        return a != 0 && a < 224 && !(a == 100 && c >= 64 && c <= 127)
                && !(a == 198 && (c == 18 || c == 19)) && !(a == 192 && c == 0);
    }

    // Lazy initialization keeps the HTTP stack out of the isolated process.
    private static final class Network {
        static final OkHttpClient client = new OkHttpClient.Builder()
            .proxy(Proxy.NO_PROXY).followRedirects(false).followSslRedirects(false)
            .retryOnConnectionFailure(false).callTimeout(4, TimeUnit.SECONDS)
            .dns(host -> {
                List<InetAddress> ips = Arrays.asList(InetAddress.getAllByName(host));
                for (InetAddress ip : ips) if (!external(ip)) throw new UnknownHostException();
                return ips;
            }).build();
        static byte[] get(String raw, Set<String> allowed, int limit) throws IOException {
            if (raw == null || raw.length() > 8192) throw new IOException();
            Request req = new Request.Builder().url(raw).get().build();
            okhttp3.HttpUrl url = req.url();
            if (!url.isHttps() || url.port() != 443 || !url.username().isEmpty() ||
                    !url.password().isEmpty() || !allowed.contains(url.host())) throw new Failure("denied");
            okhttp3.Call call = client.newCall(req);
            if (limit != RESPONSE_LIMIT) call.timeout().timeout(18, TimeUnit.SECONDS);
            try (Response res = call.execute()) {
                if (res.code() != 200 || res.body() == null) throw new IOException();
                return read(res.body().byteStream(), limit);
            }
        }
    }

    // Coalesce requests by approved digest or by site, engine and artifact URL.
    private static final ConcurrentHashMap<String, CompletableFuture<File>> downloads = new ConcurrentHashMap<>();
    private static File artifact(Context ctx, JSONObject args) throws Exception {
        JSONObject plugin = args.getJSONObject("plugin");
        String key = plugin.getString("sha256");
        String site = args.optString("pinSite", "");
        args.remove("pinSite");
        boolean local = plugin.optBoolean("devicePin");
        if (local) {
            if (!key.isEmpty() || !site.startsWith("https://")) throw new Failure("digest");
            key = "local-" + digest((site + "\n" + plugin.optString("engine", "") + "\n"
                + plugin.getString("jar")).getBytes(java.nio.charset.StandardCharsets.UTF_8));
        } else if (!key.matches("[a-f0-9]{64}")) throw new Failure("digest");
        CompletableFuture<File> task = new CompletableFuture<>();
        CompletableFuture<File> active = downloads.putIfAbsent(key, task);
        if (active != null) {
            File file = active.get();
            if (local) plugin.put("sha256", file.getName());
            return file;
        }
        try {
            File file = loadArtifact(ctx, plugin, local ? key : null);
            if (local) plugin.put("sha256", file.getName());
            task.complete(file);
            return file;
        } catch (Exception e) {
            task.completeExceptionally(e);
            throw e;
        } finally {
            downloads.remove(key, task);
        }
    }

    private static File loadArtifact(Context ctx, JSONObject plugin, String localKey) throws Exception {
        String pin = plugin.getString("sha256");
        int limit = artifactLimit(plugin);
        // Local trust survives cache eviction. Never replace an established digest.
        android.content.SharedPreferences pins = ctx.getSharedPreferences("tvbox-device-pins", Context.MODE_PRIVATE);
        if (localKey != null) pin = pins.getString(localKey, null);
        if (pin != null && !pin.matches("[a-f0-9]{64}")) throw new Failure("digest");
        File folder = new File(ctx.getCacheDir(), "tvbox-pins");
        if (!folder.isDirectory() && !folder.mkdirs() && !folder.isDirectory()) throw new IOException();
        File file = pin == null ? null : new File(folder, pin);
        if (file != null && file.isFile()) {
            try (InputStream in = new FileInputStream(file)) {
                if (matches(read(in, limit), pin)) {
                    file.setLastModified(System.currentTimeMillis());
                    return file;
                }
            }
            if (!file.delete()) throw new IOException();
        }
        String url = plugin.getString("jar");
        URI uri = new URI(url);
        if (uri.getQuery() != null || uri.getUserInfo() != null || uri.getFragment() != null) throw new IOException();
        byte[] data = Network.get(url, Collections.singleton(uri.getHost()), limit);
        if (pin == null) {
            if (data.length < 4) throw new Failure("download");
            if (limit == JAR_LIMIT) {
                if (data[0] != 'P' || data[1] != 'K' || data[2] != 3 || data[3] != 4)
                    throw new Failure("archive");
            } else {
                String start = new String(data, java.nio.charset.StandardCharsets.UTF_8).trim();
                if (start.isEmpty() || start.startsWith("<") || start.indexOf(0) >= 0)
                    throw new Failure("script");
            }
            pin = digest(data);
            if (!pins.edit().putString(localKey, pin).commit()) throw new IOException();
            file = new File(folder, pin);
        }
        if (!matches(data, pin)) throw new Failure("digest");
        return store(folder, file, data);
    }
    // Keep a large background scan from evicting the last few playback plugins.
    // These are soft priorities only: both the byte and file limits still apply.
    private static final LinkedHashMap<String,Long> played = new LinkedHashMap<>();
    static synchronized void markPlayed(File file, long now) {
        String key = file.getName();
        played.remove(key);
        played.put(key, now);
        if (played.size() > 4) played.remove(played.keySet().iterator().next());
    }

    static synchronized void evictionOrder(File[] files, long now) {
        played.values().removeIf(time -> now - time >= 30 * 60_000L);
        Arrays.sort(files, Comparator.comparing((File f) -> played.containsKey(f.getName()))
            .thenComparingLong(File::lastModified));
    }

    private static synchronized File store(File folder, File file, byte[] data) throws Exception {
        if (file.isFile()) {
            try (InputStream in = new FileInputStream(file)) {
                if (matches(read(in, data.length), file.getName())) return file;
            }
            if (!file.delete()) throw new IOException();
        }
        File[] cached = folder.listFiles();
        if (cached != null) {
            long budget = Math.max(JAR_LIMIT, Math.min(96L << 20, folder.getUsableSpace() / 64));
            long used = data.length;
            for (File entry : cached) used += entry.length();
            if (used > budget || cached.length >= 256) {
                evictionOrder(cached, android.os.SystemClock.elapsedRealtime());
                int count = cached.length;
                for (File entry : cached) {
                    if (used <= budget && count < 256) break;
                    long size = entry.length();
                    if (entry.delete()) { used -= size; count--; }
                }
            }
        }
        try (FileOutputStream out = new FileOutputStream(file)) {
            if (!file.setReadOnly()) throw new IOException();
            out.write(data);
        }
        return file;
    }

    private static boolean matches(byte[] data, String pin) throws Exception {
        return pin.equals(digest(data));
    }

    private static String digest(byte[] data) throws Exception {
        byte[] digest = MessageDigest.getInstance("SHA-256").digest(data);
        StringBuilder hex = new StringBuilder(64);
        for (byte b : digest) hex.append(String.format(Locale.ROOT, "%02x", b & 255));
        return hex.toString();
    }

    @androidx.annotation.Keep
    public static void run(Context app, JSONObject args, BiConsumer<String, String> reply) {
        if (Build.VERSION.SDK_INT < 29) { reply.accept(null, "android"); return; }
        long queued = android.os.SystemClock.elapsedRealtime();
        try {
            String op = args.optString("op");
            boolean selected = args.optBoolean("foreground", true) && ("detail".equals(op) || "play".equals(op));
            if (!selected) tuneWorkers(app);
            ExecutorService executor = selected ? playback : workers;
            long end = queued + Math.min(22000, Math.max(0, args.optLong("budget", 10000)));
            executor.execute(() -> {
                String result = null, stage = "busy";
                try {
                    long started = android.os.SystemClock.elapsedRealtime();
                    if (started - queued < 4000 && started + 300 < end) {
                        stage = "download";
                        if ("warm".equals(op) && args.getJSONObject("plugin").optBoolean("devicePin"))
                            throw new Failure("digest");
                        File jar = artifact(app, args);
                        if ("warm".equals(op)) {
                            reply.accept("ready", "");
                            return;
                        }
                        // Keep a verified download for the next search, but never
                        // start a late provider call after its caller gave up.
                        stage = "loading";
                        long now = android.os.SystemClock.elapsedRealtime();
                        if (now + 300 < end) {
                            stage = "process";
                            result = invoke(app, args, jar, Math.min(end, now + 5500));
                            if (selected && "play".equals(op) && result != null)
                                markPlayed(jar, android.os.SystemClock.elapsedRealtime());
                        }
                    }
                } catch (Exception failure) {
                    Throwable cause = failure instanceof ExecutionException ? failure.getCause() : failure;
                    if (cause instanceof Failure) stage = ((Failure) cause).stage;
                    else if (cause instanceof TimeoutException) stage = "timeout";
                    report(stage, failure);
                }
                reply.accept(result, result == null ? stage : "");
            });
        } catch (RejectedExecutionException busy) { reply.accept(null, "busy"); }
    }

    private static String invoke(Context ctx, JSONObject args, File file, long end) throws Exception {
        JSONObject plugin = args.getJSONObject("plugin");
        Set<String> allowed = new HashSet<>();
        JSONArray hosts = plugin.getJSONArray("hosts");
        if (hosts.length() > 12) throw new IOException();
        for (int i = 0; i < hosts.length(); i++) allowed.add(hosts.getString(i));
        CompletableFuture<String> result = new CompletableFuture<>();
        AtomicInteger remaining = new AtomicInteger(5);
        AtomicBoolean deniedRequest = new AtomicBoolean();
        IBinder callback = new Binder() {
            @Override protected boolean onTransact(int code, Parcel in, Parcel out, int flags) {
                if (result.isDone() || android.os.SystemClock.elapsedRealtime() >= end) return false;
                if (code == DONE) {
                    String raw = in.readString();
                    if (raw != null && !raw.isEmpty() && raw.length() <= RESPONSE_LIMIT) result.complete(raw);
                    else {
                        String stage = in.readString();
                        if (!Arrays.asList("archive","class","init","library","script","timeout","call","reply").contains(stage)) stage = "reply";
                        result.completeExceptionally(new Failure(deniedRequest.get() ? "denied" : stage));
                    }
                    return true;
                }
                if (code != GET || out == null || remaining.decrementAndGet() < 0) return false;
                try { out.writeByteArray(Network.get(in.readString(), allowed, RESPONSE_LIMIT)); }
                catch (Exception denied) {
                    if (denied instanceof Failure) deniedRequest.set(true);
                    out.writeByteArray(null);
                }
                return true;
            }
        };
        ServiceConnection conn = new ServiceConnection() {
            @Override public void onServiceConnected(ComponentName name, IBinder service) {
                if (result.isDone()) return;
                Parcel input = Parcel.obtain();
                try (ParcelFileDescriptor fd = ParcelFileDescriptor.open(file, ParcelFileDescriptor.MODE_READ_ONLY)) {
                    input.writeFileDescriptor(fd.getFileDescriptor());
                    input.writeString(args.toString());
                    input.writeStrongBinder(callback);
                    if (!service.transact(RUN, input, null, IBinder.FLAG_ONEWAY)) result.complete(null);
                } catch (Exception e) { report("bind", e); result.complete(null); }
                finally { input.recycle(); }
            }
            @Override public void onServiceDisconnected(ComponentName name) { result.complete(null); }
            @Override public void onBindingDied(ComponentName name) { result.complete(null); }
            @Override public void onNullBinding(ComponentName name) { result.complete(null); }
        };
        Intent intent = new Intent(ctx, MoonSpiderService.class);
        if (!ctx.bindIsolatedService(intent, Context.BIND_AUTO_CREATE,
                "task" + serial.incrementAndGet(), connections, conn)) return null;
        try {
            return result.get(Math.max(1, end - android.os.SystemClock.elapsedRealtime()), TimeUnit.MILLISECONDS);
        } finally {
            result.complete(null);
            ctx.unbindService(conn);
        }
    }

    // The following code only runs under the isolated UID.
    @Override public IBinder onBind(Intent intent) {
        AtomicBoolean used = new AtomicBoolean();
        return new Binder() {
            @Override protected boolean onTransact(int code, Parcel input, Parcel out, int flags) {
                if (code != RUN || !used.compareAndSet(false, true)) return false;
                ParcelFileDescriptor fd = input.readFileDescriptor();
                String args = input.readString();
                IBinder callback = input.readStrongBinder();
                String result = null, stage = "reply";
                try (InputStream in = new ParcelFileDescriptor.AutoCloseInputStream(fd)) {
                    JSONObject request = new JSONObject(args);
                    result = execute(read(in, artifactLimit(request.getJSONObject("plugin"))), request, callback);
                } catch (Throwable failure) {
                    if (failure instanceof Failure) stage = ((Failure)failure).stage;
                    else if (failure instanceof LinkageError) stage = "library";
                    else if (failure instanceof ReflectiveOperationException || failure instanceof ClassCastException) stage = "class";
                    else stage = "call";
                    report(stage, failure);
                }
                Parcel reply = Parcel.obtain();
                try {
                    reply.writeString(result != null && result.length() <= RESPONSE_LIMIT ? result : null);
                    reply.writeString(stage);
                    callback.transact(DONE, reply, null, IBinder.FLAG_ONEWAY);
                } catch (Exception ignored) { }
                finally { reply.recycle(); }
                return true;
            }
        };
    }

    private static int artifactLimit(JSONObject plugin) {
        return plugin.optString("engine", "").isEmpty() ? JAR_LIMIT : MoonScriptEngine.LIMIT;
    }

    private String execute(byte[] jar, JSONObject args, IBinder callback) throws Exception {
        JSONObject plugin = args.getJSONObject("plugin");
        String name = plugin.getString("spider");
        if (!name.matches("[A-Za-z_][A-Za-z0-9_]{0,95}") ||
                !matches(jar, plugin.getString("sha256"))) throw new SecurityException();
        String engine = plugin.optString("engine", "");
        if (!engine.isEmpty()) {
            if (!engine.equals(name)) throw new Failure("script");
            try {
                return MoonScriptEngine.run(jar, args, raw -> {
                    BrokerConnection conn = new BrokerConnection(new URL(raw), callback);
                    try (InputStream stream = conn.getInputStream()) {
                        return new String(read(stream, RESPONSE_LIMIT), java.nio.charset.StandardCharsets.UTF_8);
                    }
                });
            } catch (MoonScriptEngine.Timeout timeout) { throw new Failure("timeout"); }
            catch (Exception error) { throw new Failure("script"); }
        }
        List<ByteBuffer> dex = new ArrayList<>();
        int left = 24 << 20, count = 0;
        Set<String> names = new HashSet<>();
        try (ZipInputStream zip = new ZipInputStream(new ByteArrayInputStream(jar))) {
            for (ZipEntry entry; (entry = zip.getNextEntry()) != null; ) {
                if (++count > 512) throw new IOException();
                byte[] content = read(zip, left);
                left -= content.length;
                String path = entry.getName();
                if (!names.add(path) || path.startsWith("/") || path.contains("../")) throw new IOException();
                if (!path.matches("classes[0-9]*[.]dex")) continue;
                if (content.length < 112 || content[0] != 'd' || content[1] != 'e' ||
                    content[2] != 'x' || content[3] != '\n') throw new IOException();
                if (path.equals("classes.dex")) dex.add(0, ByteBuffer.wrap(content));
                else dex.add(ByteBuffer.wrap(content));
            }
        } catch (IOException e) { throw new Failure("archive"); }
        if (!names.contains("classes.dex")) throw new Failure("archive");
        File dexDir = new File(getCodeCacheDir(), "tvbox-dex");
        if (!dexDir.isDirectory() && !dexDir.mkdirs() && !dexDir.isDirectory()) throw new Failure("archive");
        File cachedJar = new File(dexDir, digest(jar) + ".jar");
        if (!cachedJar.isFile() || cachedJar.length() != jar.length) {
            try (java.io.FileOutputStream fos = new java.io.FileOutputStream(cachedJar)) { fos.write(jar); }
        }
        ClassLoader loader = new ProviderClassLoader(cachedJar.getAbsolutePath(), dexDir.getAbsolutePath(), Spider.class.getClassLoader());
        Context context = getApplicationContext();
        // Host Init and Proxy must be live before any plugin class loads: constructors
        // and JNI bridges often read Init.context() or Proxy.getPort() immediately.
        com.github.catvod.spider.Init.init(context);
        int proxyPort = loopbackProxyPort();
        if (proxyPort > 0) com.github.catvod.Proxy.set(proxyPort);
        // Some JARs ship their own Init: warm it up too, but tolerate failures the way
        // TVBox and MyDouyin do instead of rejecting the whole provider.
        try {
            Class<?> boot = loader.loadClass("com.github.catvod.spider.Init");
            for (Class<?> type : new Class<?>[]{Context.class, android.app.Application.class}) {
                try {
                    java.lang.reflect.Method m = boot.getMethod("init", type);
                    if (!java.lang.reflect.Modifier.isStatic(m.getModifiers())) continue;
                    try { m.invoke(null, context); } catch (ReflectiveOperationException ignored) { }
                    break;
                } catch (NoSuchMethodException ignored) { }
            }
        } catch (ClassNotFoundException ignored) {
            // Host Init already supplies context() and get().
        }
        Spider spider;
        try {
            spider = loader.loadClass("com.github.catvod.spider." + name)
                    .asSubclass(Spider.class).getDeclaredConstructor().newInstance();
        } catch (LinkageError | ReflectiveOperationException failure) {
            report("init-construct", failure);
            throw new Failure("init");
        }
        try {
            spider.siteKey = plugin.optString("siteKey");
            try { spider.init(context, plugin.getString("ext")); }
            catch (Throwable failure) {
                report("init-ext", failure);
                throw new Failure("init");
            }
            String value = args.getString("value");
            switch (args.getString("op")) {
                case "search": return spider.searchContent(value, false, "1");
                case "detail": return spider.detailContent(Collections.singletonList(value));
                case "play": return spider.playerContent(args.getString("flag"), value, Collections.emptyList());
                default: throw new IOException();
            }
        } finally { spider.destroy(); }
    }

    private static final class BrokerConnection extends HttpsURLConnection {
        private final IBinder callback;
        private byte[] bytes;
        BrokerConnection(URL url, IBinder callback) { super(url); this.callback = callback; }
        @Override public void connect() throws IOException {
            if (connected) return;
            if (!"GET".equals(getRequestMethod()) || getDoOutput()) throw new IOException();
            Parcel in = Parcel.obtain(), out = Parcel.obtain();
            try {
                in.writeString(url.toExternalForm());
                if (!callback.transact(GET, in, out, 0)) throw new IOException();
                bytes = out.createByteArray();
                if (bytes == null) throw new IOException();
                connected = true;
                responseCode = HTTP_OK;
            } catch (android.os.RemoteException e) { throw new IOException(e); }
            finally { in.recycle(); out.recycle(); }
        }
        @Override public InputStream getInputStream() throws IOException { connect(); return new ByteArrayInputStream(bytes); }
        @Override public int getResponseCode() throws IOException { connect(); return responseCode; }
        @Override public void disconnect() { connected = false; }
        @Override public boolean usingProxy() { return false; }
        @Override public String getCipherSuite() { throw new UnsupportedOperationException(); }
        @Override public Certificate[] getLocalCertificates() { return null; }
        @Override public Certificate[] getServerCertificates() { throw new UnsupportedOperationException(); }
    }
}

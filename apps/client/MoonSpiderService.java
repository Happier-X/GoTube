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
 * By default one Android isolated UID per provider session. Only open a verified read-only file
 * in the child. No site client, account, WebView, cookies or filesystem API is
 * delegated. A provider can ask for a bounded GET to an exact approved host.
 * Only the pinned Guard build can run with the application's UID, unless disabled locally.
 */
abstract class SpiderServiceBase extends Service {
    // Do not include messages, URLs or rule parameters in logs.
    private static void report(String stage, Throwable error) {
        android.util.Log.w("GoTubeSpider", stage + ": " + error.getClass().getSimpleName());
    }
    private static final int RUN = IBinder.FIRST_CALL_TRANSACTION, GET = RUN + 1, DONE = RUN + 2;
    private static final int STREAM = RUN + 3;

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
                    !url.password().isEmpty() || (allowed != null && !allowed.contains(url.host()))) throw new Failure("denied");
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
        boolean subscription = args.optBoolean("subscriptionJar");
        boolean local = subscription || plugin.optBoolean("devicePin");
        if (subscription) {
            if (!key.isEmpty() || !plugin.optString("engine").isEmpty() || plugin.optBoolean("devicePin"))
                throw new Failure("digest");
            key = "subscription-" + digest(plugin.getString("jar").getBytes(java.nio.charset.StandardCharsets.UTF_8));
        } else if (local) {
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
        // Server grants remain pinned. For a local subscription the digest
        // identifies cached content only, and is refreshed from its URL.
        boolean subscription = localKey != null && localKey.startsWith("subscription-");
        android.content.SharedPreferences pins = ctx.getSharedPreferences("tvbox-device-pins", Context.MODE_PRIVATE);
        if (localKey != null) pin = pins.getString(localKey, null);
        if (subscription) {
            long age = System.currentTimeMillis() - pins.getLong(localKey + "-time", 0);
            if (age < 0 || age >= TimeUnit.HOURS.toMillis(1)) pin = null;
        }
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
        if (subscription) pin = null;
        String url = plugin.getString("jar");
        URI uri = new URI(url);
        if (uri.getQuery() != null || uri.getUserInfo() != null || uri.getFragment() != null) throw new IOException();
        byte[] data = Network.get(url, Collections.singleton(uri.getHost()), limit);
        if (pin == null) {
            if (data.length < 4) throw new Failure("download");
            if (limit == JAR_LIMIT) {
                if (MoonSpiderArchive.start(data) < 0) throw new Failure("archive");
            } else {
                String start = new String(data, java.nio.charset.StandardCharsets.UTF_8).trim();
                if (start.isEmpty() || start.startsWith("<") || start.indexOf(0) >= 0)
                    throw new Failure("script");
            }
            pin = digest(data);
            android.content.SharedPreferences.Editor edit = pins.edit().putString(localKey, pin);
            if (subscription) edit.putLong(localKey + "-time", System.currentTimeMillis());
            if (!edit.commit()) throw new IOException();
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
        args.remove("mediaRelay");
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
                        if ("module".equals(op)) {
                            JSONObject plugin = args.getJSONObject("plugin");
                            if (!"js".equals(plugin.optString("engine"))) throw new Failure("script");
                            byte[] source;
                            try (InputStream stream = new FileInputStream(jar)) {
                                source = read(stream, MoonScriptEngine.LIMIT);
                            }
                            if (!matches(source, plugin.getString("sha256"))) throw new Failure("digest");
                            reply.accept(new String(source, java.nio.charset.StandardCharsets.UTF_8), "");
                            return;
                        }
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

    private static final MoonSpiderSessions<Binding> sessions =
            new MoonSpiderSessions<>(3, 90000, new ScheduledThreadPoolExecutor(1));

    // Server and subscription pins cannot extend the app's built-in allowlist.
    private static final String GUARD_PIN = "0e6ffcca795b979a080f59722604181f4fa806f2647a816b43a0fba9137c1093";

    // Older builds offered an explicit opt-out. Never silently undo it.
    private static boolean allowsLocalDex(Context context) {
        File dir = context.getNoBackupFilesDir();
        return dir != null && dir.isDirectory() && dir.canExecute()
                && !new File(dir, "guard-disabled").exists();
    }

    private static boolean approvedJar(Context context, JSONObject plugin) {
        return GUARD_PIN.equals(plugin.optString("sha256")) && plugin.optString("engine").isEmpty()
                && allowsLocalDex(context);
    }

    private static final class Binding implements ServiceConnection, AutoCloseable {
        final Context context;
        final CompletableFuture<IBinder> ready = new CompletableFuture<>();
        volatile CompletableFuture<String> pending;
        volatile boolean dead;
        boolean bound;

        final boolean guard;
        Binding(Context app, boolean guard) { context = app; this.guard = guard; }
        @Override public void onServiceConnected(ComponentName name, IBinder service) {
            ready.complete(service);
        }
        private void lost() {
            dead = true;
            ready.complete(null);
            CompletableFuture<String> call = pending;
            if (call != null) call.complete(null);
        }
        @Override public void onServiceDisconnected(ComponentName name) { lost(); }
        @Override public void onBindingDied(ComponentName name) { lost(); }
        @Override public void onNullBinding(ComponentName name) { lost(); }
        @Override public void close() {
            lost();
            if (bound) context.unbindService(this);
        }
        IBinder connect(long end) throws Exception {
            if (!bound) {
                if (guard) {
                    // Android otherwise reuses a single Binder for every site.
                    Intent intent = new Intent(context, MoonGuardService.class).setAction(UUID.randomUUID().toString());
                    bound = context.bindService(intent, Context.BIND_AUTO_CREATE, connections, this);
                } else {
                    Intent intent = new Intent(context, MoonSpiderService.class);
                    bound = context.bindIsolatedService(intent, Context.BIND_AUTO_CREATE,
                            "task" + serial.incrementAndGet(), connections, this);
                }
                if (!bound) return null;
            }
            return ready.get(Math.max(1, end - android.os.SystemClock.elapsedRealtime()), TimeUnit.MILLISECONDS);
        }
    }

    private static String invoke(Context ctx, JSONObject args, File file, long end) throws Exception {
        JSONObject plugin = args.getJSONObject("plugin");
        boolean subscription = args.optBoolean("subscriptionJar");
        Set<String> hostsForSite = new HashSet<>();
        JSONArray hosts = plugin.getJSONArray("hosts");
        if (hosts.length() > 12) throw new IOException();
        for (int i = 0; i < hosts.length(); i++) hostsForSite.add(hosts.getString(i));
        // Local JARs can discover public HTTPS endpoints during a call. Keep
        // the deadline, DNS/IP checks, response limit and no-redirect policy.
        Set<String> allowed = subscription ? null : hostsForSite;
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
                        if (!Arrays.asList("archive","class","init","library","native","native_cache","abi","script","timeout","call","reply").contains(stage)) stage = "reply";
                        result.completeExceptionally(new Failure(deniedRequest.get() ? "denied" : stage));
                    }
                    return true;
                }
                if (code != GET || out == null || android.os.SystemClock.elapsedRealtime() >= end ||
                        (!subscription && remaining.decrementAndGet() < 0)) return false;
                try { out.writeByteArray(Network.get(in.readString(), allowed, RESPONSE_LIMIT)); }
                catch (Exception denied) {
                    if (denied instanceof Failure) deniedRequest.set(true);
                    out.writeByteArray(null);
                }
                return true;
            }
        };
        String session = args.optString("session");
        boolean reuse = !session.isEmpty() && plugin.optString("engine").isEmpty();
        boolean guard = approvedJar(ctx, plugin);
        String key = (guard ? "guard/" : "isolated/") +
                (reuse ? session + "/" + plugin.toString() : "once/" + serial.incrementAndGet());
        Binding conn = sessions.acquire(key, end - android.os.SystemClock.elapsedRealtime(),
                () -> new Binding(ctx.getApplicationContext(), guard));
        boolean keep = false;
        try {
            conn.pending = result;
            IBinder service = conn.connect(end);
            if (conn.dead || service == null || android.os.SystemClock.elapsedRealtime() >= end) return null;
            Parcel input = Parcel.obtain();
            try (ParcelFileDescriptor fd = ParcelFileDescriptor.open(file, ParcelFileDescriptor.MODE_READ_ONLY)) {
                input.writeFileDescriptor(fd.getFileDescriptor());
                input.writeString(args.toString());
                input.writeStrongBinder(callback);
                if (!service.transact(RUN, input, null, IBinder.FLAG_ONEWAY)) return null;
            } finally { input.recycle(); }
            String response = result.get(Math.max(1, end - android.os.SystemClock.elapsedRealtime()), TimeUnit.MILLISECONDS);
            if ("play".equals(args.optString("op")) && plugin.optString("engine").isEmpty()) {
                Map<String,String> params = MoonSpiderPlayback.mediaParams(response);
                if (params != null) {
                    try {
                        MoonSpiderStream stream = new MoonSpiderStream(
                                range -> openMedia(service, params, range, allowed), conn::close);
                        sessions.detach(key, conn);
                        args.put("mediaRelay", stream.start());
                    } catch (IOException unavailable) { report("stream", unavailable); }
                }
            }
            keep = reuse && response != null;
            return response;
        } finally {
            result.complete(null);
            conn.pending = null;
            sessions.release(key, conn, keep && !conn.dead);
        }
    }

    private static InputStream openMedia(IBinder service, Map<String,String> params, String range,
                                         Set<String> allowed) throws Exception {
        ParcelFileDescriptor[] pair = ParcelFileDescriptor.createSocketPair();
        Parcel input = Parcel.obtain();
        try (ParcelFileDescriptor writer = pair[1]) {
            android.system.Os.setsockoptTimeval(pair[0].getFileDescriptor(), android.system.OsConstants.SOL_SOCKET,
                    android.system.OsConstants.SO_RCVTIMEO, android.system.StructTimeval.fromMillis(15000));
            input.writeFileDescriptor(writer.getFileDescriptor());
            Map<String,String> query = new HashMap<>(params);
            if (!range.isEmpty()) query.put("range", range);
            input.writeString(new JSONObject(query).toString());
            // Same bounded, credential-free HTTPS broker as RUN. Never grant
            // general network access for the lifetime of the stream.
            input.writeStrongBinder(new Binder() {
                final AtomicInteger remaining = new AtomicInteger(5);
                final long deadline = android.os.SystemClock.elapsedRealtime() + 5500;
                @Override protected boolean onTransact(int code, Parcel in, Parcel out, int flags) {
                    if (code != GET || out == null || android.os.SystemClock.elapsedRealtime() >= deadline ||
                            (allowed != null && remaining.decrementAndGet() < 0)) return false;
                    try { out.writeByteArray(Network.get(in.readString(), allowed, RESPONSE_LIMIT)); }
                    catch (Exception denied) { out.writeByteArray(null); }
                    return true;
                }
            });
            if (!service.transact(STREAM, input, null, IBinder.FLAG_ONEWAY)) throw new IOException();
            return new ParcelFileDescriptor.AutoCloseInputStream(pair[0]);
        } catch (Exception failure) {
            pair[0].close();
            throw failure;
        } finally { input.recycle(); }
    }

    // The following code only runs under the isolated UID.
    private static final class ProviderSlot {
        volatile Spider provider;
        boolean closed;
        synchronized void install(Spider current) throws IOException {
            if (closed) throw new IOException();
            provider = current;
        }
        synchronized void close() {
            closed = true;
            Spider old = provider;
            provider = null;
            if (old != null) try { old.destroy(); } catch (Throwable ignored) { }
        }
    }
    private final Map<String,ProviderSlot> slots = new HashMap<>();

    @Override public IBinder onBind(Intent intent) {
        ProviderSlot slot = new ProviderSlot();
        slots.put(intent.getAction(), slot);
        return new Binder() {
            @Override protected boolean onTransact(int code, Parcel input, Parcel out, int flags) {
                if (!Process.isIsolated() && (Binder.getCallingUid() != Process.myUid()
                        || !(SpiderServiceBase.this instanceof MoonGuardService) || !allowsLocalDex(SpiderServiceBase.this))) return false;
                if (code == STREAM) {
                    Thread thread = Thread.currentThread();
                    ClassLoader previous = thread.getContextClassLoader();
                    try (OutputStream sink = new ParcelFileDescriptor.AutoCloseOutputStream(input.readFileDescriptor())) {
                        JSONObject query = new JSONObject(input.readString());
                        activeBroker = input.readStrongBinder();
                        Map<String,String> params = new HashMap<>();
                        for (Iterator<String> keys = query.keys(); keys.hasNext();) {
                            String key = keys.next();
                            params.put(key, query.getString(key));
                        }
                        Spider current = slot.provider;
                        ClassLoader loader = current.getClass().getClassLoader();
                        thread.setContextClassLoader(loader);
                        MoonSpiderStream.write(MoonSpiderPlayback.proxy(loader, current::proxy, params), sink);
                    } catch (Throwable ignored) {
                        // A seek closes the previous pipe.
                    } finally {
                        activeBroker = null;
                        thread.setContextClassLoader(previous);
                    }
                    return true;
                }
                if (code != RUN) return false;
                ParcelFileDescriptor fd = input.readFileDescriptor();
                String args = input.readString();
                IBinder callback = input.readStrongBinder();
                String result = null, stage = "reply";
                try (InputStream in = new ParcelFileDescriptor.AutoCloseInputStream(fd)) {
                    JSONObject request = new JSONObject(args);
                    activeBroker = callback;
                    Spider provider = slot.provider;
                    if (provider == null) {
                        result = execute(read(in, artifactLimit(request.getJSONObject("plugin"))), fd, request, callback, slot);
                    } else {
                        Thread thread = Thread.currentThread();
                        ClassLoader previous = thread.getContextClassLoader();
                        try {
                            thread.setContextClassLoader(provider.getClass().getClassLoader());
                            result = dispatch(provider, request);
                        } finally { thread.setContextClassLoader(previous); }
                    }
                } catch (Throwable failure) {
                    if (failure instanceof Failure) stage = ((Failure)failure).stage;
                    else if (failure instanceof LinkageError) stage = "library";
                    else if (failure instanceof ReflectiveOperationException || failure instanceof ClassCastException) stage = "class";
                    else stage = "call";
                    report(stage, failure);
                }
                activeBroker = null;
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

    private volatile IBinder activeBroker;
    @Override public boolean onUnbind(Intent intent) {
        ProviderSlot slot = slots.remove(intent.getAction());
        if (slot != null) slot.close();
        return false;
    }

    @Override public void onDestroy() {
        for (ProviderSlot slot : slots.values()) slot.close();
        slots.clear();
        activeBroker = null;
        super.onDestroy();
    }

    private static int artifactLimit(JSONObject plugin) {
        return plugin.optString("engine", "").isEmpty() ? JAR_LIMIT : MoonScriptEngine.LIMIT;
    }

    // No disk extraction. InMemoryDexClassLoader has no JAR resource path,
    // so provide only the verified archive's data via its parent.
    private static final class JarResources extends ClassLoader {
        static final String INIT = "com.github.catvod.spider.Init";
        final Map<String, byte[]> entries = new HashMap<>();
        boolean hostInit;

        JarResources(ClassLoader parent) { super(parent); }

        boolean incompatibleAbi() {
            return MoonGuardLibraries.incompatible(entries, Process.is64Bit()
                    ? Build.SUPPORTED_64_BIT_ABIS : Build.SUPPORTED_32_BIT_ABIS);
        }

        @Override protected Class<?> loadClass(String name, boolean resolve) throws ClassNotFoundException {
            // An optional host Init must never shadow a provider's real initializer.
            if (!hostInit && (name.equals(INIT) || name.startsWith(INIT + "$")))
                throw new ClassNotFoundException(name);
            return super.loadClass(name, resolve);
        }

        @Override protected URL findResource(String path) {
            byte[] data = entries.get(path);
            if (data == null) return null;
            try {
                return new URL(null, "tvbox:/" + path, new URLStreamHandler() {
                    @Override protected URLConnection openConnection(URL url) {
                        return new URLConnection(url) {
                            @Override public void connect() { connected = true; }
                            @Override public int getContentLength() { return data.length; }
                            @Override public InputStream getInputStream() {
                                connect();
                                return new ByteArrayInputStream(data);
                            }
                        };
                    }
                });
            } catch (MalformedURLException badName) { return null; }
        }
    }

    private static Throwable unwrap(Throwable error) {
        // Do not interrogate arbitrary provider exceptions or log their messages.
        if (error instanceof java.lang.reflect.InvocationTargetException)
            return ((java.lang.reflect.InvocationTargetException) error).getTargetException();
        return error;
    }

    // AssetManager expects ZIP offsets relative to byte zero. For wrapped
    // JARs expose only validated assets, never a writable cache directory.
    @android.annotation.TargetApi(30)
    private static android.content.res.loader.ResourcesProvider guardAssetProvider(JarResources resources)
            throws IOException, android.system.ErrnoException {
        FileDescriptor memory = android.system.Os.memfd_create("tvbox-assets", android.system.OsConstants.MFD_CLOEXEC);
        try (ParcelFileDescriptor copy = ParcelFileDescriptor.dup(memory)) {
            try (java.util.zip.ZipOutputStream zip = new java.util.zip.ZipOutputStream(
                    new ParcelFileDescriptor.AutoCloseOutputStream(ParcelFileDescriptor.dup(memory)))) {
                zip.setLevel(0);
                for (Map.Entry<String, byte[]> entry : resources.entries.entrySet()) {
                    if (!entry.getKey().startsWith("assets/")) continue;
                    zip.putNextEntry(new ZipEntry(entry.getKey()));
                    zip.write(entry.getValue());
                    zip.closeEntry();
                }
            }
            android.system.Os.lseek(memory, 0, android.system.OsConstants.SEEK_SET);
            return android.content.res.loader.ResourcesProvider.loadFromApk(copy);
        } finally {
            android.system.Os.close(memory);
        }
    }

    @android.annotation.TargetApi(30)
    private static void attachGuardAssets(Context context, ParcelFileDescriptor fd, JarResources resources, int start) {
        try {
            android.content.res.loader.ResourcesLoader loader = new android.content.res.loader.ResourcesLoader();
            loader.addProvider(start == 0 ? android.content.res.loader.ResourcesProvider.loadFromApk(fd)
                    : guardAssetProvider(resources));
            context.getResources().addLoaders(loader);
        } catch (IOException | android.system.ErrnoException | RuntimeException failure) {
            // Providers using ClassLoader resources can still start.
            report("assets", failure);
        }
    }

    // JNI registrations belong to a class loader. Reuse it for the lifetime
    // of :tvbox_dex, even when Android recreates the bound Service.
    private static ClassLoader guardClasses;
    private static synchronized ClassLoader loadGuard(Context app, byte[] jar, ParcelFileDescriptor fd,
                                                       JarResources resources) throws Exception {
        if (guardClasses != null) return guardClasses;
        File dir = new File(app.getCodeCacheDir(), "tvbox-guard");
        if (!dir.isDirectory() && !dir.mkdirs()) throw new IOException();
        File file = store(dir, new File(dir, GUARD_PIN), jar);
        if (file.canWrite()) throw new Failure("digest");
        ClassLoader loader = new dalvik.system.DexClassLoader(file.getPath(), dir.getPath(), null, app.getClassLoader()) {
            @Override protected synchronized Class<?> loadClass(String name, boolean resolve) throws ClassNotFoundException {
                if (!name.startsWith("java.") && !name.startsWith("javax.") && !name.startsWith("android.")
                        && !name.startsWith("androidx.") && !name.startsWith("dalvik.") && !name.startsWith("org.json.")
                        && !name.startsWith("org.xml.") && !name.startsWith("org.xmlpull.") && !name.startsWith("org.w3c.")
                        && !name.startsWith("org.apache.http.") && !name.startsWith("com.github.catvod.crawler.")
                        && !name.equals("com.github.catvod.Proxy")) {
                    Class<?> found = findLoadedClass(name);
                    if (found != null) return found;
                    try { return findClass(name); } catch (ClassNotFoundException absent) { /* host fallback */ }
                }
                return super.loadClass(name, resolve);
            }
        };
        Thread thread = Thread.currentThread();
        ClassLoader previous = thread.getContextClassLoader();
        try {
            thread.setContextClassLoader(loader);
            if (Build.VERSION.SDK_INT >= 30) attachGuardAssets(app, fd, resources, 0);
            com.github.catvod.spider.Init.init(app);
            Class<?> boot = loader.loadClass(JarResources.INIT);
            java.lang.reflect.Method init;
            try { init = boot.getMethod("init", Context.class); }
            catch (NoSuchMethodException missing) { init = boot.getMethod("init", android.app.Application.class); }
            init.invoke(null, app);
            // Do not enter a native spider constructor with a null JNI context or loader.
            for (String key : new String[]{"context", "get", "loader"}) {
                java.lang.reflect.Method getter;
                try { getter = boot.getMethod(key); } catch (NoSuchMethodException absent) { continue; }
                Class<?> type = getter.getReturnType();
                if ((Context.class.isAssignableFrom(type) || ClassLoader.class.isAssignableFrom(type))
                        && java.lang.reflect.Modifier.isStatic(getter.getModifiers()) && getter.invoke(null) == null)
                    throw new Failure("init");
            }
            guardClasses = loader;
            return loader;
        } catch (ReflectiveOperationException | LinkageError error) {
            Throwable cause = unwrap(error);
            report("guard-boot", cause);
            throw new Failure(cause instanceof UnsatisfiedLinkError ? "native" : "init");
        } finally { thread.setContextClassLoader(previous); }
    }

    private String execute(byte[] jar, ParcelFileDescriptor fd, JSONObject args, IBinder callback, ProviderSlot slot) throws Exception {
        JSONObject plugin = args.getJSONObject("plugin");
        boolean guard = !Process.isIsolated();
        if (guard && (!(this instanceof MoonGuardService) || !approvedJar(this, plugin))) throw new SecurityException();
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
        JarResources resources = new JarResources(getClassLoader());
        boolean hasGuard = false, hasNative = false;
        int left = 24 << 20, count = 0;
        Set<String> names = new HashSet<>();
        int start = MoonSpiderArchive.start(jar);
        if (start < 0) throw new Failure("archive");
        try (ZipInputStream zip = new ZipInputStream(new ByteArrayInputStream(jar, start, jar.length - start))) {
            for (ZipEntry entry; (entry = zip.getNextEntry()) != null; ) {
                if (++count > 512) throw new IOException();
                byte[] content = read(zip, left);
                left -= content.length;
                String path = entry.getName();
                if (!names.add(path) || path.startsWith("/") || path.contains("../") || path.contains("\\") ||
                        path.equals("..") || path.endsWith("/..")) throw new IOException();
                if (!path.matches("classes[0-9]*[.]dex")) {
                    if (path.endsWith(".so")) hasNative = true;
                    if (path.startsWith("assets/") && path.endsWith(".guard")) hasGuard = true;
                    // Markers are also resources. Expose the original bytes like a
                    // file-backed JAR, without extracting or executing native files.
                    if (!entry.isDirectory()) resources.entries.put(path, content);
                    continue;
                }
                if (content.length < 112 || content[0] != 'd' || content[1] != 'e' ||
                    content[2] != 'x' || content[3] != '\n') throw new IOException();
                if (path.equals("classes.dex")) dex.add(0, ByteBuffer.wrap(content));
                else dex.add(ByteBuffer.wrap(content));
            }
        } catch (IOException e) { throw new Failure("archive"); }
        if (!names.contains("classes.dex")) throw new Failure("archive");
        if (guard) {
            if (!hasNative || !hasGuard || start != 0) throw new Failure("archive");
            ClassLoader loader = loadGuard(getApplicationContext(), jar, fd, resources);
            return startProvider(loader, resources, getApplicationContext(), true, true, name, plugin, args, slot);
        }
        URL.setURLStreamHandlerFactory(protocol -> "https".equals(protocol) ? new URLStreamHandler() {
            @Override protected URLConnection openConnection(URL url) {
                IBinder broker = activeBroker;
                if (broker == null) throw new IllegalStateException();
                return new BrokerConnection(url, broker);
            }
        } : null);
        ClassLoader loader = new InMemoryDexClassLoader(dex.toArray(new ByteBuffer[0]), resources);
        Context context = getApplicationContext();
        if (Build.VERSION.SDK_INT >= 30 && hasGuard && !names.contains("resources.arsc")) {
            attachGuardAssets(context, fd, resources, start);
        }
        com.github.catvod.spider.Init.init(context);
        return startProvider(loader, resources, context, hasGuard, hasNative, name, plugin, args, slot);
    }

    private String startProvider(ClassLoader loader, JarResources resources, Context context, boolean hasGuard,
                                 boolean hasNative, String name, JSONObject plugin, JSONObject args, ProviderSlot slot) throws Exception {
        Thread thread = Thread.currentThread();
        ClassLoader previous = thread.getContextClassLoader();
        try {
            thread.setContextClassLoader(loader);
            return invokeProvider(loader, resources, context, hasGuard, hasNative, name, plugin, args, slot);
        } finally {
            thread.setContextClassLoader(previous);
        }
    }

    private String invokeProvider(ClassLoader loader, JarResources resources, Context context,
                                  boolean hasGuard, boolean hasNative, String name,
                                  JSONObject plugin, JSONObject args, ProviderSlot slot) throws Exception {
        Class<?> boot;
        try {
            boot = loader.loadClass(JarResources.INIT);
        } catch (ClassNotFoundException missing) {
            resources.hostInit = true;
            boot = com.github.catvod.spider.Init.class;
        }
        boolean nativeBootFailed = false;
        if (Process.isIsolated() && !resources.hostInit) for (Class<?> type : new Class<?>[]{Context.class, android.app.Application.class}) {
            try {
                java.lang.reflect.Method m = boot.getMethod("init", type);
                if (!java.lang.reflect.Modifier.isStatic(m.getModifiers())) continue;
                m.invoke(null, context);
                break;
            } catch (NoSuchMethodException ignored) {
            } catch (ReflectiveOperationException | LinkageError error) {
                // Optional global initialization may fail for a self-contained provider.
                nativeBootFailed = unwrap(error) instanceof UnsatisfiedLinkError;
                report("boot", unwrap(error));
                break;
            }
        }
        Spider spider;
        try {
            spider = loader.loadClass("com.github.catvod.spider." + name)
                    .asSubclass(Spider.class).getDeclaredConstructor().newInstance();
        } catch (LinkageError | ReflectiveOperationException failure) {
            Throwable cause = unwrap(failure);
            report("init-construct", cause);
            if (failure instanceof ClassNotFoundException || failure instanceof NoSuchMethodException)
                throw new Failure("class");
            if (hasGuard && hasNative && name.endsWith("Guard") && cause instanceof UnsatisfiedLinkError) {
                if (resources.incompatibleAbi()) throw new Failure("abi");
                if (nativeBootFailed) {
                    // Report the cache constraint without assuming it caused the link error.
                    try {
                        File cache = context.getCacheDir();
                        if (cache == null || !cache.canWrite()) throw new Failure("native_cache");
                    } catch (SecurityException denied) {
                        throw new Failure("native_cache");
                    }
                    throw new Failure("native");
                }
            }
            throw new Failure(cause instanceof LinkageError ? "library" : "init");
        }
        slot.install(spider);
        spider.siteKey = plugin.optString("siteKey");
        try { spider.init(context, plugin.getString("ext")); }
        catch (Throwable failure) {
            report("init-ext", failure);
            if (hasGuard && hasNative && name.endsWith("Guard") &&
                    failure instanceof UnsatisfiedLinkError && resources.incompatibleAbi()) throw new Failure("abi");
            throw new Failure(failure instanceof LinkageError ? "library" : "init");
        }
        return dispatch(spider, args);
    }

    private static String dispatch(Spider spider, JSONObject args) throws Exception {
        String value = args.getString("value");
        switch (args.getString("op")) {
            case "home": return spider.homeContent(true);
            case "homeVod": return spider.homeVideoContent();
            case "category":
                String[] parts = args.getString("flag").split("\n", 2);
                JSONObject options = new JSONObject(parts[1]);
                HashMap<String, String> filters = new HashMap<>();
                for (Iterator<String> keys = options.keys(); keys.hasNext();) {
                    String key = keys.next();
                    filters.put(key, options.getString(key));
                }
                return spider.categoryContent(value, parts[0], true, filters);
            case "search":
                String page = args.optString("flag", "");
                return spider.searchContent(value, false, page.matches("[1-9][0-9]*") ? page : "1");
            case "detail": return spider.detailContent(Collections.singletonList(value));
            case "action": return spider.action(value);
            case "play":
                String flag = args.getString("flag");
                String reply = MoonSpiderPlayback.resolve(args.optString("detailId"),
                    () -> spider.playerContent(flag, value, Collections.emptyList()),
                    id -> spider.detailContent(Collections.singletonList(id)));
                return MoonSpiderPlayback.controls(reply, params ->
                    MoonSpiderPlayback.proxy(spider.getClass().getClassLoader(), spider::proxy, params));
            default: throw new IOException();
        }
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

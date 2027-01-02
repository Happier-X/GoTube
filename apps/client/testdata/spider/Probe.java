package dev.mygo;

import android.app.Instrumentation;
import android.os.Bundle;
import java.io.*;
import java.security.MessageDigest;
import java.util.concurrent.*;
import org.json.JSONArray;
import org.json.JSONObject;

public class Probe extends Instrumentation {
    private boolean network;
    @Override public void onCreate(Bundle arg) {
        network = arg != null && "true".equals(arg.getString("network"));
        start();
    }
    @Override public void onStart() {
        Bundle data = new Bundle();
        try {
            checkService("MoonSpiderService", ":spider", true);
            checkService("MoonGuardService", ":tvbox_dex", false);
            ByteArrayOutputStream bytes = new ByteArrayOutputStream();
            try (InputStream in = getContext().getAssets().open("fixture.jar")) {
                byte[] buf = new byte[8192];
                for (int n; (n = in.read(buf)) != -1;) bytes.write(buf,0,n);
            }
            // Keep the original ZIP offsets and pin the entire prefixed file.
            byte[] jar = new byte[bytes.size() + 13];
            System.arraycopy(bytes.toByteArray(), 0, jar, 13, bytes.size());
            StringBuilder pin = new StringBuilder();
            for (byte b : MessageDigest.getInstance("SHA-256").digest(jar))
                pin.append(String.format("%02x", b & 255));
            File dir = new File(getTargetContext().getCacheDir(), "tvbox-pins");
            dir.mkdirs();
            cacheChecks(dir);
            File local = new File(dir, pin.toString());
            if (local.exists()) throw new IOException("test artifact already present");
            try {
                try (OutputStream out = new FileOutputStream(local)) { out.write(jar); }
                JSONObject plugin = new JSONObject().put("jar","https://test.invalid/provider.jar")
                    .put("sha256",pin.toString()).put("hosts",new JSONArray()).put("ext","offline").put("spider","Example").put("siteKey","原始键");
                check(plugin,"warm","","ready");
                CompletableFuture<String> expired = new CompletableFuture<>();
                JSONObject late = new JSONObject().put("op","search").put("budget",100);
                SpiderServiceBase.run(getTargetContext(),late,(raw,issue) -> expired.complete(issue));
                if (!"busy".equals(expired.get(5,TimeUnit.SECONDS))) throw new AssertionError("expired task started");
                check(plugin,"search","film","search-ok");
                check(plugin,"play","control",new JSONObject().put("url","https://cdn.example/video.mp4").toString());
                JSONObject deferred = new JSONObject(plugin.toString()).put("devicePin",true).put("sha256","");
                check(deferred,"search","film","issue:digest");
                String site = "https://owner.invalid";
                check(deferred,"warm","","issue:digest",site);
                StringBuilder key = new StringBuilder("local-");
                for (byte b : MessageDigest.getInstance("SHA-256").digest(
                        (site + "\n\n" + plugin.getString("jar")).getBytes("UTF-8")))
                    key.append(String.format("%02x", b & 255));
                android.content.SharedPreferences pins = getTargetContext().getSharedPreferences("tvbox-device-pins",0);
                try {
                    pins.edit().putString(key.toString(),pin.toString()).commit();
                    check(deferred,"search","film","search-ok",site);
                    check(deferred,"search","film","issue:digest",site);
                } finally { pins.edit().remove(key.toString()).commit(); }
                check(plugin,"search","denied","issue:denied");
                checkWhileSearching(plugin);
                if (network) {
                    plugin.put("hosts",new JSONArray().put("tv.370125.xyz"));
                    check(plugin,"search","network","network-ok");
                }
                plugin.put("spider","Missing");
                check(plugin,"search","film","issue:class");
                try (OutputStream out = new FileOutputStream(local)) { out.write(0); }
                plugin.put("spider","Example");
                check(plugin,"search","film","issue:download");
            } finally { local.delete(); }
            hostCheck(dir);
            scriptChecks(dir,"js");
            scriptChecks(dir,"drpy");
            data.putString("result","SPIDER_SMOKE_OK");
            finish(-1,data);
        } catch (Throwable t) {
            data.putString("error",android.util.Log.getStackTraceString(t));
            finish(0,data);
        }
    }
    private void checkService(String name, String process, boolean isolated) throws Exception {
        android.content.Context app = getTargetContext();
        android.content.ComponentName id = new android.content.ComponentName(app, "dev.mygo." + name);
        android.content.pm.ServiceInfo service = app.getPackageManager().getServiceInfo(id, 0);
        if (service.exported || !service.processName.equals(app.getPackageName() + process)
                || ((service.flags & android.content.pm.ServiceInfo.FLAG_ISOLATED_PROCESS) != 0) != isolated)
            throw new AssertionError("Unexpected plugin service permissions: " + name);
    }

    private void hostCheck(File dir) throws Exception {
        byte[] jar;
        try (InputStream in = getContext().getAssets().open("host.jar");
             ByteArrayOutputStream bytes = new ByteArrayOutputStream()) {
            byte[] buf = new byte[8192];
            for (int n; (n = in.read(buf)) != -1;) bytes.write(buf, 0, n);
            jar = bytes.toByteArray();
        }
        StringBuilder pin = new StringBuilder();
        for (byte b : MessageDigest.getInstance("SHA-256").digest(jar))
            pin.append(String.format("%02x", b & 255));
        File file = new File(dir, pin.toString());
        if (!file.createNewFile()) throw new IOException("fixture already exists");
        try {
            try (OutputStream out = new FileOutputStream(file)) { out.write(jar); }
            JSONObject plugin = new JSONObject().put("jar","https://test.invalid/host.jar")
                .put("sha256",pin.toString()).put("hosts",new JSONArray())
                .put("ext","").put("spider","HostExample");
            check(plugin,"search","film","host-ok");
        } finally { file.delete(); }
    }
    // Block every background worker without external traffic or timing guesses.
    private void checkWhileSearching(JSONObject plugin) throws Exception {
        java.lang.reflect.Field field = SpiderServiceBase.class.getDeclaredField("workers");
        field.setAccessible(true);
        ThreadPoolExecutor workers = (ThreadPoolExecutor) field.get(null);
        if (SpiderServiceBase.backgroundLimit(8,8192,true) != 1 ||
                SpiderServiceBase.backgroundLimit(4,4096,false) != 2 ||
                SpiderServiceBase.backgroundLimit(8,8192,false) != 3) throw new AssertionError("worker limits");
        int count = workers.getCorePoolSize();
        CountDownLatch started = new CountDownLatch(count), release = new CountDownLatch(1);
        try {
            for (int i = 0; i < count; i++) workers.execute(() -> {
                started.countDown();
                try { release.await(); } catch (InterruptedException e) { Thread.currentThread().interrupt(); }
            });
            if (!started.await(5,TimeUnit.SECONDS)) throw new AssertionError("background pool unavailable");
            check(plugin,"detail","123","detail-123");
            check(plugin,"play","ep2","play-hls-ep2");
        } finally { release.countDown(); }
    }
    private void cacheChecks(File dir) throws Exception {
        File recent = File.createTempFile("played", ".tmp", dir);
        File scanned = File.createTempFile("search", ".tmp", dir);
        try {
            long now = android.os.SystemClock.elapsedRealtime();
            if (!recent.setLastModified(System.currentTimeMillis()-60_000)) throw new IOException();
            SpiderServiceBase.markPlayed(recent, now);
            File[] files = {recent,scanned};
            SpiderServiceBase.evictionOrder(files, now);
            if (files[0]!=scanned) throw new AssertionError("scan evicted playback");
            SpiderServiceBase.evictionOrder(files, now+30*60_000L);
            if (files[0]!=recent) throw new AssertionError("priority never expired");
        } finally { recent.delete(); scanned.delete(); }
    }
    private void scriptChecks(File dir, String engine) throws Exception {
        String script = "function search(w){if(typeof Packages!='undefined')throw Error();"
            + "if(w=='denied')fetch('https://blocked.invalid/');"
            + "if(w=='loop')while(true){};"
            + "return [{vod_name:pdfh('<div>film</div>','div&&Text'),vod_id:w}];}"
            + "function play(f,v){return 'https://example.org/'+v;}";
        if ("drpy".equals(engine)) script = "function fetch(){var s='';for(var i=1;i<=120;i++)s+='<a href=/e/'+i+'>'+i+'</a>';return s;}"
            + "var rule={searchUrl:'/search?q=**',二级:{lists:'a'},"
            + "lazy:\"js:if(input==='nested')input={parse:1,data:{url:'https://example.org/page'}};"
            + "else input=jsp.pdfh(input,'body&&#clip&&video-src');\"};";
        byte[] bytes = script.getBytes("UTF-8");
        StringBuilder pin = new StringBuilder();
        for (byte b : MessageDigest.getInstance("SHA-256").digest(bytes))
            pin.append(String.format("%02x", b & 255));
        File local = new File(dir, pin.toString());
        if (!local.createNewFile()) throw new IOException("fixture already present");
        try {
            try (OutputStream out = new FileOutputStream(local)) { out.write(bytes); }
            JSONObject plugin = new JSONObject().put("jar","https://test.invalid/demo.js")
                .put("sha256",pin.toString()).put("hosts",new JSONArray()).put("engine",engine).put("spider",engine);
            if ("drpy".equals(engine)) {
                String id = "[\"https://example.org/series\",\"test\",\"\"]";
                JSONObject args = new JSONObject().put("plugin",plugin).put("op","detail").put("value",id);
                CompletableFuture<String> detail = new CompletableFuture<>();
                SpiderServiceBase.run(getTargetContext(),args,(raw,issue) -> detail.complete(raw==null ? issue : raw));
                String line = new JSONObject(detail.get(12,TimeUnit.SECONDS)).getJSONArray("list")
                    .getJSONObject(0).getString("vod_play_url");
                if (line.split("#").length!=120 || !line.endsWith("120$https://example.org/e/120"))
                    throw new AssertionError("truncated series");
                check(plugin,"play","<div id=clip video-src='https://example.org/film.mp4'></div>",
                    "{\"parse\":0,\"url\":\"https://example.org/film.mp4\"}");
                check(plugin,"play","nested","{\"parse\":1,\"data\":{\"url\":\"https://example.org/page\"}}");
                return;
            }
            check(plugin,"search","123","{\"list\":[{\"vod_name\":\"film\",\"vod_id\":\"123\"}]}");
            check(plugin,"play","film.mp4","{\"parse\":0,\"url\":\"https://example.org/film.mp4\"}");
            check(plugin,"search","denied","issue:denied");
            check(plugin,"search","loop","issue:timeout");
        } finally { local.delete(); }
    }
    private void check(JSONObject plugin,String op,String value,String expected) throws Exception {
        check(plugin,op,value,expected,"");
    }
    private void check(JSONObject plugin,String op,String value,String expected,String site) throws Exception {
        JSONObject args = new JSONObject().put("plugin",plugin).put("op",op).put("flag","hls").put("value",value);
        args.put("pinSite",site);
        CompletableFuture<String> result = new CompletableFuture<>();
        SpiderServiceBase.run(getTargetContext(),args,(raw,issue) -> result.complete(raw == null ? "issue:"+issue : raw));
        String got = result.get(12,TimeUnit.SECONDS);
        if (!java.util.Objects.equals(expected,got)) throw new AssertionError(op + " returned " + got);
    }
}

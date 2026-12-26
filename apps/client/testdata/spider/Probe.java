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
            ByteArrayOutputStream bytes = new ByteArrayOutputStream();
            try (InputStream in = getContext().getAssets().open("fixture.jar")) {
                byte[] buf = new byte[8192];
                for (int n; (n = in.read(buf)) != -1;) bytes.write(buf,0,n);
            }
            byte[] jar = bytes.toByteArray();
            StringBuilder pin = new StringBuilder();
            for (byte b : MessageDigest.getInstance("SHA-256").digest(jar))
                pin.append(String.format("%02x", b & 255));
            File dir = new File(getTargetContext().getCacheDir(), "tvbox-pins");
            dir.mkdirs();
            File local = new File(dir, pin.toString());
            if (local.exists()) throw new IOException("test artifact already present");
            try {
                try (OutputStream out = new FileOutputStream(local)) { out.write(jar); }
                JSONObject plugin = new JSONObject().put("jar","https://test.invalid/provider.jar")
                    .put("sha256",pin.toString()).put("hosts",new JSONArray()).put("ext","offline").put("spider","Example").put("siteKey","原始键");
                check(plugin,"search","film","search-ok");
                check(plugin,"search","denied","issue:denied");
                check(plugin,"detail","123","detail-123");
                check(plugin,"play","ep2","play-hls-ep2");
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
            data.putString("result","SPIDER_SMOKE_OK");
            finish(-1,data);
        } catch (Throwable t) {
            data.putString("error",android.util.Log.getStackTraceString(t));
            finish(0,data);
        }
    }
    private void check(JSONObject plugin,String op,String value,String expected) throws Exception {
        JSONObject args = new JSONObject().put("plugin",plugin).put("op",op).put("flag","hls").put("value",value);
        CompletableFuture<String> result = new CompletableFuture<>();
        SpiderServiceBase.run(getTargetContext(),args,(raw,issue) -> result.complete(raw == null ? "issue:"+issue : raw));
        String got = result.get(12,TimeUnit.SECONDS);
        if (!java.util.Objects.equals(expected,got)) throw new AssertionError(op + " returned " + got);
    }
}

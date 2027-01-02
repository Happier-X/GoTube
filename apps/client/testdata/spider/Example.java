package com.github.catvod.spider;

import android.content.Context;
import android.os.Process;
import com.github.catvod.crawler.Spider;
import java.io.IOException;
import java.net.URL;
import java.util.List;

// Offline provider built only by the instrumentation test.
public class Example extends Spider {
    public Example() {
        ClassLoader loader = Thread.currentThread().getContextClassLoader();
        if (loader != getClass().getClassLoader()) throw new AssertionError("wrong context loader");
        for (String asset : new String[]{"assets/fixture.guard", "assets/fixture.so"}) {
            try (java.io.InputStream in = loader.getResourceAsStream(asset)) {
                if (in == null || in.read() != '1') throw new AssertionError("missing " + asset);
            } catch (IOException e) { throw new AssertionError(e); }
        }
        try (java.io.InputStream in = getClass().getResourceAsStream("/assets/fixture.txt")) {
            if (in == null || in.read() != '1') throw new AssertionError("missing resource");
        } catch (IOException e) { throw new AssertionError(e); }
        if (Init.app == null) throw new AssertionError("missing global init");
        if (android.os.Build.VERSION.SDK_INT >= 30) {
            for (String path : new String[]{"fixture.guard", "fixture.so"}) {
                try (java.io.InputStream in = Init.app.getAssets().open(path)) {
                    if (in.read() != '1' || in.read() != -1) throw new AssertionError("wrong " + path);
                } catch (IOException e) { throw new AssertionError("missing " + path, e); }
            }
        }
    }
    @Override public void init(Context context, String ext) {
        super.init(context, ext);
        if (!Process.isIsolated() || !"offline".equals(extend) || context != this.context ||
                context != Init.app || !"原始键".equals(siteKey)) throw new AssertionError();
    }
    @Override public String searchContent(String query, boolean quick) {
        if ("denied".equals(query)) {
            try {
                new URL("https://blocked.invalid/").openStream().close();
                throw new AssertionError();
            } catch (IOException expected) { return ""; }
        }
        if ("network".equals(query)) {
            try (java.io.InputStream in = new URL("https://tv.370125.xyz/downloads/latest.json").openStream()) {
                return in.read() == '{' ? "network-ok" : "unexpected response";
            } catch (IOException e) { return "network-failed"; }
        }
        if (!"film".equals(query)) throw new AssertionError();
        try {
            new URL("https://tv.370125.xyz/downloads/latest.json").openStream().close();
            throw new AssertionError();
        } catch (IOException expected) {
            return "search-ok";
        } catch (Throwable t) {
            return android.util.Log.getStackTraceString(t);
        }
    }
    @Override public String detailContent(List<String> ids) {
        return "detail-" + ids.get(0);
    }
    @Override public String playerContent(String flag, String id, List<String> vip) {
        if ("control".equals(id)) return "{\"url\":\"proxy://type=dwnz&id=A%2BB\"}";
        return "play-" + flag + "-" + id;
    }
}

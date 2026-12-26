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
        if (Init.app == null) throw new AssertionError("missing global init");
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
        return "play-" + flag + "-" + id;
    }
}

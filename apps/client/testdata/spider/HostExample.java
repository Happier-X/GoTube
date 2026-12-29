package com.github.catvod.spider;

import com.github.catvod.crawler.Spider;

// This fixture has no Init class of its own and needs context at construction.
public class HostExample extends Spider {
    public HostExample() {
        if (Init.context() == null || !android.os.Process.isIsolated())
            throw new AssertionError("missing isolated host context");
    }
    @Override public String searchContent(String query, boolean quick) {
        return context == Init.context() ? "host-ok" : "wrong-context";
    }
}

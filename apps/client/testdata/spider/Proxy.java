package com.github.catvod.spider;

import java.io.ByteArrayInputStream;
import java.nio.charset.StandardCharsets;
import java.util.Map;

// Standalone CatVod proxy ABI, separate from the Spider instance.
public final class Proxy {
    public static Object[] proxy(Map<String,String> args) {
        if (!"dwnz".equals(args.get("type")) || !"A+B".equals(args.get("id"))) return null;
        byte[] link = "https://cdn.example/video.mp4".getBytes(StandardCharsets.UTF_8);
        return new Object[]{200, "text/plain", new ByteArrayInputStream(link)};
    }
}

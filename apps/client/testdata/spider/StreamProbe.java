package dev.mygo;

import java.io.*;
import java.net.*;
import java.nio.charset.StandardCharsets;
import java.util.*;
import java.util.concurrent.atomic.*;
import org.json.JSONObject;

public final class StreamProbe {
    static void check(boolean ok) { if (!ok) throw new AssertionError(); }

    static String request(String url, String method, String range) throws Exception {
        URI uri = URI.create(url);
        try (Socket s = new Socket(uri.getHost(), uri.getPort())) {
            s.setSoTimeout(3000);
            String head = method+" "+uri.getRawPath()+" HTTP/1.1\r\nCookie: secret\r\nAuthorization: secret\r\n"
                    + (range.isEmpty() ? "" : "Range: "+range+"\r\n") + "\r\n";
            s.getOutputStream().write(head.getBytes(StandardCharsets.US_ASCII));
            String result = new String(s.getInputStream().readAllBytes(), StandardCharsets.US_ASCII);
            check(!result.contains("secret"));
            return result;
        }
    }

    public static void main(String[] args) throws Exception {
        String raw = "proxy://do=video&id=A%2BB&Range=bad&cookie=secret&Authorization=secret";
        check(MoonSpiderPlayback.mediaParams(new JSONObject().put("url", raw).toString())
                .equals(Map.of("do","video","id","A+B")));
        for (String url : List.of("http://10.0.0.1/proxy?do=x", "http://localhost/admin?do=x",
                "http://user@127.0.0.1/proxy?do=x", "proxy://do=x&do=y", "https://example.org/a.mp4"))
            check(MoonSpiderPlayback.mediaParams(new JSONObject().put("url", url).toString()) == null);
        AtomicInteger calls = new AtomicInteger(), closed = new AtomicInteger();
        MoonSpiderStream.Source source = range -> {
            calls.incrementAndGet();
            ByteArrayOutputStream out = new ByteArrayOutputStream();
            Object[] response = switch (range) {
                case "bytes=2-4" -> new Object[]{206,"video/mp4","234",
                        Map.of("content-range","bytes 2-4/10","Set-Cookie","secret")};
                case "bytes=5-" -> new Object[]{206,"video/mp4","234",
                        Map.of("Content-Range","bytes 0-2/10\r\nX: secret")};
                case "bytes=99-" -> new Object[]{416,null,null,Map.of("Content-Range","bytes */10")};
                case "" -> new Object[]{200,"video/mp4",new ByteArrayInputStream(new byte[512*1024])};
                default -> new Object[]{200,"video/mp4\r\nX: secret","0123456789".getBytes(StandardCharsets.US_ASCII)};
            };
            MoonSpiderStream.write(response, out);
            return new ByteArrayInputStream(out.toByteArray());
        };
        try (MoonSpiderStream stream = new MoonSpiderStream(source, closed::incrementAndGet)) {
            String url = stream.start();
            check(MoonSpiderStream.active(url,false) && !MoonSpiderStream.active(url+"x",true));
            check(request(url+"x","GET","").startsWith("HTTP/1.1 404"));
            check(request(url,"GET","bytes=0-1,3-").startsWith("HTTP/1.1 416"));
            check(request(url,"GET","bytes=1-\r\nRange: bytes=3-").startsWith("HTTP/1.1 416"));
            check(calls.get() == 0);
            check(request(url,"GET","").endsWith("\r\n\r\n"+"\0".repeat(512*1024)));
            check(request(url,"GET","bytes=2-4").contains("Content-Range: bytes 2-4/10\r\nAccept-Ranges: bytes\r\n\r\n234"));
            check(request(url,"GET","bytes=5-").isEmpty());
            check(request(url,"GET","bytes=99-").contains("Content-Range: bytes */10"));
            check(request(url,"GET","bytes=7-").endsWith("\r\n\r\n789"));
            check(request(url,"GET","bytes=-4").endsWith("\r\n\r\n6789"));
            check(request(url,"GET","bytes=12-").startsWith("HTTP/1.1 416"));
            String head = request(url,"HEAD","bytes=1-2");
            check(head.contains("Content-Length: 2\r\n") && head.endsWith("\r\n\r\n"));
            check(!MoonSpiderStream.active(url,true) && !MoonSpiderStream.active(url,false));
            try { request(url,"GET",""); throw new AssertionError(); }
            catch (ConnectException expected) { }
        }
        check(closed.get() == 1);
        System.out.println("STREAM_PROBE_OK");
    }
}

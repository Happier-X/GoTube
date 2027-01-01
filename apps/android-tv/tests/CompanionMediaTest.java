package com.moontvplus.tv;

import java.io.IOException;
import java.net.InetAddress;
import java.net.Proxy;
import java.net.UnknownHostException;
import java.util.Arrays;
import java.util.Collections;

import okhttp3.CookieJar;
import okhttp3.OkHttpClient;
import okhttp3.Protocol;
import okhttp3.Request;
import okhttp3.Response;
import okhttp3.ResponseBody;

/** Standalone transport checks. The last interceptor terminates all calls before network I/O. */
public final class CompanionMediaTest {
    private static void rejected(OkHttpClient client, Request request) throws Exception {
        try (Response unexpected = client.newCall(request).execute()) {
            throw new AssertionError("unexpected media request");
        } catch (IOException expected) {
            if (!"Invalid media request".equals(expected.getMessage())) throw expected;
        }
    }

    public static void main(String[] args) throws Exception {
        InetAddress external = InetAddress.getByName("8.8.8.8");
        for (String local : new String[]{"127.0.0.1", "10.0.0.2", "192.168.1.11", "::1", "fc00::1", "169.254.169.254"}) {
            InetAddress internal = InetAddress.getByName(local);
            OkHttpClient mixed = CompanionMedia.transport(host -> Arrays.asList(external, internal));
            try {
                mixed.dns().lookup("cdn.example");
                throw new AssertionError("mixed DNS result");
            } catch (UnknownHostException expected) {}
        }
        OkHttpClient client = CompanionMedia.transport(host -> Collections.singletonList(external))
                .newBuilder().addInterceptor(chain -> new Response.Builder().request(chain.request())
                        .protocol(Protocol.HTTP_1_1).code(200).message("ok")
                        .body(ResponseBody.create(new byte[0], null)).build()).build();
        if (!client.dns().lookup("cdn.example").get(0).equals(external) || client.followRedirects()
                || client.followSslRedirects() || client.proxy() != Proxy.NO_PROXY || client.cookieJar() != CookieJar.NO_COOKIES)
            throw new AssertionError("unsafe transport");
        Request ok = new Request.Builder().url("https://cdn.example/video.m3u8")
                .header("Referer", "https://watch.example/").header("User-Agent", "TV/1").build();
        java.util.Map<String,String> headers = Collections.singletonMap("Referer","https://watch.example/");
        Request sub = new Request.Builder().url("https://subtitle.example/test.vtt").build();
        if (CompanionMedia.mediaRequest(sub, "cdn.example", headers).header("Referer") != null ||
                CompanionMedia.mediaRequest(sub, "subtitle.example", headers).header("Referer") == null)
            throw new AssertionError("headers outside media host");
        try (Response response = client.newCall(ok).execute()) {
            if (response.code() != 200) throw new AssertionError("media blocked");
        }
        for (String url : new String[]{"https://127.0.0.1/key", "http://cdn.example/key", "https://tv.local/segment.ts",
                "https://[::1]/key", "https://cdn.example:9979/key", "https://user:password@cdn.example/key"})
            rejected(client, ok.newBuilder().url(url).build());
        for (String key : new String[]{"Cookie", "Authorization", "Proxy-Authorization"})
            rejected(client, ok.newBuilder().header(key, "private").build());
        for (String location : new String[]{"/next", "http://cdn.example/key", "https://other.example/key",
                "https://127.0.0.1/key", "https://cdn.example:9979/key", "/video.m3u8"}) {
            OkHttpClient redirect = CompanionMedia.HTTP.newBuilder().addInterceptor(chain -> {
                boolean done = chain.request().url().encodedPath().equals("/next");
                return new Response.Builder().request(chain.request()).protocol(Protocol.HTTP_1_1)
                        .code(done ? 200 : 302).header("Location", location).message("test")
                        .body(ResponseBody.create(new byte[0], null)).build();
            }).build();
            try (Response result = redirect.newCall(ok).execute()) {
                if (!location.equals("/next") || result.code() != 200 || !"TV/1".equals(result.request().header("User-Agent")))
                    throw new AssertionError("unexpected redirect");
            } catch (IOException expected) {
                if (location.equals("/next") || !"Invalid media redirect".equals(expected.getMessage())) throw expected;
            }
        }
        System.out.println("Companion media checks passed");
    }
}

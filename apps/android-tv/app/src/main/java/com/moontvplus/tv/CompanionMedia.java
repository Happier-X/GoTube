package com.moontvplus.tv;

import java.io.IOException;
import java.net.InetAddress;
import java.net.Proxy;
import java.net.UnknownHostException;
import java.util.List;

import okhttp3.Dns;
import okhttp3.Call;
import okhttp3.HttpUrl;
import okhttp3.OkHttpClient;
import okhttp3.Request;
import okhttp3.Response;

/** Separate from the pinned companion connection. No cookies, tokens or proxies. */
final class CompanionMedia {
    static final OkHttpClient HTTP = transport(Dns.SYSTEM);

    static Request mediaRequest(Request request, String videoHost, java.util.Map<String,String> headers) {
        if (!request.url().host().equals(videoHost)) return request;
        Request.Builder copy = request.newBuilder();
        for (java.util.Map.Entry<String,String> header : headers.entrySet())
            copy.header(header.getKey(), header.getValue());
        return copy.build();
    }

    // A separate TLS pool for the pinned companion only. Public subtitles
    // still use the ordinary public-only client, without pairing credentials.
    static Call.Factory relay(CompanionClient paired, String stream) throws Exception {
        String prefix = stream.substring(0, stream.lastIndexOf('/') + 1);
        paired.relayAuthorization(prefix, stream);
        CompanionClient.Identity identity = new CompanionClient.Identity(paired.pin);
        OkHttpClient host = new OkHttpClient.Builder().proxy(Proxy.NO_PROXY)
                .sslSocketFactory(identity.context().getSocketFactory(), identity)
                .hostnameVerifier((name, session) -> name.equals(paired.endpoint.split(":")[0])
                        && paired.pin.equals(identity.seen))
                .readTimeout(21, java.util.concurrent.TimeUnit.SECONDS)
                .followRedirects(false).followSslRedirects(false)
                .addInterceptor(chain -> {
                    Request req = chain.request();
                    if (!req.method().equals("GET")) throw new IOException("Invalid relay method");
                    String auth = paired.relayAuthorization(prefix, req.url().toString());
                    Request.Builder get = new Request.Builder().url(req.url()).header("Authorization", auth);
                    if (req.header("Range") != null) get.header("Range", req.header("Range"));
                    return chain.proceed(get.build());
                }).build();
        return request -> (request.url().toString().startsWith(prefix) ? host : HTTP).newCall(request);
    }

    static OkHttpClient transport(Dns resolver) {
        return new OkHttpClient.Builder()
                .proxy(Proxy.NO_PROXY)
                .followRedirects(false)
                .followSslRedirects(false)
                .dns(host -> {
                    // Validate the actual socket destinations, without a second DNS lookup.
                    List<InetAddress> addresses = resolver.lookup(host);
                    for (InetAddress address : addresses) {
                        if (!CompanionClient.publicAddress(address)) throw new UnknownHostException();
                    }
                    return addresses;
                })
                .addInterceptor(chain -> {
                    // Includes playlists, segments and encryption keys. Numeric IPs can
                    // bypass OkHttp's DNS hook, so enforce the URL policy here too.
                    Request request = chain.request();
                    if (!CompanionClient.videoAddress(request.url().toString())
                            || !request.method().equals("GET") || request.header("Cookie") != null
                            || request.header("Authorization") != null || request.header("Proxy-Authorization") != null)
                        throw new IOException("Invalid media request");
                    // Preserve same-origin HTTPS redirects without letting OkHttp
                    // redirect to another host or downgrade a protected request.
                    for (int hops = 0; ; hops++) {
                        Response response = chain.proceed(request);
                        String location = response.header("Location");
                        if (!response.isRedirect() || location == null) return response;
                        response.close();
                        HttpUrl next = request.url().resolve(location);
                        if (hops >= 5 || next == null || !request.url().host().equals(next.host())
                                || !CompanionClient.videoAddress(next.toString()))
                            throw new IOException("Invalid media redirect");
                        request = request.newBuilder().url(next).build();
                    }
                }).build();
    }
}

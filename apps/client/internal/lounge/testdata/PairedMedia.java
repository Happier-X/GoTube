package com.moontvplus.tv;

import java.io.BufferedReader;
import java.io.InputStreamReader;
import org.json.JSONObject;
import okhttp3.Call;
import okhttp3.Request;
import okhttp3.Response;

/** Use the same pinned transport as Media3 against the fixture server. */
public final class PairedMedia {
    public static void main(String[] args) throws Exception {
        String code = new BufferedReader(new InputStreamReader(System.in)).readLine();
        CompanionClient host = new CompanionClient(args[0], args[1], null);
        String token = host.post("pair", new JSONObject().put("code", code).put("name", "TV")).getString("token");
        CompanionClient tv = new CompanionClient(args[0], args[1], token);
        JSONObject film = tv.post("search", new JSONObject().put("site", "a").put("keyword", "film"))
                .getJSONArray("items").getJSONObject(0);
        JSONObject ep = tv.post("detail", film).getJSONArray("episodes").getJSONObject(0).put("site", "a");
        JSONObject choice = CompanionClient.streams(tv.post("play", ep), "SD").get(0);
        String url = tv.relayAddress(choice);
        if (url == null || url.contains(token)) throw new AssertionError("media route");
        Call.Factory transport = CompanionMedia.relay(tv, url);
        Request seek = new Request.Builder().url(url).header("Range", "bytes=2-5").build();
        try (Response result = transport.newCall(seek).execute()) {
            if (result.code() != 206 || !"cdef".equals(result.body().string())) throw new AssertionError("range response " + result.code());
        }
        tv.post("play", ep);
        try (Response stale = transport.newCall(seek).execute()) {
            if (stale.code() != 404) throw new AssertionError("stale media route");
        }
        tv.post("unpair", new JSONObject());
        try (Response denied = transport.newCall(seek).execute()) {
            if (denied.code() != 401) throw new AssertionError("unpaired");
        }
    }
}

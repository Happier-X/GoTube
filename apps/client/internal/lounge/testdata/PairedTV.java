package com.moontvplus.tv;

import java.io.BufferedReader;
import java.io.InputStreamReader;
import org.json.JSONObject;

/** Run from TestTVClientInterop against an isolated fixture catalog. */
public final class PairedTV {
    public static void main(String[] args) throws Exception {
        String pin = CompanionClient.probe(args[0]);
        if (!args[1].equals(pin)) throw new AssertionError("fingerprint");
        String code = new BufferedReader(new InputStreamReader(System.in)).readLine();
        CompanionClient first = new CompanionClient(args[0], pin, null);
        String token = first.post("pair", new JSONObject().put("code", code).put("name", "TV")).getString("token");
        CompanionClient tv = new CompanionClient(args[0], pin, token);
        String site = tv.post("state", new JSONObject()).getJSONArray("sites").getJSONObject(0).getString("id");
        JSONObject home = tv.post("search", new JSONObject().put("site", site));
        String category = home.getJSONArray("categories").getJSONObject(0).getString("id");
        JSONObject listing = tv.post("search", new JSONObject().put("site", site)
                .put("category", category).put("filters", new org.json.JSONArray().put(1)));
        if (!listing.getBoolean("more") || listing.getJSONArray("categories").length() != 1)
            throw new AssertionError("category");
        JSONObject query = new JSONObject().put("site", site).put("keyword", "Film").put("page", 1);
        JSONObject film = tv.post("search", query).getJSONArray("items").getJSONObject(0);
        JSONObject episode = tv.post("detail", film).getJSONArray("episodes").getJSONObject(0);
        JSONObject result = tv.post("play", episode.put("site", site));
        String media = result.getString("url");
        if (!media.equals("https://video.example/file.mp4")) throw new AssertionError("play");
        JSONObject choice = CompanionClient.streams(result, "SD").get(0);
        java.util.Map<String, String> headers = CompanionClient.mediaHeaders(choice);
        if (!"SD".equals(choice.getString("name")) || headers.size() != 2 || !"TV/1".equals(headers.get("User-Agent"))
                || !"https://watch.example/".equals(headers.get("Referer")) || result.toString().contains("private"))
            throw new AssertionError("media headers");
        tv.post("favorite", film.put("enabled", true));
        tv.post("progress", film.put("episode", episode.getString("name")).put("position", 10).put("duration", 80));
        JSONObject state = tv.post("state", new JSONObject());
        if (state.getJSONArray("history").getJSONObject(0).getInt("position") != 10) throw new AssertionError("history");
        JSONObject detail = tv.post("detail", film);
        // Reloading the detail expires the previous ID. A rejected play is
        // an empty queue so the player can advance to the next issued line.
        if (!CompanionClient.streams(tv.post("play", episode), "").isEmpty())
            throw new AssertionError("expired play must allow line fallback");
        if (!detail.getString("resumeID").equals(detail.getJSONArray("episodes").getJSONObject(0).getString("id")))
            throw new AssertionError("restore after reopening detail");
        tv.post("unpair", new JSONObject());
    }
}

package com.moontvplus.tv;

import org.json.JSONObject;

import java.io.IOException;
import java.net.InetAddress;

/** Standalone JVM smoke checks, no Android device or running companion needed. */
public final class CompanionClientTest {
    private static void check(boolean condition, String message) {
        if (!condition) throw new AssertionError(message);
    }

    public static void main(String[] args) throws Exception {
        CompanionPlayback.PictureWatch watch = new CompanionPlayback.PictureWatch();
        check(!watch.stalled(0, true) && !watch.stalled(4999, true), "first-frame grace");
        check(!watch.stalled(5000, false) && !watch.stalled(90000, true), "pause restarts wait");
        check(watch.stalled(95000, true) && !watch.stalled(96000, true), "one failover");
        watch = new CompanionPlayback.PictureWatch();
        watch.stalled(0, true);
        watch.rendered();
        check(!watch.stalled(5001, true), "real first frame");
        java.util.List<JSONObject> tracks = new java.util.ArrayList<>();
        check(CompanionPlayback.preferredSubtitle(tracks) == -1, "no subtitles");
        tracks.add(new JSONObject().put("lang", "en"));
        check(CompanionPlayback.preferredSubtitle(tracks) == 0, "subtitle fallback");
        tracks.add(new JSONObject().put("name", "繁体"));
        tracks.add(new JSONObject().put("lang", "ZH-Hans"));
        check(CompanionPlayback.preferredSubtitle(tracks) == 1, "first Chinese subtitle");
        check(CompanionClient.address(" 192.168.1.10 ").equals("192.168.1.10:9979"), "default port");
        check(CompanionClient.address("https://10.0.2.2:1234").equals("10.0.2.2:1234"), "custom port");
        check(CompanionClient.address("172.31.0.1").equals("172.31.0.1:9979"), "private address");
        for (String invalid : new String[]{"127.0.0.1", "10.0.0.01", "192.168.1.256", "172.32.0.1",
                "169.254.169.254", "8.8.8.8", "192.168.1.1:0", "192.168.1.1:65536",
                "user@10.0.0.1", "http://10.0.0.1", "10.0.0.1/a", "10.0.0.1?query", "10.0.0.1#frag"}) {
            try {
                CompanionClient.address(invalid);
                throw new AssertionError(invalid);
            } catch (IllegalArgumentException expected) {}
        }
        check(CompanionClient.videoAddress("https://video.example.com/stream.m3u8?x=1"), "media URL");
        check(CompanionClient.publicAddress(InetAddress.getByName("8.8.8.8")), "public address");
        for (String ip : new String[]{"127.0.0.1", "192.168.1.1", "169.254.169.254", "100.64.1.1",
                "0.0.0.0", "224.0.0.1", "::1", "fc00::1", "fe80::1"}) {
            check(!CompanionClient.publicAddress(InetAddress.getByName(ip)), ip);
        }
        for (String invalid : new String[]{"http://video.example.com/path", "https://10.0.0.1",
                "https://localhost", "https://tv.local", "file:///video", "javascript:dummy",
                "https://u:p@site.test/path", "https://example.com:9979/"}) {
            check(!CompanionClient.videoAddress(invalid), invalid);
        }
        String pin = "01234567".repeat(8);
        org.json.JSONArray list = new org.json.JSONArray();
        for (int i = 0; i < 5; i++) {
            list.put(new JSONObject().put("id", "id" + i).put("route", i < 3 ? 1 : 2)
                    .put("number", new int[]{1,2,4,5,6}[i]).put("name", "Episode").put("flag", "HD"));
        }
        check(CompanionPlayback.adjacent(list, 0, 1) == 1, "auto next");
        check(CompanionPlayback.adjacent(list, 1, -1) == 0, "previous");
        check(CompanionPlayback.adjacent(list, 1, 1) < 0, "missing episode");
        check(CompanionPlayback.adjacent(list, 2, 1) < 0, "same flag different route");
        check(CompanionPlayback.adjacent(list, 4, 1) < 0, "last episode");
        org.json.JSONArray visited = new org.json.JSONArray().put("origin");
        JSONObject other = new JSONObject().put("site", "target").put("id", "film");
        JSONObject detail = new JSONObject().put("episodes", list).put("item", other).put("matchID", "id3");
        check(CompanionPlayback.matchedIndex(detail, visited) == 3, "target episode by issued ID");
        check(CompanionPlayback.matchedIndex(detail, visited.put("target")) == -1, "site loop");
        check(CompanionPlayback.matchedIndex(detail.put("matchID", "bad"), new org.json.JSONArray()) == -1, "unknown episode");
        JSONObject sub = new JSONObject().put("url", "https://cdn.example/sub.srt").put("format", "srt");
        org.json.JSONArray subs = new org.json.JSONArray().put(sub).put(sub)
                .put(new JSONObject().put("url", "https://tv.local/sub.ass").put("format", "ass"))
                .put(new JSONObject().put("url", "https://cdn.example/b.vtt").put("format", "vtt").put("headers", new JSONObject()))
                .put(new JSONObject().put("url", "https://cdn.example/a.zip").put("format", "zip"));
        check(CompanionClient.subtitles(new JSONObject().put("subtitles", subs)).size() == 1, "public subtitle tracks");
        check(CompanionPlayback.resumeIndex(list, new JSONObject().put("resumeID","id1"), null) == 1, "exact resume");
        check(CompanionPlayback.resumeIndex(list, new JSONObject(), new JSONObject().put("episode","Episode")) == -1, "ambiguous resume");
        check(CompanionPlayback.startSeconds(8, 15, 100) == 8, "progress wins");
        check(CompanionPlayback.startSeconds(0, 15, 100) == 15, "intro");
        check(CompanionPlayback.startSeconds(0, 15, 25) == 0, "short clip");
        check(CompanionPlayback.startSeconds(23, 12, 0) == 23, "unknown duration");
        JSONObject progress = new JSONObject().put("position", 85).put("duration", 100);
        check(CompanionPlayback.resumeSeconds(progress) == 0 && !CompanionPlayback.finished(progress), "last 15 seconds");
        check(CompanionPlayback.resumeSeconds(progress.put("position", 84)) == 84, "normal resume");
        check(CompanionPlayback.resumeSeconds(progress.put("duration", 0)) == 84, "unknown length");
        check(CompanionPlayback.finished(progress.put("finished", true)), "explicit completion");
        list.getJSONObject(0).put("alternates", new org.json.JSONArray()
                .put("missing").put("id1").put("id3").put("id3").put("id4"));
        java.util.ArrayDeque<Integer> alternatives = CompanionPlayback.alternates(list, 0);
        check(alternatives.size() == 1 && alternatives.removeFirst() == 3, "one issued ID per other route");
        check(CompanionPlayback.alternates(list, -1).isEmpty(), "no saved episode");
        check(CompanionPlayback.reachedOutro(90000, 100000, 10), "outro");
        check(!CompanionPlayback.reachedOutro(90000, 100000, 0), "no outro");
        JSONObject first = new JSONObject().put("name", "HD").put("url", "https://cdn.example/hd");
        JSONObject last = new JSONObject().put("name", "SD").put("url", "https://cdn.example/sd");
        JSONObject play = new JSONObject().put("streams", new org.json.JSONArray()
                .put(first).put(first).put(new JSONObject().put("url", "file:///local")).put(last));
        check(CompanionClient.streams(play, "SD").get(0) == last, "preferred quality");
        check(CompanionClient.streams(play, "").size() == 2, "unique valid streams");
        check(CompanionClient.streams(first, "").size() == 1, "older server");
        JSONObject headers = new JSONObject().put("referer", "https://watch.example/").put("user-agent", "TV/1");
        first.put("headers", headers);
        check("TV/1".equals(CompanionClient.mediaHeaders(first).get("User-Agent")), "media UA");
        check("https://watch.example/".equals(CompanionClient.mediaHeaders(first).get("Referer")), "referer");
        for (String name : new String[]{"Cookie", "AUTHORIZATION", "Proxy-Authorization", "Host", "Range"}) {
            headers.put(name, "private");
            check(CompanionClient.streams(play, "").size() == 1, "blocked header " + name);
            headers.remove(name);
        }
        for (String bad : new String[]{"https://tv.local/", "https://user@site.test/", "https://site.test/?token=x",
                "https://127.0.0.1/", "http://site.test/"}) {
            headers.put("referer", bad);
            check(CompanionClient.mediaHeaders(first) == null, "bad referer");
        }
        headers.remove("referer");
        for (String bad : new String[]{"a\r\nCookie: private", "x".repeat(1025), "", "bad\tua"}) {
            headers.put("user-agent", bad);
            check(CompanionClient.mediaHeaders(first) == null, "bad UA");
        }
        check(CompanionClient.displayFingerprint(pin).equals(("01234567 ".repeat(8)).trim()), "full fingerprint");
        CompanionClient unauthenticated = new CompanionClient("10.0.0.1", pin, null);
        try {
            unauthenticated.post("state", new JSONObject());
            throw new AssertionError("missing token");
        } catch (IOException localRejection) {
            check(localRejection.getClass() == IOException.class, "request reached transport");
        }
        System.out.println("Companion client checks passed");
    }
}

package com.github.catvod.spider;

import java.util.List;

public final class DemoGuard extends com.github.catvod.crawler.Spider {
    @Override public String searchContent(String key, boolean quick, String page) {
        return "{\"list\":[{\"vod_id\":\"7\",\"vod_name\":\"心诉\"}]}";
    }
    @Override public String detailContent(List<String> ids) {
        return "{\"list\":[{\"vod_id\":\"7\",\"vod_name\":\"心诉\",\"vod_play_from\":\"demo\",\"vod_play_url\":\"第4集$episode4\"}]}";
    }
    @Override public String playerContent(String flag, String id, List<String> flags) {
        if (!flag.equals("demo") || !id.equals("episode4")) throw new AssertionError();
        return "{\"parse\":0,\"url\":\"https://video.example/4.mp4\"}";
    }
}

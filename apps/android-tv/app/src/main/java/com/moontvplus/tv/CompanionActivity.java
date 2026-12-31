package com.moontvplus.tv;

import android.app.Activity;
import android.app.AlertDialog;
import android.graphics.Color;
import android.graphics.Typeface;
import android.net.Uri;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.text.InputFilter;
import android.text.InputType;
import android.view.Gravity;
import android.view.View;
import android.view.WindowManager;
import android.widget.Button;
import android.widget.EditText;
import android.widget.FrameLayout;
import android.widget.LinearLayout;
import android.widget.MediaController;
import android.widget.ScrollView;
import android.widget.TextView;
import android.widget.Toast;
import android.widget.VideoView;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.IOException;
import java.util.Collections;
import java.util.Locale;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

/** A private, native companion surface shared by the WebView and GeckoView shells. */
public final class CompanionActivity extends Activity {
    private static final int ACCENT = 0xffff5a65;
    private static final ExecutorService IO = Executors.newSingleThreadExecutor();
    private final Handler ui = new Handler(Looper.getMainLooper());
    private CompanionStore store;
    private JSONObject profile;
    private JSONObject state = new JSONObject();
    private CompanionClient client;
    private LinearLayout column;
    private Runnable back;
    private int generation;
    private boolean busy;
    private VideoView video;
    private Runnable report;
    private Runnable closePlayer;
    private MediaController controls;

    @Override protected void onCreate(Bundle saved) {
        super.onCreate(saved);
        getWindow().addFlags(WindowManager.LayoutParams.FLAG_SECURE |
                WindowManager.LayoutParams.FLAG_FULLSCREEN);
        getWindow().getDecorView().setSystemUiVisibility(View.SYSTEM_UI_FLAG_HIDE_NAVIGATION |
                View.SYSTEM_UI_FLAG_FULLSCREEN | View.SYSTEM_UI_FLAG_IMMERSIVE_STICKY);
        store = new CompanionStore(this);
        page("客厅伴侣", this::finish);
        request(store::read, data -> {
            if (data == null) {
                connect();
            } else {
                restore(data);
                home();
                refresh(this::home);
            }
        });
    }

    private void restore(JSONObject data) {
        profile = data;
        client = new CompanionClient(data.optString("address"), data.optString("pin"), data.optString("token"));
        state = data.optJSONObject("state");
        if (state == null) state = new JSONObject();
    }

    private static JSONObject json(Object... values) {
        JSONObject out = new JSONObject();
        try {
            for (int i = 0; i < values.length; i += 2) out.put((String) values[i], values[i + 1]);
        } catch (Exception e) { throw new IllegalArgumentException(e); }
        return out;
    }

    private static JSONArray rows(JSONObject data, String key) {
        JSONArray rows = data.optJSONArray(key);
        return rows == null ? new JSONArray() : rows;
    }

    private interface Task { JSONObject run() throws Exception; }
    private interface Result { void show(JSONObject data); }

    private void request(Task task, Result result) {
        if (busy) return;
        busy = true;
        int id = ++generation;
        TextView status = label("正在连接…", 17);
        column.addView(status, 1);
        IO.execute(() -> {
            try {
                JSONObject data = task.run();
                ui.post(() -> {
                    if (generation != id || isFinishing()) return;
                    busy = false;
                    column.removeView(status);
                    result.show(data);
                });
            } catch (Exception error) {
                ui.post(() -> {
                    if (generation != id || isFinishing()) return;
                    busy = false;
                    column.removeView(status);
                    if (error instanceof CompanionClient.Rejected) {
                        if (profile == null) toast("配对码无效或已过期");
                        else {
                            clearProfile();
                            toast("授权已失效，请重新配对");
                        }
                    } else {
                        toast("请求失败，请检查伴侣地址、证书和网络后重试");
                    }
                });
            }
        });
    }

    private int dp(int value) { return Math.round(value * getResources().getDisplayMetrics().density); }

    private void page(String title, Runnable previous) {
        back = previous;
        ScrollView scroll = new ScrollView(this);
        scroll.setBackgroundColor(0xff0b0c10);
        column = new LinearLayout(this);
        column.setOrientation(LinearLayout.VERTICAL);
        column.setPadding(dp(52), dp(26), dp(52), dp(32));
        scroll.addView(column);
        setContentView(scroll);
        TextView heading = label(title, 25);
        heading.setTypeface(Typeface.DEFAULT_BOLD);
        column.addView(heading);
    }

    private TextView label(String value, int size) {
        TextView label = new TextView(this);
        label.setText(value);
        label.setTextColor(size >= 20 ? Color.WHITE : 0xffc4c7ce);
        label.setTextSize(size);
        label.setPadding(0, dp(9), 0, dp(9));
        return label;
    }

    private EditText field(String hint, int inputType, int limit) {
        EditText field = new EditText(this);
        field.setHint(hint);
        field.setTextColor(Color.WHITE);
        field.setHintTextColor(0xff9699a1);
        field.setSingleLine();
        field.setSaveEnabled(false);
        field.setInputType(inputType);
        field.setFilters(new InputFilter[]{new InputFilter.LengthFilter(limit)});
        column.addView(field);
        return field;
    }

    private Button action(String title, Runnable run) {
        Button button = new Button(this);
        button.setAllCaps(false);
        button.setText(title);
        button.setTextSize(17);
        button.setTextColor(Color.WHITE);
        button.setGravity(Gravity.START | Gravity.CENTER_VERTICAL);
        button.setBackgroundColor(0xff23262f);
        button.setPadding(dp(18), dp(8), dp(18), dp(8));
        button.setOnFocusChangeListener((v, focused) -> v.setBackgroundColor(focused ? ACCENT : 0xff23262f));
        button.setOnClickListener(v -> { if (!busy) run.run(); });
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2);
        params.topMargin = dp(6);
        column.addView(button, params);
        return button;
    }

    private void toast(String message) {
        Toast.makeText(this, message, Toast.LENGTH_LONG).show();
    }

    private void connect() {
        page("连接客厅伴侣", this::finish);
        column.addView(label("在同一局域网内打开 Windows 或 Docker 伴侣，输入其 IPv4 地址和端口。", 17));
        EditText address = field("192.168.1.10:9979", InputType.TYPE_CLASS_TEXT |
                InputType.TYPE_TEXT_VARIATION_URI, 40);
        action("查看证书指纹", () -> {
            try {
                String endpoint = CompanionClient.address(address.getText().toString());
                request(() -> json("pin", CompanionClient.probe(endpoint)),
                        data -> pair(endpoint, data.optString("pin")));
            } catch (IllegalArgumentException badInput) {
                toast("请输入局域网 IPv4 地址，可附端口号");
            }
        });
    }

    private void pair(String endpoint, String pin) {
        page("核对证书  ·  " + endpoint, this::connect);
        column.addView(label("请与伴侣上显示的 SHA-256 指纹逐组核对。如有不同，请按返回键退出。", 17));
        TextView fingerprint = label(CompanionClient.displayFingerprint(pin.substring(0, 32)) + "\n"
                + CompanionClient.displayFingerprint(pin.substring(32)), 20);
        fingerprint.setTypeface(Typeface.MONOSPACE);
        column.addView(fingerprint);
        EditText code = field("输入伴侣显示的 8 位配对码", InputType.TYPE_CLASS_NUMBER |
                InputType.TYPE_NUMBER_VARIATION_PASSWORD, 8);
        action("确认指纹一致并配对", () -> {
            String digits = code.getText().toString();
            if (!digits.matches("[0-9]{8}")) { toast("请输入完整的 8 位配对码"); return; }
            code.setText("");
            CompanionClient pairing = new CompanionClient(endpoint, pin, null);
            request(() -> {
                String token = pairing.post("pair", json("code", digits, "name", "GoTube TV"))
                        .getString("token");
                if (!token.matches("[A-Za-z0-9._~+/=-]{16,512}")) throw new IOException();
                JSONObject data = json("address", endpoint, "pin", pin, "token", token);
                if (!store.save(data)) ui.post(() -> toast("此设备无法加密保存，本次退出后需重新配对"));
                return data;
            }, data -> {
                restore(data);
                home();
                refresh(this::home);
            });
        });
    }

    private void refresh(Runnable next) {
        CompanionClient server = client;
        JSONObject current = profile;
        request(() -> {
            JSONObject updated = server.post("state", json());
            current.put("state", updated);
            store.save(current);
            return updated;
        }, updated -> { state = updated; next.run(); });
    }

    private void home() {
        page("客厅伴侣  ·  " + client.endpoint, this::finish);
        group("可用片源", "sites");
        group("收藏", "favorites");
        group("历史进度", "history");
        group("同步订阅", "subscriptions");
        action("刷新订阅、收藏和历史", () -> refresh(this::home));
        action("断开并返回电视首页", this::finish);
        action("解除配对", () -> forget(true));
        action("仅忘记本机配对", () -> forget(false));
    }

    private void group(String title, String key) {
        action(title + "  ·  " + rows(state, key).length(), () -> list(title, key, 0));
    }

    private void list(String title, String key, int start) {
        JSONArray items = rows(state, key);
        if (start >= items.length()) start = 0;
        int first = start;
        int end = Math.min(first + 40, items.length());
        page(title + "  ·  " + items.length(), this::home);
        if (items.length() == 0) column.addView(label("暂无内容，可返回伴侣首页刷新", 17));
        if (first > 0) action("上一页", () -> list(title, key, first - 40));
        Runnable previous = () -> list(title, key, first);
        for (int i = first; i < end; i++) {
            JSONObject item = items.optJSONObject(i);
            if (item == null) continue;
            if (key.equals("subscriptions")) column.addView(label(item.optString("name"), 17));
            else if (key.equals("sites")) action(item.optString("name"), () -> browse(item, "", 1, previous));
            else entry(item, previous);
        }
        if (end < items.length()) action("下一页", () -> list(title, key, end));
    }

    private void forget(boolean revoke) {
        new AlertDialog.Builder(this)
                .setMessage(revoke ? "在伴侣上撤销授权，并清除本机数据？"
                        : "清除本机配对及缓存？请另行在伴侣上撤销授权。")
                .setNegativeButton("取消", null)
                .setPositiveButton("确认", (dialog, which) -> request(() -> {
                    if (revoke) client.post("unpair", json());
                    return null;
                }, ignored -> clearProfile())).show();
    }

    private void clearProfile() {
        IO.execute(store::clear);
        profile = null;
        client = null;
        state = new JSONObject();
        connect();
    }

    private void browse(JSONObject site, String keyword, int number, Runnable sites) {
        page(site.optString("name"), sites);
        EditText search = field("输入片名，留空查看首页推荐", InputType.TYPE_CLASS_TEXT, 80);
        search.setText(keyword);
        action("搜索 / 首页推荐", () -> browse(site, search.getText().toString().trim(), 1, sites));
        if (number > 1) action("上一页", () -> browse(site, keyword, number - 1, sites));
        request(() -> client.post("search", json("site", site.optString("id"),
                "keyword", keyword, "page", number)), data -> {
            JSONArray items = rows(data, "items");
            // Keep results and focus when returning from a detail screen.
            ScrollView results = (ScrollView) column.getParent();
            Runnable previous = () -> {
                setContentView(results);
                column = (LinearLayout) results.getChildAt(0);
                back = sites;
            };
            column.addView(label("第 " + number + " 页  ·  " + items.length(), 20));
            for (int i = 0; i < items.length(); i++) {
                JSONObject item = items.optJSONObject(i);
                if (item != null) entry(item, previous);
            }
            if (!keyword.isEmpty() && number < 1000 && items.length() > 0)
                action("下一页", () -> browse(site, keyword, number + 1, sites));
        });
    }

    private static String time(int seconds) {
        return String.format(Locale.ROOT, "%d:%02d:%02d", seconds / 3600, seconds / 60 % 60, seconds % 60);
    }

    private void entry(JSONObject item, Runnable previous) {
        String text = item.optString("title") + "  ·  " + item.optString("source");
        if (item.has("position")) text += "  " + item.optString("episode") + "  " + time(item.optInt("position"));
        if (item.optString("site").isEmpty() || item.optString("id").isEmpty()) {
            column.addView(label(text, 17));
        } else {
            action(text, () -> detail(item, previous));
        }
    }

    private JSONObject find(String list, JSONObject item) {
        JSONArray items = rows(state, list);
        for (int i = 0; i < items.length(); i++) {
            JSONObject row = items.optJSONObject(i);
            if (row != null && row.optString("site").equals(item.optString("site"))
                    && row.optString("id").equals(item.optString("id"))) return row;
        }
        return null;
    }

    private void detail(JSONObject item, Runnable previous) {
        String site = item.optString("site"), id = item.optString("id");
        request(() -> client.post("detail", json("site", site, "id", id)),
                data -> episodes(item, previous, data, ""));
    }

    private void episodes(JSONObject item, Runnable previous, JSONObject data, String focusId) {
        String site = item.optString("site"), id = item.optString("id");
        String title = data.optString("title", item.optString("title"));
        page(title, previous);
        boolean favorite = find("favorites", item) != null;
        Button toggle = action(favorite ? "取消收藏" : "加入收藏", () ->
                request(() -> client.post("favorite", json("site", site, "id", id,
                        "title", title, "enabled", !favorite)), ignored ->
                        refresh(() -> episodes(item, previous, data, ""))));
        toggle.requestFocus();
        JSONArray episodes = rows(data, "episodes");
        column.addView(label("选集  ·  " + episodes.length(), 20));
        JSONObject history = find("history", item);
        for (int i = 0; i < episodes.length(); i++) {
            JSONObject episode = episodes.optJSONObject(i);
            if (episode == null) continue;
            String name = episode.optString("name");
            int resume = history != null && name.equals(history.optString("episode"))
                    && history.optInt("position") < history.optInt("duration") - 5
                    ? history.optInt("position") : 0;
            String text = episode.optString("flag") + "  ·  " + name;
            if (resume > 0) text += "  从 " + time(resume) + " 继续";
            String episodeId = episode.optString("id");
            Button choice = action(text, () -> request(() -> client.resolveVideo(json("site", site,
                    "id", episodeId, "flag", episode.optString("flag"))),
                    response -> play(response.optString("url"), item, name, resume,
                            () -> episodes(item, previous, data, episodeId))));
            if (episodeId.equals(focusId)) choice.requestFocus();
        }
    }

    private void play(String url, JSONObject item, String episode, int resume, Runnable after) {
        if (!CompanionClient.videoAddress(url)) { toast("仅支持公开的 HTTPS 直连视频"); return; }
        VideoView player = new VideoView(this);
        video = player;
        FrameLayout screen = new FrameLayout(this);
        screen.setBackgroundColor(Color.BLACK);
        screen.addView(player, new FrameLayout.LayoutParams(-1, -1, Gravity.CENTER));
        column.setVisibility(View.INVISIBLE);
        addContentView(screen, new FrameLayout.LayoutParams(-1, -1));
        controls = new MediaController(this);
        player.setMediaController(controls);
        player.setOnPreparedListener(media -> {
            if (video != player) return;
            if (resume > 0 && resume < player.getDuration() / 1000) player.seekTo(resume * 1000);
            player.start();
            report = new Runnable() {
                @Override public void run() {
                    if (video != player) return;
                    if (player.isPlaying()) progress(item, episode, player.getCurrentPosition(), player.getDuration());
                    ui.postDelayed(this, 30000);
                }
            };
            ui.postDelayed(report, 30000);
        });
        player.setOnCompletionListener(media -> {
            if (video == player) stop(item, episode, true, after);
        });
        player.setOnErrorListener((media, what, extra) -> {
            if (video == player) { toast("播放失败，请尝试其他线路"); stop(item, episode, false, after); }
            return true;
        });
        player.requestFocus();
        closePlayer = () -> stop(item, episode, false, after);
        player.setVideoURI(Uri.parse(url), Collections.singletonMap("android-allow-cross-domain-redirect", "0"));
    }

    private void progress(JSONObject item, String episode, int position, int duration) {
        if (position < 1000 || duration < 1000) return;
        CompanionClient server = client;
        JSONObject body = json("site", item.optString("site"), "id", item.optString("id"),
                "title", item.optString("title"), "episode", episode,
                "position", position / 1000, "duration", duration / 1000);
        IO.execute(() -> {
            try { server.post("progress", body); }
            catch (Exception ignored) { /* Retry with the latest position at the next checkpoint. */ }
        });
    }

    private void stop(JSONObject item, String episode, boolean complete, Runnable after) {
        VideoView player = video;
        video = null;
        if (report != null) ui.removeCallbacks(report);
        controls.hide();
        int duration = player.getDuration();
        progress(item, episode, complete ? duration : player.getCurrentPosition(), duration);
        player.stopPlayback();
        FrameLayout screen = (FrameLayout) player.getParent();
        ((android.view.ViewGroup) screen.getParent()).removeView(screen);
        column.setVisibility(View.VISIBLE);
        closePlayer = null;
        if (!isFinishing()) refresh(after);
    }

    @Override public void onBackPressed() {
        if (closePlayer != null) closePlayer.run();
        else {
            generation++;
            busy = false;
            if (client != null) client.cancel();
            back.run();
        }
    }

    @Override protected void onPause() {
        if (closePlayer != null) closePlayer.run();
        super.onPause();
    }

    @Override protected void onDestroy() {
        generation++;
        ui.removeCallbacksAndMessages(null);
        super.onDestroy();
    }
}

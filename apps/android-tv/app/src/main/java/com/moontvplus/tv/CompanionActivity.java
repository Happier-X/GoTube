package com.moontvplus.tv;

import android.app.Activity;
import android.app.AlertDialog;
import android.graphics.Color;
import android.graphics.Bitmap;
import android.graphics.BitmapFactory;
import android.util.Base64;
import android.widget.ImageView;
import android.graphics.Typeface;
import android.os.SystemClock;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.text.InputFilter;
import android.text.InputType;
import android.view.Gravity;
import android.view.KeyEvent;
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

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.IOException;
import java.util.ArrayDeque;
import java.util.List;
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
    private boolean paused;
    private CompanionVideo video;
    private Runnable report;
    private Runnable prepareTimeout;
    private Runnable closePlayer;
    private MediaController controls;
    private Playback playing;
    private Login login;
    private boolean autoNext;
    private int seekSeconds;

    @Override protected void onCreate(Bundle saved) {
        super.onCreate(saved);
        getWindow().addFlags(WindowManager.LayoutParams.FLAG_SECURE |
                WindowManager.LayoutParams.FLAG_FULLSCREEN);
        getWindow().getDecorView().setSystemUiVisibility(View.SYSTEM_UI_FLAG_HIDE_NAVIGATION |
                View.SYSTEM_UI_FLAG_FULLSCREEN | View.SYSTEM_UI_FLAG_IMMERSIVE_STICKY);
        store = new CompanionStore(this);
        autoNext = getPreferences(MODE_PRIVATE).getBoolean("autoNext", false);
        seekSeconds = getPreferences(MODE_PRIVATE).getInt("seekSeconds", 10);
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
        action("自动连播  ·  " + (autoNext ? "开" : "关"), () -> {
            autoNext = !autoNext;
            getPreferences(MODE_PRIVATE).edit().putBoolean("autoNext", autoNext).apply();
            home();
        });
        action("遥控器快进快退  ·  " + seekSeconds + " 秒", () ->
                new AlertDialog.Builder(this).setTitle("快进快退步长")
                        .setItems(new String[]{"10 秒", "30 秒", "60 秒"}, (dialog, which) -> {
                            seekSeconds = new int[]{10, 30, 60}[which];
                            getPreferences(MODE_PRIVATE).edit().putInt("seekSeconds", seekSeconds).apply();
                            home();
                        }).show());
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
        browse(site, keyword, number, sites, null, new JSONArray(), 0);
    }

    private void browse(JSONObject site, String keyword, int number, Runnable sites,
                        JSONObject directory, JSONArray filters, int depth) {
        page(directory == null ? site.optString("name") : directory.optString("name"), sites);
        if (directory == null) {
            EditText search = field("输入片名，留空查看首页推荐", InputType.TYPE_CLASS_TEXT, 80);
            search.setText(keyword);
            action("搜索 / 首页推荐", () -> browse(site, search.getText().toString().trim(), 1, sites));
        }
        if (number > 1) action("上一页", () -> browse(site, keyword, number - 1, sites, directory, filters, depth));
        request(() -> client.post("search", json("site", site.optString("id"),
                "keyword", keyword, "page", number, "filters", filters,
                "category", directory == null ? "" : directory.optString("id"))), data -> {
            JSONArray items = rows(data, "items");
            // Keep results and focus when returning from a detail screen.
            ScrollView results = (ScrollView) column.getParent();
            Runnable previous = () -> {
                setContentView(results);
                column = (LinearLayout) results.getChildAt(0);
                back = sites;
            };
            JSONArray groups = rows(data, "filters");
            for (int i = 0; i < groups.length(); i++) {
                int index = i;
                JSONObject group = groups.optJSONObject(i);
                if (group == null) continue;
                JSONArray options = rows(group, "options");
                String[] labels = new String[options.length() + 1];
                labels[0] = "全部";
                for (int j = 1; j < labels.length; j++) labels[j] = options.optString(j - 1);
                int current = filters.optInt(index);
                String name = group.optString("name");
                action(name + "  ·  " + labels[current >= 0 && current < labels.length ? current : 0], () ->
                        new AlertDialog.Builder(this).setTitle(name).setItems(labels, (dialog, choice) -> {
                            JSONArray selected = new JSONArray();
                            for (int k = 0; k < groups.length(); k++)
                                selected.put(k == index ? choice : filters.optInt(k));
                            browse(site, "", 1, sites, directory, selected, depth);
                        }).show());
            }
            JSONArray folders = rows(data, "categories");
            if (folders.length() > 0) column.addView(label("分类与目录", 20));
            for (int i = 0; i < folders.length(); i++) {
                JSONObject child = folders.optJSONObject(i);
                if (child != null) action(child.optString("name") + "  ›", () -> {
                    if (depth >= 12) { toast("目录层级过深，请返回上一级"); return; }
                    browse(site, "", 1, previous, child, new JSONArray(), depth + 1);
                });
            }
            column.addView(label("第 " + number + " 页  ·  " + items.length() + " 部影片", 20));
            for (int i = 0; i < items.length(); i++) {
                JSONObject item = items.optJSONObject(i);
                if (item != null) entry(item, previous);
            }
            if (number < 1000 && data.optBoolean("more", !keyword.isEmpty() && items.length() > 0))
                action("下一页", () -> browse(site, keyword, number + 1, sites, directory, filters, depth));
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
        if (item.optBoolean("temporary")) {
            column.addView(label("此片源使用临时编号，仅支持播放", 17));
        } else {
            boolean favorite = find("favorites", item) != null;
            action(favorite ? "取消收藏" : "加入收藏", () ->
                    request(() -> client.post("favorite", json("site", site, "id", id,
                            "title", title, "enabled", !favorite)), ignored ->
                            refresh(() -> episodes(item, previous, data, ""))));
        }
        JSONArray episodes = rows(data, "episodes");
        JSONObject history = find("history", item);
        JSONObject progress = data.has("resumeID") ? data : history;
        int saved = CompanionPlayback.resumeIndex(episodes, data, history);
        int position = CompanionPlayback.resumeSeconds(progress);
        boolean finished = CompanionPlayback.finished(progress);
        int suggested = finished ? CompanionPlayback.adjacent(episodes, saved, 1) : saved;
        String preferred = progress == null ? "" : progress.optString("quality");
        Series series = new Series(item, previous, data);
        ArrayDeque<Integer> sameEpisode = CompanionPlayback.alternates(episodes, saved);
        if (suggested >= 0 && (finished || position > 0)) {
            Button resumeButton = action((finished ? "播放下一集" : "继续观看") + "  ·  "
                    + episodes.optJSONObject(suggested).optString("name"),
                    () -> series.open(suggested, finished ? 0 : position, preferred, true));
            if (focusId.isEmpty()) resumeButton.requestFocus();
        }
        column.addView(label("选集  ·  " + episodes.length() + (autoNext ? "  ·  自动连播" : ""), 20));
        if (data.optInt("intro") > 0 || data.optInt("outro") > 0)
            column.addView(label("片头 " + data.optInt("intro") + " 秒  ·  连播片尾 "
                    + data.optInt("outro") + " 秒", 17));
        for (int i = 0; i < episodes.length(); i++) {
            JSONObject episode = episodes.optJSONObject(i);
            if (episode == null) continue;
            String name = episode.optString("name");
            int index = i;
            int resume = !finished && (i == saved || sameEpisode.contains(i)) ? position : 0;
            String text = episode.optString("flag") + "  ·  " + name;
            if (resume > 0) text += "  从 " + time(resume) + " 继续";
            String episodeId = episode.optString("id");
            Button choice = action(text, () -> series.open(index, resume, preferred, true));
            if (episodeId.equals(focusId)) choice.requestFocus();
        }
    }

    private final class Series {
        final JSONObject item, detail;
        final JSONArray list;
        final Runnable previous;

        Series(JSONObject item, Runnable previous, JSONObject detail) {
            this.item = item;
            this.detail = detail;
            this.previous = previous;
            list = rows(detail, "episodes");
        }

        void open(int index, int resume, String preferred, boolean manual) {
            if (list.optJSONObject(index) == null || paused || busy) return;
            new Playback(this, index, resume, preferred).resolve(manual);
        }
    }

    private final class Login {
        final CompanionClient host = client;
        final JSONObject body;
        final AlertDialog dialog;
        final ImageView qr = new ImageView(CompanionActivity.this);
        final Result finish;
        String previous = "";

        Login(String ticket, String flag, Result finish) {
            this.finish = finish;
            body = json("ticket", ticket);
            qr.setAdjustViewBounds(true);
            qr.setMaxHeight(Math.min(dp(260), getResources().getDisplayMetrics().heightPixels / 2));
            qr.setVisibility(View.GONE);
            qr.setBackgroundColor(Color.WHITE);
            qr.setPadding(dp(10), dp(10), dp(10), dp(10));
            dialog = new AlertDialog.Builder(CompanionActivity.this)
                    .setTitle(flag + " · 网盘播放")
                    .setMessage("正在获取播放地址…")
                    .setView(qr)
                    .setNegativeButton("取消", (d, which) -> cancel())
                    .setOnCancelListener(d -> cancel()).create();
            dialog.getWindow().addFlags(WindowManager.LayoutParams.FLAG_SECURE);
        }

        void cancel() {
            if (login != this) return;
            login = null;
            dialog.dismiss();
            host.cancel();
            IO.execute(() -> {
                try { host.post("logincancel", body); } catch (Exception ignored) {}
            });
        }

        void poll() {
            if (login != this) return;
            IO.execute(() -> {
                try {
                    JSONObject data = host.post("loginpoll", body);
                    String image = data.optString("image");
                    Bitmap bitmap = image.isEmpty() || image.equals(previous) ? null : decode(image);
                    ui.post(() -> {
                        if (login != this) return;
                        if (!data.has("ticket")) {
                            login = null;
                            dialog.dismiss();
                            finish.show(data);
                            return;
                        }
                        if (!image.equals(previous)) {
                            previous = image;
                            qr.setImageBitmap(bitmap);
                            qr.setVisibility(bitmap == null ? View.GONE : View.VISIBLE);
                            dialog.setMessage(bitmap == null ? "正在重试播放…" :
                                    "请使用对应网盘 App 扫码，确认授权后将自动重试播放。");
                        }
                        ui.postDelayed(this::poll, 1000);
                    });
                } catch (Exception error) {
                    ui.post(() -> {
                        if (login != this) return;
                        cancel();
                        toast("网盘播放请求失败，请重新选集");
                    });
                }
            });
        }

        Bitmap decode(String image) throws IOException {
            if (image.length() > 512 * 1024) throw new IOException();
            byte[] raw = Base64.decode(image, Base64.DEFAULT);
            BitmapFactory.Options options = new BitmapFactory.Options();
            options.inJustDecodeBounds = true;
            BitmapFactory.decodeByteArray(raw, 0, raw.length, options);
            if (options.outWidth != options.outHeight || options.outWidth < 32 ||
                    options.outWidth > 1536 || !"image/png".equals(options.outMimeType)) throw new IOException();
            Bitmap bitmap = BitmapFactory.decodeByteArray(raw, 0, raw.length);
            if (bitmap == null) throw new IOException();
            return bitmap;
        }
    }

    // One bounded retry queue per requested episode. Resolve each route only
    // when needed, so progress always belongs to the active episode ID.
    private final class Playback {
        final JSONObject item;
        final Series series;
        final ArrayDeque<Integer> lines;
        JSONObject episode;
        int index;
        List<JSONObject> choices;
        List<JSONObject> subtitles;
        JSONArray visited = new JSONArray();
        long started = SystemClock.elapsedRealtime();
        int resume;
        String quality;

        Playback(Series series, int index, int resume, String preferred) {
            this.series = series;
            this.index = index;
            item = series.item;
            this.resume = resume;
            quality = preferred;
            lines = CompanionPlayback.alternates(series.list, index);
        }

        void resolve(boolean manual) {
            episode = series.list.optJSONObject(index);
            long remaining = 40000 - (SystemClock.elapsedRealtime() - started);
            if (remaining <= 0) { toast("切换片源超时，请重新选集"); return; }
            JSONObject body = json("site", item.optString("site"), "id", episode.optString("id"),
                    "flag", episode.optString("flag"), "budgetMS", remaining, "scan", true);
            request(() -> client.post("play", body), response -> {
                String ticket = response.optString("ticket");
                if (!ticket.isEmpty()) {
                    login = new Login(ticket, episode.optString("flag"), data -> {
                        started = SystemClock.elapsedRealtime();
                        resolved(data, manual);
                    });
                    if (paused) { login.cancel(); return; }
                    login.dialog.show();
                    login.poll();
                    return;
                }
                resolved(response, manual);
            });
        }

        void resolved(JSONObject response, boolean manual) {
            if (paused) return;
            choices = CompanionClient.streams(response, quality);
            subtitles = CompanionClient.subtitles(response);
            if (choices.isEmpty() && response.optBoolean("loginRequired")) {
                new AlertDialog.Builder(CompanionActivity.this)
                        .setTitle(episode.optString("flag") + " · 需要网盘登录")
                        .setMessage("请在伴侣主机上完成该网盘的登录或扫码授权。完成后可继续播放本集。")
                        .setPositiveButton("已登录，重试", (dialog, which) -> {
                            started = SystemClock.elapsedRealtime();
                            resolve(manual);
                        }).setNegativeButton("取消", null).show();
                return;
            }
            if (manual && choices.size() > 1) choose();
            else attempt();
        }

        void elsewhere(long remaining) {
            visited.put(item.optString("site"));
            JSONObject body = json("site", item.optString("site"), "id", episode.optString("id"),
                    "flag", episode.optString("flag"), "exclude", visited, "budgetMS", remaining);
            request(() -> client.post("elsewhere", body), data -> {
                int target = CompanionPlayback.matchedIndex(data, visited);
                if (target < 0) { toast("未找到其他可用的同集片源"); return; }
                JSONObject other = data.optJSONObject("item");
                episodes(other, series.previous, data, data.optString("matchID"));
                if (paused) return;
                toast("已切换片源  ·  " + other.optString("source"));
                int position = resume;
                if (position == 0 && data.optString("matchID").equals(data.optString("resumeID")))
                    position = CompanionPlayback.resumeSeconds(data);
                Playback next = new Playback(new Series(other, series.previous, data), target, position, quality);
                next.started = started;
                next.visited = visited;
                next.resolve(false);
            });
        }

        void changeLine(boolean manual) {
            long remaining = 40000 - (SystemClock.elapsedRealtime() - started);
            if (!manual && lines.isEmpty() && remaining > 0 && visited.length() < 3) {
                elsewhere(remaining);
                return;
            }
            if (lines.isEmpty() || (!manual && SystemClock.elapsedRealtime() - started > 40000)) {
                toast(manual ? "没有可切换的同集线路" : "播放失败，请尝试其他线路");
                return;
            }
            if (manual) {
                checkpoint();
                releaseVideo(video);
                started = SystemClock.elapsedRealtime();
            }
            index = lines.removeFirst();
            toast("切换线路  ·  " + series.list.optJSONObject(index).optString("flag"));
            resolve(false);
        }

        void checkpoint() {
            int position = video.getCurrentPosition();
            if (position >= 1000) resume = position / 1000;
            progress(this, position, video.getDuration());
        }

        int adjacent(int direction) {
            return CompanionPlayback.adjacent(series.list, index, direction);
        }

        void changeEpisode(int direction, boolean complete) {
            int target = adjacent(direction);
            if (target < 0) { toast("当前线路没有相邻分集"); return; }
            int duration = video.getDuration();
            progress(this, complete ? duration : video.getCurrentPosition(), duration);
            releaseVideo(video);
            series.open(target, 0, quality, false);
        }

        void choose() {
            if (paused) return;
            long opened = SystemClock.elapsedRealtime();
            String[] labels = new String[choices.size()];
            for (int i = 0; i < choices.size(); i++) {
                String name = choices.get(i).optString("name");
                labels[i] = name.isEmpty() ? "线路 " + (i + 1) : name;
            }
            new AlertDialog.Builder(CompanionActivity.this).setTitle("选择画质 · 失败后自动尝试其他地址")
                    .setItems(labels, (dialog, index) -> {
                        started += SystemClock.elapsedRealtime() - opened;
                        choices.add(0, choices.remove(index));
                        attempt();
                    }).setNegativeButton("取消", null).show();
        }

        JSONObject relayCandidate;

        void attempt() {
            if (paused || isFinishing()) return;
            if (SystemClock.elapsedRealtime() - started >= 40000) {
                toast("未能在 40 秒内完成播放，请重试");
                return;
            }
            if (choices.isEmpty()) { changeLine(false); return; }
            JSONObject row = choices.remove(0);
            quality = row.optString("name");
            relayCandidate = client.relayAddress(row) == null ? null : row;
            play(row, this, null);
        }

        void failed(CompanionVideo player) {
            if (video != player) return;
            if (started == 0) {
                started = SystemClock.elapsedRealtime();
                checkpoint();
            }
            releaseVideo(player);
            if (relayCandidate != null && SystemClock.elapsedRealtime() - started < 40000) {
                JSONObject row = relayCandidate;
                relayCandidate = null;
                String address = client.relayAddress(row);
                if (address != null) {
                    toast("正在通过伴侣重试当前画质");
                    play(row, this, address);
                    return;
                }
            }
            if (!choices.isEmpty()) toast("正在尝试本集其他地址");
            attempt();
        }
    }

    private void play(JSONObject row, Playback playback, String relay) {
        okhttp3.Call.Factory calls = CompanionMedia.HTTP;
        String paired = client.relayAddress(row);
        if (paired != null) {
            try { calls = CompanionMedia.relay(client, paired); }
            catch (Exception unavailable) {
                if (relay != null) { playback.attempt(); return; }
                paired = null;
            }
        }
        controls = new MediaController(this);
        CompanionVideo player = new CompanionVideo(this, controls, relay == null
                ? CompanionClient.mediaHeaders(row) : java.util.Collections.emptyMap(), calls, paired);
        video = player;
        playing = playback;
        FrameLayout screen = new FrameLayout(this);
        screen.setBackgroundColor(Color.BLACK);
        screen.addView(player, new FrameLayout.LayoutParams(-1, -1, Gravity.CENTER));
        TextView captions = label("", 23);
        captions.setGravity(Gravity.CENTER);
        captions.setShadowLayer(5, 2, 2, Color.BLACK);
        FrameLayout.LayoutParams layout = new FrameLayout.LayoutParams(-1, -2, Gravity.BOTTOM);
        layout.bottomMargin = dp(28);
        screen.addView(captions, layout);
        column.setVisibility(View.INVISIBLE);
        addContentView(screen, new FrameLayout.LayoutParams(-1, -1));
        player.requestFocus();
        closePlayer = () -> stop(playback, false);
        prepareTimeout = () -> playback.failed(player);
        long remaining = 40000 - (SystemClock.elapsedRealtime() - playback.started);
        ui.postDelayed(prepareTimeout, Math.max(1, Math.min(30000, remaining)));
        player.open(relay == null ? row.optString("url") : relay, playback.subtitles, captions, () -> {
            if (video != player) return;
            ui.removeCallbacks(prepareTimeout);
            int start = CompanionPlayback.startSeconds(playback.resume,
                    playback.series.detail.optInt("intro"), player.getDuration() / 1000);
            if (start > 0) player.seekTo(start * 1000);
            player.start();
            report = new Runnable() {
                int ticks;
                @Override public void run() {
                    if (video != player) return;
                    if (player.isPlaying()) {
                        int position = player.getCurrentPosition();
                        if (autoNext && playback.adjacent(1) >= 0 && CompanionPlayback.reachedOutro(
                                position, player.getDuration(), playback.series.detail.optInt("outro"))) {
                            stop(playback, true);
                            return;
                        }
                        if (position > 0) playback.resume = position / 1000;
                        if (++ticks % 5 == 0) progress(playback, position, player.getDuration());
                    }
                    ui.postDelayed(this, 1000);
                }
            };
            ui.postDelayed(report, 1000);
        }, () -> {
            if (video == player) playback.started = 0;
        }, () -> {
            if (video == player) stop(playback, true);
        }, () -> playback.failed(player));
    }

    private void progress(Playback playback, int position, int duration) {
        if (position < 1000 || video.isLive() || playback.item.optBoolean("temporary")) return;
        JSONObject item = playback.item;
        CompanionClient server = client;
        JSONObject body = json("site", item.optString("site"), "id", item.optString("id"),
                "title", item.optString("title"), "episode", playback.episode.optString("name"),
                "episodeID", playback.episode.optString("id"), "quality", playback.quality,
                "position", position / 1000, "duration", duration / 1000);
        JSONObject detail = playback.series.detail;
        if (detail.has("resumeID")) {
            try {
                detail.put("resumeID", playback.episode.optString("id")).put("position", position / 1000)
                        .put("duration", duration / 1000).put("quality", playback.quality)
                        .put("finished", duration > 0 && position >= duration - 1000);
            } catch (org.json.JSONException ignored) { /* valid scalar values */ }
        }
        IO.execute(() -> {
            try { server.post("progress", body); }
            catch (Exception ignored) { /* Retry with the latest position at the next checkpoint. */ }
        });
    }

    private void stop(Playback playback, boolean complete) {
        if (complete && autoNext && playback.adjacent(1) >= 0 && !paused) {
            playback.changeEpisode(1, true);
            return;
        }
        CompanionVideo player = video;
        int duration = player.getDuration();
        progress(playback, complete ? duration : player.getCurrentPosition(), duration);
        releaseVideo(player);
        if (!isFinishing()) refresh(() -> episodes(playback.item, playback.series.previous,
                playback.series.detail, playback.episode.optString("id")));
    }

    private void releaseVideo(CompanionVideo player) {
        video = null;
        playing = null;
        ui.removeCallbacks(prepareTimeout);
        if (report != null) ui.removeCallbacks(report);
        controls.hide();
        player.stopPlayback();
        FrameLayout screen = (FrameLayout) player.getParent();
        ((android.view.ViewGroup) screen.getParent()).removeView(screen);
        column.setVisibility(View.VISIBLE);
        closePlayer = null;
    }

    @Override public boolean dispatchKeyEvent(KeyEvent event) {
        if (video != null && playing != null) {
            int key = event.getKeyCode();
            if (key == KeyEvent.KEYCODE_MENU) {
                if (event.getAction() == KeyEvent.ACTION_DOWN && event.getRepeatCount() == 0)
                    playing.changeLine(true);
                return true;
            }
            if (key == KeyEvent.KEYCODE_MEDIA_NEXT || key == KeyEvent.KEYCODE_MEDIA_PREVIOUS) {
                if (event.getAction() == KeyEvent.ACTION_DOWN && event.getRepeatCount() == 0)
                    playing.changeEpisode(key == KeyEvent.KEYCODE_MEDIA_NEXT ? 1 : -1, false);
                return true;
            }
            if ((key == KeyEvent.KEYCODE_DPAD_LEFT || key == KeyEvent.KEYCODE_DPAD_RIGHT)
                    && !controls.isShowing() && video.getDuration() > 0) {
                if (event.getAction() == KeyEvent.ACTION_DOWN && event.getRepeatCount() % 4 == 0) {
                    int delta = key == KeyEvent.KEYCODE_DPAD_RIGHT ? seekSeconds : -seekSeconds;
                    int target = Math.min(video.getDuration() - 1, Math.max(0, video.getCurrentPosition() + delta * 1000));
                    video.seekTo(target);
                    toast(time(target / 1000));
                }
                return true;
            }
        }
        return super.dispatchKeyEvent(event);
    }

    @Override public void onBackPressed() {
        if (login != null) { login.cancel(); return; }
        if (closePlayer != null) closePlayer.run();
        else {
            generation++;
            busy = false;
            if (client != null) client.cancel();
            back.run();
        }
    }

    @Override protected void onPause() {
        paused = true;
        if (login != null) login.cancel();
        if (closePlayer != null) closePlayer.run();
        super.onPause();
    }

    @Override protected void onResume() {
        super.onResume();
        paused = false;
    }

    @Override protected void onDestroy() {
        if (login != null) login.cancel();
        generation++;
        ui.removeCallbacksAndMessages(null);
        super.onDestroy();
    }
}

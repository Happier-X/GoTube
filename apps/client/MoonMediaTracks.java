package dev.mygo;

import android.graphics.Bitmap;
import android.media.MediaPlayer;
import android.view.View;
import android.view.ViewGroup;
import android.view.TextureView;

import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

import java.util.ArrayList;
import java.util.List;

// MyGo beta.8 compiles the official Kotlin PlayerView into this JVM package.
// Use its getter directly, so an incompatible upgrade fails at build time.
// Ignore the 2dp prebuffer surface when selecting the current player.
final class MoonMediaTracks {
    private MoonMediaTracks() {}

    private static void collect(View root, List<TextureView> players) {
        if (!root.isShown()) return;
        if (root instanceof PlayerView) {
            PlayerView view = (PlayerView) root;
            if (view.getReady() && view.getWidth() > 8 * view.getResources().getDisplayMetrics().density) players.add(view);
        } else if (root instanceof MoonBoxView) {
            MoonBoxView view = (MoonBoxView) root;
            if (view.getReady() && view.getWidth() > 8 * view.getResources().getDisplayMetrics().density) players.add(view);
        } else if (root instanceof ViewGroup) {
            ViewGroup group = (ViewGroup) root;
            for (int i = 0; i < group.getChildCount(); i++) collect(group.getChildAt(i), players);
        }
    }

    private static TextureView current(View decor) {
        List<TextureView> players = new ArrayList<>();
        collect(decor, players);
        if (players.size() != 1) throw new IllegalStateException("No unique active player");
        return players.get(0);
    }

    private static MoonDecoder decoder(TextureView view) {
        return view instanceof MoonBoxView ? new MoonDecoder(null, (MoonBoxView)view)
                : new MoonDecoder(((PlayerView)view).getPlayer(), null);
    }

    static MoonRender bindRenderer(View decor, int key) {
        TextureView active = current(decor);
        return new MoonRender(key, active, decoder(active));
    }

    static View activeVideo(View decor) {
        return current(decor);
    }

    static int videoAspect(View decor) {
        MoonDecoder player = decoder(current(decor));
        int w = player.getVideoWidth(), h = player.getVideoHeight();
        if (w <= 0 || h <= 0) throw new IllegalStateException("No video size");
        return Math.max(420, Math.min(2380, (int) (w * 1000L / h)));
    }

    static Bitmap captureFrame(View decor) {
        TextureView view = current(decor);
        int width = view.getWidth(), height = view.getHeight();
        if (!view.isAvailable() || height <= 0) throw new IllegalStateException("No frame");
        // Bound the one-shot readback on high-density displays.
        double scale = Math.min(1.0, 1920.0 / Math.max(width, height));
        Bitmap frame = view.getBitmap(Math.max(1, (int)(width * scale)), Math.max(1, (int)(height * scale)));
        if (frame == null) throw new IllegalStateException("No frame");
        return frame;
    }

    static void watchBuffer(View decor, java.util.function.IntConsumer listener) {
        TextureView active = current(decor);
        if (active instanceof MoonBoxView) {
            ((MoonBoxView)active).setBuffer(listener);
            return;
        }
        PlayerView view = (PlayerView)active;
        // The stock ticker sleeps when paused. Report the decoder position
        // immediately after seek, including while paused.
        view.getPlayer().setOnSeekCompleteListener(player -> {
            if (view.isShown() && view.getReady()) view.send();
        });
        view.getPlayer().setOnBufferingUpdateListener((ignored, percent) -> listener.accept(percent));
    }

    static JSONObject audioTracks(View decor, JSONObject selection) throws JSONException {
        TextureView active = current(decor);
        if (active instanceof MoonBoxView) return ((MoonBoxView)active).audioTracks(selection);
        MediaPlayer player = ((PlayerView)active).getPlayer();
        int generation = System.identityHashCode(player);
        MediaPlayer.TrackInfo[] tracks = player.getTrackInfo();
        int audio = MediaPlayer.TrackInfo.MEDIA_TRACK_TYPE_AUDIO;
        if (selection.has("index")) {
            int index = selection.getInt("index");
            if (selection.getInt("generation") != generation || index < 0 ||
                    index >= tracks.length || tracks[index].getTrackType() != audio) {
                throw new IllegalArgumentException("Stale audio selection");
            }
            player.selectTrack(index);
        }
        int selected = player.getSelectedTrack(audio);
        JSONArray list = new JSONArray();
        for (int i = 0; i < tracks.length; i++) {
            if (tracks[i].getTrackType() != audio) continue;
            list.put(new JSONObject().put("index", i).put("language", tracks[i].getLanguage())
                    .put("selected", selected == i));
        }
        return new JSONObject().put("generation", generation).put("tracks", list);
    }
}

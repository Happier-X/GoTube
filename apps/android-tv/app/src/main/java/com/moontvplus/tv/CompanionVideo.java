package com.moontvplus.tv;

import android.content.Context;
import android.app.AlertDialog;
import android.os.SystemClock;
import android.view.KeyEvent;
import android.view.SurfaceView;
import android.widget.MediaController;
import android.widget.TextView;
import android.widget.Toast;
import org.json.JSONArray;
import okhttp3.Call;
import okhttp3.Request;
import okhttp3.Response;
import android.net.Uri;
import androidx.media3.common.C;
import androidx.media3.common.Format;
import androidx.media3.common.Tracks;
import androidx.media3.common.TrackSelectionOverride;
import androidx.media3.common.text.Cue;
import androidx.media3.common.text.CueGroup;
import org.json.JSONObject;
import java.util.ArrayList;
import java.util.List;

import androidx.media3.common.AudioAttributes;
import androidx.media3.common.MediaItem;
import androidx.media3.common.MimeTypes;
import androidx.media3.common.PlaybackException;
import androidx.media3.common.Player;
import androidx.media3.common.VideoSize;
import androidx.media3.datasource.okhttp.OkHttpDataSource;
import androidx.media3.exoplayer.ExoPlayer;
import androidx.media3.exoplayer.source.DefaultMediaSourceFactory;

import java.util.Map;

/** Keep the system TV controls while routing all media reads through the same policy. */
final class CompanionVideo extends SurfaceView implements MediaController.MediaPlayerControl {
    private final ExoPlayer player;
    private final MediaController controls;
    private float aspect;
    private AlertDialog trackDialog;
    private Runnable checkPicture;
    private boolean released;
    private final Call.Factory calls;
    private final String pairedPrefix;
    private Call search;
    private final MediaItem.Builder media = new MediaItem.Builder();
    private final List<MediaItem.SubtitleConfiguration> configs = new ArrayList<>();
    private String onlineId;

    CompanionVideo(Context context, MediaController controls, Map<String, String> headers, Call.Factory calls, String paired) {
        super(context);
        this.calls = calls;
        pairedPrefix = paired == null ? null : paired.substring(0, paired.lastIndexOf('/') + 1);
        this.controls = controls;
        // Never copy the film's Referer to an unrelated subtitle host.
        OkHttpDataSource.Factory source = new OkHttpDataSource.Factory(request -> {
            if (pairedPrefix != null && request.url().toString().equals(pairedPrefix + "subtitles"))
                return CompanionMedia.HTTP.newCall(request);
            return calls.newCall(CompanionMedia.mediaRequest(request, videoHost, headers));
        });
        player = new ExoPlayer.Builder(context, new DefaultMediaSourceFactory(source)).build();
        player.setAudioAttributes(AudioAttributes.DEFAULT, true);
        player.setVideoSurfaceView(this);
        controls.setMediaPlayer(this);
        controls.setAnchorView(this);
        setFocusable(true);
        setFocusableInTouchMode(true);
        setKeepScreenOn(true);
        setOnClickListener(view -> controls.show());
        setOnLongClickListener(view -> { chooseTracks(); return true; });
    }

    private void chooseTracks() {
        if (released || trackDialog != null) return;
        controls.hide();
        List<String> labels = new ArrayList<>();
        List<Runnable> actions = new ArrayList<>();
        if (pairedPrefix != null) {
            labels.add("在线搜索字幕");
            actions.add(this::confirmSearch);
        }
        labels.add("关闭字幕");
        actions.add(() -> player.setTrackSelectionParameters(player.getTrackSelectionParameters()
                .buildUpon().clearOverridesOfType(C.TRACK_TYPE_TEXT)
                .setTrackTypeDisabled(C.TRACK_TYPE_TEXT, true).build()));
        for (Tracks.Group group : player.getCurrentTracks().getGroups()) {
            int type = group.getType();
            if (type != C.TRACK_TYPE_TEXT && type != C.TRACK_TYPE_AUDIO) continue;
            for (int i = 0; i < group.length; i++) {
                if (!group.isTrackSupported(i)) continue;
                Format format = group.getTrackFormat(i);
                String name = format.label;
                if (name == null || name.isEmpty()) name = format.language;
                if (name == null || name.isEmpty()) name = format.sampleMimeType;
                labels.add((group.isTrackSelected(i) ? "✓ " : "") +
                        (type == C.TRACK_TYPE_TEXT ? "字幕 · " : "音轨 · ") + name);
                TrackSelectionOverride choice = new TrackSelectionOverride(group.getMediaTrackGroup(), i);
                actions.add(() -> player.setTrackSelectionParameters(player.getTrackSelectionParameters()
                        .buildUpon().setTrackTypeDisabled(type, false).setOverrideForType(choice).build()));
            }
        }
        trackDialog = new AlertDialog.Builder(getContext()).setTitle("字幕与音轨")
                .setItems(labels.toArray(new String[0]), (dialog, index) -> {
                    if (!released) actions.get(index).run();
                }).setOnDismissListener(dialog -> { if (dialog == trackDialog) trackDialog = null; }).show();
    }

    private volatile String videoHost;

    private void confirmSearch() {
        if (search != null) return;
        trackDialog = new AlertDialog.Builder(getContext()).setTitle("在线搜索字幕")
                .setMessage("伴侣将使用片名、年份和集号向 every.film 和 subf2m.co 查询字幕。")
                .setNegativeButton("取消", null)
                .setPositiveButton("搜索", (dialog, which) -> searchSubtitles())
                .setOnDismissListener(dialog -> { if (dialog == trackDialog) trackDialog = null; }).show();
    }

    private void searchSubtitles() {
        if (released || search != null) return;
        Toast.makeText(getContext(), "正在搜索字幕…", Toast.LENGTH_SHORT).show();
        search = calls.newCall(new Request.Builder().url(pairedPrefix + "subtitles").build());
        search.enqueue(new okhttp3.Callback() {
            @Override public void onFailure(Call call, java.io.IOException e) {
                post(() -> showResults(null));
            }
            @Override public void onResponse(Call call, Response response) {
                try (Response result = response) {
                    if (!result.isSuccessful() || result.body() == null) throw new java.io.IOException();
                    okio.BufferedSource source = result.body().source();
                    if (source.request(65537)) throw new java.io.IOException();
                    JSONArray rows = new JSONArray(source.readUtf8());
                    post(() -> showResults(rows));
                } catch (Exception error) {
                    post(() -> showResults(null));
                }
            }
        });
    }

    private void showResults(JSONArray rows) {
        search = null;
        if (released || trackDialog != null) return;
        List<JSONObject> results = new ArrayList<>();
        List<String> names = new ArrayList<>();
        for (int i = 0; rows != null && i < rows.length() && i < 12; i++) {
            JSONObject row = rows.optJSONObject(i);
            if (row == null || !row.optString("file").matches("caption-[A-Z2-7]{26}[.]vtt")) continue;
            results.add(row);
            names.add(row.optString("name").isEmpty() ? "字幕 " + (i + 1) : row.optString("name"));
        }
        if (results.isEmpty()) {
            Toast.makeText(getContext(), rows == null ? "字幕搜索失败" : "没有找到匹配字幕", Toast.LENGTH_SHORT).show();
            return;
        }
        trackDialog = new AlertDialog.Builder(getContext()).setTitle("选择在线字幕")
                .setItems(names.toArray(new String[0]), (dialog, i) -> {
                    if (released) return;
                    JSONObject row = results.get(i);
                    onlineId = row.optString("file");
                    List<MediaItem.SubtitleConfiguration> selected = new ArrayList<>();
                    for (MediaItem.SubtitleConfiguration original : configs)
                        selected.add(original.buildUpon().setSelectionFlags(0).build());
                    selected.add(new MediaItem.SubtitleConfiguration.Builder(Uri.parse(pairedPrefix + onlineId))
                            .setId(onlineId).setMimeType(MimeTypes.TEXT_VTT).setLabel(names.get(i))
                            .setLanguage(row.optString("lang")).setSelectionFlags(C.SELECTION_FLAG_DEFAULT).build());
                    player.setTrackSelectionParameters(player.getTrackSelectionParameters().buildUpon()
                            .clearOverridesOfType(C.TRACK_TYPE_TEXT).setTrackTypeDisabled(C.TRACK_TYPE_TEXT,false).build());
                    player.setMediaItem(media.setSubtitleConfigurations(selected).build(), false);
                    player.prepare();
                }).setOnDismissListener(dialog -> trackDialog = null).show();
    }

    private static String subtitleMime(String format) {
        switch (format) {
            case "srt": return MimeTypes.APPLICATION_SUBRIP;
            case "ssa": case "ass": return MimeTypes.TEXT_SSA;
            default: return MimeTypes.TEXT_VTT;
        }
    }

    void open(String url, List<JSONObject> tracks, TextView captions, Runnable prepared,
              Runnable started, Runnable completed, Runnable failed) {
        videoHost = Uri.parse(url).getHost();
        int preferred = CompanionPlayback.preferredSubtitle(tracks);
        for (JSONObject track : tracks) {
            configs.add(new MediaItem.SubtitleConfiguration.Builder(Uri.parse(track.optString("url")))
                    .setMimeType(subtitleMime(track.optString("format")))
                    .setLabel(track.optString("name")).setLanguage(track.optString("lang"))
                    .setSelectionFlags(configs.size() == preferred ? C.SELECTION_FLAG_DEFAULT : 0).build());
        }
        media.setUri(url).setSubtitleConfigurations(configs);
        CompanionPlayback.PictureWatch picture = new CompanionPlayback.PictureWatch();
        checkPicture = () -> {
            if (!released && picture.stalled(SystemClock.elapsedRealtime(), player.isPlaying()))
                failed.run();
        };
        player.addListener(new Player.Listener() {
            boolean ready, triedHls;
            String applied;

            @Override public void onTracksChanged(Tracks tracks) {
                if (released || onlineId == null || onlineId.equals(applied)) return;
                for (Tracks.Group group : tracks.getGroups()) {
                    if (group.getType() != C.TRACK_TYPE_TEXT) continue;
                    for (int i = 0; i < group.length; i++) {
                        if (!onlineId.equals(group.getTrackFormat(i).id)) continue;
                        applied = onlineId;
                        player.setTrackSelectionParameters(player.getTrackSelectionParameters().buildUpon()
                                .setOverrideForType(new TrackSelectionOverride(group.getMediaTrackGroup(),i)).build());
                        return;
                    }
                }
            }

            @Override public void onRenderedFirstFrame() {
                picture.rendered();
                removeCallbacks(checkPicture);
                if (ready && !released) started.run();
            }

            @Override public void onIsPlayingChanged(boolean playing) {
                removeCallbacks(checkPicture);
                if (released) return;
                boolean video = playing && player.getCurrentTracks().isTypeSelected(C.TRACK_TYPE_VIDEO);
                if (playing && (!video || picture.hasFrame())) started.run();
                picture.stalled(SystemClock.elapsedRealtime(), video);
                if (video) postDelayed(checkPicture, 5000);
            }

            @Override public void onCues(CueGroup group) {
                StringBuilder text = new StringBuilder();
                for (Cue cue : group.cues) {
                    if (cue.text == null) continue;
                    if (text.length() > 0) text.append('\n');
                    text.append(cue.text);
                }
                captions.setText(text);
            }

            @Override public void onVideoSizeChanged(VideoSize size) {
                if (size.width > 0 && size.height > 0) {
                    aspect = size.width * size.pixelWidthHeightRatio / size.height;
                    requestLayout();
                }
            }

            @Override public void onPlaybackStateChanged(int state) {
                if (released) return;
                if (state == Player.STATE_READY && !ready) {
                    ready = true;
                    prepared.run();
                } else if (state == Player.STATE_ENDED) completed.run();
            }

            @Override public void onPlayerError(PlaybackException error) {
                if (released) return;
                // A signed playlist URL may have no .m3u8 suffix.
                if (!ready && !triedHls && error.errorCode == PlaybackException.ERROR_CODE_PARSING_CONTAINER_UNSUPPORTED) {
                    triedHls = true;
                    player.setMediaItem(media.setMimeType(MimeTypes.APPLICATION_M3U8).build());
                    player.prepare();
                } else if (onlineId != null) {
                    onlineId = applied = null;
                    Toast.makeText(getContext(), "在线字幕加载失败，已恢复原字幕", Toast.LENGTH_SHORT).show();
                    player.setMediaItem(media.setSubtitleConfigurations(configs).build(), false);
                    player.prepare();
                } else if (!configs.isEmpty()) {
                    // A broken sidecar must not force a site switch.
                    configs.clear();
                    captions.setText("");
                    player.setMediaItem(media.setSubtitleConfigurations(configs).build(), false);
                    player.prepare();
                } else failed.run();
            }
        });
        try {
            player.setMediaItem(media.build());
            player.prepare();
        } catch (IllegalArgumentException | IllegalStateException | UnsupportedOperationException unsupported) {
            // A source such as DASH may require a module absent from this TV build.
            failed.run();
        }
    }

    @Override protected void onMeasure(int widthSpec, int heightSpec) {
        int w = MeasureSpec.getSize(widthSpec), h = MeasureSpec.getSize(heightSpec);
        if (aspect > 0) {
            if (w > h * aspect) w = Math.round(h * aspect);
            else h = Math.round(w / aspect);
        }
        setMeasuredDimension(w, h);
    }

    @Override public boolean onKeyDown(int key, KeyEvent event) {
        switch (key) {
            case KeyEvent.KEYCODE_CAPTIONS:
            case KeyEvent.KEYCODE_MEDIA_AUDIO_TRACK:
            case KeyEvent.KEYCODE_PROG_YELLOW:
                if (event.getRepeatCount() == 0) chooseTracks();
                return true;
            case KeyEvent.KEYCODE_MEDIA_PLAY: start(); break;
            case KeyEvent.KEYCODE_MEDIA_PAUSE: pause(); break;
            case KeyEvent.KEYCODE_MEDIA_PLAY_PAUSE:
                if (isPlaying()) pause(); else start();
                break;
            case KeyEvent.KEYCODE_DPAD_CENTER:
                if (event.getRepeatCount() == 0) event.startTracking();
                return true;
            case KeyEvent.KEYCODE_ENTER:
            case KeyEvent.KEYCODE_DPAD_UP:
            case KeyEvent.KEYCODE_DPAD_DOWN: break;
            default: return super.onKeyDown(key, event);
        }
        controls.show();
        return true;
    }

    @Override public boolean onKeyLongPress(int key, KeyEvent event) {
        if (key != KeyEvent.KEYCODE_DPAD_CENTER) return super.onKeyLongPress(key, event);
        chooseTracks();
        return true;
    }

    @Override public boolean onKeyUp(int key, KeyEvent event) {
        if (key != KeyEvent.KEYCODE_DPAD_CENTER) return super.onKeyUp(key, event);
        if (!event.isCanceled() && !released && trackDialog == null) controls.show();
        return true;
    }

    void stopPlayback() {
        released = true;
        if (search != null) search.cancel();
        if (checkPicture != null) removeCallbacks(checkPicture);
        if (trackDialog != null) trackDialog.dismiss();
        player.release();
    }
    boolean isLive() { return player.isCurrentMediaItemLive(); }
    public int getDuration() { return (int) Math.max(0, player.getDuration()); }
    public int getCurrentPosition() { return (int) player.getCurrentPosition(); }
    public boolean isPlaying() { return player.isPlaying(); }
    public int getAudioSessionId() { return player.getAudioSessionId(); }
    public int getBufferPercentage() { return player.getBufferedPercentage(); }
    public boolean canPause() { return true; }
    public boolean canSeekBackward() { return player.isCurrentMediaItemSeekable(); }
    public boolean canSeekForward() { return player.isCurrentMediaItemSeekable(); }
    public void start() { player.play(); }
    public void pause() { player.pause(); }
    public void seekTo(int position) { player.seekTo(position); }
}

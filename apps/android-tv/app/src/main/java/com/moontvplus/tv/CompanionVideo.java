package com.moontvplus.tv;

import android.content.Context;
import android.view.KeyEvent;
import android.view.SurfaceView;
import android.widget.MediaController;
import android.widget.TextView;
import android.net.Uri;
import androidx.media3.common.C;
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

    CompanionVideo(Context context, MediaController controls, Map<String, String> headers, okhttp3.Call.Factory calls) {
        super(context);
        this.controls = controls;
        OkHttpDataSource.Factory source = new OkHttpDataSource.Factory(calls)
                .setDefaultRequestProperties(headers);
        player = new ExoPlayer.Builder(context, new DefaultMediaSourceFactory(source)).build();
        player.setAudioAttributes(AudioAttributes.DEFAULT, true);
        player.setVideoSurfaceView(this);
        controls.setMediaPlayer(this);
        controls.setAnchorView(this);
        setFocusable(true);
        setFocusableInTouchMode(true);
        setKeepScreenOn(true);
        setOnClickListener(view -> controls.show());
    }

    private static String subtitleMime(String format) {
        switch (format) {
            case "srt": return MimeTypes.APPLICATION_SUBRIP;
            case "ssa": case "ass": return MimeTypes.TEXT_SSA;
            default: return MimeTypes.TEXT_VTT;
        }
    }

    void open(String url, List<JSONObject> tracks, TextView captions, Runnable prepared, Runnable completed, Runnable failed) {
        List<MediaItem.SubtitleConfiguration> configs = new ArrayList<>();
        for (JSONObject track : tracks) {
            configs.add(new MediaItem.SubtitleConfiguration.Builder(Uri.parse(track.optString("url")))
                    .setMimeType(subtitleMime(track.optString("format")))
                    .setLabel(track.optString("name")).setLanguage(track.optString("lang"))
                    .setSelectionFlags(configs.isEmpty() ? C.SELECTION_FLAG_DEFAULT : 0).build());
        }
        MediaItem.Builder media = new MediaItem.Builder().setUri(url).setSubtitleConfigurations(configs);
        player.addListener(new Player.Listener() {
            boolean ready, triedHls;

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
                if (state == Player.STATE_READY && !ready) {
                    ready = true;
                    prepared.run();
                } else if (state == Player.STATE_ENDED) completed.run();
            }

            @Override public void onPlayerError(PlaybackException error) {
                // A signed playlist URL may have no .m3u8 suffix.
                if (!ready && !triedHls && error.errorCode == PlaybackException.ERROR_CODE_PARSING_CONTAINER_UNSUPPORTED) {
                    triedHls = true;
                    player.setMediaItem(media.setMimeType(MimeTypes.APPLICATION_M3U8).build());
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
            case KeyEvent.KEYCODE_MEDIA_PLAY: start(); break;
            case KeyEvent.KEYCODE_MEDIA_PAUSE: pause(); break;
            case KeyEvent.KEYCODE_MEDIA_PLAY_PAUSE:
                if (isPlaying()) pause(); else start();
                break;
            case KeyEvent.KEYCODE_DPAD_CENTER:
            case KeyEvent.KEYCODE_ENTER:
            case KeyEvent.KEYCODE_DPAD_UP:
            case KeyEvent.KEYCODE_DPAD_DOWN: break;
            default: return super.onKeyDown(key, event);
        }
        controls.show();
        return true;
    }

    void stopPlayback() { player.release(); }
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

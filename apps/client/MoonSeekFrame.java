package dev.mygo;

import android.graphics.Bitmap;
import android.media.MediaDataSource;
import android.media.MediaMetadataRetriever;
import android.os.Build;
import android.os.SystemClock;
import android.util.Base64;
import org.json.JSONObject;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.net.HttpURLConnection;
import java.net.Proxy;
import java.net.URL;
import java.util.concurrent.Executors;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.atomic.AtomicBoolean;

final class MoonSeekFrame {
    private static final ExecutorService WORKER = Executors.newSingleThreadExecutor();
    private static final AtomicBoolean BUSY = new AtomicBoolean();

    static void read(JSONObject args, PluginReply reply) {
        String url = args.optString("url");
        long us = args.optLong("us", -1);
        if (Build.VERSION.SDK_INT < 27 || us < 0 ||
                !url.matches("http://127[.]0[.]0[.]1:[1-9][0-9]{0,4}/gotube-live/[A-Z2-7]{26}/stream") ||
                !BUSY.compareAndSet(false, true)) {
            reply.failure(new PluginFailure("Unavailable", "Frame unavailable"));
            return;
        }
        WORKER.execute(() -> {
            try {
                reply.success(new JSONObject().put("jpeg", extract(url, us)));
            } catch (Exception | OutOfMemoryError ignored) {
                reply.failure(new PluginFailure("Unavailable", "Frame unavailable"));
            } finally {
                BUSY.set(false);
            }
        });
    }

    private static String extract(String url, long us) throws IOException {
        MediaMetadataRetriever reader = new MediaMetadataRetriever();
        try {
            reader.setDataSource(new Window(new URL(url)));
            Bitmap frame = reader.getScaledFrameAtTime(us, MediaMetadataRetriever.OPTION_CLOSEST_SYNC, 240, 136);
            if (frame == null) throw new IOException();
            try {
                ByteArrayOutputStream out = new ByteArrayOutputStream();
                if (!frame.compress(Bitmap.CompressFormat.JPEG, 72, out) || out.size() > 49152)
                    throw new IOException();
                return Base64.encodeToString(out.toByteArray(), Base64.NO_WRAP);
            } finally {
                frame.recycle();
            }
        } finally {
            reader.release();
        }
    }

    // Supply bytes, never a network URL, to the extractor. Bound even
    // pathological random reads and never follow a redirect off the relay.
    private static final class Window extends MediaDataSource {
        private final URL url;
        private final byte[] data = new byte[256 * 1024];
        private final long deadline = SystemClock.elapsedRealtime() + 2800;
        private long length = -1, start;
        private int count, requests;

        Window(URL url) throws IOException {
            this.url = url;
            load(0);
        }

        private void load(long pos) throws IOException {
            count = 0;
            if (++requests > 10 || pos > Long.MAX_VALUE - data.length) throw new IOException();
            HttpURLConnection connection = (HttpURLConnection) url.openConnection(Proxy.NO_PROXY);
            try {
                connection.setInstanceFollowRedirects(false);
                connection.setConnectTimeout(500);
                connection.setReadTimeout(1000);
                connection.setRequestProperty("Accept-Encoding", "identity");
                connection.setRequestProperty("Range", "bytes=" + pos + "-" + (pos + data.length - 1));
                if (connection.getResponseCode() != 206) throw new IOException();
                String range = connection.getHeaderField("Content-Range");
                if (range == null || !range.startsWith("bytes " + pos + "-")) throw new IOException();
                long total = Long.parseLong(range.substring(range.lastIndexOf('/') + 1));
                if (total <= pos || (length >= 0 && total != length)) throw new IOException();
                length = total;
                start = pos;
                int limit = (int) Math.min(data.length, total - pos);
                try (InputStream input = connection.getInputStream()) {
                    while (count < limit) {
                        if (SystemClock.elapsedRealtime() >= deadline) throw new IOException();
                        int n = input.read(data, count, limit - count);
                        if (n <= 0) break;
                        count += n;
                    }
                }
                if (count == 0) throw new IOException();
            } finally {
                connection.disconnect();
            }
        }

        @Override public synchronized int readAt(long pos, byte[] dst, int offset, int size) throws IOException {
            if (size == 0) return 0;
            if (pos < 0 || pos >= length) return -1;
            if (SystemClock.elapsedRealtime() >= deadline) throw new IOException();
            if (pos < start || pos - start >= count) load(pos);
            int index = (int) (pos - start);
            int n = Math.min(size, count - index);
            System.arraycopy(data, index, dst, offset, n);
            return n;
        }

        @Override public long getSize() { return length; }
        @Override public void close() {}
    }
}

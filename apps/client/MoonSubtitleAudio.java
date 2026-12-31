package dev.mygo;

import android.media.AudioFormat;
import android.media.MediaCodec;
import android.media.MediaExtractor;
import android.media.MediaFormat;
import android.util.Base64;

import org.json.JSONObject;

import java.io.IOException;
import java.nio.ByteBuffer;
import java.nio.ByteOrder;
import java.util.concurrent.Executors;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.atomic.AtomicReference;

/** Reads one short window from the Go playback relay. No microphone or files. */
final class MoonSubtitleAudio {
    private static final int RATE = 16000;
    private static final ExecutorService WORKER = Executors.newSingleThreadExecutor();
    private static final AtomicReference<String> ACTIVE = new AtomicReference<>();

    static void cancel(String key) {
        String active = ACTIVE.get();
        if (key.equals(active)) ACTIVE.compareAndSet(active, null);
    }

    static void read(JSONObject args, PluginReply reply) {
        String key = args.optString("key");
        String url = args.optString("url");
        long start = args.optLong("startUs", -1);
        int frames = args.optInt("frames", 0);
        if (key.isEmpty() || start < 0 || start > Long.MAX_VALUE / 1000 ||
                frames <= 0 || frames > RATE * 12 ||
                !url.matches("http://127[.]0[.]0[.]1:[1-9][0-9]{0,4}/gotube-live/[A-Z2-7]{26}/stream")) {
            reply.failure(new PluginFailure("Invalid", "Invalid audio window"));
            return;
        }
        ACTIVE.set(key);
        WORKER.execute(() -> {
            try {
                if (ACTIVE.get() != key) throw new IOException();
                PCM pcm = new PCM(start, frames);
                boolean eof = decode(key, url, pcm);
                if (ACTIVE.get() != key) throw new IOException();
                reply.success(new JSONObject().put("pcm", Base64.encodeToString(
                        pcm.bytes(), Base64.NO_WRAP)).put("eof", eof));
            } catch (Exception error) {
                reply.failure(new PluginFailure("Audio", "Cannot decode audio"));
            } finally {
                ACTIVE.compareAndSet(key, null);
            }
        });
    }

    private static boolean decode(String key, String url, PCM pcm) throws IOException {
        MediaExtractor extractor = new MediaExtractor();
        try {
            extractor.setDataSource(url);
            for (int track = 0; track < extractor.getTrackCount(); track++) {
                MediaFormat format = extractor.getTrackFormat(track);
                String mime = format.getString(MediaFormat.KEY_MIME);
                if (mime == null || !mime.startsWith("audio/")) continue;
                extractor.selectTrack(track);
                if (pcm.start > 0) extractor.seekTo(pcm.start, MediaExtractor.SEEK_TO_PREVIOUS_SYNC);
                MediaCodec codec = MediaCodec.createDecoderByType(mime);
                try {
                    codec.configure(format, null, null, 0);
                    codec.start();
                    return pump(key, extractor, codec, pcm);
                } finally {
                    codec.release();
                }
            }
            throw new IOException("No audio track");
        } finally {
            extractor.release();
        }
    }

    private static boolean pump(String key, MediaExtractor extractor, MediaCodec codec,
                                PCM pcm) throws IOException {
        MediaCodec.BufferInfo info = new MediaCodec.BufferInfo();
        boolean inputEnd = false;
        long deadline = System.nanoTime() + 30_000_000_000L;
        while (ACTIVE.get() == key && System.nanoTime() < deadline) {
            if (!inputEnd) {
                int in = codec.dequeueInputBuffer(5000);
                if (in >= 0) {
                    long pts = extractor.getSampleTime();
                    int size = pts < 0 ? -1 : extractor.readSampleData(codec.getInputBuffer(in), 0);
                    if (size < 0) {
                        inputEnd = true;
                        codec.queueInputBuffer(in, 0, 0, 0, MediaCodec.BUFFER_FLAG_END_OF_STREAM);
                    } else {
                        codec.queueInputBuffer(in, 0, size, pts, 0);
                        extractor.advance();
                    }
                }
            }
            int out = codec.dequeueOutputBuffer(info, 5000);
            if (out < 0) continue;
            try {
                if (info.size > 0 && (info.flags & MediaCodec.BUFFER_FLAG_CODEC_CONFIG) == 0) {
                    MediaFormat format = codec.getOutputFormat(out);
                    int encoding = format.containsKey(MediaFormat.KEY_PCM_ENCODING)
                            ? format.getInteger(MediaFormat.KEY_PCM_ENCODING) : AudioFormat.ENCODING_PCM_16BIT;
                    if (encoding != AudioFormat.ENCODING_PCM_16BIT && encoding != AudioFormat.ENCODING_PCM_FLOAT)
                        throw new IOException("Unsupported PCM encoding");
                    ByteBuffer data = codec.getOutputBuffer(out);
                    data.limit(info.offset + info.size).position(info.offset);
                    if (pcm.append(data, info.presentationTimeUs,
                            format.getInteger(MediaFormat.KEY_SAMPLE_RATE),
                            format.getInteger(MediaFormat.KEY_CHANNEL_COUNT),
                            encoding == AudioFormat.ENCODING_PCM_FLOAT)) return false;
                }
            } finally {
                codec.releaseOutputBuffer(out, false);
            }
            if ((info.flags & MediaCodec.BUFFER_FLAG_END_OF_STREAM) != 0) return true;
        }
        throw new IOException("Audio request stopped");
    }

    // Average channels and samples falling in each 16 kHz time bin. Codec
    // timestamps keep seek preroll out of the output and preserve silent gaps.
    static final class PCM {
        final long start;
        final int[] sums, counts;
        int used;

        PCM(long startUs, int frames) {
            start = startUs;
            sums = new int[frames];
            counts = new int[frames];
        }

        boolean append(ByteBuffer data, long pts, int rate, int channels, boolean floating)
                throws IOException {
            if (rate < 8000 || rate > 384000 || channels < 1 || channels > 32 ||
                    data.remaining() % (channels * (floating ? 4 : 2)) != 0)
                throw new IOException("Unsupported PCM layout");
            data.order(ByteOrder.nativeOrder());
            long offset = Math.multiplyExact(Math.subtractExact(pts, start), RATE);
            for (long i = 0; data.hasRemaining(); i++) {
                int sum = 0;
                for (int ch = 0; ch < channels; ch++) {
                    sum += floating ? Math.max(-32768, Math.min(32767,
                            Math.round(32768f * data.getFloat()))) : data.getShort();
                }
                // Half a microsecond compensates for rounded codec timestamps.
                long at = offset + (i * RATE * 1000000L) / rate + RATE / 2;
                for (int j = 0; j < RATE; j += rate) {
                    long frame = Math.floorDiv(at + j * 1000000L / rate, 1000000L);
                    if (frame < 0) continue;
                    if (frame >= sums.length) {
                        used = sums.length;
                        return true;
                    }
                    int index = (int) frame;
                    if (counts[index] < 64) {
                        sums[index] += sum / channels;
                        counts[index]++;
                    }
                    used = Math.max(used, index + 1);
                }
            }
            return false;
        }

        byte[] bytes() {
            ByteBuffer out = ByteBuffer.allocate(used * 2).order(ByteOrder.LITTLE_ENDIAN);
            for (int i = 0; i < used; i++)
                out.putShort((short) (counts[i] == 0 ? 0 : sums[i] / counts[i]));
            return out.array();
        }
    }
}

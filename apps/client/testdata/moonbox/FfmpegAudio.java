package dev.mygo;

import java.nio.ByteBuffer;
import java.nio.ByteOrder;
import java.nio.file.Files;
import java.nio.file.Path;

// Host harness for the same JNI methods used by FfmpegAudioRenderer.kt.
public final class FfmpegAudio {
    static native long open(String name, int rate, int channels, byte[] extra);
    static native int decode(long handle, ByteBuffer packet, int size);
    static native void take(long handle, ByteBuffer output);
    static native int sampleRate(long handle);
    static native void reset(long handle);
    static native void close(long handle);

    public static void main(String[] args) throws Exception {
        System.load(Path.of(args[0]).toAbsolutePath().toString());
        String codec = args[1];
        byte[] stream = Files.readAllBytes(Path.of(args[2]));
        var packets = Files.readAllLines(Path.of(args[3]));
        int channels = Integer.parseInt(args[4]);
        long handle = open(codec, 48000, channels, null);
        if (handle == 0) throw new AssertionError(codec + " open failed");
        try {
            var input = ByteBuffer.allocateDirect(stream.length);
            var pcm = ByteBuffer.allocateDirect(4 * 1024 * 1024).order(ByteOrder.nativeOrder());
            if (decode(handle, input, stream.length + 1) != 0) throw new AssertionError("bounds");
            int first = 0;
            for (int pass = 0; pass < 2; pass++) {
                int frames = 0, left = 0, right = 0;
                for (String row : packets) {
                    String[] fields = row.split(" ");
                    int offset = Integer.parseInt(fields[0]), size = Integer.parseInt(fields[1]);
                    input.clear().put(stream, offset, size).flip();
                    int n = decode(handle, input, size);
                    if (n == 0) continue;
                    pcm.clear();
                    take(handle, pcm);
                    for (int i = 0; i < n; i++) {
                        left = Math.max(left, Math.abs((int)pcm.getShort()));
                        right = Math.max(right, Math.abs((int)pcm.getShort()));
                    }
                    frames += n;
                }
                if (sampleRate(handle) != 48000 || frames < 20000 || frames > 30000 ||
                    left < 1000 || right < 500 || left <= right || pass == 1 && first != frames)
                    throw new AssertionError(codec + " frames=" + frames + " peaks=" + left + "," + right);
                first = frames;
                reset(handle);
            }
            System.out.println(codec + " " + channels + "ch to stereo + reset OK, frames=" + first);
        } finally {
            close(handle);
        }
    }
}

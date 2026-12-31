package dev.mygo;

import java.nio.ByteBuffer;
import java.nio.ByteOrder;

// Offline JVM fixture for the conversion stage, without a device or ASR endpoint.
public final class SubtitleAudioProbe {
    private static ByteBuffer pcm(int bytes) {
        return ByteBuffer.allocate(bytes).order(ByteOrder.nativeOrder());
    }

    public static void main(String[] args) throws Exception {
        MoonSubtitleAudio.PCM audio = new MoonSubtitleAudio.PCM(1_000_000, 3);
        ByteBuffer input = pcm(13 * 4);
        for (short i = 0; i < 13; i++) input.putShort(i).putShort((short)(i + 10));
        input.flip();
        // Three pre-roll stereo samples precede the requested 16 kHz interval.
        if (!audio.append(input, 999_938, 48000, 2, false)) throw new AssertionError("end");
        ByteBuffer result = ByteBuffer.wrap(audio.bytes()).order(ByteOrder.LITTLE_ENDIAN);
        for (short expected : new short[]{9,12,15})
            if (result.getShort() != expected) throw new AssertionError("seek or downmix");
        audio = new MoonSubtitleAudio.PCM(0, 100);
        input = pcm(8);
        input.putFloat(1f).putFloat(-1f).flip();
        audio.append(input, 125, 8000, 1, true);
        result = ByteBuffer.wrap(audio.bytes()).order(ByteOrder.LITTLE_ENDIAN);
        for (short expected : new short[]{0,0,32767,32767,-32768,-32768})
            if (result.getShort() != expected) throw new AssertionError("gap or clipping");
        if (result.hasRemaining()) throw new AssertionError("EOF padded");
    }
}

package dev.mygo;

import java.util.Map;

/** Inspect only ELF headers. Asset names are not reliable ABI declarations. */
final class MoonGuardLibraries {
    private MoonGuardLibraries() {}

    static String abi(byte[] data) {
        if (data.length < 52 || data[0] != 0x7f || data[1] != 'E' || data[2] != 'L' ||
                data[3] != 'F' || data[5] != 1 || data[6] != 1 ||
                data[16] != 3 || data[17] != 0 || data[19] != 0) return "";
        int machine = data[18] & 255;
        if (data[4] == 1) {
            if (machine == 40) return "armeabi-v7a";
            if (machine == 3) return "x86";
        } else if (data[4] == 2 && data.length >= 64) {
            if (machine == 183) return "arm64-v8a";
            if (machine == 62) return "x86_64";
        }
        return "";
    }

    // Only diagnose a mismatch after linkage has actually failed. Optional
    // libraries and unknown formats must not prevent portable entries starting.
    static boolean incompatible(Map<String,byte[]> entries, String[] supported) {
        if (supported.length == 0) return false;
        boolean found = false;
        for (Map.Entry<String,byte[]> entry : entries.entrySet()) {
            if (!entry.getKey().endsWith(".so")) continue;
            String abi = abi(entry.getValue());
            if (abi.isEmpty()) return false;
            for (String candidate : supported) if (abi.equals(candidate)) return false;
            found = true;
        }
        return found;
    }
}

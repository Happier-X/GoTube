package dev.mygo;

import java.util.HashMap;
import java.util.Map;
import java.util.zip.ZipFile;

/** JVM only. No plugin classes or native libraries are loaded by this probe. */
public final class GuardLibraryProbe {
    private static byte[] header(int bits, int arch) {
        byte[] data = new byte[64];
        data[0] = 127; data[1] = 'E'; data[2] = 'L'; data[3] = 'F';
        data[4] = (byte) bits; data[5] = data[6] = 1;
        data[16] = 3; data[18] = (byte) arch;
        return data;
    }

    public static void main(String[] args) throws Exception {
        Map<String,byte[]> entries = new HashMap<>();
        String[] arm = {"arm64-v8a"};
        String[] desktop = {"x86_64"};
        if (MoonGuardLibraries.incompatible(entries, arm)) throw new AssertionError();
        entries.put("assets/test.so", new byte[5]);
        if (MoonGuardLibraries.incompatible(entries, arm)) throw new AssertionError();
        entries.put("assets/test.so", header(1, 40));
        if (!MoonGuardLibraries.incompatible(entries, arm)) throw new AssertionError();
        entries.put("assets/other.so", header(2, 183));
        if (MoonGuardLibraries.incompatible(entries, arm) ||
                !MoonGuardLibraries.incompatible(entries, desktop)) throw new AssertionError();
        entries.put("assets/x.so", header(2, 62));
        if (MoonGuardLibraries.incompatible(entries, desktop)) throw new AssertionError();
        if (args.length != 0) {
            entries.clear();
            try (ZipFile zip = new ZipFile(args[0])) {
                var items = zip.entries();
                while (items.hasMoreElements()) {
                    var entry = items.nextElement();
                    if (!entry.getName().endsWith(".so")) continue;
                    try (var input = zip.getInputStream(entry)) {
                        entries.put(entry.getName(), input.readNBytes(64));
                    }
                }
            }
            System.out.println("Native ABIs: " + entries.values().stream().map(MoonGuardLibraries::abi).toList());
        }
        System.out.println("GUARD_ABI_OK");
    }
}

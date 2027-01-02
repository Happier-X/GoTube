package com.github.catvod.spider;

import android.content.Context;
import java.io.*;

public final class Init {
    public static void init(Context context) throws Exception {
        File file = File.createTempFile("fixture-", ".so", context.getCacheDir());
        try (InputStream in = Init.class.getResourceAsStream("/assets/fixture.so");
             FileOutputStream out = new FileOutputStream(file)) {
            if (!file.setReadOnly()) throw new IOException();
            byte[] buffer = new byte[4096];
            for (int n; (n = in.read(buffer)) > 0;) out.write(buffer, 0, n);
        }
        System.load(file.getAbsolutePath());
        if (answer() != 42) throw new AssertionError();
    }
    private static native int answer();
}

package com.moontvplus.tv;

import android.content.Context;
import android.os.Build;
import android.security.keystore.KeyGenParameterSpec;
import android.security.keystore.KeyProperties;
import android.util.AtomicFile;

import org.json.JSONObject;

import java.io.File;
import java.io.FileOutputStream;
import java.nio.charset.StandardCharsets;
import java.security.KeyStore;
import java.util.Arrays;
import javax.crypto.Cipher;
import javax.crypto.KeyGenerator;
import javax.crypto.SecretKey;
import javax.crypto.spec.GCMParameterSpec;

/** The pairing token and last catalog never leave the native app's private storage. */
final class CompanionStore {
    private static final String ALIAS = "gotube.tv.companion.v1";
    private final AtomicFile file;
    CompanionStore(Context context) {
        file = new AtomicFile(new File(context.getNoBackupFilesDir(), ALIAS));
    }

    private SecretKey key() throws Exception {
        KeyStore store = KeyStore.getInstance("AndroidKeyStore");
        store.load(null);
        if (store.containsAlias(ALIAS)) return (SecretKey) store.getKey(ALIAS, null);
        KeyGenerator generator = KeyGenerator.getInstance("AES", "AndroidKeyStore");
        generator.init(new KeyGenParameterSpec.Builder(ALIAS,
                KeyProperties.PURPOSE_ENCRYPT | KeyProperties.PURPOSE_DECRYPT)
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE).build());
        return generator.generateKey();
    }

    JSONObject read() {
        if (Build.VERSION.SDK_INT < 23 || !file.getBaseFile().exists()) return null;
        try {
            byte[] bytes = file.readFully();
            Cipher c = Cipher.getInstance("AES/GCM/NoPadding");
            c.init(Cipher.DECRYPT_MODE, key(), new GCMParameterSpec(128, Arrays.copyOf(bytes,12)));
            return new JSONObject(new String(c.doFinal(bytes, 12, bytes.length-12), StandardCharsets.UTF_8));
        } catch (Exception invalid) { return null; }
    }

    boolean save(JSONObject state) {
        if (Build.VERSION.SDK_INT < 23) return false;
        FileOutputStream out = null;
        try {
            Cipher c = Cipher.getInstance("AES/GCM/NoPadding");
            c.init(Cipher.ENCRYPT_MODE, key());
            byte[] data = c.doFinal(state.toString().getBytes(StandardCharsets.UTF_8));
            if (c.getIV().length != 12) return false;
            out = file.startWrite();
            out.write(c.getIV());
            out.write(data);
            file.finishWrite(out);
            return true;
        } catch (Exception ignored) {
            if (out != null) file.failWrite(out);
            return false;
        }
    }

    void clear() { file.delete(); }
}

package com.daltonhq.semper;

import android.content.Context;
import android.content.SharedPreferences;
import android.security.keystore.KeyGenParameterSpec;
import android.security.keystore.KeyProperties;
import android.util.Base64;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.security.GeneralSecurityException;
import java.security.KeyStore;
import javax.crypto.Cipher;
import javax.crypto.KeyGenerator;
import javax.crypto.SecretKey;
import javax.crypto.spec.GCMParameterSpec;

/**
 * The pairing and the TLS key, kept in the app's own preferences and sealed
 * with an AES-GCM key that never leaves the Android Keystore (apps/mobile/README.md).
 * Each value is bound to its name, so one cannot stand in for another. The
 * app is not backed up (allowBackup is off): a pairing never moves to another phone.
 */
final class SealedStore {

    private static final String KEY_ALIAS = "semper-store";
    private static final String PREFS = "semper-sealed";
    private final SharedPreferences prefs;

    SealedStore(Context ctx) {
        prefs = ctx.getSharedPreferences(PREFS, Context.MODE_PRIVATE);
    }

    private static SecretKey key() throws GeneralSecurityException, IOException {
        KeyStore ks = KeyStore.getInstance("AndroidKeyStore");
        ks.load(null);
        KeyStore.Entry e = ks.getEntry(KEY_ALIAS, null);
        if (e instanceof KeyStore.SecretKeyEntry) {
            return ((KeyStore.SecretKeyEntry) e).getSecretKey();
        }
        KeyGenerator g = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore");
        g.init(
            new KeyGenParameterSpec.Builder(KEY_ALIAS, KeyProperties.PURPOSE_ENCRYPT | KeyProperties.PURPOSE_DECRYPT)
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                .setKeySize(256)
                .build()
        );
        return g.generateKey();
    }

    void put(String name, byte[] value) throws GeneralSecurityException, IOException {
        Cipher c = Cipher.getInstance("AES/GCM/NoPadding");
        c.init(Cipher.ENCRYPT_MODE, key());
        c.updateAAD(name.getBytes(StandardCharsets.UTF_8));
        byte[] sealed = c.doFinal(value);
        String v = Base64.encodeToString(c.getIV(), Base64.NO_WRAP) + ":" + Base64.encodeToString(sealed, Base64.NO_WRAP);
        if (!prefs.edit().putString(name, v).commit()) {
            throw new IOException("Semper could not save on this phone.");
        }
    }

    /** The value, or null when there is none. */
    byte[] get(String name) throws GeneralSecurityException, IOException {
        String v = prefs.getString(name, null);
        if (v == null) {
            return null;
        }
        String[] parts = v.split(":", 2);
        if (parts.length != 2) {
            throw new GeneralSecurityException("unreadable");
        }
        Cipher c = Cipher.getInstance("AES/GCM/NoPadding");
        c.init(Cipher.DECRYPT_MODE, key(), new GCMParameterSpec(128, Base64.decode(parts[0], Base64.NO_WRAP)));
        c.updateAAD(name.getBytes(StandardCharsets.UTF_8));
        return c.doFinal(Base64.decode(parts[1], Base64.NO_WRAP));
    }

    void remove(String... names) {
        SharedPreferences.Editor e = prefs.edit();
        for (String n : names) {
            e.remove(n);
        }
        e.commit();
    }
}

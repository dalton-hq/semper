package com.daltonhq.semper;

import android.content.Context;
import android.content.pm.PackageManager;
import android.os.Build;
import android.security.keystore.KeyGenParameterSpec;
import android.security.keystore.KeyInfo;
import android.security.keystore.KeyProperties;
import android.security.keystore.StrongBoxUnavailableException;
import java.io.IOException;
import java.security.GeneralSecurityException;
import java.security.KeyFactory;
import java.security.KeyPairGenerator;
import java.security.KeyStore;
import java.security.PrivateKey;
import java.security.cert.Certificate;
import java.security.spec.ECGenParameterSpec;

/**
 * The approval key (DECISIONS 223): ECDSA P-256 in the Android Keystore,
 * StrongBox when the phone has it, else the processor's secure area (the TEE),
 * usable only right after a fingerprint, face or (Android 11 and later) the
 * device code. Its private half never leaves the Keystore. Where it lives is
 * reported as it is, never guessed (DECISIONS 242).
 */
final class ApprovalKey {

    static final String ALIAS = "semper-approval";
    private static final String PROBE = "semper-probe";

    /** The person's ways in that may unlock the key on this Android version. */
    static int authenticators() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
            return androidx.biometric.BiometricManager.Authenticators.BIOMETRIC_STRONG |
            androidx.biometric.BiometricManager.Authenticators.DEVICE_CREDENTIAL;
        }
        // Before Android 11 a key bound to each use takes a biometric only.
        return androidx.biometric.BiometricManager.Authenticators.BIOMETRIC_STRONG;
    }

    private static KeyStore keyStore() throws GeneralSecurityException, IOException {
        KeyStore ks = KeyStore.getInstance("AndroidKeyStore");
        ks.load(null);
        return ks;
    }

    static boolean hasStrongBox(Context ctx) {
        return (
            Build.VERSION.SDK_INT >= Build.VERSION_CODES.P &&
            ctx.getPackageManager().hasSystemFeature(PackageManager.FEATURE_STRONGBOX_KEYSTORE)
        );
    }

    private static KeyGenParameterSpec.Builder spec(String alias, boolean userAuth) {
        KeyGenParameterSpec.Builder b = new KeyGenParameterSpec.Builder(alias, KeyProperties.PURPOSE_SIGN)
            .setAlgorithmParameterSpec(new ECGenParameterSpec("secp256r1"))
            .setDigests(KeyProperties.DIGEST_SHA256);
        if (userAuth) {
            b.setUserAuthenticationRequired(true).setInvalidatedByBiometricEnrollment(true);
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
                b.setUserAuthenticationParameters(0, KeyProperties.AUTH_BIOMETRIC_STRONG | KeyProperties.AUTH_DEVICE_CREDENTIAL);
            }
        }
        return b;
    }

    /** Makes a key; true when StrongBox took it. */
    private static boolean generate(Context ctx, String alias, boolean userAuth) throws GeneralSecurityException {
        KeyPairGenerator g = KeyPairGenerator.getInstance(KeyProperties.KEY_ALGORITHM_EC, "AndroidKeyStore");
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P && hasStrongBox(ctx)) {
            try {
                g.initialize(spec(alias, userAuth).setIsStrongBoxBacked(true).build());
                g.generateKeyPair();
                return true;
            } catch (StrongBoxUnavailableException e) {
                // The phone said it has StrongBox, then refused it: the TEE, and the light says so.
            }
        }
        g.initialize(spec(alias, userAuth).build());
        g.generateKeyPair();
        return false;
    }

    private static android.content.SharedPreferences prefs(Context ctx) {
        return ctx.getSharedPreferences("semper-keys", Context.MODE_PRIVATE);
    }

    /** Makes a new approval key, replacing any old one, and returns its public half (PKIX DER). */
    static byte[] create(Context ctx) throws GeneralSecurityException, IOException {
        delete();
        boolean strongBox = generate(ctx, ALIAS, true);
        prefs(ctx).edit().putBoolean("strongbox", strongBox).commit();
        Certificate cert = keyStore().getCertificate(ALIAS);
        return cert.getPublicKey().getEncoded();
    }

    static PrivateKey privateKey() throws GeneralSecurityException, IOException {
        KeyStore.Entry e = keyStore().getEntry(ALIAS, null);
        if (!(e instanceof KeyStore.PrivateKeyEntry)) {
            return null;
        }
        return ((KeyStore.PrivateKeyEntry) e).getPrivateKey();
    }

    static void delete() throws GeneralSecurityException, IOException {
        KeyStore ks = keyStore();
        if (ks.containsAlias(ALIAS)) {
            ks.deleteEntry(ALIAS);
        }
    }

    /**
     * Where the approval key lives: "strongbox", "tee" or "software", as the
     * Keystore reports it. With no key yet, a throwaway key made the same way
     * answers for it.
     */
    static String store(Context ctx) throws GeneralSecurityException, IOException {
        PrivateKey k = privateKey();
        if (k != null) {
            return levelOf(k, prefs(ctx).getBoolean("strongbox", false));
        }
        boolean strongBox = generate(ctx, PROBE, false);
        try {
            KeyStore.Entry e = keyStore().getEntry(PROBE, null);
            return levelOf(((KeyStore.PrivateKeyEntry) e).getPrivateKey(), strongBox);
        } finally {
            keyStore().deleteEntry(PROBE);
        }
    }

    private static String levelOf(PrivateKey k, boolean strongBox) throws GeneralSecurityException {
        KeyInfo info = KeyFactory.getInstance(k.getAlgorithm(), "AndroidKeyStore").getKeySpec(k, KeyInfo.class);
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            switch (info.getSecurityLevel()) {
                case KeyProperties.SECURITY_LEVEL_STRONGBOX:
                    return "strongbox";
                case KeyProperties.SECURITY_LEVEL_TRUSTED_ENVIRONMENT:
                case KeyProperties.SECURITY_LEVEL_UNKNOWN_SECURE:
                    return "tee";
                default:
                    return "software";
            }
        }
        // Before Android 12 the Keystore says only "secure hardware": StrongBox
        // when it took the key, else the TEE.
        if (!info.isInsideSecureHardware()) {
            return "software";
        }
        return strongBox ? "strongbox" : "tee";
    }
}

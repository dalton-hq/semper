package com.daltonhq.semper;

import android.content.Context;
import android.security.keystore.KeyPermanentlyInvalidatedException;
import android.util.Base64;
import androidx.annotation.NonNull;
import androidx.biometric.BiometricManager;
import androidx.biometric.BiometricPrompt;
import androidx.core.content.ContextCompat;
import com.getcapacitor.JSObject;
import com.getcapacitor.Plugin;
import com.getcapacitor.PluginCall;
import com.getcapacitor.PluginMethod;
import com.getcapacitor.annotation.CapacitorPlugin;
import java.security.PrivateKey;
import java.security.Signature;

/**
 * SemperKeys (apps/mobile/README.md): the approval key behind a fingerprint,
 * a face or the device code, one prompt per signature. canApprove also says
 * where the key lives, so the app shows a degraded light when it is not in
 * StrongBox (DECISIONS 242).
 */
@CapacitorPlugin(name = "SemperKeys")
public class SemperKeysPlugin extends Plugin {

    /** True when a fingerprint, a face or (Android 11 and later) a device code is set up. */
    static boolean canApprove(Context ctx) {
        return BiometricManager.from(ctx).canAuthenticate(ApprovalKey.authenticators()) == BiometricManager.BIOMETRIC_SUCCESS;
    }

    @PluginMethod
    public void canApprove(PluginCall call) {
        JSObject ret = new JSObject();
        ret.put("value", canApprove(getContext()));
        try {
            ret.put("keyStore", ApprovalKey.store(getContext()));
        } catch (Exception e) {
            // Unknown is said as unknown: the app shows no claim about the key.
        }
        call.resolve(ret);
    }

    @PluginMethod
    public void signApproval(PluginCall call) {
        String message = call.getString("message");
        String prompt = call.getString("prompt", "Answer the ask");
        if (message == null) {
            call.reject("Nothing to sign.", "NoMessage");
            return;
        }
        final byte[] bytes = Base64.decode(message, Base64.NO_WRAP);
        final Signature sig;
        try {
            PrivateKey key = ApprovalKey.privateKey();
            if (key == null) {
                call.reject("This phone has no approval key. Unpair it, then pair it again.", "NoKey");
                return;
            }
            sig = Signature.getInstance("SHA256withECDSA");
            sig.initSign(key);
        } catch (KeyPermanentlyInvalidatedException e) {
            call.reject(
                "The fingerprints or the code on this phone changed, so its approval key no longer works. Unpair it, then pair it again.",
                "KeyInvalidated"
            );
            return;
        } catch (Exception e) {
            call.reject("This phone could not open its approval key.", "NoKey");
            return;
        }
        getActivity()
            .runOnUiThread(() -> {
                BiometricPrompt bp = new BiometricPrompt(
                    getActivity(),
                    ContextCompat.getMainExecutor(getContext()),
                    new BiometricPrompt.AuthenticationCallback() {
                        @Override
                        public void onAuthenticationSucceeded(@NonNull BiometricPrompt.AuthenticationResult result) {
                            try {
                                Signature s = result.getCryptoObject().getSignature();
                                s.update(bytes);
                                JSObject ret = new JSObject();
                                ret.put("signature", Base64.encodeToString(s.sign(), Base64.NO_WRAP));
                                call.resolve(ret);
                            } catch (Exception e) {
                                call.reject("This phone could not sign the answer.", "SignFailed");
                            }
                        }

                        @Override
                        public void onAuthenticationError(int code, @NonNull CharSequence why) {
                            if (
                                code == BiometricPrompt.ERROR_USER_CANCELED ||
                                code == BiometricPrompt.ERROR_NEGATIVE_BUTTON ||
                                code == BiometricPrompt.ERROR_CANCELED
                            ) {
                                call.reject("Cancelled. Nothing was sent.", "SignCancelled");
                                return;
                            }
                            call.reject(why.toString(), "SignFailed");
                        }
                    }
                );
                BiometricPrompt.PromptInfo.Builder info = new BiometricPrompt.PromptInfo.Builder()
                    .setTitle(prompt)
                    .setAllowedAuthenticators(ApprovalKey.authenticators());
                if ((ApprovalKey.authenticators() & BiometricManager.Authenticators.DEVICE_CREDENTIAL) == 0) {
                    info.setNegativeButtonText("Cancel");
                }
                bp.authenticate(info.build(), new BiometricPrompt.CryptoObject(sig));
            });
    }
}

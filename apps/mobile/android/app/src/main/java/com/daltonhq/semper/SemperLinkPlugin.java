package com.daltonhq.semper;

import android.os.Build;
import android.provider.Settings;
import com.daltonhq.semper.link.semperlink.Mirror;
import com.daltonhq.semper.link.semperlink.Semperlink;
import com.getcapacitor.JSObject;
import com.getcapacitor.Plugin;
import com.getcapacitor.PluginCall;
import com.getcapacitor.PluginMethod;
import com.getcapacitor.annotation.CapacitorPlugin;
import java.nio.charset.StandardCharsets;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import org.json.JSONObject;

/**
 * SemperLink (apps/mobile/README.md): the Go link core, bound by gomobile
 * (apps/mobile/semperlink). Pairing waits for the person's click on the
 * computer, so the Go calls run on a thread of their own. Nothing here logs
 * the link, the pairing or a key.
 */
@CapacitorPlugin(name = "SemperLink")
public class SemperLinkPlugin extends Plugin {

    private static final String PAIRING = "pairing";
    private static final String TLS_KEY = "tls-key";

    private final ExecutorService worker = Executors.newSingleThreadExecutor();
    private SealedStore store;
    private Mirror mirror;

    @Override
    public void load() {
        store = new SealedStore(getContext());
    }

    private static String plain(Exception e, String otherwise) {
        String m = e.getMessage();
        return m == null || m.isEmpty() ? otherwise : m;
    }

    @PluginMethod
    public void paired(PluginCall call) {
        worker.execute(() -> {
            JSObject ret = new JSObject();
            try {
                byte[] kept = store.get(PAIRING);
                if (kept == null) {
                    ret.put("paired", false);
                    call.resolve(ret);
                    return;
                }
                JSONObject p = new JSONObject(new String(kept, StandardCharsets.UTF_8));
                ret.put("paired", true);
                ret.put("computer", p.optString("name"));
                ret.put("daemonId", p.optString("daemon_id"));
                ret.put("deviceId", p.optString("device_id"));
                call.resolve(ret);
            } catch (Exception e) {
                call.reject("This phone's pairing is not readable. Pair it again.", "Unreadable");
            }
        });
    }

    @PluginMethod
    public void startMirror(PluginCall call) {
        worker.execute(() -> {
            try {
                if (mirror == null) {
                    byte[] kept = store.get(PAIRING);
                    byte[] key = store.get(TLS_KEY);
                    if (kept == null || key == null) {
                        call.reject("This phone is not paired.", "NotPaired");
                        return;
                    }
                    mirror = Semperlink.startMirror(new String(kept, StandardCharsets.UTF_8), key);
                }
                JSObject ret = new JSObject();
                ret.put("baseUrl", mirror.baseURL());
                ret.put("token", mirror.token());
                call.resolve(ret);
            } catch (Exception e) {
                call.reject(plain(e, "The link to your computer did not open."), "MirrorFailed");
            }
        });
    }

    @PluginMethod
    public void scan(PluginCall call) {
        // Not built on Android yet (apps/mobile/README.md): the pasted link is the way in.
        call.reject("This phone cannot scan the code yet. On your computer, click Show the link instead, then paste the link below.", "ScanUnavailable");
    }

    private String deviceName() {
        String n = Settings.Global.getString(getContext().getContentResolver(), Settings.Global.DEVICE_NAME);
        return n == null || n.isEmpty() ? Build.MODEL : n;
    }

    @PluginMethod
    public void pair(PluginCall call) {
        String link = call.getString("link");
        if (link == null || link.isEmpty()) {
            call.reject("Paste the link the computer shows.", "NoLink");
            return;
        }
        worker.execute(() -> {
            try {
                byte[] key = store.get(TLS_KEY);
                if (key == null) {
                    key = Semperlink.newTLSKey();
                    store.put(TLS_KEY, key);
                }
                // A new approval key for each pairing, when the phone can guard one.
                byte[] approval = SemperKeysPlugin.canApprove(getContext()) ? ApprovalKey.create(getContext()) : null;
                // Where that key lives, as the Keystore reports it: the computer shows it (DECISIONS 271).
                String where = approval != null ? ApprovalKey.store(getContext()) : "";
                String paired = Semperlink.pair(
                    link,
                    deviceName(),
                    "android",
                    key,
                    approval,
                    where,
                    code -> {
                        JSObject e = new JSObject();
                        e.put("code", code);
                        notifyListeners("checkCode", e);
                    },
                    0
                );
                store.put(PAIRING, paired.getBytes(StandardCharsets.UTF_8));
                JSONObject p = new JSONObject(paired);
                JSObject ret = new JSObject();
                ret.put("computer", p.optString("name"));
                ret.put("daemonId", p.optString("daemon_id"));
                ret.put("deviceId", p.optString("device_id"));
                call.resolve(ret);
            } catch (Exception e) {
                call.reject(plain(e, "The phone could not pair. Try again."), "PairFailed");
            }
        });
    }

    @PluginMethod
    public void forget(PluginCall call) {
        worker.execute(() -> {
            if (mirror != null) {
                mirror.stop();
                mirror = null;
            }
            // The TLS key goes too: a key that ever paired never pairs again (DECISIONS 222).
            store.remove(PAIRING, TLS_KEY);
            try {
                ApprovalKey.delete();
            } catch (Exception e) {
                // The pairing is gone either way; a left-over key cannot sign for a computer that unpaired it.
            }
            call.resolve();
        });
    }
}

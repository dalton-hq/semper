package com.daltonhq.semper;

import static org.junit.Assert.assertArrayEquals;
import static org.junit.Assert.assertNull;
import static org.junit.Assert.assertTrue;
import static org.junit.Assert.fail;

import android.content.Context;
import android.content.SharedPreferences;
import androidx.test.ext.junit.runners.AndroidJUnit4;
import androidx.test.platform.app.InstrumentationRegistry;
import java.nio.charset.StandardCharsets;
import java.util.Arrays;
import org.junit.After;
import org.junit.Test;
import org.junit.runner.RunWith;

/** What the app keeps on the phone, run on the emulator or a phone with `./gradlew connectedDebugAndroidTest`. */
@RunWith(AndroidJUnit4.class)
public class KeepTest {

    private final Context ctx = InstrumentationRegistry.getInstrumentation().getTargetContext();

    @After
    public void clean() {
        new SealedStore(ctx).remove("test-a", "test-b");
    }

    @Test
    public void aSealedValueComesBackAsItWasAndIsNotKeptInTheClear() throws Exception {
        SealedStore s = new SealedStore(ctx);
        byte[] v = "a pairing, as JSON".getBytes(StandardCharsets.UTF_8);
        s.put("test-a", v);
        assertArrayEquals(v, s.get("test-a"));
        SharedPreferences raw = ctx.getSharedPreferences("semper-sealed", Context.MODE_PRIVATE);
        String kept = raw.getString("test-a", "");
        assertTrue(!kept.contains("pairing"));
        assertNull(s.get("test-missing"));
    }

    @Test
    public void aValueMovedUnderAnotherNameDoesNotOpen() throws Exception {
        SealedStore s = new SealedStore(ctx);
        s.put("test-a", "tls key".getBytes(StandardCharsets.UTF_8));
        SharedPreferences raw = ctx.getSharedPreferences("semper-sealed", Context.MODE_PRIVATE);
        raw.edit().putString("test-b", raw.getString("test-a", "")).commit();
        try {
            s.get("test-b");
            fail("a value opened under another name");
        } catch (java.security.GeneralSecurityException expected) {
            // The name is bound to the value.
        }
    }

    @Test
    public void theKeyStoreIsSaidAsTheKeystoreReportsIt() throws Exception {
        String where = ApprovalKey.store(ctx);
        assertTrue(where, Arrays.asList("strongbox", "tee", "software").contains(where));
        if (!ApprovalKey.hasStrongBox(ctx)) {
            assertTrue("no StrongBox here, yet it says " + where, !where.equals("strongbox"));
        }
    }
}

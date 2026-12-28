package com.daltonhq.semper;

import android.os.Bundle;
import androidx.activity.EdgeToEdge;
import com.getcapacitor.BridgeActivity;

public class MainActivity extends BridgeActivity {

    @Override
    protected void onCreate(Bundle savedInstanceState) {
        // The app's own plugins (apps/mobile/README.md), before the bridge starts.
        registerPlugin(SemperLinkPlugin.class);
        registerPlugin(SemperKeysPlugin.class);
        super.onCreate(savedInstanceState);
        EdgeToEdge.enable(this);
    }
}

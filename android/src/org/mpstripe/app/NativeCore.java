package org.mpstripe.app;

public final class NativeCore {
    static {
        System.loadLibrary("mpstripe_jni");
    }

    public static native String start(String uiAddr, String cfgPath);
    public static native void reconnect();
    public static native void stop();
}

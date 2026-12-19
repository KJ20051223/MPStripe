package org.mpstripe.app;

import android.media.AudioAttributes;
import android.media.AudioFormat;
import android.media.AudioTrack;

/**
 * Hardware-looped static silent AudioTrack (MODE_STATIC + setLoopPoints):
 * zero background Java thread, zero CPU polling, zero AudioFocus interruption,
 * while keeping AudioFlinger active so OEM tombstones do not freeze background sockets.
 */
final class SilentKeepAliveTrack {
    private AudioTrack track;

    synchronized void start() {
        if (track != null) return;
        if (!tryStart(8000)) {
            tryStart(16000);
        }
    }

    private boolean tryStart(int sr) {
        AudioTrack t = null;
        try {
            int frames = sr * 4; // 4-second static silent buffer
            byte[] silence = new byte[frames];
            for (int i = 0; i < silence.length; i++) silence[i] = (byte) 0x80; // 8-bit unsigned PCM zero

            AudioAttributes attrs = new AudioAttributes.Builder()
                    .setUsage(AudioAttributes.USAGE_MEDIA)
                    .setContentType(AudioAttributes.CONTENT_TYPE_MUSIC)
                    .build();
            AudioFormat fmt = new AudioFormat.Builder()
                    .setSampleRate(sr)
                    .setEncoding(AudioFormat.ENCODING_PCM_8BIT)
                    .setChannelMask(AudioFormat.CHANNEL_OUT_MONO)
                    .build();
            t = new AudioTrack.Builder()
                    .setAudioAttributes(attrs)
                    .setAudioFormat(fmt)
                    .setBufferSizeInBytes(silence.length)
                    .setTransferMode(AudioTrack.MODE_STATIC)
                    .build();
            if (t.getState() != AudioTrack.STATE_INITIALIZED) {
                t.release();
                return false;
            }
            t.write(silence, 0, silence.length);
            t.setLoopPoints(0, frames, -1);
            t.setVolume(0.0f);
            t.play();
            track = t;
            return true;
        } catch (Throwable ignored) {
            if (t != null) {
                try { t.release(); } catch (Throwable ignored2) {}
            }
            return false;
        }
    }

    synchronized void stop() {
        if (track != null) {
            try { track.pause(); track.stop(); track.release(); } catch (Throwable ignored) {}
            track = null;
        }
    }
}

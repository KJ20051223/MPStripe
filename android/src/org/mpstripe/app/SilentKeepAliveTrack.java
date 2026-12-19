package org.mpstripe.app;

import android.media.AudioAttributes;
import android.media.AudioFormat;
import android.media.AudioTrack;
import android.os.Build;

/**
 * Keeps an ultra-low-power 8kHz silent PCM AudioTrack active without requesting
 * AudioFocus, so music/video/calls are never interrupted while aggressive OEM
 * tombstones (e.g. OriginOS / HyperOS / ColorOS) exempt this process from
 * background freeze and background socket cutoff.
 */
final class SilentKeepAliveTrack {
    private volatile boolean running = false;
    private Thread thread;
    private AudioTrack track;

    synchronized void start() {
        if (running) return;
        running = true;
        thread = new Thread(this::loop, "mpstripe-keepalive-audio");
        thread.setDaemon(true);
        thread.start();
    }

    private void loop() {
        try {
            int sr = 8000;
            int minBuf = AudioTrack.getMinBufferSize(sr, AudioFormat.CHANNEL_OUT_MONO, AudioFormat.ENCODING_PCM_16BIT);
            int bufSize = Math.max(minBuf, sr * 2); // 1 second buffer
            AudioAttributes attrs = new AudioAttributes.Builder()
                    .setUsage(AudioAttributes.USAGE_MEDIA)
                    .setContentType(AudioAttributes.CONTENT_TYPE_MUSIC)
                    .build();
            AudioFormat fmt = new AudioFormat.Builder()
                    .setSampleRate(sr)
                    .setEncoding(AudioFormat.ENCODING_PCM_16BIT)
                    .setChannelMask(AudioFormat.CHANNEL_OUT_MONO)
                    .build();
            AudioTrack.Builder b = new AudioTrack.Builder()
                    .setAudioAttributes(attrs)
                    .setAudioFormat(fmt)
                    .setBufferSizeInBytes(bufSize)
                    .setTransferMode(AudioTrack.MODE_STREAM);
            if (Build.VERSION.SDK_INT >= 26) {
                b.setPerformanceMode(AudioTrack.PERFORMANCE_MODE_POWER_SAVING);
            }
            AudioTrack t = b.build();
            t.setVolume(0.0f);
            t.play();
            synchronized (this) {
                if (!running) {
                    try { t.stop(); t.release(); } catch (Throwable ignored) {}
                    return;
                }
                track = t;
            }
            byte[] zeros = new byte[sr * 2]; // 1s of digital silence
            while (running) {
                int w = t.write(zeros, 0, zeros.length);
                if (w < 0) break;
            }
        } catch (Throwable ignored) {
        } finally {
            releaseTrack();
        }
    }

    private synchronized void releaseTrack() {
        if (track != null) {
            try { track.pause(); track.flush(); track.stop(); track.release(); } catch (Throwable ignored) {}
            track = null;
        }
    }

    synchronized void stop() {
        running = false;
        releaseTrack();
        if (thread != null) {
            thread.interrupt();
            thread = null;
        }
    }
}

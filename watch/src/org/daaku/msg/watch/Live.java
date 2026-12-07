package org.daaku.msg.watch;

import android.content.Context;
import java.io.BufferedReader;
import java.io.IOException;
import java.io.InputStreamReader;
import java.net.HttpURLConnection;
import java.nio.charset.StandardCharsets;

/**
 * The server's event stream, open only between start and stop, so only while a screen is
 * showing. Each ping means "something you can see changed": the screen fetches its view again.
 * It also pings once connected, to catch up on what changed while it was not.
 */
final class Live implements Runnable {
    private final Context ctx;
    private final String path;
    private final Runnable ping;
    private volatile Thread thread;
    private volatile HttpURLConnection conn;

    Live(Context ctx, String path, Runnable ping) {
        this.ctx = ctx.getApplicationContext();
        this.path = path;
        this.ping = ping;
    }

    void start() {
        if (thread != null) return;
        thread = new Thread(this, "live");
        thread.start();
    }

    void stop() {
        Thread t = thread;
        thread = null;
        if (t != null) t.interrupt();
        HttpURLConnection c = conn;
        // closing a TLS socket writes to it: not on the main thread
        if (c != null) new Thread(c::disconnect).start();
    }

    @Override
    public void run() {
        Thread me = Thread.currentThread();
        long backoff = 2_000;
        while (thread == me) {
            HttpURLConnection c = null;
            try {
                c = Api.open(ctx, path, "GET", 60_000); // the server writes every 25s
                conn = c;
                if (thread != me) return;
                if (Api.check(ctx, c) != 200) throw new Api.HttpException(c.getResponseCode());
                BufferedReader r = new BufferedReader(new InputStreamReader(c.getInputStream(), StandardCharsets.UTF_8));
                ping.run();
                backoff = 2_000;
                for (String line; (line = r.readLine()) != null && thread == me; ) {
                    if (line.startsWith("data:")) ping.run();
                }
            } catch (Api.AuthException e) {
                ping.run(); // the screen's own request finds out and signs out
                return;
            } catch (IOException e) {
                // reconnect below
            } finally {
                conn = null;
                if (c != null) c.disconnect();
            }
            try {
                Thread.sleep(backoff);
            } catch (InterruptedException e) {
                return;
            }
            backoff = Math.min(backoff * 2, 60_000);
        }
    }
}

package org.daaku.msg.watch;

import android.app.Activity;
import android.content.Intent;
import android.graphics.Typeface;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.text.TextUtils;
import android.text.format.DateUtils;
import android.util.Base64;
import android.view.Gravity;
import android.view.inputmethod.EditorInfo;
import android.widget.EditText;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import java.io.IOException;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.security.SecureRandom;
import java.util.Arrays;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import org.json.JSONArray;
import org.json.JSONObject;

/** Setup (the server), sign in (a QR code for the phone) and the chat list. */
public class MainActivity extends Activity {
    private final Handler ui = new Handler(Looper.getMainLooper());
    private final ExecutorService io = Executors.newSingleThreadExecutor();
    private final ScrollView[] scroll = new ScrollView[1];
    private final Runnable refresh = this::refresh;
    private Live live;
    private Thread pairing;
    private String shown; // the chat list as last rendered
    private TextView status;

    @Override
    protected void onStart() {
        super.onStart();
        render();
    }

    @Override
    protected void onResume() {
        super.onResume();
        if (scroll[0] != null) scroll[0].requestFocus();
    }

    @Override
    protected void onStop() {
        super.onStop();
        stopAll();
    }

    @Override
    protected void onDestroy() {
        super.onDestroy();
        io.shutdownNow();
    }

    private void stopAll() {
        ui.removeCallbacks(refresh);
        if (live != null) live.stop();
        live = null;
        if (pairing != null) pairing.interrupt();
        pairing = null;
    }

    /** Shows whichever screen the stored state calls for. */
    private void render() {
        stopAll();
        shown = null;
        if (Api.base(this) == null) setup();
        else if (Api.token(this) == null) pair();
        else list();
    }

    // setup

    private void setup() {
        LinearLayout col = Ui.screen(this, scroll);
        col.addView(Ui.title(this, "msg"));
        col.addView(Ui.text(this, "Server", 12, Ui.MUTED));
        EditText in = new EditText(this);
        in.setHint("chat.example.com");
        in.setSingleLine();
        in.setInputType(EditorInfo.TYPE_CLASS_TEXT | EditorInfo.TYPE_TEXT_VARIATION_URI);
        in.setImeOptions(EditorInfo.IME_ACTION_GO);
        col.addView(in);
        status = Ui.text(this, "", 12, Ui.RED);
        col.addView(status);
        Runnable next = () -> {
            String base = normalize(in.getText().toString());
            if (base == null) {
                status.setText("Enter the server's address.");
                return;
            }
            Api.prefs(this).edit().putString("base", base).remove("token").apply();
            render();
        };
        in.setOnEditorActionListener((v, id, e) -> {
            ui.postDelayed(next, 200); // the Wear keyboard commits its text after the action
            return false;
        });
        col.addView(Ui.button(this, "Next", Ui.BLUE, v -> next.run()));
    }

    /** https://host from what was typed, or null. */
    private static String normalize(String s) {
        s = s.trim();
        if (s.isEmpty()) return null;
        if (!s.contains("://")) s = "https://" + s;
        try {
            URL u = new URL(s);
            if (u.getHost().isEmpty()) return null;
            return u.getProtocol() + "://" + u.getAuthority();
        } catch (IOException e) {
            return null;
        }
    }

    // sign in

    private void pair() {
        byte[] raw = new byte[32];
        new SecureRandom().nextBytes(raw);
        String secret = b64(raw);
        String url;
        try {
            byte[] sum = MessageDigest.getInstance("SHA-256")
                    .digest(secret.getBytes(StandardCharsets.UTF_8));
            url = Api.base(this) + "/w/" + b64(Arrays.copyOf(sum, 16));
        } catch (NoSuchAlgorithmException e) {
            throw new IllegalStateException(e);
        }

        LinearLayout col = Ui.screen(this, scroll);
        int w = getResources().getDisplayMetrics().widthPixels;
        col.setPadding(w / 9, w / 9, w / 9, w / 5);
        ImageView qr = new ImageView(this);
        qr.setImageBitmap(Qr.bitmap(url, w * 3 / 5));
        qr.setAdjustViewBounds(true);
        LinearLayout.LayoutParams lp = new LinearLayout.LayoutParams(w * 3 / 5, w * 3 / 5);
        lp.gravity = Gravity.CENTER_HORIZONTAL;
        col.addView(qr, lp);
        TextView hint = Ui.text(this, "Scan with a phone signed in to " + host(), 12, Ui.MUTED);
        hint.setGravity(Gravity.CENTER);
        hint.setPadding(0, Ui.dp(this, 6), 0, 0);
        col.addView(hint);
        status = Ui.text(this, "", 12, Ui.MUTED);
        status.setGravity(Gravity.CENTER);
        col.addView(status);
        col.addView(Ui.button(this, "Change server", Ui.GREY, v -> {
            Api.prefs(this).edit().remove("base").apply();
            render();
        }));

        String body = "{\"secret\":\"" + secret + "\"}";
        Thread t = new Thread(() -> {
            Thread me = Thread.currentThread();
            while (!me.isInterrupted()) {
                try {
                    String tok = new JSONObject(Api.post(this, "/watch/pair", body, 40_000)).optString("token");
                    if (!tok.isEmpty()) {
                        Api.prefs(this).edit().putString("token", tok).apply();
                        Uploader.schedule(this); // anything recorded before a sign out
                        ui.post(() -> { if (pairing == me) render(); });
                        return;
                    }
                    ui.post(() -> status.setText(""));
                } catch (Exception e) {
                    if (me.isInterrupted()) return;
                    android.util.Log.w("msg", "pair", e);
                    ui.post(() -> status.setText("Cannot reach " + host()));
                    try {
                        Thread.sleep(5_000);
                    } catch (InterruptedException ie) {
                        return;
                    }
                }
            }
        }, "pair");
        pairing = t;
        t.start();
    }

    private String host() {
        String b = Api.base(this);
        return b == null ? "" : b.substring(b.indexOf("://") + 3);
    }

    private static String b64(byte[] b) {
        return Base64.encodeToString(b, Base64.URL_SAFE | Base64.NO_PADDING | Base64.NO_WRAP);
    }

    // chat list

    private void list() {
        LinearLayout col = Ui.screen(this, scroll);
        col.addView(Ui.title(this, "msg"));
        status = Ui.text(this, "Loading…", 12, Ui.MUTED);
        status.setGravity(Gravity.CENTER);
        col.addView(status);
        live = new Live(this, "/events", () -> {
            ui.removeCallbacks(refresh);
            ui.postDelayed(refresh, 300);
        });
        live.start();
        refresh();
    }

    private void refresh() {
        if (live == null) return;
        io.execute(() -> {
            try {
                String body = Api.get(this, "/watch/chats");
                JSONArray chats = new JSONObject(body).getJSONArray("chats");
                ui.post(() -> showChats(body, chats));
            } catch (Api.AuthException e) {
                ui.post(this::render);
            } catch (Exception e) {
                ui.post(() -> { if (shown == null && status != null) status.setText("Cannot reach " + host()); });
            }
        });
    }

    private void showChats(String body, JSONArray chats) {
        if (live == null || body.equals(shown)) return;
        shown = body;
        LinearLayout col = (LinearLayout) scroll[0].getChildAt(0);
        col.removeViews(1, col.getChildCount() - 1);
        status = null;
        if (chats.length() == 0) col.addView(Ui.text(this, "No conversations yet.", 13, Ui.MUTED));
        int pad = Ui.dp(this, 10);
        for (int i = 0; i < chats.length(); i++) {
            JSONObject c = chats.optJSONObject(i);
            long id = c.optLong("id");
            String title = c.optString("title");
            LinearLayout row = new LinearLayout(this);
            row.setOrientation(LinearLayout.VERTICAL);
            row.setPadding(pad + pad / 2, pad, pad + pad / 2, pad);
            TextView t = Ui.text(this, title, 15, 0xFFFFFFFF);
            t.setTypeface(Typeface.DEFAULT_BOLD);
            t.setSingleLine();
            t.setEllipsize(TextUtils.TruncateAt.END);
            row.addView(t);
            String last = c.optString("last");
            long at = c.optLong("at");
            if (at > 0) {
                CharSequence when = DateUtils.getRelativeTimeSpanString(at * 1000, System.currentTimeMillis(),
                        DateUtils.MINUTE_IN_MILLIS, DateUtils.FORMAT_ABBREV_RELATIVE);
                TextView l = Ui.text(this, last.replace('\n', ' ') + " · " + when, 12, Ui.MUTED);
                l.setMaxLines(2);
                l.setEllipsize(TextUtils.TruncateAt.END);
                row.addView(l);
            }
            Ui.clickable(row, Ui.GREY, Ui.dp(this, 18), v -> startActivity(new Intent(this, ChatActivity.class)
                    .putExtra("id", id).putExtra("title", title)));
            LinearLayout.LayoutParams lp = new LinearLayout.LayoutParams(-1, -2);
            lp.topMargin = Ui.dp(this, 6);
            col.addView(row, lp);
        }
        col.addView(Ui.button(this, "Sign out", Ui.GREY, v -> {
            Api.signOut(this);
            render();
        }));
    }
}

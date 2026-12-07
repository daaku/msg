package org.daaku.msg.watch;

import android.Manifest;
import android.app.Activity;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.media.AudioAttributes;
import android.media.MediaPlayer;
import android.media.MediaRecorder;
import android.os.Build;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.text.format.DateFormat;
import android.text.format.DateUtils;
import android.view.Gravity;
import android.view.WindowManager;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import java.io.File;
import java.util.Arrays;
import java.util.Comparator;
import java.util.HashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import org.json.JSONArray;
import org.json.JSONObject;

/** One chat: its text and voice messages, voice playback, and recording a voice message. */
public class ChatActivity extends Activity {
    private static final float[] SPEEDS = {1f, 1.25f, 1.5f, 2f};
    private static final int MAX_RECORDING_MS = 10 * 60_000;

    private final Handler ui = new Handler(Looper.getMainLooper());
    private final ExecutorService io = Executors.newSingleThreadExecutor();
    private final ScrollView[] scroll = new ScrollView[1];
    private final Runnable refresh = this::refresh;
    private final Map<Long, TextView> voiceLabels = new HashMap<>();
    private long chat;
    private String title;
    private Live live;
    private String shown; // the view as last rendered, with the outbox count
    private JSONArray messages = new JSONArray();
    private boolean dm;
    private TextView status, speedView;

    private MediaPlayer player;
    private long playing; // the message id loaded in player, or being fetched
    private final Runnable tick = this::tick;

    private MediaRecorder recorder;
    private File recording;
    private long recordStart;
    private TextView recordTime;
    private final Runnable recordTick = this::recordTick;

    @Override
    protected void onCreate(Bundle b) {
        super.onCreate(b);
        chat = getIntent().getLongExtra("id", 0);
        title = getIntent().getStringExtra("title");
        io.execute(this::pruneCache);
    }

    @Override
    protected void onStart() {
        super.onStart();
        if (Api.token(this) == null) {
            signedOut();
            return;
        }
        Uploader.changed = () -> ui.post(() -> show(null));
        if (!Uploader.pending(this, chat).isEmpty()) Uploader.schedule(this);
        shown = null;
        build();
        live = new Live(this, "/events?chat=" + chat, () -> {
            ui.removeCallbacks(refresh);
            ui.postDelayed(refresh, 300);
        });
        live.start();
        refresh();
    }

    @Override
    protected void onResume() {
        super.onResume();
        if (scroll[0] != null) scroll[0].requestFocus();
    }

    /** Off screen, nothing runs: no stream, no playback, no recording. Uploads go on. */
    @Override
    protected void onStop() {
        super.onStop();
        Uploader.changed = null;
        ui.removeCallbacks(refresh);
        if (live != null) live.stop();
        live = null;
        stopPlayer();
        stopRecording(false);
    }

    @Override
    protected void onDestroy() {
        super.onDestroy();
        io.shutdownNow();
    }

    private void signedOut() {
        startActivity(new Intent(this, MainActivity.class));
        finish();
    }

    // the view

    private void build() {
        voiceLabels.clear();
        LinearLayout col = Ui.screen(this, scroll);
        col.addView(Ui.title(this, title));
        speedView = Ui.text(this, "", 11, Ui.MUTED);
        speedView.setGravity(Gravity.CENTER);
        speedView.setOnClickListener(v -> cycleSpeed());
        col.addView(speedView);
        updateSpeed();
        status = Ui.text(this, "Loading…", 12, Ui.MUTED);
        status.setGravity(Gravity.CENTER);
        col.addView(status);
    }

    private void refresh() {
        if (live == null) return;
        io.execute(() -> {
            try {
                String body = Api.get(this, "/watch/c/" + chat);
                ui.post(() -> show(body));
            } catch (Api.AuthException e) {
                ui.post(this::signedOut);
            } catch (Api.HttpException e) {
                if (e.code == 404) ui.post(this::finish); // no longer in the chat
            } catch (Exception e) {
                ui.post(() -> { if (shown == null && status != null) status.setText("Cannot reach the server"); });
            }
        });
    }

    /** Renders body, or the last body again when null (the outbox changed). */
    private void show(String body) {
        if (live == null || recorder != null) return;
        List<File> outbox = Uploader.pending(this, chat);
        if (body == null) {
            if (shown == null) return;
            body = shown.substring(shown.indexOf('\n') + 1);
        }
        String key = outbox.size() + "\n" + body;
        if (key.equals(shown)) return;
        try {
            JSONObject v = new JSONObject(body);
            messages = v.getJSONArray("messages");
            dm = v.optBoolean("dm");
        } catch (Exception e) {
            return;
        }
        ScrollView s = scroll[0];
        boolean atEnd = shown == null || !s.canScrollVertically(1);
        shown = key;
        LinearLayout col = (LinearLayout) s.getChildAt(0);
        col.removeViews(2, col.getChildCount() - 2);
        status = null;
        voiceLabels.clear();
        for (int i = 0; i < messages.length(); i++) addMessage(col, messages.optJSONObject(i));
        for (int i = 0; i < outbox.size(); i++) addBubble(col, true, null, "🎤 Sending…", null);
        addMic(col);
        if (atEnd) s.post(() -> s.scrollTo(0, col.getHeight()));
    }

    private void addMessage(LinearLayout col, JSONObject m) {
        boolean mine = m.optBoolean("mine");
        String from = dm || mine ? null : m.optString("from");
        long at = m.optLong("at") * 1000;
        String when = DateUtils.isToday(at)
                ? DateFormat.getTimeFormat(this).format(at)
                : DateUtils.formatDateTime(this, at, DateUtils.FORMAT_SHOW_DATE | DateUtils.FORMAT_ABBREV_MONTH
                        | DateUtils.FORMAT_SHOW_TIME);
        long id = m.optLong("id");
        if (!m.optString("voice").isEmpty()) {
            TextView t = addBubble(col, mine, from, "", when);
            voiceLabels.put(id, t);
            label(id);
            t.setOnClickListener(v -> toggle(id));
        } else if (m.optBoolean("pending")) {
            addBubble(col, mine, from, "🎤 …", when);
        } else {
            addBubble(col, mine, from, m.optString("text"), when);
        }
    }

    private TextView addBubble(LinearLayout col, boolean mine, String from, String text, String when) {
        int w = getResources().getDisplayMetrics().widthPixels, pad = Ui.dp(this, 8);
        LinearLayout row = new LinearLayout(this);
        row.setOrientation(LinearLayout.VERTICAL);
        row.setGravity(mine ? Gravity.END : Gravity.START);
        LinearLayout.LayoutParams wrap = new LinearLayout.LayoutParams(-2, -2);
        if (from != null) row.addView(Ui.text(this, from, 11, Ui.MUTED), wrap);
        TextView t = Ui.text(this, text, 14, 0xFFFFFFFF);
        t.setPadding(pad + pad / 2, pad, pad + pad / 2, pad);
        t.setBackground(Ui.round(mine ? Ui.BLUE : Ui.GREY, Ui.dp(this, 16)));
        t.setMaxWidth(w * 7 / 10);
        row.addView(t, wrap);
        if (when != null) row.addView(Ui.text(this, when, 10, Ui.MUTED), wrap);
        LinearLayout.LayoutParams lp = new LinearLayout.LayoutParams(-1, -2);
        lp.topMargin = Ui.dp(this, 6);
        col.addView(row, lp);
        return t;
    }

    private void addMic(LinearLayout col) {
        int size = Ui.dp(this, 52);
        ImageView mic = new ImageView(this);
        mic.setImageResource(R.drawable.ic_mic);
        mic.setScaleType(ImageView.ScaleType.CENTER);
        mic.setContentDescription("Record a voice message");
        Ui.clickable(mic, Ui.BLUE, size / 2f, v -> record());
        LinearLayout.LayoutParams lp = new LinearLayout.LayoutParams(size, size);
        lp.gravity = Gravity.CENTER_HORIZONTAL;
        lp.topMargin = Ui.dp(this, 14);
        col.addView(mic, lp);
    }

    // playback

    private float speed() {
        return Api.prefs(this).getFloat("speed", 1f);
    }

    private void updateSpeed() {
        speedView.setText(String.format(Locale.US, "%s× speed", fmtSpeed(speed())));
    }

    private static String fmtSpeed(float s) {
        return s == (int) s ? String.valueOf((int) s) : String.valueOf(s);
    }

    private void cycleSpeed() {
        float s = speed(), next = SPEEDS[0];
        for (int i = 0; i < SPEEDS.length; i++) if (SPEEDS[i] == s) next = SPEEDS[(i + 1) % SPEEDS.length];
        Api.prefs(this).edit().putFloat("speed", next).apply();
        updateSpeed();
        if (player != null && player.isPlaying()) player.setPlaybackParams(player.getPlaybackParams().setSpeed(next));
    }

    private void toggle(long id) {
        if (id == playing && player != null) {
            if (player.isPlaying()) {
                player.pause();
            } else {
                player.start();
                player.setPlaybackParams(player.getPlaybackParams().setSpeed(speed()));
            }
            tick();
            return;
        }
        stopPlayer();
        JSONObject m = find(id);
        if (m == null) return;
        playing = id;
        label(id);
        String path = m.optString("voice");
        File f = new File(getCacheDir(), "v" + id + ".m4a");
        io.execute(() -> {
            try {
                if (!f.exists()) Api.download(this, path, f);
                ui.post(() -> start(id, f));
            } catch (Exception e) {
                ui.post(() -> {
                    if (playing == id) stopPlayer();
                });
            }
        });
    }

    private void start(long id, File f) {
        if (playing != id || live == null) return;
        MediaPlayer p = new MediaPlayer();
        try {
            p.setAudioAttributes(new AudioAttributes.Builder().setUsage(AudioAttributes.USAGE_MEDIA)
                    .setContentType(AudioAttributes.CONTENT_TYPE_SPEECH).build());
            p.setDataSource(f.getPath());
            p.prepare();
            p.start();
            p.setPlaybackParams(p.getPlaybackParams().setSpeed(speed()));
        } catch (Exception e) {
            p.release();
            f.delete(); // perhaps a broken download: fetch it again next time
            stopPlayer();
            return;
        }
        f.setLastModified(System.currentTimeMillis());
        player = p;
        p.setOnCompletionListener(x -> {
            stopPlayer();
            playNext(id);
        });
        tick();
    }

    /** Goes on to the next message while it is a voice message too. */
    private void playNext(long id) {
        for (int i = 0; i < messages.length() - 1; i++) {
            if (messages.optJSONObject(i).optLong("id") != id) continue;
            JSONObject next = messages.optJSONObject(i + 1);
            if (!next.optString("voice").isEmpty()) toggle(next.optLong("id"));
            return;
        }
    }

    private void stopPlayer() {
        ui.removeCallbacks(tick);
        long was = playing;
        playing = 0;
        if (player != null) player.release();
        player = null;
        label(was);
    }

    private void tick() {
        ui.removeCallbacks(tick);
        label(playing);
        if (player != null && player.isPlaying()) ui.postDelayed(tick, 500);
    }

    private void label(long id) {
        TextView t = voiceLabels.get(id);
        JSONObject m = find(id);
        if (t == null || m == null) return;
        long dur = m.optLong("duration");
        if (id != playing) {
            t.setText("▶  " + fmt(dur));
        } else if (player == null) {
            t.setText("…  " + fmt(dur));
        } else {
            t.setText((player.isPlaying() ? "❚❚  " : "▶  ") + fmt(player.getCurrentPosition() / 1000) + " / " + fmt(dur));
        }
    }

    private JSONObject find(long id) {
        for (int i = 0; i < messages.length(); i++) {
            JSONObject m = messages.optJSONObject(i);
            if (m.optLong("id") == id) return m;
        }
        return null;
    }

    private static String fmt(long s) {
        return String.format(Locale.US, "%d:%02d", s / 60, s % 60);
    }

    /** Keeps the newest downloaded recordings, up to 30. */
    private void pruneCache() {
        File[] fs = getCacheDir().listFiles((d, n) -> n.startsWith("v"));
        if (fs == null || fs.length <= 30) return;
        Arrays.sort(fs, Comparator.comparingLong(File::lastModified).reversed());
        for (int i = 30; i < fs.length; i++) fs[i].delete();
    }

    // recording

    private void record() {
        if (checkSelfPermission(Manifest.permission.RECORD_AUDIO) != PackageManager.PERMISSION_GRANTED) {
            requestPermissions(new String[]{Manifest.permission.RECORD_AUDIO}, 1);
            return;
        }
        stopPlayer();
        recording = new File(getCacheDir(), "recording.ogg");
        MediaRecorder r = Build.VERSION.SDK_INT >= 31 ? new MediaRecorder(this) : newRecorder();
        try {
            r.setAudioSource(MediaRecorder.AudioSource.MIC);
            r.setOutputFormat(MediaRecorder.OutputFormat.OGG);
            r.setAudioEncoder(MediaRecorder.AudioEncoder.OPUS);
            r.setAudioChannels(1);
            r.setAudioSamplingRate(16_000);
            r.setAudioEncodingBitRate(24_000);
            r.setMaxDuration(MAX_RECORDING_MS);
            r.setOutputFile(recording.getPath());
            r.setOnInfoListener((x, what, extra) -> {
                if (what == MediaRecorder.MEDIA_RECORDER_INFO_MAX_DURATION_REACHED) stopRecording(true);
            });
            r.prepare();
            r.start();
        } catch (Exception e) {
            r.release();
            return;
        }
        recorder = r;
        recordStart = System.currentTimeMillis();
        getWindow().addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);

        LinearLayout col = Ui.screen(this, scroll);
        int w = getResources().getDisplayMetrics().widthPixels;
        col.setPadding(w / 7, w / 5, w / 7, w / 7);
        TextView dot = Ui.text(this, "● Recording", 13, Ui.RED);
        dot.setGravity(Gravity.CENTER);
        col.addView(dot);
        recordTime = Ui.text(this, "0:00", 34, 0xFFFFFFFF);
        recordTime.setGravity(Gravity.CENTER);
        col.addView(recordTime);
        LinearLayout buttons = new LinearLayout(this);
        buttons.setGravity(Gravity.CENTER_HORIZONTAL);
        buttons.setBaselineAligned(false);
        int size = Ui.dp(this, 52), gap = Ui.dp(this, 10);
        TextView cancel = Ui.text(this, "✕", 22, 0xFFFFFFFF), send = Ui.text(this, "✓", 22, 0xFFFFFFFF);
        cancel.setContentDescription("Delete recording");
        send.setContentDescription("Send voice message");
        for (TextView b : new TextView[]{cancel, send}) {
            b.setGravity(Gravity.CENTER);
            LinearLayout.LayoutParams lp = new LinearLayout.LayoutParams(size, size);
            lp.setMargins(gap, gap, gap, 0);
            buttons.addView(b, lp);
        }
        Ui.clickable(cancel, Ui.GREY, size / 2f, v -> stopRecording(false));
        Ui.clickable(send, Ui.BLUE, size / 2f, v -> stopRecording(true));
        col.addView(buttons);
        recordTick();
    }

    @SuppressWarnings("deprecation")
    private static MediaRecorder newRecorder() {
        return new MediaRecorder();
    }

    @Override
    public void onRequestPermissionsResult(int code, String[] perms, int[] results) {
        if (results.length > 0 && results[0] == PackageManager.PERMISSION_GRANTED) record();
    }

    private void recordTick() {
        if (recorder == null) return;
        recordTime.setText(fmt((System.currentTimeMillis() - recordStart) / 1000));
        ui.postDelayed(recordTick, 1000);
    }

    /** Ends the recording, and puts it in the outbox when send is true. */
    private void stopRecording(boolean send) {
        MediaRecorder r = recorder;
        if (r == null) return;
        recorder = null;
        ui.removeCallbacks(recordTick);
        getWindow().clearFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
        boolean ok;
        try {
            r.stop();
            ok = true;
        } catch (RuntimeException e) {
            ok = false; // too short to hold anything
        }
        r.release();
        if (send && ok && recording.length() > 0) {
            File out = new File(Uploader.outbox(this), System.currentTimeMillis() + "-" + chat + ".ogg");
            if (recording.renameTo(out)) Uploader.schedule(this);
        }
        recording.delete();
        if (live == null) return; // going off screen
        shown = null;
        build();
        refresh();
    }
}

package org.daaku.msg.watch;

import android.app.job.JobInfo;
import android.app.job.JobParameters;
import android.app.job.JobScheduler;
import android.app.job.JobService;
import android.content.ComponentName;
import android.content.Context;
import android.os.Build;
import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import org.json.JSONException;
import org.json.JSONObject;

/**
 * Sends recorded voice messages. Each is a file <ts>-<chat>.ogg in the outbox until the server
 * has it, with <ts>-<chat>.json holding the upload in progress, so a retry resumes rather than
 * sends twice. This job is the only thing the app runs when it is not on screen.
 */
public class Uploader extends JobService {
    private static final int JOB = 1;

    /** Runs on a worker thread after each message sent; set by the chat screen. */
    static volatile Runnable changed;

    static File outbox(Context c) {
        File d = new File(c.getFilesDir(), "outbox");
        d.mkdirs();
        return d;
    }

    /** The recordings waiting for chat, oldest first. */
    static List<File> pending(Context c, long chat) {
        List<File> out = new ArrayList<>();
        for (File f : sorted(c)) if (chatOf(f) == chat) out.add(f);
        return out;
    }

    static void schedule(Context c) {
        JobScheduler js = c.getSystemService(JobScheduler.class);
        JobInfo.Builder b = new JobInfo.Builder(JOB, new ComponentName(c, Uploader.class))
                .setRequiredNetworkType(JobInfo.NETWORK_TYPE_ANY)
                .setPersisted(true) // survives a reboot
                .setBackoffCriteria(15_000, JobInfo.BACKOFF_POLICY_EXPONENTIAL);
        if (Build.VERSION.SDK_INT >= 31) {
            try {
                if (js.schedule(b.setExpedited(true).build()) == JobScheduler.RESULT_SUCCESS) return;
            } catch (RuntimeException e) {
                // out of expedited quota: a regular job
            }
            b.setExpedited(false);
        }
        js.schedule(b.build());
    }

    @Override
    public boolean onStartJob(JobParameters params) {
        new Thread(() -> jobFinished(params, !sendAll(this)), "upload").start();
        return true;
    }

    @Override
    public boolean onStopJob(JobParameters params) {
        return true;
    }

    private static File[] sorted(Context c) {
        File[] fs = outbox(c).listFiles((d, n) -> n.endsWith(".ogg"));
        if (fs == null) return new File[0];
        Arrays.sort(fs);
        return fs;
    }

    private static long chatOf(File f) {
        String n = f.getName();
        return Long.parseLong(n.substring(n.indexOf('-') + 1, n.length() - 4));
    }

    /** Sends everything waiting. False when something is left to retry later. */
    static synchronized boolean sendAll(Context c) {
        for (File f : sorted(c)) {
            try {
                send(c, f);
            } catch (Api.AuthException e) {
                return true; // nothing to do until the watch is signed in again
            } catch (IOException | JSONException e) {
                return false;
            }
            Runnable r = changed;
            if (r != null) r.run();
        }
        return true;
    }

    private static void send(Context c, File f) throws IOException, JSONException {
        File state = new File(f.getPath().replace(".ogg", ".json"));
        JSONObject st = state.exists()
                ? new JSONObject(new String(Files.readAllBytes(state.toPath()), StandardCharsets.UTF_8))
                : null;
        if (st == null) {
            JSONObject in = new JSONObject().put("chat", chatOf(f)).put("name", "voice.ogg")
                    .put("size", f.length()).put("voice", true);
            try {
                JSONObject out = new JSONObject(Api.post(c, "/upload/init", in.toString(), 30_000));
                st = new JSONObject().put("file", out.getLong("file"))
                        .put("url", out.getJSONArray("urls").getString(0));
            } catch (Api.HttpException e) {
                if (e.code / 100 != 4) throw e;
                done(f, state); // no longer in the chat, or refused: never going to work
                return;
            }
            try (FileOutputStream o = new FileOutputStream(state)) {
                o.write(st.toString().getBytes(StandardCharsets.UTF_8));
            }
        }
        try {
            Api.put(st.getString("url"), f);
            Api.post(c, "/upload/complete", new JSONObject().put("file", st.getLong("file")).toString(), 60_000);
        } catch (Api.HttpException e) {
            if (e.code == 404) { // completed already, with the answer lost, or dropped
                done(f, state);
                return;
            }
            if (e.code / 100 == 4) state.delete(); // expired or mismatched: start over
            throw e;
        }
        done(f, state);
    }

    private static void done(File f, File state) {
        f.delete();
        state.delete();
    }
}

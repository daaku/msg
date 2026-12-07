package org.daaku.msg.watch;

import android.content.Context;
import android.content.SharedPreferences;
import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.util.HashMap;
import java.util.List;
import java.util.Map;

/**
 * Talks to the msg server as the browser does, with the session cookie, keeping the one the
 * server renews. Every call blocks: never on the main thread.
 */
final class Api {
    /** The session is gone: the watch must be signed in again. */
    static final class AuthException extends IOException {
        AuthException() {
            super("signed out");
        }
    }

    static final class HttpException extends IOException {
        final int code;

        HttpException(int code) {
            super("HTTP " + code);
            this.code = code;
        }
    }

    // url to {etag, body}, so a refresh after a ping costs no body when nothing changed
    private static final Map<String, String[]> cache = new HashMap<>();

    private Api() {}

    static SharedPreferences prefs(Context c) {
        return c.getSharedPreferences("msg", Context.MODE_PRIVATE);
    }

    /** https://host, or null before setup. */
    static String base(Context c) {
        return prefs(c).getString("base", null);
    }

    static String token(Context c) {
        return prefs(c).getString("token", null);
    }

    static void signOut(Context c) {
        prefs(c).edit().remove("token").apply();
        synchronized (cache) {
            cache.clear();
        }
    }

    static HttpURLConnection open(Context c, String path, String method, int readTimeoutMs) throws IOException {
        HttpURLConnection conn = (HttpURLConnection) new URL(base(c) + path).openConnection();
        conn.setRequestMethod(method);
        conn.setInstanceFollowRedirects(false); // a redirect is to sign in, or to S3
        conn.setConnectTimeout(15_000);
        conn.setReadTimeout(readTimeoutMs);
        conn.setUseCaches(false);
        String tok = token(c);
        if (tok != null) conn.setRequestProperty("Cookie", "s=" + tok);
        return conn;
    }

    /** Checks the response: keeps a renewed session, throws on a lost one or an error. */
    static int check(Context c, HttpURLConnection conn) throws IOException {
        int code = conn.getResponseCode();
        List<String> cookies = conn.getHeaderFields().get("Set-Cookie");
        if (cookies != null) {
            for (String ck : cookies) {
                if (!ck.startsWith("s=")) continue;
                int end = ck.indexOf(';');
                String v = ck.substring(2, end < 0 ? ck.length() : end);
                if (!v.isEmpty()) prefs(c).edit().putString("token", v).apply();
            }
        }
        String loc = conn.getHeaderField("Location");
        if (code == 401 || (code == 303 && loc != null && loc.contains("/sign-in"))) {
            if (token(c) != null) signOut(c);
            throw new AuthException();
        }
        return code;
    }

    static String get(Context c, String path) throws IOException {
        String[] cached;
        synchronized (cache) {
            cached = cache.get(path);
        }
        HttpURLConnection conn = open(c, path, "GET", 30_000);
        try {
            if (cached != null) conn.setRequestProperty("If-None-Match", cached[0]);
            int code = check(c, conn);
            if (code == 304 && cached != null) return cached[1];
            if (code != 200) throw new HttpException(code);
            String body = read(conn.getInputStream());
            String etag = conn.getHeaderField("ETag");
            if (etag != null) {
                synchronized (cache) {
                    cache.put(path, new String[]{etag, body});
                }
            }
            return body;
        } finally {
            conn.disconnect();
        }
    }

    static String post(Context c, String path, String json, int readTimeoutMs) throws IOException {
        HttpURLConnection conn = open(c, path, "POST", readTimeoutMs);
        try {
            byte[] b = json.getBytes(StandardCharsets.UTF_8);
            conn.setDoOutput(true);
            conn.setFixedLengthStreamingMode(b.length);
            conn.setRequestProperty("Content-Type", "application/json");
            try (OutputStream out = conn.getOutputStream()) {
                out.write(b);
            }
            int code = check(c, conn);
            if (code != 200) throw new HttpException(code);
            return read(conn.getInputStream());
        } finally {
            conn.disconnect();
        }
    }

    /** PUTs a file to a presigned URL, without the session cookie. */
    static void put(String url, File f) throws IOException {
        HttpURLConnection conn = (HttpURLConnection) new URL(url).openConnection();
        try {
            conn.setRequestMethod("PUT");
            conn.setConnectTimeout(15_000);
            conn.setReadTimeout(60_000);
            conn.setDoOutput(true);
            conn.setFixedLengthStreamingMode(f.length());
            try (OutputStream out = conn.getOutputStream(); InputStream in = new java.io.FileInputStream(f)) {
                copy(in, out);
            }
            int code = conn.getResponseCode();
            if (code / 100 != 2) throw new HttpException(code);
        } finally {
            conn.disconnect();
        }
    }

    /**
     * Downloads a /f/ path to out. The server answers with a redirect to a signed URL, which is
     * fetched without the session cookie.
     */
    static void download(Context c, String path, File out) throws IOException {
        HttpURLConnection conn = open(c, path, "GET", 30_000);
        String loc;
        try {
            int code = check(c, conn);
            if (code / 100 != 3) throw new HttpException(code);
            loc = conn.getHeaderField("Location");
        } finally {
            conn.disconnect();
        }
        URL u = new URL(new URL(base(c) + path), loc);
        conn = (HttpURLConnection) u.openConnection();
        File tmp = new File(out.getPath() + ".tmp");
        try {
            conn.setConnectTimeout(15_000);
            conn.setReadTimeout(30_000);
            if (conn.getResponseCode() != 200) throw new HttpException(conn.getResponseCode());
            try (InputStream in = conn.getInputStream(); OutputStream o = new FileOutputStream(tmp)) {
                copy(in, o);
            }
            if (!tmp.renameTo(out)) throw new IOException("rename failed");
        } finally {
            conn.disconnect();
            tmp.delete();
        }
    }

    static String read(InputStream in) throws IOException {
        try (in) {
            ByteArrayOutputStream out = new ByteArrayOutputStream();
            copy(in, out);
            return out.toString(StandardCharsets.UTF_8.name());
        }
    }

    private static void copy(InputStream in, OutputStream out) throws IOException {
        byte[] buf = new byte[16 << 10];
        for (int n; (n = in.read(buf)) > 0; ) out.write(buf, 0, n);
    }
}

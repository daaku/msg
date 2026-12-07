package org.daaku.msg.watch;

import android.graphics.Bitmap;
import android.graphics.Color;

/**
 * A minimal QR code encoder: byte mode, error correction level L, versions 1 to 6 (up to
 * 134 bytes), always mask 0. Enough for a sign in link.
 */
final class Qr {
    // per version: error correction codewords per block, blocks, data codewords per block
    private static final int[][] V = {null, {7, 1, 19}, {10, 1, 34}, {15, 1, 55}, {20, 1, 80},
            {26, 1, 108}, {18, 2, 68}};

    private Qr() {}

    /** The modules, true for dark, [y][x]. */
    static boolean[][] encode(byte[] text) {
        int ver = 1;
        while (ver <= 6 && 2 + text.length > V[ver][1] * V[ver][2]) ver++;
        if (ver > 6) throw new IllegalArgumentException("too long for a QR code");
        int ec = V[ver][0], blocks = V[ver][1], per = V[ver][2], cap = blocks * per;

        // data: mode, length, bytes, terminator, then alternating pad bytes
        byte[] data = new byte[cap];
        int bit = 0;
        bit = put(data, bit, 0b0100, 4);
        bit = put(data, bit, text.length, 8);
        for (byte b : text) bit = put(data, bit, b & 0xFF, 8);
        bit = put(data, bit, 0, Math.min(4, cap * 8 - bit));
        for (int i = (bit + 7) / 8, pad = 0xEC; i < cap; i++, pad ^= 0xEC ^ 0x11) data[i] = (byte) pad;

        // codewords: data then error correction, interleaved across blocks
        byte[] all = new byte[cap + blocks * ec];
        int n = 0;
        for (int i = 0; i < per; i++) for (int b = 0; b < blocks; b++) all[n++] = data[b * per + i];
        byte[][] ecc = new byte[blocks][];
        for (int b = 0; b < blocks; b++) ecc[b] = reedSolomon(data, b * per, per, ec);
        for (int i = 0; i < ec; i++) for (int b = 0; b < blocks; b++) all[n++] = ecc[b][i];

        int size = 17 + 4 * ver;
        boolean[][] m = new boolean[size][size], fn = new boolean[size][size];
        for (int i = 0; i < size; i++) {
            set(m, fn, 6, i, i % 2 == 0);
            set(m, fn, i, 6, i % 2 == 0);
        }
        finder(m, fn, 3, 3);
        finder(m, fn, size - 4, 3);
        finder(m, fn, 3, size - 4);
        if (ver > 1) {
            int c = size - 7;
            for (int dy = -2; dy <= 2; dy++)
                for (int dx = -2; dx <= 2; dx++)
                    set(m, fn, c + dx, c + dy, Math.max(Math.abs(dx), Math.abs(dy)) != 1);
        }
        format(m, fn, size);

        // zigzag from the bottom right, two columns at a time, mask 0 applied on the way
        int i = 0;
        for (int right = size - 1; right >= 1; right -= 2) {
            if (right == 6) right = 5;
            boolean up = ((right + 1) & 2) == 0;
            for (int v = 0; v < size; v++) {
                int y = up ? size - 1 - v : v;
                for (int j = 0; j < 2; j++) {
                    int x = right - j;
                    if (fn[y][x]) continue;
                    boolean dark = i < all.length * 8 && ((all[i >>> 3] >>> (7 - (i & 7))) & 1) != 0;
                    m[y][x] = dark ^ ((x + y) % 2 == 0);
                    i++;
                }
            }
        }
        return m;
    }

    /** The code as a bitmap of about px pixels, with a quiet zone, dark on white. */
    static Bitmap bitmap(String text, int px) {
        boolean[][] m = encode(text.getBytes(java.nio.charset.StandardCharsets.UTF_8));
        int quiet = 2, cells = m.length + 2 * quiet, scale = Math.max(1, px / cells), w = cells * scale;
        int[] pixels = new int[w * w];
        for (int y = 0; y < w; y++) {
            for (int x = 0; x < w; x++) {
                int my = y / scale - quiet, mx = x / scale - quiet;
                boolean dark = my >= 0 && mx >= 0 && my < m.length && mx < m.length && m[my][mx];
                pixels[y * w + x] = dark ? Color.BLACK : Color.WHITE;
            }
        }
        return Bitmap.createBitmap(pixels, w, w, Bitmap.Config.RGB_565);
    }

    private static int put(byte[] buf, int bit, int val, int len) {
        for (int i = len - 1; i >= 0; i--, bit++) {
            if (((val >>> i) & 1) != 0) buf[bit >>> 3] |= (byte) (0x80 >>> (bit & 7));
        }
        return bit;
    }

    private static void set(boolean[][] m, boolean[][] fn, int x, int y, boolean dark) {
        m[y][x] = dark;
        fn[y][x] = true;
    }

    private static void finder(boolean[][] m, boolean[][] fn, int cx, int cy) {
        for (int dy = -4; dy <= 4; dy++) {
            for (int dx = -4; dx <= 4; dx++) {
                int x = cx + dx, y = cy + dy, d = Math.max(Math.abs(dx), Math.abs(dy));
                if (x >= 0 && y >= 0 && x < m.length && y < m.length) set(m, fn, x, y, d != 2 && d != 4);
            }
        }
    }

    /** Format information for level L and mask 0, both copies, and the dark module. */
    private static void format(boolean[][] m, boolean[][] fn, int size) {
        int data = 1 << 3, rem = data; // L is 01, mask 000
        for (int i = 0; i < 10; i++) rem = (rem << 1) ^ ((rem >>> 9) * 0x537);
        int bits = ((data << 10) | rem) ^ 0x5412;
        for (int i = 0; i <= 5; i++) set(m, fn, 8, i, bit(bits, i));
        set(m, fn, 8, 7, bit(bits, 6));
        set(m, fn, 8, 8, bit(bits, 7));
        set(m, fn, 7, 8, bit(bits, 8));
        for (int i = 9; i < 15; i++) set(m, fn, 14 - i, 8, bit(bits, i));
        for (int i = 0; i < 8; i++) set(m, fn, size - 1 - i, 8, bit(bits, i));
        for (int i = 8; i < 15; i++) set(m, fn, 8, size - 15 + i, bit(bits, i));
        set(m, fn, 8, size - 8, true);
    }

    private static boolean bit(int x, int i) {
        return ((x >>> i) & 1) != 0;
    }

    private static int mul(int x, int y) {
        int z = 0;
        for (int i = 7; i >= 0; i--) {
            z = (z << 1) ^ ((z >>> 7) * 0x11D);
            z ^= ((y >>> i) & 1) * x;
        }
        return z;
    }

    private static byte[] reedSolomon(byte[] data, int off, int len, int degree) {
        int[] div = new int[degree];
        div[degree - 1] = 1;
        for (int i = 0, root = 1; i < degree; i++, root = mul(root, 2)) {
            for (int j = 0; j < degree; j++) {
                div[j] = mul(div[j], root);
                if (j + 1 < degree) div[j] ^= div[j + 1];
            }
        }
        int[] r = new int[degree];
        for (int k = off; k < off + len; k++) {
            int f = (data[k] & 0xFF) ^ r[0];
            System.arraycopy(r, 1, r, 0, degree - 1);
            r[degree - 1] = 0;
            for (int j = 0; j < degree; j++) r[j] ^= mul(div[j], f);
        }
        byte[] out = new byte[degree];
        for (int j = 0; j < degree; j++) out[j] = (byte) r[j];
        return out;
    }
}

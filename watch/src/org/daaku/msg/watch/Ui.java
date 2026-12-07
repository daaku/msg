package org.daaku.msg.watch;

import android.app.Activity;
import android.content.res.ColorStateList;
import android.graphics.Typeface;
import android.graphics.drawable.GradientDrawable;
import android.graphics.drawable.RippleDrawable;
import android.text.TextUtils;
import android.view.Gravity;
import android.view.View;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;

/** Views built in code: there are few, and no layout inflation to pay for. */
final class Ui {
    static final int BLUE = 0xFF2F6FDE, GREY = 0xFF2A2A2E, MUTED = 0xFFA0A0A8, RED = 0xFFE5484D;

    private Ui() {}

    static int dp(Activity a, float v) {
        return Math.round(v * a.getResources().getDisplayMetrics().density);
    }

    /** A scrolling column with room kept for the round edge, set as the content view. */
    static LinearLayout screen(Activity a, ScrollView[] scroll) {
        int w = a.getResources().getDisplayMetrics().widthPixels;
        LinearLayout col = new LinearLayout(a);
        col.setOrientation(LinearLayout.VERTICAL);
        col.setPadding(w / 8, w / 7, w / 8, w / 5);
        ScrollView s = new ScrollView(a);
        s.setFocusable(true); // rotary input scrolls the focused view
        s.setFocusableInTouchMode(true);
        s.setDescendantFocusability(ScrollView.FOCUS_BEFORE_DESCENDANTS); // no keyboard until asked
        s.addView(col);
        a.setContentView(s);
        if (scroll != null) scroll[0] = s;
        return col;
    }

    static TextView text(Activity a, CharSequence s, float sp, int color) {
        TextView t = new TextView(a);
        t.setText(s);
        t.setTextSize(sp);
        t.setTextColor(color);
        return t;
    }

    static TextView title(Activity a, CharSequence s) {
        TextView t = text(a, s, 15, 0xFFFFFFFF);
        t.setTypeface(Typeface.DEFAULT_BOLD);
        t.setGravity(Gravity.CENTER);
        t.setSingleLine();
        t.setEllipsize(TextUtils.TruncateAt.END);
        t.setPadding(0, 0, 0, dp(a, 6));
        return t;
    }

    static GradientDrawable round(int color, float radius) {
        GradientDrawable d = new GradientDrawable();
        d.setColor(color);
        d.setCornerRadius(radius);
        return d;
    }

    static void clickable(View v, int color, float radius, View.OnClickListener l) {
        v.setBackground(new RippleDrawable(ColorStateList.valueOf(0x40FFFFFF), round(color, radius), null));
        v.setOnClickListener(l);
    }

    static TextView button(Activity a, String label, int color, View.OnClickListener l) {
        TextView b = text(a, label, 14, 0xFFFFFFFF);
        b.setGravity(Gravity.CENTER);
        int p = dp(a, 10);
        b.setPadding(p, p, p, p);
        clickable(b, color, dp(a, 24), l);
        LinearLayout.LayoutParams lp = new LinearLayout.LayoutParams(-1, -2);
        lp.topMargin = dp(a, 8);
        b.setLayoutParams(lp);
        return b;
    }
}

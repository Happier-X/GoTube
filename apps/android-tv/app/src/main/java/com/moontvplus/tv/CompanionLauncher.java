package com.moontvplus.tv;

import android.app.Activity;
import android.content.Intent;
import android.os.Bundle;
import android.view.KeyEvent;
import android.widget.Toast;

/** Physical remote only. Keep a short menu press for the web player's own menu. */
public abstract class CompanionLauncher extends Activity {
    private boolean menuHeld;

    @Override protected void onCreate(Bundle saved) {
        super.onCreate(saved);
        if (saved == null) {
            Toast.makeText(this, "长按菜单键或按蓝色键打开客厅伴侣", Toast.LENGTH_LONG).show();
        }
    }

    @Override public boolean dispatchKeyEvent(KeyEvent event) {
        int key = event.getKeyCode();
        boolean direct = key == KeyEvent.KEYCODE_PROG_BLUE || key == KeyEvent.KEYCODE_F9;
        if (key != KeyEvent.KEYCODE_MENU && !direct) return super.dispatchKeyEvent(event);
        if (event.getAction() == KeyEvent.ACTION_DOWN) {
            if (event.getRepeatCount() == 0) menuHeld = false;
            if (!menuHeld && (direct || event.isLongPress())) {
                menuHeld = true;
                startActivity(new Intent(this, CompanionActivity.class));
            }
        } else if (event.getAction() == KeyEvent.ACTION_UP && !event.isCanceled() && !menuHeld && !direct) {
            super.dispatchKeyEvent(KeyEvent.changeAction(event, KeyEvent.ACTION_DOWN));
            return super.dispatchKeyEvent(event);
        }
        return true;
    }
}

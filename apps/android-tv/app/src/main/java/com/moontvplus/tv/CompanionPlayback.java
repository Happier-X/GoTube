package com.moontvplus.tv;

import org.json.JSONArray;
import org.json.JSONObject;

/** Decisions shared by the remote controls, automatic advance and resume UI. */
final class CompanionPlayback {
    static int adjacent(JSONArray list, int index, int direction) {
        JSONObject from = list.optJSONObject(index);
        JSONObject to = list.optJSONObject(index + direction);
        if (from == null || to == null || Math.abs(direction) != 1
                || from.optInt("route") <= 0 || from.optInt("route") != to.optInt("route")
                || !from.optString("flag").equals(to.optString("flag"))
                || from.optInt("number") + direction != to.optInt("number")) return -1;
        return index + direction;
    }

    static int resumeIndex(JSONArray list, JSONObject detail, JSONObject history) {
        int found = -1;
        for (int i = 0; i < list.length(); i++) {
            JSONObject row = list.optJSONObject(i);
            if (row == null) continue;
            if (detail.has("resumeID")) {
                if (!detail.optString("resumeID").isEmpty()
                        && detail.optString("resumeID").equals(row.optString("id"))) return i;
            } else if (history != null && row.optString("name").equals(history.optString("episode"))
                    && history.optString("flag", row.optString("flag")).equals(row.optString("flag"))) {
                if (found != -1) return -1;
                found = i;
            }
        }
        return found;
    }

    static int startSeconds(int resume, int intro, int duration) {
        if (resume > 0) return resume < duration ? resume : 0;
        return intro > 0 && intro <= 600 && duration > intro + 15 ? intro : 0;
    }

    static boolean reachedOutro(int position, int duration, int outro) {
        return outro > 0 && outro <= 600 && duration > (outro + 30) * 1000
                && position >= duration - outro * 1000;
    }
}

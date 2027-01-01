package com.moontvplus.tv;

import org.json.JSONArray;
import org.json.JSONObject;

import java.util.ArrayDeque;
import java.util.HashSet;
import java.util.List;
import java.util.Locale;

/** Decisions shared by the remote controls, automatic advance and resume UI. */
final class CompanionPlayback {
    // MyDouyin tvPickSubtitle: prefer Chinese, keep the source order on ties.
    static int preferredSubtitle(List<JSONObject> tracks) {
        for (int i = 0; i < tracks.size(); i++) {
            JSONObject row = tracks.get(i);
            String text = (row.optString("lang") + " " + row.optString("name")).toLowerCase(Locale.ROOT);
            for (String hint : new String[]{"zh", "chi", "chs", "cht", "中", "简", "繁"})
                if (text.contains(hint)) return i;
        }
        return tracks.isEmpty() ? -1 : 0;
    }

    // Mirrors drama_autoline.go pictureWatch. Buffering and audio-only
    // playback do not consume the first-picture window.
    static final class PictureWatch {
        private long since = -1;
        private boolean done;

        private boolean frame;
        void rendered() { frame = done = true; }
        boolean hasFrame() { return frame; }

        boolean stalled(long now, boolean playingVideo) {
            if (done) return false;
            if (!playingVideo) since = -1;
            else if (since < 0) since = now;
            else if (now - since >= 5000) {
                done = true;
                return true;
            }
            return false;
        }
    }

    static int matchedIndex(JSONObject data, JSONArray visited) {
        JSONObject item = data.optJSONObject("item");
        JSONArray rows = data.optJSONArray("episodes");
        String id = data.optString("matchID");
        if (item == null || rows == null || id.isEmpty() || item.optString("site").isEmpty()
                || item.optString("id").isEmpty()) return -1;
        for (int i = 0; i < visited.length(); i++)
            if (item.optString("site").equals(visited.optString(i))) return -1;
        int match = -1;
        for (int i = 0; i < rows.length(); i++) {
            JSONObject row = rows.optJSONObject(i);
            if (row == null || !id.equals(row.optString("id"))) continue;
            if (match >= 0) return -1;
            match = i;
        }
        return match;
    }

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

    // The companion matched these IDs against the full route lists. Freeze
    // the original queue so a fallback cannot send us back to the first line.
    static ArrayDeque<Integer> alternates(JSONArray list, int index) {
        ArrayDeque<Integer> out = new ArrayDeque<>();
        JSONObject from = list.optJSONObject(index);
        if (from == null || from.optInt("route") <= 0) return out;
        JSONArray ids = from.optJSONArray("alternates");
        HashSet<Integer> routes = new HashSet<>();
        routes.add(from.optInt("route"));
        for (int i = 0; ids != null && i < Math.min(8, ids.length()); i++) {
            String id = ids.optString(i);
            if (id.isEmpty() || id.equals(from.optString("id"))) continue;
            for (int j = 0; j < list.length(); j++) {
                JSONObject row = list.optJSONObject(j);
                if (row != null && id.equals(row.optString("id")) && row.optInt("route") > 0
                        && routes.add(row.optInt("route"))) {
                    out.add(j);
                    break;
                }
            }
        }
        return out;
    }

    static boolean finished(JSONObject progress) {
        if (progress == null) return false;
        int duration = progress.optInt("duration"), position = progress.optInt("position");
        return progress.optBoolean("finished") || (duration > 0 && position > 0 && position >= duration - 1);
    }

    static int resumeSeconds(JSONObject progress) {
        if (progress == null || finished(progress)) return 0;
        int position = progress.optInt("position"), duration = progress.optInt("duration");
        return position > 0 && (duration == 0 || position < duration - 15) ? position : 0;
    }

    static int startSeconds(int resume, int intro, int duration) {
        if (resume > 0 && resume <= 604800) return duration <= 0 || resume < duration ? resume : 0;
        return intro > 0 && intro <= 600 && duration > intro + 15 ? intro : 0;
    }

    static boolean reachedOutro(int position, int duration, int outro) {
        return outro > 0 && outro <= 600 && duration > (outro + 30) * 1000
                && position >= duration - outro * 1000;
    }
}

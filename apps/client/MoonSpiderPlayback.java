package dev.mygo;

import java.util.function.Function;
import java.util.function.Supplier;

/** A fresh isolated JAR cannot see instance fields set by an earlier detail call.
 * Rebuild them once on an empty reply, under the same time and network budgets. */
final class MoonSpiderPlayback {
    static String resolve(String id, Supplier<String> play, Function<String,String> detail) {
        String first = play.get();
        if (id == null || id.isEmpty() || id.length() > 2048 || !empty(first)) return first;
        if (empty(detail.apply(id))) return first;
        return play.get();
    }

    private static boolean empty(String reply) {
        if (reply == null) return true;
        String text = reply.trim();
        return text.isEmpty() || text.equals("{}") || text.equals("null");
    }
}

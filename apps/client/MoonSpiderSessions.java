package dev.mygo;

import java.util.LinkedHashMap;
import java.util.Map;
import java.util.concurrent.*;
import java.util.function.Supplier;

// Busy providers cannot be evicted or shared. Only idle bindings count
// towards the retention limit. Worker counts bound the active set.
final class MoonSpiderSessions<T extends AutoCloseable> {
    private final Map<String,T> entries = new LinkedHashMap<>();
    private final Map<String,ScheduledFuture<?>> idle = new LinkedHashMap<>();
    private final ScheduledThreadPoolExecutor timer;
    private final int limit;
    private final long lifetime;

    MoonSpiderSessions(int limit, long lifetime, ScheduledThreadPoolExecutor timer) {
        this.limit = limit;
        this.lifetime = lifetime;
        this.timer = timer;
        timer.setRemoveOnCancelPolicy(true);
    }

    synchronized T acquire(String key, long millis, Supplier<T> create)
            throws TimeoutException, InterruptedException {
        long deadline = System.nanoTime() + TimeUnit.MILLISECONDS.toNanos(millis);
        while (entries.containsKey(key)) {
            ScheduledFuture<?> expiry = idle.remove(key);
            if (expiry != null) {
                expiry.cancel(false);
                return entries.get(key);
            }
            long remaining = deadline - System.nanoTime();
            if (remaining <= 0) throw new TimeoutException();
            TimeUnit.NANOSECONDS.timedWait(this, remaining);
        }
        T value = create.get();
        entries.put(key, value);
        return value;
    }

    // Transfer exclusive ownership to playback. A subsequent call starts fresh.
    synchronized void detach(String key, T value) {
        if (entries.get(key) != value || idle.containsKey(key)) throw new IllegalStateException();
        entries.remove(key);
        notifyAll();
    }

    synchronized void release(String key, T value, boolean keep) {
        if (entries.get(key) != value || idle.containsKey(key)) return;
        if (keep && limit > 0) {
            while (idle.size() >= limit) discard(idle.keySet().iterator().next());
            // A cancelled task may already be waiting for the monitor.
            class Expiry implements Runnable {
                ScheduledFuture<?> ticket;
                public void run() {
                    synchronized (MoonSpiderSessions.this) {
                        if (idle.get(key) == ticket) discard(key);
                    }
                }
                void schedule() {
                    ticket = timer.schedule(this, lifetime, TimeUnit.MILLISECONDS);
                    idle.put(key, ticket);
                }
            }
            new Expiry().schedule();
        } else discard(key);
        notifyAll();
    }

    private void discard(String key) {
        ScheduledFuture<?> expiry = idle.remove(key);
        if (expiry != null) expiry.cancel(false);
        try { entries.remove(key).close(); } catch (Exception ignored) { }
    }
}

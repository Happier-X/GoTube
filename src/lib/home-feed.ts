const inFlight = new Map<string, Promise<unknown[]>>();
const FRESH_FOR = 60 * 60 * 1000;

export async function loadHomeFeed<T>(
  key: string,
  fetchList: () => Promise<T[]>,
  publish: (items: T[]) => void
): Promise<void> {
  try {
    const entry = JSON.parse(localStorage.getItem(key) || 'null');
    if (Array.isArray(entry?.data) && entry.data.length) {
      publish(entry.data);
      if (Date.now() - entry.timestamp < FRESH_FOR) return;
    }
  } catch {
    // Storage may be unavailable or contain an older cache format.
  }

  let request = inFlight.get(key);
  if (!request) {
    request = fetchList()
      .then((data) => {
        if (!Array.isArray(data) || !data.length) return [];
        try {
          localStorage.setItem(
            key,
            JSON.stringify({ data, timestamp: Date.now() })
          );
        } catch {
          // Rendering does not depend on storage quota.
        }
        return data;
      })
      .finally(() => inFlight.delete(key));
    inFlight.set(key, request);
  }
  const items = await request;
  if (items.length) publish(items as T[]);
}

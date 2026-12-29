// Server-only. Never send an endpoint or its query to the mobile client.
export function serverPluginKeys() {
  const keys = new Set<string>();
  try {
    const map = JSON.parse(process.env.TVBOX_RUNTIMES || '{}');
    for (const key of Object.keys(map)) {
      if (/^tb_(jar|drpy|js)_[a-f0-9]{20}$/.test(key) && endpoint(map[key]))
        keys.add(key);
    }
  } catch {
    // Malformed bindings do not disable a working phone integration.
  }
  return keys;
}

function endpoint(raw: unknown) {
  if (typeof raw !== 'string') return '';
  try {
    const u = new URL(raw);
    return /^https?:$/.test(u.protocol) && !u.username && !u.password
      ? u.href
      : '';
  } catch {
    return '';
  }
}

export function runtimeEndpoint(key: string) {
  try {
    const map = JSON.parse(process.env.TVBOX_RUNTIMES || '{}');
    return Object.prototype.hasOwnProperty.call(map, key)
      ? endpoint(map[key])
      : '';
  } catch {
    return '';
  }
}

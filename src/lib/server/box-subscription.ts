import type { AdminConfig } from '@/lib/admin.types';
import { getConfig, setCachedConfig } from '@/lib/config';
import { db } from '@/lib/db';
import { localBox, pastedBox } from '@/lib/tvbox';
import { loadBox, mergeBox } from './box-config';

export async function saveBoxConfig(cfg: AdminConfig) {
  const prev = await getConfig();
  const changed =
    prev.SourceConfig.length !== cfg.SourceConfig.length ||
    cfg.SourceConfig.some((source, index) => {
      const prior = prev.SourceConfig[index];
      return (
        prior.key !== source.key ||
        prior.api !== source.api ||
        prior.name !== source.name ||
        prior.disabled !== source.disabled ||
        prior.tvboxKey !== source.tvboxKey
      );
    });
  await db.saveAdminConfig(cfg);
  await setCachedConfig(cfg);
  if (changed) {
    try {
      await db.deleteGlobalValue('duanju');
    } catch {
      /* Discovery also checks cached URLs against the active list. */
    }
  }
}

export async function refreshBox(url: string, scheduled = false) {
  if (url === localBox || pastedBox(url)) return;
  const saved = (await getConfig()).TVBoxSubscriptions?.find(
    (s) => s.url === url
  );
  if (!saved || (scheduled && !saved.auto)) return;
  const preview = await loadBox(url, saved.ua).catch(() => null);
  const cfg = await getConfig();
  const sub = cfg.TVBoxSubscriptions?.find((s) => s.url === url);
  if (!sub || sub.ua !== saved.ua || (scheduled && !sub.auto)) return;
  let next;
  try {
    if (!preview) throw new Error();
    next = mergeBox(cfg, url, preview, sub.keys, sub.auto, true);
  } catch {
    const problem = '更新失败，已保留原有源';
    await saveBoxConfig({
      ...cfg,
      TVBoxSubscriptions: cfg.TVBoxSubscriptions?.map((s) =>
        s === sub ? { ...s, checked: new Date().toISOString(), problem } : s
      ),
    });
    throw new Error(problem);
  }
  await saveBoxConfig(next);
}

export async function refreshBoxSubscriptions() {
  const cfg = await getConfig();
  const due = (cfg.TVBoxSubscriptions || []).filter(
    (s) =>
      s.url !== localBox &&
      s.auto &&
      Date.now() - Date.parse(s.checked) >= 6 * 3600000
  );
  for (const sub of due
    .sort((a, b) => Date.parse(a.checked) - Date.parse(b.checked))
    .slice(0, 3)) {
    await refreshBox(sub.url, true).catch(() => undefined);
  }
}

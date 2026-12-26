import { useState } from 'react';

import {
  BoxPreview,
  BoxRow,
  BoxSubscription,
  boxNames,
  localBox,
  PhoneApproval,
} from '@/lib/tvbox';
import { checkPhoneJar } from '@/lib/tvbox-jar';

type Preview = BoxPreview & { version: string };
const button =
  'rounded-lg border border-white/15 px-3 py-2 text-sm text-zinc-100 hover:bg-white/10 disabled:opacity-40';

export default function TVBoxPanel({
  subs = [],
  refresh,
  hasLegacy = false,
  onBusy,
}: {
  subs?: BoxSubscription[];
  refresh: () => Promise<void>;
  hasLegacy?: boolean;
  onBusy?: (busy: boolean) => void;
}) {
  const [url, setUrl] = useState('');
  const local = url === localBox;
  const [path, setPath] = useState<string[]>([]);
  const [preview, setPreview] = useState<Preview>();
  const [selected, setSelected] = useState<string[]>([]);
  const [checks, setChecks] = useState<Record<string, string>>({});
  const [auto, setAuto] = useState(true);
  const [busy, setLocalBusy] = useState(false);
  function setBusy(value: boolean) {
    setLocalBusy(value);
    onBusy?.(value);
  }
  const [message, setMessage] = useState('');
  const [error, setError] = useState('');
  const [filter, setFilter] = useState('');
  const [pins, setPins] = useState<Record<string, PhoneApproval>>({});
  const phoneJars = Array.from(
    new Set(preview?.rows.flatMap((r) => (r.phone ? [r.phone.jar] : [])))
  );
  const enabled = (row: BoxRow) =>
    !row.reason ||
    !!(row.phone && /^[a-f0-9]{64}$/.test(pins[row.phone.jar]?.sha256));
  const checkable = selected.filter((k) =>
    preview?.rows.some((r) => r.key === k && !r.reason)
  );
  const canImport =
    selected.length > 0 &&
    selected.every((k) => preview?.rows.some((r) => r.key === k && enabled(r)));
  const rows =
    preview?.rows.filter((row) =>
      (row.name + ' ' + boxNames[row.kind])
        .toLowerCase()
        .includes(filter.trim().toLowerCase())
    ) || [];
  const usable = rows.filter(enabled).map((r) => r.key);
  const all =
    usable.length > 0 && usable.every((key) => selected.includes(key));
  function reset() {
    setPins({});
    setChecks({});
    setPreview(undefined);
    setSelected([]);
    setFilter('');
    setPath([]);
  }
  async function request(
    action: string,
    target = url,
    nextAuto = auto,
    trail: string[] = []
  ) {
    if (busy) return;
    setBusy(true);
    setError('');
    setMessage('');
    try {
      if (action === 'check') {
        for (let i = 0; i < checkable.length; i += 6) {
          setMessage('检测中 ' + i + ' / ' + checkable.length);
          const res = await fetch('/api/admin/tvbox', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({
              action,
              url: target,
              keys: checkable.slice(i, i + 6),
              version: preview?.version,
            }),
          });
          const data = await res.json();
          if (!res.ok) throw new Error(data.error || '检测失败');
          setChecks((old) => ({ ...old, ...data.checks }));
        }
        setMessage(
          '已检测 ' + checkable.length + ' 个接口，手机插件需在 App 内试播'
        );
        return;
      }
      const response = await fetch('/api/admin/tvbox', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          action,
          url: target,
          auto: nextAuto,
          keys: selected,
          pins:
            action === 'import'
              ? Object.fromEntries(
                  Object.entries(pins).map(([jar, pin]) => [
                    jar,
                    { ...pin, hosts: pin.hosts.filter(Boolean) },
                  ])
                )
              : undefined,
          version: preview?.version,
        }),
      });
      const result = await response.json();
      if (!response.ok) throw new Error(result.error || '请求失败');
      if (action === 'preview') {
        const saved = subs.find((s) => s.url === new URL(target).href);
        setAuto(target !== localBox && (saved?.auto ?? true));
        setUrl(target);
        setChecks({});
        setPreview(result);
        const restored: Record<string, PhoneApproval> = {};
        const active = new Set<string>();
        for (const row of result.rows as BoxRow[]) {
          const prior = saved?.android?.[row.key];
          if (
            !row.phone ||
            !prior ||
            row.phone.jar !== prior.jar ||
            row.phone.ext !== prior.ext ||
            row.phone.siteKey !== prior.siteKey ||
            row.phone.spider !== prior.spider
          )
            continue;
          const { sha256, hosts, jar } = prior;
          const existing = restored[jar];
          if (
            existing &&
            (existing.sha256 !== sha256 ||
              existing.hosts.join(',') !== hosts.join(','))
          )
            continue;
          restored[jar] = { sha256, hosts };
          active.add(row.key);
        }
        setPins(restored);
        setPath(trail);
        setFilter('');
        setSelected(
          result.rows
            .filter(
              (r: BoxPreview['rows'][number]) =>
                (!r.reason || active.has(r.key)) &&
                saved?.keys.includes(r.reuse?.key ?? r.key)
            )
            .map((r: BoxPreview['rows'][number]) => r.key)
        );
      } else {
        setMessage(
          target === localBox && action === 'remove'
            ? '已撤销本地迁移，原片源和启停设置已保留'
            : target === localBox && action === 'import'
            ? '已将所选片源纳入本地 TVBox 列表'
            : action === 'import'
            ? '已同步 ' + selected.length + ' 个源'
            : action === 'remove'
            ? '已取消订阅，手机插件授权已撤销，其他已导入的源仍保留'
            : '订阅已更新'
        );
        reset();
        setUrl('');
        await refresh();
      }
    } catch (err) {
      setMessage('');
      setError(err instanceof Error ? err.message : '操作失败');
      if (action === 'refresh') await refresh();
    } finally {
      setBusy(false);
    }
  }
  return (
    <section className='mb-5 rounded-xl border border-white/10 bg-white/[0.025] p-4 text-zinc-100'>
      <h3 className='font-semibold'>添加 TVBox 源</h3>
      <p className='mt-2 text-sm text-zinc-400'>
        粘贴单仓、多仓或直播列表地址，预览后勾选要导入的源。
      </p>
      <fieldset disabled={busy} className='mt-4 min-w-0 space-y-4 text-sm'>
        <form
          className='flex flex-col gap-2 sm:flex-row'
          onSubmit={(e) => {
            e.preventDefault();
            void request('preview');
          }}
        >
          <input
            type='url'
            required
            aria-label='TVBox 订阅地址'
            placeholder='输入 TVBox 订阅地址'
            autoComplete='off'
            value={local ? '' : url}
            onChange={(e) => {
              reset();
              setUrl(e.target.value);
              setMessage('');
              setError('');
            }}
            className='min-w-0 flex-1 rounded-lg border border-white/15 bg-black/20 px-3 py-2'
          />
          <button
            type='submit'
            className='rounded-lg bg-red-600 px-4 py-2 font-medium text-white hover:bg-red-500 disabled:opacity-40'
          >
            预览订阅
          </button>
          {hasLegacy && (
            <button
              type='button'
              className={button}
              onClick={() => void request('preview', localBox, false)}
            >
              迁移旧源
            </button>
          )}
        </form>
        {busy && <p role='status'>正在处理…</p>}
        {error && (
          <p role='alert' className='text-red-400'>
            {error}
          </p>
        )}
        {message && <p role='status'>{message}</p>}
        {path.length > 0 && (
          <button
            type='button'
            className={button}
            onClick={() =>
              request('preview', path[path.length - 1], true, path.slice(0, -1))
            }
          >
            返回上级仓库
          </button>
        )}
        {!!preview?.folders.length && (
          <div className='flex max-h-52 flex-wrap gap-2 overflow-auto'>
            {preview.folders.map((folder) => (
              <button
                key={folder.url}
                type='button'
                className={button}
                disabled={path.includes(folder.url)}
                onClick={() =>
                  request('preview', folder.url, true, [...path, url])
                }
              >
                {folder.name} ›
              </button>
            ))}
          </div>
        )}
        {!!preview?.rows.length && (
          <>
            {local && (
              <div className='space-y-1 rounded-lg bg-white/5 p-3'>
                <h4 className='font-semibold'>迁移到本地 TVBox 列表</h4>
                <p className='text-xs leading-5 text-zinc-400'>
                  勾选要迁移的点播和直播源。保留原标识、观看记录、用户权限和启停状态。列表仅保存在本站，不定时拉取外部配置。
                </p>
              </div>
            )}
            {phoneJars.length > 0 && (
              <div className='space-y-3 rounded-lg border border-white/10 p-3'>
                <h4 className='font-semibold'>Android 本地爬虫</h4>
                <p className='text-xs text-zinc-400'>
                  选择已审核的插件文件，或填写 SHA-256，再勾选要导入的源。同一个
                  JAR 只需确认一次。
                  插件地址和初始化参数会发送给有权限的用户，请勿包含密钥或个人登录信息。
                  网页不运行这些插件，手机需开启「TVBox 本地爬虫」。
                </p>
                {phoneJars.map((jar) => {
                  const pin = pins[jar] ?? { sha256: '', hosts: [] };
                  const patch = (value: Partial<PhoneApproval>) =>
                    setPins((old) => ({
                      ...old,
                      [jar]: { ...(old[jar] || pin), ...value },
                    }));
                  return (
                    <div key={jar} className='space-y-2'>
                      <p className='break-all text-xs'>{jar}</p>
                      <label className='block text-xs text-zinc-300'>
                        选择本地 JAR 计算指纹（不上传，最大 8 MiB）
                        <input
                          type='file'
                          className='mt-2 block w-full'
                          onChange={async (e) => {
                            const file = e.currentTarget.files?.[0];
                            e.currentTarget.value = '';
                            if (!file) return;
                            setBusy(true);
                            setError('');
                            patch({ sha256: '' });
                            try {
                              if (file.size > 8 * 1024 * 1024)
                                throw new Error('插件超过 8 MiB');
                              const bytes = await file.arrayBuffer();
                              checkPhoneJar(bytes);
                              const digest = await crypto.subtle.digest(
                                'SHA-256',
                                bytes
                              );
                              patch({
                                sha256: Array.from(
                                  new Uint8Array(digest),
                                  (x) => x.toString(16).padStart(2, '0')
                                ).join(''),
                              });
                            } catch (err) {
                              setError(
                                err instanceof Error
                                  ? err.message
                                  : '指纹计算失败'
                              );
                            } finally {
                              setBusy(false);
                            }
                          }}
                        />
                      </label>
                      <input
                        aria-label={'插件 SHA-256 ' + jar}
                        placeholder='已审核 JAR 的 SHA-256（64 位）'
                        autoComplete='off'
                        className='w-full rounded-lg bg-black/20 px-3 py-2'
                        value={pin.sha256}
                        onChange={(e) =>
                          patch({ sha256: e.target.value.trim().toLowerCase() })
                        }
                      />
                      <input
                        aria-label={'允许访问的域名 ' + jar}
                        placeholder='允许 HTTPS GET 的域名，逗号分隔，留空禁用联网'
                        className='w-full rounded-lg bg-black/20 px-3 py-2'
                        value={pin.hosts.join(',')}
                        onChange={(e) =>
                          patch({
                            hosts: e.target.value
                              .toLowerCase()
                              .replace(/\s/g, '')
                              .split(/[,，]/),
                          })
                        }
                      />
                      <p className='text-xs text-zinc-400'>
                        只允许插件通过标准 HTTPS GET
                        读取指定域名。未填写时禁用插件联网。视频播放和封面加载使用
                        App 自身的网络连接。
                      </p>
                    </div>
                  );
                })}
              </div>
            )}
            <div className='flex flex-wrap items-center gap-3'>
              <input
                value={filter}
                onChange={(e) => setFilter(e.target.value)}
                placeholder='筛选名称或类型'
                aria-label='筛选订阅源'
                className='min-w-0 flex-1 rounded-lg bg-black/20 px-3 py-2'
              />
              <button
                type='button'
                className={button}
                disabled={!usable.length}
                onClick={() =>
                  setSelected(
                    all
                      ? selected.filter((k) => !usable.includes(k))
                      : Array.from(new Set([...selected, ...usable]))
                  )
                }
              >
                {all ? '取消全选' : '全选可导入项'}
              </button>
            </div>
            <div className='max-h-72 divide-y divide-white/5 overflow-y-auto'>
              {rows.map((row) => (
                <div key={row.key} className='py-2'>
                  <label className='flex items-center gap-3'>
                    <input
                      className='accent-red-600'
                      type='checkbox'
                      checked={selected.includes(row.key)}
                      disabled={!enabled(row) && !selected.includes(row.key)}
                      onChange={(e) =>
                        setSelected(
                          e.target.checked
                            ? [...selected, row.key]
                            : selected.filter((k) => k !== row.key)
                        )
                      }
                    />
                    <span className='min-w-0 flex-1 break-all'>{row.name}</span>
                    <span className='text-xs text-zinc-400'>
                      {boxNames[row.kind]}
                    </span>
                  </label>
                  <div className='ml-6 break-all text-xs text-zinc-400'>
                    {row.rule
                      ? row.rule + ' · ' + row.key
                      : local
                      ? row.reuse?.key
                      : row.url}
                  </div>
                  {row.reuse && (
                    <p className='ml-6 break-all text-xs text-zinc-300'>
                      {local
                        ? '沿用原标识'
                        : '关联旧源「' +
                          row.reuse.name +
                          '」，沿用原标识 ' +
                          row.reuse.key}
                      {row.reuse.disabled && ' · 保持停用'}
                    </p>
                  )}
                  {checks[row.key] && (
                    <p className='ml-6 text-xs text-zinc-300'>
                      {checks[row.key]}
                    </p>
                  )}
                  {row.phone ? (
                    <p className='ml-6 break-all text-xs text-amber-300'>
                      {enabled(row)
                        ? '仅 Android 本地运行'
                        : '需在上方确认 Android 插件 SHA-256'}
                      {row.phone.ext && ' · 初始化参数 ' + row.phone.ext}
                    </p>
                  ) : (
                    row.reason && (
                      <p className='ml-6 text-xs text-amber-300'>
                        {row.reason}
                      </p>
                    )
                  )}
                </div>
              ))}
            </div>
            <div className='flex flex-wrap items-center justify-between gap-3'>
              {!local && (
                <label>
                  <input
                    type='checkbox'
                    className='mr-2 accent-red-600'
                    checked={auto}
                    onChange={(e) => setAuto(e.target.checked)}
                  />
                  定时更新
                </label>
              )}
              <button
                type='button'
                disabled={!checkable.length}
                className={button}
                onClick={() => request('check')}
              >
                检测所选
              </button>
              <button
                type='button'
                disabled={!canImport}
                className='rounded-lg bg-red-600 px-4 py-2 font-medium text-white disabled:opacity-40'
                onClick={() => request('import')}
              >
                {local ? '迁移所选' : '导入所选'} ({selected.length})
              </button>
            </div>
            <p className='text-xs text-zinc-400'>
              仅导入可信来源。重复导入会合并，取消勾选不会删除已有源。导入后可在下方片源列表中启用或停用。
            </p>
          </>
        )}
        {subs.length > 0 && (
          <h3 className='pt-3 font-semibold'>已添加的订阅（{subs.length}）</h3>
        )}
        {subs.map((sub) => (
          <div
            key={sub.url}
            className='flex flex-wrap items-center gap-2 border-t border-white/10 pt-3'
          >
            <div className='min-w-0 flex-1 basis-48'>
              <button
                type='button'
                className='break-all text-left hover:underline'
                onClick={() => request('preview', sub.url)}
              >
                {sub.url === localBox
                  ? '本地 TVBox 列表'
                  : sub.url.split('?')[0]}
              </button>
              <p className='text-xs text-zinc-400'>
                {sub.keys.length} 个源 ·{' '}
                {sub.android &&
                  '手机插件 ' + Object.keys(sub.android).length + ' 个 · '}
                {new Date(sub.checked).toLocaleString()}
              </p>
              {sub.problem && (
                <p className='text-xs text-amber-300'>{sub.problem}</p>
              )}
            </div>
            {sub.url !== localBox && (
              <>
                <label>
                  <input
                    type='checkbox'
                    className='mr-2 accent-red-600'
                    checked={sub.auto}
                    onChange={() => request('toggle', sub.url, !sub.auto)}
                  />
                  自动
                </label>
                <button
                  type='button'
                  className={button}
                  onClick={() => request('refresh', sub.url)}
                >
                  更新
                </button>
              </>
            )}
            <button
              type='button'
              className={button}
              onClick={() => {
                if (
                  window.confirm(
                    sub.url === localBox
                      ? '撤销整个本地列表的迁移？原片源会保留，这些源将暂停使用。'
                      : '取消订阅会撤销手机插件授权，并暂停仅属于此订阅的片源。确定取消吗？'
                  )
                )
                  void request('remove', sub.url);
              }}
            >
              {sub.url === localBox ? '撤销本地迁移' : '取消订阅'}
            </button>
          </div>
        ))}
      </fieldset>
    </section>
  );
}

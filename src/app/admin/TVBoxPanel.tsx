import { useEffect, useMemo, useRef, useState } from 'react';

import {
  BoxRow,
  BoxSubscription,
  boxNames,
  localBox,
  PhoneApproval,
} from '@/lib/tvbox';
import TVBoxPluginApproval from './TVBoxPluginApproval';

import {
  groupPlugins,
  Preview,
  readPreview,
  initialPin,
} from './tvbox-preview';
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
  const [progress, setProgress] = useState('');
  const [message, setMessage] = useState('');
  const [error, setError] = useState('');
  const [filter, setFilter] = useState('');
  const [revision, setRevision] = useState(0);
  const [pins, setPins] = useState<Record<string, PhoneApproval>>({});
  const skippedWhilePending = useRef(new Set<string>());
  const activePreview = useRef<AbortController>();
  useEffect(() => () => activePreview.current?.abort(), []);
  const plugins = useMemo(
    () => groupPlugins(preview?.rows || []),
    [preview?.rows]
  );
  const savedSub = preview
    ? subs.find((s) => s.url === new URL(url).href)
    : undefined;
  function selectPlugin(
    jar: string,
    group: BoxRow[],
    pin?: PhoneApproval,
    automatic = false
  ) {
    setPins((old) => {
      const next = { ...old };
      if (pin) next[jar] = pin;
      else delete next[jar];
      return next;
    });
    const keys = new Set(
      group
        .map((row) => row.key)
        .filter((key) => !automatic || !skippedWhilePending.current.has(key))
    );
    setSelected((old) =>
      pin
        ? Array.from(new Set([...old, ...Array.from(keys)]))
        : old.filter((key) => !keys.has(key))
    );
  }
  const enabled = (row: BoxRow) =>
    row.phone ? !!pins[row.phone.jar] : !row.reason;
  const selectedKeys = new Set(selected);
  const phonePins = Object.entries(pins).filter(([jar]) =>
    plugins.get(jar)?.some((row) => selectedKeys.has(row.key))
  );
  const allowedHosts = Array.from(
    new Set(phonePins.flatMap(([, pin]) => pin.hosts))
  );
  const checkable =
    preview?.rows
      .filter((row) => selectedKeys.has(row.key) && !row.reason && !row.phone)
      .map((row) => row.key) || [];
  const canImport =
    !!preview &&
    !preview.pending?.length &&
    selected.length > 0 &&
    preview.rows.filter((row) => selectedKeys.has(row.key) && enabled(row))
      .length === selected.length;
  const rows =
    preview?.rows.filter((row) =>
      (row.name + ' ' + boxNames[row.kind])
        .toLowerCase()
        .includes(filter.trim().toLowerCase())
    ) || [];
  const usable = rows.filter(enabled).map((r) => r.key);
  const all = usable.length > 0 && usable.every((key) => selectedKeys.has(key));
  function reset() {
    activePreview.current?.abort();
    skippedWhilePending.current.clear();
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
    trail: string[] = [],
    rowKey?: string
  ) {
    if (busy) return;
    const previewRequest =
      action === 'preview' ? new AbortController() : undefined;
    if (previewRequest) {
      activePreview.current?.abort();
      activePreview.current = previewRequest;
      setPreview((old) =>
        old?.pending?.length ? { ...old, pending: [] } : old
      );
    }
    setBusy(true);
    setProgress(
      action === 'preview' && target !== localBox
        ? '正在读取订阅…'
        : action === 'inspect'
        ? '正在识别手机插件…'
        : ''
    );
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
        headers: {
          'Content-Type': 'application/json',
          Accept: previewRequest ? 'application/x-ndjson' : 'application/json',
        },
        signal: previewRequest?.signal,
        body: JSON.stringify({
          action,
          url: target,
          auto: nextAuto,
          rowKey,
          keys: selected,
          pins: action === 'import' ? Object.fromEntries(phonePins) : undefined,
          version: preview?.version,
        }),
      });
      if (!response.ok)
        throw new Error((await response.json()).error || '请求失败');
      if (previewRequest) {
        const { snapshot, follow } = await readPreview(response);
        if (previewRequest.signal.aborted) return;
        const saved = subs.find((s) => s.url === new URL(target).href);
        skippedWhilePending.current.clear();
        const groups = groupPlugins(snapshot.rows);
        const restored: Record<string, PhoneApproval> = {};
        groups.forEach((group, jar) => {
          const pin = initialPin(group, snapshot.inspections?.[jar], saved);
          if (pin) restored[jar] = pin;
        });
        setRevision((value) => value + 1);
        setAuto(target !== localBox && (saved?.auto ?? true));
        setUrl(target);
        setChecks({});
        setPreview(snapshot);
        setPins(restored);
        setPath(trail);
        setFilter('');
        setSelected(
          snapshot.rows
            .filter(
              (r) =>
                (r.phone ? !!restored[r.phone.jar] : !r.reason) &&
                (saved
                  ? saved.keys.includes(r.reuse?.key ?? r.key)
                  : target !== localBox)
            )
            .map((r) => r.key)
        );
        void follow?.((jar, inspection) => {
          const group = groups.get(jar);
          if (!group || previewRequest.signal.aborted) return;
          setPreview((old) =>
            old
              ? {
                  ...old,
                  pending: old.pending?.filter((item) => item !== jar),
                  inspections: { ...old.inspections, [jar]: inspection },
                }
              : old
          );
          const pin = initialPin(group, inspection, saved);
          if (pin) selectPlugin(jar, group, pin, true);
        });
        return;
      }
      const result = await response.json();
      if (action === 'inspect') {
        plugins.forEach((group, jar) => {
          const pin = initialPin(group, result.inspections?.[jar], savedSub);
          if (pin) selectPlugin(jar, group, pin, true);
        });
        setPreview((old) =>
          old
            ? {
                ...old,
                inspections: { ...old.inspections, ...result.inspections },
              }
            : old
        );
        return;
      }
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
    } catch (err) {
      if (previewRequest?.signal.aborted) return;
      setMessage('');
      setError(err instanceof Error ? err.message : '操作失败');
      if (action === 'refresh') await refresh();
    } finally {
      setProgress('');
      setBusy(false);
    }
  }
  return (
    <section className='mb-5 rounded-xl border border-white/10 bg-white/[0.025] p-4 text-zinc-100'>
      <h3 className='font-semibold'>添加 TVBox 源</h3>
      <p className='mt-2 text-sm text-zinc-400'>
        粘贴 TVBox
        地址后自动预览。新订阅默认全选可用片源和建议域名，多仓请先选择仓库。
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
            onPaste={(event) => {
              const input = event.currentTarget;
              if (
                input.value &&
                (input.selectionStart !== 0 ||
                  input.selectionEnd !== input.value.length)
              )
                return;
              const target = event.clipboardData.getData('text/plain').trim();
              if (!/^https?:\/\/[^\s]+$/i.test(target)) return;
              try {
                new URL(target);
              } catch {
                return;
              }
              event.preventDefault();
              reset();
              setUrl(target);
              void request('preview', target);
            }}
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
        {busy && !message && (
          <p role='status'>{progress || '正在处理，请稍候…'}</p>
        )}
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
            {!!preview.pending?.length && (
              <p role='status' className='text-xs text-zinc-400'>
                还有 {preview.pending.length}{' '}
                个插件正在识别，完成后自动选中可用项。
              </p>
            )}
            {phonePins.length > 0 && (
              <div className='space-y-1 text-xs leading-5 text-amber-300'>
                <p>
                  确认导入后，已开启本地爬虫的 Android 设备可运行所选的{' '}
                  {phonePins.length} 个插件。
                </p>
                <p className='break-all'>
                  {' '}
                  {allowedHosts.length
                    ? '允许插件访问的域名（可在下方修改）' +
                      ' · ' +
                      allowedHosts.join('、')
                    : '未授权插件联网'}
                </p>
              </div>
            )}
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
                {local
                  ? '迁移所选'
                  : phonePins.length
                  ? '信任插件并导入'
                  : '导入所选'}{' '}
                ({selected.length})
              </button>
            </div>
            <p className='text-xs text-zinc-400'>
              仅导入可信来源。重复导入会合并，取消勾选不会删除已有源。导入后可在下方片源列表中启用或停用。
            </p>
            {plugins.size > 0 && (
              <div className='space-y-3'>
                <h4 className='font-semibold'>Android 本地爬虫</h4>
                <p className='text-xs leading-5 text-zinc-400'>
                  请核实插件来源，自动识别无法判断代码是否安全。手机需开启「片源直连」和「TVBox
                  本地爬虫」。
                </p>
                {Array.from(plugins, ([jar, group]) => (
                  <TVBoxPluginApproval
                    key={JSON.stringify([
                      revision,
                      jar,
                      preview.inspections?.[jar],
                    ])}
                    jar={jar}
                    rows={group}
                    pending={!!preview.pending?.includes(jar)}
                    inspection={preview.inspections?.[jar]}
                    approved={pins[jar]}
                    previous={group
                      .map((r) => savedSub?.android?.[r.key])
                      .find(Boolean)}
                    setBusy={setBusy}
                    onTrust={(pin) => selectPlugin(jar, group, pin)}
                    onHosts={(pin) =>
                      setPins((old) => ({ ...old, [jar]: pin }))
                    }
                    onInspect={() =>
                      void request('inspect', url, auto, [], group[0].key)
                    }
                  />
                ))}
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
                onClick={() => {
                  for (const row of rows) {
                    if (row.phone && preview.pending?.includes(row.phone.jar)) {
                      if (all) skippedWhilePending.current.add(row.key);
                      else skippedWhilePending.current.delete(row.key);
                    }
                  }
                  setSelected(
                    all
                      ? selected.filter((k) => !usable.includes(k))
                      : Array.from(new Set([...selected, ...usable]))
                  );
                }}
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
                      checked={selectedKeys.has(row.key)}
                      disabled={!enabled(row) && !selectedKeys.has(row.key)}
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
                  {!row.phone && (
                    <div className='ml-6 break-all text-xs text-zinc-400'>
                      {row.rule
                        ? row.rule + ' · ' + row.key
                        : local
                        ? row.reuse?.key
                        : row.url}
                    </div>
                  )}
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
                    <p className='ml-6 break-all text-xs text-zinc-400'>
                      {enabled(row)
                        ? '仅 Android 本地运行'
                        : '请先识别并选中插件'}{' '}
                      · {new URL(row.phone.jar).hostname}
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

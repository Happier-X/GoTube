import { useEffect, useMemo, useRef, useState } from 'react';

import {
  boxNames,
  BoxRow,
  BoxSubscription,
  localBox,
  pastedBox,
} from '@/lib/tvbox';

import {
  groupPlugins,
  initialPin,
  permitsRow,
  PluginSelection,
  Preview,
  readPreview,
} from './tvbox-preview';
import { prepareSubscription, QuickSubscription } from './tvbox-quick';
import TVBoxPluginApproval from './TVBoxPluginApproval';
const sourcePage = 40;
const pluginPage = 8;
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
  const [name, setName] = useState('');
  const [ua, setUA] = useState('');
  const [manual, setManual] = useState(false);
  const [confirmation, setConfirmation] = useState<QuickSubscription>();
  const local = url === localBox;
  const [path, setPath] = useState<string[]>([]);
  const [preview, setPreview] = useState<Preview>();
  const [selected, setSelected] = useState<string[]>([]);
  const [checks, setChecks] = useState<Record<string, string>>({});
  const [checking, setChecking] = useState<AbortController>();
  useEffect(() => () => checking?.abort(), [checking]);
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
  const [sourceLimit, setSourceLimit] = useState(sourcePage);
  const [pluginLimit, setPluginLimit] = useState(0);
  const [revision, setRevision] = useState(0);
  const [pins, setPins] = useState<Record<string, PluginSelection>>({});
  const skippedWhilePending = useRef(new Set<string>());
  const activePreview = useRef<AbortController>();
  useEffect(() => () => activePreview.current?.abort(), []);
  const plugins = useMemo(
    () => groupPlugins(preview?.rows || []),
    [preview?.rows]
  );
  const pending = useMemo(() => new Set(preview?.pending), [preview?.pending]);
  const compactPlugins = plugins.size > 3;
  const savedSub = preview
    ? subs.find((s) => s.url === new URL(url).href)
    : undefined;
  function selectPlugin(
    jar: string,
    group: BoxRow[],
    pin?: PluginSelection,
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
        .filter(
          (key) =>
            !automatic ||
            (permitsRow(pin, key) && !skippedWhilePending.current.has(key))
        )
    );
    setSelected((old) =>
      pin
        ? Array.from(new Set([...old, ...Array.from(keys)]))
        : old.filter((key) => !keys.has(key))
    );
  }
  const enabled = (row: BoxRow) =>
    row.phone ? permitsRow(pins[row.phone.jar], row.key) : !row.reason;
  const selectedKeys = new Set(selected);
  const selectableCount = preview?.rows.filter(enabled).length ?? 0;
  const pendingCount =
    preview?.rows.filter((r) => r.phone && pending.has(r.phone.jar)).length ??
    0;
  const unavailableCount =
    (preview?.rows.length ?? 0) - selectableCount - pendingCount;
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
    !pending.size &&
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
  function skipPending() {
    activePreview.current?.abort();
    setPreview((old) => {
      if (!old?.pending?.length) return old;
      const inspections = { ...old.inspections };
      for (const jar of old.pending)
        inspections[jar] = { error: '已跳过，可单独重新识别' };
      return { ...old, pending: [], inspections };
    });
  }
  function reset() {
    setConfirmation(undefined);
    activePreview.current?.abort();
    skippedWhilePending.current.clear();
    setPins({});
    setChecks({});
    setPreview(undefined);
    setSelected([]);
    setFilter('');
    setPath([]);
  }
  async function addSubscription() {
    if (busy) return;
    const controller = new AbortController();
    activePreview.current = controller;
    const { signal } = controller;
    setBusy(true);
    setError('');
    setMessage('');
    setProgress('正在查找可用片源…');
    try {
      const plan =
        confirmation ??
        (await prepareSubscription(url, subs, signal, {
          ...(name.trim() && { name: name.trim() }),
          ...(ua.trim() && { ua: ua.trim() }),
        }));
      if (!confirmation && Object.keys(plan.pins).length) {
        setConfirmation(plan);
        return;
      }
      const { skipped, guardCount, ...payload } = plan;
      setProgress('正在添加订阅…');
      const response = await fetch('/api/admin/tvbox', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        signal,
        body: JSON.stringify({ action: 'import', ...payload }),
      });
      if (!response.ok)
        throw new Error((await response.json()).error || '添加失败，请重试');
      if (signal.aborted) return;
      setMessage(
        '已添加 ' +
          plan.keys.length +
          ' 个片源' +
          (guardCount
            ? '，其中 ' + guardCount + ' 个 Guard 入口需在安卓设备上验证'
            : '') +
          (skipped
            ? '，另有 ' + skipped + ' 个未导入，可在手动设置中查看原因'
            : '')
      );
      setConfirmation(undefined);
      setUrl('');
      setName('');
      setUA('');
      await refresh();
    } catch (err) {
      if (signal.aborted) return;
      setConfirmation(undefined);
      setError(err instanceof Error ? err.message : '添加失败，请检查订阅地址');
    } finally {
      if (!signal.aborted) {
        setBusy(false);
        setProgress('');
      }
    }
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
    const batch = action === 'check' ? new AbortController() : undefined;
    let completed = 0;
    try {
      if (batch) {
        setChecking(batch);
        for (let i = 0; i < checkable.length; i += 6) {
          setMessage('检测中 ' + i + ' / ' + checkable.length);
          const res = await fetch('/api/admin/tvbox', {
            method: 'POST',
            signal: batch.signal,
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({
              action,
              url: target,
              keys: checkable.slice(i, i + 6),
              version: preview?.version,
            }),
          });
          const data = await res.json();
          if (batch.signal.aborted) throw new Error('已停止检测');
          if (!res.ok) throw new Error(data.error || '检测失败');
          setChecks((old) => ({ ...old, ...data.checks }));
          completed = Math.min(i + 6, checkable.length);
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
          pins:
            action === 'import'
              ? Object.fromEntries(
                  phonePins.map(([jar, { sha256, hosts }]) => [
                    jar,
                    { sha256, hosts },
                  ])
                )
              : undefined,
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
        const restored: Record<string, PluginSelection> = {};
        groups.forEach((group, jar) => {
          const pin = initialPin(group, snapshot.inspections?.[jar], saved);
          if (pin) restored[jar] = pin;
        });
        setSourceLimit(sourcePage);
        setPluginLimit(0);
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
                (r.phone
                  ? permitsRow(restored[r.phone.jar], r.key)
                  : !r.reason) &&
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
      if (batch?.signal.aborted) {
        setMessage('已停止检测，完成 ' + completed + ' / ' + checkable.length);
        return;
      }
      setMessage('');
      setError(err instanceof Error ? err.message : '操作失败');
      if (action === 'refresh') await refresh();
    } finally {
      if (batch) setChecking(undefined);
      setProgress('');
      setBusy(false);
    }
  }
  return (
    <section className='mb-5 rounded-xl border border-white/10 bg-white/[0.025] p-4 text-zinc-100'>
      <div className='flex items-center justify-between gap-2'>
        <h3 className='font-semibold'>{manual ? '手动导入' : '添加片源'}</h3>
        <button
          type='button'
          disabled={busy}
          className='text-sm text-zinc-400 hover:text-white'
          onClick={() => {
            reset();
            if (local) setUrl('');
            setError('');
            setMessage('');
            setManual(!manual);
          }}
        >
          {manual ? '返回一键添加' : '手动设置'}
        </button>
      </div>
      {manual && (
        <p className='mt-2 text-sm text-zinc-400'>
          预览后可自选片源、仓库和更新方式。
        </p>
      )}
      {checking && (
        <div className='mt-3 flex items-center justify-between gap-2 text-sm'>
          <span role='status'>{message}</span>
          <button
            type='button'
            className={button}
            onClick={() => checking.abort()}
          >
            停止检测
          </button>
        </div>
      )}
      <fieldset disabled={busy} className='mt-4 min-w-0 space-y-4 text-sm'>
        <form
          className='flex flex-col gap-2'
          onSubmit={(e) => {
            e.preventDefault();
            if (manual) void request('preview');
            else void addSubscription();
          }}
        >
          {!manual && (
            <input
              aria-label='订阅名称'
              placeholder='名称（可选）'
              maxLength={120}
              value={name}
              onChange={(e) => {
                setName(e.target.value);
                setConfirmation(undefined);
                setError('');
                setMessage('');
              }}
              className='min-w-0 rounded-lg border border-white/15 bg-black/20 px-3 py-2'
            />
          )}
          <div className='flex flex-col gap-2 sm:flex-row sm:items-start'>
            {!manual ? (
              <textarea
                required
                aria-label='TVBox 订阅地址'
                placeholder='粘贴订阅链接（http:// 或 https://），也可以粘贴整段配置'
                autoComplete='off'
                spellCheck={false}
                rows={2}
                value={url}
                onChange={(e) => {
                  reset();
                  setUrl(e.target.value);
                  setMessage('');
                  setError('');
                }}
                className='min-h-[42px] min-w-0 flex-1 resize-y rounded-lg border border-white/15 bg-black/20 px-3 py-2'
              />
            ) : (
              <input
                type='url'
                required
                aria-label='TVBox 订阅地址'
                placeholder='输入 TVBox 订阅地址'
                autoComplete='off'
                value={local ? '' : url}
                onPaste={(event) => {
                  if (!manual) return;
                  const input = event.currentTarget;
                  if (
                    input.value &&
                    (input.selectionStart !== 0 ||
                      input.selectionEnd !== input.value.length)
                  )
                    return;
                  const target = event.clipboardData
                    .getData('text/plain')
                    .trim();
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
            )}
            <button
              type='submit'
              className='rounded-lg bg-red-600 px-4 py-2 font-medium text-white hover:bg-red-500 disabled:opacity-40'
            >
              {manual
                ? '预览订阅'
                : busy
                ? '添加中…'
                : confirmation
                ? '信任并添加'
                : '添加订阅'}
            </button>
            {manual && hasLegacy && (
              <button
                type='button'
                className={button}
                onClick={() => void request('preview', localBox, false)}
              >
                迁移旧源
              </button>
            )}
          </div>
          {!manual && (
            <input
              aria-label='自定义 User-Agent'
              placeholder='自定义 User-Agent（可选，直播源需要时填写）'
              value={ua}
              maxLength={256}
              autoComplete='off'
              onChange={(e) => {
                setUA(e.target.value);
                setConfirmation(undefined);
                setError('');
                setMessage('');
              }}
              className='min-w-0 rounded-lg border border-white/15 bg-black/20 px-3 py-2'
            />
          )}
        </form>
        {confirmation && (
          <div className='space-y-2 rounded-lg bg-white/5 p-3 text-sm'>
            {subs.some((sub) => sub.url === confirmation.url) && (
              <p>
                将为已有订阅补充 {confirmation.keys.length}{' '}
                个未导入的手机片源，保留原有设置。
              </p>
            )}
            <p>
              此订阅包含手机插件。Android
              手机会按需自动运行这些插件，请仅添加信任的订阅。
            </p>
            {confirmation.guardCount > 0 && (
              <p className='text-amber-300'>
                包含 {confirmation.guardCount} 个 Guard
                入口。部分入口依赖原生库，可能无法在安卓隔离进程中启动。只添加普通片源请使用手动设置。
              </p>
            )}
            {Object.values(confirmation.pins).some((pin) => pin.devicePin) && (
              <p className='text-amber-300'>
                部分插件将由手机首次使用时下载并信任该版本，后续变更会被拦截。
              </p>
            )}
            <details className='text-xs text-zinc-400'>
              <summary className='cursor-pointer'>查看来源和联网范围</summary>
              <p className='mt-2 break-all'>
                {confirmation.url
                  ? new URL(confirmation.url).hostname
                  : '粘贴的配置'}
              </p>
              <p className='break-all'>
                插件来源：
                {Array.from(
                  new Set(
                    Object.keys(confirmation.pins).map(
                      (jar) => new URL(jar).hostname
                    )
                  )
                ).join('、')}
              </p>
              <p className='break-all'>
                {Array.from(
                  new Set(
                    Object.values(confirmation.pins).flatMap((pin) => pin.hosts)
                  )
                ).join('、') || '未授权插件联网'}
              </p>
            </details>
          </div>
        )}
        {busy && !message && (
          <p role='status'>{progress || '正在处理，请稍候…'}</p>
        )}
        {error && (
          <p role='alert' className='text-red-400'>
            {error}
          </p>
        )}
        {message && !checking && <p role='status'>{message}</p>}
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
            <div className='flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-zinc-400'>
              <span>共 {preview.rows.length} 个源</span>
              <span className='text-zinc-100'>已选 {selected.length} 个</span>
              {unavailableCount > 0 && (
                <span className='text-amber-300'>
                  未就绪 {unavailableCount} 个
                </span>
              )}
            </div>
            {pending.size > 0 && (
              <div className='flex flex-wrap items-center justify-between gap-2'>
                <span role='status' className='text-xs text-zinc-400'>
                  插件识别中 {plugins.size - pending.size} / {plugins.size}
                  ，还有 {pendingCount} 个源待确认
                </span>
                <button type='button' className={button} onClick={skipPending}>
                  跳过剩余插件
                </button>
              </div>
            )}
            {phonePins.length > 0 && (
              <div className='space-y-1 text-xs leading-5 text-amber-300'>
                <p>
                  确认导入后，Android 设备会按需运行所选的 {phonePins.length}{' '}
                  个插件。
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
              <details
                key={revision}
                className='space-y-3'
                open={!compactPlugins}
                onToggle={(e) => {
                  if (e.currentTarget.open)
                    setPluginLimit((old) => Math.max(old, pluginPage));
                }}
              >
                <summary className='cursor-pointer font-semibold'>
                  Android 本地爬虫 · {plugins.size} 个插件
                  <span className='ml-2 text-xs font-normal text-zinc-400'>
                    查看或调整授权
                  </span>
                </summary>
                <p className='text-xs leading-5 text-zinc-400'>
                  请核实插件来源和联网范围。自动识别无法判断代码是否安全，手机端无需设置。
                </p>
                {Array.from(plugins)
                  .slice(0, compactPlugins ? pluginLimit : plugins.size)
                  .map(([jar, group]) => (
                    <TVBoxPluginApproval
                      key={JSON.stringify([
                        revision,
                        jar,
                        preview.inspections?.[jar],
                      ])}
                      jar={jar}
                      rows={group}
                      pending={pending.has(jar)}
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
                {compactPlugins && pluginLimit < plugins.size && (
                  <button
                    type='button'
                    className={button}
                    onClick={() => setPluginLimit((n) => n + pluginPage)}
                  >
                    显示更多插件
                  </button>
                )}
              </details>
            )}
            <div className='flex flex-wrap items-center gap-3'>
              <input
                value={filter}
                onChange={(e) => {
                  setFilter(e.target.value);
                  setSourceLimit(sourcePage);
                }}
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
                    if (row.phone && pending.has(row.phone.jar)) {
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
              {!rows.length && (
                <p className='py-3 text-center text-zinc-400'>没有匹配的片源</p>
              )}
              {rows.slice(0, sourceLimit).map((row) => (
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
                      {pending.has(row.phone.jar)
                        ? '等待插件识别'
                        : enabled(row)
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
              {sourceLimit < rows.length && (
                <button
                  type='button'
                  className={button + ' w-full'}
                  onClick={() => setSourceLimit((n) => n + sourcePage)}
                >
                  显示更多片源（已显示 {sourceLimit} / {rows.length}）
                </button>
              )}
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
              {pastedBox(sub.url) ? (
                <p className='break-all'>{sub.name || '粘贴的配置'}</p>
              ) : (
                <button
                  type='button'
                  className='break-all text-left hover:underline'
                  onClick={() => {
                    setManual(true);
                    setConfirmation(undefined);
                    void request('preview', sub.url);
                  }}
                >
                  {sub.url === localBox
                    ? '本地 TVBox 列表'
                    : sub.name || sub.url.split('?')[0]}
                </button>
              )}
              <p className='text-xs text-zinc-400'>
                {sub.keys.length} 个源 ·{' '}
                {sub.android &&
                  '手机插件 ' + Object.keys(sub.android).length + ' 个 · '}
                {sub.android &&
                  Object.values(sub.android).some((pin) => pin.devicePin) &&
                  '含手机首次下载 · '}
                {new Date(sub.checked).toLocaleString()}
              </p>
              {sub.problem && (
                <p className='text-xs text-amber-300'>{sub.problem}</p>
              )}
            </div>
            {sub.url !== localBox && !pastedBox(sub.url) && (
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

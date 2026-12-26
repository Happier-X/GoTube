import { useState } from 'react';

import { BoxPreview, BoxSubscription, boxNames } from '@/lib/tvbox';

type Preview = BoxPreview & { version: string };
const button =
  'rounded-lg border border-white/15 px-3 py-2 text-sm text-zinc-100 hover:bg-white/10 disabled:opacity-40';

export default function TVBoxPanel({
  subs = [],
  refresh,
}: {
  subs?: BoxSubscription[];
  refresh: () => Promise<void>;
}) {
  const [url, setUrl] = useState('');
  const [path, setPath] = useState<string[]>([]);
  const [preview, setPreview] = useState<Preview>();
  const [selected, setSelected] = useState<string[]>([]);
  const [checks, setChecks] = useState<Record<string, string>>({});
  const [auto, setAuto] = useState(true);
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState('');
  const [error, setError] = useState('');
  const [filter, setFilter] = useState('');
  const rows =
    preview?.rows.filter((row) =>
      (row.name + ' ' + boxNames[row.kind])
        .toLowerCase()
        .includes(filter.trim().toLowerCase())
    ) || [];
  const usable = rows.filter((r) => !r.reason).map((r) => r.key);
  const all =
    usable.length > 0 && usable.every((key) => selected.includes(key));
  function reset() {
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
        for (let i = 0; i < selected.length; i += 6) {
          setMessage('检测中 ' + i + ' / ' + selected.length);
          const res = await fetch('/api/admin/tvbox', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({
              action,
              url: target,
              keys: selected.slice(i, i + 6),
              version: preview?.version,
            }),
          });
          const data = await res.json();
          if (!res.ok) throw new Error(data.error || '检测失败');
          setChecks((old) => ({ ...old, ...data.checks }));
        }
        setMessage(
          '已检测 ' + selected.length + ' 个接口，播放情况以实际试播为准'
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
          version: preview?.version,
        }),
      });
      const result = await response.json();
      if (!response.ok) throw new Error(result.error || '请求失败');
      if (action === 'preview') {
        const saved = subs.find((s) => s.url === new URL(target).href);
        setAuto(saved?.auto ?? true);
        setUrl(target);
        setChecks({});
        setPreview(result);
        setPath(trail);
        setFilter('');
        setSelected(
          result.rows
            .filter(
              (r: BoxPreview['rows'][number]) =>
                !r.reason && saved?.keys.includes(r.key)
            )
            .map((r: BoxPreview['rows'][number]) => r.key)
        );
      } else {
        setMessage(
          action === 'import'
            ? '已同步 ' + selected.length + ' 个源'
            : action === 'remove'
            ? '已取消订阅，已导入的源仍保留'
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
            value={url}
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
                      disabled={!!row.reason}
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
                    {row.rule ? row.rule + ' · ' + row.key : row.url}
                  </div>
                  {checks[row.key] && (
                    <p className='ml-6 text-xs text-zinc-300'>
                      {checks[row.key]}
                    </p>
                  )}
                  {row.reason && (
                    <p className='ml-6 text-xs text-amber-300'>{row.reason}</p>
                  )}
                </div>
              ))}
            </div>
            <div className='flex flex-wrap items-center justify-between gap-3'>
              <label>
                <input
                  type='checkbox'
                  className='mr-2 accent-red-600'
                  checked={auto}
                  onChange={(e) => setAuto(e.target.checked)}
                />
                定时更新
              </label>
              <button
                type='button'
                disabled={!selected.length}
                className={button}
                onClick={() => request('check')}
              >
                检测所选
              </button>
              <button
                type='button'
                disabled={!selected.length}
                className='rounded-lg bg-red-600 px-4 py-2 font-medium text-white disabled:opacity-40'
                onClick={() => request('import')}
              >
                导入所选 ({selected.length})
              </button>
            </div>
            <p className='text-xs text-zinc-400'>
              仅导入可信来源。重复导入会合并，取消勾选不会删除已有源。导入后可在「视频源」或「电视直播」中管理。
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
                {sub.url.split('?')[0]}
              </button>
              <p className='text-xs text-zinc-400'>
                {sub.keys.length} 个源 ·{' '}
                {new Date(sub.checked).toLocaleString()}
              </p>
              {sub.problem && (
                <p className='text-xs text-amber-300'>{sub.problem}</p>
              )}
            </div>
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
            <button
              type='button'
              className={button}
              onClick={() => {
                if (window.confirm('取消订阅并保留已导入的源？'))
                  void request('remove', sub.url);
              }}
            >
              取消订阅
            </button>
          </div>
        ))}
      </fieldset>
    </section>
  );
}

import { useEffect, useState } from 'react';

export default function DongpianSource() {
  const [key, setKey] = useState('');
  const [busy, setBusy] = useState(true);
  const [configured, setConfigured] = useState<boolean>();
  const [error, setError] = useState('');
  useEffect(() => {
    const controller = new AbortController();
    fetch('/api/admin/dongpian', {
      cache: 'no-store',
      signal: controller.signal,
    })
      .then(async (response) => {
        const data = await response.json();
        if (!response.ok) throw new Error(data.error);
        if (!controller.signal.aborted) setConfigured(data.configured);
      })
      .catch((e) => {
        if (!controller.signal.aborted) setError(e.message || '读取失败');
      })
      .finally(() => {
        if (!controller.signal.aborted) setBusy(false);
      });
    return () => controller.abort();
  }, []);
  async function update(action: 'save' | 'remove') {
    if (
      busy ||
      (action === 'remove' &&
        !window.confirm(
          '停用后所有客户端将无法再从懂片帝获取新线路，确定停用？'
        ))
    )
      return;
    setBusy(true);
    setError('');
    try {
      const response = await fetch('/api/admin/dongpian', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(
          action === 'save' ? { action, key: key.trim() } : { action }
        ),
      });
      const data = await response.json();
      if (!response.ok) throw new Error(data.error);
      setConfigured(data.configured);
      setKey('');
    } catch (e) {
      setError(e instanceof Error ? e.message : '保存失败');
    } finally {
      setBusy(false);
    }
  }
  return (
    <details className='mt-4 rounded-xl border border-white/10 p-4 text-sm text-zinc-300'>
      <summary className='cursor-pointer font-semibold text-white'>
        懂片帝 · 内置点播{' '}
        <span className='ml-2 text-xs font-normal text-zinc-400' role='status'>
          {busy
            ? '处理中…'
            : configured === undefined
            ? '状态未知'
            : configured
            ? '已启用'
            : '未启用'}
        </span>
      </summary>
      <p className='my-3 text-zinc-400'>
        填写服务方授权的 API 签名密钥。验证成功后，本站手机、平板和 Windows
        客户端即可直接搜索和播放。
      </p>
      <div className='flex flex-wrap gap-2'>
        <input
          type='password'
          autoComplete='new-password'
          aria-label='懂片帝签名密钥'
          className='min-w-0 flex-auto rounded-lg border border-white/10 bg-black/20 px-3 py-2'
          placeholder={configured ? '输入新密钥以更换授权' : 'API 签名密钥'}
          value={key}
          disabled={busy}
          onChange={(e) => setKey(e.target.value)}
        />
        <button
          type='button'
          className='rounded-lg bg-emerald-600 px-3 py-2 text-white disabled:opacity-50'
          disabled={busy || !key.trim()}
          onClick={() => update('save')}
        >
          {configured ? '验证并更换' : '验证并启用'}
        </button>
        {configured !== false && (
          <button
            type='button'
            disabled={busy}
            className='px-2 text-red-400'
            onClick={() => update('remove')}
          >
            停用并清除
          </button>
        )}
      </div>
      {error && (
        <p role='alert' className='mt-2 text-red-400'>
          {error}
        </p>
      )}
    </details>
  );
}

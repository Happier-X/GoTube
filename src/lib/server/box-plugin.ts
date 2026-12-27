import { createHash } from 'crypto';

import type { BoxPreview, PhoneInspection } from '@/lib/tvbox';
import {
  checkPhoneJar,
  checkPhoneScript,
  MAX_PHONE_JAR_BYTES,
  MAX_PHONE_SCRIPT_BYTES,
} from '@/lib/tvbox-jar';

import { boxResponse, publicHttp } from './box-http';

const concurrency = 3;
// Keep the original three-JAR download budget across all streamed batches.
type ScanBudget = { bytesLeft: number; deadline: number };
const paused = { error: '本次自动识别已达上限，可单独识别' };

// Only inspect URLs extracted from server-parsed Spider rows. Match Android's
// download policy, including no redirects. Never load or extract plugin code.
async function inspectPlugin(
  jar: string,
  script: boolean,
  budget?: ScanBudget
): Promise<PhoneInspection> {
  try {
    if (budget && (budget.bytesLeft <= 0 || Date.now() >= budget.deadline))
      return paused;
    const url = new URL(jar);
    if (
      publicHttp(jar) !== jar ||
      url.protocol !== 'https:' ||
      url.port ||
      jar.includes('?') ||
      !/^[a-z0-9.-]{1,245}\.[a-z]{2,}$/.test(url.hostname)
    ) {
      return { error: '手机仅支持无参数的公网 HTTPS 插件地址' };
    }
    const { res } = await boxResponse(jar, {
      noRedirect: true,
      timeout: 10000,
    });
    if (res.status !== 200 || !res.body) {
      await res.body?.cancel();
      return { error: '插件下载不完整' };
    }
    const limit = script ? MAX_PHONE_SCRIPT_BYTES : MAX_PHONE_JAR_BYTES;
    const oversized = script ? '脚本超过 1 MiB' : '插件超过 8 MiB';
    if (Number(res.headers.get('content-length')) > limit) {
      await res.body.cancel();
      return { error: oversized };
    }
    const reader = res.body.getReader();
    const chunks: Uint8Array[] = [];
    let size = 0;
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      if (budget) {
        budget.bytesLeft -= value.byteLength;
        if (budget.bytesLeft < 0 || Date.now() >= budget.deadline) {
          await reader.cancel();
          return paused;
        }
      }
      size += value.byteLength;
      if (size > limit) {
        await reader.cancel();
        return { error: oversized };
      }
      chunks.push(value);
    }
    const bytes = new Uint8Array(size);
    let offset = 0;
    for (const chunk of chunks) {
      bytes.set(chunk, offset);
      offset += chunk.byteLength;
    }
    const sha256 = createHash('sha256').update(bytes).digest('hex');
    if (script)
      return { sha256, suggestedHosts: checkPhoneScript(bytes.buffer) };
    checkPhoneJar(bytes.buffer);
    return { sha256 };
  } catch (error) {
    return {
      error:
        error instanceof Error && /^[\u4e00-\u9fff]/.test(error.message)
          ? error.message
          : '插件下载失败，请稍后重试',
    };
  }
}

// Cap traffic from a single untrusted subscription. Extra plugins can be
// inspected individually using a row key and the same preview version.
function scriptAt(preview: BoxPreview, jar: string) {
  return preview.rows.some(
    (r) => r.phone?.jar === jar && r.phone.engine !== undefined
  );
}
function pluginUrls(preview: BoxPreview, rowKey?: string, limit = concurrency) {
  const jars = new Set<string>();
  for (const row of preview.rows) {
    if (row.phone && (rowKey === undefined || row.key === rowKey))
      jars.add(row.phone.jar);
    if (jars.size === limit) break;
  }
  if (rowKey !== undefined && !jars.size)
    throw new Error('未找到可识别的手机插件');
  return Array.from(jars);
}

export async function inspectPhonePlugins(
  preview: BoxPreview,
  rowKey?: string
) {
  const entries = await Promise.all(
    pluginUrls(preview, rowKey).map(
      async (jar) =>
        [jar, await inspectPlugin(jar, scriptAt(preview, jar))] as const
    )
  );
  return Object.fromEntries(entries);
}

// One subscription read, followed by independent results in completion order.
export function streamBoxPreview(preview: BoxPreview, version: string) {
  const pending = pluginUrls(preview, undefined, preview.rows.length);
  const encoder = new TextEncoder();
  let closed = false;
  const stream = new ReadableStream<Uint8Array>({
    async start(controller) {
      function send(value: unknown) {
        if (!closed)
          controller.enqueue(encoder.encode(JSON.stringify(value) + '\n'));
      }
      send({ ...preview, version, pending });
      const budget = {
        bytesLeft: concurrency * MAX_PHONE_JAR_BYTES,
        deadline: Date.now() + 20000,
      };
      const queue = pending.values();
      async function worker() {
        while (!closed) {
          const next = queue.next();
          if (next.done) return;
          const jar = next.value;
          const inspection = await inspectPlugin(
            jar,
            scriptAt(preview, jar),
            budget
          );
          send({ jar, inspection });
        }
      }
      await Promise.all(pending.slice(0, concurrency).map(worker));
      if (!closed) controller.close();
    },
    cancel() {
      closed = true;
    },
  });
  return new Response(stream, {
    headers: {
      'Content-Type': 'application/x-ndjson; charset=utf-8',
      'Cache-Control': 'private, no-store, no-transform',
      'X-Accel-Buffering': 'no',
    },
  });
}

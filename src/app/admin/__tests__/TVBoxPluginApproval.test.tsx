import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react';
import { ReadableStream } from 'node:stream/web';
import { TextDecoder, TextEncoder } from 'node:util';

import type { BoxSubscription, PhoneInspection } from '@/lib/tvbox';

import TVBoxPanel from '../TVBoxPanel';

const original = global.fetch;
const url = 'https://feed.example/box';
const jar = 'https://cdn.example/package.jpg';
const sha256 = 'a'.repeat(64);
const phone = {
  jar,
  siteKey: 'one',
  spider: 'Example',
  ext: 'https://catalog.example/list',
};
const row = {
  key: 'one',
  name: '电影站',
  kind: 'jar',
  phone,
  reason: '手机插件',
};
const second = {
  ...row,
  key: 'two',
  name: '电视站',
  phone: { ...phone, siteKey: 'two' },
};
const saved: BoxSubscription = {
  url,
  auto: true,
  checked: '',
  keys: ['one'],
  android: { one: { ...phone, sha256, hosts: ['catalog.example'] } },
};
const reply = (result: unknown) => ({ ok: true, json: async () => result });
function preview(inspection: PhoneInspection, rows = [row]) {
  return reply({
    version: 'snapshot',
    folders: [],
    rows,
    inspections: { [jar]: inspection },
  });
}
const trust = () => screen.getByLabelText('信任此版本并选中关联片源');
async function open(call: jest.Mock, subs?: BoxSubscription[]) {
  global.fetch = call;
  render(<TVBoxPanel refresh={jest.fn()} subs={subs} />);
  fireEvent.change(screen.getByLabelText('TVBox 订阅地址'), {
    target: { value: url },
  });
  fireEvent.click(screen.getByText('预览订阅'));
  return screen.findByLabelText(/电影站/);
}
afterEach(() => {
  global.fetch = original;
});
it('requires explicit trust once per plugin and submits only the selected rows with no implicit network grants', async () => {
  const call = jest
    .fn()
    .mockResolvedValueOnce(preview({ sha256 }, [row, second]))
    .mockResolvedValueOnce(reply({ success: true }));
  const first = await open(call);
  expect(first).toBeDisabled();
  expect(
    screen.getByText('高级设置与插件详情').parentElement
  ).not.toHaveAttribute('open');
  expect(screen.getByLabelText('catalog.example')).not.toBeChecked();
  expect(screen.getByText('导入所选 (0)')).toBeDisabled();
  fireEvent.click(trust());
  expect(first).toBeChecked();
  const other = screen.getByLabelText(/电视站/);
  expect(other).toBeChecked();
  fireEvent.click(other);
  fireEvent.click(screen.getByText('导入所选 (1)'));
  await screen.findByText('已同步 1 个源');
  expect(JSON.parse(call.mock.calls[1][1].body)).toMatchObject({
    action: 'import',
    keys: ['one'],
    pins: { [jar]: { sha256, hosts: [] } },
  });
});
it('never transfers trust after the plugin changes or network access is edited', async () => {
  const call = jest
    .fn()
    .mockResolvedValueOnce(preview({ sha256 }))
    .mockResolvedValueOnce(preview({ sha256: 'b'.repeat(64) }));
  const item = await open(call, [saved]);
  expect(item).toBeChecked();
  expect(trust()).toBeChecked();
  fireEvent.click(screen.getByText('预览订阅'));
  await screen.findByText('插件版本已变更，请重新确认');
  expect(trust()).not.toBeChecked();
  expect(screen.getByLabelText('catalog.example')).not.toBeChecked();
  fireEvent.click(trust());
  fireEvent.click(screen.getByLabelText('catalog.example'));
  expect(trust()).not.toBeChecked();
  expect(screen.getByText('导入所选 (0)')).toBeDisabled();
});
it('keeps a failed lookup untrusted, retries by row key, and grants only explicitly chosen domains', async () => {
  const call = jest
    .fn()
    .mockResolvedValueOnce(preview({ error: '插件下载失败' }))
    .mockResolvedValueOnce(reply({ inspections: { [jar]: { sha256 } } }))
    .mockResolvedValueOnce(reply({ success: true }));
  const item = await open(call);
  expect(item).toBeDisabled();
  expect(trust()).toBeDisabled();
  fireEvent.click(screen.getByText('重新识别'));
  await waitFor(() => expect(trust()).toBeEnabled());
  expect(JSON.parse(call.mock.calls[1][1].body)).toMatchObject({
    action: 'inspect',
    url,
    rowKey: 'one',
    version: 'snapshot',
  });
  expect(item).toBeDisabled();
  fireEvent.click(screen.getByLabelText('catalog.example'));
  fireEvent.click(trust());
  fireEvent.click(screen.getByText('导入所选 (1)'));
  await screen.findByText('已同步 1 个源');
  expect(JSON.parse(call.mock.calls[2][1].body).pins[jar]).toEqual({
    sha256,
    hosts: ['catalog.example'],
  });
});

function streamedPreview() {
  Object.assign(global, { TextDecoder });
  const encoder = new TextEncoder();
  let push!: (result: object) => void;
  let close!: () => void;
  const body = new ReadableStream({
    start(controller) {
      const snapshot = {
        rows: [
          row,
          {
            key: 'ordinary',
            kind: 'cms',
            name: '普通源',
            url: 'https://vod.example',
          },
        ],
        pending: [jar],
        version: 'v',
        folders: [],
      };
      const bytes = encoder.encode(JSON.stringify(snapshot) + '\n');
      const split = bytes.indexOf(0xe7) + 1;
      controller.enqueue(bytes.subarray(0, split));
      controller.enqueue(bytes.subarray(split));
      push = (result) =>
        controller.enqueue(encoder.encode(JSON.stringify(result) + '\n'));
      close = () => controller.close();
    },
  });
  return {
    reply: {
      ok: true,
      headers: { get: () => 'application/x-ndjson; charset=utf-8' },
      body,
    },
    push,
    close,
  };
}
it('shows usable sources before the plugin is ready and preserves edits when the result arrives', async () => {
  const stream = streamedPreview();
  const call = jest.fn().mockResolvedValueOnce(stream.reply);
  const plugin = await open(call);
  expect(plugin).toBeDisabled();
  expect(screen.getByText(/正在识别插件/)).toBeVisible();
  const cms = screen.getByLabelText(/普通源/);
  fireEvent.click(cms);
  expect(screen.getByText('导入所选 (1)')).toBeEnabled();
  await act(async () => stream.push({ jar, inspection: { sha256 } }));
  expect(cms).toBeChecked();
  expect(trust()).toBeEnabled();
  expect(trust()).not.toBeChecked();
  expect(call).toHaveBeenCalledTimes(1);
});
it('keeps a partial preview usable when the plugin stream stops', async () => {
  const stream = streamedPreview();
  await open(jest.fn().mockResolvedValueOnce(stream.reply));
  await act(async () => stream.close());
  expect(screen.getByText('重新识别')).toBeEnabled();
  expect(trust()).toBeDisabled();
  expect(screen.getByLabelText(/普通源/)).toBeEnabled();
});
it('ignores a late approval for a previous preview of the same plugin', async () => {
  const stream = streamedPreview();
  const call = jest
    .fn()
    .mockResolvedValueOnce(stream.reply)
    .mockResolvedValueOnce(preview({ sha256: 'b'.repeat(64) }));
  await open(call, [saved]);
  fireEvent.click(screen.getByText('预览订阅'));
  await screen.findByText('插件版本已变更，请重新确认');
  await act(async () => stream.push({ jar, inspection: { sha256 } }));
  expect(trust()).not.toBeChecked();
  expect(screen.getByLabelText(/电影站/)).toBeDisabled();
});

it('asks for separate host approval before importing a DRPY rule', async () => {
  const ruleUrl = 'https://cdn.example/demo.js';
  const call = jest
    .fn()
    .mockResolvedValueOnce(
      reply({
        version: 'snapshot',
        folders: [],
        rows: [
          {
            ...row,
            kind: 'drpy',
            phone: {
              ...phone,
              jar: ruleUrl,
              engine: 'drpy',
              spider: 'drpy',
              ext: '',
            },
          },
        ],
        inspections: {
          [ruleUrl]: { sha256, suggestedHosts: ['demo.example'] },
        },
      })
    )
    .mockResolvedValueOnce(reply({ count: 1 }));
  const source = await open(call);
  expect(screen.getByText(/DRPY · cdn.example/)).toBeVisible();
  expect(screen.queryByText(/需绑定独立运行服务/)).toBeNull();
  const domain = screen.getByLabelText('demo.example');
  expect(domain).not.toBeChecked();
  expect(source).toBeDisabled();
  fireEvent.click(domain);
  fireEvent.click(trust());
  expect(source).toBeChecked();
  fireEvent.click(screen.getByText('导入所选 (1)'));
  await waitFor(() => expect(call).toHaveBeenCalledTimes(2));
  expect(JSON.parse(call.mock.calls[1][1].body)).toMatchObject({
    action: 'import',
    keys: ['one'],
    pins: { [ruleUrl]: { sha256, hosts: ['demo.example'] } },
  });
});

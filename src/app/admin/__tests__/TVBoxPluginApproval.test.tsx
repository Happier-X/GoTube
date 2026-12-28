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
const trust = () => screen.getByLabelText('选中此版本及关联片源');
async function open(call: jest.Mock, subs?: BoxSubscription[]) {
  global.fetch = call;
  render(<TVBoxPanel refresh={jest.fn()} subs={subs} />);
  fireEvent.click(screen.getByText('手动设置'));
  fireEvent.change(screen.getByLabelText('TVBox 订阅地址'), {
    target: { value: url },
  });
  fireEvent.click(screen.getByText('预览订阅'));
  return screen.findByLabelText(/电影站/);
}
afterEach(() => {
  global.fetch = original;
});
it('preselects a verified plugin and its domains, leaving final consent and edits to the owner', async () => {
  const call = jest
    .fn()
    .mockResolvedValueOnce(preview({ sha256 }, [row, second]))
    .mockResolvedValueOnce(reply({ success: true }));
  const first = await open(call);
  expect(first).toBeChecked();
  expect(
    screen.getByText('高级设置与插件详情').parentElement
  ).not.toHaveAttribute('open');
  expect(screen.getByLabelText('catalog.example')).toBeChecked();
  expect(screen.getByText('信任插件并导入 (2)')).toBeEnabled();
  expect(call).toHaveBeenCalledTimes(1);
  expect(trust()).toBeChecked();
  expect(first).toBeChecked();
  const other = screen.getByLabelText(/电视站/);
  expect(other).toBeChecked();
  fireEvent.click(other);
  fireEvent.click(screen.getByLabelText('catalog.example'));
  expect(other).not.toBeChecked();
  fireEvent.click(screen.getByText('信任插件并导入 (1)'));
  await screen.findByText('已同步 1 个源');
  expect(JSON.parse(call.mock.calls[1][1].body)).toMatchObject({
    action: 'import',
    keys: ['one'],
    pins: { [jar]: { sha256, hosts: [] } },
  });
});
it('never transfers trust to a changed plugin', async () => {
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
  expect(item).toBeDisabled();
  expect(screen.getByText('导入所选 (0)')).toBeDisabled();
});
it('skips a failed plugin and preselects the source on successful retry', async () => {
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
  expect(item).toBeChecked();
  expect(screen.getByLabelText('catalog.example')).toBeChecked();
  fireEvent.click(screen.getByText('信任插件并导入 (1)'));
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
  expect(cms).toBeChecked();
  expect(screen.getByText('导入所选 (1)')).toBeDisabled();
  fireEvent.click(cms);
  await act(async () => stream.push({ jar, inspection: { sha256 } }));
  expect(cms).not.toBeChecked();
  expect(trust()).toBeChecked();
  expect(plugin).toBeChecked();
  expect(screen.getByText('信任插件并导入 (1)')).toBeEnabled();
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

it('preselects DRPY and suggested domains without importing before confirmation', async () => {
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
  expect(domain).toBeChecked();
  expect(call).toHaveBeenCalledTimes(1);
  expect(source).toBeChecked();
  fireEvent.click(screen.getByText('信任插件并导入 (1)'));
  await waitFor(() => expect(call).toHaveBeenCalledTimes(2));
  expect(JSON.parse(call.mock.calls[1][1].body)).toMatchObject({
    action: 'import',
    keys: ['one'],
    pins: { [ruleUrl]: { sha256, hosts: ['demo.example'] } },
  });
});

it('keeps deselect-all in effect for pending plugins', async () => {
  const stream = streamedPreview();
  const plugin = await open(jest.fn().mockResolvedValueOnce(stream.reply));
  fireEvent.click(screen.getByText('取消全选'));
  await act(async () => stream.push({ jar, inspection: { sha256 } }));
  expect(plugin).not.toBeChecked();
  expect(screen.getByText('导入所选 (0)')).toBeDisabled();
  fireEvent.click(screen.getByText('全选可导入项'));
  expect(screen.getByText('信任插件并导入 (2)')).toBeEnabled();
});

it('skips slow plugins, ignores late results and imports only ready sources', async () => {
  const stream = streamedPreview();
  const call = jest
    .fn()
    .mockResolvedValueOnce(stream.reply)
    .mockResolvedValueOnce(reply({ success: true }));
  const plugin = await open(call);
  fireEvent.click(screen.getByText('跳过剩余插件'));
  expect(call.mock.calls[0][1].signal.aborted).toBe(true);
  await act(async () => stream.push({ jar, inspection: { sha256 } }));
  expect(plugin).not.toBeChecked();
  expect(screen.getByText('重新识别')).toBeEnabled();
  fireEvent.click(screen.getByText('导入所选 (1)'));
  await screen.findByText('已同步 1 个源');
  expect(JSON.parse(call.mock.calls[1][1].body)).toMatchObject({
    keys: ['ordinary'],
    pins: {},
  });
});

it('restores only authorized sources sharing a plugin until explicitly expanded', async () => {
  const call = jest
    .fn()
    .mockResolvedValueOnce(preview({ sha256 }, [row, second]));
  expect(await open(call, [saved])).toBeChecked();
  const other = screen.getByLabelText(/电视站/);
  expect(other).toBeDisabled();
  expect(other).not.toBeChecked();
  expect(screen.getByText('信任插件并导入 (1)')).toBeEnabled();
  fireEvent.click(screen.getByText('选中全部关联片源'));
  expect(other).toBeChecked();
  expect(screen.getByText('信任插件并导入 (2)')).toBeEnabled();
});

it('does not restore changed initialization settings alongside an unchanged source', async () => {
  const existing = {
    ...saved,
    keys: ['one', 'two'],
    android: {
      ...saved.android,
      two: {
        ...phone,
        sha256,
        hosts: ['catalog.example'],
        siteKey: 'two',
        ext: 'previous',
      },
    },
  };
  const call = jest
    .fn()
    .mockResolvedValueOnce(preview({ sha256 }, [row, second]))
    .mockResolvedValueOnce(reply({ success: true }));
  expect(await open(call, [existing])).toBeChecked();
  expect(screen.getByLabelText(/电视站/)).toBeDisabled();
  fireEvent.click(screen.getByText('信任插件并导入 (1)'));
  await screen.findByText('已同步 1 个源');
  const sent = JSON.parse(call.mock.calls[1][1].body);
  expect(sent.keys).toEqual(['one']);
  expect(sent.pins).toEqual({ [jar]: { sha256, hosts: ['catalog.example'] } });
});

it('keeps selection and filtering independent of the visible page', async () => {
  const ordinary = Array.from({ length: 55 }, (_, i) => ({
    key: 'cms' + i,
    name: '源编号' + i,
    kind: 'cms',
    url: 'https://video.example/' + i,
  }));
  const call = jest.fn().mockResolvedValueOnce(
    reply({
      version: 'v',
      rows: [row, ...ordinary],
      folders: [],
      inspections: { [jar]: { sha256 } },
    })
  );
  await open(call);
  expect(screen.getByText('信任插件并导入 (56)')).toBeEnabled();
  expect(screen.queryByLabelText(/源编号54/)).toBeNull();
  fireEvent.click(screen.getByText(/显示更多片源/));
  expect(screen.getByLabelText(/源编号54/)).toBeChecked();
  fireEvent.change(screen.getByLabelText('筛选订阅源'), {
    target: { value: '源编号54' },
  });
  fireEvent.click(screen.getByText('取消全选'));
  expect(screen.getByText('信任插件并导入 (55)')).toBeEnabled();
  fireEvent.change(screen.getByLabelText('筛选订阅源'), {
    target: { value: '' },
  });
  fireEvent.click(screen.getByText('全选可导入项'));
  expect(screen.getByText('信任插件并导入 (56)')).toBeEnabled();
});

it('renders large plugin groups on demand without losing draft settings', async () => {
  const rows = Array.from({ length: 10 }, (_, i) => ({
    ...row,
    key: 'r' + i,
    name: i === 0 ? '电影站' : '站点' + i,
    phone: { ...phone, jar: jar + i },
  }));
  const inspections = Object.fromEntries(
    rows.map((x) => [x.phone.jar, { sha256 }])
  );
  await open(
    jest
      .fn()
      .mockResolvedValueOnce(
        reply({ version: 'v', rows, folders: [], inspections })
      )
  );
  expect(screen.getByText('信任插件并导入 (10)')).toBeEnabled();
  expect(screen.queryByText('高级设置与插件详情')).toBeNull();
  const toggle = screen.getByText('查看或调整授权');
  fireEvent.click(toggle);
  expect(await screen.findAllByText('高级设置与插件详情')).toHaveLength(8);
  fireEvent.click(screen.getAllByLabelText('catalog.example')[0]);
  fireEvent.click(screen.getByText('显示更多插件'));
  expect(screen.getAllByText('高级设置与插件详情')).toHaveLength(10);
  fireEvent.click(toggle);
  fireEvent.click(toggle);
  expect(screen.getAllByLabelText('catalog.example')[0]).not.toBeChecked();
});

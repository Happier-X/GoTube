/** @jest-environment node */
import { checkPhoneJar } from '../tvbox-jar';

// Minimal stored ZIP directory. No executable DEX is needed for this check.
function archive(name: string) {
  const label = Buffer.from(name);
  const size = 112;
  const start = 30 + label.length + size;
  const end = start + 46 + label.length;
  const bytes = new ArrayBuffer(end + 22);
  const data = Buffer.from(bytes);
  data.writeUInt32LE(0x04034b50, 0);
  data.writeUInt32LE(size, 18);
  data.writeUInt32LE(size, 22);
  data.writeUInt16LE(label.length, 26);
  label.copy(data, 30);
  data.writeUInt32LE(0x02014b50, start);
  data.writeUInt32LE(size, start + 20);
  data.writeUInt32LE(size, start + 24);
  data.writeUInt16LE(label.length, start + 28);
  label.copy(data, start + 46);
  data.writeUInt32LE(0x06054b50, end);
  data.writeUInt16LE(1, end + 8);
  data.writeUInt16LE(1, end + 10);
  data.writeUInt32LE(end - start, end + 12);
  data.writeUInt32LE(start, end + 16);
  return { bytes, data, start };
}
it('requires a root Android DEX rather than a JVM class or secondary DEX', () => {
  expect(() => checkPhoneJar(archive('classes.dex').bytes)).not.toThrow();
  for (const name of ['Spider.class', 'classes2.dex', 'res/classes.dex']) {
    expect(() => checkPhoneJar(archive(name).bytes)).toThrow(
      '缺少 classes.dex'
    );
  }
});
it('rejects truncated, encrypted, oversized and conflicting ZIP entries', () => {
  const { bytes, data, start } = archive('classes.dex');
  expect(() => checkPhoneJar(bytes.slice(0, -1))).toThrow();
  data.writeUInt16LE(1, start + 8);
  expect(() => checkPhoneJar(bytes)).toThrow();
  data.writeUInt16LE(0, start + 8);
  data.writeUInt32LE(25 * 1024 * 1024, start + 24);
  expect(() => checkPhoneJar(bytes)).toThrow('24 MiB');
  data.writeUInt32LE(112, start + 24);
  data[30] = 0;
  expect(() => checkPhoneJar(bytes)).toThrow();
});

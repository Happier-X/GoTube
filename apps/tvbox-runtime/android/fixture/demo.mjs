import { createHash } from 'node:crypto';
import { readFile, writeFile } from 'node:fs/promises';
const key = 'tb_jar_00000000000000000001';
const sha256 = createHash('sha256')
  .update(await readFile('build/demo.jar'))
  .digest('hex');
await writeFile(
  'build/demo.json',
  JSON.stringify({
    keys: [key],
    android: {
      [key]: { sha256, siteKey: 'demo', spider: 'DemoGuard', ext: '' },
    },
  })
);

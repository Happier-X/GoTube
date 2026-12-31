"""Offline protocol checks. Set PHP_BIN if php is not on PATH."""

import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest


ROOT = Path(__file__).resolve().parent
PHP = os.environ.get("PHP_BIN") or shutil.which("php")

PYTHON_FIXTURE = """
from base.spider import Spider as Base
print("startup detail")
class Spider(Base):
    def homeContent(self, fl): return [fl, self.ext, self.key]
    def homeVideoContent(self): return '{"list":[]}'
    def categoryContent(self, tid, pg, fl, extend): return [tid, pg, fl, extend]
    def searchContent(self, key, quick): return [key, quick]
    def detailContent(self, ids): return ids
    def playerContent(self, flag, item, vip): return [flag, item, vip]
    def action(self, action): return action
    def invalid(self): return [1]
"""
PHP_FIXTURE = """<?php
echo 'startup detail';
class Spider {
    public $ext, $key;
    function init($ext, $key) { $this->ext=$ext; $this->key=$key; }
    function homeContent($fl) { return [$fl, $this->ext, $this->key]; }
    function homeVideoContent() { return '{"list":[]}'; }
    function categoryContent($tid,$pg,$fl,$extend) { return [$tid,$pg,$fl,$extend]; }
    function searchContent($key,$quick) { return [$key,$quick]; }
    function detailContent($ids) { return $ids; }
    function playerContent($flag,$item,$vip) { return [$flag,$item,$vip]; }
    function action($action) { return $action; }
    function invalid() { return [1]; }
}
"""


class Workers(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)

    def call(self, cmd, path, op, want=None):
        request = dict(
            op=op, value="电影", flag="高清", page=3, filters={"y": 2026},
            ext="extension", siteKey="fixture", path="ignored", source="not code",
        )
        run = subprocess.run(
            [*cmd, path], input=json.dumps(request).encode(), capture_output=True,
            cwd=self.root, timeout=10,
        )
        self.assertEqual(run.stderr, b"")
        if want is None:
            self.assertNotEqual(run.returncode, 0)
            self.assertEqual(run.stdout, b"")
        else:
            self.assertEqual(run.returncode, 0)
            self.assertEqual(json.loads(run.stdout), want)

    def contract(self, cmd, path):
        for op, want in {
            "home": [True, "extension", "fixture"], "homeVod": {"list": []},
            "category": ["电影", "3", True, {"y": 2026}], "search": ["电影", False],
            "detail": ["电影"], "play": ["高清", "电影", []], "action": "电影",
            "invalid": None,
        }.items():
            with self.subTest(op=op):
                self.call(cmd, path, op, want)
        self.call(cmd, path.name, "home")
        self.call(cmd, "https://example.invalid/plugin" + path.suffix, "home")

    def test_python(self):
        cmd = [sys.executable, "-I", "-B", ROOT / "python_worker.py"]
        (self.root / "base").mkdir()
        (self.root / "base/spider.py").write_text(
            "class Spider:\n    def init(self, ext, key): self.ext, self.key = ext, key\n",
            encoding="utf-8",
        )
        path = self.root / "fixture.py"
        path.write_text(PYTHON_FIXTURE, encoding="utf-8")
        self.contract(cmd, path)
        path.write_text("""
class Spider:
    def init(self): pass
    def searchContent(self, word, quick, pg): return [pg]
    def playerContent(self, *args): return 'https://example.invalid/test'
    def action(self, *args): raise ValueError('private detail')
""", encoding="utf-8")
        self.call(cmd, path, "search", ["3"])
        self.call(cmd, path, "play", {"url": "https://example.invalid/test"})
        self.call(cmd, path, "action")

    @unittest.skipUnless(PHP, "PHP CLI not found")
    def test_php(self):
        cmd = [PHP, "-n", ROOT / "php_worker.php"]
        path = self.root / "fixture.php"
        path.write_text(PHP_FIXTURE, encoding="utf-8")
        self.contract(cmd, path)
        path.write_text("""<?php
return new class {
    function init() {}
    function searchContent($word,$quick,$pg) { return [$pg]; }
    function playerContent() { return 'https://example.invalid/test'; }
    function action() { throw new Exception('private detail'); }
};
""", encoding="utf-8")
        self.call(cmd, path, "search", ["3"])
        self.call(cmd, path, "play", {"url": "https://example.invalid/test"})
        self.call(cmd, path, "action")


if __name__ == "__main__":
    unittest.main()

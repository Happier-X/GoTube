# GoTube TVBox 独立运行服务

服务与 GoTube 站点在同一台服务器运行，通过 `TVBOX_RUNTIMES` 给 Android、Windows 和网页端提供片源。适合由站长管理的 Python、PHP、Node.js 和带完整解释器的 drpy2 站点。仅在设备内导入本机订阅不会创建服务端绑定。

## 运行条件

使用 Node.js 24 启动服务。Python 和 PHP 片源分别需要 Python 3.11 或 PHP 8.4 CLI，其他片源不依赖它们。Windows 上已验证 MyDouyin 官方 1.6.2 引擎包的 `noderuntime/node.exe`、`pyruntime/python.exe` 和 `phpruntime/php.exe`。也可以使用单独安装的解释器。

只运行站长已审查的本地程序、规则和依赖。每个请求使用独立子进程，但子进程有服务账号的文件和网络权限。请使用专门的低权限账号和只读脚本目录，限制出站网络，不挂载主站密钥、用户数据或 Docker 套接字。摘要校验范围为入口文件和 drpy2 解释器，间接依赖须由部署者固定并审核。禁止把监听端口公开到互联网。

## 配置片源

把脚本放到独立目录，例如 `sites/`。使用 `Get-FileHash -Algorithm SHA256` 或 `sha256sum` 计算文件摘要，再在同一目录创建 `config.json`。以下占位值需换成对应文件的 64 位小写十六进制摘要，可仅保留需要的站点。

```json
{
  "movie": {
    "engine": "python", "file": "movie.py", "sha256": "Python入口摘要",
    "siteKey": "movie", "ext": ""
  },
  "series": {
    "engine": "php", "file": "series.php", "sha256": "PHP入口摘要"
  },
  "shows": {
    "engine": "node", "file": "shows.mjs", "sha256": "Node入口摘要"
  },
  "drama": {
    "engine": "drpy2", "file": "rule.js", "sha256": "规则摘要",
    "interpreter": "drpy2.mjs", "interpreterSHA256": "解释器摘要"
  }
}
```

Python 文件导出 `Spider` 类，PHP 文件定义 `Spider` 类或返回对象。两者支持 `init`、`homeContent`、`homeVideoContent`、`categoryContent`、`searchContent`、`detailContent` 和 `playerContent`。Node 入口支持默认导出的对象、类或异步工厂，也可用 `home`、`homeVod`、`category`、`search`、`detail` 和 `play`。返回 JSON 对象或 JSON 字符串。请勿往标准输出写日志。

drpy2 服务加载本地提供的 Node 兼容解释器，调用 `init(规则源码, siteKey, ext)` 后执行相应方法。需要 JVM 专属宿主函数的解释器请在 Windows 使用 GoTube 本机引擎。在独立服务中，单个请求执行一次初始化，跨请求状态需由站点自身管理。

## 启动与绑定

从包含 `server.mjs` 的目录启动。默认查找 `python3` 和 `php`，也可设置 `TVBOX_PYTHON`、`TVBOX_PHP` 指向解释器绝对路径。服务仅监听 `127.0.0.1`，可用 `TVBOX_PORT` 修改默认端口 5757。

```sh
node server.mjs /path/to/sites/config.json
```

以 Windows 默认引擎目录为例，PowerShell 可直接使用已安装的运行时。

```powershell
$engine = "$env:APPDATA\GoTube\tvbox\engine"
$env:TVBOX_PYTHON = "$engine\pyruntime\python.exe"
$env:TVBOX_PHP = "$engine\phpruntime\php.exe"
& "$engine\noderuntime\node.exe" .\server.mjs .\sites\config.json
```

把 GoTube 站点的环境变量 `TVBOX_RUNTIMES` 设为下面形式的 JSON。用订阅预览中的实际片源键替换示例键。键由订阅决定，普通 type 3 的 Python 和 PHP 项可能分配到 `tb_jar_` 前缀。修改后重启服务和站点、刷新订阅，并按现有方式为账号授权。

```json
{
  "tb_jar_00000000000000000001": "http://127.0.0.1:5757/movie",
  "tb_jar_00000000000000000002": "http://127.0.0.1:5757/series",
  "tb_js_00000000000000000003": "http://127.0.0.1:5757/shows",
  "tb_drpy_00000000000000000004": "http://127.0.0.1:5757/drama"
}
```

只接受查询类 GET 调用，兼容 T4 和 Spider Server 两种格式。每个子进程限时 7 秒，输出限 192 KiB，全服务最多并发 4 个请求。HTTP 不开放任意动作。配置值由本地清单决定，分类查询的 `ext` 仅用作 Base64URL 编码的字符串筛选表。服务不转发主站请求头。云端部署无法直接连接本机回环地址。

## 离线回归

```sh
node --test server.test.mjs
python3 -B test_workers.py
```

第二条使用 `PHP_BIN` 指定 PHP。测试只创建临时样例，drpy2 用本地样例验证解释器交接协议。

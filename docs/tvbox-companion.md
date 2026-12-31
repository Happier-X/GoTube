# GoTube 客厅伴侣

Android TV 可以连接 Windows 客户端或独立的 Docker 伴侣。两种主机分别保存自己的配对和观看数据。只在可信局域网中使用，防火墙仅放行电视所在网段的 TCP 9979 端口。请勿映射到公网。

## 使用 Windows 客户端

1. 在「我的 → 片源与订阅」选择要共享的公网点播订阅和仓库。使用 T3 时先在 Windows 上配置并授权对应插件。
2. 打开「客厅伴侣 · Android TV」，点「开启客厅伴侣」。主机载入当前订阅可用的片源。若切换订阅、仓库或插件授权，请停止后重新开启。
3. 点「生成新配对码」。电视端按下方步骤连接。点「刷新设备与配对状态」查看配对结果，可随时撤销某台设备。

伴侣默认关闭。离开设置页后服务继续运行，退出账号或关闭客户端时停止。已配对的电视可以查看可迁移的公网订阅、收藏和历史，更新收藏及播放进度。重新打开相应页面可查看变化。管理多台主机的完整备份请参阅 [WebDAV 同步](tvbox.md#完整备份与-webdav-同步)。

## 在电视上配对

1. 在 [GoTube Android TV](../apps/android-tv/README.md) 中长按菜单键，或按遥控器蓝键、键盘 F9。
2. 输入主机局域网 IPv4 地址，如 `192.168.1.10:9979`。逐组核对电视与主机显示的完整 SHA-256 指纹。一致后输入 8 位配对码。配对码只能成功使用一次，3 分钟过期，连续 5 次失败后需重新生成。
3. 进入「可用片源」浏览推荐和搜索结果，打开详情收藏、选集和续播。未载入原片源的旧记录只能查看。可手动刷新订阅、收藏和历史。

电视只接受系统播放器支持的公网 HTTPS 域名直链。需要额外请求头、代理、二次解析或网盘登录的线路目前不能通过伴侣播放。电视端使用临时选集标识，重新打开详情会更新选集列表。撤销设备会阻止后续请求，已发给播放器的直链可能在有效期内继续播放。

## 使用独立 Docker 主机

独立伴侣从只读配置读取公用订阅清单和管理员指定的 T3 站点。订阅清单仅供电视查看，可搜索的站点由 `sites` 指定。它不会自动下载或执行订阅中声明的插件。插件会在容器中运行，只使用已核实来源的引擎和插件。请勿挂载包含个人凭据的目录。

在仓库以外准备 `config/catalog.json`。空目录测试可先写入 `{"subscriptions":[],"sites":[]}`。接入 T3 时，将适用于 Linux 的 JVM 引擎包放在 `config/engine/`，确保其中有 `companion-service.jar`，并保留该包依赖的文件。将每个获准插件放在 `config/jars/<小写 SHA-256>.jar`，每个文件不超过 8 MiB。将示例中的占位值换成实际内容。

```json
{
  "subscriptions": [{"name":"家庭片单","url":"https://lists.example/catalog.json"}],
  "sites": [
    {"id":"demo","name":"家庭片源","spider":"Demo","sha256":"替换为64位小写十六进制摘要","ext":""}
  ]
}
```

`spider` 填写去掉 `csp_` 前缀的类名。`id` 用于关联观看记录，请为不同片源使用不同的固定标识。容器启动时校验本地插件内容，配置更新后重启。

在仓库根目录构建，将下面的地址和配置路径换成本机实际值。容器使用 UID 10001，请确保配置可读、数据卷可写。保留 `/data` 卷可在重启后继续使用原有指纹、配对和观看记录。

```sh
docker build -f apps/client/Dockerfile.companion -t gotube-companion apps/client
docker run -it --name gotube-tv --log-driver=none \
  -p 192.168.1.10:9979:9979 \
  -v /absolute/path/to/config:/config:ro \
  -v gotube-tv-data:/data gotube-companion
```

在附加的控制台输入 `pair` 生成配对码，`list` 查看设备，`revoke 设备ID` 撤销配对。控制台会显示临时配对码，请限制访问。按 Ctrl+P 再按 Ctrl+Q 可离开控制台并保持运行。使用 `docker attach gotube-tv` 重新连接，`docker stop gotube-tv` 停止服务。

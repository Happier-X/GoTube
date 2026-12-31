# GoTube Windows 客户端

需要 Windows 10/11 x64 和 Microsoft Edge WebView2 Evergreen Runtime。双击 `GoTube.exe` 即可启动。程序资源包含在 EXE 内，移动 EXE 即可重新使用。站点设置保存在当前 Windows 用户的应用数据中。会话优先写入系统凭据库，令牌超长或凭据库不可用时沿用共享客户端的本地会话文件回退。登录密码仅用于请求。

在登录页输入 GoTube 站点的 HTTPS 根地址和账号密码。单密码站点可留空用户名。登录后从首页推荐、电影、剧集、动漫、综艺或搜索进入详情并选集。播放页提供播放／暂停、进度拖动、快进退、倍速、全屏和选集／换源。可从左栏打开收藏、观看历史，也可从首页的继续观看入口按站点记录续播。键盘可用 Tab 和 Enter 操作控件，Esc 可退出应用全屏。

## 从源码构建

在本目录使用 PowerShell，需 Go 1.27.3 或更新版本。

```powershell
go test ./...
.\build-windows.ps1
# Go 未加入 PATH 时传入绝对路径
.\build-windows.ps1 -Go 'C:\path\to\go.exe' -OutputDirectory 'C:\packages\GoTube'
```

默认输出为 `%LOCALAPPDATA%\GoTubeBuilds\Windows-amd64\GoTube.exe`，同目录附带 `HLS.js-LICENSE.txt` 和 `TVBox-NOTICES.txt`。构建使用 `go build`、`windows/amd64`、`CGO_ENABLED=0`，直接使用模块固定的 MyGo beta.17，无需 Node、Android SDK 或 Windows SDK。Windows 产物是未签名的便携程序，WebView2 运行时由系统提供。

原生页面、站点 API、登录续期、收藏和记录由同一个 Go 模块维护。Windows 通过 MyGo 嵌入 WebView2。播放页由 `embed` 和 MyGo 私有协议提供。播放可重封装的远程 MKV 时，客户端在 127.0.0.1 临时提供这一部影片的 HLS 分片。Go 向嵌入页发送媒体地址、文字字幕和控制指令，并读取播放状态。MyGo 禁用了该页的 Go 方法调用和跨站导航。

## 媒体兼容

左侧「影视片源」提供授权片源的推荐和分类入口，也可以连接允许匿名访问的 OpenList 或 WebDAV 媒体库。播放 HTTPS 直链时点「外部播放器」，核对本机程序路径后可选用 PotPlayer、mpv、VLC 或 MPC-HC。外部程序将收到播放地址，不会收到站点登录信息。

播放页的「搜索投屏设备」使用 DLNA 查找同一网络中的电视。选中设备后会发送片名和完整的外部 HTTPS 播放地址。请先核对设备名称和 IP。电视需要能够自行访问并解码视频，播放页可停止本次投屏。

- 登录 HTTPS 站点后，客户端可直连账号获授权的 CMS 源，并运行站长已确认 SHA-256 的 JS 和 DRPY 规则。支持 ES 模块、部分 CommonJS 和全局函数写法。DRPY 支持静态和动态分类、推荐、筛选、CSS 和 JSON 列表、详情选集及简单的播放解析。需要完整 drpy2 环境的规则请配置独立运行服务。需要设备首次确认指纹的规则请使用 Android。Windows 默认不运行 JAR。

- MP4 由 WebView2 解码，优先用常见的 H.264/AAC。HLS 通过本地打包的 HLS.js 和 Media Source Extensions，以 WebView2 的实际解码能力为准。
- 外部媒体入口、播放清单、分片、密钥和跳转目标须为 HTTPS。直连的跨域媒体服务须允许播放器请求的 Origin（`http://mygo.localhost` 或匿名请求可用的 `*`）。播放器不附加站点 Cookie 或 Authorization。
- 「影视片源 → OpenList / WebDAV 媒体库」可临时打开 TVBox 直播，也可在「添加或更新直播订阅」中保存到本机。需要请求头的直播频道通过仅在播放期间运行的本机中继播放。允许 User-Agent、Referer、Origin 和 Accept。中继只请求公网 HTTPS 地址，不跟随重定向。
- 依赖登录态的 VOD 代理、站点 App 去广告代理和 DRM 暂未适配。需要上述条件的源请在站点网页播放或换用可直连片源。视频内容由用户配置的站点提供。

「影视片源 → 点播订阅与批量导入」支持 CMS JSON、XML、T4、JSON 解析器及已授权的 JS、DRPY 和 T3 JAR。支持粘贴地址、站点配置或选择 JSON / TXT 文件。可在单站浏览或使用「跨订阅搜索」选择片源。「播放设置 → 自动换源」控制播放失败后能否切换地址、线路和同集片源。JSON 解析失败时按顺序尝试其他匹配的解析器。插件沿用账号授权，JAR 还需满足下方本机许可名单要求。带允许请求头的点播直链复用本机播放中继。详见 [TVBox 订阅说明](../../docs/tvbox.md)。

在本机点播的选集页或播放页点「收藏影片」。从订阅管理页的「我的收藏」「观看历史」或「继续观看」返回影片。播放进度、分集、线路和片源标注的画质按当前站点和账号保存在本机，不上传到站点。「播放设置 → 自动连播」控制播完后是否播放下一集。删除观看记录会清除对应续播进度，保留收藏。

## 网盘登录与分享播放

在「影视片源」或「本机点播订阅」中点「网盘登录与分享播放」。可登录夸克、UC、阿里、百度或 115 网盘，也可粘贴 HTTPS 分享链接，点「识别分享链接」后核对网盘名称再打开。点播线路无法直接播放并且有分享链接时，可从选集页打开分享。

登录和网页播放由系统浏览器处理。将视频下载或同步到本机后，点「播放已下载或同步的视频」选取单个文件。GoTube 通过临时本机回环地址向 WebView2 提供所选文件，退出播放时停止服务。建议使用 H.264/AAC 的 MP4 文件。GoTube 不读取浏览器的网盘登录信息。

也可点「网盘目录与文件搜索 → 选择文件夹」浏览已同步的视频文件夹。输入文件名的一部分搜索当前目录和子目录，播放后可返回原列表。只在本页保留文件列表。可重封装的本机 MKV 支持选择音轨和内嵌文字字幕，点「字幕设置」可选择本地 UTF-8 文字字幕。

本机点播返回多个可播地址时可手动切换清晰度。点播和远程媒体库支持片源字幕、外部文字字幕与时间调整。无需附加请求头的 HTTPS HLS 主清单可点「读取 HLS 画质」选择可独立播放的档位。

## 可选的本机 T3 引擎

仅在你信任本机引擎和 JAR 时启用。Java 子进程具有当前 Windows 用户的文件和网络权限，Android 隔离服务的域名和调用额度限制不适用于这个独立进程。GoTube 不向该进程传递站点会话或网盘登录凭据。

1. 在受信任的本机目录准备兼容 MyDouyin 的独立 T3 引擎 `companion-service.jar` 和配套 Java 运行时。便携包不含该第三方程序。把用户环境变量 `GOTUBE_T3_DIR` 指向该目录的完整盘符路径。
2. 在目录下的 `jars` 子目录放入已审核的本地插件，以小写 64 位 SHA-256 加 `.jar` 命名。GoTube 在交给引擎前核对文件，最大 8 MiB。
3. 在引擎目录准备 UTF-8 编码的 `gotube-sites.json`。下方示例中的占位值需换成已授权片源的真实值。site 为登录的站点根地址，siteKey 为订阅内原始键，spider 为去除 csp_ 前缀后的类名，ext 为实际初始化字符串。

```json
[
  {
    "site": "https://tv.example",
    "siteKey": "demo",
    "spider": "Demo",
    "sha256": "替换为已审核插件的 SHA-256",
    "ext": ""
  }
]
```

4. 重新启动并登录 GoTube。只有本机名单与站点授权相符的插件才可使用。首次调用按需启动引擎，退出账号时关闭。移除环境变量并重启即可禁用。

## 打包依赖
- 本地依赖与已有网页锁定版本一致。HLS.js 1.7.4 取自 npm 的 `dist/hls.light.min.js`，附带上游许可。压缩包完整性与仓库 `pnpm-lock.yaml` 一致。嵌入 JS 的 SHA-256 为 `482cccb3a224554f64d8c2cf0d335dba4a3819bdb726afbfddfe15de4c277d82`。

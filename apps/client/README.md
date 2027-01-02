# GoTube 客户端

本目录是 Android 手机端和 [Windows 客户端](WINDOWS.md) 共享的 Go 模块，使用 MyGo 框架。Android TV 和旧版手机工程各自独立。

正式 Android 构建使用 `com.moontvplus.phone`、版本 1.9.81（versionCode 93）及既有发布证书。已安装 NSH 的用户首次启动新版客户端时会导入站点、用户名、最近搜索和符合 HTTPS 要求的会话。正式版站点登录及播放使用 HTTPS。

`release/android-client-*` 分支上的 GitHub Actions 使用正式密钥构建，核验包名、版本、ABI 和证书并上传构建产物。以下预览构建使用独立包名和调试签名。

当前使用 MyGo v1.0.0-beta.17。`go tool mygo` 使用 `go.mod` 固定的同一版本。[上游发布说明](https://github.com/egoist/mygo/releases/tag/v1.0.0-beta.17)

Android 播放入口使用 MyGo 官方 `github.com/egoist/mygo/plugins/videoplayer`。官方插件用 Android MediaPlayer 解码，并通过 `ui.WebView(player)` 挂载原生 TextureView。

## PandaTV

手机、平板和 Windows 在「影视片源 → PandaTV」可直接浏览或搜索。默认联合搜索爱看官方和 9 个启用的第三方采集站，也可按组或按站点查询。片源随客户端发布，不写入本机订阅，不需要手动导入。搜索词会发给所选组的站点。

配置取自 [PandaTv](https://github.com/7788dev/PandaTv) 的 play-sources.json v7 和 official-routes.json v3。爱看规则使用 Go 实现，仅保留官方线路。站点拒绝访问时可改选其他片源。许可证见 PANDATV-LICENSE.txt。

## 懂片帝

部署新版 GoTube 服务端并更新客户端。站长在数据库模式下进入「管理后台 → TVBox 片源 → 懂片帝 · 内置点播」，填写服务方授权的 API 签名密钥，点击「验证并启用」。更换时先验证推荐接口，验证失败保留原配置。「停用并清除」会删除站点授权。

密钥由 GoTube 服务端使用基于站点 PASSWORD 派生的密钥加密存储。修改 PASSWORD 后需要重新配置。旧版客户端本地授权不会上传或自动迁移。请通过 HTTPS 管理站点。

Android 手机、平板和 Windows 登录本站后，在「影视片源 → 懂片帝」浏览，也可以在搜索页切换至懂片帝，或在详情页按片名查找。目录、搜索、选集和线路解析通过本站服务端访问，不依赖 MyDouyin Web 或 TVBox 订阅。封面、弹幕资源和播放分片按接口返回的公网 HTTPS 地址加载。

临时网络故障时，读取请求最多自动重试一次。签名被拒绝时请联系站长检查服务器时间和密钥。播放线路权限不足时可尝试其他线路。

播放时打开「画质与线路」，可选择本集的资源商或切换线路。智能优选按插件权重尝试解析，失败后可以回退直连。选中同集的其他资源时保留进度。「弹幕匹配与聚合 → 加载片源弹幕」会加载本集弹幕。

接口和线路参考 MyDouyin `b832a7eb` 的懂片帝插件 0.1.8。运行 `go test . -run 'TestDP|TestPlaybackChoices'` 可使用本地模拟响应验证，无需真实账号。

## 预览功能

- HTTPS 与显式确认的局域网 IP 站点配置、密码登录、会话续期和退出。Android 包名为 `com.moontvplus.mygo.preview`，可与正式版并装。
- 首页按当前启用的剧集、电影、综艺、动漫、纪录片和短剧模块聚合「热播推荐」，不展示继续观看；独立频道页统一为电视剧、电影、综艺、动漫、纪录片和短剧，支持类型、地区、年代与最热/最新/高分筛选。支持带来源、年份、类型和排序筛选的流式影视搜索。
- 播放中可以选集和换源。同集换源尝试保留播放位置。详情支持按观看记录续播，收藏与观看历史支持确认后单条移除或清空当前列表。
- 播放可直接访问的 HTTPS HLS、MP4 和直播。点播支持播放和暂停、进度拖动、快进快退、倍速、片头片尾跳过、续播和自动连播。横屏全屏、播放出错后重试、选集和换源由应用控制。
- Android 播放期间保持屏幕常亮：仅在前台、仍要播放（含缓冲与等待就绪）、未播完且未出错时向当前 Activity 窗口加 `FLAG_KEEP_SCREEN_ON`，暂停、播完、失败、打开选集/换源、切到后台或离开播放页时归还。不使用唤醒锁，也不额外申请权限。
- 固定深色影院主题和红色强调色。支持 D1 站点启用部分写入时手动读取和写入浏览设置与首页模块布局。

局域网 HTTP 需要输入私有 IP 并在登录页二次确认。片名过滤、同名同年合并与首页模块布局支持 D1 部分设置同步，支持已启用站点的 TVBox 订阅。观看历史位于右上角「我的」菜单。网络直播、弹幕、外部字幕、画中画、投屏、离线、观影室、通知、扩展登录仍有差异。预览包使用调试签名。

### 目录和动漫

- 点播和直播只使用管理员导入并授权的 TVBox 订阅。短剧通过 TVBox 寻片，独立短剧平台、旧来源脚本和手工采集源已退出播放流程。
- 源站寻片除来源与分类浏览外，还可在所选来源内按关键词搜索（与网页 `/api/source-search/search` 同一接口）。提交后切换到搜索模式并支持翻页、加载、空态与错误重试；切换来源会用同一关键词重新搜索，“返回分类浏览”回到分类模式。快速切换或离开页面时旧请求会被取消，迟到响应不会覆盖新结果。
- 频道页使用当前网页端的豆瓣推荐筛选词表；动漫与纪录片按网页端合并 tv/movie 两类请求。搜索结果顶部追加「短剧 · 懂片帝」结果区；豆瓣首页和频道卡片进入详情页后自动按片名、年份和片源质量匹配播放源。

主按钮使用影院红，首页、搜索和推荐目录使用海报卡片网格。预览版 Go 站点客户端仍支持经确认的局域网 IP HTTP 登录和 API。正式和预览的 Android 媒体入口均使用 HTTPS。系统密钥库无法存储的超长令牌会以明文写入应用私有文件，读取时该文件优先。首页热播区并行读取各启用分类，任一分类失败不影响其余内容展示。

### TVBox 点播与续播

- 手机、平板和 Windows 的 TVBox 点播中继会在内存中缓存 MP4、MKV、WebM、MOV、M4V 和 FLV 文件已读取的部分。每个播放中继按 256 KiB 分块，最多保留 24 MiB，回拖时优先复用，切换或退出后释放。片源需支持字节范围请求，并提供强 ETag 或有效的 Last-Modified。直播和 HLS、DASH 清单不使用此缓存。

- Android 手机和平板播放 TVBox 点播时，如果视频解码失败且同一线路提供多个独立画质地址，内置播放器优先尝试低一档的可用画质，保留进度和倍速。自动画质以解码器报告的画面尺寸为参考。仍可手动切换清晰度。
- 离开应用后，普通设备将已就绪的点播暂停保留 90 秒，超时停止解码。低内存设备和直播会立即停止解码。返回时点播沿用原进度，直播重新跟进实时位置。画中画播放不触发这项回收。
- Android 直播播放页底栏的「直播信息」可查看播放器累计下载量、下载速率、缓冲、音视频格式、解码器和丢帧。直播延迟等信息仅在播放器提供数据时显示。

- Android TVBox 内置播放器优先使用系统音频解码或直通。设备不支持相应格式时，尝试 MP2 软解或用 FFmpeg 解码 AC-3、E-AC-3、DTS、TrueHD 和 FLAC。软件输出为 16 位双声道 PCM，不保留 Atmos 等对象音频效果。系统音频解码报错时最多重建一次并优先尝试软解。
- Android 播放 MKV 时，如果重封装会丢失某条音轨，将尝试让 Media3 直接读取原容器，保留现有中继和进度。实际可用音轨还取决于容器解析和设备支持。Windows 继续使用原有策略。

- 在手机和平板的长视频画面中间五分之一区域上滑进入全屏，下滑退出。左右两侧上下滑动默认调节亮度和音量。可在播放设置里自定义全屏横向布局的左、中、右三区上下滑动操作，选择单击或双击暂停，开关两侧双击快进、快退 10 秒。
- 长视频播放时长按 0.3 秒进入 2 倍速，松手恢复原速。横滑一个画面宽度，时长不超过 3 分钟的视频可拖完整段，较长视频可拖动总时长的四分之一，至少 2 分钟，实际进度限制在视频范围内。
- Android 手机、平板可选 0.5、0.75、1、1.25、1.5、2、2.5 和 3 倍速。旧版保存的默认倍速保持不变。
- TVBox 的 Media3 播放器按设备内存设置缓冲目标，低内存设备为 16 MiB，其他设备为 32 MiB。优先保证缓冲时长，这些目标并非内存硬上限。
- 音视频播放中，进度持续前进但画面连续 8 秒没有新帧时，播放器尝试恢复。软解稳定 2 秒后，连续两个 2 秒窗口内各丢失至少 10 帧且丢帧多于显示帧时，优先尝试当前视频轨组内支持的较低分辨率，再按现有设置尝试其他线路。暂停、跳转或更换视频输出后重新统计。
- TVBox 内置播放器切换同线路分集时，先暂停当前集并保留画面，解析成功后再切换。已就绪的预载播放器直接接管，仍在加载的有效预载也可继续使用。未预载时会尝试用上一集末帧过渡到新画面，离线相邻分集连播也支持末帧过渡。帧图只在内存中临时使用，无法取帧时照常切集。
- Android TVBox 播放器的「画面方向」可旋转 90°、180°、270°，切换水平或垂直镜像，或恢复默认。选择保存在本机，影响视频画面，操作按钮仍保持正向。
- Android TVBox 点播、直播和离线播放在 Media3 报告支持的字幕轨时显示「内嵌字幕」。可选轨或关闭，文字以播放器统一样式显示，图形字幕使用受大小限制的位图。点播偏好随观看历史保存，直播和离线选择仅用于本次播放。已重封装的 MKV 继续使用原有字幕控件。
- Android 全屏会隐藏系统栏，在窗口重新获焦、返回前台和退出画中画时重新应用。最小宽度小于 600 dp 的手机播放宽高比大于 1.05 的视频时允许双向横屏，其他视频及平板保留原方向。
- 拖动进度条或横滑时，可随机读取的部分视频支持画面预览。HLS、DASH 或无法取帧时仍显示时间。Android TVBox 播放器会在耳机断开或永久失去音频焦点时暂停。
- 手机、平板和 Windows 内置播放器会随观看历史保存同一影片的音轨、片源字幕、MKV 内嵌字幕和关闭字幕的选择。换集优先匹配标签，再尝试常见语言，找不到时沿用播放器默认选择。清除历史也会清除这些偏好。本地文件和在线搜索的字幕只用于当前播放。

- 内置播放器在点播中途缓冲时检查已加载到的时间点。连续 10 秒没有新数据会尝试重新获取本集地址。同一线路和画质在两分钟内只因无数据重试一次。已缓冲至少 5 秒却连续 8 秒无法播放时，按解码异常处理。
- 没有匹配的偏好时，可重封装的 MKV 优先选择中文文字字幕，其次选择强制或默认文字字幕。只有图片字幕时会尝试选择中文 PGS。
- 「播放设置 → 影视代理」里的「直播使用代理」默认关闭。打开后，内置直播播放器优先使用已保存的代理，连接失败再尝试直连。已起播的频道断流时可先重连原线路一次，关闭自动换源会保留原线路重连，停止自动选择其他线路。
- Android 已授权的 JAR 片源可以向内置播放器持续返回媒体流。每次播放使用独立的本机地址，支持单段 Range 请求。最多保留两条流，空闲两分钟或运行四小时后回收。长时间暂停后若不能继续播放，可重新打开本集。

- 手机和 Windows 客户端按画质分别解析播放地址与请求头。原画失败时，即使关闭自动换源，也会尝试匹配同组同集的转码线路。开启自动换源后再按顺序尝试其他线路，连同原站最多尝试四个站点。遇到重名分集、季数冲突或预告片时不会按列表位置猜测。
- Windows 使用外部播放器播放需要请求头的视频时，请保持 GoTube 播放页打开。本机中继会随页面关闭而停止。外部播放器启动失败时回到内置播放器，外部播放进度无法回传。
- [Android TV 客厅伴侣](../android-tv/README.md)只接收通过校验的公网 HTTPS 直链。它可以在同一集内切换画质和直连线路，临时媒体请求头不会写入观看历史。依赖登录凭据或额外解析的地址仍需在支持该来源的客户端播放。

## 应用更新

正式版默认在启动时检查更新。打开「自动更新」时，发现新版会在应用运行期间后台下载，下载完成后到「设置 → 应用更新」确认安装。关闭开关后，发现新版会提示「立即更新」或「稍后再说」。关闭开关会取消自动下载，手动发起的下载不受影响。登录前也能检查更新。

下载支持取消和断点续传，遇到不支持续传的下载源会从头下载。再次启动时会重新校验本地已有的安装包。安装需要在 Android 系统安装器中确认。

更新来自 GitHub Releases 的公开正式客户端发行（`client-v*`）。GitHub 检查不可用时，应用读取 `tv.370125.xyz` 的正式发行清单。GitHub 下载来源按前 256 KiB 的测速结果排序。官网清单提供 APK 的完整 SHA-256，官网直链也可用于下载。下载完成后，应用核验大小、SHA-256、包名、版本名、构建号、发布证书和设备 ABI，再交给系统安装器。

发布新版本时，将 CI 输出的 `moontvplus-phone-<版本>-release-signed.apk.json` 与同名 APK 一并上传。清单包含版本、构建号、文件大小、完整 SHA-256 和前 256 KiB 的 SHA-256。旧发行可读取发行说明中的 versionCode 和 GitHub 资产摘要或 SHA256SUMS。

在 GitHub 的 Actions 页面选择 **Publish Android Release**，从 `main` 点击 **Run workflow** 即可发版。也可以执行：

```sh
gh workflow run android-release.yml --ref main
```

正式发版调用 `android-build.yml`，上传和下载均使用 `GoTube-Android-Release-APK`。发布资产名称、`client-v*` 标签、正式与预览包名、Windows 数据目录沿用原配置。合入前默认分支仍以当时的工作流文件为准。

工作流根据上一正式版递增补丁版本和构建号，沿用正式签名，校验草稿资产后快进 `main` 并创建同提交的 `client-v*` 标签，再发布并部署官网。需要有尚未发布的 Android 应用改动。

失败时先查看该次运行，使用 **Re-run failed jobs** 或 `gh run rerun <运行编号> --failed` 重试。临时分支和已上传的草稿附件供同一次运行恢复。若日志显示 `main` 已前进、已有附件与当前签名产物不同，或其他运行有待恢复，先核对运行、草稿、标签与临时分支，再处理冲突。官网部署或校验失败时，重新运行失败的部署或校验任务即可继续当前发行。

## 构建

在 `apps/client` 下执行 `go run ./internal/boxaudio/prepare.go` 可从检出的文件校验并预存两种 Android 架构的音频库，预览脚本和发布工作流会自动执行。构建后再向同一命令传入 APK 或 AAB 路径可校验包内库。详见 [Android 软解构建与验证](internal/boxaudio/README.md)。

在本目录运行：

```sh
go mod verify
go mod tidy -diff
go test ./...
./build-android.ps1
```

Windows 脚本构建 0.3.3 预览 APK，临时切换构建配置并启用局域网 HTTP。直接运行 `go tool mygo build -platform android` 使用正式包的 HTTPS 配置，带正式签名的 APK 由发布 CI 构建。Go 最低 1.27.3，Android SDK 36，NDK 29.0.13846066。预览 APK 位于 `build/preview/android/`，包括 arm64-v8a 和 x86_64。`ACCEPTANCE.md` 和 `DEPENDENCIES.md` 保留初始原型的验收与依赖背景。

## 原型历史记录

下文保留早期原型的设计和验收记录。当前播放功能与兼容性见本页开头及 1.3 节。

## 1. 方案决策

### 1.1 界面形态：MyGo 原生 Go UI（`package ui`），不用 WebView 套网页

**决定**：首版主界面全部用 MyGo 原生 UI 写（`ui.Column/Row/ScrollView/TextInput/Button/Show/Dynamic/WebView(播放器视图)`）。

理由：

1. **现有网页不能当手机本地静态资源复用。** GoTube 是 Next.js 应用：`src/app/api/*` 是服务端路由（登录、搜索、详情、播放记录都在服务端），`src/app/*` 的页面依赖服务端注入的运行时配置（如 `SPECIAL_SOURCE_APIS`）。把 `next build` 的产物塞进 APK 只能得到没有服务端的静态页，登录、搜索、详情全部失效。
2. **首版要的是"一条最短路径"，不是"再做一个浏览器壳"。** 原生 UI 没有前端构建链（不需要 Bun/Vite/`mygo generate`），一个 Go module 加 `mygo.json` 就能审阅和构建，构建面更小。
3. **播放器是原生视图，不需要网页。** 官方 `plugins/videoplayer` 提供原生播放视图（Android 用 `MediaPlayer`），直接嵌进原生 UI；走 WebView 反而要额外维护"网页 → 原生播放器"的桥。
4. **成本**：原生 UI 的代价是界面要重写，并且要接受平台差异（见第 6 节能力边界）。首版只做 4 个页面，成本可控；后续页面（首页推荐、收藏、直播、短剧）按同一模式增量加。

**没有选 WebView 作为主界面的依据**：官方文档把两种形态并列（[frontend](https://mygo.run/docs/frontend.md)、[ui](https://mygo.run/docs/ui.md)），但 GoTube 的服务端契约（`src/app/api/**`）决定了网页产物无法脱离服务端运行；这是产品事实，不是 MyGo 的限制。负责人已定调"原生 UI 优先，不拿现有网页当主界面"，本候选照此执行。

### 1.2 WebView 的备用位置（只在被举证为必需时启用，不默认回退）

首版**不启动任何 WebView 承载主界面**。以下能力如果将来被证明原生做不到，才允许局部使用 WebView，且必须先写清依据再动手：

| 候选能力 | 为什么可能需要 WebView | 先要举证的依据 |
| --- | --- | --- |
| ASS/SSA 字幕渲染 | 原生 UI 没有 ASS 排版引擎；网页端用 jassub/WebAssembly | 官方 UI 文档是否有富文本/字幕能力；jassub 在 Android WebView 的实测开销 |
| DRM（Widevine） | 需要平台 DRM + 受保护 surface | `MediaPlayer`/Media3 是否提供，MyGo 插件是否暴露 |
| 复杂弹幕轨道 | 网页端现成的弹幕渲染管线 | 原生 UI 能否按 `State().Position` 节流绘制并在播放视图之上合成（MyGo 文档说内容可以画在插件视图之上） |

除此之外，**不要把播放塞回 WebView**：`ui.WebView` 的 HTML `<video>` 在 Android 上同样受系统媒体栈限制，且拿不到 `plugins/videoplayer` 的 `State()`（进度和错误），反而更难保证播放质量。

### 1.3 官方 Android 播放器

- `videoplayer.New` 接收媒体 URL 和 `AutoPlay`、`Loop`、`Muted`。官方公开 API 提供播放、暂停、跳转、音量、倍速和销毁，以及就绪、播放、结束、位置、时长、视频尺寸和错误状态。界面只能提示初次打开媒体，插件没有提供缓冲百分比或重新缓冲状态。
- MediaPlayer 负责重定向、HLS 分片和解码。片源及其依赖资源须可经 HTTPS 访问。实际格式兼容性取决于设备，建议分别验收 HLS 和 MP4。
- 官方播放器 API 无法附加媒体请求头。Android 点播使用站点详情返回的 HLS 播放地址，片段代理通过限时媒体签名鉴权。需要自定义 Cookie 或 Authorization 的上游仍需由片源处理。
- 应用在进入后台时请求暂停并记录进度，在回到前台后恢复仍处于播放意图的媒体。离开页面或重试会销毁旧播放器。Android 安装更新、当地日历、返回键和全屏系统栏由 `moonandroid` 处理。
- MyGo 构建工具从 Go 导入依赖中发现官方插件，并生成 Kotlin 源码和注册表。应用自身的插件清单只声明 `moonandroid`。

### 1.4 包名

| 平台 | 包名/标识 | 说明 |
| --- | --- | --- |
| Android | `com.moontvplus.mygo.preview` | 独立预览线；`mygo dev` 的开发版会再加 `.dev` 后缀 |
| iOS（同工程，不发布） | `com.moontvplus.mygo.preview` | 本仓库只关心 Android |

与正式版 `com.moontvplus.phone` 可同机安装。

---

## 2. 复用的契约与字段（只复用事实，不照搬代码）

| 用途 | 接口 | 关键事实 | 来源 |
| --- | --- | --- | --- |
| 登录 | `POST /api/login` | 单密码模式只读 `password`；数据库模式读 `username`+`password`；成功返回 `{ok:true, token, auth:{username, role, ...}}`，`token` 就是 `auth` cookie 的值 | `src/app/api/login/route.ts:184`（POST）、`:223`（单密码）、`:264`（数据库模式）、`:31-46`（响应含 token） |
| 会话载体 | `Authorization` / `Cookie: auth=` | 服务端优先读 `Authorization`（支持 `Bearer <token>`），否则读 `auth` cookie；App 现成做法是 **两者都带** | `src/lib/auth.ts:16-33`、`:64-82` |
| 搜索 | `GET /api/search?q=` | 必须登录；返回 `{results: SearchResult[]}`，按权重排序 | `src/app/api/search/route.ts:19`、`:26`、`:152` |
| 详情 | `GET /api/detail?source=&id=` | 必须登录；返回 `SearchResult`，附带 `proxyMode` | `src/app/api/detail/route.ts:15`、`:22-23`、`:87-90` |
| 播放取集 | `GET /api/source-detail?source=&id=&fresh=1` | 必须登录；`fresh=1` 只是绕缓存；响应带 `private, no-store` 头 | `src/app/api/source-detail/route.ts:94`、`:101-102`；`src/lib/episode-freshness.ts:8-12` |
| 分集字段 | `SearchResult.episodes` / `episodes_titles` | 服务端已把 `vod_play_url` 拆成 m3u8 数组，两数组按下标对应 | `src/lib/types.ts:228-258`；`src/lib/downstream.ts:65-90` |
| 续期 | `POST /api/auth/refresh` | 带 `Authorization: Bearer`；单密码模式还要求请求带 `auth` cookie，否则 401 | `src/app/api/auth/refresh/route.ts:34`、`:44-60` |
| 播放记录 | `POST /api/playrecords` | 体为 `{key, record}`，`key = source + "+" + id` | `src/app/api/playrecords/route.ts:59`、`:79`；`src/lib/db.client.ts:657-659` |
| 播放记录字段 | `PlayRecord` | `title, source_name, cover, year, index(1 基), total_episodes, play_time(秒), total_time(秒), save_time(毫秒), search_title` | `src/lib/types.ts:4-22`；`src/app/play/page.tsx:6624`（`index + 1`） |
| Android 播放去广告 | GET /api/source-detail 和 GET /api/tvbox/play，携带 adblock=true | 对已授权的 TVBox HLS 分集应用站点过滤规则，保留原始地址。兼容旧版 App 的 TVBox 分集链接 | src/lib/server/app-hls.ts |

**只复用了上述契约，没有复制 TS/Rust 代码。** 本客户端没有做：首页推荐、豆瓣、收藏、直播、短剧、弹幕、字幕、代理模式改写、特殊源（`special=1`）过滤、SRT/ASS、多源换源。`special=1` 未使用，因此搜索/详情返回的普通源集合与网页默认行为一致；特殊源在服务端是按账号过滤的，首版不声明支持。

### UA 决策

Android 开启「播放去广告」后，手机直连的 .m3u8 点播和需要本地转发的 HLS 点播由 MoonMediaRelay 处理。手机根据广告路径或配对的 CUE-OUT / CUE-IN 标记跳过分片，单独的 DISCONTINUITY 不作为广告依据。直播、加密和字节范围等复杂清单保留原分片。引用独立音轨、视频轨或字幕轨的画质保留原时长，避免只删一条轨道上的广告导致音画或字幕错位。其他独立可播的画质仍可过滤。手机本地过滤的普通 HTTPS 点播在起播失败时，可用原地址重试一次，本次直连可能包含广告。需要指定请求头或强制站点代理的源不使用此回退。站点代理仍使用站点规则。切换开关后重新打开播放生效。

「本机下载」可使用手机为去广告转发时记录的 HTTPS 原始清单。仅限无需附加请求头、未强制代理的片源。离线文件可能保留原片中的广告。手机本地转发地址不能提交到「下载到站点」。

Android 请求保留 `GoTube App` 标识（兼容旧版 `MoonTVPlus App`），服务端按站点配置决定是否应用去广告代理。Windows 请求用 `GoTube-Client` 标识，保持直连播放。

---

## 3. 目录与文件

```
apps/client/
├── README.md         本文件（方案、契约、边界、QA 步骤、验收清单）
├── ACCEPTANCE.md     首轮验收说明：HTTPS-only、android/amd64、HLS/MP4 分开记录
├── DEPENDENCIES.md   依赖可复现方案：Go 版本、`go.sum` 生成命令、资源估算、当前阻塞
├── mygo.json         MyGo 应用配置（name/slug/identifier/version/android.minSdk）
├── go.mod            Go module（`go 1.27.3`、依赖 MyGo、`tool` 方式锁 CLI）
├── .gitignore        构建产物与本地产物
├── main.go           应用状态、窗口、Router、四个页面、错误文案
├── urlcheck.go       HTTPS-only 校验（`normalizeSiteURL` / `playbackURLProblem`，纯函数）
├── urlcheck_test.go  上述纯函数的用例（本轮只写不执行）
├── api.go            站点 API 客户端（登录/搜索/详情/播放取集/续期/播放记录）
├── session.go        会话存储边界：token 走 mygo.Secrets，设置走应用数据目录
└── player.go         播放器平台边界：videoPlayer 接口 + plugins/videoplayer 实现
```

界面只有四个页面（`main.go` 的 `view()`）：

| 路由 | 页面 | 说明 |
| --- | --- | --- |
| `/` | 站点地址 + 登录 | 保存站点、登录拿 token、已有会话可清除 |
| `/search` | 搜索 | `GET /api/search`，结果列表点进详情 |
| `/detail/{id}?source=` | 详情 | `GET /api/detail`，列出分集标题 |
| `/play/{id}/{index}?source=` | 播放 | `GET /api/source-detail?...&fresh=1`，取第 `index` 集交给播放器 |

`router.SystemStack = true`：手机上由系统导航栈提供标题栏与返回键（`mobile/interface.md`）。

---

## 4. 一条最短路径（给验收人看）

1. 打开应用 → 在「站点地址」填站点根地址（如 `https://你的站点`；不写协议时按 `https://` 补全）。
   **首轮预览只支持 HTTPS**：填 `http://` 会被拒绝并在首页给出提示，不会发出任何请求（详见 `ACCEPTANCE.md` §1）。
2. 填用户名/密码（站点为单密码模式时用户名留空）→「保存站点并登录」。
3. 登录成功后进入搜索页；输入片名 →「搜索」。
4. 点一条结果 → 详情页列出分集 → 点某一集。
5. 播放页取 fresh 分集后创建播放器：播放/暂停、位置/时长文本、关闭（写入一次播放记录）。

失败时页面显示中文错误（401、超时、站点 error 文案、非 HTTPS 地址），不会显示 token，也不会把 m3u8 地址打到界面或日志。

---

## 5. 安全与日志

- `token` 只存在两处：进程内存、`mygo.Secrets`（Android 上是应用私有存储 + keystore 加密的密钥）；超过 `mygo.MaxSecretSize`（2560 字节）或密钥库写入失败时，回退到应用私有目录下权限 `0600` 的 `session-token` 文件（README 记录该回退）。
- `token` 不打印、不写日志、不拼进错误文案；API 错误只取站点返回的 `error` 字段（截断 160 字符）。
- 播放地址（可能带签名参数）不显示在界面上，只在内存中传给播放器。
- 站点密码不落盘，只在登录请求中使用。
- 站点地址与用户名不是机密，存 `settings.json`（`0600`）。

---

## 6. 已知限制与能力边界

首版**明确不支持**（不做假实现，也不写假数据）：

| 能力 | 状态 | 原因/后续 |
| --- | --- | --- |
| 内嵌 HLS 播放 | 支持（依赖 `plugins/videoplayer` + 设备 MediaPlayer 解码能力） | 真机未验证，见第 9 节 |
| 海报/封面图 | 不加载 | 首版不做网络图片解码列（`ui.Image` 需要自行取字节 + 解码），避免未验证的图片管线 |
| 进度条拖动 | 不支持 | 首版只给播放/暂停；`Seek` 接口已留 |
| 字幕（SRT/VTT/ASS） | 不支持 | 需要字幕轨道能力；ASS 可能要 WebView/libass |
| 弹幕 | 不支持 | 需要渲染层与发送链路 |
| 画质/码率切换 | 不支持 | `MediaPlayer` 不暴露轨道；Media3 才可控 |
| 代理模式（`proxyMode`） | Android HLS 支持 | 使用 `/api/proxy-m3u8` 和签名分段地址，关闭去广告仍保留分段代理 |
| 客户端去广告代理（UA 分支） | 不启用 | 见第 2 节 UA 决策 |
| 站内相对播放地址 | 不支持 | 只接受 `https://` 绝对直链；http 直链、站内相对地址都给明确提示（`ACCEPTANCE.md` §1.2） |
| 首页推荐/收藏/直播/短剧/多源换源/特殊源 | 不支持 | 首版只做一条路径 |
| 后台音频、画中画、通知栏控制 | 不支持 | 需要平台生命周期与媒体会话 |
| 明文 HTTP 站点 / HTTP 直链 | **不支持（首轮 HTTPS-only）** | 站点地址、播放直链都只接受 `https://`；`http://` 明确拒绝、不改写、不降级（`ACCEPTANCE.md` §1）。不添加 `usesCleartextTraffic`/`networkSecurityConfig`；MyGo 生成的清单默认值需 CI/审核侧确认 |
| 站点"无 PASSWORD"开放模式 | 不支持 | `/api/login` 在该模式下不返回 token，后续接口仍要会话，首版会明确报错 |

已知行为细节：

- 暂停时写播放记录（位置 ≥ 5 秒、时长有效），5 秒内相同位置不重发；`index` 用 1 基，`save_time` 用毫秒，与网页一致。
- 离开播放页（Router 路径不再以 `/play/` 开头）会 `Destroy()` 播放器，避免返回后声音继续。
- 搜索只取一页（`/api/search` 默认），不做分页；结果多时用 `ScrollView` + `Dynamic` 渲染。

---

## 7. 待 QA 用 beta.8 校准的 MyGo API / 配置

以下写法来自官方文档（v1.0.0-beta.8 同期文档）与模板，但**本轮没有工具链，无法编译验证**，QA 首次构建时要逐条确认：

1. `mygo.json` 字段：`name/slug/identifier/version/out/ios.minimumSystemVersion/android.identifier/android.minSdk`（官方 configuration 文档与 `cmd/mygo/template/native/mygo.json.tmpl`）；未使用的 `icon` 未提供，若 CLI 要求图标需补 `resources/icon.png`。
2. `go.mod` 的 `tool github.com/egoist/mygo/cmd/mygo`、`go 1.27.3` 与 `require github.com/egoist/mygo v1.0.0-beta.8`：按 native 模板与 getting-started 文档；**没有 `go.sum`**，QA 需先按 `DEPENDENCIES.md` §3 生成。
3. `ui` API：`ui.NewRouter`/`Router.SystemStack`/`Route.Title`/`Route.Query`；`ui.Show`/`ui.Dynamic`/`ui.Effect`；`ui.Text(func() string)`、`ui.Button(func() string)`、`ui.Textf`；`ui.TextInput(...).Placeholder/Label/Autocorrect/Password/OnSubmit`；`ui.WebView(player)`；`s.Palette.TextMuted/Danger`。
4. `mygo.Secrets`（`ErrSecretNotFound`、`MaxSecretSize`）、`mygo.App.Path(mygo.PathUserData)`。
5. `plugins/videoplayer`：`New(win, source, Options{AutoPlay})`、`State()`、`OnState`、`Play/Pause/Seek/Destroy`；以及它在 Android 上的 HLS 实测。
6. `router.Param` 是否对路径段做 URL 解码（首版 id 只用 `[\w-]`，不受影响）。
7. Android 明文 HTTP：`mygo.json` 的 `android` 段官方字段（identifier/minSdk/versionCode/permissions/keystore/keyAlias/appLinks/adaptiveIcon/splash/extractNativeLibs/abis/v1Signing）里**没有**明文开关；`android:usesCleartextTraffic` 的默认值需审核侧在构建产物里确认。无论结果如何，**我们都不主动打开 cleartext**（见 `ACCEPTANCE.md` §1.3）。

---

## 8. 初始预览版的工具链与 QA 构建记录

本机现状（如实注明）：**Go 未安装、mygo CLI 未安装、本轮未安装任何工具、未编译、未出包**。已确认本机有 Android SDK（NDK `28.2.13676358` / `29.0.13846066`）与 JDK 17（`C:/Program Files/Eclipse Adoptium/jdk-17.0.19.10-hotspot`）。

按官方文档，构建需要：

- **Go 1.27.3 或更高**（`getting-started.md`：Install Go 1.27 or later；下界 1.27.3 来自 mygo v1.0.0-beta.8 自己的 `go` 声明，见 `DEPENDENCIES.md` §1.1），建议用 go1.27.5
- **mygo CLI v1.0.0-beta.8**（`go tool mygo` 按 `go.mod` 的版本运行）
- **Android**：Android Studio 的 SDK、NDK；SDK 在默认位置或 `ANDROID_HOME`，NDK 在 SDK 内或 `ANDROID_NDK_HOME`，JDK 17+（`mobile.md`）
- 原生 UI 不需要 Bun/Vite/`mygo generate`
- **`go.sum` 尚未生成**：本机没有 Go 工具链，生成方案（隔离命令、资源估算、当前阻塞）见 `DEPENDENCIES.md`

建议 QA 顺序（每一步单独跑完再跑下一步，遵守"同一时刻一个重任务"）：

```sh
cd apps/client

# 1) 生成 go.sum（会访问 Go module 代理；命令与判据见 DEPENDENCIES.md §3）
go mod tidy
go mod tidy -diff   # 必须无输出
go mod verify

# 2) 跑纯函数用例（urlcheck_test.go；不需要设备与窗口）
go test ./...

# 3) 检查 SDK/NDK/JDK/设备
go tool mygo doctor

# 4) 桌面冒烟（可选）：能打开窗口、登录、搜索、详情；播放会提示当前平台无播放器
go tool mygo dev

# 5) Android 设备/模拟器
go tool mygo devices
go tool mygo dev -platform android

# 6) 出包（首轮只出 android/amd64，见 ACCEPTANCE.md §2）
go tool mygo build -platform android/amd64
```

产物按官方文档落在 `build/`（`dist/android/<slug>-<version>.apk` 与 `.aab`）——具体路径以 beta.8 实际输出为准，README 不预设。首轮只对 `android/amd64` 的产物作结论（`ACCEPTANCE.md` §2）。

构建失败时请记录：冻结提交、失败步骤、完整命令、关键日志（脱敏，不要贴 token），交回开发返工。

---

### MuMu 安卓自动化回归

在 Windows 的 `apps/client` 目录运行下列命令。用 `adb devices` 核对 x86_64 模拟器的序列号，替换示例中的端口。

```powershell
pwsh -File testdata/android/run.ps1 -Serial 127.0.0.1:16416
```

脚本使用 PowerShell 7.4+、Go、JDK、Android Studio 的 Kotlin 编译器、Android SDK 35、Build Tools 36.0.0、NDK 29.0.13846066 和本机调试签名。可通过 `-Kotlin` 和 `-Ndk` 指定工具路径。

直接在 adb shell 跑 Go 测试时，MyGo 缺少 Android 字体测量和绘制服务。脚本将两项需要本地 HTTP 服务的测试放在 shell 运行，其余用例在无联网权限的临时 APK 中使用项目锁定版本的 MyGo 文字实现。脚本按名称核对全量测试，校验临时包后卸载。日志保存在 `build/ui-*/host.log` 和 `socket.log`。升级 MyGo 时需复核其内部 Android 接口。正式客户端的播放和交互仍需单独验收。

## 9. 负责人真机验收清单（MuMu 模拟器，候选出包后）

前置：使用独立预览包 `com.moontvplus.mygo.preview`，**不要覆盖/清理**正式线 `com.moontvplus.phone`；同一时刻只做一个重任务；安装与启动命令要能取到 PID 并记录结束方式，结束前确认进程消失。一次跑完记录结果，失败就贴报错，不反复重跑。ABI、网络、账号与包隔离的记录要求见 `ACCEPTANCE.md` §5。

| # | 检查 | 期望 |
| --- | --- | --- |
| 1 | 安装预览包并启动 | 应用正常启动，无崩溃；包名显示为 `com.moontvplus.mygo.preview` |
| 2 | 站点地址 + 登录（数据库模式） | 填 `https://站点` + 用户名/密码，进入搜索页，无 token 泄漏到日志 |
| 3 | 站点地址 + 登录（单密码模式） | 用户名留空可登录；若站点未启用 PASSWORD，显示明确提示而不是假成功 |
| 4 | 错误路径：错密码 | 显示站点错误文案（如"密码错误"），不崩溃 |
| 5 | 搜索 | 输入片名返回结果列表；无结果时显示"没有搜索到结果" |
| 6 | 详情 | 标题、来源、年份、类型、集数正确；分集标题与网页一致 |
| 7 | HLS 播放（单独结论） | 点某一集能出画面与声音；`State()` 位置/时长在走；暂停/播放可用。HLS 结论单独一行，MP4 通过不得当 HLS 通过（`ACCEPTANCE.md` §3） |
| 8 | 播放器错误通道 | 若设备解不了该流，界面显示 `State().Error` 文本，而不是黑屏无提示 |
| 9 | 返回与清理 | 系统返回键回详情/搜索；离开播放页后无残留声音 |
| 10 | 播放记录 | 暂停 ≥5 秒后，站点侧该片记录更新（`index` 1 基、`play_time` 秒、`save_time` 毫秒） |
| 11 | 会话持久化 | 杀掉应用重开，仍是已登录状态（token 从 Secrets 读回） |
| 12 | 明文 HTTP 站点（负例） | 填 `http://站点` 应显示「预览版只支持 HTTPS 站点…」并停在登录页，站点侧**无请求**；不得静默改写为 https |
| 13 | HTTP 播放直链（负例） | 若某集返回 `http://` 直链，应显示「预览版只支持 HTTPS 播放地址…」，页面无播放控件 |
| 14 | HTTPS MP4 对照基线 | 与 HLS 分开记录：MP4 通过只证明播放器视图与 `State()` 通路正常（`ACCEPTANCE.md` §3） |

---

## 10. 不确定项（复审重点）

1. `plugins/videoplayer` 在 Android 上对**具体 HLS 流**的兼容性（编码、TS/fMP4、鉴权头）未实测；插件注释只说 HLS among them。
2. `MediaPlayer` 不解码的流只能通过 `State().Error` 报错，首版没有降级/换源路径。
3. `mygo.json` 的 Android 明文 HTTP 开关未知（官方字段表里没有）；`android:usesCleartextTraffic` 默认值需在构建产物里确认，无论结果都不主动打开。
4. 原生 UI 在 MuMu 上的渲染/安全区表现（MyGo 文档说会自动处理安全区）未经本项目实测。
5. `ui.Show` 的分支在详情/播放页只构建一次，如果将来加"重试"按钮，需要换成可重建的结构（当前重试方式是返回再进）。
6. `Router.SystemStack = true` 在 Android 上的标题栏/返回行为按文档实现，未实测。
7. 首版没有 `go.sum`，QA 需按 `DEPENDENCIES.md` §3 生成；离线 CI 需要预热 module 缓存（`GOMODCACHE`）。
8. `auth` cookie 的值直接用登录返回的 token 原串；若某个站点/代理层会把 cookie 值做 `encodeURIComponent`，这里需要跟着编码，尚未实测。

---

## 11. 本轮做了什么 / 没做什么

做了：方案决策、`apps/client/` 源码候选（4 个 Go 文件 + `mygo.json` + `go.mod` + `.gitignore`）、站点 API 客户端、会话存储边界、播放器平台边界、本 README。
第二轮（HTTPS-only 候选）做了：`urlcheck.go`（HTTPS-only 纯函数）+ `urlcheck_test.go`（用例，本轮不执行）、`api.go` 的两道请求前防线与重定向策略、`main.go` 的提示文案与旧地址复核、`ACCEPTANCE.md`、`DEPENDENCIES.md`、`go.mod` 的 `go` 行改为 1.27.3。

没做：编译、`mygo build/dev/doctor`、出包、安装/启动模拟器或设备、截图、浏览器、任何常驻进程；没有新增依赖或工具链；没有触碰当时的 NSH 客户端、电视端或服务端；没有混入 `d8c2b46` 的自适应候选。

**未实测即未声称已验证**：本候选的一切运行结论都以 QA 构建 + 负责人验收为准。

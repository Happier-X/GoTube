# GoTube 的 MyDouyin TVBox 适配层

代码来自 [margbug01/MyDouyin](https://github.com/margbug01/MyDouyin/tree/ce63a428cf4fbb03c6d3b5d3a0dc38506abf4a57/internal/tvbox)，基线为 `ce63a428cf4fbb03c6d3b5d3a0dc38506abf4a57`。Apache 2.0 许可和变更说明见本目录的 LICENSE、NOTICE，分发用声明见 ../../resources/TVBox-NOTICES.txt。

保留上游 internal/tvbox 的 32 个实现文件和 23 个测试文件。依赖独立伴侣配对服务器的 loopback_relay_test.go 未移入。辅助包仅覆盖本次移植需要的依赖，companion 只提供投屏相关接口，plugin 只提供预热逻辑。

## GoTube 调用路径

- 站点继续管理订阅、账号和用户组。客户端根据授权配置创建片源，使用 tvbox/managed.go 中的 Lookup 调用 Client.Search 和 Detail，传输由 GoTube 控制。保留 GoTube 片名、年份、类型核对和失败换线逻辑。
- mytv_script.go 核验 JS 入口，Android 可使用设备已固定的指纹。moejs 仅开放已核验的入口和内置 catvod 模块。每个片源独立保存状态，脚本在客户端进程内执行。Windows 不加载 Android 插件。
- Android 隔离服务按授权配置、片源和插件信息复用 JAR 实例，首次播放结果为空时可补查详情。最多保留 3 个空闲实例，90 秒后回收。每次调用重新分配请求额度。传统 JS 和 DRPY 继续使用 Rhino。
- PlaybackMetadata 解析播放返回值。媒体地址、请求头、备用清晰度和字幕仍须经过 GoTube 校验。字幕按需下载。

## 播放与浏览

tvbox_browse.go 使用上游分类、筛选和推荐数据。tvbox_library.go 复用 BrowseRemote、SearchRemote 和 PlayRemote，入口限免登录公网 HTTPS。Android 在线字幕使用 ManagedSubtitles，Windows 外部播放器复用 DetectExternalPlayers 与 LaunchExternalPlayer。

media 选取同一基线的 internal/media 中 MKV、PGS、FLAC 和 MP4 相关代码，boxes.go 只保留复用到的辅助函数。stream.go 负责单文件回环服务，tvbox_mkv.go 管理播放生命周期。安装 FFmpeg 和 ffprobe 后，`go test ./internal/mytv/media -run TestMKVStream -v` 会生成 20 秒双音轨样片并验证转封装、字幕和解码。

Android 和 Windows 播放页调用 DiscoverCastDevices、CastPlay 和 CastStop。DLNA 仅发送可直接访问的外部 HTTPS 地址。T4 请求由 GoTube 服务端发起，沿用站点的授权和地址校验，未启用客户端直连 T4。

本机点播通过 NetdiskLine 和 MatchesPanApp 匹配网盘线路别名。tvbox_drive.go 和 phone_drive.go 只允许受支持网盘的固定官网与标准分享地址。换源过程中保留本集首个可识别的分享，候选用尽后由用户选择是否打开。Windows 使用系统浏览器登录，用户可以在客户端选择已同步的本机视频。

Android 的网盘登录由 MoonDriveCompanion 在本机独立进程中处理。用户确认本次配对后，官网登录和同一网盘的分享页共用本次独立 WebView 配置。符合条件的视频通过临时只读文件入口交给播放器。没有向片源插件、站点、局域网或外部伴侣导出凭据的接口。上游 quark_auth.go 仅保留为 quark_auth_upstream_test.go，供兼容性测试使用。

Windows 的可选本机 T3 伴侣使用 LocalEngine 和 tvbox_engine.go，仅启用站点授权与本地名单的交集。启动时不启用额外的 Go 代理、自动修复或临时文件清理。Windows 不使用 Android 网盘窗口。站点直播、播放器和后台管理保留 GoTube 现有实现。

tvbox_live.go 通过 LoadLiveSubscription 和 LoadLive 读取 JSON 订阅、远程 M3U 和 TVBox TXT。直播入口复用 decoder.go 的 loadDepots、parseLives 和上游分组去重逻辑。多仓按 urls、storeHouse 顺序合并，自动切换限于顶层仓库。首次自动选择时每仓最多尝试 10 秒，受页面 20 秒总时限和单次 HTTP 请求 5 秒时限约束。每个仓库单独校验公网 HTTPS 地址，外部列表仅在选中后向对应主机发送 GET。禁止降级和重定向，不写入站点频道缓存或观影室。

tvbox_subscriptions.go 按站点和账号创建独立的 tvbox.Store，复用 AddSubscriptionWithUA、SaveState 和 RemoveSubscription。只保存用户明确添加的直播订阅及当前选仓。tvbox_live_relay.go 参考同一上游版本 internal/media/proxy.go 的签名和清单重写逻辑。Windows 直播和 MKV 共用 media.ServeLocal 的回环地址、来源校验和播放结束清理机制。

tvbox_vod_store.go 参考上游 internal/core/tvbox_import_1514.go 和 mode_tvbox_sources.go，复用 ListSubscriptions、SaveInlineConfig、Store 和 loadDepots。校验批次期间只更新内存副本，最终一次保存。每个账号的本机点播配置独立于直播。tvbox_vod_catalog.go 使用上游 Home、Category、Search、Detail 和 PickDefaultRoute。CMS 和 T4 请求限定在选中的公网 HTTPS 接口，只有 T4 的长 extend 可用表单 POST。

tvbox_vod_engines.go 将 T3、JS 和 DRPY 描述与账号下发的插件配置匹配。NewSpiderReader 将上游调用转给受限的 invokeSpider。PlayerResponse 返回原始播放结果，客户端按 parse、jx 和线路标识依次尝试匹配的 JSON 解析器，过滤请求头后交给播放器。本机导入不会授予插件运行权限或更改插件的解析服务。

tvbox_vod_search.go 参考上游 SearchFiltered 和 SearchSites，按本机账号聚合多个订阅。每个结果保留所属仓库、站点、解析器和插件授权。tvbox_vod_recovery.go 在单集内记录已尝试的地址，复用 GoTube 的影片身份、分集匹配和播放进度检查，按候选地址、解析器、本站线路、其他站点的顺序恢复播放。

在 apps/client 执行 `go test ./...`。用 `go test -v ./internal/mytv/tvbox` 查看当前平台跳过的伴侣、Java 和 unidbg 相关测试。

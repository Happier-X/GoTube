# GoTube Android TV

Android TV 端使用 WebView 或 GeckoView 打开 GoTube Web TV 页面，也可通过原生客厅伴侣连接 Windows 或 Docker。

## 客厅伴侣

1. 在同一局域网内启动伴侣，查看它的地址、证书 SHA-256 指纹和 8 位配对码。
2. 在电视首页长按遥控器菜单键，或按蓝色键、键盘 F9。短按菜单键保留原有播放器操作。
3. 输入局域网 IPv4 地址，默认端口 9979，例如 192.168.1.10:9979。逐组核对指纹，完全一致后输入配对码并确认。证书变更时需重新核对和配对。
4. 进入伴侣会自动刷新，也可手动刷新订阅、收藏和历史。进入“可用片源”选择站点查看推荐，或输入片名搜索。打开详情可以收藏、选集和续播。没有可用站点的条目只展示信息。
5. 播放器支持公开 HTTPS 域名直链和 HLS，使用默认 HTTPS 端口。按菜单键可切换到同一集的其他直连线路，按返回键退出播放。直连失败时，在 40 秒重试窗口内优先尝试已配对主机提供的同画质中继，再尝试其他画质、同站同集线路和其他已授权站点的同片同集。网盘和无法唯一匹配的分集不会自动切换。换站后按新站的选集列表连播，进度保存到实际播放的站点。
6. 点播时每 5 秒以及切线、退出时向伴侣保存进度。再次选中同一集或匹配的其他线路时可续播，最后 15 秒不恢复进度。已播完的分集可继续下一集。

7. 播放中长按确认键，或按字幕键、音轨键或黄色键，选择音轨、切换字幕或关闭字幕。片源提供多条外挂字幕时优先选用中文，其次选第一条，支持 SRT、WebVTT 和 ASS/SSA 文本。
8. 在“字幕与音轨”中选择“在线搜索字幕”并确认，伴侣会使用当前影片信息向 every.film 和 subf2m.co 查询。选中结果后由伴侣下载、解压并转换为 WebVTT，切换时可能短暂重新缓冲。换集或解除配对后旧字幕地址失效。
9. 支持扫码的网盘插件可在电视上显示二维码。请用对应网盘 App 扫码并核对授权信息，登录后伴侣会自动重试本集。取消或退出页面可停止等待，同一伴侣引擎一次处理一个扫码任务。插件无法提供二维码时，可在伴侣主机上完成登录并手动重试。

原生伴侣使用 Media3 和 OkHttp。只有经过两端校验的 `Referer` 和 `User-Agent` 可随直链传递。中继使用已配对主机的证书指纹和设备令牌，播放新内容或解除配对后旧中继地址失效。令牌不会发给公网媒体源或字幕服务。公网媒体、字幕、播放列表、分片和密钥请求均校验地址，只允许同域 HTTPS 重定向。首次构建需联网缓存依赖。

Android 6 及以上使用 Android Keystore 加密保存配对凭据和上一次同步的数据。Android 5 或无法使用密钥库的设备仅在当前会话保留配对。断开连接会返回电视首页，已保存的配对可在下次进入时复用。选择“解除配对”会通知伴侣撤销授权并清除本机数据。伴侣离线时可选“仅忘记本机配对”，随后在伴侣上撤销该设备。

本机验证可用 JDK 17 和 org.json 的 JAR 运行以下命令，Windows 下将运行命令的类路径分隔符改为分号。

~~~bash
javac -d build/check -cp "$JSON_JAR" app/src/main/java/com/moontvplus/tv/CompanionClient.java app/src/main/java/com/moontvplus/tv/CompanionPlayback.java tests/CompanionClientTest.java
java -cp "build/check:$JSON_JAR" com.moontvplus.tv.CompanionClientTest
~~~

媒体请求测试使用同一套 JDK 和 org.json。将 Gradle 已缓存的 OkHttp、Okio JVM、Kotlin 标准库 JAR 路径按平台类路径分隔符拼成 `MEDIA_CP` 后运行以下命令。测试使用模拟 DNS 和响应，不连接外网。

    javac -d build/check -cp "build/check:$JSON_JAR:$MEDIA_CP" app/src/main/java/com/moontvplus/tv/CompanionMedia.java tests/CompanionMediaTest.java
    java -cp "build/check:$JSON_JAR:$MEDIA_CP" com.moontvplus.tv.CompanionMediaTest

## 构建参数

- `BASE_URL`: 服务端 Base URL，不需要带 `/tv`，例如 `https://example.com` 或 `http://192.168.1.10:3000`
- `APP_NAME`: Android TV 桌面显示名称
- `VERSION_NAME`: APK 版本名
- `VERSION_CODE`: APK 版本号，整数
- `MIN_SDK`: 最低 Android API，标准版为 `23`（Android 6+），兼容版为 `21`（Android 5+）
- `GECKOVIEW_VERSION`: GeckoView 依赖版本，仅 GeckoView 版本使用，默认 `126.0.20240526221752`

App 启动时会自动打开：

```text
BASE_URL 去掉末尾 / 后 + /tv
```

## 特性

- GitHub Actions 默认构建四个版本：`webview-android6plus`、`webview-android5plus`、`geckoview-android6plus`、`geckoview-android5plus`
- GitHub Actions 未配置签名 secrets 时只构建 debug APK；配置完整签名 secrets 后只构建 release APK
- `webview` 版本使用系统 Android WebView，体积小但依赖设备内置 WebView 版本
- `gecko` 版本自带 GeckoView 浏览器内核，用于旧系统 WebView 无法兼容 Next.js 页面时测试
- 锁定横屏
- 支持 Android TV Launcher
- 允许 HTTP 明文访问
- 允许 HTTPS 页面加载 HTTP 视频/图片等混合内容
- 使用 `public/logo.png` 作为图标来源
- `webview` 版本 User-Agent 追加 `GoTubeAndroidTV WebView`

## 本地构建

```bash
gradle assembleWebviewDebug -PBASE_URL="http://192.168.1.10:3000"
gradle assembleGeckoDebug -PBASE_URL="http://192.168.1.10:3000"
```

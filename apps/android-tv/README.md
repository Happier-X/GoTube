# GoTube Android TV

Android TV 端使用 WebView 或 GeckoView 打开 GoTube Web TV 页面，也可通过原生客厅伴侣连接 Windows 或 Docker。

## 客厅伴侣

1. 在同一局域网内启动伴侣，查看它的地址、证书 SHA-256 指纹和 8 位配对码。
2. 在电视首页长按遥控器菜单键，或按蓝色键、键盘 F9。短按菜单键保留原有播放器操作。
3. 输入局域网 IPv4 地址，默认端口 9979，例如 192.168.1.10:9979。逐组核对指纹，完全一致后输入配对码并确认。证书变更时需重新核对和配对。
4. 进入伴侣会自动刷新，也可手动刷新订阅、收藏和历史。进入“可用片源”选择站点查看推荐，或输入片名搜索。打开详情可以收藏、选集和续播。没有可用站点的条目只展示信息。
5. 播放器支持可由系统解码的公开 HTTPS 域名直链，使用默认 HTTPS 端口。播放时每 30 秒以及退出播放时向伴侣上报进度。按返回键退出播放。

Android 6 及以上使用 Android Keystore 加密保存配对凭据和上一次同步的数据。Android 5 或无法使用密钥库的设备仅在当前会话保留配对。断开连接会返回电视首页，已保存的配对可在下次进入时复用。选择“解除配对”会通知伴侣撤销授权并清除本机数据。伴侣离线时可选“仅忘记本机配对”，随后在伴侣上撤销该设备。

本机验证可用 JDK 17 和 org.json 的 JAR 运行以下命令，Windows 下将运行命令的类路径分隔符改为分号。

~~~bash
javac -d build/check -cp "$JSON_JAR" app/src/main/java/com/moontvplus/tv/CompanionClient.java app/src/main/java/com/moontvplus/tv/CompanionPlayback.java tests/CompanionClientTest.java
java -cp "build/check:$JSON_JAR" com.moontvplus.tv.CompanionClientTest
~~~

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

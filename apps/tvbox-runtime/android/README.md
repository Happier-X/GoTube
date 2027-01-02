# 站长端 Android Guard 运行服务

服务只部署在站长的专用安卓环境。用户在 GoTube 登录后选择站点搜索，无需额外安装、导入或授权。用户自行添加的「本机订阅」仍由客户端处理。

## 运行边界

- 一个实例只装一份经过站长审核、固定 SHA-256 的 Android JAR。服务校验指纹后调用该包自己的 Init 和 Spider，插件使用独立应用的缓存目录和系统原生库加载机制。
- **只使用专用、可重置的 ARM 安卓环境**。按插件需要限制外网和内网访问，禁止访问云元数据、管理服务和个人数据。运行服务拥有自身的应用存储和联网权限，不继承手机插件进程的域名限制。不要登录私人账号、挂载服务端密钥或安装到用户设备。不同信任来源不要共用环境。
- 仅接受本机 ADB shell 或 root 转发到 LocalServerSocket 的请求。映射中包含随机令牌。勿公开 ADB 或转发端口，勿分发服务 APK、private 目录和构建目录。默认服务端与 ADB 在同一台机器。Cloudflare Worker 无法访问本机回环地址，需另设受保护的 HTTPS 网关，只转发给 GoTube 站点。
- 服务使用前台 Activity，需保持运行，重启后重新启动并恢复端口转发。插件须支持公开的 CatVod 初始化接口，并返回设备可访问的直连媒体地址。未提供本地媒体代理。更换插件版本时重建专用环境和映射。

## 管理员部署

1. 在 GoTube 管理页导入订阅并批准插件。仅将后台配置中对应的一条 TVBoxSubscriptions 记录另存为本地文件，保留 keys 和 android。不要复制整站配置。手动审核插件包及其来源。手机首次信任的版本不能用于这个服务。
2. 使用 Node.js 24、JDK 17、Android SDK 36、Gradle 9.1，在当前目录执行下列命令。项目已构建过 Android 客户端时也可用 ../../client/.mygo/android/gradlew 代替 gradle。

```sh
node prepare.mjs /secure/subscription.json /secure/provider.jar 9978
gradle assembleRelease
```

3. 按 Android 发布流程用独立的站长密钥签名 release APK，安装到专用安卓环境。以下命令在已选择对应设备的 ADB 环境执行。

```sh
adb install -r /secure/GoTubeGuardHost-signed.apk
adb shell am start -n dev.gotube.guardhost/.HostActivity
adb forward tcp:9978 localabstract:gotube.guard.v1
```

4. 确认屏幕显示服务已启动。将 private/runtimes.json 的内容合并到 GoTube 服务端的 TVBOX_RUNTIMES 环境变量，保留原有其他绑定。重启服务端并刷新账号片源。每次重新生成配置会更新令牌，需同步更新映射。撤销时删除对应映射，重启站点并关闭运行服务。

## 离线验收

Node 可执行 `node --test prepare.test.mjs` 验证配置。另用干净工作目录运行以下 Windows 测试。先构建 Android 客户端，配置 JAVA_HOME、ANDROID_HOME、Node 24、NDK 28.2.13676358。测试包只包含仓库自制的 JNI 库和模拟分集，不联网取片。请使用专用测试机。x86_64 模拟器将 Arch 改为 x86_64。

```powershell
./fixture/build.ps1 -Arch aarch64
../../client/.mygo/android/gradlew.bat assembleDebug
adb install -r build/outputs/apk/debug/GoTubeGuardHost-debug.apk
adb shell am start -n dev.gotube.guardhost/.HostActivity
adb forward tcp:9978 localabstract:gotube.guard.v1
node verify.mjs
```

返回 GUARD_JNI_SMOKE_OK 表示自建库加载、搜索、详情和播放地址解析均成功。测试地址是占位地址，不能证明真实片源可播放。

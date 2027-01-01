# Android TVBox 音频解码

`libgotube_audio.so` 将未修改的 FFmpeg 8.1.4 的 libavcodec 和 libavutil 与 JNI 适配代码链接。FFmpeg 采用 LGPL 2.1 或更高版本。源码地址、许可及 MyDouyin 改动说明随包提供，见 [第三方声明](../../resources/TVBox-NOTICES.txt) 和 [LGPL](../../resources/FFmpeg-LGPL-2.1.txt)。

## 重建与替换

在 `apps/client` 下设置 `ANDROID_NDK_HOME` 后执行 `bash internal/boxaudio/build.sh`。已验证的工具链为 NDK 28.2.13676358、API 26、Git Bash、MSYS GNU Make 4.4.1。需有 tar、curl、sha256sum 或 shasum。构建脚本从 FFmpeg 官方下载固定版本并校验，设置 `FFMPEG_SRC` 可以改用自己的源码目录。脚本为 arm64-v8a 和 x86_64 生成独立的 16 KB 对齐共享库。MP2 单独由 Kotlin 解码。

替换共享库后，把 `mygo-plugin.json` 中对应文件的 sha256 更新为新文件的小写 SHA-256。运行 `go run ./internal/boxaudio/prepare.go`，再按应用构建流程打包、签名并安装。该命令从本地检出内容填充 MyGo 的本机缓存。发布新库时，将下载地址指向包含这些文件的固定提交，便于直接调用 MyGo CLI 的用户获取。

## 验证

- `go run ./internal/boxaudio/prepare.go <APK路径> <AAB路径>` 逐个核验包内两个 ABI 的库。
- `testdata/moonbox/run-mp2.ps1` 使用本机 Gradle 缓存和 Android SDK，验证 MP2 合成信号、重置和损坏帧。
- `testdata/moonbox/run-ffmpeg.ps1 -FFmpegHome <Windows共享版FFmpeg开发包目录> -Zig <zig.exe路径>` 使用 JDK 17、Zig 0.14.1 和 FFmpeg 8.1。开发包包含 bin、lib、include。脚本将相同 JNI 源码编成宿主机 DLL，用合成信号验证 AC-3、E-AC-3、DTS、TrueHD、FLAC、5.1 声道混合和解码重置。
- 真机验证应包含多音轨 MKV、IPTV、离线文件、跳转、切换音轨、软解后暂停与恢复。宿主机测试不覆盖 Android 音频输出设备和实际 Media3 选轨。

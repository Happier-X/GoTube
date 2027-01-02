# Run from apps/tvbox-runtime/android after building the GoTube Android client.
param([ValidateSet("aarch64","x86_64")][string]$Arch="aarch64")
$ErrorActionPreference="Stop"
function Invoke-GuardBuildTool {
    param([string]$Tool)
    & $Tool @args
    if ($LASTEXITCODE) { throw "$Tool failed with $LASTEXITCODE" }
}
if (Test-Path private/assets) { throw "Use a fresh checkout for the fixture" }
$classes="../../client/.mygo/android/mygo/build/tmp/kotlin-classes/release"
$plat="$env:ANDROID_HOME/platforms/android-36/android.jar"
$clang="$env:ANDROID_HOME/ndk/28.2.13676358/toolchains/llvm/prebuilt/windows-x86_64/bin/clang.exe"
New-Item -ItemType Directory -Force -Path build/demo/assets,build/demo/classes | Out-Null
Invoke-GuardBuildTool $clang "--target=${Arch}-linux-android29" -shared -fPIC fixture/fixture.c -o build/demo/assets/fixture.so
Invoke-GuardBuildTool javac -encoding UTF-8 --release 8 -cp "$plat;$classes" -d build/demo/classes fixture/Init.java fixture/DemoGuard.java
Invoke-GuardBuildTool "$env:ANDROID_HOME/build-tools/35.0.0/d8.bat" --lib $plat --min-api 29 --classpath $classes --output build/demo.jar build/demo/classes/com/github/catvod/spider/Init.class build/demo/classes/com/github/catvod/spider/DemoGuard.class
Invoke-GuardBuildTool jar uf build/demo.jar -C build/demo assets/fixture.so
Invoke-GuardBuildTool node fixture/demo.mjs
Invoke-GuardBuildTool node prepare.mjs build/demo.json build/demo.jar

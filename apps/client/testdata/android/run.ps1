# From apps/client with Go on PATH:
# pwsh -File testdata/android/run.ps1 -Serial 127.0.0.1:16416
# Uses a fresh, test-only APK on an x86_64 emulator. No GoTube app data is used.
[CmdletBinding()]
param(
    [Parameter(Mandatory)][string]$Serial,
    [string]$Kotlin = 'C:/Program Files/Android/Android Studio/plugins/Kotlin/kotlinc',
    [string]$Ndk = "$env:ANDROID_HOME/ndk/29.0.13846066"
)
#Requires -Version 7.4
$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $true
$sdk = $env:ANDROID_HOME
$android = "$sdk/platforms/android-35/android.jar"
$id = [guid]::NewGuid().ToString('N')
$package = "dev.gotube.tests.t$id"
$remote = "/data/local/tmp/gotube-$id"
$sockets = '^Test(CatalogContracts|APIClientLANHTTPByChannel)$'
$oldEnv = @{}
foreach ($name in 'PATH','GOOS','GOARCH','CGO_ENABLED','CC','CXX') {
    $oldEnv[$name] = [Environment]::GetEnvironmentVariable($name)
}
Push-Location "$PSScriptRoot/../.."
try {
    $env:PATH = "$Ndk/toolchains/llvm/prebuilt/windows-x86_64/bin;$sdk/platform-tools;$sdk/build-tools/36.0.0;$env:JAVA_HOME/bin;$env:PATH"
    if ((adb -s $Serial shell getprop ro.product.cpu.abi).Trim() -ne 'x86_64') {
        throw 'Select an x86_64 emulator.'
    }
    $env:GOOS = 'android'
    $env:GOARCH = 'amd64'
    $env:CGO_ENABLED = '1'
    $env:CC = 'clang.exe --target=x86_64-linux-android29'
    $env:CXX = 'clang++.exe --target=x86_64-linux-android29'
    $out = (New-Item -ItemType Directory -Path "build/ui-$id").FullName
    New-Item -ItemType Directory "$out/lib/x86_64","$out/assets" | Out-Null
    Copy-Item render/fixture.ass "$out/assets"
    $mygo = go list -m -f '{{.Dir}}' github.com/egoist/mygo
    $src = "$mygo/internal/mobile/android/mygo/src/main/java/dev/mygo"
    $overlay = @{ (Join-Path $PWD 'mygo_host_test.go') = "$PSScriptRoot/host_test.go" }
    @{ Replace = $overlay } | ConvertTo-Json | Set-Content "$out/overlay.json" -Encoding utf8NoBOM
    go test -c -o "$out/client.test" .
    go test -overlay "$out/overlay.json" -buildmode=c-shared -c -o "$out/lib/x86_64/libclienttests.so" .

    # Use the Android test binary itself as the inventory, including platform-only tests.
    adb -s $Serial shell mkdir $remote
    try {
        adb -s $Serial push "$out/client.test" "$remote/client.test"
        $cmd = "cd $remote && chmod 700 client.test && export TMPDIR=$remote HOME=$remote && ./client.test"
        $expected = @(adb -s $Serial shell "$cmd -test.list '^Test'" | Where-Object { $_ -match '^Test' })
        adb -s $Serial shell "$cmd -test.v -test.timeout=60s -test.run '$sockets'" > "$out/socket.log"
    } finally {
        adb -s $Serial shell "rm -f $remote/client.test && rmdir $remote"
    }

    # D8 36 supports Kotlin metadata through 2.2. Use a cached matching stdlib when available.
    $gradle = $env:GRADLE_USER_HOME ?? "$HOME/.gradle"
    $cache = "$gradle/caches/modules-2/files-2.1/org.jetbrains.kotlin/kotlin-stdlib/2.2.21"
    $stdlib = (Get-ChildItem $cache -Recurse -Filter kotlin-stdlib-2.2.21.jar -ErrorAction SilentlyContinue |
        Select-Object -First 1).FullName ?? "$Kotlin/lib/kotlin-stdlib.jar"
    & "$Kotlin/bin/kotlinc.bat" "$src/Wire.kt" "$src/Text.kt" "$PSScriptRoot/TestHost.kt" -language-version 2.2 -classpath $android -d "$out/host.jar"
    Set-Location $out
    d8.bat --lib $android --min-api 29 --output dex.jar host.jar $stdlib
    jar xf dex.jar classes.dex
    @"
<manifest xmlns:android="http://schemas.android.com/apk/res/android" package="$package">
  <uses-sdk android:minSdkVersion="29" android:targetSdkVersion="35"/>
  <application android:debuggable="true" android:testOnly="true" android:extractNativeLibs="true"/>
  <instrumentation android:name="dev.mygo.TestHost" android:targetPackage="$package"/>
</manifest>
"@ | Set-Content AndroidManifest.xml -Encoding ascii
    aapt2 link -I $android --manifest AndroidManifest.xml -A assets -o base.apk
    jar uf base.apk classes.dex lib
    zipalign -f 4 base.apk ready.apk
    apksigner.bat sign --ks "$HOME/.android/debug.keystore" --ks-pass pass:android --key-pass pass:android --out test.apk ready.apk
    adb -s $Serial install -t test.apk
    try {
        adb -s $Serial shell "am instrument -w -e sockets '$sockets' $package/dev.mygo.TestHost"
        adb -s $Serial shell run-as $package cat files/tests.log > host.log
    } finally {
        $base = (adb -s $Serial shell pm path $package).Trim().Replace('package:', '')
        if ($base -notmatch '^/data/app/[-~A-Za-z0-9_=/+.]+/base.apk$' -or !$base.Contains($package) -or
            (adb -s $Serial shell sha256sum $base).Split(' ')[0] -ne (Get-FileHash test.apk).Hash) {
            throw "Cannot verify temporary APK $package. Left installed."
        }
        adb -s $Serial uninstall $package
    }
    $passed = @(Get-Content socket.log,host.log | ForEach-Object {
        if ($_ -match '^--- PASS: (Test\S+) ') { $Matches[1] }
    })
    Write-Host "$($passed.Count)/$($expected.Count) passed. Logs in $out"
    $difference = Compare-Object $expected $passed
    if (!$expected.Count -or $difference -or (Get-Content host.log -Tail 1) -ne 'GOTUBE_TEST_EXIT 0') {
        $difference | Format-Table
        Select-String '^--- FAIL:|^panic:' host.log
        throw 'Android test suite incomplete or failed.'
    }
    # Keep both test logs. Repeated runs should not accumulate large binaries.
    Remove-Item -LiteralPath 'client.test','lib/x86_64/libclienttests.so','base.apk','ready.apk','test.apk','classes.dex','dex.jar','host.jar'
} finally {
    Pop-Location
    foreach ($name in $oldEnv.Keys) { [Environment]::SetEnvironmentVariable($name, $oldEnv[$name]) }
}

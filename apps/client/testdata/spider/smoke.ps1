# Build the debug APK with build-android.ps1 first. Use a disposable emulator.
param([Parameter(Mandatory)][ValidatePattern('^(emulator-[0-9]+|127\.0\.0\.1:[0-9]{1,5})$')][string]$Serial)
$ErrorActionPreference = 'Stop'
$client = (Resolve-Path (Join-Path $PSScriptRoot '../..')).Path
$plat = Join-Path $env:ANDROID_HOME 'platforms/android-35/android.jar'
$tools = Join-Path $env:ANDROID_HOME 'build-tools/35.0.0'
$compiled = Join-Path $client '.mygo/android/mygo/build'
$kotlinClasses = Join-Path $compiled 'tmp/kotlin-classes/release'
$javaClasses = Join-Path $compiled 'intermediates/javac/release/compileReleaseJavaWithJavac/classes'
$out = Join-Path $client 'build/spider-smoke'
New-Item -Force -ItemType Directory -Path "$out/assets", "$out/classes" | Out-Null
function Invoke-SpiderTool {
    param([string]$Tool)
    & $Tool @args
    if ($LASTEXITCODE) { throw "$Tool failed with $LASTEXITCODE" }
}
Invoke-SpiderTool "$env:JAVA_HOME/bin/javac.exe" -encoding UTF-8 --release 8 -cp "$plat;$kotlinClasses;$javaClasses" -d "$out/classes" "$PSScriptRoot/Probe.java" "$PSScriptRoot/Example.java" "$PSScriptRoot/Init.java" "$PSScriptRoot/Proxy.java"
Invoke-SpiderTool "$tools/d8.bat" --lib $plat --min-api 29 --classpath $kotlinClasses --output "$out/assets/fixture.jar" "$out/classes/com/github/catvod/spider/Example.class" "$out/classes/com/github/catvod/spider/Init.class" "$out/classes/com/github/catvod/spider/Proxy.class"
New-Item -Force -ItemType Directory -Path "$out/data/assets" | Out-Null
[IO.File]::WriteAllText("$out/data/assets/fixture.txt", "1")
foreach ($suffix in 'guard','so') {
    [IO.File]::WriteAllText("$out/data/assets/fixture.$suffix", "1")
}
Invoke-SpiderTool "$env:JAVA_HOME/bin/jar.exe" uf "$out/assets/fixture.jar" -C "$out/data" assets/fixture.txt -C "$out/data" assets/fixture.guard -C "$out/data" assets/fixture.so
Invoke-SpiderTool "$env:JAVA_HOME/bin/javac.exe" -encoding UTF-8 --release 8 -cp "$plat;$kotlinClasses" -d "$out/classes" "$PSScriptRoot/HostExample.java"
Invoke-SpiderTool "$tools/d8.bat" --lib $plat --min-api 29 --classpath $kotlinClasses --output "$out/assets/host.jar" "$out/classes/com/github/catvod/spider/HostExample.class"
Invoke-SpiderTool "$tools/d8.bat" --lib $plat --min-api 29 --classpath $javaClasses --output $out "$out/classes/dev/mygo/Probe.class"
Push-Location $out
try {
    Invoke-SpiderTool "$tools/aapt.exe" package -f -M "$PSScriptRoot/AndroidManifest.xml" -A assets -I $plat -F probe.apk
    Invoke-SpiderTool "$tools/aapt.exe" add probe.apk classes.dex
    Invoke-SpiderTool "$tools/apksigner.bat" sign --ks "$env:USERPROFILE/.android/debug.keystore" --ks-pass pass:android --out test.apk probe.apk
    $apk = Get-ChildItem "$client/build/preview/android/*.apk" | Sort-Object LastWriteTime -Descending | Select-Object -First 1
    if (!$apk -or (adb -s $Serial shell getprop sys.boot_completed) -ne '1') {throw 'Preview build or running emulator missing'}
    Invoke-SpiderTool adb -s $Serial install --no-incremental -r $apk.FullName
    Invoke-SpiderTool adb -s $Serial install --no-incremental -r test.apk
    $result = Invoke-SpiderTool adb -s $Serial shell am instrument -w dev.mygo.gotubespidertest/dev.mygo.Probe
    $result
    if (!($result -match 'SPIDER_SMOKE_OK')) {throw 'Spider smoke test failed'}
} finally { Pop-Location }

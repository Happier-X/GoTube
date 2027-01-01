# Uses the local Android Gradle cache. No Gradle build or Android runtime required.
param(
    [string]$GradleHome = "$env:TEMP/gotube-sdk/gradle",
    [string]$AndroidJar = "$env:TEMP/gotube-bars/sdk/platforms/android-36/android.jar",
    [string]$Java = "$env:TEMP/gotube-bars/jdk17.0.21_1/bin/java.exe"
)
$ErrorActionPreference = 'Stop'
function Find-CachedJar([string]$Pattern) {
    $jar = Get-Item "$GradleHome/caches/$Pattern" -ErrorAction SilentlyContinue | Select-Object -First 1
    if (!$jar) { throw "Missing Gradle cache entry $Pattern" }
    $jar.FullName
}
$modules = 'modules-2/files-2.1'
$stdlib = Find-CachedJar "$modules/org.jetbrains.kotlin/kotlin-stdlib/2.2.21/*/*.jar"
$compiler = @(
    $stdlib
    Find-CachedJar "$modules/org.jetbrains.kotlin/kotlin-compiler-embeddable/2.2.21/*/*.jar"
    Find-CachedJar "$modules/org.jetbrains.kotlinx/kotlinx-coroutines-core-jvm/1.8.0/*/*.jar"
    Find-CachedJar "$modules/org.jetbrains.kotlin/kotlin-reflect/1.6.10/*/*.jar"
    Find-CachedJar "$modules/org.jetbrains/annotations/13.0/*/*.jar"
) -join ';'
$jars = @{}
foreach ($path in [IO.Directory]::EnumerateFiles("$GradleHome/caches/9.1.0/transforms", "*-api.jar", [IO.SearchOption]::AllDirectories)) {
    $jars[[IO.Path]::GetFileName($path)] = $path
}
$api = @(
    $stdlib
    (Get-Item $AndroidJar).FullName
    $jars["annotation-experimental-1.4.1-api.jar"]
    foreach ($module in 'common','decoder','exoplayer') {
        $jars["media3-$module-1.5.1-api.jar"]
    }
) -join ';'
$out = Join-Path $env:TEMP "mp2-$([guid]::NewGuid()).jar"
try {
    & $Java -cp $compiler org.jetbrains.kotlin.cli.jvm.K2JVMCompiler -no-stdlib -no-reflect -classpath $api -d $out "$PSScriptRoot/../../Mp2AudioRenderer.kt" "$PSScriptRoot/Mp2Audio1535Test.kt"
    if ($LASTEXITCODE) { throw 'MP2 compilation failed' }
    & $Java -cp "$out;$stdlib" dev.mygo.Mp2Audio1535TestKt
    if ($LASTEXITCODE) { throw 'MP2 regression failed' }
} finally {
    if (Test-Path -LiteralPath $out) { Remove-Item -LiteralPath $out }
}

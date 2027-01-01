# Windows host smoke test using a shared FFmpeg 8.1 SDK, Zig and JDK 17.
param(
    [Parameter(Mandatory=$true)][string]$FFmpegHome,
    [string]$Zig = 'zig',
    [string]$Jdk = $env:JAVA_HOME
)
$ErrorActionPreference = 'Stop'
$root = (Resolve-Path "$PSScriptRoot/../..").Path
$out = "$root/build/audio-host"
New-Item -ItemType Directory -Force $out | Out-Null
$oldPath = $env:Path
try {
    $env:Path = "$FFmpegHome/bin;$Jdk/bin;$oldPath"
    & $Zig cc -target x86_64-windows-gnu -shared -O2 "-I$Jdk/include" "-I$Jdk/include/win32" "-I$FFmpegHome/include" `
        "$root/internal/boxaudio/src/gotube_audio.c" "$FFmpegHome/lib/libavcodec.dll.a" "$FFmpegHome/lib/libavutil.dll.a" -o "$out/audio.dll"
    if ($LASTEXITCODE) { throw 'JNI build failed' }
    javac -d $out "$PSScriptRoot/FfmpegAudio.java"
    if ($LASTEXITCODE) { throw 'Java build failed' }
    foreach ($case in 'ac3','eac3','dca','truehd','flac','ac3-5.1') {
        $codec = $case.Split('-')[0]
        $channels = 2
        $signal = 'aevalsrc=0.4*sin(2*PI*997*t)|0.2*sin(2*PI*503*t):s=48000:d=0.5'
        if ($case -eq 'ac3-5.1') {
            $channels = 6
            $signal = 'aevalsrc=0.4*sin(2*PI*997*t)|0|0.2*sin(2*PI*503*t)|0|0|0:s=48000:d=0.5:c=5.1'
        }
        $format = if ($codec -eq 'dca') { 'dts' } else { $codec }
        $file = "$out/test.$format"
        ffmpeg -nostdin -v error -y -f lavfi -i $signal `
            -c:a $codec -strict -2 -f $format $file
        if ($LASTEXITCODE) { throw "Encode $codec" }
        $data = ffprobe -v error -f $format -show_packets -show_entries packet=pos,size -of json $file | ConvertFrom-Json
        if ($LASTEXITCODE -or !$data.packets) { throw "Packetize $codec" }
        $data.packets | ForEach-Object { "$($_.pos) $($_.size)" } | Set-Content -Encoding ascii "$file.idx"
        java -cp $out dev.mygo.FfmpegAudio "$out/audio.dll" $codec $file "$file.idx" $channels
        if ($LASTEXITCODE) { throw "Decode $codec" }
    }
} finally {
    $env:Path = $oldPath
}

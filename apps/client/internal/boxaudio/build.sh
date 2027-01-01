#!/usr/bin/env bash
# Adapted from MyDouyin b832a7eb scripts/build-android-tv-audio.sh (Apache-2.0).
# Run in bash with GNU make, curl, tar and Android NDK r28c or later.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
work="$here/../../build/boxaudio"
mkdir -p "$work"
ndk=${ANDROID_NDK_HOME:?Set ANDROID_NDK_HOME to an installed NDK}
case "$(uname -s)" in
  Linux) host=linux-x86_64 ;;
  Darwin) host=darwin-x86_64 ;;
  MINGW*|MSYS*) host=windows-x86_64; ndk=$(cygpath -u "$ndk") ;;
  *) echo 'Unsupported build host' >&2; exit 1 ;;
esac
export PATH="$ndk/toolchains/llvm/prebuilt/$host/bin:$PATH"
src="${FFMPEG_SRC:-}"
if [[ -z "$src" ]]; then
    tarball="$work/ffmpeg-8.1.4.tar.xz"
    [[ -f "$tarball" ]] || curl -fSL https://ffmpeg.org/releases/ffmpeg-8.1.4.tar.xz -o "$tarball"
    sha=8155bdaf6640bfcec206d543a152832d1737a225eb64edf7d9e4f912f0f04bac
    if command -v sha256sum >/dev/null; then hash=sha256sum; else hash='shasum -a 256'; fi
    echo "$sha  $tarball" | $hash -c -
    tar -xf "$tarball" -C "$work"
    src="$work/ffmpeg-8.1.4"
fi
src=$(cd "$src" && pwd)
for arch in aarch64 x86_64; do
    flags=()
    target=arm64
    if [[ $arch == x86_64 ]]; then target=amd64; flags+=(--disable-x86asm); fi
    if [[ $host == windows-x86_64 ]]; then flags+=("--host-cc=clang --target=x86_64-linux-android26"); fi
    dir=$(mktemp -d "$work/$arch.XXXXXX")
    out="$here/android-$target"
    mkdir -p "$out"
    cc=(clang "--target=$arch-linux-android26")
    (
        cd "$dir"
        bash "$src/configure" --target-os=android --arch="$arch" --enable-cross-compile "${flags[@]}" \
            --cc="${cc[*]}" --ar=llvm-ar --ranlib=llvm-ranlib --nm=llvm-nm --strip=llvm-strip \
            --enable-pic --enable-static --disable-shared --enable-small \
            --disable-everything --disable-autodetect --disable-programs --disable-doc --disable-network \
            --disable-avdevice --disable-avformat --disable-avfilter --disable-swscale --disable-swresample \
            --enable-decoder=ac3,eac3,dca,truehd,mlp,flac
        grep -q '^#define FFMPEG_LICENSE "LGPL' config.h
        make -j"${JOBS:-8}" libavcodec/libavcodec.a libavutil/libavutil.a
    )
    "${cc[@]}" -shared -fPIC -Os -Wall -Werror -fvisibility=hidden -I"$src" -I"$dir" \
        -Wl,--gc-sections,--exclude-libs,ALL,-Bsymbolic,-z,max-page-size=16384,--no-undefined,-soname,libgotube_audio.so \
        -s -o "$out/libgotube_audio.so" "$here/src/gotube_audio.c" \
        "$dir/libavcodec/libavcodec.a" "$dir/libavutil/libavutil.a" -lm
done

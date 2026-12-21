#!/bin/bash
# 构建安卓 APK（不依赖 Gradle，直接用 SDK 工具链）
set -e

cd "$(dirname "$0")"
HERE="$(pwd)"
ROOT="$(cd ../.. && pwd)"
SDK="${ANDROID_SDK_ROOT:-$HOME/android-sdk}"
BT="$SDK/build-tools/36.0.0"
PLATFORM="$SDK/platforms/android-34/android.jar"
JH="${JAVA_HOME:-$HOME/Downloads/myjava/Contents/Home}"
JAVAC="$JH/bin/javac"
KEYTOOL="$JH/bin/keytool"

[ -x "$BT/aapt2" ] || { echo "找不到 Android build-tools：$BT"; exit 1; }
[ -f "$PLATFORM" ] || { echo "找不到 android.jar：$PLATFORM"; exit 1; }

echo "==> 1/7 生成图标"
python3 gen_icon.py

echo "==> 2/7 拷贝界面"
mkdir -p assets
cp "$ROOT/总控台/index.html" assets/index.html

echo "==> 3/7 aapt2 编译资源"
rm -rf build
mkdir -p build/gen build/obj build/dex
"$BT/aapt2" compile --dir res -o build/res.zip
"$BT/aapt2" link -o build/base.apk -I "$PLATFORM" \
  --manifest AndroidManifest.xml -R build/res.zip \
  --java build/gen -A assets \
  --min-sdk-version 21 --target-sdk-version 34 --auto-add-overlay

echo "==> 4/7 javac 编译 Java"
find src build/gen -name "*.java" > build/sources.txt
"$JAVAC" -source 8 -target 8 -bootclasspath "$PLATFORM" -encoding UTF-8 \
  -nowarn -d build/obj @build/sources.txt 2>&1 | grep -v "bootstrap class path" || true

echo "==> 5/7 d8 转 dex"
find build/obj build/gen -name "*.class" > build/classes.txt
"$BT/d8" --release --min-api 21 --lib "$PLATFORM" --output build/dex @build/classes.txt

echo "==> 6/7 打包 + 对齐"
cp build/base.apk build/unsigned.apk
( cd build/dex && zip -q -j ../unsigned.apk classes.dex )
"$BT/zipalign" -f -p 4 build/unsigned.apk build/aligned.apk

echo "==> 7/7 签名"
if [ ! -f keystore.jks ]; then
  "$KEYTOOL" -genkeypair -v -keystore keystore.jks -alias vnet \
    -keyalg RSA -keysize 2048 -validity 10000 \
    -storepass vnet123456 -keypass vnet123456 \
    -dname "CN=Vnet Console, OU=DIY, O=Dianee, L=Beijing, ST=Beijing, C=CN" >/dev/null 2>&1
fi
mkdir -p "$ROOT/dist"
OUT="$ROOT/dist/虚拟网总控台-android.apk"
"$BT/apksigner" sign --ks keystore.jks --ks-pass pass:vnet123456 --key-pass pass:vnet123456 \
  --out "$OUT" build/aligned.apk
"$BT/apksigner" verify --print-certs "$OUT" | head -4
ls -lh "$OUT"
echo "完成：$OUT"

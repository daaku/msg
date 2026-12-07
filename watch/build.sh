#!/bin/sh
# Builds build/msg-watch.apk with the bare SDK tools: no Gradle, no dependencies.
#   ./build.sh            build
#   ./build.sh install    build and adb install -r
set -eu
cd "$(dirname "$0")"

SDK=${ANDROID_HOME:-$HOME/Android/Sdk}
[ -n "${JAVA_HOME:-}" ] || { [ -d "$HOME/Android/jdk" ] && export JAVA_HOME="$HOME/Android/jdk"; }
[ -n "${JAVA_HOME:-}" ] && export PATH="$JAVA_HOME/bin:$PATH"
BT=$SDK/build-tools/$(ls "$SDK/build-tools" | sort -V | tail -1)
JAR=$SDK/platforms/$(ls "$SDK/platforms" | sort -V | tail -1)/android.jar
MIN_SDK=30
TARGET_SDK=36
VERSION_CODE=$(( $(date +%s) / 60 ))
VERSION=$(git describe --always --dirty 2>/dev/null || echo dev)
KS=$HOME/.android/debug.keystore

rm -rf build
mkdir -p build/gen build/classes build/dex

MANIFEST=AndroidManifest.xml
DEBUG=
if [ -n "${MSG_TEST:-}" ]; then # test builds only: plain HTTP, debuggable
  MANIFEST=build/AndroidManifest.xml
  DEBUG=--debug-mode
  sed 's|<application|<application android:usesCleartextTraffic="true"|' AndroidManifest.xml > $MANIFEST
fi

"$BT/aapt2" compile --dir res -o build/res.zip
"$BT/aapt2" link -I "$JAR" --manifest $MANIFEST --java build/gen $DEBUG \
  --min-sdk-version $MIN_SDK --target-sdk-version $TARGET_SDK \
  --version-code "$VERSION_CODE" --version-name "$VERSION" \
  -o build/unsigned.apk build/res.zip

javac -Xlint:all,-options,-serial -Werror --release 17 -classpath "$JAR" -d build/classes $(find src build/gen -name '*.java')
"$BT/d8" --release --min-api $MIN_SDK --lib "$JAR" --output build/dex \
  $(find build/classes -name '*.class')
(cd build/dex && zip -q ../unsigned.apk classes.dex)

if [ ! -f "$KS" ]; then
  mkdir -p "$(dirname "$KS")"
  keytool -genkeypair -keystore "$KS" -storepass android -keypass android \
    -alias androiddebugkey -dname "CN=Android Debug,O=Android,C=US" \
    -keyalg RSA -keysize 2048 -validity 10000 >/dev/null
fi
"$BT/zipalign" -p -f 4 build/unsigned.apk build/aligned.apk
"$BT/apksigner" -J-enable-native-access=ALL-UNNAMED sign --ks "$KS" --ks-pass pass:android --key-pass pass:android \
  --out build/msg-watch.apk build/aligned.apk
rm -f build/msg-watch.apk.idsig
echo "built build/msg-watch.apk ($VERSION, code $VERSION_CODE)"

if [ "${1:-}" = install ]; then
  "${ADB:-$SDK/platform-tools/adb}" install -r build/msg-watch.apk
fi

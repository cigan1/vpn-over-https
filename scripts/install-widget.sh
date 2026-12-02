#!/bin/sh
# Build and install the VPN menu bar widget.
#
# No root is required. The probe reads `netstat -ib` and `ifconfig`, which any
# user can read, so there is no daemon and nothing to run as root.
set -eu

REPO=$(cd "$(dirname "$0")/.." && pwd)
PKG="$REPO/macos/VPNWidget"
APP="$HOME/Applications/VPNWidget.app"
SUPPORT="$HOME/Library/Application Support/VPNWidget"

echo "== build =="
(cd "$REPO" && go build -o "$REPO/client/bin/vpnctl" ./cmd/vpnctl)
(cd "$PKG" && swift build -c release)
BUILT="$PKG/.build/release/VPNWidgetApp"
[ -x "$BUILT" ] || { echo "build produced no binary" >&2; exit 1; }

echo "== bundle =="
mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources" "$SUPPORT"
cp "$BUILT" "$APP/Contents/MacOS/VPNWidgetApp"
cp "$REPO/client/bin/vpnctl" "$APP/Contents/Resources/vpnctl"
chmod 0755 "$APP/Contents/Resources/vpnctl"
cat > "$APP/Contents/Info.plist" <<'PLIST_EOF'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>CFBundleName</key><string>VPNWidget</string>
    <key>CFBundleDisplayName</key><string>VPN</string>
    <key>CFBundleIdentifier</key><string>com.vpnoverhttps.widget.app</string>
    <key>CFBundleExecutable</key><string>VPNWidgetApp</string>
    <key>CFBundlePackageType</key><string>APPL</string>
    <key>CFBundleShortVersionString</key><string>1.0</string>
    <key>CFBundleVersion</key><string>1</string>
    <key>LSMinimumSystemVersion</key><string>14.0</string>
    <key>LSUIElement</key><true/>
    <key>NSHighResolutionCapable</key><true/>
</dict>
</plist>
PLIST_EOF
codesign --force --sign - "$APP" >/dev/null 2>&1 || true

# Any earlier version left running would keep the old binary in memory.
killall VPNWidgetApp 2>/dev/null || true
sleep 1

echo
echo "installed: $APP"
echo "start:  sh $REPO/client/vpn-up.sh   (the widget appears with the tunnel)"
echo "stop:   sh $REPO/client/vpn-down.sh  (the widget exits with it)"

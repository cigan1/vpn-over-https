#!/bin/sh
# Build and install the VPN menu bar widget.
#
# Runs as your normal user and escalates only for the two root-owned pieces:
# the vpnctl binary the daemon executes, and the LaunchDaemon itself. A
# user-writable binary must never be executed as root.
set -eu

REPO=$(cd "$(dirname "$0")/../.." && pwd)
PKG="$REPO/macos/VPNWidget"
SUPPORT="$HOME/Library/Application Support/VPNWidget"
APP="$HOME/Applications/VPNWidget.app"
LABEL=com.vpnoverhttps.widget
PLIST=/Library/LaunchDaemons/$LABEL.plist
BIN=/usr/local/bin/vpnctl

echo "== build =="
(cd "$PKG" && swift build -c release)
BUILT="$PKG/.build/release/VPNWidgetApp"
[ -x "$BUILT" ] || { echo "build produced no binary" >&2; exit 1; }

echo "== app bundle =="
mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources"
cp "$BUILT" "$APP/Contents/MacOS/VPNWidgetApp"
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

echo "== snapshot dir =="
mkdir -p "$SUPPORT"

echo "== producer daemon (needs sudo) =="
sudo install -m 0755 "$REPO/client/bin/vpnctl" "$BIN"
sudo tee "$PLIST" >/dev/null <<PLIST_EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>Label</key><string>$LABEL</string>
    <key>ProgramArguments</key>
    <array>
        <string>$BIN</string>
        <string>status</string>
        <string>--out</string>
        <string>$SUPPORT/vpn.json</string>
        <string>--state</string>
        <string>$SUPPORT</string>
        <string>--expected-egress</string>
        <string>104.131.180.113</string>
    </array>
    <key>StartInterval</key><integer>5</integer>
    <key>RunAtLoad</key><true/>
    <key>StandardErrorPath</key><string>$SUPPORT/producer.err</string>
</dict>
</plist>
PLIST_EOF
sudo chown root:wheel "$PLIST"
sudo launchctl bootout system "$PLIST" 2>/dev/null || true
sudo launchctl bootstrap system "$PLIST"

echo "== launch app =="
killall VPNWidgetApp 2>/dev/null || true
sleep 1
open "$APP" || true
sleep 2
echo
echo "snapshot: $SUPPORT/vpn.json"
[ -f "$SUPPORT/vpn.json" ] && "$BIN" version >/dev/null && echo "producer: running" || echo "producer: no snapshot yet"

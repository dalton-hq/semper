#!/usr/bin/env bash
# Proves what can be proved of the Mac app's signing without Apple (DECISIONS 143, 144).
# Run from the repo root through `make desktop-sign-check`. macOS only.
#
# 1. A throwaway self-signed identity goes into a temporary keychain the way CI
#    imports the Developer ID (.p12, security import, set-key-partition-list).
# 2. macsign.py finds it there, and codesign refuses it: macOS trusts a
#    self-signed certificate only with a trust setting, which needs your password
#    and changes your settings, so the check does not make one.
# 3. So Semper.app is signed the way a release is (every piece inside out, the
#    hardened runtime, the entitlements) by the same script with an ad hoc
#    identity (--check), plus disable-library-validation, which only a signature
#    without a Team ID needs (macsign.py, CHECK_ONLY).
# 4. That app is opened and must show its page and start its daemon.
#
# Leaves alone: the login keychain (the identity lives in a keychain file that is
# deleted at the end, and the search list is put back as it was), the Semper you
# use (the test app gets its own home, a free port, its own browser data and a
# mock keychain), and Apple (nothing is notarized).
set -euo pipefail
cd "$(dirname "$0")/.."            # apps/desktop
APP="$PWD/out/Semper.app"
NAME="Semper Signing Check (throwaway)"
tmp="${TMPDIR:-/tmp}"
WORK=$(mktemp -d "${tmp%/}/semper-sign-check.XXXXXX")   # short: the daemon's socket path must fit 104 bytes
KC="$WORK/check.keychain-db"
PY="${PYTHON:-python3}"
app_pid=""
port=""

# The keychain search list as it is now, to put back if create-keychain adds to it.
searchlist=()
while IFS= read -r line; do
  line="${line#"${line%%[![:space:]]*}"}"; line="${line#\"}"; line="${line%\"}"
  [ -n "$line" ] && searchlist+=("$line")
done < <(security list-keychains -d user)

cleanup() {
  if [ -n "$app_pid" ] && kill -0 "$app_pid" 2>/dev/null; then
    kill "$app_pid" 2>/dev/null || true
    for _ in $(seq 1 40); do kill -0 "$app_pid" 2>/dev/null || break; sleep 0.25; done
    kill -9 "$app_pid" 2>/dev/null || true
  fi
  # The daemon this app started, if Quit did not stop it: only the one on our port.
  if [ -n "$port" ]; then
    for p in $(lsof -t -iTCP:"$port" -sTCP:LISTEN 2>/dev/null); do kill "$p" 2>/dev/null || true; done
  fi
  security delete-keychain "$KC" 2>/dev/null || true
  if [ ${#searchlist[@]} -gt 0 ]; then security list-keychains -d user -s "${searchlist[@]}" 2>/dev/null || true; fi
  rm -rf "${WORK:?}"
}
trap cleanup EXIT
trap 'echo "check-signing: stopped at line $LINENO" >&2' ERR

free_port() { "$PY" -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])'; }
fail() { echo "check-signing: $*" >&2; exit 1; }
unset SEMPER_MAC_SIGN_IDENTITY SEMPER_MAC_KEYCHAIN SEMPER_NOTARY_KEY_PATH SEMPER_NOTARY_KEY_ID SEMPER_NOTARY_ISSUER SEMPER_NOTARY_PROFILE

echo "1. A throwaway identity in a temporary keychain, imported the way CI imports the Developer ID"
cat > "$WORK/cert.cnf" <<CNF
[req]
distinguished_name = dn
x509_extensions = ext
prompt = no
[dn]
CN = $NAME
[ext]
basicConstraints = critical, CA:false
keyUsage = critical, digitalSignature
extendedKeyUsage = critical, codeSigning
CNF
p12_pass=$(openssl rand -hex 16)
kc_pass=$(openssl rand -hex 16)
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -config "$WORK/cert.cnf" \
  -keyout "$WORK/key.pem" -out "$WORK/cert.pem" 2>/dev/null
# 3DES and SHA-1: a PKCS#12 that macOS's security tool imports.
openssl pkcs12 -export -inkey "$WORK/key.pem" -in "$WORK/cert.pem" -name "$NAME" -out "$WORK/id.p12" \
  -passout "pass:$p12_pass" -keypbe PBE-SHA1-3DES -certpbe PBE-SHA1-3DES -macalg sha1
rm -f "$WORK/key.pem"
security create-keychain -p "$kc_pass" "$KC"
security list-keychains -d user -s "${searchlist[@]}"   # if create-keychain added it, take it out again
security set-keychain-settings -lut 3600 "$KC"
security unlock-keychain -p "$kc_pass" "$KC"
security import "$WORK/id.p12" -k "$KC" -P "$p12_pass" -T /usr/bin/codesign -f pkcs12 >/dev/null
security set-key-partition-list -S apple-tool:,apple:,codesign: -s -k "$kc_pass" "$KC" >/dev/null
rm -f "$WORK/id.p12"
security find-identity -p codesigning "$KC" | sed -n 's/^ *[0-9]*) [0-9A-F]* /   /p'

echo "2. macsign.py finds it in that keychain; codesign refuses it, as it refuses any certificate macOS does not trust"
if out=$(SEMPER_MAC_SIGN_IDENTITY="$NAME" SEMPER_MAC_KEYCHAIN="$KC" ./scripts/package-mac.sh 2>&1); then
  echo "$out" | sed 's/^/   /'
  echo "   codesign accepted it: this Mac trusts the throwaway certificate. Signing again with --check anyway."
elif grep -q "no identity found" <<<"$out"; then
  grep -E "^Note:|codesign could not sign" <<<"$out" | sed 's/^/   /'
else
  echo "$out" >&2
  fail "signing with the throwaway identity failed for another reason than trust (above)."
fi
security delete-keychain "$KC"

echo "3. Semper.app signed as a release is, by the same script, with an ad hoc identity (--check)"
./scripts/package-mac.sh --check | sed 's/^/   /'

echo "4. The signature"
codesign -dv --verbose=2 "$APP" 2>&1 | grep -E '^(Identifier|Signature|CodeDirectory)' | sed 's/^/   /'
echo "   entitlements: $(codesign -d --entitlements - --xml "$APP" 2>/dev/null | plutil -convert json -o - -)"
for piece in "Contents/Resources/bin/semper" "Contents/Frameworks/Semper Helper (Renderer).app" "Contents/Frameworks/Electron Framework.framework"; do
  echo "   $piece: $(codesign -dv "$APP/$piece" 2>&1 | grep -o 'flags=[^ ]*')"
done
codesign --verify --deep --strict "$APP" && echo "   codesign --verify --deep --strict: valid"
# Gatekeeper trusts only Apple's Developer ID and notarization: refused here, as expected.
echo "   spctl, refused as expected without Apple: $(spctl -a -vv -t exec "$APP" 2>&1 | tr '\n' ' ')"

echo "5. The signed app opened on its own: own home, free port, own browser data"
home="$WORK/home"
port=$(free_port)
debug=$(free_port)
SEMPER_HOME="$home" SEMPER_PORT="$port" SEMPER_QUIET=1 \
  "$APP/Contents/MacOS/Semper" --user-data-dir="$WORK/data" --use-mock-keychain --remote-debugging-port="$debug" \
  >"$WORK/app.log" 2>&1 &
app_pid=$!
page=""
for _ in $(seq 1 120); do
  kill -0 "$app_pid" 2>/dev/null || { cat "$WORK/app.log" >&2; fail "the signed app quit on its own."; }
  page=$(curl -fsS "http://127.0.0.1:$debug/json/list" 2>/dev/null | "$PY" -c '
import json, sys
for t in json.load(sys.stdin):
    if t.get("type") == "page" and t.get("url", "").startswith("http://127.0.0.1:"):
        print(t["title"] + " at " + t["url"].split("?")[0])
        break' 2>/dev/null || true)
  [[ "$page" == *Semper* ]] && break
  sleep 0.5
done
[[ "$page" == *Semper* ]] || { cat "$WORK/app.log" >&2; fail "the window never showed Semper's page."; }
daemon_pid=$(lsof -t -iTCP:"$port" -sTCP:LISTEN 2>/dev/null | head -1)
[ -n "$daemon_pid" ] || fail "no daemon listens on 127.0.0.1:$port."
daemon_exe=$(ps -o comm= -p "$daemon_pid")
[ "$daemon_exe" = "$APP/Contents/Resources/bin/semper" ] || fail "the daemon on port $port is $daemon_exe, not the one inside the app."
status=$(curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:$port/" || true)
[ "$status" != "000" ] || fail "the daemon does not answer on 127.0.0.1:$port."
[ -S "$home/semper.sock" ] || fail "the daemon made no socket in its home."
if grep -E "page process gone|page failed to load|could not start|semper serve stopped" "$WORK/app.log" >/dev/null; then
  cat "$WORK/app.log" >&2; fail "the app logged a crash, a failed page or a stopped daemon."
fi
renderers=$( (pgrep -f "Semper Helper \(Renderer\).*--user-data-dir=.*$(basename "$WORK")/data" || true) | wc -l | tr -d ' ')
gpu=$( (pgrep -f "Semper Helper.*--type=gpu-process.*--user-data-dir=.*$(basename "$WORK")/data" || true) | wc -l | tr -d ' ')
[ "$renderers" -ge 1 ] || fail "no renderer process runs for the test app."
echo "   window: $page"
echo "   daemon: pid $daemon_pid, Contents/Resources/bin/semper, on 127.0.0.1:$port, its socket in its own home"
echo "   helper processes alive: $renderers renderer, $gpu GPU"
echo "   app log: no crash, no failed page"

echo "6. Quit"
kill "$app_pid"
for _ in $(seq 1 40); do kill -0 "$app_pid" 2>/dev/null || break; sleep 0.25; done
kill -0 "$app_pid" 2>/dev/null && fail "the app did not quit."
app_pid=""
for _ in $(seq 1 20); do kill -0 "$daemon_pid" 2>/dev/null || break; sleep 0.25; done
kill -0 "$daemon_pid" 2>/dev/null && fail "the app quit but left its daemon running."
echo "   the app and its daemon stopped"
echo "Signing check passed: Semper.app signed with the hardened runtime and its entitlements opens, shows its page and starts its daemon."
echo "Not checked: a Developer ID's Team ID, the secure timestamp, notarization and Gatekeeper. They need the Developer ID certificate (docs/RELEASING.md)."

#!/bin/sh
# Installs Semper, or updates it: https://github.com/dalton-hq/semper
#
#   curl -fsSL https://github.com/dalton-hq/semper/releases/latest/download/install.sh | sh
#
# On a Mac with Apple silicon it puts Semper.app in /Applications (in
# ~/Applications when that one is not yours to write to) and the `semper`
# command in a folder of yours. On Linux and on an Intel Mac: the command.
#
# It downloads Semper's release from GitHub and nothing else. It checks each
# file's SHA-256 before it opens it, and on a Mac that Dalton AI signed the app
# and that macOS accepts it, before it replaces the one you have. It never uses
# sudo, never edits your shell's files and tells nobody that you ran it. Run it
# again to update.
#
# A folder you name with --app-dir or --bin-dir is the only place it looks in,
# changes or removes anything from, and only an app in there is ever closed.
#
# Options go after `sh -s --`, such as: curl ... | sh -s -- --cli
# usage(), below, lists them. How it works and why: docs/DECISIONS.md 375.
#
# Plain POSIX sh. Everything is a function until the last line, so a download
# that was cut off runs nothing. Tests: tools/release/test_install.py.

usage() {
  say "Installs Semper, or updates it.

  curl -fsSL https://github.com/dalton-hq/semper/releases/latest/download/install.sh | sh
  curl -fsSL https://github.com/dalton-hq/semper/releases/latest/download/install.sh | sh -s -- [options]

  --cli            only the semper command, without the Mac app
  --version 0.1.0  that version, not the newest
  --app-dir DIR    Semper.app in this folder, and nothing anywhere else
  --bin-dir DIR    the semper command in this folder, and nothing anywhere else
                   (both, for both)
  --uninstall      take Semper off this computer: it says what goes and asks
                   first. The app goes to the Trash, and your data stays
  --yes            with --uninstall: do not ask
  --help           this text"
}

say() {
  printf '%s\n' "$*"
}

# One plain sentence, and what it means for what is there.
fail() {
  printf '%s\n' "$*" >&2
  exit 1
}

# --- What this computer is -------------------------------------------------

# Sets os, arch and app (1 when Semper.app goes here).
look_at_computer() {
  os=$(uname -s)
  arch=$(uname -m)
  case $os in
    Darwin) os=darwin ;;
    Linux) os=linux ;;
    MINGW* | MSYS* | CYGWIN*) fail "On Windows, use the installer: https://github.com/dalton-hq/semper/releases/latest" ;;
    *) fail "Semper runs on macOS, Linux and Windows, not on $os." ;;
  esac
  case $arch in
    arm64 | aarch64) arch=arm64 ;;
    x86_64 | amd64) arch=amd64 ;;
    *) fail "Semper has no build for $arch computers, only for arm64 and x86-64." ;;
  esac
  app='' uid=$(id -u) at_home=1
  if [ "$os" = linux ]; then return 0; fi
  if [ "$uid" = 0 ]; then fail "Run this without sudo: Semper goes in your own account."; fi
  # With a HOME that is not this account's own, everything stays inside that HOME.
  theirs=$(dscl /Search -read "/Users/$(id -un)" NFSHomeDirectory 2> /dev/null | tr -d '\n' | sed 's/^NFSHomeDirectory: *//')
  if [ -z "$theirs" ] || [ "$(real "$theirs")" != "$(real "$HOME")" ]; then at_home=; fi
  # A terminal under Rosetta says x86_64 on Apple silicon.
  if [ "$(sysctl -n hw.optional.arm64 2> /dev/null)" = 1 ]; then arch=arm64; fi
  mac=$(sw_vers -productVersion)
  if [ "${mac%%.*}" -lt 13 ]; then fail "Semper needs macOS 13 or newer, and this is macOS $mac."; fi
  if [ "$arch" = arm64 ] && [ -z "$cli" ]; then app=1; fi
  if [ -n "$bin_dir" ] && [ -z "$app_dir" ]; then app=; fi
}

# Homebrew updates and removes what it installed.
leave_homebrews_alone() {
  for p in "${HOMEBREW_PREFIX:-/opt/homebrew}" /opt/homebrew /usr/local /home/linuxbrew/.linuxbrew; do
    if [ -d "$p/Caskroom/semper-app" ]; then fail "Homebrew installed Semper here: run brew $1 --cask semper-app"; fi
    if [ -d "$p/Cellar/semper" ]; then fail "Homebrew installed Semper here: run brew $1 semper"; fi
  done
}

# --- Folders ---------------------------------------------------------------

# Whether the script may look in the folder $1 for the thing whose own folder,
# if the person named one, is $2. Every place it looks in passes here first: a
# named folder is the only one, and naming one kind leaves the other alone.
allowed() {
  if [ -n "$app_dir$bin_dir" ]; then
    [ -n "$2" ] && [ "$1" = "$2" ]
    return
  fi
  case $1 in
    '') return 1 ;;
    "$HOME"/*) return 0 ;;
  esac
  [ -n "$at_home" ] # /Applications and /usr/local/bin
}

# A folder's own path, with no link in it, or nothing when it is not there.
real() {
  (cd "$1" 2> /dev/null && pwd -P) || true
}

# A folder as a full path.
full() {
  case $1 in
    /*) printf '%s\n' "$1" ;;
    "~") printf '%s\n' "$HOME" ;;
    "~/"*) printf '%s\n' "$HOME/${1#"~/"}" ;;
    *) printf '%s\n' "$PWD/$1" ;;
  esac
}

# A path as a person types it: ~ for the home, quotes when it needs them.
typed() {
  case $1 in
    *[!A-Za-z0-9/._+@~-]*) printf '"%s"\n' "$1" ;;
    "$HOME"/*) printf '~%s\n' "${1#"$HOME"}" ;;
    *) printf '%s\n' "$1" ;;
  esac
}

on_path() {
  case ":$their_path:" in
    *":$1:"*) return 0 ;;
  esac
  return 1
}

# Whether this folder, or the nearest one above it that exists, takes new files.
writable() {
  d=$1
  while [ ! -e "$d" ] && [ "$d" != / ]; do d=$(dirname "$d"); done
  [ -d "$d" ] && [ -w "$d" ]
}

# Sets bin, the folder for the command: where it already is, else a folder of
# the person's that is on the PATH, else ~/.local/bin. Nothing when only the
# app's folder was named.
choose_bin() {
  bin=$bin_dir
  if [ -n "$bin_dir$app_dir" ]; then return 0; fi
  for d in "$HOME/.local/bin" "$HOME/bin" /usr/local/bin; do
    if allowed "$d" '' && [ -w "$d" ] && { [ -e "$d/semper" ] || [ -L "$d/semper" ]; }; then
      bin=$d
      return 0
    fi
  done
  for d in "$HOME/.local/bin" "$HOME/bin"; do
    if on_path "$d"; then
      bin=$d
      return 0
    fi
  done
  bin=$HOME/.local/bin
  # A server, or a Mac where /usr/local/bin is yours. Never Homebrew's.
  if allowed /usr/local/bin '' && on_path /usr/local/bin && [ -w /usr/local/bin ] && [ ! -e /usr/local/bin/brew ]; then bin=/usr/local/bin; fi
}

# Sets apps, the folder for Semper.app: where it already is, else /Applications,
# else the person's own.
choose_apps() {
  apps=$app_dir
  if [ -n "$apps" ]; then return 0; fi
  for d in /Applications "$HOME/Applications"; do
    if allowed "$d" '' && [ -d "$d/Semper.app" ]; then
      apps=$d
      return 0
    fi
  done
  apps=$HOME/Applications
  if allowed /Applications '' && [ -w /Applications ]; then apps=/Applications; fi
}

# --- Whose it is -----------------------------------------------------------

# Whether $1 is the link install_app makes, to the command inside an app.
app_link() {
  case $(readlink "$1" 2> /dev/null) in
    */Semper.app/Contents/Resources/bin/semper) return 0 ;;
  esac
  return 1
}

# Stops unless $1 is this account's. $2 says what that means for the person.
check_owner() {
  owner=$(ls -ldn "$1" | awk '{ print $3; exit }')
  if [ "$owner" != "$uid" ]; then fail "$1 belongs to another account on this computer, so $2"; fi
}

# The same, and stops unless its version, $2, is a release's. $3 is what to say.
check_ours() {
  check_owner "$1" "$3"
  # A build from source: git describe's version, or none at all.
  if printf '%s\n' "$2" | grep -Eq -e '-[0-9]+-g[0-9a-f]+(-dirty)?$|-dirty$|^0\.0\.0' || ! is_version "$2"; then
    fail "$1 was built from source (it says version $2) and is not from a release, so $3"
  fi
}

# --- Versions --------------------------------------------------------------

is_version() {
  printf '%s\n' "$1" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$'
}

# The version the program at $1 says, or nothing when it is not Semper or does
# not run here. It runs with a throwaway home, so it cannot touch the person's.
version_of() {
  if [ ! -x "$1" ] || [ -d "$1" ]; then return 0; fi
  HOME="$tmp/home" SEMPER_HOME="$tmp/home/.semper" "$1" version 2> /dev/null < /dev/null |
    sed -n 's/^semper \([^ ][^ ]*\) *.*$/\1/p' | head -n 1
}

# Whether version $1 is newer than $2. A build without a version is never newer.
newer() {
  if ! is_version "$1" || ! is_version "$2"; then return 1; fi
  printf '%s %s\n' "$1" "$2" | awk '{
    split($1, a, "-"); split($2, b, "-"); split(a[1], x, "."); split(b[1], y, ".")
    for (i = 1; i <= 3; i++) if (x[i] + 0 != y[i] + 0) exit !(x[i] + 0 > y[i] + 0)
    exit !(a[2] == "" && b[2] != "")  # a release is newer than its candidates
  }'
}

# --- Downloads -------------------------------------------------------------

# Gets $1, a path under the releases, into the file $2.
# Returns 4 when it is not there, 1 when anything else went wrong.
get() {
  if command -v curl > /dev/null 2>&1; then
    # Never plain http, not even after a redirect: only the tests' address is.
    case $releases in
      https:*) only='=https' ;;
      *) only='=http,https' ;;
    esac
    code=$(curl -fsSL --proto "$only" --connect-timeout 20 --speed-limit 1 --speed-time 60 --retry 2 \
      -o "$2" -w '%{http_code}' "$releases/$1" 2> "$tmp/why") && return 0
    if [ "$code" = 404 ]; then return 4; fi
    return 1
  fi
  if wget --version 2> /dev/null | grep -q GNU; then
    wget -nv -t 3 -T 60 -O "$2" "$releases/$1" 2> "$tmp/why" && return 0
  else # BusyBox
    wget -q -T 60 -O "$2" "$releases/$1" 2> "$tmp/why" && return 0
  fi
  if grep -q 404 "$tmp/why"; then return 4; fi
  return 1
}

# get, or stop: $3 is what to say when the file is not there.
fetch() {
  got=0
  get "$1" "$2" || got=$?
  case $got in
    0) ;;
    4) fail "$3" ;;
    *) fail "Could not get ${1##*/} from GitHub, so nothing was changed. Check your connection and run this again." ;;
  esac
}

sha256() {
  if command -v sha256sum > /dev/null 2>&1; then
    sha256sum < "$1" | cut -d ' ' -f 1
  else
    shasum -a 256 < "$1" | cut -d ' ' -f 1
  fi
}

# Downloads $1 of this release into $tmp and checks it against the list $2.
download() {
  fetch "download/v$version/$1" "$tmp/$1" "Semper $version has no $1, so nothing was changed. Tell us: $issues"
  want=$(awk -v name="$1" '$2 == name { print $1; exit }' "$2")
  if [ -z "$want" ]; then fail "The checksums of Semper $version do not name $1, so nothing was changed. Tell us: $issues"; fi
  if [ "$(sha256 "$tmp/$1")" != "$want" ]; then
    fail "$1 is not the file Semper released (its SHA-256 differs), so it was not opened and nothing was changed. Run this again, or tell us: $issues"
  fi
}

# Sets version, and $tmp/checksums, the list for the command's archives.
find_version() {
  if [ -n "$version" ]; then
    fetch "download/v$version/semper_${version}_checksums.txt" "$tmp/checksums" \
      "There is no Semper $version. The versions are at https://github.com/dalton-hq/semper/releases"
    return 0
  fi
  fetch "latest/download/semper_checksums.txt" "$tmp/checksums" \
    "Semper has no release to install yet. Until then: https://github.com/dalton-hq/semper"
  version=$(sed -n "s/^[0-9a-f]\{64\}  semper_\(.*\)_${os}_$arch\.tar\.gz\$/\1/p" "$tmp/checksums" | head -n 1)
  if ! is_version "$version"; then fail "The newest release has no Semper for $os on $arch, so nothing was changed. Tell us: $issues"; fi
}

# --- The command -----------------------------------------------------------

# Stops when the command cannot go to $bin. Looks before anything is downloaded.
check_bin() {
  if ! writable "$bin"; then fail "You cannot write to $bin, so nothing was changed. Choose another folder with --bin-dir."; fi
  # A link to an app is ours to replace, also when the app is gone.
  if [ ! -e "$bin/semper" ] || app_link "$bin/semper"; then return 0; fi
  had=$(command_version)
  if [ -z "$had" ]; then
    fail "$bin/semper is not Semper, so nothing was changed. Move it, or choose another folder with --bin-dir."
  fi
  check_ours "$bin/semper" "$had" "nothing was changed. Move it, or choose another folder with --bin-dir."
}

# The version of the command in $bin. A link out of a folder that was named is
# not followed.
command_version() {
  if [ -n "$bin_dir" ] && [ -L "$bin/semper" ]; then return 0; fi
  version_of "$bin/semper"
}

# Puts $1, a file or a link in $bin, in the command's place in one step, so a
# running semper keeps the file it started from.
put_command() {
  if ! mv -f "$1" "$bin/semper"; then fail "Could not write $bin/semper."; fi
  half=
}

install_command() {
  had=$(command_version)
  if stay_with "$had"; then return 0; fi
  name=semper_${version}_${os}_$arch
  say "Downloading the semper command $version."
  download "$name.tar.gz" "$tmp/checksums"
  if ! tar -xzf "$tmp/$name.tar.gz" -C "$tmp" "$name/semper"; then fail "Could not unpack $name.tar.gz, so nothing was changed. Is the disk full?"; fi
  if ! mkdir -p "$bin"; then fail "Could not make the folder $bin."; fi
  half=$bin/.semper-install.$$
  if ! cp "$tmp/$name/semper" "$half" || ! chmod 755 "$half"; then fail "Could not write to $bin. Is the disk full?"; fi
  if [ "$(version_of "$half")" != "$version" ]; then
    fail "Semper $version does not run on this computer, so nothing was changed. Tell us: $issues"
  fi
  put_command "$half"
}

# The command is the one inside the app, so both are always the same version.
link_command() {
  inside=$app_path/Contents/Resources/bin/semper
  if [ "$(readlink "$bin/semper" 2> /dev/null)" = "$inside" ]; then return 0; fi
  if ! mkdir -p "$bin"; then fail "Semper.app is in $apps, but the folder $bin could not be made for the semper command."; fi
  half=$bin/.semper-install.$$
  if ! ln -s "$inside" "$half"; then fail "Semper.app is in $apps, but the semper command could not be written to $bin."; fi
  put_command "$half"
}

# Whether to leave $1, the version that is there.
stay_with() {
  if [ -z "$1" ]; then return 1; fi
  if [ "$1" != "$version" ]; then
    if ! newer "$1" "$version"; then return 1; fi
    if [ -z "$asked" ]; then
      say "The newest release is $version, and yours is newer. It stays."
      version=$1
    fi
  fi
  if [ "$1" = "$version" ]; then
    already=" already"
    return 0
  fi
  say "Going back from Semper $1 to $version. It may not open the data of the newer one. If so, install $1 again."
  return 1
}

# --- The Mac app -----------------------------------------------------------

# Dalton AI's Developer ID, and no one else's: Apple's root, Apple's Developer
# ID intermediate and leaf (the two long numbers), and Dalton's team.
signed() {
  codesign --verify --deep --strict -R="identifier \"ai.daltonhq.semper\" and anchor apple generic and certificate 1[field.1.2.840.113635.100.6.2.6] exists and certificate leaf[field.1.2.840.113635.100.6.1.13] exists and certificate leaf[subject.OU] = \"V3S45TDLAN\"" "$1" 2> /dev/null
}

# Whether the app $1 can be moved out of the way: a folder that is ours, by its
# owner and its own rights. -w is no answer here: macOS guards a notarized app
# from a terminal without App Management, and says no to it even when a move
# works. If the move is refused too, install_app says so.
movable() {
  if [ -w "$1" ]; then return 0; fi
  [ -O "$1" ] || return 1
  case $(ls -ld "$1") in d?w*) return 0 ;; esac
  return 1
}

check_apps() {
  if [ -d "$app_path" ] && ! movable "$app_path" || ! writable "$apps"; then
    fail "You cannot write to $apps, so nothing was changed. Choose another folder with --app-dir."
  fi
  if [ ! -e "$app_path" ]; then return 0; fi
  had=$(version_of "$app_path/Contents/Resources/bin/semper")
  if [ -z "$had" ]; then
    fail "$app_path does not say which version it is, so nothing was changed. Move it away, or choose another folder with --app-dir."
  fi
  check_ours "$app_path" "$had" "nothing was changed. Move it away, or choose another folder with --app-dir."
}

install_app() {
  had=$(version_of "$app_path/Contents/Resources/bin/semper")
  # A broken app of the same version is worth installing again.
  if { [ "$had" != "$version" ] || signed "$app_path"; } && stay_with "$had"; then return 0; fi
  dmg=Semper-$version-mac-arm64.dmg
  fetch "download/v$version/Semper_${version}_mac_checksums.txt" "$tmp/mac-checksums" \
    "Semper $version has no Mac app, so nothing was changed. For the semper command alone, add --cli."
  say "Downloading Semper.app $version."
  download "$dmg" "$tmp/mac-checksums"

  # The new app waits beside its place, on the same disk, until it passed every check.
  if ! mkdir -p "$apps"; then fail "Could not make the folder $apps."; fi
  stage=$apps/.semper-install.$$
  if ! mkdir "$stage" "$stage/new" "$stage/old" "$tmp/dmg"; then fail "Could not write to $apps."; fi
  if ! hdiutil attach "$tmp/$dmg" -nobrowse -readonly -noautoopen -mountpoint "$tmp/dmg" > "$tmp/attached"; then
    fail "macOS could not open $dmg, so nothing was changed. Tell us: $issues"
  fi
  # Its disk, such as /dev/disk4: the folder is no name for it once the volume is gone.
  mounted=$(sed -n 's|^\(/dev/disk[0-9][0-9]*\)[[:space:]].*|\1|p' "$tmp/attached" | head -n 1)
  mounted=${mounted:-$tmp/dmg}
  if ! ditto "$tmp/dmg/Semper.app" "$stage/new/Semper.app"; then fail "Could not copy Semper.app to $apps. Is the disk full?"; fi
  let_go
  if ! signed "$stage/new/Semper.app"; then
    fail "This Semper.app is not signed by Dalton AI, so nothing was changed. Tell us: $issues"
  fi
  if ! spctl --assess --type execute "$stage/new/Semper.app" 2> /dev/null; then
    fail "macOS does not accept this Semper.app, so nothing was changed. Tell us: $issues"
  fi
  if [ "$(version_of "$stage/new/Semper.app/Contents/Resources/bin/semper")" != "$version" ]; then
    fail "Semper $version does not run on this Mac, so nothing was changed. Tell us: $issues"
  fi

  close_app
  swapping=1 # until it is done, clean_up puts the old app back
  if [ -e "$app_path" ] && ! mv "$app_path" "$stage/old/Semper.app" 2> /dev/null || ! mv "$stage/new/Semper.app" "$app_path" 2> /dev/null; then
    fail "macOS did not let this terminal replace Semper.app, so nothing was changed. Allow it in System Settings, Privacy & Security, App Management, then run this again."
  fi
  if ! signed "$app_path" || [ "$(version_of "$app_path/Contents/Resources/bin/semper")" != "$version" ]; then
    fail "Semper $version was not whole once it was in $apps, so nothing was changed. Run this again, or tell us: $issues"
  fi
  swapping=
}

# Lets go of the disk image. While something still reads it, macOS can take the
# volume away and keep the disk, so this asks again for as long as it has ours.
let_go() {
  if [ -z "$mounted" ]; then return 0; fi
  if ! hdiutil detach "$mounted" -quiet 2> /dev/null; then
    waited=0
    while [ "$waited" -lt 10 ] && hdiutil info 2> /dev/null | grep -qF "/${tmp##*/}/"; do
      waited=$((waited + 1))
      hdiutil detach "$mounted" -quiet -force 2> /dev/null || sleep 0.5
    done
  fi
  mounted=
}

# The ids of the open app's own process: one, while it is open. Only the app at
# $app_path, by its full path: another Semper on this computer is not ours to close.
app_pids() {
  ps -axww -o pid=,comm= 2> /dev/null | while read -r pid program; do
    if [ "$program" = "$app_path/Contents/MacOS/Semper" ]; then echo "$pid"; fi
  done
}

# Closes the app as Quit does: it stops its daemon, which saves first.
close_app() {
  pids=$(app_pids)
  if [ -z "$pids" ]; then return 0; fi
  say "Semper is open. Closing it."
  reopen=1 # from here on: stopped halfway, clean_up opens it again
  for pid in $pids; do kill "$pid" 2> /dev/null || true; done
  waited=0
  while [ -n "$(app_pids)" ]; do
    waited=$((waited + 1))
    if [ "$waited" -gt 40 ]; then
      reopen= # it never closed
      fail "Semper did not close, so nothing was changed. Quit it from its menu, then run this again."
    fi
    sleep 0.5
  done
}

# --- Ends ------------------------------------------------------------------

# However it ends: the old app is back if the new one is not in its place, and
# nothing of the install is left behind.
clean_up() {
  trap '' HUP INT TERM # a second Ctrl+C does not stop this halfway
  let_go
  if [ -n "$half" ]; then rm -f "$half"; fi
  if [ -n "$swapping" ]; then
    if [ -e "$app_path" ] && [ ! -e "$stage/new/Semper.app" ]; then mv "$app_path" "$stage/new/Semper.app" || true; fi
    if [ -e "$stage/old/Semper.app" ] && ! mv "$stage/old/Semper.app" "$app_path"; then
      say "Your Semper.app is in $stage/old. Move it back to $apps." >&2
      stage=
    fi
  fi
  if [ -n "$stage" ]; then rm -rf "$stage"; fi
  if [ -n "$reopen" ] && [ -e "$app_path" ]; then
    # One that is still closing would only come to the front, and then be gone.
    waited=0
    while [ -n "$(app_pids)" ] && [ "$waited" -lt 40 ]; do
      waited=$((waited + 1))
      sleep 0.5
    done
    open "$app_path" || true
  fi
  rm -rf "$tmp"
}

# Whether the semper in the folder $1 runs `semper serve`. It keeps the version
# it started with. Another Semper on this computer is not it: the app's, say.
serving() {
  here=$(cd "$1" 2> /dev/null && pwd -P) || return 1
  { ps -U "$(id -u)" -o args= 2> /dev/null || ps -o args= 2> /dev/null; } | ( # a shell of its own, in zsh too
    while read -r line; do
      line=${line#"{semper} "} # as BusyBox writes it, sometimes
      case $line in
        "semper serve" | "semper serve "*) exit 0 ;; # by its name, from the PATH
        /*"/semper serve" | /*"/semper serve "*)
          if [ "$(cd "${line%%/semper serve*}" 2> /dev/null && pwd -P)" = "$here" ]; then exit 0; fi
          ;;
      esac
    done
    exit 1
  )
}

# The one line that puts $bin on the PATH, for the person to add.
say_path() {
  if on_path "$bin"; then
    first=$(PATH=$their_path command -v semper || true)
    if [ -n "$first" ] && [ "$first" != "$bin/semper" ]; then
      say "" "Another semper comes first on your PATH: $first"
    fi
    return 0
  fi
  short=$bin
  case $bin in "$HOME"/*) short="\$HOME${bin#"$HOME"}" ;; esac
  line="export PATH=\"$short:\$PATH\""
  case ${SHELL:-} in
    */zsh) file="~/.zshrc" ;;
    */bash) if [ "$os" = darwin ]; then file="~/.bash_profile"; else file="~/.bashrc"; fi ;;
    */fish) file="~/.config/fish/config.fish" line="fish_add_path \"$short\"" ;;
    *) file="~/.profile" ;;
  esac
  say ""
  say "To call it semper in every new terminal, add this line to $file:"
  say "  $line"
}

say_next() {
  command=semper
  if ! on_path "$bin"; then command=$(typed "$bin/semper"); fi
  say ""
  if [ -n "$reopen" ] && open "$app_path"; then
    say "Semper is open again. There is nothing more to do."
  elif [ -n "$app" ]; then
    say "Next, open Semper:          open $(typed "$app_path")"
    say "Then, on its first page:    connect your agents"
  elif [ -n "$had" ] && [ "$had" != "$version" ] && serving "$bin"; then
    say "A semper serve still runs $had. Stop it with Ctrl+C where it runs, then start it again:"
    say "  $command serve"
  else
    say "Next, start Semper:         $command serve"
    say "Then, in another terminal:  $command open"
  fi
  reopen='' # it is open, or could not be opened: once is enough
}

# Finds what goes, says it, asks, and only then removes it.
uninstall() {
  files='' app_path='' was=''
  line_end=$(printf '\nx') line_end=${line_end%x}
  for d in "$bin_dir" "$HOME/.local/bin" "$HOME/bin" /usr/local/bin; do
    f=$d/semper
    if ! allowed "$d" "$bin_dir"; then continue; fi
    ours="nothing was removed. Name the folder you mean with --bin-dir or --app-dir."
    if app_link "$f"; then
      check_owner "$f" "$ours"
    else
      bin=$d
      v=$(command_version)
      if [ -z "$v" ]; then continue; fi # not there, or not Semper
      check_ours "$f" "$v" "$ours"
    fi
    if [ ! -w "$d" ]; then fail "You cannot remove $f, so nothing was removed. Whoever installed it can."; fi
    files=$files$f$line_end
  done
  if [ "$os" = darwin ] && [ -z "$cli" ]; then
    for d in "$app_dir" /Applications "$HOME/Applications"; do
      if ! allowed "$d" "$app_dir" || [ ! -e "$d/Semper.app" ]; then continue; fi
      if [ -n "$app_path" ]; then fail "There is a Semper.app in $apps and in $d, so nothing was removed. Name the one you mean with --app-dir."; fi
      apps=$(real "$d")
      app_path=$apps/Semper.app
      was=$(version_of "$app_path/Contents/Resources/bin/semper")
      if [ -z "$was" ]; then fail "$app_path does not say which version it is, so nothing was removed. If it is yours, drag it to the Trash in Finder."; fi
      check_ours "$app_path" "$was" "nothing was removed. If it is yours, drag it to the Trash in Finder."
    done
  fi
  if [ -z "$files$app_path" ]; then
    say "There is no Semper here to remove."
    return 0
  fi

  say "This removes:"
  if [ -n "$app_path" ]; then
    open=
    if [ -n "$(app_pids)" ]; then open=" It is open, and closes first."; fi
    say "  $app_path (Semper $was), to the Trash.$open"
  fi
  printf '%s' "$files" | while IFS= read -r f; do
    to=$(readlink "$f" 2> /dev/null || true)
    if [ -n "$to" ] && [ "$to" != "$app_path/Contents/Resources/bin/semper" ]; then
      say "  $f, only the link: ${to%/Contents/*} stays"
    else
      say "  $f"
    fi
  done
  runs=$(readlink "$HOME/.semper/bin/semper" 2> /dev/null || true)
  if [ -n "$runs" ] && { [ "$runs" = "$app_path/Contents/Resources/bin/semper" ] || printf '%s' "$files" | grep -qxF -- "$runs"; }; then
    say "What starts with ~/.semper/bin/semper then stops working. A cron job with \"semper bot run\" does not run its script any more."
    say "So take it out of your scripts and cron jobs first, and out of your agents with:"
    say "  ~/.semper/bin/semper connect --remove"
  fi
  say "Your data stays."
  sure

  if [ -n "$app_path" ]; then
    close_app
    trash="$HOME/.Trash/Semper $was $(date '+%Y-%m-%d %H.%M.%S').app"
    if ! mkdir -p "$HOME/.Trash" 2> /dev/null || [ -e "$trash" ] || ! mv "$app_path" "$trash" 2> /dev/null; then
      fail "macOS did not let this terminal move $app_path to the Trash, so nothing was removed. Drag it there in Finder."
    fi
    reopen=
    say "Moved $app_path to the Trash."
  fi
  still=$(printf '%s' "$files" | while IFS= read -r f; do
    if serving "$(dirname "$f")"; then echo 1; fi
  done)
  printf '%s' "$files" | while IFS= read -r f; do
    if ! rm -f "$f" 2> /dev/null; then fail "You cannot remove $f. Whoever installed it can."; fi
    say "Removed $f."
  done
  if [ -n "$still" ]; then say "A semper serve still runs. Stop it with Ctrl+C where it runs."; fi
  if [ ! -d "$HOME/.semper" ]; then return 0; fi
  keys="your keychain"
  if [ "$os" = linux ]; then keys="your system's keyring"; fi
  say ""
  say "Your data is still here: ~/.semper, and the keys you gave Semper, in $keys under \"semper\"."
  say "To delete ~/.semper for good:  rm -rf ~/.semper"
}

# Asks in the person's terminal: standard input is this script.
sure() {
  if [ -n "$yes" ]; then return 0; fi
  if ! (: < /dev/tty) 2> /dev/null; then fail "There is no terminal here to ask in, so nothing was removed. Add --yes if you are sure."; fi
  printf 'Remove it? [y/N] ' > /dev/tty
  answer=
  read -r answer < /dev/tty || true
  case $answer in
    y | Y | yes | Yes | YES) ;;
    *) fail "Nothing was removed." ;;
  esac
}

main() {
  set -eu
  if [ -n "${ZSH_VERSION:-}" ]; then emulate sh; fi

  releases=${SEMPER_RELEASES:-https://github.com/dalton-hq/semper/releases} # the tests' address: docs/RELEASING.md
  issues=https://github.com/dalton-hq/semper/issues
  cli='' version='' asked='' bin_dir='' app_dir='' remove='' yes=''
  while [ $# -gt 0 ]; do
    case $1 in
      --*=*)
        option=${1%%=*} value=${1#*=}
        shift
        set -- "$option" "$value" "$@"
        continue
        ;;
      --cli) cli=1 ;;
      --uninstall) remove=1 ;;
      --yes) yes=1 ;;
      --help | -h)
        usage
        return 0
        ;;
      --version | --bin-dir | --app-dir)
        if [ -z "${2:-}" ]; then fail "$1 needs a value. --help lists the options."; fi
        case $1 in
          --version) version=${2#v} asked=1 ;;
          --bin-dir) bin_dir=$(full "$2") ;;
          --app-dir) app_dir=$(full "$2") ;;
        esac
        shift
        ;;
      *) fail "There is no option $1. --help lists them." ;;
    esac
    shift
  done
  if [ -n "$version" ] && ! is_version "$version"; then fail "$version is not a version, such as 0.1.0."; fi
  if [ -z "${HOME:-}" ]; then fail "HOME is not set, so there is no telling whose Semper this is."; fi
  if [ -n "${SEMPER_RELEASES:-}" ] && [ -z "$app_dir$bin_dir" ]; then
    fail "SEMPER_RELEASES is for trying a release out, so name the folders to try it in: --app-dir and --bin-dir."
  fi

  their_path=$PATH
  PATH=$PATH:/usr/bin:/bin:/usr/sbin:/sbin
  tmp='' stage='' half='' mounted='' reopen='' app_path='' already='' had='' swapping=''
  look_at_computer
  if [ -n "$remove" ]; then leave_homebrews_alone uninstall; else leave_homebrews_alone upgrade; fi
  if ! command -v curl > /dev/null 2>&1 && ! command -v wget > /dev/null 2>&1; then fail "This needs curl or wget, and neither is here."; fi
  if ! command -v sha256sum > /dev/null 2>&1 && ! command -v shasum > /dev/null 2>&1; then
    fail "This needs sha256sum or shasum to check what it downloads, and neither is here."
  fi
  if ! tmp=$(mktemp -d "${TMPDIR:-/tmp}/semper-install.XXXXXX"); then fail "Could not make a temporary folder."; fi
  mkdir "$tmp/home"
  trap clean_up EXIT
  trap 'exit 129' HUP
  trap 'exit 130' INT
  trap 'exit 143' TERM

  if [ -n "$remove" ]; then
    uninstall
    return 0
  fi
  choose_bin
  if [ -n "$bin" ]; then check_bin; fi
  if [ -n "$app" ]; then
    choose_apps
    # As macOS names it, to know the open app by its path.
    if [ -d "$apps" ]; then apps=$(real "$apps"); fi
    app_path=$apps/Semper.app
    check_apps
  elif [ "$os" = darwin ] && [ -z "$cli$bin_dir" ]; then
    say "There is no Semper.app for Intel Macs yet, so this is the semper command."
  fi
  find_version
  if [ -n "$app" ]; then
    install_app
    where=$apps
    if [ -n "$bin" ]; then
      link_command
      where="$apps, and the semper command in $(typed "$bin")"
    fi
  else
    install_command
    where=$(typed "$bin")
  fi
  was=
  if [ -n "$had" ] && [ "$had" != "$version" ]; then was=" It was $had."; fi
  say "Semper $version is$already in $where.$was"
  if [ -n "$bin" ]; then say_path; fi
  say_next
}

{ main "$@"; }

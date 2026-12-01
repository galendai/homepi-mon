bash -s 3<&0 <<'HOMEPI_HOME_IMAGE'
set -eu -o pipefail
export LC_ALL=C
unit=homepi-display.service
dir=/var/lib/homepi-display
binary=/usr/local/bin/homepi-display

# Serialize with other image writes and the existing environment deployment.
exec 9</etc/homepi-display
flock -x -w 10 9
IFS= read -r nonce <&3
[[ $nonce =~ ^[a-f0-9]{64}$ ]]

pid=$(systemctl show "$unit" -p MainPID --value)
[[ $pid =~ ^[1-9][0-9]*$ ]]
if [[ ! /proc/$pid/exe -ef "$binary" ]] ||
   [[ $("$binary" config home-image-capability 2>/dev/null || true) != home-image-rgb565-v1 ]]; then
  echo unsupported
  exit 0
fi

# Apply the kiosk's Go flag precedence to its NUL-delimited process data.
# A nonempty environment token overrides the command-line token.
device= url= data= env_token= flag_token=
while IFS= read -r -d '' entry; do
  case "$entry" in
    HOMEPI_DEVICE_TOKEN=*) env_token=${entry#*=} ;;
    HOMEPI_DEVICE_ID=*) device=${entry#*=} ;;
    HOMEPI_NODE_URL=*) url=${entry#*=} ;;
    HOMEPI_DISPLAY_DATA_DIR=*) data=${entry#*=} ;;
  esac
done < "/proc/$pid/environ"
exec 4<"/proc/$pid/cmdline"
IFS= read -r -d '' arg <&4
IFS= read -r -d '' arg <&4
[[ $arg == run ]]
while IFS= read -r -d '' arg <&4; do
  [[ $arg == -* && $arg != - && $arg != -- ]] || break
  name=${arg#-}; name=${name#-}; name=${name%%=*}
  case "$name" in
    no-tls|verbose) continue ;;
    pages|page-only|home-only|page-order|page-dwell-seconds|style|token|node-id|node-cert-pin|device-id|node-url|data-dir)
      if [[ $arg == *=* ]]; then value=${arg#*=}; else IFS= read -r -d '' value <&4; fi
      case "$name" in
        token) flag_token=$value ;;
        device-id) device=$value ;;
        node-url) url=$value ;;
        data-dir) data=$value ;;
      esac ;;
    *) exit 1 ;;
  esac
done
exec 4<&-
token=${env_token:-$flag_token}
if [[ -z $token || $data != "$dir" || $pid != "$(systemctl show "$unit" -p MainPID --value)" ]]; then
  echo target_changed
  exit 0
fi
# Bash's builtin printf keeps the credential out of process arguments.
printf '%s\0%s\0%s\0%s' "$nonce" "$device" "$url" "$token" | sha256sum | cut -d' ' -f1
IFS= read -r digest <&3
[[ $digest == default || $digest =~ ^[a-f0-9]{64}$ ]]

# Stage and validate the payload as the kiosk user.
[[ -d $dir && ! -L $dir ]]
as_display() { runuser -u homepi-display -- "$@"; }
temp=$(as_display sh -eu -c '
  cd /var/lib/homepi-display
  owner=$(id -u):$(id -g)
  case "$(stat -c %u:%g:%a .)" in
    "$owner:700"|"$owner:750") ;;
    *) exit 1 ;;
  esac
  image=home-image.rgb565
  [ ! -L "$image" ]
  if [ -e "$image" ]; then
    [ -f "$image" ]
    [ "$(stat -c %u:%g:%a "$image")" = "$owner:600" ]
  fi
  if [ "$1" != default ]; then
    umask 077
    temp=$(mktemp .home-image.XXXXXX)
    trap "rm -f -- $temp" EXIT
    trap "exit 1" HUP INT TERM
    head -c 8193 > "$temp"
    [ "$(wc -c < "$temp")" -eq 8192 ]
    actual=$(sha256sum "$temp")
    [ "${actual%% *}" = "$1" ]
    printf "%s\n" "$temp"
    trap - EXIT
  fi
' home-image "$digest" <&3)
if [[ $digest != default ]]; then
  [[ $temp =~ ^\.home-image\.[A-Za-z0-9]{6}$ ]]
  trap 'as_display rm -f -- "$dir/$temp"' EXIT
fi

# DietPi can run systemd without a system bus for the kiosk user. Recheck
# the live service in the management session before committing as that user.
[[ $(systemctl show "$unit" -p MainPID --value) == "$pid" ]]
if [[ $digest == default ]]; then
  as_display rm -f -- "$dir/home-image.rgb565"
else
  as_display mv -fT -- "$dir/$temp" "$dir/home-image.rgb565"
  trap - EXIT
fi
echo applied
HOMEPI_HOME_IMAGE

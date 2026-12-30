#!/usr/bin/env bash
# One host invocation; Docker metadata selects the source, the image upgrade
# engine owns data qualification, backup integrity and operation checkpoints.
set -euo pipefail
umask 077
export LC_ALL=C

fail() { printf 'Upgrade stopped: %s\n' "$*" >&2; exit 1; }
say() { printf '%s\n' "$*"; }
usage() {
  cat <<'USAGE'
Usage: bash bin/upgrade-cpamp-v2.sh --image REPOSITORY:EXPLICIT_V2_TAG [options]
       bash bin/upgrade-cpamp-v2.sh --status --state-dir PATH
  --manager NAME_OR_ID    select old Manager (otherwise unique Compose service)
  --source-mount PATH     old Manager mount destination (default: database parent)
  --source-version V     actual known Manager release; omit if unknown
  --cpa NAME_OR_ID        select associated CPA instead of metadata discovery
  --cpa-version V        actual observed CPA release if metadata lacks it
  --mode managed|external default: managed when exact CPA mounts are available
  --network NAME         extra existing network for external CPA reachability
  --inherit-env NAME     pass selected runtime env var from old Manager (repeatable)
  --public-host HOST     browser-reachable host if the published IP is wildcard
  --public-origin ORIGIN canonical http(s)://host[:port] behind a TLS/reverse proxy
  --state-dir PATH       isolated private state directory outside source/CPA mounts
  --status               read-only manifest and Docker metadata inspection;
                         requires --state-dir, accepts no other options
  --target-data-dir PATH opt-in single empty host directory for /data (no /runtime volume)
  --scratch-dir PATH     optional host directory mounted at /upgrade/scratch for temp staging
  --history-mode full|deferred
                         history migration mode: full (default) copies all history offline;
                         deferred copies hot window offline and backfills older events online
  --hot-window DURATION  recent history window copied offline when --history-mode deferred
                         is selected (e.g. 7d, 24h; omit for default 7d)
  --handoff-compose      hand off a completed --target-data-dir upgrade to docker-compose.bind.yml
  --detach-backfill-source
                         remove read-only legacy backfill source mount from a handed-off
                         Compose service once historical backfill status is completed
  --compose-file PATH    Compose file for --handoff-compose (default: docker-compose.bind.yml)
  --compose-project NAME Compose project name for --handoff-compose
  --handoff-env-file PATH Compose env output path for --handoff-compose
  --rollback             explicit, identity-checked restart of original objects
  --confirm-v2-removed   allow rollback after verified removal of the handed-off v2 service
  --plan-only            preview a new operation using Docker metadata; do not stop,
                         pull, create, write state, or qualify source data
  --confirm              accept the printed Manager stop/backup/deployment plan
  --authorize-cpa-stop-import
                         explicitly authorize stopping the exclusively owned CPA
                         and importing its config/auths (required for managed mode
                         with --confirm; rejected for external/--plan-only)
An explicit v2 image is mandatory on first use; mutable latest/slim/full tags
are not accepted. Release tags/digests are pulled before services stop, then
used by immutable ID. An already-local sha256:<64hex> image ID needs no pull.
No secrets are printed or saved. Login with the EXISTING Manager admin key.
The old containers and original source are never deleted or changed. Separate
Docker volumes retain the verified backup, new data and runtime. Re-run using
the same --state-dir to resume; the database operation is authoritative.
Rollback is never automatic; v2 writes are NOT copied back to the old database.
For remote Docker daemons set --public-host or --public-origin for browser access.
Behind a controlled TLS reverse proxy set --public-origin (or CPAMP_PUBLIC_ORIGIN).
USAGE
}

# Values are never evaluated as shell. Reject controls and Docker CSV separators
# at the boundary; mounts are always discrete array arguments, never shell text.
scalar() {
  [ -n "$2" ] || fail "$1 is empty"
  [[ "$2" != *[$'\001'-$'\037'$'\177']* ]] || fail "$1 contains control characters"
}
mount_value() {
  scalar "$1" "$2"
  [[ "$2" != *,* ]] || fail "$1 contains a Docker mount separator"
  [[ "$2" != *\"* ]] || fail "$1 contains double-quote characters"
}
object_name() { [[ "$2" =~ ^[A-Za-z0-9][A-Za-z0-9_.-]*$ ]] || fail "Invalid $1"; }
semver_re='^[vV]?([0-9]{1,9})\.([0-9]{1,9})\.([0-9]{1,9})(-[0-9A-Za-z._-]+)?(\+[0-9A-Za-z.+_-]+)?$'
manager_v1_14_re='^[vV]?1\.14\.(0|[1-9][0-9]{0,2})$'
v2_release_re='^[vV]?2\.[0-9]{1,9}\.[0-9]{1,9}(-[0-9A-Za-z._-]+)?(\+[0-9A-Za-z.+_-]+)?$'
image_ref_re='^[A-Za-z0-9][A-Za-z0-9._/@:-]*$'
release() { [[ "$2" =~ $semver_re ]] || fail "Invalid $1 release"; }
valid_hot_window() {
  local v="$1" norm
  scalar --hot-window "$v"
  norm="${v//µ[sS]/us}"
  norm="${norm//μ[sS]/us}"
  norm="${norm//Μ[sS]/us}"
  HOT_WINDOW_RAW="$norm" LC_ALL=C awk '
  BEGIN {
    raw = ENVIRON["HOT_WINDOW_RAW"]
    MAX_HI = 9223372036
    MAX_LO = 854775807
    B = 1000000000
    s = tolower(raw)
    if (s == "") exit 1
    if (s ~ /^[0-9]+d$/) {
      d = substr(s, 1, length(s) - 1)
      sub(/^0+/, "", d)
      if (d == "") d = "0"
      if (length(d) > 6 || (d + 0) > 106751) exit 2
      exit 0
    }
    tot_hi = 0; tot_lo = 0
    p = 1; n = length(s)
    while (p <= n) {
      ip = ""
      while (p <= n) {
        c = substr(s, p, 1)
        if (c >= "0" && c <= "9") { ip = ip c; p++ }
        else break
      }
      fp = ""
      if (p <= n && substr(s, p, 1) == ".") {
        p++
        while (p <= n) {
          c = substr(s, p, 1)
          if (c >= "0" && c <= "9") { fp = fp c; p++ }
          else break
        }
      }
      if (ip == "" && fp == "") exit 1
      if (p > n) exit 1
      unit = ""
      if (substr(s, p, 2) == "ns") { unit = "ns"; p += 2 }
      else if (substr(s, p, 2) == "us") { unit = "us"; p += 2 }
      else if (substr(s, p, 2) == "ms") { unit = "ms"; p += 2 }
      else if (substr(s, p, 1) == "s") { unit = "s"; p += 1 }
      else if (substr(s, p, 1) == "m") { unit = "m"; p += 1 }
      else if (substr(s, p, 1) == "h") { unit = "h"; p += 1 }
      else exit 1

      if (ip == "") ip = "0"
      sub(/^0+/, "", ip)
      if (ip == "") ip = "0"
      if (length(ip) > 19) exit 2
      if (length(ip) > 9) {
        ihi = substr(ip, 1, length(ip) - 9) + 0
        ilo = substr(ip, length(ip) - 8) + 0
      } else {
        ihi = 0
        ilo = ip + 0
      }
      if (ihi > MAX_HI || (ihi == MAX_HI && ilo > MAX_LO)) exit 2
      if (unit == "ns") {
        shi = ihi; slo = ilo
      } else if (unit == "us") {
        if (ihi >= 9223373) exit 2
        t = ilo * 1000
        shi = ihi * 1000 + int(t / B)
        slo = t % B
      } else if (unit == "ms") {
        if (ihi >= 9224) exit 2
        t = ilo * 1000000
        shi = ihi * 1000000 + int(t / B)
        slo = t % B
      } else if (unit == "s") {
        if (ihi > 9 || (ihi == 9 && ilo > 223372036)) exit 2
        shi = ihi * B + ilo; slo = 0
      } else if (unit == "m") {
        if (ihi > 0 || ilo > 153722867) exit 2
        shi = ilo * 60; slo = 0
      } else if (unit == "h") {
        if (ihi > 0 || ilo > 2562047) exit 2
        shi = ilo * 3600; slo = 0
      }
      if (shi > MAX_HI || (shi == MAX_HI && slo > MAX_LO)) exit 2
      fhi = 0; flo = 0
      if (fp != "") {
        if (unit == "ns") {
          unit_ns = 1.0
        } else if (unit == "us") {
          unit_ns = 1000.0
        } else if (unit == "ms") {
          unit_ns = 1000000.0
        } else if (unit == "s") {
          unit_ns = 1000000000.0
        } else if (unit == "m") {
          unit_ns = 60000000000.0
        } else if (unit == "h") {
          unit_ns = 3600000000000.0
        }
        # Match Go time.ParseDuration leadingFraction + float64(f)*(float64(unit)/scale).
        lf_hi = 0; lf_lo = 0; sc = 1.0; lf_ov = 0
        for (fk = 1; fk <= length(fp); fk++) {
          fd = substr(fp, fk, 1) + 0
          if (!lf_ov) {
            if (lf_hi > 922337203 || (lf_hi == 922337203 && lf_lo > 685477580)) {
              lf_ov = 1
            } else {
              nlo = lf_lo * 10 + fd
              nhi = lf_hi * 10 + int(nlo / B)
              nlo = nlo % B
              if (nhi > MAX_HI || (nhi == MAX_HI && nlo > MAX_LO)) {
                lf_ov = 1
              } else {
                lf_hi = nhi; lf_lo = nlo; sc *= 10.0
              }
            }
          }
        }
        fns = int((lf_hi * 1e9 + lf_lo) * (unit_ns / sc))
        fhi = int(fns / B)
        flo = fns % B
      }
      slo += flo
      if (slo >= B) { slo -= B; shi += 1 }
      shi += fhi
      if (shi > MAX_HI || (shi == MAX_HI && slo > MAX_LO)) exit 2
      tot_lo += slo
      if (tot_lo >= B) { tot_lo -= B; tot_hi += 1 }
      tot_hi += shi
      if (tot_hi > MAX_HI || (tot_hi == MAX_HI && tot_lo > MAX_LO)) exit 2
    }
    exit 0
  }' || fail 'Invalid --hot-window duration (expected e.g. 7d, 24h, 0s, max 106751d)'
}
cpa_v8_supported() {
  [[ "$1" =~ $semver_re ]] || fail 'Invalid CPA release'
  local major=$((10#${BASH_REMATCH[1]})) minor=$((10#${BASH_REMATCH[2]})) patch=$((10#${BASH_REMATCH[3]})) pre="${BASH_REMATCH[4]-}"
  if [ "$major" -lt 8 ] || { [ "$major" -eq 8 ] && [ "$minor" -eq 0 ] && [ "$patch" -eq 0 ] && [ -n "$pre" ]; }; then
    fail 'CPA must first be upgraded independently to a supported v8 release (v8.0.0 or later v8); Manager version does not qualify CPA'
  fi
  [ "$major" -eq 8 ] || fail 'Unsupported CPA major release; only CPA v8 releases (v8.0.0 or later v8) are supported'
}
cpa_image_tag_release() {
  local ref="$1" last repo tag
  [ -n "$ref" ] && [[ "$ref" != *@* ]] && [[ "$ref" != sha256:* ]] || return 1
  last="${ref##*/}"
  [[ "$last" == *:* ]] || return 1
  repo="${last%%:*}"; tag="${last#*:}"
  [ -n "$repo" ] && [ -n "$tag" ] && [[ "$tag" != *:* ]] && [ "$tag" != latest ] || return 1
  [[ "$tag" =~ $semver_re ]] || return 1
  printf '%s\n' "$tag"
}
valid_ipv4() {
  local ip="$1" rest octet count=0 octet_re='^(0|[1-9][0-9]{0,2})$'
  [[ "$ip" == *.* ]] && [[ "$ip" != .* ]] && [[ "$ip" != *. ]] && [[ "$ip" != *..* ]] || return 1
  rest="$ip."
  while [ -n "$rest" ]; do
    octet="${rest%%.*}"; rest="${rest#*.}"
    [[ "$octet" =~ $octet_re ]] && [ "$octet" -le 255 ] || return 1
    count=$((count + 1))
  done
  [ "$count" -eq 4 ]
}
valid_ipv6() {
  local addr="$1" left right part rest groups=0 compressed=0 hex_re='^[0-9a-f]{1,4}$' nonzero=0
  [ -n "$addr" ] && [[ "$addr" != *:::* ]] || return 1
  if [[ "$addr" == *::* ]]; then
    compressed=1
    left="${addr%%::*}"; right="${addr#*::}"
    [[ "$right" != *::* ]] || return 1
  else
    left="$addr"; right=''
  fi
  if [ -n "$left" ]; then
    [[ "$left" != :* ]] && [[ "$left" != *: ]] || return 1
    rest="$left:"
    while [ -n "$rest" ]; do
      part="${rest%%:*}"; rest="${rest#*:}"
      [[ "$part" =~ $hex_re ]] || return 1
      [ "$((16#$part))" -eq 0 ] || nonzero=1
      groups=$((groups + 1))
    done
  fi
  if [ -n "$right" ]; then
    [[ "$right" != :* ]] && [[ "$right" != *: ]] || return 1
    rest="$right:"
    while [ -n "$rest" ]; do
      part="${rest%%:*}"; rest="${rest#*:}"
      if [ -z "$rest" ] && [[ "$part" == *.* ]]; then
        valid_ipv4 "$part" || return 1
        [ "$part" = 0.0.0.0 ] || nonzero=1
        groups=$((groups + 2))
      else
        [[ "$part" =~ $hex_re ]] || return 1
        [ "$((16#$part))" -eq 0 ] || nonzero=1
        groups=$((groups + 1))
      fi
    done
  fi
  [ "$nonzero" = 1 ] || return 1
  if [ "$compressed" = 1 ]; then [ "$groups" -le 7 ]; else [ "$groups" -eq 8 ]; fi
}
canon_ipv6() {
  local lowered left right rest part words=() left_words=() right_words=()
  local oct1 oct2 oct3 oct4 fill i run_start=-1 run_len=0 best_start=-1 best_len=0 out=''
  lowered="$(printf '%s' "$1" | tr 'A-Z' 'a-z')"
  valid_ipv6 "$lowered" || return 1
  if [[ "$lowered" == *::* ]]; then
    left="${lowered%%::*}"
    right="${lowered#*::}"
  else
    left="$lowered"
    right=''
  fi
  if [ -n "$left" ]; then
    rest="$left:"
    while [ -n "$rest" ]; do
      part="${rest%%:*}"; rest="${rest#*:}"
      if [ -z "$rest" ] && [[ "$lowered" != *::* ]] && [[ "$part" == *.* ]]; then
        IFS=. read -r oct1 oct2 oct3 oct4 < <(printf '%s\n' "$part")
        left_words+=("$(( (10#$oct1 << 8) | 10#$oct2 ))" "$(( (10#$oct3 << 8) | 10#$oct4 ))")
      else
        left_words+=("$((16#$part))")
      fi
    done
  fi
  if [ -n "$right" ]; then
    rest="$right:"
    while [ -n "$rest" ]; do
      part="${rest%%:*}"; rest="${rest#*:}"
      if [ -z "$rest" ] && [[ "$part" == *.* ]]; then
        IFS=. read -r oct1 oct2 oct3 oct4 < <(printf '%s\n' "$part")
        right_words+=("$(( (10#$oct1 << 8) | 10#$oct2 ))" "$(( (10#$oct3 << 8) | 10#$oct4 ))")
      else
        right_words+=("$((16#$part))")
      fi
    done
  fi
  if [[ "$lowered" == *::* ]]; then
    fill=$((8 - ${#left_words[@]} - ${#right_words[@]}))
    [ "${#left_words[@]}" -eq 0 ] || words+=("${left_words[@]}")
    for ((i=0; i<fill; i++)); do words+=(0); done
    [ "${#right_words[@]}" -eq 0 ] || words+=("${right_words[@]}")
  else
    words=("${left_words[@]}")
  fi
  [ "${#words[@]}" -eq 8 ] || return 1
  for ((i=0; i<8; i++)); do
    if [ "${words[i]}" -eq 0 ]; then
      if [ "$run_len" -eq 0 ]; then run_start=$i; fi
      run_len=$((run_len + 1))
      if [ "$run_len" -ge 2 ] && [ "$run_len" -gt "$best_len" ]; then
        best_start=$run_start
        best_len=$run_len
      fi
    else
      run_len=0
    fi
  done
  i=0
  while [ "$i" -lt 8 ]; do
    if [ "$i" -eq "$best_start" ]; then
      if [ "$i" -eq 0 ]; then out='::'; else out="${out}::"; fi
      i=$((i + best_len))
      continue
    fi
    if [ -n "$out" ] && [[ "$out" != *:: ]]; then out="${out}:"; fi
    out="${out}$(printf '%x' "${words[i]}")"
    i=$((i + 1))
  done
  printf '%s\n' "$out"
}
canon_concrete_ip() {
  local raw="$1"
  raw="${raw#[}"; raw="${raw%]}"
  if [[ "$raw" == *:* ]]; then
    [ "$raw" != '::' ] && canon_ipv6 "$raw"
  else
    valid_ipv4 "$raw" && [ "$raw" != 0.0.0.0 ] && printf '%s\n' "$raw"
  fi
}
valid_origin_hostname() {
  local host="$1" rest label last='' count=0 label_re='^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$' digits_re='^[0-9]+$'
  [ -n "$host" ] && [ "${#host}" -le 253 ] || return 1
  [[ "$host" != .* ]] && [[ "$host" != *. ]] && [[ "$host" != *..* ]] || return 1
  rest="$host."
  while [ -n "$rest" ]; do
    label="${rest%%.*}"; rest="${rest#*.}"
    [[ "$label" =~ $label_re ]] || return 1
    last="$label"; count=$((count + 1))
  done
  if [ "$count" -gt 1 ] && [[ "$last" =~ $digits_re ]]; then return 1; fi
  return 0
}
normalize_public_origin() {
  local name="$1" raw="$2" lowered scheme authority ipv6_addr rest host port port_re='^[1-9][0-9]{0,4}$' digits_dots_re='^[0-9.]+$'
  scalar "$name" "$raw"
  [[ "$raw" != *[[:space:],@?#\\]* ]] || fail "$name must be a bare http(s)://host[:port] origin without credentials, path, query or fragment"
  [[ "$raw" != *[!$'\041'-$'\176']* ]] || fail "$name must use ASCII origin syntax (use punycode for IDNs)"
  lowered="$(printf '%s' "$raw" | tr 'A-Z' 'a-z')"
  [ "${lowered%/}" = "$lowered" ] || lowered="${lowered%/}"
  case "$lowered" in
    http://*) scheme=http; authority="${lowered#http://}" ;;
    https://*) scheme=https; authority="${lowered#https://}" ;;
    *) fail "$name must start with http:// or https://" ;;
  esac
  [ -n "$authority" ] && [[ "$authority" != */* ]] || fail "$name must not include a path"
  port=''
  if [[ "$authority" == \[* ]]; then
    [[ "$authority" == *\]* ]] || fail "Invalid IPv6 host or port in $name"
    ipv6_addr="${authority#\[}"; ipv6_addr="${ipv6_addr%%\]*}"
    rest="${authority#*\]}"
    [[ "$rest" != *\[* ]] && [[ "$rest" != *\]* ]] || fail "Invalid brackets in $name"
    if [ -n "$rest" ]; then
      [[ "$rest" == :* ]] || fail "Invalid IPv6 authority in $name"
      port="${rest#:}"
      [ -n "$port" ] || fail "Invalid port in $name"
    fi
    valid_ipv6 "$ipv6_addr" || fail "Invalid IPv6 literal in $name"
    host="[$ipv6_addr]"
  else
    [[ "$authority" != *\[* ]] && [[ "$authority" != *\]* ]] || fail "Invalid brackets in $name"
    if [[ "$authority" == *:* ]]; then
      host="${authority%%:*}"; port="${authority#*:}"
      [ -n "$port" ] && [[ "$port" != *:* ]] || fail "Invalid host or port in $name (wrap IPv6 in brackets)"
    else
      host="$authority"
    fi
    if [[ "$host" =~ $digits_dots_re ]]; then
      valid_ipv4 "$host" && [ "$host" != 0.0.0.0 ] || fail "Invalid IPv4 literal in $name"
    else
      valid_origin_hostname "$host" || fail "Invalid hostname in $name"
    fi
  fi
  if [ -n "$port" ]; then
    [[ "$port" =~ $port_re ]] && [ "$port" -le 65535 ] || fail "Invalid port in $name"
    if { [ "$scheme" = http ] && [ "$port" = 80 ]; } || { [ "$scheme" = https ] && [ "$port" = 443 ]; }; then port=''; fi
  fi
  normalized_origin="$scheme://$host${port:+:$port}"
}
normalize_public_host() {
  local name="$1" raw="$2" lowered candidate digits_dots_re='^[0-9.]+$'
  scalar "$name" "$raw"
  [[ "$raw" =~ ^[[:graph:]]+$ ]] || fail "$name must not contain whitespace or control characters"
  [[ "$raw" != *'://'* ]] && [[ "$raw" != */* ]] && [[ "$raw" != *\?* ]] && [[ "$raw" != *#* ]] && [[ "$raw" != *@* ]] && [[ "$raw" != *\\* ]] && [[ "$raw" != *,* ]] ||
    fail "$name must be a bare hostname or IP literal, not a URL"
  [[ "$raw" != *[!$'\041'-$'\176']* ]] || fail "$name must use ASCII syntax (use punycode for IDNs)"
  lowered="$(printf '%s' "$raw" | tr 'A-Z' 'a-z')"
  if [[ "$lowered" == \[*\] ]]; then
    candidate="${lowered#\[}"
    candidate="${candidate%\]}"
    [[ "$candidate" != *\[* ]] && [[ "$candidate" != *\]* ]] && valid_ipv6 "$candidate" ||
      fail "Invalid bracketed IPv6 literal in $name"
    normalized_public_host="$candidate"
    return 0
  fi
  [[ "$lowered" != *\[* ]] && [[ "$lowered" != *\]* ]] || fail "Invalid brackets in $name"
  if [[ "$lowered" == *:* ]]; then
    valid_ipv6 "$lowered" || fail "$name must be a hostname or non-wildcard IP without a port"
    normalized_public_host="$lowered"
    return 0
  fi
  if [[ "$lowered" =~ $digits_dots_re ]]; then
    valid_ipv4 "$lowered" && [ "$lowered" != 0.0.0.0 ] || fail "Invalid non-wildcard IPv4 literal in $name"
    normalized_public_host="$lowered"
    return 0
  fi
  valid_origin_hostname "$lowered" || fail "Invalid hostname in $name"
  normalized_public_host="$lowered"
}
valid_image_ref() {
  [[ "$1" =~ $image_ref_re ]] || fail 'Invalid image reference'
  case "$1" in
    sha256:*) [[ "$1" =~ ^sha256:[a-f0-9]{64}$ ]] || fail 'Invalid image digest identity' ;;
    *@sha256:*) [[ "${1#*@}" =~ ^sha256:[a-f0-9]{64}$ ]] || fail 'Invalid pinned image digest' ;;
    *:latest|*:slim|*:full) fail 'Choose an explicit v2 release tag or digest' ;;
    *:*) ;;
    *) fail 'Explicit image tag or digest required' ;;
  esac
}
clean_container_path() {
  local name="$1" p="$2"
  [[ "$p" == /* ]] || fail "$name must be an absolute container path"
  [[ "$p" != *//* ]] && [[ "$p" != */. ]] && [[ "$p" != */.. ]] &&
    [[ "$p" != */./* ]] && [[ "$p" != */../* ]] || fail "$name must be a clean container path without dot segments"
  [ "$p" = / ] || p="${p%/}"
  printf '%s\n' "$p"
}
canonical_path() {
  local input="$1" hops="${2:-0}" p cur=/ rest seg next link_target missing=0
  [ "$hops" -le 20 ] || fail "Too many symbolic links while resolving path: $input"
  if [[ "$input" == /* ]]; then p="$input"; else p="$(pwd -P)/$input"; fi
  rest="${p#/}/"
  while [ -n "$rest" ]; do
    seg="${rest%%/*}"; rest="${rest#*/}"
    [ -n "$seg" ] && [ "$seg" != . ] || continue
    if [ "$seg" = .. ]; then
      cur="${cur%/*}"; [ -n "$cur" ] || cur=/
      [ ! -d "$cur" ] || missing=0
      continue
    fi
    next="${cur%/}/$seg"
    if [ "$missing" = 0 ]; then
      if [ -d "$next" ]; then
        cur="$(cd -P -- "$next" 2>/dev/null && pwd -P)" || fail "Cannot resolve directory: $input"
      elif [ -L "$next" ]; then
        link_target="$(readlink "$next")" || fail "Cannot read symbolic link: $next"
        if [[ "$link_target" == /* ]]; then
          cur="$(canonical_path "$link_target" "$((hops + 1))")" || exit 1
        else
          cur="$(canonical_path "${cur%/}/$link_target" "$((hops + 1))")" || exit 1
        fi
        [ -d "$cur" ] || missing=1
      else
        cur="$next"; missing=1
      fi
    else
      cur="$next"
    fi
  done
  printf '%s\n' "$cur"
}
paths_overlap() {
  local left="$1" right="$2"
  [ "$left" = "$right" ] || [ "$left" = / ] || [ "$right" = / ] || [[ "$left" == "$right/"* ]] || [[ "$right" == "$left/"* ]]
}
valid_control_prefix() {
  local p="$1" prefix_re='^/[A-Za-z0-9._~$&+,/:;=@-]+$'
  [ -n "$p" ] && [ "$p" != / ] && [[ "$p" =~ $prefix_re ]] || return 1
  [[ "$p" != *//* ]] && [[ "$p" != */ ]] && [[ "$p" != */. ]] && [[ "$p" != */.. ]] &&
    [[ "$p" != */./* ]] && [[ "$p" != */../* ]]
}
decode_json_prefix() {
  local v="$1" esc='\u0026'
  while [[ "$v" == *"$esc"* ]]; do
    v="${v%%"$esc"*}&${v#*"$esc"}"
  done
  printf '%s\n' "$v"
}
inspect() { docker inspect --format "$2" "$1"; }
label() { inspect "$1" "{{with index .Config.Labels \"$2\"}}{{.}}{{end}}"; }
image_label() { docker image inspect --format "{{with index .Config.Labels \"$2\"}}{{.}}{{end}}" "$1"; }
env_value() {
  # Deliberately select one non-secret field. Never persist raw inspect/env.
  local raw line result='' found=0
  raw="$(inspect "$1" "{{range .Config.Env}}{{if eq (index (split . \"=\") 0) \"$2\"}}{{println .}}{{end}}{{end}}")"
  while IFS= read -r line; do
    case "$line" in "$2="*) result="${line#*=}"; found=1 ;; esac
  done <<< "$raw"
  [ "$found" = 0 ] || printf '%s\n' "$result"
}
env_nonempty() {
  # Detect non-empty presence of a variable without reading or emitting its secret value.
  # Requires exit status 0 and trailing X sentinel so inspect failures fail closed.
  local raw rc=0
  raw="$(inspect "$1" "{{range .Config.Env}}{{if eq (index (split . \"=\") 0) \"$2\"}}{{if ne . \"$2=\"}}{{println \"1\"}}{{end}}{{end}}{{end}}X")" || rc=$?
  [ "$rc" -eq 0 ] && [[ "$raw" == *X ]] || fail "Cannot inspect environment presence for $2"
  raw="${raw%X}"
  [ -n "$raw" ]
}
env_assert_absent_or_empty() {
  local label="$1" container_ref="$2" key="$3" err_msg="$4" raw rc=0
  raw="$(inspect "$container_ref" "{{range .Config.Env}}{{if eq (index (split . \"=\") 0) \"$key\"}}{{if ne . \"$key=\"}}{{println \"1\"}}{{end}}{{end}}{{end}}X")" || rc=$?
  [ "$rc" -eq 0 ] && [[ "$raw" == *X ]] || fail "Cannot inspect environment presence for $label"
  raw="${raw%X}"
  [ -z "$raw" ] || fail "$err_msg"
}
resolved_env_defined=0
resolved_env_value=''
env_scalar_value() {
  # Loss-free read of a single env entry: propagates inspect exit status, requires
  # the trailing X sentinel before interpreting empty output as absence, and
  # preserves embedded/trailing newlines without echoing secret values.
  local label="$1" container_ref="$2" key="$3" raw entry val rc=0
  raw="$(inspect "$container_ref" "{{range .Config.Env}}{{if eq (index (split . \"=\") 0) \"$key\"}}{{printf \"%s\\n\" .}}{{end}}{{end}}X")" || rc=$?
  [ "$rc" -eq 0 ] && [[ "$raw" == *X ]] || fail "Cannot inspect environment entry for $label"
  raw="${raw%X}"
  if [ -z "$raw" ]; then
    resolved_env_defined=0
    resolved_env_value=''
    return 0
  fi
  entry="${raw%$'\n'}"
  [[ "$entry" != *$'\n'* ]] && [[ "$entry" != *$'\r'* ]] || fail "$label has a multiline or duplicate environment entry"
  val="${entry#*=}"
  if [ -n "$val" ]; then
    [[ "$val" != *$'\t'* ]] && [[ "$val" != *[$'\001'-$'\037'$'\177']* ]] || fail "$label contains control characters"
  fi
  resolved_env_defined=1
  resolved_env_value="$val"
}
valid_tz_value() {
  local v="$1"
  [ -n "$v" ] && [ "${#v}" -le 128 ] || return 1
  [[ "$v" =~ ^[A-Za-z0-9._+-]+(/[A-Za-z0-9._+-]+)*$ ]] || return 1
  [[ "$v" != .* ]] && [[ "$v" != */.* ]] && [[ "$v" != *..* ]]
}
valid_inherited_env_name() {
  local k="$1"
  [[ "$k" =~ ^[A-Za-z_][A-Za-z0-9_]*$ ]] || fail 'Invalid --inherit-env variable name'
  case "$k" in
    PATH|HOME|USER|LOGNAME|SHELL|PWD|OLDPWD|TMPDIR|TZ|IFS|ENV|BASH_ENV|PORT|HOST|HOSTNAME|HTTP_ADDR|PANEL_PATH|LISTEN_ADDR|VERSION|SOURCE_COMMIT|BUILD_DATE)
      fail "--inherit-env forbids reserved or internal variable: $k" ;;
    GO*|LD_*|DYLD_*|USAGE_*|CPA_*|CPAMP_*|DOCKER_*|COMPOSE_*)
      fail "--inherit-env forbids reserved or internal variable: $k" ;;
  esac
}
resolved_restart_policy=''
read_restart_policy() {
  local raw name count rc=0
  raw="$(inspect "$1" '{{.HostConfig.RestartPolicy.Name}}:{{.HostConfig.RestartPolicy.MaximumRetryCount}}')" || rc=$?
  [ "$rc" -eq 0 ] || fail 'Cannot inspect container restart policy'
  name="${raw%%:*}"; count="${raw#*:}"
  case "$name" in
    ''|no) resolved_restart_policy=no ;;
    always) resolved_restart_policy=always ;;
    unless-stopped) resolved_restart_policy=unless-stopped ;;
    on-failure)
      if [ -z "$count" ] || [ "$count" = 0 ]; then
        resolved_restart_policy=on-failure
      elif [[ "$count" =~ ^[1-9][0-9]{0,5}$ ]]; then
        resolved_restart_policy="on-failure:$count"
      else
        fail "Unsupported container restart policy retry count: $raw"
      fi ;;
    *) fail "Unsupported container restart policy: $name" ;;
  esac
}
valid_restart_policy() {
  [[ "$1" =~ ^(no|always|unless-stopped|on-failure(:[1-9][0-9]{0,5})?)$ ]]
}
mounts() { inspect "$1" '{{range .Mounts}}{{printf "%s\t" .Type}}{{if .Name}}{{.Name}}{{else}}-{{end}}{{printf "\t"}}{{if .Source}}{{.Source}}{{else}}-{{end}}{{printf "\t%s\t%t\n" .Destination .RW}}{{end}}'; }
tmpfs_destinations() { inspect "$1" '{{range $dst,$opts := .HostConfig.Tmpfs}}{{println $dst}}{{end}}'; }
manager_port_signature() {
  inspect "$1" '{{if .HostConfig.PublishAllPorts}}publish-all;{{end}}{{range $p,$bindings := .HostConfig.PortBindings}}{{if eq $p "18317/tcp"}}{{range $bindings}}{{printf "%s:%s;" .HostIp .HostPort}}{{end}}{{end}}{{end}}'
}
mount_at() {
  local container="$1" destination="$2" mount_lines kind name source target rw found=0 matched_record=''
  mount_lines="$(mounts "$container")" || exit 1
  while IFS=$'\t' read -r kind name source target rw; do
    [ -n "$kind" ] || continue
    [ "$target" = "$destination" ] || continue
    [ "$found" = 0 ] || fail "Multiple mounts at $destination"
    found=1
    case "$rw" in true|false) ;; *) fail "Invalid mount RW state at $destination" ;; esac
    case "$kind" in
      volume) [ "$name" != - ] || fail "Invalid empty volume name at $destination"; mount_value volume "$name"; matched_record="volume"$'\t'"$name"$'\t'"$rw" ;;
      bind) [ "$source" != - ] || fail "Invalid empty bind source at $destination"; mount_value bind "$source"; [ "$source" != / ] || fail 'Root host mount is forbidden'; matched_record="bind"$'\t'"$source"$'\t'"$rw" ;;
      *) fail "Unsupported mount type $kind" ;;
    esac
  done <<< "$mount_lines"
  [ "$found" = 0 ] || printf '%s\n' "$matched_record"
}
resolve_mount() {
  local result rest rc=0
  result="$(mount_at "$1" "$2")" || rc=$?
  [ "$rc" -eq 0 ] || exit "$rc"
  [ -n "$result" ] || return 1
  resolved_type="${result%%$'\t'*}"
  rest="${result#*$'\t'}"
  resolved_source="${rest%%$'\t'*}"
  resolved_rw="${rest#*$'\t'}"
}
mount_arg() { printf 'type=%s,src=%s,dst=%s%s' "$1" "$2" "$3" "${4:-}"; }
active_probe_id=''
state_lock_dir=''
state_lock_held=0
state_dir_uncommitted=0
cleanup_mount_probe() {
  local pid="$active_probe_id"
  active_probe_id=''
  [ -n "$pid" ] || return 0
  if [ "$pid" != "${manager_id:-}" ] && [ "$pid" != "${cpa_id:-}" ] && [ "$pid" != "${target_id:-}" ] &&
     [ "$(label "$pid" dev.cpamp.upgrade.mount-probe 2>/dev/null || true)" = "${operation:-}" ] &&
     [ "$(inspect "$pid" '{{.State.Running}}' 2>/dev/null || true)" = false ]; then
    docker container rm "$pid" >/dev/null 2>&1 || true
  fi
}
remove_mount_probe() {
  local pid="$active_probe_id"
  active_probe_id=''
  [ -n "$pid" ] || return 0
  [ "$pid" != "${manager_id:-}" ] && [ "$pid" != "${cpa_id:-}" ] && [ "$pid" != "${target_id:-}" ] || fail 'Mount probe collided with service container'
  [ "$(label "$pid" dev.cpamp.upgrade.mount-probe)" = "$operation" ] || fail 'Mount probe label verification failed'
  [ "$(inspect "$pid" '{{.State.Running}}')" = false ] || fail 'Mount probe must never be started'
  docker container rm "$pid" >/dev/null
}
acquire_state_lock() {
  local holder_pid=''
  [ -n "${state_dir:-}" ] && [ ! -L "$state_dir" ] && [ -d "$state_dir" ] || fail "State directory is missing or invalid: ${state_dir:-}"
  state_lock_dir="$state_dir/.lock"
  [ ! -L "$state_lock_dir" ] || fail "State lock path must not be a symlink: $state_lock_dir"
  if ! mkdir -m 700 "$state_lock_dir" 2>/dev/null; then
    if [ ! -L "$state_lock_dir/pid" ]; then
      holder_pid="$(cat "$state_lock_dir/pid" 2>/dev/null || true)"
    fi
    [[ "$holder_pid" =~ ^[0-9]+$ ]] || holder_pid=''
    fail "Another upgrade or rollback operation${holder_pid:+ (PID $holder_pid)} already holds $state_lock_dir"
  fi
  state_lock_held=1
  printf '%s\n' "$$" > "$state_lock_dir/pid"
  chmod 600 "$state_lock_dir/pid"
}
check_unheld_state_lock() {
  local holder_pid='' candidate_lock="$state_dir/.lock"
  [ ! -L "$candidate_lock" ] || fail "State lock path must not be a symlink: $candidate_lock"
  if [ -e "$candidate_lock" ]; then
    if [ ! -L "$candidate_lock/pid" ]; then
      holder_pid="$(cat "$candidate_lock/pid" 2>/dev/null || true)"
    fi
    [[ "$holder_pid" =~ ^[0-9]+$ ]] || holder_pid=''
    fail "Another upgrade or rollback operation${holder_pid:+ (PID $holder_pid)} already holds $candidate_lock"
  fi
}
release_state_lock() {
  if [ "$state_lock_held" = 1 ] && [ -n "$state_lock_dir" ]; then
    if [ -d "$state_lock_dir" ] && [ ! -L "$state_lock_dir" ] && {
      [ "$(cat "$state_lock_dir/pid" 2>/dev/null || true)" = "$$" ] ||
      { [ ! -e "$state_lock_dir/pid" ] && [ ! -L "$state_lock_dir/pid" ]; }
    }; then
      rm -f "$state_lock_dir/pid" 2>/dev/null || true
      rmdir "$state_lock_dir" 2>/dev/null || true
    fi
    state_lock_held=0
  fi
  if [ "$state_dir_uncommitted" = 1 ] && [ -n "${state_dir:-}" ] && [ ! -L "$state_dir" ] && [ ! -e "$state_dir/manifest" ]; then
    rmdir "$state_dir" 2>/dev/null || true
    state_dir_uncommitted=0
  fi
}
diag_err_file=''
staged_detach_override=''
trim_diagnostic_stderr() {
  local err_file="$1" summary=''
  [ -s "$err_file" ] || return 0
  summary="$(head -c 4096 < "$err_file" | tr '\r\n\t' '   ' | tr -d '\000-\010\013\014\016-\037\177' | sed -e 's/  */ /g' -e 's/^ //' -e 's/ $//')"
  if [ "${#summary}" -gt 400 ]; then
    summary="${summary:0:400}..."
  fi
  printf '%s' "$summary"
}
cleanup_on_exit() {
  [ -z "${diag_err_file:-}" ] || rm -f "$diag_err_file" 2>/dev/null || true
  [ -z "${staged_detach_override:-}" ] || rm -f "$staged_detach_override" 2>/dev/null || true
  cleanup_mount_probe
  release_state_lock
}
volume_identity() {
  [ "$(docker volume inspect --format '{{with index .Labels "dev.cpamp.upgrade.operation"}}{{.}}{{end}}' "$1")" = "$operation" ] || fail "Volume belongs to another operation: $1"
}
ensure_volume() {
  if ! docker volume inspect "$1" >/dev/null 2>&1; then docker volume create --label "dev.cpamp.upgrade.operation=$operation" "$1" >/dev/null; fi
  volume_identity "$1"
}
assert_distinct_operation_volumes() {
  if [ "$target_topology" = single-bind-data ]; then
    if [ "$source_type" = volume ]; then
      [ "$source_source" != "$backup_volume" ] || fail 'Source volume collides with target backup volume'
    fi
    if [ "$cpa_auth_type" = volume ]; then
      [ "$cpa_auth_source" != "$backup_volume" ] || fail 'CPA auth volume collides with target backup volume'
    fi
    return 0
  fi
  if [ "$source_type" = volume ]; then
    [ "$source_source" != "$target_volume" ] && [ "$source_source" != "$backup_volume" ] && [ "$source_source" != "$runtime_volume" ] || fail 'Source volume collides with target operation volumes'
  fi
  if [ "$cpa_auth_type" = volume ]; then
    [ "$cpa_auth_source" != "$target_volume" ] && [ "$cpa_auth_source" != "$backup_volume" ] && [ "$cpa_auth_source" != "$runtime_volume" ] || fail 'CPA auth volume collides with target operation volumes'
  fi
}
verify_existing_operation_volumes() {
  assert_distinct_operation_volumes
  local vol
  if [ "$target_topology" = single-bind-data ]; then
    [ -d "$target_data_dir" ] && [ ! -L "$target_data_dir" ] || fail "Missing or symlinked target data directory: $target_data_dir"
    docker volume inspect "$backup_volume" >/dev/null 2>&1 || fail "Missing required operation volume: $backup_volume"
    volume_identity "$backup_volume"
    return 0
  fi
  for vol in "$target_volume" "$backup_volume" "$runtime_volume"; do
    docker volume inspect "$vol" >/dev/null 2>&1 || fail "Missing required operation volume: $vol"
    volume_identity "$vol"
  done
}
target_mount_args=()
build_target_mounts() {
  if [ "$target_topology" = single-bind-data ]; then
    target_mount_args=(
      --mount "type=bind,src=$target_data_dir,dst=/data"
      --mount "type=volume,src=$backup_volume,dst=/upgrade/backup,readonly"
      --mount "$(mount_arg "$source_type" "$source_source" /upgrade/source ,readonly)"
    )
  else
    target_mount_args=(
      --mount "type=volume,src=$target_volume,dst=/data"
      --mount "type=volume,src=$runtime_volume,dst=/runtime"
      --mount "type=volume,src=$backup_volume,dst=/upgrade/backup,readonly"
      --mount "$(mount_arg "$source_type" "$source_source" /upgrade/source ,readonly)"
    )
  fi
  if [ "$mode" = managed ]; then
    target_mount_args+=(--mount "$(mount_arg "$cpa_config_type" "$cpa_config_source" /upgrade/cpa/config.yaml ,readonly)")
    if [ -n "$cpa_auth_source" ]; then
      target_mount_args+=(--mount "$(mount_arg "$cpa_auth_type" "$cpa_auth_source" /upgrade/auths ,readonly)")
    fi
  fi
}
validate_host_bind_dir_syntax() {
  local label="$1" p="$2"
  mount_value "$label" "$p"
  [[ "$p" == /* ]] && [ "$p" != / ] || fail "$label must be an absolute host directory path (not /)"
  [[ "$p" != *//* ]] && [[ "$p" != */. ]] && [[ "$p" != */.. ]] &&
    [[ "$p" != */./* ]] && [[ "$p" != */../* ]] || fail "$label must be a clean path without dot segments"
}
validate_scratch_dir_path() {
  local raw="$1" cur='/' rest seg next canon_tail
  validate_host_bind_dir_syntax --scratch-dir "$raw"
  [ "$raw" = / ] || raw="${raw%/}"
  [ ! -L "$raw" ] || fail "--scratch-dir must not be a symlink: $raw"
  if [ -e "$raw" ] && [ ! -d "$raw" ]; then
    fail "--scratch-dir must be a directory: $raw"
  fi
  rest="${raw#/}/"
  while [ -n "$rest" ]; do
    seg="${rest%%/*}"; rest="${rest#*/}"
    [ -n "$seg" ] || continue
    next="${cur%/}/$seg"
    if [ -L "$next" ]; then
      if [ "$next" = /tmp ] || [ "$next" = /var ]; then
        cur="$next"
        continue
      fi
      fail "--scratch-dir must not traverse a symlink: $next"
    fi
    if [ -e "$next" ]; then
      [ -d "$next" ] || fail "--scratch-dir ancestor is not a directory: $next"
    else
      break
    fi
    cur="$next"
  done
  canon_tail="$(canonical_path "$raw")" || exit 1
  [ "$canon_tail" != / ] || fail '--scratch-dir cannot resolve to /'
  [ ! -L "$canon_tail" ] || fail "--scratch-dir must not be a symlink: $canon_tail"
  if [ -e "$canon_tail" ] && [ ! -d "$canon_tail" ]; then
    fail "--scratch-dir must be a directory: $canon_tail"
  fi
  mount_value --scratch-dir "$canon_tail"
  scratch_dir="$canon_tail"
}
ensure_scratch_dir_ready() {
  [ -n "$scratch_dir" ] || return 0
  validate_scratch_dir_path "$scratch_dir"
  if [ ! -e "$scratch_dir" ]; then
    (umask 077 && mkdir -p "$scratch_dir") || fail "Cannot create --scratch-dir: $scratch_dir"
  fi
  [ ! -L "$scratch_dir" ] && [ -d "$scratch_dir" ] || fail "--scratch-dir must be an unlinked directory: $scratch_dir"
  scratch_dir="$(canonical_path "$scratch_dir")" || exit 1
  check_state_dir_isolation
}
validate_target_data_dir_ready() {
  local dir="$1" require_empty="${2:-0}" entries='' first_entry=''
  [ -e "$dir" ] || fail "Target data directory does not exist: $dir"
  [ ! -L "$dir" ] || fail "Target data directory must not be a symlink: $dir"
  [ -d "$dir" ] || fail "Target data directory is not a directory: $dir"
  if [ "$require_empty" = 1 ]; then
    entries="$(LC_ALL=C ls -A -- "$dir" && printf .)" ||
      fail "Failed to inspect target data directory entries: $dir"
    entries="${entries%.}"
    if [ -n "$entries" ]; then
      first_entry="${entries%%$'\n'*}"
      fail "Target data directory is not empty: $dir (found ${first_entry:-<entry>})"
    fi
  fi
}
valid_storage_id() {
  local id="$1"
  [[ "$id" =~ ^[A-Za-z0-9][A-Za-z0-9._:-]{7,127}$ ]] && [[ "$id" != *..* ]]
}
generate_storage_id() {
  local raw=''
  if [ -r /dev/urandom ] && command -v od >/dev/null 2>&1; then
    raw="$(dd if=/dev/urandom bs=16 count=1 2>/dev/null | LC_ALL=C od -An -tx1 | tr -d ' \t\r\n')"
  fi
  if [[ "$raw" =~ ^[a-f0-9]{32}$ ]]; then
    printf 'cpamp-storage-%s\n' "$raw"
    return 0
  fi
  fail 'Unable to generate cryptographic storage ID'
}
run_storage_check_probe() {
  local data_dir="$1" mode_flag="$2" expect_id="${3:-}" out_json='' check_args=(--data-dir /data)
  case "$mode_flag" in
    require-empty) check_args+=(--require-empty) ;;
    require-empty-or-self-init)
      [ -n "$expect_id" ] || fail 'require-empty-or-self-init requires an expected storage ID'
      check_args+=(--require-empty --init-storage-id --expect-storage-id "$expect_id") ;;
    init-storage-id)
      check_args+=(--init-storage-id)
      [ -z "$expect_id" ] || check_args+=(--expect-storage-id "$expect_id") ;;
    expect-storage-id)
      check_args+=(--expect-storage-id "$expect_id") ;;
    *) fail "Invalid storage check probe mode: $mode_flag" ;;
  esac
  check_args+=(--json)
  out_json="$(docker run --rm --no-healthcheck --network none --user 0:0 \
    --mount "type=bind,src=$data_dir,dst=/data" \
    --entrypoint /usr/local/bin/cpamp-launcher \
    "$image_id" storage-check "${check_args[@]}")" ||
    fail "Target data directory failed cpamp-launcher storage-check ($data_dir): ${out_json:-check container stderr}"
  [[ "$out_json" =~ \"ok\"[[:space:]]*:[[:space:]]*true ]] ||
    fail "Target data directory storage-check did not report ok=true ($data_dir): $out_json"
}
probe_daemon_bind_sources() {
  local probe_mode="$1" need_probe=0 probe_id
  target_source_source="$source_source"
  target_cpa_config_source=''
  target_cpa_auth_source=''
  if [ "$mode" = managed ]; then
    target_cpa_config_source="$cpa_config_source"
    target_cpa_auth_source="$cpa_auth_source"
  fi
  [ "$target_topology" != single-bind-data ] || need_probe=1
  [ "$source_type" != bind ] || need_probe=1
  if [ "$mode" = managed ]; then
    [ "$cpa_config_type" != bind ] || [ -z "$cpa_config_source" ] || need_probe=1
    [ "$cpa_auth_type" != bind ] || [ -z "$cpa_auth_source" ] || need_probe=1
  fi
  if [ "$probe_mode" = resume ]; then
    verify_existing_operation_volumes
  fi
  [ "$need_probe" = 1 ] || return 0
  assert_distinct_operation_volumes
  case "$probe_mode" in
    init)
      if [ "$target_topology" = single-bind-data ]; then
        validate_target_data_dir_ready "$target_data_dir" 1
        run_storage_check_probe "$target_data_dir" require-empty
        ensure_volume "$backup_volume"
      else
        ensure_volume "$target_volume"; ensure_volume "$backup_volume"; ensure_volume "$runtime_volume"
      fi ;;
    resume) ;;
    *) fail "Invalid mount probe mode: $probe_mode" ;;
  esac
  build_target_mounts
  local probe_args=(create --network none --label "dev.cpamp.upgrade.mount-probe=$operation" "${target_mount_args[@]}" --entrypoint /usr/local/bin/cpamp "$image_id" upgrade --help)
  probe_id="$(docker "${probe_args[@]}")"
  [[ "$probe_id" =~ ^[a-f0-9]{64}$ ]] || fail 'Mount normalization probe did not return a valid container ID'
  active_probe_id="$probe_id"
  resolve_mount "$probe_id" /data || fail 'Mount probe missing /data'
  if [ "$target_topology" = single-bind-data ]; then
    [ "$resolved_type:$resolved_rw" = 'bind:true' ] || fail 'Mount probe altered single-dir /data bind mount'
    target_data_daemon_source="$resolved_source"
    if resolve_mount "$probe_id" /runtime 2>/dev/null; then
      fail 'Single-bind-data mount probe must not mount /runtime'
    fi
  else
    [ "$resolved_type:$resolved_source:$resolved_rw" = "volume:$target_volume:true" ] || fail 'Mount probe altered /data mount'
    resolve_mount "$probe_id" /runtime || fail 'Mount probe missing /runtime'
    [ "$resolved_type:$resolved_source:$resolved_rw" = "volume:$runtime_volume:true" ] || fail 'Mount probe altered /runtime mount'
  fi
  resolve_mount "$probe_id" /upgrade/backup || fail 'Mount probe missing /upgrade/backup'
  [ "$resolved_type:$resolved_source:$resolved_rw" = "volume:$backup_volume:false" ] || fail 'Mount probe altered /upgrade/backup mount'
  resolve_mount "$probe_id" /upgrade/source || fail 'Mount probe missing /upgrade/source'
  [ "$resolved_type:$resolved_rw" = "$source_type:false" ] || fail 'Mount probe altered /upgrade/source type or access mode'
  if [ "$source_type" = volume ]; then
    [ "$resolved_source" = "$source_source" ] || fail 'Mount probe altered /upgrade/source volume'
  fi
  target_source_source="$resolved_source"
  if [ "$mode" = managed ]; then
    if [ "$cpa_config_type" = bind ] && [ -n "$cpa_config_source" ]; then
      resolve_mount "$probe_id" /upgrade/cpa/config.yaml || fail 'Mount probe missing CPA config mount'
      [ "$resolved_type:$resolved_rw" = 'bind:false' ] || fail 'Mount probe altered CPA config type or access mode'
      target_cpa_config_source="$resolved_source"
    fi
    if [ -n "$cpa_auth_source" ]; then
      resolve_mount "$probe_id" /upgrade/auths || fail 'Mount probe missing CPA auth mount'
      [ "$resolved_type:$resolved_rw" = "$cpa_auth_type:false" ] || fail 'Mount probe altered CPA auth type or access mode'
      if [ "$cpa_auth_type" = volume ]; then
        [ "$resolved_source" = "$cpa_auth_source" ] || fail 'Mount probe altered CPA auth volume'
      fi
      target_cpa_auth_source="$resolved_source"
    fi
  fi
  remove_mount_probe
}
confirm() {
  local reply
  [ "$confirmed" = 1 ] && return
  [ -t 0 ] || fail 'Confirmation required; review the plan and pass --confirm'
  printf '%s ' "$1"; IFS= read -r reply
  [ "$reply" = "$2" ] || fail 'Not confirmed; no source service was stopped'
}
confirm_cpa_stop_import() {
  local reply
  [ "$mode" = managed ] || return 0
  [ "$cpa_stop_import_authorized" = 1 ] && return 0
  if [ "$authorize_cpa_stop_import" = 1 ]; then
    cpa_stop_import_authorized=1
    return 0
  fi
  if [ "$confirmed" = 1 ]; then
    fail 'Managed mode requires explicit CPA stop/import authorization: pass --authorize-cpa-stop-import only if this CPA is exclusively owned and may be stopped and imported, or pass --mode external to keep it running'
  fi
  [ -t 0 ] || fail 'Managed mode requires explicit CPA stop/import authorization; review the plan and pass --authorize-cpa-stop-import or --mode external'
  printf '%s ' "Type STOP-CPA-IMPORT to confirm CPA $cpa_id is exclusively owned, stop it, and import its config/auths:"
  IFS= read -r reply
  [ "$reply" = STOP-CPA-IMPORT ] || fail 'CPA stop/import not authorized; no source service was stopped (pass --mode external to keep the CPA running)'
  cpa_stop_import_authorized=1
}

image=''; manager=''; source_destination=''; source_version=''; cpa=''; cpa_version=''
mode=''; extra_network=''; public_host=''; public_origin=''; env_public_origin="${CPAMP_PUBLIC_ORIGIN:-}"
inherited_env_names=''; target_data_dir=''; scratch_dir=''
history_mode=''; hot_window=''; hot_window_set=0; detach_backfill_source=0
handoff_compose=0; compose_file=''; compose_project=''; handoff_env_file=''
state_dir=''; confirmed=0; authorize_cpa_stop_import=0; rollback=0; plan_only=0
confirm_v2_removed=0

# The manifest is a data file, not an env file or a second migration journal.
# Docker labels bind these deployment resources; upgrade_operations remains the
# sole authority for data stages, gap decisions and completion.
keys=(manifest_version target_topology target_data_dir target_data_daemon_source target_storage_id handoff_compose_file handoff_env_file handoff_project handoff_container_id handoff_backfill_active operation manager_id manager_image source_destination source_type source_source target_source_source source_version manager_running manager_restart_policy cpa_id cpa_image cpa_running cpa_restart_policy cpa_version cpa_config_type cpa_config_source target_cpa_config_source cpa_auth_destination cpa_auth_type cpa_auth_source target_cpa_auth_source cpa_stop_import_authorized mode history_mode hot_window image_ref image_id image_revision image_version target_name target_id target_volume backup_volume runtime_volume host_ip host_ips host_port published_ports networks extra_network public_host public_origin manager_tz inherited_env_names phase)
write_state() {
  local key tmp="$state_dir/manifest.$$.new"
  [ ! -e "$tmp" ] && [ ! -L "$tmp" ] || fail 'Unexpected manifest staging file; preserve it and investigate'
  (
    set -o noclobber
    for key in "${keys[@]}"; do
      if [ -z "$manifest_version" ]; then
        case "$key" in
          manifest_version|target_topology|target_data_dir|target_data_daemon_source|target_storage_id|handoff_compose_file|handoff_env_file|handoff_project|handoff_container_id) continue ;;
        esac
      elif [ "$has_handoff_keys" = 0 ]; then
        case "$key" in
          handoff_compose_file|handoff_env_file|handoff_project|handoff_container_id) continue ;;
        esac
      fi
      if [ "$has_target_mount_sources" = 0 ]; then
        case "$key" in
          target_source_source|target_cpa_config_source|target_cpa_auth_source) continue ;;
        esac
      fi
      if [ "$has_restart_policy_keys" = 0 ]; then
        case "$key" in
          manager_restart_policy|cpa_restart_policy) continue ;;
        esac
      fi
      if [ "$key" = cpa_stop_import_authorized ] && [ "$cpa_stop_import_authorized" != 1 ]; then
        continue
      fi
      printf '%s\t%s\n' "$key" "${!key}"
    done
  ) > "$tmp"
  mv "$tmp" "$state_dir/manifest"
  state_dir_uncommitted=0
}
manifest_version=''; target_topology=''; target_data_daemon_source=''; target_storage_id=''
handoff_compose_file=''; handoff_project=''; handoff_container_id=''; handoff_backfill_active='0'
has_target_mount_sources=0
has_restart_policy_keys=0
has_handoff_keys=0
cpa_stop_import_authorized=''
load_state() {
  [ -f "$state_dir/manifest" ] && [ ! -L "$state_dir/manifest" ] || fail 'State manifest is not a regular file'
  parse_state < "$state_dir/manifest"
}
parse_state() {
  local line key value allowed seen='|' target_mount_keys=0 restart_policy_keys=0 handoff_keys_count=0 bind_keys_count=0
  manifest_version=''; target_topology=''; target_data_dir=''; target_data_daemon_source=''; target_storage_id=''
  handoff_compose_file=''; handoff_env_file=''; handoff_project=''; handoff_container_id=''; handoff_backfill_active='0'
  history_mode='full'; hot_window=''
  public_origin=''
  cpa_auth_destination=''
  manager_restart_policy=''; cpa_restart_policy=''
  host_ips=''; manager_tz=''; inherited_env_names=''
  target_source_source=''; target_cpa_config_source=''; target_cpa_auth_source=''
  has_target_mount_sources=0
  has_restart_policy_keys=0
  has_handoff_keys=0
  cpa_stop_import_authorized=''
  while IFS= read -r line; do
    [[ "$line" == *$'\t'* ]] || fail 'Malformed manifest line'
    key="${line%%$'\t'*}"; value="${line#*$'\t'}"
    [ -n "$key" ] && [[ "$value" != *$'\t'* ]] || fail 'Malformed manifest column'
    allowed=0
    for candidate in "${keys[@]}"; do [ "$candidate" != "$key" ] || allowed=1; done
    [ "$allowed" = 1 ] || fail 'Unknown manifest key'
    [[ "$seen" != *"|$key|"* ]] || fail 'Repeated manifest key'
    seen="$seen$key|"
    [ -z "$value" ] || scalar "$key" "$value"
    printf -v "$key" '%s' "$value"
  done
  for key in "${keys[@]}"; do
    case "$key" in
      manifest_version|target_topology|target_data_dir|target_data_daemon_source|target_storage_id|handoff_compose_file|handoff_env_file|handoff_project|handoff_container_id|handoff_backfill_active|history_mode|hot_window|public_origin|cpa_auth_destination|cpa_stop_import_authorized|target_source_source|target_cpa_config_source|target_cpa_auth_source|manager_restart_policy|cpa_restart_policy|host_ips|manager_tz|inherited_env_names) ;;
      *) [[ "$seen" == *"|$key|"* ]] || fail "Missing manifest key $key" ;;
    esac
  done
  if [[ "$seen" == *"|cpa_stop_import_authorized|"* ]]; then
    [ "$cpa_stop_import_authorized" = 1 ] && [ "$mode" = managed ] || fail 'Invalid recorded CPA stop/import authorization'
  fi
  for key in target_topology target_data_dir target_data_daemon_source target_storage_id; do
    [[ "$seen" != *"|$key|"* ]] || bind_keys_count=$((bind_keys_count + 1))
  done
  for key in handoff_compose_file handoff_env_file handoff_project handoff_container_id; do
    [[ "$seen" != *"|$key|"* ]] || handoff_keys_count=$((handoff_keys_count + 1))
  done
  if [[ "$seen" == *"|manifest_version|"* ]]; then
    [ "$manifest_version" = 2 ] || fail 'Unsupported manifest version'
    [ "$bind_keys_count" -eq 4 ] || fail 'Incomplete single-bind-data manifest metadata'
    [ "$target_topology" = single-bind-data ] || fail 'Invalid recorded target topology'
    validate_host_bind_dir_syntax target_data_dir "$target_data_dir"
    [ -z "$target_data_daemon_source" ] || { validate_host_bind_dir_syntax target_data_daemon_source "$target_data_daemon_source"; }
    [ -z "$target_storage_id" ] || valid_storage_id "$target_storage_id" || fail 'Invalid recorded target storage ID'
    if [ "$handoff_keys_count" -eq 4 ]; then
      has_handoff_keys=1
      [ -n "$handoff_compose_file" ] && [ -n "$handoff_env_file" ] && [ -n "$handoff_project" ] || fail 'Empty handoff metadata in manifest'
      if [ -n "$handoff_container_id" ]; then
        [[ "$handoff_container_id" =~ ^[a-f0-9]{64}$ ]] && [ "$handoff_container_id" != "$manager_id" ] && [ "$handoff_container_id" != "$cpa_id" ] || fail 'Invalid recorded Compose handoff container identity'
      fi
    elif [ "$handoff_keys_count" -ne 0 ]; then
      fail 'Incomplete Compose handoff keys in manifest'
    fi
  else
    [ "$bind_keys_count" -eq 0 ] && [ "$handoff_keys_count" -eq 0 ] || fail 'Legacy manifest unexpectedly contains v2 topology or handoff keys'
  fi
  for key in target_source_source target_cpa_config_source target_cpa_auth_source; do
    [[ "$seen" != *"|$key|"* ]] || target_mount_keys=$((target_mount_keys + 1))
  done
  if [ "$target_mount_keys" -eq 3 ]; then
    has_target_mount_sources=1
  elif [ "$target_mount_keys" -ne 0 ]; then
    fail 'Incomplete target mount identity keys in manifest'
  fi
  for key in manager_restart_policy cpa_restart_policy; do
    [[ "$seen" != *"|$key|"* ]] || restart_policy_keys=$((restart_policy_keys + 1))
  done
  if [ "$restart_policy_keys" -eq 2 ]; then
    has_restart_policy_keys=1
  elif [ "$restart_policy_keys" -ne 0 ]; then
    fail 'Incomplete restart policy keys in manifest'
  fi
  object_name operation "$operation"
  if [ "$target_topology" = single-bind-data ]; then
    [ "$target_name" = "$operation" ] && [ -z "$target_volume" ] &&
      [ "$backup_volume" = "$operation-backup" ] && [ -z "$runtime_volume" ] || fail 'Manifest resource binding is invalid'
  else
    [ "$target_name" = "$operation" ] && [ "$target_volume" = "$operation-data" ] &&
      [ "$backup_volume" = "$operation-backup" ] && [ "$runtime_volume" = "$operation-runtime" ] || fail 'Manifest resource binding is invalid'
  fi
  valid_image_ref "$image_ref"
  [[ "$image_id" =~ ^sha256:[a-f0-9]{64}$ ]] || fail 'Invalid immutable image identity'
  [[ "$image_version" =~ $v2_release_re ]] || fail 'Invalid recorded v2 image version'
  [[ "$image_revision" =~ ^[a-f0-9]{40}$ ]] || fail 'Invalid recorded image revision'
  case "$mode" in managed|external) ;; *) fail 'Invalid recorded mode' ;; esac
  case "$history_mode" in full|deferred) ;; *) fail 'Invalid recorded history_mode' ;; esac
  if [ -n "$hot_window" ]; then
    [ "$history_mode" = deferred ] || fail 'Recorded hot_window requires deferred history_mode'
    valid_hot_window "$hot_window"
  fi
  case "$handoff_backfill_active" in 0|1) ;; *) fail 'Invalid recorded handoff_backfill_active' ;; esac
  if [ -n "$manifest_version" ]; then
    case "$phase" in
      prepared|stopped|preflighted|copied-in|reconcile-pending|reconciled|deployed|handoff-prepared|handoff-stopped|handoff-detaching|handed-off|rolled-back) ;;
      *) fail 'Invalid recorded checkpoint' ;;
    esac
    case "$phase" in
      handoff-prepared|handoff-stopped|handoff-detaching|handed-off) [ "$has_handoff_keys" = 1 ] || fail 'Handoff checkpoint lacks recorded Compose handoff metadata' ;;
    esac
  else
    case "$phase" in prepared|stopped|preflighted|copied-in|reconcile-pending|reconciled|deployed|rolled-back) ;; *) fail 'Invalid recorded checkpoint' ;; esac
  fi
  if [ "$handoff_backfill_active" = 1 ]; then
    [ "$history_mode" = deferred ] && [ "$target_topology" = single-bind-data ] && [ "$has_handoff_keys" = 1 ] ||
      fail 'Invalid recorded handoff_backfill_active state'
    case "$phase" in
      handoff-prepared|handoff-stopped|handed-off) ;;
      *) fail 'Recorded handoff_backfill_active is invalid for current phase' ;;
    esac
  fi
  [[ "$manager_id" =~ ^[a-f0-9]{64}$ ]] || fail 'Invalid recorded Manager identity'
  [[ "$manager_image" =~ ^sha256:[a-f0-9]{64}$ ]] || fail 'Invalid recorded Manager image identity'
  [ "$operation" = "cpamp-v2-${manager_id:0:16}" ] || fail 'Operation does not belong to recorded Manager'
  case "$manager_running" in true|false) ;; *) fail 'Invalid recorded Manager running state' ;; esac
  case "$cpa_running" in true|false) ;; *) fail 'Invalid recorded CPA running state' ;; esac
  if [ "$has_restart_policy_keys" = 1 ]; then
    valid_restart_policy "$manager_restart_policy" || fail 'Invalid recorded Manager restart policy'
    if [ -n "$cpa_id" ]; then
      valid_restart_policy "$cpa_restart_policy" || fail 'Invalid recorded CPA restart policy'
    else
      [ -z "$cpa_restart_policy" ] || fail 'Recorded CPA restart policy lacks CPA container identity'
    fi
  fi
  mount_value source-mount "$source_destination"
  source_destination="$(clean_container_path source-mount "$source_destination")"
  [ "$source_destination" != / ] || fail 'Invalid recorded source-mount'
  case "$source_type" in
    bind) mount_value source "$source_source"; [[ "$source_source" == /* ]] && [ "$source_source" != / ] || fail 'Invalid recorded source bind path' ;;
    volume) mount_value source "$source_source"; object_name source-volume "$source_source" ;;
    *) fail 'Invalid recorded source mount type' ;;
  esac
  if [ -n "$cpa_id" ]; then
    [[ "$cpa_id" =~ ^[a-f0-9]{64}$ ]] && [ "$cpa_id" != "$manager_id" ] || fail 'Invalid recorded CPA identity'
    [[ "$cpa_image" =~ ^sha256:[a-f0-9]{64}$ ]] || fail 'Invalid recorded CPA image identity'
  else
    [ -z "$cpa_image" ] && [ "$cpa_running" = false ] && [ -z "$cpa_config_type" ] &&
      [ -z "$cpa_config_source" ] && [ -z "$cpa_auth_destination" ] && [ -z "$cpa_auth_type" ] && [ -z "$cpa_auth_source" ] || fail 'Recorded CPA metadata lacks CPA container identity'
  fi
  if [ -n "$cpa_config_type" ] || [ -n "$cpa_config_source" ]; then
    [ "$cpa_config_type" = bind ] && [ -n "$cpa_config_source" ] || fail 'Invalid recorded CPA config mount'
    mount_value cpa-config "$cpa_config_source"
    [[ "$cpa_config_source" == /* ]] && [ "$cpa_config_source" != / ] || fail 'Invalid recorded CPA config path'
  fi
  if [ -n "$cpa_auth_type" ] || [ -n "$cpa_auth_source" ]; then
    [ -n "$cpa_auth_source" ] || fail 'Invalid recorded CPA auth mount'
    mount_value cpa-auth "$cpa_auth_source"
    case "$cpa_auth_type" in
      bind) [[ "$cpa_auth_source" == /* ]] && [ "$cpa_auth_source" != / ] || fail 'Invalid recorded CPA auth bind path' ;;
      volume) object_name cpa-auth-volume "$cpa_auth_source" ;;
      *) fail 'Invalid recorded CPA auth mount type' ;;
    esac
    if [[ "$seen" != *"|cpa_auth_destination|"* ]]; then
      cpa_auth_destination=/root/.cli-proxy-api
    fi
    case "$cpa_auth_destination" in
      /root/.cli-proxy-api|/root/auth-dir) ;;
      *) fail 'Invalid recorded CPA auth mount destination' ;;
    esac
  else
    [ -z "$cpa_auth_destination" ] || fail 'Recorded CPA auth destination lacks CPA auth mount source'
  fi
  [ -z "$source_version" ] || release Manager "$source_version"
  if [ -n "$cpa_version" ]; then release CPA "$cpa_version"; cpa_v8_supported "$cpa_version"; fi
  if [ "$mode" = managed ]; then
    [ -n "$cpa_id" ] && [ "$cpa_config_type" = bind ] && [ -n "$cpa_config_source" ] &&
      [ -n "$cpa_auth_type" ] && [ -n "$cpa_auth_source" ] && [ -n "$cpa_version" ] || fail 'Managed manifest lacks required CPA mounts or v8 version'
  fi
  if [ "$has_target_mount_sources" = 1 ]; then
    case "$source_type" in
      bind) mount_value target-source "$target_source_source"; [[ "$target_source_source" == /* ]] && [ "$target_source_source" != / ] || fail 'Invalid recorded target source bind path' ;;
      volume) [ "$target_source_source" = "$source_source" ] || fail 'Recorded target source volume differs' ;;
    esac
    if [ "$mode" = managed ]; then
      mount_value target-cpa-config "$target_cpa_config_source"
      [[ "$target_cpa_config_source" == /* ]] && [ "$target_cpa_config_source" != / ] || fail 'Invalid recorded target CPA config path'
      case "$cpa_auth_type" in
        bind) mount_value target-cpa-auth "$target_cpa_auth_source"; [[ "$target_cpa_auth_source" == /* ]] && [ "$target_cpa_auth_source" != / ] || fail 'Invalid recorded target CPA auth bind path' ;;
        volume) [ "$target_cpa_auth_source" = "$cpa_auth_source" ] || fail 'Recorded target CPA auth volume differs' ;;
      esac
    else
      [ -z "$target_cpa_config_source" ] && [ -z "$target_cpa_auth_source" ] || fail 'External manifest must not record target CPA mounts'
    fi
  else
    target_source_source="$source_source"
    if [ "$mode" = managed ]; then
      target_cpa_config_source="$cpa_config_source"
      target_cpa_auth_source="$cpa_auth_source"
    fi
  fi
  if [ -n "$target_id" ]; then
    [[ "$target_id" =~ ^[a-f0-9]{64}$ ]] && [ "$target_id" != "$manager_id" ] && [ "$target_id" != "$cpa_id" ] || fail 'Invalid recorded target identity'
  fi
  if [ -n "$handoff_container_id" ]; then
    [ "$has_handoff_keys" = 1 ] || fail 'Recorded Compose container identity requires handoff metadata'
    [ -z "$target_id" ] || [ "$handoff_container_id" != "$target_id" ] || fail 'Compose container identity cannot match temporary target container'
  fi
  case "$phase" in
    prepared|stopped|preflighted|copied-in|reconcile-pending|reconciled)
      [ -z "$target_id" ] || fail 'Manifest records target container identity before reconciliation'
      [ -z "$handoff_container_id" ] || fail 'Unexpected Compose container identity before deployment' ;;
    deployed)
      [ -n "$target_id" ] || fail 'Deployed manifest lacks target container identity'
      [ -z "$handoff_container_id" ] || fail 'Unexpected Compose container identity before handoff' ;;
    handoff-prepared)
      [ -n "$target_id" ] || fail 'Handoff-prepared manifest lacks target container identity'
      [ -z "$handoff_container_id" ] || fail 'Handoff-prepared manifest must not record Compose container identity before stop' ;;
    handoff-stopped)
      [ -n "$target_id" ] || fail 'Handoff-stopped manifest lacks target container identity' ;;
    handoff-detaching)
      [ "$target_topology" = single-bind-data ] && [ "$history_mode" = deferred ] && [ "$handoff_backfill_active" = 0 ] ||
        fail 'Invalid handoff-detaching checkpoint state'
      [ -z "$target_id" ] || fail 'Handoff-detaching manifest must not record temporary target container identity' ;;
    handed-off)
      [ -n "$handoff_container_id" ] || fail 'Handed-off manifest lacks Compose container identity' ;;
  esac
  if [[ "$seen" != *"|host_ips|"* ]]; then
    if [ -z "$host_ip" ]; then
      host_ips='*'
    elif [ "$host_ip" = 0.0.0.0 ] || [ "$host_ip" = '::' ]; then
      host_ips="$host_ip"
    else
      local legacy_canon_ip
      legacy_canon_ip="$(canon_concrete_ip "$host_ip")" || fail 'Invalid recorded published IP'
      host_ip="$legacy_canon_ip"
      host_ips="$legacy_canon_ip"
    fi
  elif [ "$host_ips" = '*' ]; then
    [ -z "$host_ip" ] || [ "$host_ip" = 0.0.0.0 ] || fail 'Recorded host_ip disagrees with unspecified wildcard host_ips'
  elif [ "$host_ips" = 0.0.0.0 ]; then
    [ "$host_ip" = 0.0.0.0 ] || fail 'Recorded host_ip disagrees with IPv4 wildcard host_ips'
  elif [ "$host_ips" = '::' ]; then
    [ "$host_ip" = '::' ] || fail 'Recorded host_ip disagrees with IPv6 wildcard host_ips'
  elif [ "$host_ips" = '0.0.0.0,::' ]; then
    [ "$host_ip" = 0.0.0.0 ] || fail 'Recorded host_ip disagrees with dual-stack wildcard host_ips'
  else
    local recorded_ip canon_rec_ip seen_recorded_ips=',' first_recorded_ip=''
    IFS=, read -r -a recorded_ip_list < <(printf '%s\n' "$host_ips")
    [ "${#recorded_ip_list[@]}" -gt 0 ] || fail 'Invalid empty recorded host_ips'
    for recorded_ip in "${recorded_ip_list[@]}"; do
      [ -n "$recorded_ip" ] || fail 'Invalid empty IP in recorded host_ips'
      [ "$recorded_ip" != 0.0.0.0 ] && [ "$recorded_ip" != '::' ] && [ "$recorded_ip" != '*' ] ||
        fail 'Recorded host_ips mixes wildcard and concrete IPs'
      canon_rec_ip="$(canon_concrete_ip "$recorded_ip")" || fail 'Invalid recorded concrete IP in host_ips'
      [ "$canon_rec_ip" = "$recorded_ip" ] || fail 'Non-canonical IP in recorded host_ips'
      [[ "$seen_recorded_ips" != *",$recorded_ip,"* ]] || fail 'Duplicate IP in recorded host_ips'
      seen_recorded_ips="${seen_recorded_ips}${recorded_ip},"
      [ -n "$first_recorded_ip" ] || first_recorded_ip="$recorded_ip"
    done
    [ "$host_ip" = "$first_recorded_ip" ] || fail 'Recorded host_ip disagrees with primary entry in host_ips'
  fi
  [ -z "$manager_tz" ] || valid_tz_value "$manager_tz" || fail 'Invalid recorded Manager TZ'
  if [ -n "$inherited_env_names" ]; then
    local env_item seen_env_items=','
    IFS=, read -r -a env_item_list < <(printf '%s\n' "$inherited_env_names")
    for env_item in "${env_item_list[@]}"; do
      [ -n "$env_item" ] || fail 'Invalid empty entry in recorded inherited_env_names'
      valid_inherited_env_name "$env_item"
      [[ "$seen_env_items" != *",$env_item,"* ]] || fail 'Duplicate entry in recorded inherited_env_names'
      seen_env_items="${seen_env_items}${env_item},"
    done
  fi
  [[ "$host_port" =~ ^[0-9]+$ ]] && [ "$host_port" -gt 0 ] && [ "$host_port" -le 65535 ] || fail 'Invalid recorded published port'
  [ -n "$published_ports" ] || fail 'Missing recorded published port bindings'
  if [ -n "$extra_network" ]; then
    object_name network "$extra_network"
    case "$extra_network" in host|none) fail 'Host/none networking is unsupported; select a bridge-network deployment' ;; esac
  fi
  if [ -n "$public_host" ]; then
    normalize_public_host manifest-public-host "$public_host"
    [ "$normalized_public_host" = "$public_host" ] || fail 'Non-canonical recorded public-host'
  fi
  if [ -n "$public_origin" ]; then
    normalize_public_origin manifest-public-origin "$public_origin"
    [ "$normalized_origin" = "$public_origin" ] || fail 'Non-canonical recorded public-origin'
  fi
}

compose_override_path_for_env() {
  printf '%s/compose.handoff.override.yml\n' "${1:-$state_dir}"
}
compose_summary_override_path() {
  local physical_state_dir
  physical_state_dir="$(cd -P -- "$state_dir" 2>/dev/null && pwd -P)" || return 1
  compose_override_path_for_env "$physical_state_dir"
}
print_compose_ps() {
  printf 'Compose status: docker compose -f %q -f %q --project-name %q --env-file %q ps --all cpamp\n' \
    "$handoff_compose_file" "$1" "$handoff_project" "$handoff_env_file"
  say 'Ambient COMPOSE_* and CPAMP_* variables can override --env-file settings; check them before running Compose.'
}
print_storage_layout() {
  local runtime_root
  if [ "$target_topology" = single-bind-data ]; then
    say "Storage: host $target_data_dir -> /data (usage.sqlite, data.key); runtime root /data/runtime."
    say "Host files: $target_data_dir/{usage.sqlite,data.key}; runtime: $target_data_dir/runtime/."
    runtime_root=/data/runtime
  else
    say "Storage: Manager data volume $target_volume -> /data (usage.sqlite, data.key, /data/runtime-secret)."
    say "Storage: Runtime volume $runtime_volume -> /runtime. Back up BOTH the Manager data and runtime volumes."
    runtime_root=/runtime
  fi
  say "Storage: Upgrade backup volume $backup_volume (separate from live data)."
  if [ "${1:-$mode}" = external ]; then
    say 'External CPA: no local Managed CPA credential directory for this mode.'
  else
    say "For Managed CPA (Fresh or Migrated), live config and OAuth credentials: $runtime_root/supervisor/destination/{config.yaml,auth/}."
    say "Managed CPA plugins and plugin data: $runtime_root/gateway/{plugins/,data/}."
    if [ "$target_topology" = single-bind-data ]; then
      say 'Host paths relative to the data directory: runtime/supervisor/destination/{config.yaml,auth/}, runtime/gateway/{plugins/,data/}.'
    fi
    say 'Managed CPA defaults to logging-to-file=false; check container logs first.'
  fi
  say 'Runtime directories use numeric container ownership and modes such as 0710/0700; use sudo/root on the host to list restricted paths.'
}

status_stat() {
  # Device, inode, size, modification/change times, UID, and mode; no atime.
  stat -c '%d:%i:%s:%y:%z:%u:%a' -- "$1" 2>/dev/null ||
    stat -f '%d:%i:%z:%.9Fm:%.9Fc:%u:%Lp' -- "$1" 2>/dev/null
}
status_private_path() {
  local stamp="$1" name="$2" need="$3" owner perms rest
  perms="${stamp##*:}"; rest="${stamp%:*}"; owner="${rest##*:}"
  [ "$owner" = "$EUID" ] || fail "$name is owned by UID $owner; inspect as the owning user (use sudo for root-owned state)"
  [[ "$perms" =~ ^[0-7]{3,4}$ ]] && (( (8#$perms & 077) == 0 && (8#$perms & need) == need )) ||
    fail "$name must have private permissions and be accessible by its owner"
}
status_check_unlocked() {
  # Don't inspect the contents or try to identify the holder of any lock path.
  if [ -e "$state_dir/.lock" ] || [ -L "$state_dir/.lock" ]; then
    fail 'State is busy: .lock exists; retry after the lock has been cleared by its owner'
  fi
}
status_read_manifest() {
  local state_file="$state_dir/manifest" remainder size
  [ -f "$state_file" ] && [ ! -L "$state_file" ] || return 1
  status_manifest_stamp="$(status_stat "$state_file")" || return 1
  remainder="${status_manifest_stamp#*:*:}"; size="${remainder%%:*}"
  status_manifest_bytes=''
  # read's EOF status is expected; a NUL terminator is not. Compare the byte
  # count so an incomplete read cannot be parsed. Preserve trailing newlines.
  if { IFS= read -r -d '' status_manifest_bytes < "$state_file"; } 2>/dev/null; then return 1; fi
  [ "${#status_manifest_bytes}" = "$size" ] &&
    [ ! -L "$state_file" ] && [ "$(status_stat "$state_file")" = "$status_manifest_stamp" ]
}
status_inspect_container() {
  local ref="$1" payload rc child worker
  local fmt='{{.Id}}|{{.Name}}|{{.State.Status}}|{{.Image}}|{{with index .Config.Labels "dev.cpamp.upgrade.operation"}}{{.}}{{end}}|{{with index .Config.Labels "com.docker.compose.project"}}{{.}}{{end}}|{{with index .Config.Labels "com.docker.compose.service"}}{{.}}{{end}}'
  status_container_state='unavailable (Docker container inspection failed)'
  # A framed result and a timed read work on Bash 3.2 without a timeout utility
  # or temporary files. Keep both streams private, including Docker errors.
  {
    worker=$!
    if ! IFS= read -r -d '' -t 5 payload; then
      kill -TERM "$worker" 2>/dev/null || true
      return 1
    fi
  } < <(
    docker inspect --type container --format "$fmt" "$ref" 2>&1 &
    child=$!
    trap 'kill -KILL "$child" 2>/dev/null || true; exit 1' TERM
    rc=0; wait "$child" || rc=$?
    printf '\n%s\0' "$rc"
  )
  rc="${payload##*$'\n'}"
  payload="${payload%$'\n'*}"
  payload="${payload%$'\n'}"
  if [ "$rc" != 0 ]; then
    while [[ "$payload" == $'\n'* ]]; do payload="${payload#$'\n'}"; done
    while [[ "$payload" == *$'\n' ]]; do payload="${payload%$'\n'}"; done
    case "$payload" in
      "Error: No such object: $ref"|"Error: No such container: $ref"|"Error response from daemon: No such container: $ref"|"Error response from daemon: No such object: $ref")
        status_container_state=missing ;;
    esac
    return 1
  fi
  local metadata_re='^([a-f0-9]{64})\|(/[A-Za-z0-9][A-Za-z0-9_.-]*)\|(created|running|paused|restarting|removing|exited|dead)\|(sha256:[a-f0-9]{64})\|([A-Za-z0-9_.-]*)\|([A-Za-z0-9_.-]*)\|([A-Za-z0-9_.-]*)$'
  status_container_state='ambiguous (unexpected container metadata)'
  [[ "$payload" =~ $metadata_re ]] || return 1
  observed_id="${BASH_REMATCH[1]}"; observed_name="${BASH_REMATCH[2]}"; observed_status="${BASH_REMATCH[3]}"
  observed_image="${BASH_REMATCH[4]}"; observed_operation="${BASH_REMATCH[5]}"
  observed_project="${BASH_REMATCH[6]}"; observed_service="${BASH_REMATCH[7]}"
}
status_observe_target() {
  local recorded_id="$1" compose="$2"
  local observed_id observed_name observed_status observed_image observed_operation observed_project observed_service
  if ! command -v docker >/dev/null 2>&1; then
    status_container_state='unavailable (Docker CLI not found)'
  elif [ -z "$recorded_id" ] && [ "$compose" = 1 ]; then
    status_container_state='unverified (no Compose container ID recorded)'
  elif status_inspect_container "${recorded_id:-$target_name}"; then
    if [ -z "$recorded_id" ]; then
      status_container_state='ambiguous (name resolves but no container ID is recorded)'
    elif [ "$observed_id" != "$recorded_id" ]; then
      status_container_state='replaced (container ID differs from recorded ID)'
    elif [ "$observed_image" != "$image_id" ] || [ "$observed_operation" != "$operation" ] ||
         { [ "$compose" = 1 ] && { [ "$observed_project" != "$handoff_project" ] || [ "$observed_service" != cpamp ]; }; } ||
         { [ "$compose" = 0 ] && { [ "$observed_name" != "/$target_name" ] || [ -n "$observed_project$observed_service" ]; }; }; then
      status_container_state='ambiguous (recorded ID returned with different container metadata)'
    else
      case "$observed_status" in
        running) status_container_state="running (verified matching ID $recorded_id)"; status_verified_running="$recorded_id" ;;
        created|exited|dead) status_container_state="stopped (verified matching ID $recorded_id; Docker state: $observed_status)" ;;
        *) status_container_state="$observed_status (verified matching ID $recorded_id)" ;;
      esac
    fi
  elif [ "$status_container_state" = missing ] && [ -n "$recorded_id" ] && [ "$compose" = 0 ]; then
    if status_inspect_container "$target_name"; then
      if [ "$observed_id" = "$recorded_id" ]; then
        status_container_state='ambiguous (container changed during observation)'
      else
        status_container_state='replaced (name resolves to a different container ID)'
      fi
    fi
  fi
}
inspect_upgrade_status() {
  local saw_status=0 state_stamp snapshot snapshot_stamp owner=standalone-container compose=0 recorded_id override_file
  local status_manifest_bytes status_manifest_stamp status_container_state status_verified_running='' compose_ps=0
  while [ "$#" -gt 0 ]; do
    case "$1" in
      --status) [ "$saw_status" = 0 ] || fail 'Repeat of --status'; saw_status=1; shift ;;
      --state-dir)
        [ -z "$state_dir" ] || fail 'Repeat of --state-dir'
        [ "$#" -ge 2 ] && [[ "$2" != -* ]] || fail '--status requires --state-dir PATH'
        mount_value --state-dir "$2"
        state_dir="$2"; shift 2 ;;
      *) fail '--status accepts only --status and --state-dir PATH' ;;
    esac
  done
  [ -n "$state_dir" ] || fail '--status requires --state-dir PATH'
  while [[ "$state_dir" = */ && "$state_dir" != / ]]; do state_dir="${state_dir%/}"; done
  case "$state_dir" in .) state_dir="$(pwd -P)" ;; ..|*/.|*/..) fail 'Specify the state directory without a trailing dot segment' ;; esac
  case "$state_dir" in /*) ;; *) state_dir="$(pwd -P)/$state_dir" ;; esac
  [ -d "$state_dir" ] && [ ! -L "$state_dir" ] || fail 'State directory must be an existing non-symlink directory'
  state_stamp="$(status_stat "$state_dir")" || fail 'Cannot inspect state directory'
  status_private_path "$state_stamp" 'State directory' 0500
  status_check_unlocked
  [ -f "$state_dir/manifest" ] && [ ! -L "$state_dir/manifest" ] || fail 'State manifest must be an existing regular non-symlink file'
  status_manifest_stamp="$(status_stat "$state_dir/manifest")" || fail 'Cannot inspect state manifest'
  status_private_path "$status_manifest_stamp" 'State manifest' 0400
  status_read_manifest && [[ "$status_manifest_bytes" == *$'\n' ]] || fail 'State manifest is malformed, unreadable, or changed; retry after checking state'
  snapshot="$status_manifest_bytes"; snapshot_stamp="$status_manifest_stamp"
  status_private_path "$snapshot_stamp" 'State manifest' 0400
  parse_state < <(printf '%s' "$snapshot")

  recorded_id="$target_id"
  case "$phase" in
    handed-off|handoff-detaching) owner=docker-compose; compose=1; recorded_id="$handoff_container_id" ;;
    handoff-stopped)
      # Compose may already have a recorded container before ownership commits.
      if [ -n "$handoff_container_id" ]; then compose=1; recorded_id="$handoff_container_id"; fi ;;
    rolled-back)
      owner=rolled-back
      if [ -n "$handoff_container_id" ]; then compose=1; recorded_id="$handoff_container_id"; fi ;;
  esac
  status_observe_target "$recorded_id" "$compose"
  if [ "$phase" = handed-off ]; then
    override_file="$(compose_summary_override_path)" || override_file=''
    if [[ "$handoff_compose_file" = /* && "$handoff_env_file" = /* && "$handoff_project" =~ ^[a-z0-9][a-z0-9_-]{0,63}$ ]] &&
       [ -f "$handoff_compose_file" ] && [ ! -L "$handoff_compose_file" ] && [ -f "$override_file" ] && [ ! -L "$override_file" ] &&
       [ -f "$handoff_env_file" ] && [ ! -L "$handoff_env_file" ]; then compose_ps=1; fi
  fi

  status_check_unlocked
  if ! status_read_manifest || [ "$status_manifest_stamp" != "$snapshot_stamp" ] || [ "$status_manifest_bytes" != "$snapshot" ] ||
     [ -L "$state_dir" ] || [ "$(status_stat "$state_dir")" != "$state_stamp" ]; then
    fail 'Upgrade state changed; retry --status'
  fi
  status_check_unlocked

  say "Recorded phase: $phase"
  say "Recorded topology: ${target_topology:-named-volumes}"
  say "Recorded management owner: $owner"
  say "Observed container state: $status_container_state"
  say "Recorded CPA mode: $mode (live mode not checked)"
  say "Recorded history mode: $history_mode${hot_window:+ (hot window: $hot_window)}"
  if [ "$history_mode" = deferred ]; then
    case "$phase:$handoff_backfill_active" in
      *:1) say 'Recorded Compose source mount: retained for deferred backfill at /upgrade/source (read-only).' ;;
      handoff-detaching:0) say 'Recorded Compose source mount: detach in progress; not verified live.' ;;
      handed-off:0) say 'Recorded Compose source mount: not retained for deferred backfill.' ;;
      *) say 'Recorded deferred backfill: no active Compose source-mount checkpoint.' ;;
    esac
  fi
  print_storage_layout
  say 'Live upgrade activation, deferred backfill and route state: not probed in strict read-only --status (no container exec or scratch writes).'
  if [ -n "$status_verified_running" ]; then
    printf 'Optional upgrade diagnostic: docker exec --user 10002:10002 %q /usr/local/bin/cpamp upgrade status --json --db-path /data/usage.sqlite\n' "$status_verified_running"
    printf 'Optional access diagnostic: docker exec --user 10002:10002 %q /usr/local/bin/cpamp access show --db-path /data/usage.sqlite\n' "$status_verified_running"
  fi
  case "$phase" in
    deployed)
      if [ "$target_topology" = single-bind-data ] && [ -n "$status_verified_running" ]; then
        printf 'After verifying upgrade activation and routing, request Compose handoff: bash %q --state-dir %q --handoff-compose\n' "$0" "$state_dir"
      fi ;;
    handoff-prepared|handoff-stopped)
      case "$phase:$compose:$status_container_state" in
        handoff-prepared:0:running*|handoff-prepared:0:stopped*|handoff-stopped:0:stopped*|handoff-stopped:0:missing|handoff-stopped:1:running*|handoff-stopped:1:stopped*)
          printf 'Resume recorded Compose handoff (revalidates prerequisites): bash %q --state-dir %q --handoff-compose\n' "$0" "$state_dir" ;;
      esac ;;
    handoff-detaching)
      case "$status_container_state" in
        running*|stopped*|missing|unverified*) printf 'Resume recorded source detach (revalidates prerequisites): bash %q --state-dir %q --detach-backfill-source\n' "$0" "$state_dir" ;;
      esac ;;
    handed-off)
      if [ "$compose_ps" = 1 ]; then print_compose_ps "$override_file"; else say 'Compose status command omitted: recorded Compose files or project are unavailable.'; fi ;;
  esac
}

# Dispatch before normal upgrade argument validation, discovery, and cleanup.
for arg in "$@"; do
  if [ "$arg" = --status ]; then
    inspect_upgrade_status "$@"
    exit 0
  fi
done

trap cleanup_on_exit EXIT
trap 'exit 130' INT
trap 'exit 143' TERM HUP
while [ "$#" -gt 0 ]; do
  case "$1" in
    --help|-h) usage; exit 0 ;;
    --confirm) confirmed=1; shift ;;
    --authorize-cpa-stop-import) authorize_cpa_stop_import=1; shift ;;
    --plan-only) plan_only=1; shift ;;
    --rollback) rollback=1; shift ;;
    --confirm-v2-removed) confirm_v2_removed=1; shift ;;
    --handoff-compose) handoff_compose=1; shift ;;
    --detach-backfill-source) detach_backfill_source=1; shift ;;
    --inherit-env)
      [ "$#" -ge 2 ] || fail "Missing value for $1"
      scalar "$1" "$2"
      valid_inherited_env_name "$2"
      if [[ ",$inherited_env_names," != *",$2,"* ]]; then
        inherited_env_names="${inherited_env_names:+$inherited_env_names,}$2"
      fi
      shift 2 ;;
    --image|--manager|--source-mount|--source-version|--cpa|--cpa-version|--mode|--network|--public-host|--public-origin|--state-dir|--target-data-dir|--scratch-dir|--history-mode|--hot-window|--compose-file|--compose-project|--handoff-env-file)
      [ "$#" -ge 2 ] || fail "Missing value for $1"
      scalar "$1" "$2"
      case "$1" in
        --image) image="$2" ;; --manager) manager="$2" ;; --source-mount) source_destination="$2" ;;
        --source-version) source_version="$2" ;; --cpa) cpa="$2" ;; --cpa-version) cpa_version="$2" ;;
        --mode) mode="$2" ;; --network) extra_network="$2" ;; --public-host) public_host="$2" ;;
        --public-origin) public_origin="$2" ;; --state-dir) state_dir="$2" ;;
        --target-data-dir) target_data_dir="$2" ;;
        --scratch-dir) scratch_dir="$2" ;;
        --history-mode) history_mode="$2" ;;
        --hot-window) hot_window="$2"; hot_window_set=1 ;;
        --compose-file) compose_file="$2" ;;
        --compose-project) compose_project="$2" ;;
        --handoff-env-file) handoff_env_file="$2" ;;
      esac
      shift 2 ;;
    *) fail "Unknown option: $1" ;;
  esac
done
if [ -n "$history_mode" ]; then
  case "$history_mode" in full|deferred) ;; *) fail '--history-mode must be full or deferred' ;; esac
fi
if [ "$hot_window_set" = 1 ] || [ -n "$hot_window" ]; then
  [ "$history_mode" = deferred ] || fail '--hot-window is only valid with --history-mode deferred'
  valid_hot_window "$hot_window"
fi
if [ "$plan_only" = 1 ]; then
  [ "$confirmed" = 0 ] && [ "$authorize_cpa_stop_import" = 0 ] && [ "$rollback" = 0 ] && [ "$handoff_compose" = 0 ] && [ "$detach_backfill_source" = 0 ] && [ "$confirm_v2_removed" = 0 ] ||
    fail '--plan-only cannot be combined with confirmation, CPA stop/import authorization, rollback, Compose handoff or backfill detach'
fi
if [ "$authorize_cpa_stop_import" = 1 ]; then
  [ "$rollback" = 0 ] && [ "$handoff_compose" = 0 ] && [ "$detach_backfill_source" = 0 ] && [ "$confirm_v2_removed" = 0 ] ||
    fail '--authorize-cpa-stop-import cannot be combined with rollback, Compose handoff or backfill detach'
  [ "$mode" != external ] || fail '--authorize-cpa-stop-import cannot be combined with --mode external'
fi
command -v docker >/dev/null 2>&1 || fail 'Docker CLI is required'
[ "$rollback" = 0 ] || [ "$handoff_compose" = 0 ] || fail 'Cannot combine --rollback with --handoff-compose'
[ "$rollback" = 0 ] || [ "$detach_backfill_source" = 0 ] || fail 'Cannot combine --rollback with --detach-backfill-source'
[ "$handoff_compose" = 0 ] || [ "$detach_backfill_source" = 0 ] || fail 'Cannot combine --handoff-compose with --detach-backfill-source'
[ "$confirm_v2_removed" = 0 ] || [ "$rollback" = 1 ] || fail '--confirm-v2-removed requires --rollback'
[ "$rollback" = 0 ] || [ -z "$scratch_dir" ] || fail '--rollback does not accept --scratch-dir'
[ "$rollback" = 0 ] || { [ -z "$history_mode" ] && [ "$hot_window_set" = 0 ] && [ -z "$hot_window" ]; } || fail '--rollback does not accept --history-mode or --hot-window'
if [ "$handoff_compose" = 0 ] && { [ -n "$compose_file" ] || [ -n "$compose_project" ] || [ -n "$handoff_env_file" ]; }; then
  fail '--compose-file, --compose-project, and --handoff-env-file require --handoff-compose'
fi
if [ "$handoff_compose" = 1 ]; then
  if [ -n "$target_data_dir" ] || [ -n "$scratch_dir" ] || [ -n "$mode" ] || [ -n "$source_version" ] || [ -n "$cpa_version" ] ||
     [ -n "$extra_network" ] || [ -n "$inherited_env_names" ] || [ -n "$public_host" ] ||
     [ -n "$public_origin" ] || [ -n "$source_destination" ] || [ -n "$history_mode" ] || [ "$hot_window_set" = 1 ] || [ -n "$hot_window" ]; then
    fail '--handoff-compose does not accept upgrade configuration flags; use the existing --state-dir'
  fi
fi
if [ "$detach_backfill_source" = 1 ]; then
  [ -n "$state_dir" ] || fail '--detach-backfill-source requires --state-dir'
  if [ -n "$image" ] || [ -n "$manager" ] || [ -n "$source_destination" ] || [ -n "$source_version" ] ||
     [ -n "$cpa" ] || [ -n "$cpa_version" ] || [ -n "$mode" ] || [ -n "$extra_network" ] ||
     [ -n "$inherited_env_names" ] || [ -n "$public_host" ] || [ -n "$public_origin" ] ||
     [ -n "$target_data_dir" ] || [ -n "$scratch_dir" ] || [ -n "$history_mode" ] || [ "$hot_window_set" = 1 ] || [ -n "$hot_window" ] ||
     [ -n "$compose_file" ] || [ -n "$compose_project" ] || [ -n "$handoff_env_file" ]; then
    fail '--detach-backfill-source does not accept upgrade, rollback, or handoff configuration flags; pass only --state-dir'
  fi
fi
if [ -n "$target_data_dir" ]; then
  validate_host_bind_dir_syntax --target-data-dir "$target_data_dir"
  [ "${target_data_dir}" = / ] || target_data_dir="${target_data_dir%/}"
  validate_target_data_dir_ready "$target_data_dir" 0
  target_data_dir="$(canonical_path "$target_data_dir")" || exit 1
  [ "$target_data_dir" != / ] || fail '--target-data-dir cannot resolve to /'
  mount_value --target-data-dir "$target_data_dir"
fi
if [ -n "$scratch_dir" ]; then
  validate_scratch_dir_path "$scratch_dir"
fi
if [ -n "$compose_project" ]; then
  [[ "$compose_project" =~ ^[a-z0-9][a-z0-9_-]{0,63}$ ]] || fail 'Invalid --compose-project (use lowercase letters, digits, _ or -)'
fi
if [ -n "$compose_file" ]; then
  mount_value --compose-file "$compose_file"
  [ ! -L "$compose_file" ] || fail '--compose-file must not be a symlink'
fi
if [ -n "$handoff_env_file" ]; then
  mount_value --handoff-env-file "$handoff_env_file"
  [ ! -L "$handoff_env_file" ] || fail '--handoff-env-file must not be a symlink'
fi
[ -z "$source_destination" ] || { mount_value source-mount "$source_destination"; source_destination="$(clean_container_path source-mount "$source_destination")"; [ "$source_destination" != / ] || fail 'source-mount cannot be /'; }
[ -z "$source_version" ] || release Manager "$source_version"
if [ -n "$cpa_version" ]; then release CPA "$cpa_version"; cpa_v8_supported "$cpa_version"; fi
[ -z "$mode" ] || case "$mode" in managed|external) ;; *) fail 'Mode must be managed or external' ;; esac
if [ -n "$extra_network" ]; then
  object_name network "$extra_network"
  case "$extra_network" in host|none) fail 'Host/none networking is unsupported; select a bridge-network deployment' ;; esac
fi
resolve_extra_network() {
  local raw="$1" resolved
  [ -n "$raw" ] || { resolved_extra_network=''; return 0; }
  object_name network "$raw"
  case "$raw" in host|none) fail 'Host/none networking is unsupported; select a bridge-network deployment' ;; esac
  resolved="$(docker network inspect --format '{{.Name}}' "$raw")" || fail "Docker network not found: $raw"
  object_name network "$resolved"
  case "$resolved" in host|none) fail 'Host/none networking is unsupported; select a bridge-network deployment' ;; esac
  resolved_extra_network="$resolved"
}
[ -z "$manager" ] || object_name Manager "$manager"
[ -z "$cpa" ] || object_name CPA "$cpa"
if [ -n "$public_host" ]; then
  normalize_public_host --public-host "$public_host"
  public_host="$normalized_public_host"
fi
if [ -n "$public_origin" ]; then
  normalize_public_origin --public-origin "$public_origin"
  public_origin="$normalized_origin"
fi
if [ -n "$env_public_origin" ]; then
  normalize_public_origin CPAMP_PUBLIC_ORIGIN "$env_public_origin"
  env_public_origin="$normalized_origin"
  if [ -n "$public_origin" ] && [ "$public_origin" != "$env_public_origin" ]; then
    fail 'Conflicting --public-origin and CPAMP_PUBLIC_ORIGIN values'
  fi
  public_origin="$env_public_origin"
fi

canonical_paths_overlap() {
  local state_candidate="$1" bind_candidate="$2" canon_s canon_b
  [ -n "$state_candidate" ] && [ -n "$bind_candidate" ] || return 1
  canon_s="$(canonical_path "$state_candidate")" || exit 1
  canon_b="$(canonical_path "$bind_candidate")" || exit 1
  paths_overlap "$canon_s" "$canon_b"
}
bind_overlaps_state_dir() {
  local canon_state="$1" raw_bind="$2" prefix alias_path drive rest state_alias wsl_drive_re='^/([a-zA-Z])(/.*)?$'
  [ -n "$raw_bind" ] || return 1
  if canonical_paths_overlap "$canon_state" "$raw_bind"; then return 0; fi
  # Conservative fail-closed rejection only (never used as mount identity):
  # if a VM-backed daemon reports a host-mount namespace prefix, also reject
  # overlap against stripped local host and WSL drive paths in either direction.
  for prefix in /host_mnt /run/desktop/mnt/host; do
    case "$raw_bind" in
      "$prefix"/*)
        alias_path="${raw_bind#"$prefix"}"
        if [ -n "$alias_path" ] && [ "$alias_path" != / ]; then
          if canonical_paths_overlap "$canon_state" "$alias_path"; then return 0; fi
          if [[ "$alias_path" =~ $wsl_drive_re ]]; then
            drive="$(printf '%s' "${BASH_REMATCH[1]}" | tr 'A-Z' 'a-z')"
            rest="${BASH_REMATCH[2]:-}"
            if canonical_paths_overlap "$canon_state" "/mnt/${drive}${rest}"; then return 0; fi
          fi
        fi ;;
    esac
    case "$canon_state" in
      "$prefix"/*)
        state_alias="${canon_state#"$prefix"}"
        if [ -n "$state_alias" ] && [ "$state_alias" != / ]; then
          if canonical_paths_overlap "$state_alias" "$raw_bind"; then return 0; fi
        fi ;;
    esac
  done
  return 1
}
check_target_data_dir_isolation() {
  local canon_state="$1" canon_target
  [ "$target_topology" = single-bind-data ] || return 0
  canon_target="$(canonical_path "$target_data_dir")" || exit 1
  [ "$canon_target" != / ] || fail 'Target data directory cannot be /'
  if bind_overlaps_state_dir "$canon_state" "$target_data_dir" ||
     bind_overlaps_state_dir "$canon_state" "${target_data_daemon_source:-}"; then
    fail "State directory ($state_dir) overlaps target data directory ($target_data_dir); choose an isolated --state-dir"
  fi
  if [ "$source_type" = bind ]; then
    if bind_overlaps_state_dir "$canon_target" "$source_source" ||
       bind_overlaps_state_dir "$canon_target" "${target_source_source:-}" ||
       { [ -n "${target_data_daemon_source:-}" ] && bind_overlaps_state_dir "$target_data_daemon_source" "$source_source"; }; then
      fail "Target data directory ($target_data_dir) overlaps original Manager source bind path ($source_source); choose an isolated empty --target-data-dir"
    fi
  fi
  if [ "$cpa_config_type" = bind ] && [ -n "$cpa_config_source" ]; then
    if bind_overlaps_state_dir "$canon_target" "$cpa_config_source" ||
       bind_overlaps_state_dir "$canon_target" "${target_cpa_config_source:-}" ||
       { [ -n "${target_data_daemon_source:-}" ] && bind_overlaps_state_dir "$target_data_daemon_source" "$cpa_config_source"; }; then
      fail "Target data directory ($target_data_dir) overlaps original CPA config bind path ($cpa_config_source); choose an isolated empty --target-data-dir"
    fi
  fi
  if [ "$cpa_auth_type" = bind ] && [ -n "$cpa_auth_source" ]; then
    if bind_overlaps_state_dir "$canon_target" "$cpa_auth_source" ||
       bind_overlaps_state_dir "$canon_target" "${target_cpa_auth_source:-}" ||
       { [ -n "${target_data_daemon_source:-}" ] && bind_overlaps_state_dir "$target_data_daemon_source" "$cpa_auth_source"; }; then
      fail "Target data directory ($target_data_dir) overlaps original CPA auth bind path ($cpa_auth_source); choose an isolated empty --target-data-dir"
    fi
  fi
}
check_scratch_dir_isolation() {
  local canon_state="$1" canon_scratch
  [ -n "$scratch_dir" ] || return 0
  canon_scratch="$(canonical_path "$scratch_dir")" || exit 1
  [ "$canon_scratch" != / ] || fail 'Scratch directory cannot be /'
  if bind_overlaps_state_dir "$canon_state" "$canon_scratch"; then
    fail "Scratch directory ($scratch_dir) overlaps state directory ($state_dir); choose an isolated --scratch-dir"
  fi
  if [ -n "${target_data_dir:-}" ]; then
    if bind_overlaps_state_dir "$canon_scratch" "$target_data_dir" ||
       bind_overlaps_state_dir "$canon_scratch" "${target_data_daemon_source:-}"; then
      fail "Scratch directory ($scratch_dir) overlaps --target-data-dir ($target_data_dir); choose an isolated --scratch-dir"
    fi
  fi
  if [ "$source_type" = bind ]; then
    if bind_overlaps_state_dir "$canon_scratch" "$source_source" ||
       bind_overlaps_state_dir "$canon_scratch" "${target_source_source:-}"; then
      fail "Scratch directory ($scratch_dir) overlaps original Manager source bind path ($source_source); choose an isolated --scratch-dir"
    fi
  fi
  if [ "$cpa_config_type" = bind ] && [ -n "$cpa_config_source" ]; then
    if bind_overlaps_state_dir "$canon_scratch" "$cpa_config_source" ||
       bind_overlaps_state_dir "$canon_scratch" "${target_cpa_config_source:-}"; then
      fail "Scratch directory ($scratch_dir) overlaps original CPA config bind path ($cpa_config_source); choose an isolated --scratch-dir"
    fi
  fi
  if [ "$cpa_auth_type" = bind ] && [ -n "$cpa_auth_source" ]; then
    if bind_overlaps_state_dir "$canon_scratch" "$cpa_auth_source" ||
       bind_overlaps_state_dir "$canon_scratch" "${target_cpa_auth_source:-}"; then
      fail "Scratch directory ($scratch_dir) overlaps original CPA auth bind path ($cpa_auth_source); choose an isolated --scratch-dir"
    fi
  fi
}
check_state_dir_isolation() {
  local canon_state
  canon_state="$(canonical_path "$state_dir")" || exit 1
  [ "$canon_state" != / ] || fail 'State directory cannot be /'
  check_target_data_dir_isolation "$canon_state"
  check_scratch_dir_isolation "$canon_state"
  if [ "$source_type" = bind ]; then
    if bind_overlaps_state_dir "$canon_state" "$source_source" ||
       bind_overlaps_state_dir "$canon_state" "${target_source_source:-}"; then
      fail "State directory ($state_dir) overlaps original Manager source bind path ($source_source); run outside the source directory or choose an isolated --state-dir"
    fi
  fi
  if [ "$cpa_config_type" = bind ] && [ -n "$cpa_config_source" ]; then
    if bind_overlaps_state_dir "$canon_state" "$cpa_config_source" ||
       bind_overlaps_state_dir "$canon_state" "${target_cpa_config_source:-}"; then
      fail "State directory ($state_dir) overlaps original CPA config bind path ($cpa_config_source); choose an isolated --state-dir"
    fi
  fi
  if [ "$cpa_auth_type" = bind ] && [ -n "$cpa_auth_source" ]; then
    if bind_overlaps_state_dir "$canon_state" "$cpa_auth_source" ||
       bind_overlaps_state_dir "$canon_state" "${target_cpa_auth_source:-}"; then
      fail "State directory ($state_dir) overlaps original CPA auth bind path ($cpa_auth_source); run outside the CPA auth directory or choose an isolated --state-dir"
    fi
  fi
}
resolve_ui_origin() {
  local ui_host context
  if [ -n "$public_origin" ]; then
    printf '%s\n' "$public_origin"
    return 0
  fi
  ui_host="${public_host:-$host_ip}"
  case "$ui_host" in 0.0.0.0|::|'')
    context="$(docker context inspect --format '{{.Endpoints.docker.Host}}')"
    case "$context" in
      unix://*|npipe://*) ui_host=localhost ;;
      *) fail 'Remote Docker endpoint needs --public-host or --public-origin for a reachable browser URL' ;;
    esac ;;
  esac
  [[ "$ui_host" != *:* ]] || ui_host="[$ui_host]"
  printf 'http://%s:%s\n' "$ui_host" "$host_port"
}
check_source_identity() {
  [ "$(inspect "$manager_id" '{{.Id}}' 2>/dev/null || true)" = "$manager_id" ] || fail 'Original Manager identity changed'
  [ "$(inspect "$manager_id" '{{.Image}}' 2>/dev/null || true)" = "$manager_image" ] || fail 'Original Manager image changed'
  resolve_mount "$manager_id" "$source_destination" || fail 'Original Manager data mount disappeared'
  [ "$resolved_type:$resolved_source" = "$source_type:$source_source" ] || fail 'Original source mount changed'
  [ "$(manager_port_signature "$manager_id")" = "$published_ports" ] || fail 'Original Manager published port changed'
  if [ -n "$cpa_id" ]; then
    [ "$(inspect "$cpa_id" '{{.Id}}' 2>/dev/null || true)" = "$cpa_id" ] && [ "$(inspect "$cpa_id" '{{.Image}}' 2>/dev/null || true)" = "$cpa_image" ] || fail 'Original CPA identity changed'
    if [ -n "$cpa_config_source" ]; then
      resolve_mount "$cpa_id" /CLIProxyAPI/config.yaml || fail 'Original CPA config mount disappeared'
      [ "$resolved_type:$resolved_source" = "$cpa_config_type:$cpa_config_source" ] || fail 'Original CPA config mount changed'
    fi
    if [ -n "$cpa_auth_source" ]; then
      resolve_mount "$cpa_id" "${cpa_auth_destination:-/root/.cli-proxy-api}" || fail 'Original CPA auth mount disappeared'
      [ "$resolved_type:$resolved_source" = "$cpa_auth_type:$cpa_auth_source" ] || fail 'Original CPA auth mount changed'
    fi
  fi
}
verify_original_stopped_posture() {
  local context_mode="$1"
  if [ "$manager_running" = false ]; then
    [ "$(inspect "$manager_id" '{{.State.Running}}')" = false ] || fail 'Original Manager was recorded as stopped and is now running'
  elif [ "$context_mode" = active_upgrade ]; then
    [ "$(inspect "$manager_id" '{{.State.Running}}')" = false ] || fail 'Original Manager is running alongside an active upgrade state'
  fi
  if [ -n "$cpa_id" ] && [ "$mode" = managed ]; then
    if [ "$cpa_running" = false ]; then
      [ "$(inspect "$cpa_id" '{{.State.Running}}')" = false ] || fail 'Original CPA was recorded as stopped and is now running'
    elif [ "$context_mode" = active_upgrade ]; then
      [ "$(inspect "$cpa_id" '{{.State.Running}}')" = false ] || fail 'Original CPA is running alongside an active managed upgrade state'
    fi
  fi
}
verify_original_restart_policies() {
  local expectation="$1"
  [ "$has_restart_policy_keys" = 1 ] || return 0
  read_restart_policy "$manager_id"
  case "$expectation" in
    exact_recorded)
      [ "$resolved_restart_policy" = "$manager_restart_policy" ] || fail 'Original Manager restart policy changed unexpectedly' ;;
    transition_allowed)
      if [ "$manager_restart_policy" = always ]; then
        case "$resolved_restart_policy" in always|no) ;; *) fail 'Original Manager restart policy changed unexpectedly' ;; esac
      else
        [ "$resolved_restart_policy" = "$manager_restart_policy" ] || fail 'Original Manager restart policy changed unexpectedly'
      fi ;;
    neutralized)
      if [ "$manager_restart_policy" = always ]; then
        [ "$resolved_restart_policy" = no ] || fail 'Original Manager restart policy was not cleared from always'
      else
        [ "$resolved_restart_policy" = "$manager_restart_policy" ] || fail 'Original Manager restart policy changed unexpectedly'
      fi ;;
    *) fail "Internal restart policy verification mode error: $expectation" ;;
  esac
  if [ "$mode" = managed ] && [ -n "$cpa_id" ]; then
    read_restart_policy "$cpa_id"
    case "$expectation" in
      exact_recorded)
        [ "$resolved_restart_policy" = "$cpa_restart_policy" ] || fail 'Original CPA restart policy changed unexpectedly' ;;
      transition_allowed)
        if [ "$cpa_restart_policy" = always ]; then
          case "$resolved_restart_policy" in always|no) ;; *) fail 'Original CPA restart policy changed unexpectedly' ;; esac
        else
          [ "$resolved_restart_policy" = "$cpa_restart_policy" ] || fail 'Original CPA restart policy changed unexpectedly'
        fi ;;
      neutralized)
        if [ "$cpa_restart_policy" = always ]; then
          [ "$resolved_restart_policy" = no ] || fail 'Original CPA restart policy was not cleared from always'
        else
          [ "$resolved_restart_policy" = "$cpa_restart_policy" ] || fail 'Original CPA restart policy changed unexpectedly'
        fi ;;
    esac
  fi
}
hydrate_legacy_restart_policies_for_resume() {
  if [ "$has_restart_policy_keys" = 0 ]; then
    read_restart_policy "$manager_id"
    manager_restart_policy="$resolved_restart_policy"
    if [ -n "$cpa_id" ]; then
      read_restart_policy "$cpa_id"
      cpa_restart_policy="$resolved_restart_policy"
    else
      cpa_restart_policy=''
    fi
    has_restart_policy_keys=1
    write_state
  fi
}
neutralize_always_restart_policies() {
  hydrate_legacy_restart_policies_for_resume
  if [ "$manager_restart_policy" = always ]; then
    read_restart_policy "$manager_id"
    if [ "$resolved_restart_policy" = always ]; then
      docker update --restart no "$manager_id" >/dev/null
    fi
    read_restart_policy "$manager_id"
    [ "$resolved_restart_policy" = no ] || fail 'Original Manager restart policy could not be cleared from always'
  fi
  if [ "$mode" = managed ] && [ -n "$cpa_id" ] && [ "$cpa_restart_policy" = always ]; then
    read_restart_policy "$cpa_id"
    if [ "$resolved_restart_policy" = always ]; then
      docker update --restart no "$cpa_id" >/dev/null
    fi
    read_restart_policy "$cpa_id"
    [ "$resolved_restart_policy" = no ] || fail 'Original CPA restart policy could not be cleared from always'
  fi
}
restore_always_restart_policies() {
  [ "$has_restart_policy_keys" = 1 ] || return 0
  if [ "$mode" = managed ] && [ -n "$cpa_id" ] && [ "$cpa_restart_policy" = always ]; then
    read_restart_policy "$cpa_id"
    if [ "$resolved_restart_policy" != always ]; then
      docker update --restart always "$cpa_id" >/dev/null
    fi
    read_restart_policy "$cpa_id"
    [ "$resolved_restart_policy" = always ] || fail 'Original CPA restart policy could not be restored to always'
  fi
  if [ "$manager_restart_policy" = always ]; then
    read_restart_policy "$manager_id"
    if [ "$resolved_restart_policy" != always ]; then
      docker update --restart always "$manager_id" >/dev/null
    fi
    read_restart_policy "$manager_id"
    [ "$resolved_restart_policy" = always ] || fail 'Original Manager restart policy could not be restored to always'
  fi
}
req_image="$image"; req_manager="$manager"; req_source_destination="$source_destination"
req_source_version="$source_version"; req_cpa="$cpa"; req_cpa_version="$cpa_version"
req_mode="$mode"; req_history_mode="$history_mode"; req_hot_window="$hot_window"
req_extra_network="$extra_network"; req_public_host="$public_host"
req_public_origin="$public_origin"; req_inherited_env_names="$inherited_env_names"
req_target_data_dir="$target_data_dir"
req_compose_file="$compose_file"; req_compose_project="$compose_project"; req_handoff_env_file="$handoff_env_file"
if [ -z "$state_dir" ]; then
  if [ -z "$manager" ]; then
    candidates="$(docker ps -aq --filter label=com.docker.compose.service=cpa-manager-plus)"
    count=0
    while IFS= read -r candidate; do
      [ -n "$candidate" ] || continue
      [ -z "$(label "$candidate" dev.cpamp.upgrade.operation)" ] || continue
      manager="$candidate"; count=$((count + 1))
    done <<< "$candidates"
    [ "$count" = 1 ] || fail 'Select --manager explicitly: no unique old Compose Manager was found'
  fi
  selected_id="$(inspect "$manager" '{{.Id}}')"
  [[ "$selected_id" =~ ^[a-f0-9]{64}$ ]] || fail 'Invalid Manager container identity'
  state_dir="$(pwd -P)/.cpamp-v2-${selected_id:0:16}"
else
  mount_value state-dir "$state_dir"
  [ ! -L "$state_dir" ] || fail 'State directory must not be a symlink'
fi
case "$state_dir" in /*) ;; *) state_dir="$(pwd -P)/$state_dir" ;; esac
resume=0
persist_public_host_update=0
if [ -n "$state_dir" ] && [ -e "$state_dir/manifest" ]; then
  [ "$plan_only" = 0 ] || fail '--plan-only is for new operations only; preserve existing state and use its recovery instructions'
  # State is operator-owned. Reject group/world-writable or foreign state before locking.
  [ -d "$state_dir" ] && [ ! -L "$state_dir" ] || fail 'State directory must be an unlinked directory'
  state_access="$(ls -ldn "$state_dir")"
  read -r permissions links owner rest <<< "$state_access"
  [ "$owner" = "$(id -u)" ] && [[ "$permissions" == drwx------* ]] || fail 'State directory must be owned by this user with mode 0700'
  if [ "$rollback" = 1 ]; then
    check_unheld_state_lock
  else
    acquire_state_lock
  fi
  load_state; resume=1
  check_state_dir_isolation
  if [ -n "$req_manager" ]; then
    [ "$(inspect "$req_manager" '{{.Id}}' 2>/dev/null || true)" = "$manager_id" ] || fail 'Conflicting --manager for existing state directory'
  fi
  if [ -n "$req_cpa" ]; then
    [ -n "$cpa_id" ] && [ "$(inspect "$req_cpa" '{{.Id}}' 2>/dev/null || true)" = "$cpa_id" ] || fail 'Conflicting --cpa for existing state directory'
  fi
  if [ -n "$req_image" ]; then
    [ "$(docker image inspect --format '{{.Id}}' "$req_image" 2>/dev/null || true)" = "$image_id" ] || fail 'Conflicting --image for existing state directory'
  fi
  [ -z "$req_source_destination" ] || [ "$req_source_destination" = "$source_destination" ] || fail 'Conflicting --source-mount for existing state directory'
  [ -z "$req_source_version" ] || [ "$req_source_version" = "$source_version" ] || fail 'Conflicting --source-version for existing state directory'
  [ -z "$req_cpa_version" ] || [ "$req_cpa_version" = "$cpa_version" ] || fail 'Conflicting --cpa-version for existing state directory'
  [ -z "$req_mode" ] || [ "$req_mode" = "$mode" ] || fail 'Conflicting --mode for existing state directory'
  [ -z "$req_history_mode" ] || [ "$req_history_mode" = "$history_mode" ] || fail 'Conflicting --history-mode for existing state directory'
  [ -z "$req_hot_window" ] || [ "$req_hot_window" = "$hot_window" ] || fail 'Conflicting --hot-window for existing state directory'
  [ "$authorize_cpa_stop_import" = 0 ] || [ "$mode" = managed ] || fail '--authorize-cpa-stop-import is only valid for managed mode'
  if [ "$rollback" = 0 ] && [ -n "$extra_network" ]; then
    resolve_extra_network "$extra_network"
    if [ "$resolved_extra_network" != "$extra_network" ]; then
      extra_network="$resolved_extra_network"
      persist_public_host_update=1
    fi
  fi
  if [ -n "$req_extra_network" ]; then
    if [ -z "$extra_network" ]; then
      fail 'Conflicting --network for existing state directory'
    elif [ "$req_extra_network" != "$extra_network" ]; then
      [ "$(docker network inspect --format '{{.Name}}' "$req_extra_network" 2>/dev/null || true)" = "$extra_network" ] || fail 'Conflicting --network for existing state directory'
    fi
  fi
  [ -z "$req_public_origin" ] || [ "$req_public_origin" = "$public_origin" ] || fail 'Conflicting --public-origin for existing state directory'
  [ -z "$req_inherited_env_names" ] || [ "$req_inherited_env_names" = "$inherited_env_names" ] || fail 'Conflicting --inherit-env for existing state directory'
  if [ -n "$req_public_host" ]; then
    if [ "$rollback" = 1 ]; then
      [ "$req_public_host" = "$public_host" ] || fail 'Conflicting --public-host for existing state directory'
    elif [ -n "$public_host" ] && [ "$req_public_host" != "$public_host" ]; then
      fail 'Conflicting --public-host for existing state directory'
    elif [ -z "$public_host" ]; then
      public_host="$req_public_host"
      persist_public_host_update=1
    fi
  fi
  if [ -n "$req_target_data_dir" ]; then
    [ "$target_topology" = single-bind-data ] || fail 'Conflicting --target-data-dir for existing volume-mode state directory'
    [ "$req_target_data_dir" = "$target_data_dir" ] || fail 'Conflicting --target-data-dir for existing state directory'
  fi
  if [ "$rollback" = 0 ]; then
    ui_origin="$(resolve_ui_origin)"
  fi
else
  [ "$handoff_compose" = 0 ] || fail '--handoff-compose requires an existing completed --state-dir'
  [ "$detach_backfill_source" = 0 ] || fail '--detach-backfill-source requires an existing handed-off --state-dir'
  [ "$rollback" = 0 ] || fail 'Rollback requires the original --state-dir'
  history_mode="${req_history_mode:-full}"
  hot_window="$req_hot_window"
  handoff_backfill_active='0'
  [ -n "$image" ] || fail 'Choose an explicit v2 image with --image'
  valid_image_ref "$image"
  if [ -n "$extra_network" ]; then
    resolve_extra_network "$extra_network"
    extra_network="$resolved_extra_network"
  fi
  if [ -z "$manager" ]; then
    candidates="$(docker ps -aq --filter label=com.docker.compose.service=cpa-manager-plus)"
    count=0
    while IFS= read -r candidate; do
      [ -n "$candidate" ] || continue
      # Existing v2 operation containers are never rediscovered as old sources.
      [ -z "$(label "$candidate" dev.cpamp.upgrade.operation)" ] || continue
      manager="$candidate"; count=$((count + 1))
    done <<< "$candidates"
    [ "$count" = 1 ] || fail 'Select --manager explicitly: no unique old Compose Manager was found'
  fi
  scalar manager "$manager"
  manager_id="$(inspect "$manager" '{{.Id}}')"; manager_image="$(inspect "$manager_id" '{{.Image}}')"
  [[ "$manager_id" =~ ^[a-f0-9]{64}$ ]] || fail 'Invalid Manager container identity'
  [[ "$manager_image" =~ ^sha256:[a-f0-9]{64}$ ]] || fail 'Invalid Manager image identity'
  [ -z "$(label "$manager_id" dev.cpamp.upgrade.operation)" ] || fail 'Selected Manager is already a v2 upgrade deployment'
  manager_running="$(inspect "$manager_id" '{{.State.Running}}')"
  case "$manager_running" in true|false) ;; *) fail 'Invalid Manager running state' ;; esac
  read_restart_policy "$manager_id"
  manager_restart_policy="$resolved_restart_policy"
  has_restart_policy_keys=1
  env_scalar_value 'Original Manager TZ' "$manager_id" TZ
  if [ "$resolved_env_defined" = 1 ]; then
    valid_tz_value "$resolved_env_value" || fail 'Invalid TZ value on original Manager'
    manager_tz="$resolved_env_value"
  else
    manager_tz=''
  fi
  if [ -n "$inherited_env_names" ]; then
    IFS=, read -r -a inherited_check_list <<< "$inherited_env_names"
    for inherited_name in "${inherited_check_list[@]}"; do
      env_scalar_value "--inherit-env $inherited_name" "$manager_id" "$inherited_name"
      [ "$resolved_env_defined" = 1 ] || fail "Original Manager does not define --inherit-env variable: $inherited_name"
    done
  fi
  [ -z "$(env_value "$manager_id" CPA_MANAGER_CONFIG)" ] || fail 'Config-file Manager paths (CPA_MANAGER_CONFIG) cannot be verified safely from Docker metadata'
  [ -z "$(env_value "$manager_id" CPA_MANAGER_DATA_KEY_FILE)" ] || fail 'External Manager data-key secret is unsupported; source requires colocated usage.sqlite and data.key'
  env_assert_absent_or_empty 'Manager CPA_MANAGER_DATA_KEY' "$manager_id" CPA_MANAGER_DATA_KEY 'External Manager data-key secret is unsupported; source requires colocated usage.sqlite and data.key'
  manager_mount_lines="$(mounts "$manager_id")"
  while IFS=$'\t' read -r kind name src destination rw; do
    [ -n "$kind" ] || continue
    [ "$destination" = / ] || destination="${destination%/}"
    case "$destination" in
      */config.json) fail 'Mounted Manager config.json paths cannot be verified safely from Docker metadata' ;;
      /run/secrets|/run/secrets/cpa_data_key|/run/secrets/cpa_data_key/*) fail 'External Manager data-key secret mount is unsupported; source requires colocated usage.sqlite and data.key' ;;
    esac
  done <<< "$manager_mount_lines"
  manager_tmpfs_lines="$(tmpfs_destinations "$manager_id")" || fail 'Cannot inspect Manager tmpfs mounts'
  while IFS= read -r tmpfs_dst; do
    [ -n "$tmpfs_dst" ] || continue
    [ "$tmpfs_dst" = / ] || tmpfs_dst="${tmpfs_dst%/}"
    case "$tmpfs_dst" in
      */config.json) fail 'Mounted Manager config.json paths cannot be verified safely from Docker metadata' ;;
      /run/secrets|/run/secrets/cpa_data_key|/run/secrets/cpa_data_key/*) fail 'External Manager data-key secret mount is unsupported; source requires colocated usage.sqlite and data.key' ;;
    esac
  done <<< "$manager_tmpfs_lines"
  data_dir="$(env_value "$manager_id" USAGE_DATA_DIR)"
  [ -z "$data_dir" ] || data_dir="$(clean_container_path USAGE_DATA_DIR "$data_dir")"
  db_path="$(env_value "$manager_id" USAGE_DB_PATH)"
  [ -z "$db_path" ] || db_path="$(clean_container_path USAGE_DB_PATH "$db_path")"
  db_path="${db_path:-${data_dir:-${source_destination:-/data}}/usage.sqlite}"
  data_dir="${data_dir:-${db_path%/*}}"
  key_path="$(env_value "$manager_id" CPA_MANAGER_DATA_KEY_PATH)"
  [ -z "$key_path" ] || key_path="$(clean_container_path CPA_MANAGER_DATA_KEY_PATH "$key_path")"
  key_path="${key_path:-$data_dir/data.key}"
  [[ "$data_dir" = /* ]] && [ "$data_dir" != / ] && [[ "$db_path" = /* ]] && [[ "$key_path" = /* ]] || fail 'Source paths must be absolute container paths'
  [ "$data_dir" = "${db_path%/*}" ] || fail 'Archives/data directory differs from database root; no partial migration is permitted'
  [ "${db_path##*/}" = usage.sqlite ] && [ "${key_path##*/}" = data.key ] && [ "${db_path%/*}" = "${key_path%/*}" ] || fail 'Source requires colocated usage.sqlite and data.key; select a supported deployment layout'
  source_destination="${source_destination:-${db_path%/*}}"
  [ "$source_destination" = "${db_path%/*}" ] || fail 'source-mount must match the configured database/key parent'
  resolve_mount "$manager_id" "$source_destination" || fail 'No exact persisted source mount; do not mount a broad host parent'
  source_type="$resolved_type"; source_source="$resolved_source"
  # Child mounts or tmpfs overlays could hide archives or credential members in the old view.
  while IFS=$'\t' read -r kind name src destination rw; do
    [ -n "$kind" ] || continue
    [ "$destination" = / ] || destination="${destination%/}"
    [[ "$destination" != "$source_destination/"* ]] || fail 'Nested source mounts need an explicit unified offline source; no partial copy is permitted'
  done <<< "$manager_mount_lines"
  while IFS= read -r tmpfs_dst; do
    [ -n "$tmpfs_dst" ] || continue
    [ "$tmpfs_dst" = / ] || tmpfs_dst="${tmpfs_dst%/}"
    [ "$tmpfs_dst" != "$source_destination" ] || fail 'Source data directory cannot be backed by tmpfs'
    [[ "$tmpfs_dst" != "$source_destination/"* ]] || fail 'Nested source mounts need an explicit unified offline source; no partial copy is permitted'
  done <<< "$manager_tmpfs_lines"
  if [ -z "$source_version" ]; then
    observed="$(image_label "$manager_image" org.opencontainers.image.version)"
    if [[ "$observed" =~ $manager_v1_14_re ]]; then source_version="v${observed#[vV]}"; fi
  fi
  networks="$(inspect "$manager_id" '{{range $name,$network := .NetworkSettings.Networks}}{{println $name}}{{end}}')"
  project="$(label "$manager_id" com.docker.compose.project)"
  if [ -z "$cpa" ] && [ -n "$project" ]; then
    candidates="$(docker ps -aq --filter "label=com.docker.compose.project=$project" --filter label=com.docker.compose.service=cli-proxy-api)"
    count=0
    while IFS= read -r candidate; do [ -z "$candidate" ] || { cpa="$candidate"; count=$((count + 1)); }; done <<< "$candidates"
    [ "$count" -le 1 ] || fail 'Select --cpa explicitly: associated Compose CPA is ambiguous'
  fi
  cpa_id=''; cpa_image=''; cpa_running=false; cpa_restart_policy=''; cpa_config_type=''; cpa_config_source=''
  cpa_auth_destination=''; cpa_auth_type=''; cpa_auth_source=''
  if [ -n "$cpa" ]; then
    cpa_id="$(inspect "$cpa" '{{.Id}}')"; cpa_image="$(inspect "$cpa_id" '{{.Image}}')"; cpa_running="$(inspect "$cpa_id" '{{.State.Running}}')"
    [[ "$cpa_id" =~ ^[a-f0-9]{64}$ ]] && [[ "$cpa_image" =~ ^sha256:[a-f0-9]{64}$ ]] || fail 'Invalid CPA container identity'
    case "$cpa_running" in true|false) ;; *) fail 'Invalid CPA running state' ;; esac
    read_restart_policy "$cpa_id"
    cpa_restart_policy="$resolved_restart_policy"
    [ "$cpa_id" != "$manager_id" ] || fail 'CPA cannot be the Manager container'
    if [ "$mode" != external ]; then
      if resolve_mount "$cpa_id" /CLIProxyAPI/config.yaml; then
        if [ "$resolved_type" = bind ]; then cpa_config_type="$resolved_type"; cpa_config_source="$resolved_source"; fi
      fi
      has_default_cpa_auth=0; default_cpa_auth_type=''; default_cpa_auth_source=''
      has_tilde_cpa_auth=0; tilde_cpa_auth_type=''; tilde_cpa_auth_source=''
      if resolve_mount "$cpa_id" /root/.cli-proxy-api; then
        has_default_cpa_auth=1; default_cpa_auth_type="$resolved_type"; default_cpa_auth_source="$resolved_source"
      fi
      if resolve_mount "$cpa_id" /root/auth-dir; then
        has_tilde_cpa_auth=1; tilde_cpa_auth_type="$resolved_type"; tilde_cpa_auth_source="$resolved_source"
      fi
      if [ "$has_default_cpa_auth" = 1 ] && [ "$has_tilde_cpa_auth" = 1 ]; then
        fail 'CPA container mounts both /root/.cli-proxy-api and /root/auth-dir (~/auth-dir); retain only the active CPA auth mount or pass --mode external'
      elif [ "$has_default_cpa_auth" = 1 ]; then
        cpa_auth_destination=/root/.cli-proxy-api; cpa_auth_type="$default_cpa_auth_type"; cpa_auth_source="$default_cpa_auth_source"
      elif [ "$has_tilde_cpa_auth" = 1 ]; then
        cpa_auth_destination=/root/auth-dir; cpa_auth_type="$tilde_cpa_auth_type"; cpa_auth_source="$tilde_cpa_auth_source"
      fi
      if [ -n "$cpa_auth_destination" ]; then
        cpa_mount_lines="$(mounts "$cpa_id")"
        while IFS=$'\t' read -r kind name src destination rw; do
          [ -n "$kind" ] || continue
          [ "$destination" = / ] || destination="${destination%/}"
          [[ "$destination" != "$cpa_auth_destination/"* ]] || fail 'Nested CPA auth mounts are unsupported; select a unified CPA auth directory or --mode external'
        done <<< "$cpa_mount_lines"
        cpa_tmpfs_lines="$(tmpfs_destinations "$cpa_id")" || fail 'Cannot inspect CPA tmpfs mounts'
        while IFS= read -r tmpfs_dst; do
          [ -n "$tmpfs_dst" ] || continue
          [ "$tmpfs_dst" = / ] || tmpfs_dst="${tmpfs_dst%/}"
          [ "$tmpfs_dst" != "$cpa_auth_destination" ] && [[ "$tmpfs_dst" != "$cpa_auth_destination/"* ]] ||
            fail 'CPA auth directory cannot be backed or overlaid by tmpfs'
        done <<< "$cpa_tmpfs_lines"
      fi
    fi
    if [ -z "$cpa_version" ]; then
      observed="$(image_label "$cpa_image" org.opencontainers.image.version)"
      if [[ "$observed" =~ $semver_re ]]; then cpa_version="$observed"; fi
      if [ -z "$cpa_version" ]; then
        observed_ref="$(inspect "$cpa_id" '{{.Config.Image}}')"
        if tag_release="$(cpa_image_tag_release "$observed_ref")"; then cpa_version="$tag_release"; fi
      fi
    fi
  fi
  if [ -z "$mode" ]; then
    if [ -n "$cpa_config_source" ] && [ -n "$cpa_auth_source" ]; then mode=managed; else mode=external; fi
  fi
  if [ "$authorize_cpa_stop_import" = 1 ] && [ "$mode" != managed ]; then
    fail '--authorize-cpa-stop-import is only valid for managed mode'
  fi
  if [ "$mode" = managed ]; then
    [ -n "$cpa_config_source" ] && [ -n "$cpa_auth_source" ] || fail 'Managed import needs exact CPA config.yaml and auth mounts; select --cpa with those mounts or --mode external'
  fi
  if [ -n "$cpa_version" ]; then
    cpa_v8_supported "$cpa_version"
  elif [ "$mode" = managed ]; then
    fail 'CPA release is unknown; supply --cpa-version with the actual observed v8 release (v8.0.0 or later v8)'
  fi
  bindings="$(inspect "$manager_id" '{{range $p,$bindings := .NetworkSettings.Ports}}{{if eq $p "18317/tcp"}}{{range $bindings}}{{printf "%s\t%s\n" .HostIp .HostPort}}{{end}}{{end}}{{end}}')"
  if [ -z "$bindings" ]; then
    bindings="$(inspect "$manager_id" '{{range $p,$bindings := .HostConfig.PortBindings}}{{if eq $p "18317/tcp"}}{{range $bindings}}{{printf "%s\t%s\n" .HostIp .HostPort}}{{end}}{{end}}{{end}}')"
  fi
  host_ip=''; host_ips=''; host_port=''
  has_wildcard_unspecified=0; has_wildcard_v4=0; has_wildcard_v6=0; has_concrete_ip=0
  while IFS= read -r binding_line; do
    [ -n "$binding_line" ] || continue
    ip="${binding_line%%$'\t'*}"
    port="${binding_line#*$'\t'}"
    [ -n "$port" ] || continue
    if [ -z "$host_port" ]; then host_port="$port"
    elif [ "$port" != "$host_port" ]; then fail 'Multiple different published Manager ports require an explicit supported deployment'; fi
    ip="${ip#[}"; ip="${ip%]}"
    case "$ip" in
      '') has_wildcard_unspecified=1 ;;
      0.0.0.0) has_wildcard_v4=1 ;;
      '::') has_wildcard_v6=1 ;;
      *)
        has_concrete_ip=1
        canon_ip="$(canon_concrete_ip "$ip")" || fail "Invalid published IP binding on Manager: $ip"
        if [[ ",${host_ips}," != *",$canon_ip,"* ]]; then
          host_ips="${host_ips:+$host_ips,}$canon_ip"
        fi ;;
    esac
  done <<< "$bindings"
  [[ "$host_port" =~ ^[0-9]+$ ]] && [ "$host_port" -gt 0 ] && [ "$host_port" -le 65535 ] || fail 'Old Manager has no concrete published 18317/tcp port'
  if [ "$has_concrete_ip" = 1 ] && { [ "$has_wildcard_unspecified" = 1 ] || [ "$has_wildcard_v4" = 1 ] || [ "$has_wildcard_v6" = 1 ]; }; then
    fail 'Mixed wildcard and concrete IP bindings on 18317/tcp are unsupported'
  fi
  if [ "$has_concrete_ip" = 0 ]; then
    if [ "$has_wildcard_v4" = 1 ] && [ "$has_wildcard_v6" = 1 ]; then
      host_ip=0.0.0.0
      host_ips='0.0.0.0,::'
    elif [ "$has_wildcard_v4" = 1 ]; then
      host_ip=0.0.0.0
      host_ips=0.0.0.0
    elif [ "$has_wildcard_v6" = 1 ]; then
      host_ip='::'
      host_ips='::'
    else
      host_ip=''
      host_ips='*'
    fi
  else
    host_ip="${host_ips%%,*}"
  fi
  published_ports="$(manager_port_signature "$manager_id")"
  [ -n "$published_ports" ] || fail 'Old Manager has no recorded 18317/tcp port configuration'
  ui_origin="$(resolve_ui_origin)"
  operation="cpamp-v2-${manager_id:0:16}"
  target_name="$operation"; target_id=''; backup_volume="$operation-backup"
  if [ -n "$req_target_data_dir" ]; then
    manifest_version=2
    target_topology=single-bind-data
    target_data_dir="$req_target_data_dir"
    target_data_daemon_source=''
    target_storage_id=''
    target_volume=''; runtime_volume=''
    validate_target_data_dir_ready "$target_data_dir" 1
  else
    manifest_version=''; target_topology=''; target_data_dir=''; target_data_daemon_source=''; target_storage_id=''
    target_volume="$operation-data"; runtime_volume="$operation-runtime"
  fi
  handoff_compose_file=''; handoff_env_file=''; handoff_project=''; handoff_container_id=''; has_handoff_keys=0
  assert_distinct_operation_volumes
  state_dir="${state_dir:-$(pwd -P)/.$operation}"
  check_state_dir_isolation
  [ ! -e "$state_dir" ] && [ ! -L "$state_dir" ] || fail "State directory exists without a manifest; preserve it: $state_dir"
  state_parent="${state_dir%/*}"; state_parent="${state_parent:-/}"
  [ -d "$state_parent" ] || fail "State directory parent does not exist: $state_parent"
  ! docker inspect "$target_name" >/dev/null 2>&1 || fail "Target container $target_name already exists without a state manifest; preserve it and use its original --state-dir"
  if [ "$target_topology" = single-bind-data ]; then
    if docker volume inspect "$backup_volume" >/dev/null 2>&1; then volume_identity "$backup_volume"; fi
  else
    for vol in "$target_volume" "$backup_volume" "$runtime_volume"; do
      if docker volume inspect "$vol" >/dev/null 2>&1; then volume_identity "$vol"; fi
    done
  fi
  image_ref="$image"; image_id=''; image_version=''; image_revision=''
  if docker image inspect --format '{{.Id}}' "$image" >/dev/null 2>&1 &&
     { [[ "$image" =~ ^sha256:[a-f0-9]{64}$ ]] || [[ "$image" == *@sha256:* ]]; }; then
    image_id="$(docker image inspect --format '{{.Id}}' "$image")"
    image_version="$(image_label "$image_id" org.opencontainers.image.version)"; image_revision="$(image_label "$image_id" org.opencontainers.image.revision)"
    [[ "$image_id" =~ ^sha256:[a-f0-9]{64}$ ]] || fail 'Image has no immutable content identity'
    [[ "$image_version" =~ $v2_release_re ]] || fail 'Image must identify a v2 Manager release'
    [[ "$image_revision" =~ ^[a-f0-9]{40}$ ]] || fail 'Image lacks a full source revision'
  elif [[ "$image" =~ ^sha256:[a-f0-9]{64}$ ]]; then
    fail "Pinned local image digest is not locally available: $image"
  fi
  target_source_source="$source_source"
  target_cpa_config_source="$cpa_config_source"
  target_cpa_auth_source="$cpa_auth_source"
  phase=prepared
fi

# Newline-separated networks are encoded as a comma list in the manifest.
# Network names cannot contain comma or whitespace.
network_list=''
seen_networks=','
while IFS= read -r network; do
  [ -n "$network" ] || continue
  object_name network "$network"
  case "$network" in host|none) fail 'Host/none networking is unsupported; select a bridge-network deployment' ;; esac
  [[ "$seen_networks" != *",$network,"* ]] || continue
  seen_networks="$seen_networks$network,"
  network_list="${network_list:+$network_list,}$network"
done <<< "${networks//,/$'\n'}"
networks="$network_list"
[ -n "$networks" ] || networks=bridge
display_networks="$networks"
if [ -n "$extra_network" ] && [[ ",$networks," != *",$extra_network,"* ]]; then
  display_networks="$networks,$extra_network"
fi
# Bind rollback to durable HostConfig, not ephemeral NetworkSettings that Docker
# may clear after stop. The selected actual allocated host port is saved above.
check_source_identity
say "Original Manager: $manager_id ($manager_image)"
say "Source: $source_type:$source_source -> /upgrade/source:ro; Manager release: ${source_version:-unknown (engine must qualify source family)}"
if [ -n "$image_id" ]; then
  say "Target: $image_id; release $image_version; source revision $image_revision"
else
  say "Target: $image_ref (will pull and verify v2 release identity after confirmation, before stopping any source service)"
fi
file_size_bytes() {
  local p="$1" sz=''
  [ -f "$p" ] && [ ! -L "$p" ] || { printf '0\n'; return 0; }
  sz="$(stat -c '%s' "$p" 2>/dev/null || stat -f '%z' "$p" 2>/dev/null || printf '0')"
  [[ "$sz" =~ ^[0-9]+$ ]] || sz=0
  printf '%s\n' "$sz"
}

format_size_human() {
  local bytes="${1:-0}"
  awk -v b="$bytes" 'BEGIN {
    if (b >= 1073741824) printf "%.2f GiB\n", b / 1073741824;
    else if (b >= 1048576) printf "%.1f MiB\n", b / 1048576;
    else if (b >= 1024) printf "%.1f KiB\n", b / 1024;
    else printf "%d B\n", b;
  }'
}

print_source_size_guidance() {
  local db_bytes="${1:-0}" wal_bytes="${2:-0}" total_bytes threshold_bytes=536870912 human_total wal_note=''
  [[ "$db_bytes" =~ ^[0-9]+$ ]] || db_bytes=0
  [[ "$wal_bytes" =~ ^[0-9]+$ ]] || wal_bytes=0
  total_bytes=$((db_bytes + wal_bytes))
  [ "$total_bytes" -gt 0 ] || return 0
  human_total="$(format_size_human "$total_bytes")"
  if [ "$wal_bytes" -gt 0 ]; then
    wal_note=" (includes WAL $(format_size_human "$wal_bytes"); a running Manager typically checkpoints WAL on stop)"
  fi
  say "Source database size (estimated before stop): ${human_total}${wal_note}"
  if [ "$total_bytes" -ge "$threshold_bytes" ]; then
    if [ "$history_mode" = deferred ]; then
      say "Deferred history mode selected for large database (${human_total}): recent window copies offline and older history backfills in the background while keeping the legacy source mounted read-only."
    else
      say "Large database notice (${human_total} >= 512 MiB): full history mode copies and verifies the entire database offline, which can take several minutes of Manager downtime."
      say "Tip: consider --history-mode deferred (copies recent 7d hot window offline, backfills older history in background while keeping /upgrade/source mounted read-only; requires no existing usage archives and no in-progress migration, verified during offline preflight)."
    fi
  fi
}

is_local_docker_daemon() {
  local ctx_host=''
  ctx_host="$(docker context inspect --format '{{.Endpoints.docker.Host}}' 2>/dev/null || true)"
  case "$ctx_host" in
    unix://*|npipe://*) return 0 ;;
    *) return 1 ;;
  esac
}

verify_managed_image_has_cpa() {
  local img="$1" probe_out='' probe_rc=0
  [ "$mode" = managed ] || return 0
  set +e
  probe_out="$(docker run --rm --no-healthcheck --network none --user 0:0 \
    --entrypoint /bin/sh "$img" -ceu \
    'if [ -f /usr/local/bin/cli-proxy-api ] && [ -x /usr/local/bin/cli-proxy-api ]; then printf "present\n"; else printf "missing\n"; fi' 2>/dev/null)"
  probe_rc=$?
  set -e
  if [ "$probe_rc" -eq 0 ] && [ "$probe_out" = present ]; then
    return 0
  fi
  if [ "$probe_rc" -eq 0 ] && [ "$probe_out" = missing ]; then
    fail 'Target image does not include bundled /usr/local/bin/cli-proxy-api required for --mode managed; use the full v2 image or pass --mode external. No source service was stopped.'
  fi
  fail 'Unable to verify bundled /usr/local/bin/cli-proxy-api in target image; inspect Docker daemon/image health and retry. No source service was stopped.'
}

estimate_volume_source_size_prestop() {
  local img="$1" out='' db_bytes=0 wal_bytes=0
  [ "$source_type" = volume ] || return 0
  out="$(docker run --rm --no-healthcheck --network none --user 0:0 \
    --mount "type=volume,src=$source_source,dst=/upgrade/source,readonly,volume-nocopy" \
    --entrypoint /bin/sh "$img" -ceu \
    's1=0; s2=0; [ -f /upgrade/source/usage.sqlite ] && [ ! -L /upgrade/source/usage.sqlite ] && s1="$(stat -c %s /upgrade/source/usage.sqlite 2>/dev/null || echo 0)"; [ -f /upgrade/source/usage.sqlite-wal ] && [ ! -L /upgrade/source/usage.sqlite-wal ] && s2="$(stat -c %s /upgrade/source/usage.sqlite-wal 2>/dev/null || echo 0)"; printf "%s %s\n" "$s1" "$s2"' 2>/dev/null || true)"
  if [[ "$out" =~ ^([0-9]+)[[:space:]]+([0-9]+)$ ]]; then
    db_bytes="${BASH_REMATCH[1]}"
    wal_bytes="${BASH_REMATCH[2]}"
    print_source_size_guidance "$db_bytes" "$wal_bytes"
  fi
}

say "Mode: $mode; associated CPA: ${cpa_id:-not identified (external connection must be proven in UI)}; observed release: ${cpa_version:-unknown}"
say "History mode: $history_mode${hot_window:+ (hot window: $hot_window)}"
if [ "$source_type" = bind ]; then
  if is_local_docker_daemon; then
    print_source_size_guidance "$(file_size_bytes "$source_source/usage.sqlite")" "$(file_size_bytes "$source_source/usage.sqlite-wal")"
  else
    say "Source database size (estimated before stop): unavailable for remote Docker host; size will be checked during offline preflight."
  fi
else
  say "Source database size (estimated before stop): named volume ($source_source); size will be checked before stopping the Manager."
fi
if [ "$mode" = managed ]; then
  say "Will stop original Manager ($manager_id) AND associated CPA ($cpa_id) after separate authorizations (clearing --restart always until explicit rollback). Source data remains intact."
else
  say "Will stop only original Manager ($manager_id) (clearing --restart always until explicit rollback); CPA is NOT stopped in external mode. Source data remains intact."
fi
if [ "$target_topology" = single-bind-data ]; then
  say "Target bind data directory: $target_data_dir (no separate /runtime volume); backup volume: $backup_volume"
else
  say "Separate new volumes: $target_volume, $backup_volume (verified bundle), $runtime_volume"
fi
say "Published endpoint: ${host_ips:-${host_ip:-0.0.0.0}}:$host_port; public origin: ${public_origin:-request host (local HTTP)}; networks: $display_networks"
say "Private deployment state: $state_dir/manifest (no credentials); no automatic rollback after possible v2 writes."
if [ "$plan_only" = 1 ]; then
  say 'Preview only: Docker metadata is not source-data qualification or CPA ownership authorization.'
  say 'Mode and version information above are candidate selections from Docker metadata or operator input, not verified admission.'
  say 'No approval is saved by this preview; re-identify the source, image, mounts, and CPA ownership before execution.'
  if [ "$mode" = managed ]; then
    say 'Full Embedded is a candidate only for an exclusively controlled CPA with explicit permission to stop and import it (requires --authorize-cpa-stop-import with --confirm). Otherwise choose --mode external or stop here.'
  else
    say 'External keeps the CPA under its existing owner; verify the connection and single collector before activation.'
  fi
  say 'Pause any external deployment reconciler or automatic updater before applying a separately reviewed plan. Re-run discovery and confirmation for the actual operation.'
  say 'No deployment changes performed. Offline preflight, backup, capacity and business verification remain required.'
  exit 0
fi

target_identity() {
  local ref actual_id mount_lines kind name src dst rw destination expected expected_rw
  local target_env_data_dir target_db_path target_key_path target_runtime_dir target_ports
  if [ -n "$target_id" ]; then
    docker inspect "$target_id" >/dev/null 2>&1 || fail 'Recorded target container disappeared; preserve v2 volumes and inspect'
    [ "$(inspect "$target_name" '{{.Id}}' 2>/dev/null || true)" = "$target_id" ] || fail 'Target container name does not resolve to recorded target identity'
    ref="$target_id"
  else
    docker inspect "$target_name" >/dev/null 2>&1 || fail 'Target container is missing'
    ref="$target_name"
  fi
  [ "$(label "$ref" dev.cpamp.upgrade.operation)" = "$operation" ] &&
    [ "$(inspect "$ref" '{{.Image}}')" = "$image_id" ] || fail 'Target container identity differs from this operation'
  actual_id="$(inspect "$ref" '{{.Id}}')"
  [[ "$actual_id" =~ ^[a-f0-9]{64}$ ]] && [ "$actual_id" != "$manager_id" ] && [ "$actual_id" != "$cpa_id" ] || fail 'Invalid target container ID'
  [ -z "$target_id" ] || [ "$actual_id" = "$target_id" ] || fail 'Target container ID changed; refusing a different object'
  [ "$(inspect "$ref" '{{.HostConfig.Privileged}}')" = false ] || fail 'Target container must not run privileged'
  case "$(inspect "$ref" '{{.HostConfig.NetworkMode}}')" in host|none) fail 'Target container network mode was modified' ;; esac
  local target_tmpfs_lines
  target_tmpfs_lines="$(tmpfs_destinations "$ref")" || fail 'Cannot inspect target tmpfs mounts'
  [ -z "$target_tmpfs_lines" ] || fail 'Unexpected target tmpfs mount'
  if [ "$target_topology" = single-bind-data ]; then
    volume_identity "$backup_volume"
    if [ "$source_type" = volume ]; then
      [ "$source_source" != "$backup_volume" ] || fail 'Source volume collides with target backup volume'
    fi
    if [ "$cpa_auth_type" = volume ]; then
      [ "$cpa_auth_source" != "$backup_volume" ] || fail 'CPA auth volume collides with target backup volume'
    fi
    mount_lines="$(mounts "$ref")"
    while IFS=$'\t' read -r kind name src dst rw; do
      [ -n "$kind" ] || continue
      if [ "$dst" = /legacy ] || [[ "$dst" == /legacy/* ]]; then fail 'Target container must not mount /legacy'; fi
      case "$dst" in
        /data|/upgrade/backup|/upgrade/source) ;;
        /upgrade/cpa/config.yaml|/upgrade/auths) [ "$mode" = managed ] || fail "Unexpected target mount in external mode: $dst" ;;
        *) fail "Unexpected target mount: $dst" ;;
      esac
    done <<< "$mount_lines"
    for destination in /data /upgrade/backup /upgrade/source; do
      case "$destination" in
        /data) expected="bind:${target_data_daemon_source:-$target_data_dir}"; expected_rw=true ;;
        /upgrade/backup) expected="volume:$backup_volume"; expected_rw=false ;;
        /upgrade/source) expected="$source_type:$target_source_source"; expected_rw=false ;;
      esac
      resolve_mount "$ref" "$destination" || fail "Target mount missing: $destination"
      [ "$resolved_type:$resolved_source" = "$expected" ] || fail "Target mount changed: $destination"
      [ "$resolved_rw" = "$expected_rw" ] || fail "Target mount access mode changed: $destination"
    done
  else
    volume_identity "$target_volume"; volume_identity "$backup_volume"; volume_identity "$runtime_volume"
    if [ "$source_type" = volume ]; then
      [ "$source_source" != "$target_volume" ] && [ "$source_source" != "$backup_volume" ] && [ "$source_source" != "$runtime_volume" ] || fail 'Source volume collides with target operation volumes'
    fi
    if [ "$cpa_auth_type" = volume ]; then
      [ "$cpa_auth_source" != "$target_volume" ] && [ "$cpa_auth_source" != "$backup_volume" ] && [ "$cpa_auth_source" != "$runtime_volume" ] || fail 'CPA auth volume collides with target operation volumes'
    fi
    mount_lines="$(mounts "$ref")"
    while IFS=$'\t' read -r kind name src dst rw; do
      [ -n "$kind" ] || continue
      if [ "$dst" = /legacy ] || [[ "$dst" == /legacy/* ]]; then fail 'Target container must not mount /legacy'; fi
      case "$dst" in
        /data|/runtime|/upgrade/backup|/upgrade/source) ;;
        /upgrade/cpa/config.yaml|/upgrade/auths) [ "$mode" = managed ] || fail "Unexpected target mount in external mode: $dst" ;;
        *) fail "Unexpected target mount: $dst" ;;
      esac
    done <<< "$mount_lines"
    for destination in /data /runtime /upgrade/backup /upgrade/source; do
      case "$destination" in
        /data) expected="volume:$target_volume"; expected_rw=true ;;
        /runtime) expected="volume:$runtime_volume"; expected_rw=true ;;
        /upgrade/backup) expected="volume:$backup_volume"; expected_rw=false ;;
        /upgrade/source) expected="$source_type:$target_source_source"; expected_rw=false ;;
      esac
      resolve_mount "$ref" "$destination" || fail "Target mount missing: $destination"
      [ "$resolved_type:$resolved_source" = "$expected" ] || fail "Target mount changed: $destination"
      [ "$resolved_rw" = "$expected_rw" ] || fail "Target mount access mode changed: $destination"
    done
  fi
  if [ "$mode" = managed ]; then
    resolve_mount "$ref" /upgrade/cpa/config.yaml || fail 'Target CPA config mount is missing'
    [ "$resolved_type:$resolved_source" = "$cpa_config_type:$target_cpa_config_source" ] || fail 'Target CPA config mount changed'
    [ "$resolved_rw" = false ] || fail 'Target CPA config mount must be read-only'
    resolve_mount "$ref" /upgrade/auths || fail 'Target CPA auth mount is missing'
    [ "$resolved_type:$resolved_source" = "$cpa_auth_type:$target_cpa_auth_source" ] || fail 'Target CPA auth mount changed'
    [ "$resolved_rw" = false ] || fail 'Target CPA auth mount must be read-only'
  fi
  [ "$(env_value "$ref" CPAMP_UPGRADE_WORKER_SOCKET)" = /run/cpamp-upgrade/worker.sock ] || fail 'Target worker socket env differs'
  [ "$(env_value "$ref" CPAMP_UPGRADE_SOURCE_ROOT)" = /upgrade/source ] || fail 'Target upgrade source env differs'
  [ -z "$(env_value "$ref" CPAMP_LEGACY_ROOT)" ] || fail 'Target must not set CPAMP_LEGACY_ROOT'
  env_assert_absent_or_empty 'Target CPAMP_LEGACY_ROOT' "$ref" CPAMP_LEGACY_ROOT 'Target must not set CPAMP_LEGACY_ROOT'
  [ "$(env_value "$ref" CPAMP_PUBLIC_ORIGIN)" = "$public_origin" ] || fail 'Target CPAMP_PUBLIC_ORIGIN env differs from recorded public-origin'
  [ "$(env_value "$ref" CPAMP_UPGRADE_CPA_VERSION)" = "$cpa_version" ] || fail 'Target CPAMP_UPGRADE_CPA_VERSION env differs'
  env_scalar_value 'Target CPAMP_BACKFILL_READER_SOCKET' "$ref" CPAMP_BACKFILL_READER_SOCKET
  if [ "$history_mode" = deferred ]; then
    [ "$resolved_env_defined" = 1 ] && [ "$resolved_env_value" = /run/cpamp-backfill/reader.sock ] ||
      fail 'Target CPAMP_BACKFILL_READER_SOCKET env differs'
  else
    [ "$resolved_env_defined" = 0 ] || [ -z "$resolved_env_value" ] ||
      fail 'Full-mode target must not set CPAMP_BACKFILL_READER_SOCKET'
  fi
  if [ "$mode" = managed ]; then
    [ "$(env_value "$ref" CPAMP_UPGRADE_CPA_ROOT)" = /upgrade/cpa ] || fail 'Target CPAMP_UPGRADE_CPA_ROOT env differs'
    [ "$(env_value "$ref" CPAMP_UPGRADE_CPA_AUTH_ROOT)" = /upgrade/auths ] || fail 'Target CPAMP_UPGRADE_CPA_AUTH_ROOT env differs'
  else
    [ -z "$(env_value "$ref" CPAMP_UPGRADE_CPA_ROOT)" ] && [ -z "$(env_value "$ref" CPAMP_UPGRADE_CPA_AUTH_ROOT)" ] || fail 'External target must not set managed CPA roots'
  fi
  target_env_data_dir="$(env_value "$ref" USAGE_DATA_DIR)"
  [ -z "$target_env_data_dir" ] || [ "$target_env_data_dir" = /data ] || fail 'Target USAGE_DATA_DIR env was modified'
  target_db_path="$(env_value "$ref" USAGE_DB_PATH)"
  [ -z "$target_db_path" ] || [ "$target_db_path" = /data/usage.sqlite ] || fail 'Target USAGE_DB_PATH env was modified'
  target_key_path="$(env_value "$ref" CPAMP_DATA_KEY_PATH)"
  [ -z "$target_key_path" ] || [ "$target_key_path" = /data/data.key ] || fail 'Target CPAMP_DATA_KEY_PATH env was modified'
  local target_legacy_key_path
  target_legacy_key_path="$(env_value "$ref" CPA_MANAGER_DATA_KEY_PATH)"
  [ -z "$target_legacy_key_path" ] || [ "$target_legacy_key_path" = /data/data.key ] || fail 'Target CPA_MANAGER_DATA_KEY_PATH env was modified'
  target_runtime_dir="$(env_value "$ref" CPAMP_RUNTIME_DATA_DIR)"
  if [ "$target_topology" = single-bind-data ]; then
    [ -z "$target_runtime_dir" ] || fail 'Single-bind-data target CPAMP_RUNTIME_DATA_DIR env must not be overridden'
    [ "$(env_value "$ref" CPAMP_STORAGE_ID)" = "$target_storage_id" ] || fail 'Target CPAMP_STORAGE_ID env differs from recorded storage identity'
  else
    [ -z "$target_runtime_dir" ] || [ "$target_runtime_dir" = /runtime ] || fail 'Target CPAMP_RUNTIME_DATA_DIR env was modified'
  fi
  [ -z "$(env_value "$ref" CPAMP_CONFIG)" ] || fail 'Target CPAMP_CONFIG env was modified'
  [ -z "$(env_value "$ref" CPA_MANAGER_CONFIG)" ] || fail 'Target CPA_MANAGER_CONFIG env was modified'
  local target_cpa_upstream
  target_cpa_upstream="$(env_value "$ref" CPA_UPSTREAM_URL)"
  [ -z "$target_cpa_upstream" ] || [ "$target_cpa_upstream" = http://127.0.0.1:8317 ] || fail 'Target CPA_UPSTREAM_URL env was modified'
  [ -z "$(env_value "$ref" HTTP_ADDR)" ] && [ -z "$(env_value "$ref" PANEL_PATH)" ] &&
    [ -z "$(env_value "$ref" CPA_MANAGEMENT_KEY_FILE)" ] || fail 'Target runtime listener or CPA override env was modified'
  env_assert_absent_or_empty 'Target CPA_MANAGEMENT_KEY' "$ref" CPA_MANAGEMENT_KEY 'Target runtime listener or CPA override env was modified'
  env_scalar_value 'Target TZ' "$ref" TZ
  if [ -n "$manager_tz" ]; then
    [ "$resolved_env_defined" = 1 ] && [ "$resolved_env_value" = "$manager_tz" ] || fail 'Target TZ env differs from recorded timezone'
  else
    [ "$resolved_env_defined" = 0 ] || fail 'Target unexpectedly defines TZ'
  fi
  if [ -n "$inherited_env_names" ]; then
    local inherited_name expected_inherited_val
    IFS=, read -r -a target_inherited_list <<< "$inherited_env_names"
    for inherited_name in "${target_inherited_list[@]}"; do
      env_scalar_value "--inherit-env $inherited_name" "$manager_id" "$inherited_name"
      [ "$resolved_env_defined" = 1 ] || fail "Original Manager no longer defines inherited env: $inherited_name"
      expected_inherited_val="$resolved_env_value"
      env_scalar_value "Target $inherited_name" "$ref" "$inherited_name"
      [ "$resolved_env_defined" = 1 ] || fail "Target container missing inherited env: $inherited_name"
      [ "$resolved_env_value" = "$expected_inherited_val" ] || fail "Target inherited env differs from original Manager: $inherited_name"
    done
  fi
  verify_container_port_bindings "$ref" exact Target
  target_id="$actual_id"
}
verify_container_port_bindings() {
  local ref="$1" match_mode="$2" label_prefix="$3"
  local raw_target_ports tp_line tp_rest tp_proto tp_ip tp_port tp_canon tp_tuple
  local expected_binding_set=',' seen_actual_set=',' expected_binding_count=0 actual_binding_count=0 expected_ip
  IFS=, read -r -a expected_ip_list <<< "${host_ips:-*}"
  for expected_ip in "${expected_ip_list[@]}"; do
    tp_tuple="18317/tcp=${expected_ip:-*}:$host_port"
    [[ "$expected_binding_set" != *",$tp_tuple,"* ]] || continue
    expected_binding_set="${expected_binding_set}${tp_tuple},"
    expected_binding_count=$((expected_binding_count + 1))
  done
  raw_target_ports="$(inspect "$ref" '{{range $p,$bindings := .HostConfig.PortBindings}}{{range $bindings}}{{printf "%s\t%s\t%s\n" $p .HostIp .HostPort}}{{end}}{{end}}')"
  while IFS= read -r tp_line; do
    [ -n "$tp_line" ] || continue
    tp_proto="${tp_line%%$'\t'*}"
    tp_rest="${tp_line#*$'\t'}"
    tp_ip="${tp_rest%%$'\t'*}"
    tp_port="${tp_rest#*$'\t'}"
    tp_ip="${tp_ip#[}"; tp_ip="${tp_ip%]}"
    case "$tp_ip" in
      '') tp_canon='*' ;;
      0.0.0.0|'::') tp_canon="$tp_ip" ;;
      *) tp_canon="$(canon_concrete_ip "$tp_ip")" || fail "$label_prefix container has invalid published IP binding" ;;
    esac
    tp_tuple="${tp_proto}=${tp_canon}:${tp_port}"
    [[ "$seen_actual_set" != *",$tp_tuple,"* ]] || fail "Duplicate $label_prefix published port binding"
    if [ "$match_mode" = wildcard_or_exact ] && [ "${host_ips:-*}" = '*' ]; then
      [ "$tp_proto" = 18317/tcp ] && [ "$tp_port" = "$host_port" ] || fail "$label_prefix published port binding differs from recorded endpoint"
      case "$tp_canon" in
        '*'|0.0.0.0|'::') ;;
        *) fail "$label_prefix published IP binding differs from wildcard endpoint" ;;
      esac
    else
      [[ "$expected_binding_set" == *",$tp_tuple,"* ]] || fail "$label_prefix published port binding differs from recorded endpoint"
    fi
    seen_actual_set="${seen_actual_set}${tp_tuple},"
    actual_binding_count=$((actual_binding_count + 1))
  done <<< "$raw_target_ports"
  if [ "$match_mode" = wildcard_or_exact ] && [ "${host_ips:-*}" = '*' ]; then
    [ "$actual_binding_count" -ge 1 ] || fail "$label_prefix container missing published 18317/tcp port binding"
  else
    [ "$actual_binding_count" -eq "$expected_binding_count" ] || fail "$label_prefix published port binding differs from recorded endpoint"
  fi
}
ensure_networks() {
  local network connected
  [ -n "$target_id" ] || fail 'Missing recorded target container identity'
  IFS=, read -r -a attach_networks <<< "$networks"
  if [ -n "$extra_network" ] && [[ ",$networks," != *",$extra_network,"* ]]; then
    attach_networks+=("$extra_network")
  fi
  for network in "${attach_networks[@]}"; do
    connected="$(inspect "$target_id" "{{with index .NetworkSettings.Networks \"$network\"}}yes{{end}}")"
    [ "$connected" = yes ] || docker network connect "$network" "$target_id"
  done
}
dotenv_quote() {
  local label="$1" raw="$2" out='' ch i len
  scalar "$label" "$raw"
  len=${#raw}
  for ((i=0; i<len; i++)); do
    ch="${raw:i:1}"
    case "$ch" in
      '\'|'"'|'$') out+="\\$ch" ;;
      *) out+="$ch" ;;
    esac
  done
  printf '"%s"' "$out"
}
dotenv_quote_allow_empty() {
  local label="$1" raw="$2"
  if [ -z "$raw" ]; then
    printf '""'
    return 0
  fi
  dotenv_quote "$label" "$raw"
}
yaml_single_quote() {
  local label="$1" raw="$2" out='' ch i len
  if [ -n "$raw" ]; then
    scalar "$label" "$raw"
  fi
  len=${#raw}
  for ((i=0; i<len; i++)); do
    ch="${raw:i:1}"
    case "$ch" in
      "'") out+="''" ;;
      '$') out+='$$' ;;
      *) out+="$ch" ;;
    esac
  done
  printf "'%s'" "$out"
}
resolve_non_symlink_file_path() {
  local label="$1" raw_path="$2" abs_path='' parent='' base='' canon_parent=''
  scalar "$label" "$raw_path"
  [[ "$raw_path" != */ ]] || fail "$label must not end with '/': $raw_path"
  [ ! -L "$raw_path" ] || fail "$label must not be a symlink: $raw_path"
  case "$raw_path" in
    /*) abs_path="$raw_path" ;;
    *) abs_path="$(pwd -P)/$raw_path" ;;
  esac
  [[ "$abs_path" != *//* ]] && [[ "$abs_path" != */. ]] && [[ "$abs_path" != */.. ]] &&
    [[ "$abs_path" != */./* ]] && [[ "$abs_path" != */../* ]] ||
    fail "$label must not contain dot segments or //: $raw_path"
  base="${abs_path##*/}"
  [ -n "$base" ] && [ "$base" != '.' ] && [ "$base" != '..' ] || fail "Invalid $label filename: $raw_path"
  parent="${abs_path%/*}"
  parent="${parent:-/}"
  [ -d "$parent" ] || fail "Parent directory for $label does not exist: $parent"
  [ ! -L "$parent" ] || [ "$parent" = /tmp ] || [ "$parent" = /var ] ||
    fail "$label parent directory must not be a symlink: $parent"
  canon_parent="$(cd -- "$parent" 2>/dev/null && pwd -P)" || fail "Unable to resolve parent directory for $label: $parent"
  local resolved="${canon_parent%/}/$base"
  [ ! -L "$resolved" ] || fail "$label must not be a symlink: $resolved"
  printf '%s\n' "$resolved"
}
validate_handoff_env_file_path() {
  local raw_path="$1" allow_existing_managed="${2:-0}" resolved override_file canon_state_dir first_line=''
  resolved="$(resolve_non_symlink_file_path 'Compose env file path' "$raw_path")" || exit 1
  [ ! -d "$resolved" ] || fail "Compose env file path cannot be a directory: $resolved"
  canon_state_dir="$(canonical_path "$state_dir")" || exit 1
  override_file="$(resolve_non_symlink_file_path 'Compose override path' "$(compose_override_path_for_env)")" || exit 1
  if paths_overlap "$resolved" "$canon_state_dir" && [ "$resolved" != "$canon_state_dir/compose.bind.env" ]; then
    fail "Compose env file inside --state-dir may only be $canon_state_dir/compose.bind.env (refusing $resolved)"
  fi
  case "$resolved" in
    "$override_file"|"$handoff_compose_file"|"$(resolve_non_symlink_file_path 'Compose baseline path' "$(compose_baseline_path_for_state)")"|*/manifest|*/.lock|*/.lock/*|*.json|*.key|*.pem|*.crt|*.yml|*.yaml|*.sqlite|*.sqlite-wal|*.sqlite-shm|*/.cpamp-storage-id)
      fail "Compose env file cannot overwrite reserved state, config, or credential file path: $resolved" ;;
  esac
  ! paths_overlap_or_nested "$resolved" "$target_data_dir" ||
    fail "Compose env file cannot reside inside target data directory: $resolved"
  if [ "$source_type" = bind ] && [ -n "$source_source" ]; then
    ! bind_overlaps_state_dir "$resolved" "$source_source" ||
      fail "Compose env file cannot overlap original source mount: $resolved"
  fi
  if [ "$mode" = managed ]; then
    if [ "$cpa_config_type" = bind ] && [ -n "$cpa_config_source" ]; then
      ! bind_overlaps_state_dir "$resolved" "$cpa_config_source" ||
        fail "Compose env file cannot overlap CPA config mount: $resolved"
    fi
    if [ "$cpa_auth_type" = bind ] && [ -n "$cpa_auth_source" ]; then
      ! bind_overlaps_state_dir "$resolved" "$cpa_auth_source" ||
        fail "Compose env file cannot overlap CPA auth mount: $resolved"
    fi
  fi
  if [ -e "$resolved" ]; then
    [ -f "$resolved" ] || fail "Compose env file path is not a regular file: $resolved"
    IFS= read -r first_line < "$resolved" || true
    if [ "$first_line" != "# Managed by CPAMP ($operation)" ] && [ "$first_line" != "# Managed by CPA Manager Plus ($operation)" ]; then
      if [ "$allow_existing_managed" != 1 ] || { [[ "$first_line" != '# Managed by CPAMP ('* ]] && [[ "$first_line" != '# Managed by CPA Manager Plus ('* ]]; }; then
        fail "Refusing to overwrite existing file at --handoff-env-file: $resolved (use a new path or resume existing handoff)"
      fi
    fi
  fi
}
paths_overlap_or_nested() {
  local left="$1" right="$2" canon_l canon_r
  canon_l="$(canonical_path "$left")" || exit 1
  canon_r="$(canonical_path "$right")" || exit 1
  paths_overlap "$canon_l" "$canon_r"
}
compose_baseline_path_for_state() {
  printf '%s/compose.baseline.bind.yml\n' "$state_dir"
}
emit_canonical_bind_compose_template() {
  cat <<'CPAMP_BASELINE_COMPOSE_EOF'
# Opt-in single-directory host bind mount Compose configuration.
# Prepare the host directory first with:
#   bash bin/cpamp-docker-storage.sh prepare --data-dir /path/to/cpamp-data --create
# Then start with:
#   CPAMP_DATA_DIR=/path/to/cpamp-data docker compose -f docker-compose.bind.yml up -d
services:
  cpamp:
    build:
      context: .
      dockerfile: Dockerfile
      # Switch the default target to slim when runtime CPA acquisition lands.
      target: full
      # The image fails closed unless VERSION and a 40-hex SOURCE_COMMIT are
      # supplied. Local builds must export SOURCE_COMMIT="$(git rev-parse HEAD)".
      args:
        VERSION: '${VERSION:-dev}'
        SOURCE_COMMIT: '${SOURCE_COMMIT:-}'
        BUILD_DATE: '${BUILD_DATE:-}'
    image: '${CPAMP_IMAGE:-seakee/cpamp:latest}'
    restart: unless-stopped
    stop_grace_period: 150s
    ports:
      - '${CPAMP_PUBLIC_PORT:-18317}:18317'
    environment:
      # Explicit externally reachable origin used for real public-entry verification.
      CPAMP_PUBLIC_ORIGIN: '${CPAMP_PUBLIC_ORIGIN:-}'
      CPAMP_DRAIN_TIMEOUT: '${CPAMP_DRAIN_TIMEOUT:-90s}'
      # Optional storage identity pinned against /data/.cpamp-storage-id.
      CPAMP_STORAGE_ID: '${CPAMP_STORAGE_ID:-}'
      USAGE_COLLECTOR_MODE: 'auto'
      USAGE_RESP_QUEUE: 'usage'
      USAGE_RESP_POP_SIDE: 'right'
      USAGE_BATCH_SIZE: '100'
      USAGE_POLL_INTERVAL_MS: '500'
      USAGE_QUERY_LIMIT: '50000'
      USAGE_CORS_ORIGINS: '*'
    volumes:
      - type: bind
        source: '${CPAMP_DATA_DIR:?Set CPAMP_DATA_DIR to a prepared host data directory}'
        target: /data
        bind:
          create_host_path: false
    healthcheck:
      test: ['CMD', 'wget', '-qO-', 'http://127.0.0.1:18317/health']
      interval: 10s
      timeout: 3s
      retries: 3
CPAMP_BASELINE_COMPOSE_EOF
}
verify_existing_canonical_bind_compose_file() {
  local label="$1" target_file="$2"
  [ ! -L "$target_file" ] || fail "$label must not be a symlink: $target_file"
  [ -f "$target_file" ] || fail "$label is not a regular file: $target_file"
  emit_canonical_bind_compose_template | cmp -s - "$target_file" ||
    fail "Refusing to reuse or overwrite modified or unmanaged $label: $target_file"
}
publish_file_no_replace() {
  local src_file="$1" dst_file="$2"
  if command -v link >/dev/null 2>&1; then
    link "$src_file" "$dst_file" 2>/dev/null
    return $?
  fi
  if ln -T "$src_file" "$dst_file" 2>/dev/null; then
    return 0
  fi
  return 1
}
ensure_canonical_bind_compose_file() {
  local label="$1" raw_path="$2" dest_file tmp_dest ln_rc=0
  dest_file="$(resolve_non_symlink_file_path "$label" "$raw_path")" || exit 1
  [ ! -d "$dest_file" ] || fail "$label cannot be a directory: $dest_file"
  if [ -L "$dest_file" ]; then
    fail "$label must not be a symlink: $dest_file"
  fi
  if [ -e "$dest_file" ]; then
    verify_existing_canonical_bind_compose_file "$label" "$dest_file"
    return 0
  fi
  tmp_dest="$(umask 077 && mktemp "${dest_file}.tmp.XXXXXX")" ||
    fail "Failed to allocate staging file for $label: $dest_file"
  if ! emit_canonical_bind_compose_template > "$tmp_dest"; then
    rm -f "$tmp_dest"
    fail "Failed to stage $label: $tmp_dest"
  fi
  publish_file_no_replace "$tmp_dest" "$dest_file" || ln_rc=$?
  if [ "$ln_rc" -ne 0 ]; then
    rm -f "$tmp_dest"
    if [ -e "$dest_file" ] || [ -L "$dest_file" ]; then
      verify_existing_canonical_bind_compose_file "$label" "$dest_file"
      return 0
    fi
    fail "Failed to publish $label without replacement: $dest_file"
  fi
  rm -f "$tmp_dest"
  verify_existing_canonical_bind_compose_file "$label" "$dest_file"
}
validate_handoff_compose_file_path() {
  local resolved="$1" canon_state_dir override_file baseline_file
  [ ! -L "$resolved" ] || fail "Compose bind file must not be a symlink: $resolved"
  [ ! -d "$resolved" ] || fail "Compose bind file path cannot be a directory: $resolved"
  canon_state_dir="$(canonical_path "$state_dir")" || exit 1
  override_file="$(resolve_non_symlink_file_path 'Compose override path' "$(compose_override_path_for_env)")" || exit 1
  baseline_file="$(resolve_non_symlink_file_path 'Compose baseline path' "$(compose_baseline_path_for_state)")" || exit 1
  case "$resolved" in
    "$baseline_file"|"$override_file"|"$handoff_env_file"|"$canon_state_dir/manifest"|"$canon_state_dir/compose.bind.env"|*/manifest|*/.lock|*/.lock/*|*/.cpamp-storage-id)
      fail "Compose file path collides with a reserved upgrade state file: $resolved" ;;
  esac
  if paths_overlap "$resolved" "$canon_state_dir" && [ "$resolved" != "$canon_state_dir/docker-compose.bind.yml" ]; then
    fail "Compose file inside --state-dir may only be $canon_state_dir/docker-compose.bind.yml (refusing $resolved)"
  fi
}
strip_compose_service_build_block() {
  awk '
    BEGIN {
      in_services = 0; services_child_indent = -1
      in_cpa = 0; svc_indent = -1; prop_indent = -1
      in_build = 0; build_indent = -1
    }
    function strip_key_quotes(k,   n) {
      sub(/^[ \t]+/, "", k); sub(/[ \t]+$/, "", k)
      n = length(k)
      if (n >= 2 && ((substr(k, 1, 1) == "\047" && substr(k, n, 1) == "\047") || (substr(k, 1, 1) == "\"" && substr(k, n, 1) == "\""))) {
        return substr(k, 2, n - 2)
      }
      return k
    }
    /^[ \t]*(#.*)?$/ {
      if (in_build) next
      print
      next
    }
    {
      match($0, /^[ \t]*/)
      indent = RLENGTH
      rest = substr($0, indent + 1)

      if (in_build && indent <= build_indent) {
        in_build = 0; build_indent = -1
      }
      if (in_cpa && indent <= svc_indent) {
        in_cpa = 0; svc_indent = -1; prop_indent = -1
      }
      if (in_services && indent == 0) {
        in_services = 0; services_child_indent = -1
      }
      if (in_build) next

      colon = index(rest, ":")
      key = colon > 0 ? strip_key_quotes(substr(rest, 1, colon - 1)) : ""
      after_colon = colon > 0 ? substr(rest, colon + 1) : ""

      if (indent == 0) {
        if (colon > 0 && key == "services" && after_colon ~ /^[ \t]*(#.*)?$/) {
          in_services = 1; services_child_indent = -1
        }
        print
        next
      }
      if (in_services && !in_cpa) {
        if (services_child_indent < 0 || indent < services_child_indent) {
          services_child_indent = indent
        }
        if (indent == services_child_indent && colon > 0 && key == "cpamp" && after_colon ~ /^[ \t]*(#.*)?$/) {
          in_cpa = 1; svc_indent = indent; prop_indent = -1
        }
        print
        next
      }
      if (in_cpa && indent > svc_indent) {
        if (prop_indent < 0 || indent < prop_indent) {
          prop_indent = indent
        }
        if (indent == prop_indent && colon > 0 && key == "build" && (after_colon == "" || after_colon ~ /^[ \t]/)) {
          in_build = 1; build_indent = indent
          next
        }
      }
      print
    }
  '
}
build_handoff_compose_cmd() {
  local override_file="${1:-$(compose_override_path_for_env)}"
  compose_cmd=(docker compose -f "$handoff_compose_file")
  [ ! -L "$override_file" ] || fail "Compose override file must not be a symlink: $override_file"
  if [ -n "${1:-}" ]; then
    [ -f "$override_file" ] || fail "Missing Compose override file: $override_file"
    compose_cmd+=(-f "$override_file")
  elif [ -f "$override_file" ]; then
    compose_cmd+=(-f "$override_file")
  fi
  compose_cmd+=(--project-name "$handoff_project" --env-file "$handoff_env_file")
}
collect_compose_env_unsets() {
  compose_unset_args=()
  local env_name
  while IFS= read -r env_name; do
    case "$env_name" in
      COMPOSE_*|CPAMP_*|CPA_*|USAGE_*|TZ|PORT|HOST|HTTP_ADDR|PANEL_PATH|VERSION|SOURCE_COMMIT|BUILD_DATE)
        compose_unset_args+=(-u "$env_name") ;;
    esac
  done < <(compgen -e)
  if [ -n "${inherited_env_names:-}" ]; then
    local inh_list inh_item
    IFS=, read -r -a inh_list <<< "$inherited_env_names"
    for inh_item in "${inh_list[@]}"; do
      [ -z "$inh_item" ] || compose_unset_args+=(-u "$inh_item")
    done
  fi
}
run_handoff_compose() {
  collect_compose_env_unsets
  env ${compose_unset_args[@]+"${compose_unset_args[@]}"} "$@"
}
run_handoff_compose_with_inherited_env() {
  collect_compose_env_unsets
  local kv_args=()
  if [ -n "${inherited_env_names:-}" ]; then
    local inh_list inh_item
    IFS=, read -r -a inh_list <<< "$inherited_env_names"
    for inh_item in "${inh_list[@]}"; do
      [ -n "$inh_item" ] || continue
      valid_inherited_env_name "$inh_item" || fail "Invalid inherited env name in manifest: $inh_item"
      env_scalar_value "--inherit-env $inh_item" "$manager_id" "$inh_item"
      [ "$resolved_env_defined" = 1 ] || fail "Original Manager no longer defines --inherit-env variable: $inh_item"
      kv_args+=("${inh_item}=${resolved_env_value}")
    done
  fi
  if [ "${#kv_args[@]}" -gt 0 ]; then
    env ${compose_unset_args[@]+"${compose_unset_args[@]}"} "${kv_args[@]}" "$@"
  else
    env ${compose_unset_args[@]+"${compose_unset_args[@]}"} "$@"
  fi
}
write_handoff_override_content() {
  local dest_file="$1" h_ip h_ip_list h_env h_env_list h_seen=',' h_net h_net_list
  [ ! -e "$dest_file" ] && [ ! -L "$dest_file" ] || fail "Unexpected staging Compose override file: $dest_file"
  (
    set -C
    umask 077
    {
      printf 'services:\n  cpamp:\n'
      printf '    labels:\n'
      printf "      dev.cpamp.upgrade.operation: %s\n" "$(yaml_single_quote operation "$operation")"
      printf '    extra_hosts:\n'
      printf "      - 'host.docker.internal:host-gateway'\n"
      if [ "${host_ips:-*}" != '*' ]; then
        printf '    ports: !override\n'
        IFS=, read -r -a h_ip_list <<< "$host_ips"
        for h_ip in "${h_ip_list[@]}"; do
          [[ "$h_ip" != *:* ]] || h_ip="[$h_ip]"
          printf "      - '%s:%s:18317'\n" "$h_ip" "$host_port"
        done
      fi
      if [ -n "$manager_tz" ] || [ -n "$inherited_env_names" ] || [ "${handoff_backfill_active:-0}" = 1 ]; then
        printf '    environment:\n'
        if [ -n "$manager_tz" ]; then
          printf '      TZ: %s\n' "$(yaml_single_quote TZ "$manager_tz")"
        fi
        if [ -n "$inherited_env_names" ]; then
          IFS=, read -r -a h_env_list <<< "$inherited_env_names"
          for h_env in "${h_env_list[@]}"; do
            printf "      %s: '\${%s}'\n" "$h_env" "$h_env"
          done
        fi
        if [ "${handoff_backfill_active:-0}" = 1 ]; then
          printf "      CPAMP_BACKFILL_READER_SOCKET: '/run/cpamp-backfill/reader.sock'\n"
        fi
      fi
      if [ "${handoff_backfill_active:-0}" = 1 ]; then
        printf '    volumes:\n'
        printf '      - type: %s\n' "$source_type"
        printf '        source: %s\n' "$(yaml_single_quote source_source "$source_source")"
        printf '        target: /upgrade/source\n'
        printf '        read_only: true\n'
        if [ "$source_type" = bind ]; then
          printf '        bind:\n'
          printf '          create_host_path: false\n'
        fi
      fi
      if [ "$networks" = bridge ] && [ -z "$extra_network" ]; then
        printf '    network_mode: bridge\n'
      else
        printf '    networks: !override\n'
        IFS=, read -r -a h_net_list <<< "$networks"
        for h_net in "${h_net_list[@]}"; do
          [ -n "$h_net" ] || continue
          [[ "$h_seen" != *",$h_net,"* ]] || continue
          h_seen="${h_seen}${h_net},"
          printf '      - %s\n' "$h_net"
        done
        if [ -n "$extra_network" ] && [[ "$h_seen" != *",$extra_network,"* ]]; then
          printf '      - %s\n' "$extra_network"
        fi
        printf 'networks:\n'
        h_seen=','
        for h_net in "${h_net_list[@]}"; do
          [ -n "$h_net" ] || continue
          [[ "$h_seen" != *",$h_net,"* ]] || continue
          h_seen="${h_seen}${h_net},"
          printf '  %s:\n    external: true\n' "$h_net"
        done
        if [ -n "$extra_network" ] && [[ "$h_seen" != *",$extra_network,"* ]]; then
          printf '  %s:\n    external: true\n' "$extra_network"
        fi
      fi
      if [ "${handoff_backfill_active:-0}" = 1 ] && [ "$source_type" = volume ]; then
        printf 'volumes:\n  %s:\n    external: true\n' "$(yaml_single_quote source_source "$source_source")"
      fi
    } > "$dest_file"
  )
  chmod 600 "$dest_file"
}
write_handoff_env_and_override() {
  local allow_existing_managed="${1:-0}"
  local tmp_env="${handoff_env_file}.$$.new" override_file tmp_override
  validate_handoff_env_file_path "$handoff_env_file" "$allow_existing_managed"
  [ ! -e "$tmp_env" ] && [ ! -L "$tmp_env" ] || fail "Unexpected staging env file: $tmp_env"
  (
    set -C
    umask 077
    {
      printf '# Managed by CPAMP (%s)\n' "$operation"
      printf 'CPAMP_DATA_DIR=%s\n' "$(dotenv_quote target_data_dir "$target_data_dir")"
      printf 'CPAMP_STORAGE_ID=%s\n' "$(dotenv_quote target_storage_id "$target_storage_id")"
      printf 'CPAMP_IMAGE=%s\n' "$(dotenv_quote image_id "$image_id")"
      printf 'CPAMP_PUBLIC_PORT=%s\n' "$(dotenv_quote host_port "$host_port")"
      printf 'CPAMP_PUBLIC_ORIGIN=%s\n' "$(dotenv_quote_allow_empty public_origin "$public_origin")"
    } > "$tmp_env"
  )
  chmod 600 "$tmp_env"
  mv "$tmp_env" "$handoff_env_file"
  [ ! -L "$handoff_env_file" ] || fail "Compose env file became a symlink: $handoff_env_file"

  override_file="$(resolve_non_symlink_file_path 'Compose override path' "$(compose_override_path_for_env)")" || exit 1
  tmp_override="${override_file}.$$.new"
  write_handoff_override_content "$tmp_override"
  mv "$tmp_override" "$override_file"
  [ ! -L "$override_file" ] || fail "Compose override file became a symlink: $override_file"
  local baseline_dest
  baseline_dest="$(resolve_non_symlink_file_path 'Compose baseline path' "$(compose_baseline_path_for_state)")" || exit 1
  [ "$handoff_compose_file" != "$baseline_dest" ] ||
    fail "Compose file path collides with reserved baseline file: $baseline_dest"
  ensure_canonical_bind_compose_file 'Compose baseline file' "$baseline_dest"
  if [ "${materialize_standalone_compose_file:-0}" = 1 ]; then
    ensure_canonical_bind_compose_file 'Standalone default Compose file' "$handoff_compose_file"
  fi
}
validate_handoff_compose_project_and_config() {
  local override_file="${1:-$(compose_override_path_for_env)}" existing_project_ids cid full_cid cid_op cid_svc rendered_cfg expected_nets_csv='' awk_err=''
  existing_project_ids="$(docker ps -aq --filter "label=com.docker.compose.project=$handoff_project")" ||
    fail 'Failed to query existing Docker Compose project containers'
  while IFS= read -r cid; do
    [ -n "$cid" ] || continue
    full_cid="$(inspect "$cid" '{{.Id}}')" || fail "Failed to inspect Compose project container $cid"
    cid_op="$(label "$full_cid" dev.cpamp.upgrade.operation)"
    cid_svc="$(label "$full_cid" com.docker.compose.service)"
    if [ "$cid_op" != "$operation" ] || [ "$cid_svc" != cpamp ]; then
      fail "Compose project $handoff_project already contains foreign container $full_cid; pass a dedicated --compose-project"
    fi
    if [ -n "$handoff_container_id" ] && [ "$full_cid" != "$handoff_container_id" ]; then
      fail "Compose project $handoff_project has unexpected extra container $full_cid"
    fi
  done <<< "$existing_project_ids"

  if [ "$networks" != bridge ] || [ -n "$extra_network" ]; then
    local net_seen=',' n_item
    IFS=, read -r -a n_arr <<< "$networks"
    for n_item in "${n_arr[@]}"; do
      [ -n "$n_item" ] || continue
      [[ "$net_seen" != *",$n_item,"* ]] || continue
      net_seen="${net_seen}${n_item},"
    done
    if [ -n "$extra_network" ] && [[ "$net_seen" != *",$extra_network,"* ]]; then
      net_seen="${net_seen}${extra_network},"
    fi
    expected_nets_csv="${net_seen#,}"
    expected_nets_csv="${expected_nets_csv%,}"
  fi

  rendered_cfg="$(run_handoff_compose_with_inherited_env "${compose_cmd[@]}" config)" ||
    fail 'Docker Compose configuration check failed'

  if ! awk_err="$(
    WANT_IMAGE="$image_id" \
    WANT_OP="$operation" \
    WANT_DATA="$target_data_dir" \
    WANT_SID="$target_storage_id" \
    WANT_PORT="$host_port" \
    WANT_IPS="${host_ips:-*}" \
    WANT_ORIGIN="$public_origin" \
    WANT_TZ="$manager_tz" \
    WANT_BRIDGE="$([ "$networks" = bridge ] && [ -z "$extra_network" ] && printf 1 || printf 0)" \
    WANT_NETS="$expected_nets_csv" \
    WANT_INH="${inherited_env_names:-}" \
    WANT_BF_ACTIVE="${handoff_backfill_active:-0}" \
    WANT_BF_SRC_TYPE="$source_type" \
    WANT_BF_SRC="$source_source" \
    WANT_BF_SOCK="/run/cpamp-backfill/reader.sock" \
    awk '
    BEGIN {
      want_image = ENVIRON["WANT_IMAGE"]
      want_op = ENVIRON["WANT_OP"]
      want_data = ENVIRON["WANT_DATA"]
      want_sid = ENVIRON["WANT_SID"]
      want_port = ENVIRON["WANT_PORT"]
      want_ips = ENVIRON["WANT_IPS"]
      want_origin = ENVIRON["WANT_ORIGIN"]
      want_tz = ENVIRON["WANT_TZ"]
      want_bridge = ENVIRON["WANT_BRIDGE"]
      want_nets = ENVIRON["WANT_NETS"]
      want_inh = ENVIRON["WANT_INH"]
      want_bf_active = ENVIRON["WANT_BF_ACTIVE"]
      want_bf_src_type = ENVIRON["WANT_BF_SRC_TYPE"]
      want_bf_src = ENVIRON["WANT_BF_SRC"]
      want_bf_sock = ENVIRON["WANT_BF_SOCK"]
    }
    function trim(s) { sub(/^[[:space:]]+/, "", s); sub(/[[:space:]]+$/, "", s); return s }
    function unquote_yaml(s,   n, out, i, ch, nxt) {
      s = trim(s)
      n = length(s)
      if (n >= 2 && substr(s, 1, 1) == "\047" && substr(s, n, 1) == "\047") {
        s = substr(s, 2, n - 2)
        gsub(/\047\047/, "\047", s)
      } else if (n >= 2 && substr(s, 1, 1) == "\"" && substr(s, n, 1) == "\"") {
        s = substr(s, 2, n - 2)
        out = ""
        for (i = 1; i <= length(s); i++) {
          ch = substr(s, i, 1)
          if (ch == "\\" && i < length(s)) {
            nxt = substr(s, i + 1, 1)
            if (nxt == "\\" || nxt == "\"") { out = out nxt; i++; continue }
          }
          out = out ch
        }
        s = out
      } else if (s == "null" || s == "~") {
        s = ""
      }
      gsub(/\$\$/, "$", s)
      return s
    }
    function flush_vol() {
      if (!in_vol_item) return
      vol_count++
      if (want_bf_active == "1") {
        if (v_target == "/data") {
          if (seen_data_vol) { if (err == "") err = "Duplicate Compose /data bind mount" }
          else seen_data_vol = 1
          if (v_type != "bind") { if (err == "") err = "Compose /data volume must be type=bind (got " v_type ")" }
          else if (v_source != want_data) { if (err == "") err = "Compose /data bind source (" v_source ") differs from target_data_dir (" want_data ")" }
          else if (tolower(v_ro) == "true") { if (err == "") err = "Compose /data bind mount must not be read-only" }
          else if (tolower(v_chp) == "true") { if (err == "") err = "Compose /data bind mount must set create_host_path: false" }
        } else if (v_target == "/upgrade/source") {
          if (seen_bf_vol) { if (err == "") err = "Duplicate Compose /upgrade/source mount" }
          else seen_bf_vol = 1
          if (v_type != want_bf_src_type) { if (err == "") err = "Compose /upgrade/source mount type (" v_type ") differs from " want_bf_src_type }
          else if (v_source != want_bf_src) { if (err == "") err = "Compose /upgrade/source mount source (" v_source ") differs from " want_bf_src }
          else if (tolower(v_ro) != "true") { if (err == "") err = "Compose /upgrade/source mount must be read-only" }
          else if (v_type == "bind" && v_chp != "" && tolower(v_chp) != "false") { if (err == "") err = "Compose /upgrade/source bind mount must set create_host_path: false" }
        } else {
          if (err == "") err = "Compose volume #" vol_count " has unexpected target " v_target
        }
      } else {
        if (v_type != "bind") { if (err == "") err = "Compose volume #" vol_count " must be type=bind (got " v_type ")" }
        else if (v_target != "/data") { if (err == "") err = "Compose volume #" vol_count " must target /data (got " v_target ")" }
        else if (v_source != want_data) { if (err == "") err = "Compose /data bind source (" v_source ") differs from target_data_dir (" want_data ")" }
        else if (tolower(v_ro) == "true") { if (err == "") err = "Compose /data bind mount must not be read-only" }
        else if (tolower(v_chp) == "true") { if (err == "") err = "Compose /data bind mount must set create_host_path: false" }
      }
      in_vol_item = 0; v_type = ""; v_source = ""; v_target = ""; v_ro = ""; v_chp = ""
    }
    function flush_port() {
      if (!in_port_item) return
      port_count++
      if (p_target != "18317") { if (err == "") err = "Compose port #" port_count " must target 18317 (got " p_target ")" }
      else if (p_pub != want_port) { if (err == "") err = "Compose port #" port_count " published port (" p_pub ") differs from " want_port }
      else if (p_proto != "" && p_proto != "tcp") { if (err == "") err = "Compose port #" port_count " must use tcp protocol" }
      ip_key = (p_ip == "") ? "*" : p_ip
      seen_ips[ip_key] = 1
      in_port_item = 0; p_target = ""; p_pub = ""; p_ip = ""; p_proto = ""
    }
    /^[^[:space:]#]/ {
      flush_vol(); flush_port()
      top = $1; sub(/:$/, "", top)
      svc = ""; sec = ""
      if (top == "volumes") {
        if (want_bf_active != "1" || want_bf_src_type != "volume") {
          err = "Compose configuration must not declare top-level named volumes"; exit 1
        }
        colon_idx = index($0, ":")
        if (colon_idx <= 0 || trim(substr($0, colon_idx + 1)) !~ /^(#.*)?$/) {
          err = "Unexpected inline value for top-level volumes"; exit 1
        }
      }
      next
    }
    top == "volumes" && /^  [^[:space:]#]/ {
      line = substr($0, 3)
      idx = index(line, ":")
      if (idx <= 0) { err = "Malformed top-level volume declaration"; exit 1 }
      vkey = unquote_yaml(substr(line, 1, idx - 1))
      vrest = trim(substr(line, idx + 1))
      top_vol_count++
      if (top_vol_count > 1 || vkey != want_bf_src) {
        err = "Compose configuration may only declare external volume " want_bf_src; exit 1
      }
      top_vol_seen = vkey
      if (vrest != "" && vrest !~ /^#/) {
        err = "Unexpected inline value for top-level volume " vkey; exit 1
      }
      next
    }
    top == "volumes" && /^    [^[:space:]#]/ {
      line = trim($0)
      idx = index(line, ":")
      if (idx <= 0) { err = "Malformed top-level volume attribute"; exit 1 }
      vk = unquote_yaml(substr(line, 1, idx - 1))
      vv = unquote_yaml(substr(line, idx + 1))
      if (vk == "external") top_vol_ext = tolower(vv)
      else if (vk == "name") top_vol_name = vv
      else { err = "Unexpected top-level Compose volume attribute: " vk; exit 1 }
      next
    }
    top == "volumes" && /^    [[:space:]]+[^[:space:]#]/ {
      err = "Unexpected nested structure in top-level Compose volume"; exit 1
    }
    top == "services" && /^  [A-Za-z0-9._-]+:[[:space:]]*$/ {
      flush_vol(); flush_port()
      svc = trim($1); sub(/:$/, "", svc)
      svc_count++
      last_svc = svc
      sec = ""
      next
    }
    top == "services" && svc == "cpamp" && /^    ([A-Za-z0-9._-]+|\047[^\047]+\047|"[^"]+"):/ {
      flush_vol(); flush_port()
      line = substr($0, 5)
      idx = index(line, ":")
      sec = unquote_yaml(substr(line, 1, idx - 1))
      val = unquote_yaml(substr(line, idx + 1))
      if (sec == "image") got_image = val
      else if (sec == "privileged") got_priv = val
      else if (sec == "network_mode") got_netmode = val
      else if (sec ~ /^(entrypoint|command|user|cap_add|cap_drop|security_opt|pid|ipc|devices)$/) { err = "Unexpected Compose service override: " sec; exit 1 }
      else if (sec !~ /^(build|healthcheck|restart|stop_grace_period|volumes|ports|environment|extra_hosts|networks|labels)$/) { err = "Unexpected Compose service field: " sec; exit 1 }
      next
    }
    top == "services" && svc == "cpamp" && sec == "labels" && /^      [^[:space:]]/ {
      line = trim($0)
      if (sub(/^- /, "", line)) {
        idx = index(line, "=")
        if (idx > 0) labels[unquote_yaml(substr(line, 1, idx - 1))] = unquote_yaml(substr(line, idx + 1))
      } else {
        idx = index(line, ":")
        if (idx > 0) labels[unquote_yaml(substr(line, 1, idx - 1))] = unquote_yaml(substr(line, idx + 1))
      }
      next
    }
    top == "services" && svc == "cpamp" && sec == "extra_hosts" && /^      [^[:space:]]/ {
      eh_count++
      line = trim($0)
      if (sub(/^- /, "", line)) {
        v = unquote_yaml(line)
        if (v == "host.docker.internal:host-gateway" || v == "host.docker.internal=host-gateway") has_hgw = 1
      } else {
        idx = index(line, ":")
        if (idx > 0 && unquote_yaml(substr(line, 1, idx - 1)) == "host.docker.internal" && unquote_yaml(substr(line, idx + 1)) == "host-gateway") has_hgw = 1
      }
      next
    }
    top == "services" && svc == "cpamp" && sec == "environment" && /^      [^[:space:]]/ {
      line = trim($0)
      if (sub(/^- /, "", line)) {
        idx = index(line, "=")
        if (idx > 0) { k = unquote_yaml(substr(line, 1, idx - 1)); envs[k] = unquote_yaml(substr(line, idx + 1)); env_has[k] = 1 }
      } else {
        idx = index(line, ":")
        if (idx > 0) { k = unquote_yaml(substr(line, 1, idx - 1)); envs[k] = unquote_yaml(substr(line, idx + 1)); env_has[k] = 1 }
      }
      next
    }
    top == "services" && svc == "cpamp" && sec == "networks" && /^      [^[:space:]]/ {
      line = trim($0)
      if (sub(/^- /, "", line)) {
        n = unquote_yaml(line)
      } else {
        idx = index(line, ":")
        n = (idx > 0) ? unquote_yaml(substr(line, 1, idx - 1)) : ""
      }
      if (n != "" && !(n in seen_nets)) { seen_nets[n] = 1; net_count++ }
      next
    }
    top == "services" && svc == "cpamp" && sec == "volumes" && /^      - / {
      flush_vol()
      in_vol_item = 1
      line = substr($0, 9)
      idx = index(line, ":")
      if (idx > 0 && substr(line, 1, 1) != "/" && substr(line, 1, 1) != "\047" && substr(line, 1, 1) != "\"") {
        k = trim(substr(line, 1, idx - 1)); v = unquote_yaml(substr(line, idx + 1))
        if (k == "type") v_type = v
        else if (k == "source") v_source = v
        else if (k == "target") v_target = v
        else if (k == "read_only") v_ro = v
      }
      next
    }
    top == "services" && svc == "cpamp" && sec == "volumes" && in_vol_item && /^        [A-Za-z0-9_]+:/ {
      line = trim($0); idx = index(line, ":")
      k = substr(line, 1, idx - 1); v = unquote_yaml(substr(line, idx + 1))
      if (k == "type") v_type = v
      else if (k == "source") v_source = v
      else if (k == "target") v_target = v
      else if (k == "read_only") v_ro = v
      next
    }
    top == "services" && svc == "cpamp" && sec == "volumes" && in_vol_item && /^          [A-Za-z0-9_]+:/ {
      line = trim($0); idx = index(line, ":")
      k = substr(line, 1, idx - 1); v = unquote_yaml(substr(line, idx + 1))
      if (k == "create_host_path") v_chp = v
      else { if (err == "") err = "Compose volume #" (vol_count + 1) " has unexpected nested option: " k }
      next
    }
    top == "services" && svc == "cpamp" && sec == "ports" && /^      - / {
      flush_port()
      in_port_item = 1
      line = trim(substr($0, 9))
      if (line ~ /^[\047"\[]?[0-9a-fA-F.:*]+:[0-9]+(:[0-9]+)?/) {
        s = unquote_yaml(line)
        sub(/\/tcp$/, "", s)
        if (substr(s, 1, 1) == "[") {
          rb = index(s, "]:")
          p_ip = substr(s, 2, rb - 2)
          rest = substr(s, rb + 2)
          c2 = index(rest, ":")
          p_pub = substr(rest, 1, c2 - 1)
          p_target = substr(rest, c2 + 1)
        } else {
          np = split(s, pa, ":")
          if (np == 2) { p_ip = ""; p_pub = pa[1]; p_target = pa[2] }
          else if (np == 3) { p_ip = pa[1]; p_pub = pa[2]; p_target = pa[3] }
        }
      } else {
        idx = index(line, ":")
        if (idx > 0) {
          k = trim(substr(line, 1, idx - 1)); v = unquote_yaml(substr(line, idx + 1))
          if (k == "target") p_target = v
          else if (k == "published") p_pub = v
          else if (k == "host_ip") p_ip = v
          else if (k == "protocol") p_proto = v
        }
      }
      next
    }
    top == "services" && svc == "cpamp" && sec == "ports" && in_port_item && /^        [A-Za-z0-9_]+:/ {
      line = trim($0); idx = index(line, ":")
      k = substr(line, 1, idx - 1); v = unquote_yaml(substr(line, idx + 1))
      if (k == "target") p_target = v
      else if (k == "published") p_pub = v
      else if (k == "host_ip") p_ip = v
      else if (k == "protocol") p_proto = v
      next
    }
    END {
      flush_vol(); flush_port()
      if (err != "") { print err; exit 1 }
      if (svc_count != 1 || last_svc != "cpamp") { print "Compose configuration must define only the cpamp service"; exit 1 }
      if (got_image != want_image) { print "Compose rendered image (" got_image ") differs from pinned image (" want_image ")"; exit 1 }
      if (got_priv != "" && tolower(got_priv) != "false") { print "Compose service must not enable privileged mode"; exit 1 }
      if (got_netmode == "host" || got_netmode == "none") { print "Compose service must not use host or none network_mode"; exit 1 }
      if (want_bridge == "1" && got_netmode != "bridge") { print "Compose service expected network_mode: bridge"; exit 1 }
      if (want_bridge == "0" && got_netmode != "") { print "Compose service has unexpected network_mode: " got_netmode; exit 1 }
      if (labels["dev.cpamp.upgrade.operation"] != want_op) { print "Compose service missing matching dev.cpamp.upgrade.operation label"; exit 1 }
      if (!has_hgw || eh_count != 1) { print "Compose service must define only host.docker.internal:host-gateway in extra_hosts"; exit 1 }
      if (want_bf_active == "1") {
        if (vol_count != 2 || !seen_data_vol || !seen_bf_vol) { print "Compose service must define exactly 2 mounts (/data and /upgrade/source), found " (vol_count + 0); exit 1 }
        if (want_bf_src_type == "volume") {
          if (top_vol_count != 1 || top_vol_seen != want_bf_src || top_vol_ext != "true" || (top_vol_name != "" && top_vol_name != want_bf_src)) {
            print "Compose configuration missing valid external top-level volume for " want_bf_src; exit 1
          }
        }
      } else {
        if (vol_count != 1) { print "Compose service must define exactly 1 bind mount (/data), found " (vol_count + 0); exit 1 }
      }
      if (port_count < 1) { print "Compose service must publish port 18317"; exit 1 }
      if (want_ips == "*") {
        if (port_count != 1 || !("*" in seen_ips)) { print "Compose wildcard port binding mismatch"; exit 1 }
      } else {
        nip = split(want_ips, ip_arr, ",")
        if (port_count != nip) { print "Compose port binding count (" port_count ") differs from expected (" nip ")"; exit 1 }
        for (i = 1; i <= nip; i++) {
          if (!(ip_arr[i] in seen_ips)) { print "Compose port bindings missing host IP " ip_arr[i]; exit 1 }
        }
      }
      if (want_bridge == "0") {
        nn = split(want_nets, n_arr, ",")
        if (net_count != nn) { print "Compose service network count (" (net_count + 0) ") differs from expected (" nn ")"; exit 1 }
        for (i = 1; i <= nn; i++) {
          if (n_arr[i] != "" && !(n_arr[i] in seen_nets)) { print "Compose service missing network " n_arr[i]; exit 1 }
        }
      }
      if (envs["CPAMP_STORAGE_ID"] != want_sid) { print "Compose environment CPAMP_STORAGE_ID mismatch"; exit 1 }
      if (envs["CPAMP_PUBLIC_ORIGIN"] != want_origin) { print "Compose environment CPAMP_PUBLIC_ORIGIN mismatch"; exit 1 }
      if (want_tz != "") {
        if (envs["TZ"] != want_tz) { print "Compose environment TZ mismatch"; exit 1 }
      } else if ("TZ" in env_has) {
        print "Compose environment unexpectedly defines TZ"; exit 1
      }
      if (want_bf_active == "1") {
        if (!("CPAMP_BACKFILL_READER_SOCKET" in env_has) || envs["CPAMP_BACKFILL_READER_SOCKET"] != want_bf_sock) {
          print "Compose environment CPAMP_BACKFILL_READER_SOCKET mismatch"; exit 1
        }
      }
      if (("CPAMP_RUNTIME_DATA_DIR" in env_has) || ("CPAMP_LEGACY_ROOT" in env_has) || ("HTTP_ADDR" in env_has) || ("PANEL_PATH" in env_has) || ("CPA_MANAGEMENT_KEY" in env_has) || ("CPA_MANAGEMENT_KEY_FILE" in env_has) || ("CPAMP_CONFIG" in env_has) || ("CPA_MANAGER_CONFIG" in env_has)) {
        print "Compose environment defines forbidden legacy or multi-volume override variable"
        exit 1
      }
      if (("USAGE_DATA_DIR" in env_has) && envs["USAGE_DATA_DIR"] != "/data") { print "Compose environment USAGE_DATA_DIR override is forbidden"; exit 1 }
      if (("USAGE_DB_PATH" in env_has) && envs["USAGE_DB_PATH"] != "/data/usage.sqlite") { print "Compose environment USAGE_DB_PATH override is forbidden"; exit 1 }
      if (("CPAMP_DATA_KEY_PATH" in env_has) && envs["CPAMP_DATA_KEY_PATH"] != "/data/data.key") { print "Compose environment CPAMP_DATA_KEY_PATH override is forbidden"; exit 1 }
      if (("CPA_MANAGER_DATA_KEY_PATH" in env_has) && envs["CPA_MANAGER_DATA_KEY_PATH"] != "/data/data.key") { print "Compose environment CPA_MANAGER_DATA_KEY_PATH override is forbidden"; exit 1 }
      if (("CPA_CONFIG_PATH" in env_has) && envs["CPA_CONFIG_PATH"] != "/data/cpa/config.yaml") { print "Compose environment CPA_CONFIG_PATH override is forbidden"; exit 1 }
      if (("CPAMP_RUNTIME_TOKEN_FILE" in env_has) && envs["CPAMP_RUNTIME_TOKEN_FILE"] != "/data/runtime-secret/token") { print "Compose environment CPAMP_RUNTIME_TOKEN_FILE override is forbidden"; exit 1 }
      if (("HOST" in env_has) && envs["HOST"] != "127.0.0.1") { print "Compose environment HOST override is forbidden"; exit 1 }
      if (("PORT" in env_has) && envs["PORT"] != "18318") { print "Compose environment PORT override is forbidden"; exit 1 }
      if (want_inh != "") {
        ni = split(want_inh, inh_arr, ",")
        for (i = 1; i <= ni; i++) {
          if (inh_arr[i] != "") {
            allowed_inh[inh_arr[i]] = 1
            if (!(inh_arr[i] in env_has)) { print "Compose environment missing inherited variable " inh_arr[i]; exit 1 }
          }
        }
      }
      for (ek in env_has) {
        if (ek ~ /^(CPAMP_PUBLIC_ORIGIN|CPAMP_DRAIN_TIMEOUT|CPAMP_STORAGE_ID|USAGE_COLLECTOR_MODE|USAGE_RESP_QUEUE|USAGE_RESP_POP_SIDE|USAGE_BATCH_SIZE|USAGE_POLL_INTERVAL_MS|USAGE_QUERY_LIMIT|USAGE_CORS_ORIGINS|CPAMP_RUNTIME_TOKEN_FILE|USAGE_DATA_DIR|USAGE_DB_PATH|CPAMP_DATA_KEY_PATH|CPA_MANAGER_DATA_KEY_PATH|CPA_CONFIG_PATH|HOST|PORT)$/) continue
        if (ek == "TZ" && want_tz != "") continue
        if (ek == "CPAMP_BACKFILL_READER_SOCKET" && want_bf_active == "1") continue
        if (ek in allowed_inh) continue
        print "Compose environment defines unexpected variable: " ek
        exit 1
      }
    }
  ' <<< "$rendered_cfg")"; then
    fail "${awk_err:-Compose rendered configuration validation failed}"
  fi
  # Also compare the entire normalized configuration, including nested fields
  # such as healthcheck.test and network options. Do not log rendered secrets.
  local baseline_file baseline_cmd baseline_cfg norm_rendered norm_baseline
  baseline_file="$(resolve_non_symlink_file_path 'Compose baseline path' "$(compose_baseline_path_for_state)")" || exit 1
  [ "$handoff_compose_file" != "$baseline_file" ] ||
    fail "Compose file path collides with reserved baseline file: $baseline_file"
  ensure_canonical_bind_compose_file 'Compose baseline file' "$baseline_file"
  [ ! -L "$override_file" ] || fail "Compose override file must not be a symlink: $override_file"
  baseline_cmd=(docker compose -f "$baseline_file")
  if [ -n "${1:-}" ]; then
    [ -f "$override_file" ] || fail "Missing Compose override file: $override_file"
    baseline_cmd+=(-f "$override_file")
  elif [ -f "$override_file" ]; then
    baseline_cmd+=(-f "$override_file")
  fi
  baseline_cmd+=(--project-name "$handoff_project" --env-file "$handoff_env_file")
  baseline_cfg="$(run_handoff_compose_with_inherited_env "${baseline_cmd[@]}" config)" || fail 'Cannot render the baseline bind Compose configuration'
  norm_rendered="$(strip_compose_service_build_block <<< "$rendered_cfg")" || fail 'Failed to normalize rendered Compose configuration'
  norm_baseline="$(strip_compose_service_build_block <<< "$baseline_cfg")" || fail 'Failed to normalize baseline Compose configuration'
  [ "$norm_rendered" = "$norm_baseline" ] || fail 'Effective Compose configuration differs from the baseline bind contract'
}
verify_compose_container_identity() {
  local ref="$1"
  [[ "$ref" =~ ^[a-f0-9]{64}$ ]] && [ "$ref" != "$manager_id" ] && [ "$ref" != "$cpa_id" ] &&
    { [ -z "$target_id" ] || [ "$ref" != "$target_id" ]; } ||
    fail 'Invalid Compose container identity'
  [ "$(label "$ref" dev.cpamp.upgrade.operation)" = "$operation" ] ||
    fail 'Compose container lacks matching dev.cpamp.upgrade.operation label'
  [ "$(label "$ref" com.docker.compose.project)" = "$handoff_project" ] ||
    fail 'Compose container project label differs from recorded handoff project'
  [ "$(label "$ref" com.docker.compose.service)" = cpamp ] ||
    fail 'Compose container service label is not cpamp'
  [ "$(inspect "$ref" '{{.Image}}')" = "$image_id" ] || fail 'Compose container image differs from upgraded v2 image'
  local process_fmt='{{json .Config.Entrypoint}}|{{json .Config.Cmd}}|{{json .Config.User}}' expected actual confinement netmode
  expected="$(docker image inspect --format "$process_fmt" "$image_id")" || fail 'Cannot inspect pinned image process configuration'
  actual="$(inspect "$ref" "$process_fmt")" || fail 'Cannot inspect Compose process configuration'
  [ -n "$expected" ] && [ "$actual" = "$expected" ] || fail 'Compose entrypoint, command or user differs from pinned image'
  confinement="$(inspect "$ref" '{{.HostConfig.Privileged}}|{{len .HostConfig.CapAdd}}|{{len .HostConfig.CapDrop}}|{{len .HostConfig.SecurityOpt}}|{{.HostConfig.PidMode}}|{{.HostConfig.IpcMode}}|{{len .HostConfig.Devices}}')" || fail 'Cannot inspect Compose runtime isolation'
  case "$confinement" in 'false|0|0|0||private|0'|'false|0|0|0|||0') ;; *) fail 'Compose runtime isolation differs from safe baseline' ;; esac
  netmode="$(inspect "$ref" '{{.HostConfig.NetworkMode}}')" || fail 'Cannot inspect Compose network mode'
  [ -n "$netmode" ] && [[ ",${networks},${extra_network}," == *",$netmode,"* ]] || fail 'Compose container network mode was modified'
  local extra_hosts_out has_host_gateway=0 eh_count=0 eh_line
  extra_hosts_out="$(inspect "$ref" '{{range .HostConfig.ExtraHosts}}{{println .}}{{end}}')"
  while IFS= read -r eh_line; do
    [ -n "$eh_line" ] || continue
    eh_count=$((eh_count + 1))
    [ "$eh_line" != 'host.docker.internal:host-gateway' ] || has_host_gateway=1
  done <<< "$extra_hosts_out"
  [ "$has_host_gateway" = 1 ] && [ "$eh_count" = 1 ] || fail 'Compose container extra_hosts differs from host.docker.internal:host-gateway'

  local m_lines m_count=0 m_type m_name m_dst m_rw m_src seen_data=0 seen_backfill_src=0
  m_lines="$(mounts "$ref")"
  while IFS=$'\t' read -r m_type m_name m_src m_dst m_rw; do
    [ -n "$m_type" ] || continue
    m_count=$((m_count + 1))
    case "$m_dst" in
      /data)
        [ "$seen_data" = 0 ] || fail 'Compose container has duplicate /data mount'
        seen_data=1
        [ "$m_type:$m_src:$m_rw" = "bind:${target_data_daemon_source:-$target_data_dir}:true" ] ||
          fail 'Compose container /data mount differs from upgraded target data directory' ;;
      /upgrade/source)
        [ "${handoff_backfill_active:-0}" = 1 ] ||
          fail "Compose container has unexpected mount destination: $m_dst"
        [ "$seen_backfill_src" = 0 ] || fail 'Compose container has duplicate /upgrade/source mount'
        seen_backfill_src=1
        if [ "$source_type" = bind ]; then
          [ "$m_type:$m_src:$m_rw" = "bind:${target_source_source:-$source_source}:false" ] ||
            fail 'Compose container /upgrade/source bind mount differs from recorded source or is not read-only'
        else
          [ "$m_type:$m_name:$m_rw" = "volume:$source_source:false" ] ||
            fail 'Compose container /upgrade/source volume mount differs from recorded source volume or is not read-only'
        fi ;;
      *)
        fail "Compose container has unexpected mount destination: $m_dst" ;;
    esac
  done <<< "$m_lines"
  if [ "${handoff_backfill_active:-0}" = 1 ]; then
    [ "$m_count" = 2 ] && [ "$seen_data" = 1 ] && [ "$seen_backfill_src" = 1 ] ||
      fail "Compose container must have exactly 2 mounts (/data and /upgrade/source), found $m_count"
  else
    [ "$m_count" = 1 ] && [ "$seen_data" = 1 ] ||
      fail "Compose container must have exactly 1 mount (/data), found $m_count"
  fi
  local compose_tmpfs
  compose_tmpfs="$(tmpfs_destinations "$ref")" || fail 'Cannot inspect Compose container tmpfs mounts'
  [ -z "$compose_tmpfs" ] || fail 'Compose container has unexpected tmpfs mounts'

  env_scalar_value 'Compose CPAMP_STORAGE_ID' "$ref" CPAMP_STORAGE_ID
  [ "$resolved_env_defined" = 1 ] && [ "$resolved_env_value" = "$target_storage_id" ] ||
    fail 'Compose container CPAMP_STORAGE_ID differs from recorded target_storage_id'
  env_scalar_value 'Compose CPAMP_PUBLIC_ORIGIN' "$ref" CPAMP_PUBLIC_ORIGIN
  [ "$resolved_env_value" = "$public_origin" ] ||
    fail 'Compose container CPAMP_PUBLIC_ORIGIN differs from recorded public_origin'
  env_scalar_value 'Compose TZ' "$ref" TZ
  if [ -n "$manager_tz" ]; then
    [ "$resolved_env_defined" = 1 ] && [ "$resolved_env_value" = "$manager_tz" ] || fail 'Compose container TZ differs from recorded TZ'
  else
    [ "$resolved_env_defined" = 0 ] || fail 'Compose container unexpectedly defines TZ'
  fi
  env_scalar_value 'Compose CPAMP_BACKFILL_READER_SOCKET' "$ref" CPAMP_BACKFILL_READER_SOCKET
  if [ "${handoff_backfill_active:-0}" = 1 ]; then
    [ "$resolved_env_defined" = 1 ] && [ "$resolved_env_value" = /run/cpamp-backfill/reader.sock ] ||
      fail 'Compose container CPAMP_BACKFILL_READER_SOCKET differs from /run/cpamp-backfill/reader.sock'
  else
    [ "$resolved_env_defined" = 0 ] || [ -z "$resolved_env_value" ] ||
      fail 'Compose container unexpectedly defines CPAMP_BACKFILL_READER_SOCKET'
  fi
  if [ -n "$inherited_env_names" ]; then
    local v_inh_list v_inh expected_inh_val
    IFS=, read -r -a v_inh_list <<< "$inherited_env_names"
    for v_inh in "${v_inh_list[@]}"; do
      [ -n "$v_inh" ] || continue
      env_scalar_value "--inherit-env $v_inh" "$manager_id" "$v_inh"
      [ "$resolved_env_defined" = 1 ] || fail "Original Manager no longer defines --inherit-env variable: $v_inh"
      expected_inh_val="$resolved_env_value"
      env_scalar_value "Compose $v_inh" "$ref" "$v_inh"
      [ "$resolved_env_defined" = 1 ] && [ "$resolved_env_value" = "$expected_inh_val" ] ||
        fail "Compose container inherited variable $v_inh differs from original Manager"
    done
  fi
  local compose_env_check
  for compose_env_check in CPAMP_RUNTIME_DATA_DIR HTTP_ADDR PANEL_PATH CPAMP_CONFIG CPA_MANAGER_CONFIG CPA_MANAGEMENT_KEY_FILE; do
    env_scalar_value "Compose $compose_env_check" "$ref" "$compose_env_check"
    [ "$resolved_env_value" = '' ] || fail "Compose container defines forbidden environment override: $compose_env_check"
  done
  env_assert_absent_or_empty 'Compose CPAMP_LEGACY_ROOT' "$ref" CPAMP_LEGACY_ROOT 'Compose container defines forbidden legacy or secret environment override'
  env_assert_absent_or_empty 'Compose CPA_MANAGEMENT_KEY' "$ref" CPA_MANAGEMENT_KEY 'Compose container defines forbidden legacy or secret environment override'
  env_scalar_value 'Compose USAGE_DATA_DIR' "$ref" USAGE_DATA_DIR
  [ -z "$resolved_env_value" ] || [ "$resolved_env_value" = /data ] || fail 'Compose container USAGE_DATA_DIR was modified'
  env_scalar_value 'Compose USAGE_DB_PATH' "$ref" USAGE_DB_PATH
  [ -z "$resolved_env_value" ] || [ "$resolved_env_value" = /data/usage.sqlite ] || fail 'Compose container USAGE_DB_PATH was modified'
  env_scalar_value 'Compose CPAMP_DATA_KEY_PATH' "$ref" CPAMP_DATA_KEY_PATH
  [ -z "$resolved_env_value" ] || [ "$resolved_env_value" = /data/data.key ] || fail 'Compose container CPAMP_DATA_KEY_PATH was modified'
  env_scalar_value 'Compose CPA_MANAGER_DATA_KEY_PATH' "$ref" CPA_MANAGER_DATA_KEY_PATH
  [ -z "$resolved_env_value" ] || [ "$resolved_env_value" = /data/data.key ] || fail 'Compose container CPA_MANAGER_DATA_KEY_PATH was modified'
  env_scalar_value 'Compose CPA_CONFIG_PATH' "$ref" CPA_CONFIG_PATH
  [ -z "$resolved_env_value" ] || [ "$resolved_env_value" = /data/cpa/config.yaml ] || fail 'Compose container CPA_CONFIG_PATH was modified'
  env_scalar_value 'Compose CPAMP_RUNTIME_TOKEN_FILE' "$ref" CPAMP_RUNTIME_TOKEN_FILE
  [ -z "$resolved_env_value" ] || [ "$resolved_env_value" = /data/runtime-secret/token ] || fail 'Compose container CPAMP_RUNTIME_TOKEN_FILE was modified'
  env_scalar_value 'Compose HOST' "$ref" HOST
  [ -z "$resolved_env_value" ] || [ "$resolved_env_value" = 127.0.0.1 ] || fail 'Compose container HOST was modified'
  env_scalar_value 'Compose PORT' "$ref" PORT
  [ -z "$resolved_env_value" ] || [ "$resolved_env_value" = 18318 ] || fail 'Compose container PORT was modified'
  env_scalar_value 'Compose CPA_UPSTREAM_URL' "$ref" CPA_UPSTREAM_URL
  [ -z "$resolved_env_value" ] || [ "$resolved_env_value" = http://127.0.0.1:8317 ] || fail 'Compose container CPA_UPSTREAM_URL was modified'
  local env_keys_fmt='{{range .Config.Env}}{{$k := index (split . "=") 0}}{{if eq $k .}}MALFORMED{{else}}{{printf "KEY:%q" $k}}{{end}}{{"\n"}}{{end}}X'
  local image_env_raw container_env_raw image_env_keys container_env_keys iline cline ckey seen_container_env_tokens=$'\n' env_rc=0
  image_env_raw="$(docker image inspect --format "$env_keys_fmt" "$image_id")" || env_rc=$?
  [ "$env_rc" -eq 0 ] && [ -n "$image_env_raw" ] && [[ "$image_env_raw" == *X ]] || fail 'Cannot inspect pinned image environment keys'
  image_env_keys="${image_env_raw%X}"
  while IFS= read -r iline; do
    [ -n "$iline" ] || continue
    [ "$iline" != MALFORMED ] && [[ "$iline" =~ ^KEY:\"[A-Za-z_][A-Za-z0-9_]*\"$ ]] ||
      fail "Pinned image contains malformed environment entry: $iline"
  done <<< "$image_env_keys"
  env_rc=0
  container_env_raw="$(inspect "$ref" "$env_keys_fmt")" || env_rc=$?
  [ "$env_rc" -eq 0 ] && [ -n "$container_env_raw" ] && [[ "$container_env_raw" == *X ]] || fail 'Cannot inspect Compose container environment keys'
  container_env_keys="${container_env_raw%X}"
  while IFS= read -r cline; do
    [ -n "$cline" ] || continue
    [ "$cline" != MALFORMED ] || fail 'Compose container contains malformed environment entry without ='
    [[ "$cline" =~ ^KEY:\"[A-Za-z_][A-Za-z0-9_]*\"$ ]] ||
      fail "Compose container contains invalid environment variable key: $cline"
    [[ "$seen_container_env_tokens" != *$'\n'"$cline"$'\n'* ]] ||
      fail "Compose container contains duplicate environment variable entry: $cline"
    seen_container_env_tokens="${seen_container_env_tokens}${cline}"$'\n'
    ckey="${cline#KEY:\"}"
    ckey="${ckey%\"}"
    case "$ckey" in
      CPAMP_PUBLIC_ORIGIN|CPAMP_DRAIN_TIMEOUT|CPAMP_STORAGE_ID|USAGE_COLLECTOR_MODE|USAGE_RESP_QUEUE|USAGE_RESP_POP_SIDE|USAGE_BATCH_SIZE|USAGE_POLL_INTERVAL_MS|USAGE_QUERY_LIMIT|USAGE_CORS_ORIGINS|CPAMP_RUNTIME_TOKEN_FILE|USAGE_DATA_DIR|USAGE_DB_PATH|CPAMP_DATA_KEY_PATH|CPA_MANAGER_DATA_KEY_PATH|CPA_CONFIG_PATH|HOST|PORT)
        continue ;;
      TZ)
        [ -n "$manager_tz" ] && continue ;;
      CPAMP_BACKFILL_READER_SOCKET)
        [ "${handoff_backfill_active:-0}" = 1 ] && continue ;;
    esac
    if [ -n "$inherited_env_names" ] && [[ ",$inherited_env_names," == *",$ckey,"* ]]; then
      continue
    fi
    if [ -n "$image_env_keys" ] && [[ $'\n'"$image_env_keys"$'\n' == *$'\n'"$cline"$'\n'* ]]; then
      continue
    fi
    fail "Compose container defines unexpected environment variable: $ckey"
  done <<< "$container_env_keys"

  verify_container_port_bindings "$ref" wildcard_or_exact Compose
  local actual_nets net_item expected_count=0 actual_count=0 actual_line
  actual_nets="$(inspect "$ref" '{{range $name,$n := .NetworkSettings.Networks}}{{println $name}}{{end}}')"
  [ -n "$actual_nets" ] || fail 'Compose container has no configured Docker networks'
  local expected_net_seen=',' expected_net_list=() raw_net_list
  IFS=, read -r -a raw_net_list <<< "$networks"
  for net_item in "${raw_net_list[@]}"; do
    [ -n "$net_item" ] || continue
    [[ "$expected_net_seen" != *",$net_item,"* ]] || continue
    expected_net_seen="${expected_net_seen}${net_item},"
    expected_net_list+=("$net_item")
    expected_count=$((expected_count + 1))
  done
  if [ -n "$extra_network" ] && [[ "$expected_net_seen" != *",$extra_network,"* ]]; then
    expected_net_seen="${expected_net_seen}${extra_network},"
    expected_net_list+=("$extra_network")
    expected_count=$((expected_count + 1))
  fi
  for net_item in "${expected_net_list[@]}"; do
    printf '%s\n' "$actual_nets" | grep -Fxq "$net_item" ||
      fail "Compose container missing expected network: $net_item"
  done
  while IFS= read -r actual_line; do
    [ -n "$actual_line" ] || continue
    actual_count=$((actual_count + 1))
    [[ "$expected_net_seen" == *",$actual_line,"* ]] ||
      fail "Compose container attached to unexpected network: $actual_line"
  done <<< "$actual_nets"
  [ "$actual_count" -eq "$expected_count" ] ||
    fail "Compose container network count ($actual_count) differs from expected ($expected_count)"
}
parse_upgrade_status_backfill() {
  local json="$1" parsed=''
  status_recorded=0; status_op_present=0; status_op_stage=''; status_routing_committed=0
  backfill_present=0; backfill_status=''; backfill_can_remove=0
  [ -n "$json" ] || fail 'Empty upgrade status JSON output'
  parsed="$(LC_ALL=C awk '
  BEGIN {
    for (i = 1; i <= 255; i++) ord[sprintf("%c", i)] = i
    for (i = 1; i <= 31; i++) ctrl[sprintf("%c", i)] = 1
  }
  function valid_utf8(s, len,   i, b1, b2, b3, b4) {
    i = 1
    while (i <= len) {
      b1 = ord[substr(s, i, 1)]
      if (b1 == 0) return 0
      if (b1 <= 127) { i++; continue }
      if (b1 >= 194 && b1 <= 223) {
        if (i + 1 > len) return 0
        b2 = ord[substr(s, i + 1, 1)]
        if (b2 < 128 || b2 > 191) return 0
        i += 2; continue
      }
      if (b1 >= 224 && b1 <= 239) {
        if (i + 2 > len) return 0
        b2 = ord[substr(s, i + 1, 1)]
        b3 = ord[substr(s, i + 2, 1)]
        if (b2 < 128 || b2 > 191 || b3 < 128 || b3 > 191) return 0
        if (b1 == 224 && b2 < 160) return 0
        if (b1 == 237 && b2 >= 160) return 0
        i += 3; continue
      }
      if (b1 >= 240 && b1 <= 244) {
        if (i + 3 > len) return 0
        b2 = ord[substr(s, i + 1, 1)]
        b3 = ord[substr(s, i + 2, 1)]
        b4 = ord[substr(s, i + 3, 1)]
        if (b2 < 128 || b2 > 191 || b3 < 128 || b3 > 191 || b4 < 128 || b4 > 191) return 0
        if (b1 == 240 && b2 < 144) return 0
        if (b1 == 244 && b2 > 143) return 0
        i += 4; continue
      }
      return 0
    }
    return 1
  }
  function skip_ws(p,   c) {
    while (p <= n) {
      c = substr(buf, p, 1)
      if (c == " " || c == "\t" || c == "\r" || c == "\n") p++
      else break
    }
    return p
  }
  function hex_val(h,   i, d, v) {
    v = 0
    h = tolower(h)
    for (i = 1; i <= 4; i++) {
      d = index("0123456789abcdef", substr(h, i, 1)) - 1
      if (d < 0) return -1
      v = v * 16 + d
    }
    return v
  }
  function read_str(p,   c, out, hex, code) {
    if (substr(buf, p, 1) != "\"") return -1
    p++
    out = ""
    while (p <= n) {
      c = substr(buf, p, 1)
      if (c == "\"") { tok = out; return p + 1 }
      if (c in ctrl) return -1
      if (c == "\\") {
        p++
        if (p > n) return -1
        c = substr(buf, p, 1)
        if (c == "\"") out = out "\""
        else if (c == "\\") out = out "\\"
        else if (c == "/") out = out "/"
        else if (c == "b") out = out "\b"
        else if (c == "f") out = out "\f"
        else if (c == "n") out = out "\n"
        else if (c == "r") out = out "\r"
        else if (c == "t") out = out "\t"
        else if (c == "u") {
          if (p + 4 > n) return -1
          hex = substr(buf, p + 1, 4)
          if (length(hex) != 4 || hex !~ /^[0-9a-fA-F][0-9a-fA-F][0-9a-fA-F][0-9a-fA-F]$/) return -1
          code = hex_val(hex)
          if (code < 0) return -1
          if (code >= 32 && code <= 126) out = out sprintf("%c", code)
          else if (code == 8) out = out "\b"
          else if (code == 9) out = out "\t"
          else if (code == 10) out = out "\n"
          else if (code == 12) out = out "\f"
          else if (code == 13) out = out "\r"
          else out = out "\\u" hex
          p += 4
        } else {
          return -1
        }
        p++
        continue
      }
      out = out c
      p++
    }
    return -1
  }
  function read_prim(p,   c, start) {
    start = p
    while (p <= n) {
      c = substr(buf, p, 1)
      if (c == "," || c == "}" || c == "]" || c == " " || c == "\t" || c == "\r" || c == "\n") break
      p++
    }
    if (p == start) return -1
    tok = substr(buf, start, p - start)
    if (tok == "true" || tok == "false" || tok == "null") return p
    if (tok ~ /^-?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][+-]?[0-9]+)?$/) return p
    return -1
  }
  function skip_arr(p, depth,   c) {
    if (depth > 256 || substr(buf, p, 1) != "[") return -1
    p = skip_ws(p + 1)
    if (p > n) return -1
    if (substr(buf, p, 1) == "]") return p + 1
    while (1) {
      p = skip_val(p, depth)
      if (p < 0) return -1
      p = skip_ws(p)
      if (p > n) return -1
      c = substr(buf, p, 1)
      if (c == ",") { p = skip_ws(p + 1); continue }
      if (c == "]") return p + 1
      return -1
    }
  }
  function skip_obj(p, depth,   c) {
    if (depth > 256 || substr(buf, p, 1) != "{") return -1
    p = skip_ws(p + 1)
    if (p > n) return -1
    if (substr(buf, p, 1) == "}") return p + 1
    while (1) {
      p = skip_ws(p)
      p = read_str(p); if (p < 0) return -1
      p = skip_ws(p)
      if (substr(buf, p, 1) != ":") return -1
      p = skip_ws(p + 1)
      p = skip_val(p, depth); if (p < 0) return -1
      p = skip_ws(p)
      if (p > n) return -1
      c = substr(buf, p, 1)
      if (c == ",") { p = skip_ws(p + 1); continue }
      if (c == "}") return p + 1
      return -1
    }
  }
  function skip_val(p, depth,   c) {
    p = skip_ws(p)
    if (p > n) return -1
    c = substr(buf, p, 1)
    if (c == "\"") return read_str(p)
    if (c == "{") return skip_obj(p, depth + 1)
    if (c == "[") return skip_arr(p, depth + 1)
    return read_prim(p)
  }
  { buf = buf $0 "\n" }
  END {
    n = length(buf)
    if (!valid_utf8(buf, n)) exit 2
    p = skip_ws(1)
    if (substr(buf, p, 1) != "{") exit 2
    p = skip_ws(p + 1)
    rec_val = 0; seen_rec = 0
    op_present = 0; op_stage = ""; op_routing = 0; seen_op = 0; seen_op_stage = 0; seen_op_routing = 0
    bf_present = 0; bf_status = ""; bf_can = 0; seen_bf = 0; seen_status = 0; seen_can = 0
    if (substr(buf, p, 1) == "}") { p = skip_ws(p + 1) }
    else {
      while (1) {
        p = skip_ws(p)
        p = read_str(p); if (p < 0) exit 2
        k = tok
        p = skip_ws(p)
        if (substr(buf, p, 1) != ":") exit 2
        p = skip_ws(p + 1)
        if (k == "recorded") {
          if (seen_rec) exit 2
          seen_rec = 1
          p = read_prim(p); if (p < 0) exit 2
          if (tok == "true") rec_val = 1
          else if (tok == "false") rec_val = 0
          else exit 2
        } else if (k == "operation") {
          if (seen_op) exit 2
          seen_op = 1
          if (substr(buf, p, 1) == "{") {
            op_present = 1
            seen_op_stage = 0; seen_op_routing = 0
            p = skip_ws(p + 1)
            if (substr(buf, p, 1) == "}") { p++ }
            else {
              while (1) {
                p = skip_ws(p)
                p = read_str(p); if (p < 0) exit 2
                ok = tok
                p = skip_ws(p)
                if (substr(buf, p, 1) != ":") exit 2
                p = skip_ws(p + 1)
                if (ok == "stage") {
                  if (seen_op_stage) exit 2
                  seen_op_stage = 1
                  p = read_str(p); if (p < 0) exit 2
                  op_stage = tok
                } else if (ok == "routingCommitted") {
                  if (seen_op_routing) exit 2
                  seen_op_routing = 1
                  p = read_prim(p); if (p < 0) exit 2
                  if (tok == "true") op_routing = 1
                  else if (tok == "false") op_routing = 0
                  else exit 2
                } else {
                  p = skip_val(p, 1); if (p < 0) exit 2
                }
                p = skip_ws(p)
                c = substr(buf, p, 1)
                if (c == ",") { p++; continue }
                if (c == "}") { p++; break }
                exit 2
              }
            }
          } else {
            op_present = 0
            p = read_prim(p); if (p < 0 || tok != "null") exit 2
          }
        } else if (k == "historicalBackfill") {
          if (seen_bf) exit 2
          seen_bf = 1
          if (substr(buf, p, 1) == "{") {
            bf_present = 1
            seen_status = 0; seen_can = 0
            p = skip_ws(p + 1)
            if (substr(buf, p, 1) == "}") { p++ }
            else {
              while (1) {
                p = skip_ws(p)
                p = read_str(p); if (p < 0) exit 2
                sk = tok
                p = skip_ws(p)
                if (substr(buf, p, 1) != ":") exit 2
                p = skip_ws(p + 1)
                if (sk == "status") {
                  if (seen_status) exit 2
                  seen_status = 1
                  p = read_str(p); if (p < 0) exit 2
                  bf_status = tok
                } else if (sk == "canRemoveSourceMount") {
                  if (seen_can) exit 2
                  seen_can = 1
                  p = read_prim(p); if (p < 0) exit 2
                  if (tok == "true") bf_can = 1
                  else if (tok == "false") bf_can = 0
                  else exit 2
                } else {
                  p = skip_val(p, 1); if (p < 0) exit 2
                }
                p = skip_ws(p)
                c = substr(buf, p, 1)
                if (c == ",") { p++; continue }
                if (c == "}") { p++; break }
                exit 2
              }
            }
          } else {
            bf_present = 0
            p = read_prim(p); if (p < 0 || tok != "null") exit 2
          }
        } else {
          p = skip_val(p, 1); if (p < 0) exit 2
        }
        p = skip_ws(p)
        c = substr(buf, p, 1)
        if (c == ",") { p++; continue }
        if (c == "}") { p++; break }
        exit 2
      }
      p = skip_ws(p)
    }
    if (p <= n) exit 2
    if (bf_present) {
      if (bf_status !~ /^(pending|running|paused|verifying|completed|failed)$/) exit 3
      if (!seen_can) bf_can = 0
      if (bf_status != "completed") bf_can = 0
    } else {
      bf_status = ""
      bf_can = 0
    }
    op_stage_out = (op_stage ~ /^[A-Za-z0-9_.-]+$/) ? op_stage : (op_stage == "" ? "" : "__non_enum__")
    printf "%d|%d|%s|%d|%d|%s|%d\n", rec_val, op_present, op_stage_out, op_routing, bf_present, bf_status, bf_can
  }' <<< "$json")" || fail 'Failed to parse upgrade status JSON historicalBackfill state'
  IFS='|' read -r status_recorded status_op_present status_op_stage status_routing_committed backfill_present backfill_status backfill_can_remove <<< "$parsed"
  case "$status_recorded" in 0|1) ;; *) fail 'Invalid parsed upgrade recorded flag' ;; esac
  case "$status_op_present" in 0|1) ;; *) fail 'Invalid parsed upgrade operation presence flag' ;; esac
  case "$status_routing_committed" in 0|1) ;; *) fail 'Invalid parsed routing committed flag' ;; esac
  case "$backfill_present" in 0|1) ;; *) fail 'Invalid parsed backfill presence flag' ;; esac
  case "$backfill_can_remove" in 0|1) ;; *) fail 'Invalid parsed backfill detach readiness flag' ;; esac
}
query_container_upgrade_status_json() {
  local ref="$1" context="$2" rc=0
  queried_status_json=''; queried_status_err=''
  diag_err_file="$(mktemp)" || diag_err_file=''
  if [ -n "$diag_err_file" ]; then
    queried_status_json="$(docker exec --user 10002:10002 "$ref" /usr/local/bin/cpamp upgrade status --json --db-path /data/usage.sqlite 2>"$diag_err_file")" || rc=$?
    queried_status_err="$(trim_diagnostic_stderr "$diag_err_file")"
    rm -f "$diag_err_file"
    diag_err_file=''
  else
    queried_status_json="$(docker exec --user 10002:10002 "$ref" /usr/local/bin/cpamp upgrade status --json --db-path /data/usage.sqlite)" || rc=$?
  fi
  if [ "$rc" -ne 0 ]; then
    if [ -n "$queried_status_err" ]; then
      fail "Failed to inspect upgrade status before $context (exit $rc): $queried_status_err"
    fi
    fail "Failed to inspect upgrade status before $context (exit $rc)"
  fi
}
parse_cpa_host_port() {
  local url="$1" allow_loopback="${2:-0}" rest authority default_port=80 host='' port=''
  case "$url" in
    http://*) rest="${url#http://}"; default_port=80 ;;
    https://*) rest="${url#https://}"; default_port=443 ;;
    *) return 1 ;;
  esac
  authority="${rest%%/*}"
  [[ "$url" != *[[:space:]]* && "$authority" != *@* ]] || return 1
  case "$authority" in
    \[*\]:*)
      host="${authority#\[}"
      host="${host%%\]*}"
      port="${authority##*:}"
      ;;
    \[*\])
      host="${authority#\[}"
      host="${host%\]}"
      port="$default_port"
      ;;
    *:*)
      host="${authority%%:*}"
      port="${authority##*:}"
      ;;
    *)
      host="$authority"
      port="$default_port"
      ;;
  esac
  if [[ "$authority" == \[* ]]; then
    [[ "$authority" =~ ^\[([a-fA-F0-9:.]+)\](:[0-9]+)?$ ]] && valid_ipv6 "$(printf '%s' "$host" | tr A-F a-f)" || return 1
  else
    [[ "$authority" =~ ^[A-Za-z0-9._-]+(:[0-9]+)?$ ]] || return 1
    valid_ipv4 "$host" || valid_origin_hostname "$(printf '%s' "$host" | tr A-Z a-z)" || return 1
  fi
  [ -n "$host" ] && [[ "$port" =~ ^[0-9]+$ ]] && [ "$port" -gt 0 ] && [ "$port" -le 65535 ] || return 1
  if [ "$allow_loopback" != 1 ]; then
    case "$(printf '%s' "$host" | tr 'A-Z' 'a-z')" in
      127.*|localhost|localhost.|'::1'|'0:0:0:0:0:0:0:1'|0.0.0.0|'::') return 2 ;;
    esac
  fi
  parsed_cpa_host="$host"
  parsed_cpa_port="$port"
  return 0
}
probe_external_cpa_from_container() {
  local container_ref="$1" access_out access_err='' line url='' local_route=0 local_active=0
  diag_err_file="$(mktemp)" || diag_err_file=''
  if [ -n "$diag_err_file" ]; then
    if ! access_out="$(docker exec --user 10002:10002 "$container_ref" /usr/local/bin/cpamp access show --db-path /data/usage.sqlite 2>"$diag_err_file")"; then
      access_err="$(trim_diagnostic_stderr "$diag_err_file")"
      rm -f "$diag_err_file"
      diag_err_file=''
      if [ -n "$access_err" ]; then
        printf 'access show failed in container %s: %s\n' "$container_ref" "$access_err" >&2
      else
        printf 'access show failed in container %s (no stderr output)\n' "$container_ref" >&2
      fi
      return 1
    fi
    rm -f "$diag_err_file"
    diag_err_file=''
  else
    if ! access_out="$(docker exec --user 10002:10002 "$container_ref" /usr/local/bin/cpamp access show --db-path /data/usage.sqlite)"; then
      printf 'access show failed in container %s\n' "$container_ref" >&2
      return 1
    fi
  fi
  while IFS= read -r line; do
    case "$line" in
      'Configured External CPA base (direct): '*)
        [ -z "$url" ] || return 1
        url="${line#Configured External CPA base (direct): }"
        [ -n "$url" ] || return 1 ;;
      'External CPA:'*) return 1 ;; # External routing, but no confirmed direct endpoint.
      'Inference routing: active in Ingress') local_active=1 ;;
      'Inference base: '?*) local_route=1 ;;
    esac
  done <<< "$access_out"
  if [ -z "$url" ]; then
    [ "$mode" = managed ] && [ -z "$extra_network" ] && [ "$local_active" = 1 ] && [ "$local_route" = 1 ]
    return
  fi
  parse_cpa_host_port "$url" 0 || return 1
  if [ "$mode" = external ] && [ -n "$cpa_id" ]; then
    local cpa_nets c_nets shared=0 net_line
    [ "$(inspect "$cpa_id" '{{.State.Running}}')" = true ] || return 1
    cpa_nets="$(inspect "$cpa_id" '{{range $name,$n := .NetworkSettings.Networks}}{{println $name}}{{end}}')" || return 1
    c_nets="$(inspect "$container_ref" '{{range $name,$n := .NetworkSettings.Networks}}{{println $name}}{{end}}')" || return 1
    while IFS= read -r net_line; do
      [ -n "$net_line" ] && [ "$net_line" != none ] || continue
      if grep -Fxq -- "$net_line" <<< "$c_nets"; then shared=1; break; fi
    done <<< "$cpa_nets"
    [ "$shared" = 1 ] || return 1
  fi
  local attempt
  for ((attempt=0; attempt<5; attempt++)); do
    docker exec "$container_ref" nc -z -w 5 "$parsed_cpa_host" "$parsed_cpa_port" >/dev/null 2>&1 && return 0
    sleep 1
  done
  return 1
}
wait_for_target_readiness() {
  local probe_container="$1" attempt status_json status_rc status_err status_err_captured=0 last_status_err='' last_status_rc=0 last_status_err_captured=0 status_control_path candidate_path route_json
  ready=0; ready_surface=''; active_control_path=''
  local target_json_re='"target"[[:space:]]*:[[:space:]]*"([^"]*)"'
  local ctrl_json_re='"controlBasePath"[[:space:]]*:[[:space:]]*"([^"]*)"'
  local committed_true_re='"committed"[[:space:]]*:[[:space:]]*true'
  local routing_committed_re='"routingCommitted"[[:space:]]*:[[:space:]]*true'
  local recorded_true_re='"recorded"[[:space:]]*:[[:space:]]*true'
  local stage_complete_re='"stage"[[:space:]]*:[[:space:]]*"complete"'
  for ((attempt=0; attempt<30; attempt++)); do
    if docker exec "$probe_container" wget -qO /dev/null http://127.0.0.1:18317/.well-known/cpamp-bootstrap/ui >/dev/null 2>&1; then
      ready=1; ready_surface=bootstrap; break
    fi
    if docker exec "$probe_container" wget -qO /dev/null http://127.0.0.1:18317/health >/dev/null 2>&1; then
      status_rc=0
      status_err=''
      status_err_captured=0
      diag_err_file="$(mktemp)" || diag_err_file=''
      if [ -n "$diag_err_file" ]; then
        status_err_captured=1
        status_json="$(docker exec --user 10002:10002 "$probe_container" /usr/local/bin/cpamp upgrade status --json --db-path /data/usage.sqlite 2>"$diag_err_file")" || status_rc=$?
        status_err="$(trim_diagnostic_stderr "$diag_err_file")"
        rm -f "$diag_err_file"
        diag_err_file=''
      else
        status_json="$(docker exec --user 10002:10002 "$probe_container" /usr/local/bin/cpamp upgrade status --json --db-path /data/usage.sqlite)" || status_rc=$?
      fi
      if [ "$status_rc" -eq 0 ]; then
        last_status_err=''
        last_status_rc=0
        last_status_err_captured=0
      else
        last_status_rc="$status_rc"
        last_status_err="$status_err"
        last_status_err_captured="$status_err_captured"
      fi
      if [ "$status_rc" -eq 0 ] &&
         [[ "$status_json" =~ $recorded_true_re ]] &&
         [[ "$status_json" =~ $stage_complete_re ]] &&
         [[ "$status_json" =~ $routing_committed_re ]]; then
        status_control_path=''
        if [[ "$status_json" =~ $ctrl_json_re ]]; then
          status_control_path="$(decode_json_prefix "${BASH_REMATCH[1]}")"
        fi
        candidate_path=''
        route_json="$(docker exec "$probe_container" wget -qO- http://127.0.0.1:9082/internal/routing/fresh 2>/dev/null || true)"
        if [ -n "$route_json" ]; then
          if [[ "$route_json" =~ $committed_true_re ]] && [[ "$route_json" =~ $target_json_re ]]; then
            candidate_path="$(decode_json_prefix "${BASH_REMATCH[1]}")"
            if [ -n "$status_control_path" ] && [ "$candidate_path" != "$status_control_path" ]; then
              candidate_path=''
            fi
          fi
        else
          candidate_path="$status_control_path"
        fi
        if valid_control_prefix "$candidate_path" &&
           docker exec "$probe_container" wget -qO /dev/null "http://127.0.0.1:18317${candidate_path}/api/v2/bootstrap/identity" >/dev/null 2>&1; then
          ready=1; ready_surface=activated; active_control_path="$candidate_path"; break
        fi
      fi
    fi
    [ "$(inspect "$probe_container" '{{.State.Running}}')" = true ] || break
    sleep 2
  done
  if [ "$ready" != 1 ] && [ "$last_status_rc" -ne 0 ]; then
    if [ -n "$last_status_err" ]; then
      printf 'Last upgrade status stderr (exit %s) in container %s: %s\n' "$last_status_rc" "$probe_container" "$last_status_err" >&2
    elif [ "$last_status_err_captured" -eq 1 ]; then
      printf 'Last upgrade status exited with status %s in container %s (no stderr output)\n' "$last_status_rc" "$probe_container" >&2
    else
      printf 'Last upgrade status exited with status %s in container %s\n' "$last_status_rc" "$probe_container" >&2
    fi
  fi
}
verify_handoff_rollback_member() {
  local cid="$1" mount_spec
  [[ "$cid" =~ ^[a-f0-9]{64}$ ]] && [ "$cid" != "$manager_id" ] && [ "$cid" != "$cpa_id" ] && [ "$cid" != "$target_id" ] || fail 'Invalid replacement container ID'
  [ "$(label "$cid" dev.cpamp.upgrade.operation)" = "$operation" ] &&
    [ "$(label "$cid" com.docker.compose.project)" = "$handoff_project" ] &&
    [ "$(label "$cid" com.docker.compose.service)" = cpamp ] || fail 'Unexpected Compose rollback ownership'
  mount_spec="$(mount_at "$cid" /data)" || fail 'Cannot inspect Compose rollback mount'
  [ "$mount_spec" = "bind"$'\t'"${target_data_daemon_source:-$target_data_dir}"$'\ttrue' ] || fail 'Unexpected Compose rollback bind mount'
}

# Docker ps volume= can match destinations; it is not a reliable bind-source search.
require_no_target_bind_holders() {
  local ps_flag="$1" allow_cid="${2:-}" ids cid full_cid src lines
  ids="$(docker ps "$ps_flag")" || fail 'Cannot enumerate bind holders during rollback'
  while IFS= read -r cid; do
    [ -n "$cid" ] || continue
    if [ -n "$allow_cid" ]; then
      full_cid="$(inspect "$cid" '{{.Id}}')" || fail 'Cannot inspect bind holder ID during rollback'
      if [ "$full_cid" = "$allow_cid" ]; then
        continue
      fi
    fi
    lines="$(inspect "$cid" '{{range .Mounts}}{{if eq .Type "bind"}}{{println .Source}}{{end}}{{end}}')" || fail 'Cannot inspect bind holders during rollback'
    while IFS= read -r src; do
      [ -n "$src" ] || continue
      if paths_overlap "$src" "${target_data_daemon_source:-$target_data_dir}" || paths_overlap "$src" "$target_data_dir"; then
        fail "Container $cid still holds the target bind directory"
      fi
    done <<< "$lines"
  done <<< "$ids"
}

precheck_handoff_rollback() {
  if [ "$confirm_v2_removed" = 1 ]; then
    [ "$has_handoff_keys" = 1 ] && [ -n "$handoff_container_id" ] ||
      fail '--confirm-v2-removed applies only after a recorded Compose handoff container was removed'
  fi
  [ "$has_handoff_keys" = 1 ] && [ -n "$handoff_container_id" ] || return 0
  local result ids cid full replacements=0 non_target_ops=0 allowed_target_holder='' present_target=''
  if result="$(docker inspect --format '{{.Id}}' "$handoff_container_id" 2>&1)"; then
    [ "$result" = "$handoff_container_id" ] || fail 'Recorded Compose container ID differs'
    verify_handoff_rollback_member "$result"
    return
  fi
  case "$result" in "Error: No such object: $handoff_container_id"|"Error response from daemon: No such object: $handoff_container_id") ;; *) fail 'Cannot verify absence of recorded Compose container' ;; esac
  ids="$(docker ps -aq --filter "label=dev.cpamp.upgrade.operation=$operation")" || fail 'Cannot enumerate replacement containers'
  while IFS= read -r cid; do
    [ -n "$cid" ] || continue
    full="$(inspect "$cid" '{{.Id}}')" || fail 'Cannot inspect replacement container'
    if [ -n "$target_id" ] && [ "$full" = "$target_id" ]; then
      continue
    fi
    non_target_ops=1
    verify_handoff_rollback_member "$full"
    replacements=1
  done <<< "$ids"
  if [ "$replacements" = 0 ]; then
    [ "$non_target_ops" = 0 ] || fail 'Operation container still exists; inspect before using --confirm-v2-removed'
    if [ -n "$target_id" ]; then
      present_target="$(docker ps -aq --filter "id=$target_id")" || fail 'Failed to query upgrade target container during rollback precheck'
      if [ -n "$present_target" ]; then
        if [ "$has_target_mount_sources" = 0 ]; then
          [ "$(docker image inspect --format '{{.Id}}' "$image_id")" = "$image_id" ] || fail 'Pinned target image is not locally available; restore that exact image'
          probe_daemon_bind_sources resume
          has_target_mount_sources=1
          check_state_dir_isolation
        fi
        target_identity
        local target_running_check target_running_rc=0
        target_running_check="$(docker inspect --format '{{.State.Running}}|X' "$target_id" 2>/dev/null)" || target_running_rc=$?
        [ "$target_running_rc" -eq 0 ] && [[ "$target_running_check" == *'|X' ]] ||
          fail 'Cannot inspect upgrade target container running state during rollback precheck'
        [ "$target_running_check" = 'false|X' ] ||
          fail "Refusing --confirm-v2-removed while upgrade target container $target_id is still running"
        allowed_target_holder="$target_id"
      fi
    fi
    require_no_target_bind_holders -aq "$allowed_target_holder"
    [ "$confirm_v2_removed" = 1 ] || fail 'Recorded Compose container was removed. After verifying removal, repeat --rollback with --confirm-v2-removed.'
  fi
}
if [ "$rollback" = 1 ]; then
  check_source_identity
  case "$phase" in
    prepared|rolled-back) verify_original_stopped_posture recorded_only ;;
    *) verify_original_stopped_posture active_upgrade ;;
  esac
  verify_original_restart_policies transition_allowed
  has_rollback_target=0
  retired_temp_target_optional=0
  if [ "$has_handoff_keys" = 1 ] && [ -n "$handoff_container_id" ] &&
     { [ "$phase" = handed-off ] || [ "$phase" = rolled-back ]; }; then
    retired_temp_target_optional=1
  fi
  if [ -n "$target_id" ]; then
    pre_target_matches="$(docker ps -aq --filter "id=$target_id")" ||
      fail 'Failed to query upgrade target container during rollback precheck'
    if [ -n "$pre_target_matches" ] || [ "$retired_temp_target_optional" = 0 ]; then
      has_rollback_target=1
    fi
  elif docker inspect "$target_name" >/dev/null 2>&1; then
    has_rollback_target=1
  fi
  if [ "$has_rollback_target" = 1 ]; then
    case "$phase" in
      reconcile-pending|reconciled|deployed|handoff-prepared|handoff-stopped|handoff-detaching|handed-off|rolled-back) ;;
      *) fail 'Target container already exists before offline migration completed; preserve state and inspect' ;;
    esac
    if [ "$has_target_mount_sources" = 1 ]; then
      target_identity
    fi
  fi
  precheck_handoff_rollback
  say 'ROLLBACK discards all v2-only writes from the active service view; v2 volumes/backup remain untouched.'
  confirm 'Type ROLLBACK to stop v2 and restart the unchanged originals:' ROLLBACK
  acquire_state_lock
  load_state
  check_state_dir_isolation
  check_source_identity
  case "$phase" in
    prepared|rolled-back) verify_original_stopped_posture recorded_only ;;
    *) verify_original_stopped_posture active_upgrade ;;
  esac
  verify_original_restart_policies transition_allowed
  retired_temp_target_optional=0
  if [ "$has_handoff_keys" = 1 ] && [ -n "$handoff_container_id" ] &&
     { [ "$phase" = handed-off ] || [ "$phase" = rolled-back ]; }; then
    retired_temp_target_optional=1
  fi
  precheck_handoff_rollback

  rb_target_present=0
  if [ -n "$target_id" ]; then
    rb_target_matches="$(docker ps -aq --filter "id=$target_id")" ||
      fail 'Failed to query upgrade target container during rollback'
    if [ -n "$rb_target_matches" ]; then
      rb_target_present=1
    elif [ "$retired_temp_target_optional" = 1 ]; then
      target_id=''
    else
      rb_target_present=1
    fi
  elif docker inspect "$target_name" >/dev/null 2>&1; then
    rb_target_present=1
  fi
  if [ "$rb_target_present" = 1 ]; then
    case "$phase" in
      reconcile-pending|reconciled|deployed|handoff-prepared|handoff-stopped|handoff-detaching|handed-off|rolled-back) ;;
      *) fail 'Target container already exists before offline migration completed; preserve state and inspect' ;;
    esac
    if [ "$has_target_mount_sources" = 0 ]; then
      [ "$(docker image inspect --format '{{.Id}}' "$image_id")" = "$image_id" ] || fail 'Pinned target image is not locally available; restore that exact image'
      probe_daemon_bind_sources resume
      has_target_mount_sources=1
      check_state_dir_isolation
    fi
    target_identity
    read_restart_policy "$target_id"
    if [ "$resolved_restart_policy" = always ]; then
      docker update --restart no "$target_id" >/dev/null || fail 'Failed to clear restart policy on target container during rollback'
    fi
    if [ "$(inspect "$target_id" '{{.State.Running}}')" = true ]; then
      docker stop --time 150 "$target_id" >/dev/null
    fi
    [ "$(inspect "$target_id" '{{.State.Running}}')" = false ] || fail 'Target container did not stop cleanly'
  fi

  # Stop any unrecorded operation-labeled container (e.g. interrupted between compose up --no-start and write_state).
  op_all_ids="$(docker ps -aq --filter "label=dev.cpamp.upgrade.operation=$operation")" ||
    fail 'Failed to query operation containers during rollback'
  while IFS= read -r op_cid; do
    [ -n "$op_cid" ] || continue
    op_full_cid="$(inspect "$op_cid" '{{.Id}}')" || fail "Failed to inspect operation container $op_cid during rollback"
    [ "$(label "$op_full_cid" dev.cpamp.upgrade.operation)" = "$operation" ] ||
      fail "Operation container $op_full_cid lacks matching operation label"
    if [ "$has_handoff_keys" = 1 ] && [ "$op_full_cid" != "$target_id" ]; then
      verify_handoff_rollback_member "$op_full_cid"
    fi
    read_restart_policy "$op_full_cid"
    if [ "$resolved_restart_policy" = always ] ||
       { [ "$has_handoff_keys" = 1 ] && [ "$op_full_cid" != "$target_id" ] && [ "$resolved_restart_policy" != no ]; }; then
      docker update --restart no "$op_full_cid" >/dev/null || fail "Failed to clear restart policy on $op_full_cid"
    fi
    if [ "$(inspect "$op_full_cid" '{{.State.Running}}')" = true ]; then
      docker stop --time 150 "$op_full_cid" >/dev/null || fail "Failed to stop operation container $op_full_cid"
    fi
    [ "$(inspect "$op_full_cid" '{{.State.Running}}')" = false ] || fail "Operation container $op_full_cid did not stop cleanly"
  done <<< "$op_all_ids"

  remaining_op_running="$(docker ps -q --filter "label=dev.cpamp.upgrade.operation=$operation")" ||
    fail 'Failed to verify zero running v2 containers during rollback'
  [ -z "$remaining_op_running" ] ||
    fail "Refusing to restart original service while v2 container(s) remain running: $remaining_op_running"
  if [ "$has_handoff_keys" = 1 ]; then
    precheck_handoff_rollback
    require_no_target_bind_holders -q
  fi
  # Persist the no-resume boundary before an original service can write again.
  handoff_backfill_active=0; phase=rolled-back; write_state
  restore_always_restart_policies
  if [ "$mode" = managed ] && [ "$cpa_running" = true ] && [ "$(inspect "$cpa_id" '{{.State.Running}}')" != true ]; then
    docker start "$cpa_id" >/dev/null
  fi
  if [ "$manager_running" = true ] && [ "$(inspect "$manager_id" '{{.State.Running}}')" != true ]; then
    docker start "$manager_id" >/dev/null
  fi
  verify_original_stopped_posture recorded_only
  verify_original_restart_policies exact_recorded
  say 'Original objects restarted only if previously running. Do not resume migration after original writes; use a new qualified operation.'
  if [ "$target_topology" = single-bind-data ]; then
    say "Target data directory: $target_data_dir"
    say "Backup volume: $backup_volume"
  else
    say "Target volume: $target_volume"
    say "Backup volume: $backup_volume"
    say "Runtime volume: $runtime_volume"
  fi
  exit 0
fi
[ "$phase" != rolled-back ] || fail 'Original service may have written after rollback; this migration cannot resume'
validate_handoff_files_and_project() {
  materialize_standalone_compose_file=0
  local_default_compose="$(cd -- "$(dirname -- "$0")/.." && pwd -P)/docker-compose.bind.yml"
  [ -f "$local_default_compose" ] && [ ! -L "$local_default_compose" ] || local_default_compose="$(pwd -P)/docker-compose.bind.yml"
  if [ "$has_handoff_keys" = 1 ]; then
    handoff_compose_file="$(resolve_non_symlink_file_path 'Recorded Compose file' "$handoff_compose_file")" || exit 1
    handoff_env_file="$(resolve_non_symlink_file_path 'Recorded Compose env file' "$handoff_env_file")" || exit 1
    if [ -n "$req_compose_file" ]; then
      req_compose_file="$(resolve_non_symlink_file_path '--compose-file' "$req_compose_file")" || exit 1
      [ "$req_compose_file" = "$handoff_compose_file" ] || fail 'Conflicting --compose-file for in-progress Compose handoff'
    fi
    if [ -n "$req_compose_project" ]; then
      [ "$req_compose_project" = "$handoff_project" ] || fail 'Conflicting --compose-project for in-progress Compose handoff'
    fi
    if [ -n "$req_handoff_env_file" ]; then
      req_handoff_env_file="$(resolve_non_symlink_file_path '--handoff-env-file' "$req_handoff_env_file")" || exit 1
      [ "$req_handoff_env_file" = "$handoff_env_file" ] || fail 'Conflicting --handoff-env-file for in-progress Compose handoff'
    fi
  else
    if [ -n "$req_compose_file" ]; then
      handoff_compose_file="$(resolve_non_symlink_file_path '--compose-file' "$req_compose_file")" || exit 1
    elif [ -f "$local_default_compose" ] && [ ! -L "$local_default_compose" ]; then
      handoff_compose_file="$(resolve_non_symlink_file_path 'Default Compose file' "$local_default_compose")" || exit 1
    else
      handoff_compose_file="$(resolve_non_symlink_file_path 'Standalone default Compose file' "$state_dir/docker-compose.bind.yml")" || exit 1
      materialize_standalone_compose_file=1
    fi
    handoff_project="${req_compose_project:-cpamp-${manager_id:0:12}}"
    if [ -n "$req_handoff_env_file" ]; then
      handoff_env_file="$(resolve_non_symlink_file_path '--handoff-env-file' "$req_handoff_env_file")" || exit 1
    else
      handoff_env_file="$(resolve_non_symlink_file_path 'Default Compose env file' "$state_dir/compose.bind.env")" || exit 1
    fi
  fi
  validate_handoff_compose_file_path "$handoff_compose_file"
  if [ "$materialize_standalone_compose_file" = 1 ]; then
    if [ -e "$handoff_compose_file" ] || [ -L "$handoff_compose_file" ]; then
      verify_existing_canonical_bind_compose_file 'Standalone default Compose file' "$handoff_compose_file"
    fi
  else
    [ -f "$handoff_compose_file" ] && [ ! -L "$handoff_compose_file" ] ||
      fail "Compose bind file is missing or is a symlink: $handoff_compose_file"
    if [ "$has_handoff_keys" = 0 ] && [ "$handoff_compose_file" = "$(canonical_path "$state_dir")/docker-compose.bind.yml" ]; then
      verify_existing_canonical_bind_compose_file 'State directory Compose file' "$handoff_compose_file"
    fi
  fi
  [ ! -L "$handoff_env_file" ] || fail "Compose env file must not be a symlink: $handoff_env_file"
  validate_handoff_env_file_path "$handoff_env_file" "$has_handoff_keys"
}
cleanup_leftover_retired_target() {
  local leftover_target=''
  if [ -n "$target_id" ]; then
    leftover_target="$(docker ps -aq --filter "id=$target_id")" || fail 'Failed to query temporary upgrade container during handed-off cleanup'
    if [ -n "$leftover_target" ]; then
      [ "$(inspect "$target_id" '{{.State.Running}}')" = false ] || fail 'Temporary upgrade container must remain stopped during handed-off cleanup'
      docker container rm "$target_id" >/dev/null || fail 'Failed to remove temporary upgrade container'
    fi
    target_id=''
    write_state
  fi
}
verify_handed_off_compose_live() {
  verify_compose_container_identity "$handoff_container_id"
  if [ "$(inspect "$handoff_container_id" '{{.State.Running}}')" != true ]; then
    fail 'Handed-off Compose container is not running; start it with docker compose'
  fi
  wait_for_target_readiness "$handoff_container_id"
  [ "$ready" = 1 ] && [ "$ready_surface" = activated ] ||
    fail 'Handed-off Compose container is not ready'
  probe_external_cpa_from_container "$handoff_container_id" ||
    fail 'Handed-off Compose container cannot reach the configured external CPA endpoint or shared network'
}
print_handoff_summary() {
  local override_file
  override_file="$(compose_summary_override_path || compose_override_path_for_env)"
  say "Compose file: $handoff_compose_file"
  say "Compose override file: $override_file"
  say "Compose project: $handoff_project"
  say "Compose env file: $handoff_env_file"
  say "Compose container ID: $handoff_container_id"
  say "Target data directory: $target_data_dir"
  say "Storage ID: $target_storage_id"
  say "Backup volume: $backup_volume"
  print_compose_ps "$override_file"
  if [ -n "$inherited_env_names" ]; then
    say "Inherited environment variable names: $inherited_env_names"
    say 'Recreating with up -d requires supplying the original trusted values for these variables; they are not in the Compose env file.'
  fi
  say 'CPAMP_IMAGE is pinned to the immutable image ID. Use the in-app hot-update slots for routine CPAMP updates, not docker compose pull && up -d.'
  print_storage_layout managed
  printf 'Read-only upgrade inspection: bash %q --status --state-dir %q\n' "$0" "$state_dir"
}
perform_backfill_source_detach() {
  local existing_cid_match='' needs_remove=0 compose_cid='' override_file='' staged_override='' source_mount_entry=''
  handoff_backfill_active='0'
  override_file="$(resolve_non_symlink_file_path 'Compose override path' "$(compose_override_path_for_env)")" || exit 1
  [ ! -d "$override_file" ] || fail "Compose override path cannot be a directory: $override_file"
  staged_override="${override_file}.$$.detach-stage"
  [ ! -e "$staged_override" ] && [ ! -L "$staged_override" ] || fail "Unexpected staging Compose override file: $staged_override"
  staged_detach_override="$staged_override"
  write_handoff_override_content "$staged_override"
  build_handoff_compose_cmd "$staged_override"
  validate_handoff_compose_project_and_config "$staged_override"
  if [ "$phase" = handed-off ]; then
    phase=handoff-detaching
    write_state
  fi
  [ ! -L "$override_file" ] || fail "Compose override file must not be a symlink: $override_file"
  mv "$staged_override" "$override_file"
  staged_detach_override=''
  [ ! -L "$override_file" ] || fail "Compose override file became a symlink: $override_file"
  build_handoff_compose_cmd "$override_file"
  if [ -n "$handoff_container_id" ]; then
    existing_cid_match="$(docker ps -aq --filter "id=$handoff_container_id")" ||
      fail 'Failed to query handed-off Compose container during backfill source detach'
    if [ -z "$existing_cid_match" ]; then
      handoff_container_id=''
      write_state
    else
      source_mount_entry="$(mount_at "$handoff_container_id" /upgrade/source)" ||
        fail 'Failed to inspect Compose container mounts during backfill source detach'
      if [ -n "$source_mount_entry" ]; then
        needs_remove=1
      else
        env_scalar_value 'Compose CPAMP_BACKFILL_READER_SOCKET' "$handoff_container_id" CPAMP_BACKFILL_READER_SOCKET
        if [ "$resolved_env_defined" = 1 ] && [ -n "$resolved_env_value" ]; then
          needs_remove=1
        fi
      fi
      if [ "$needs_remove" = 1 ]; then
        docker update --restart no "$handoff_container_id" >/dev/null
        if [ "$(inspect "$handoff_container_id" '{{.State.Running}}')" = true ]; then
          docker stop --time 150 "$handoff_container_id" >/dev/null
        fi
        [ "$(inspect "$handoff_container_id" '{{.State.Running}}')" = false ] ||
          fail 'Handed-off Compose container did not stop cleanly for backfill source detach'
        docker container rm "$handoff_container_id" >/dev/null
        handoff_container_id=''
        write_state
      fi
    fi
  fi
  if [ -z "$handoff_container_id" ]; then
    compose_cid="$(run_handoff_compose "${compose_cmd[@]}" ps -aq cpamp)"
    if [ -z "$compose_cid" ]; then
      run_handoff_compose_with_inherited_env "${compose_cmd[@]}" up --no-deps --no-build --no-start cpamp >/dev/null
      compose_cid="$(run_handoff_compose "${compose_cmd[@]}" ps -aq cpamp)"
    fi
    [[ "$compose_cid" =~ ^[a-f0-9]{64}$ ]] ||
      fail "Docker Compose did not return a valid single container ID for cpamp (got: ${compose_cid:-empty})"
    verify_compose_container_identity "$compose_cid"
    handoff_container_id="$compose_cid"
    write_state
  else
    compose_cid="$handoff_container_id"
    verify_compose_container_identity "$compose_cid"
  fi
  if [ "$(inspect "$compose_cid" '{{.State.Running}}')" != true ]; then
    docker start "$compose_cid" >/dev/null
  fi
  [ "$(docker inspect --format '{{.Id}}|{{.State.Running}}' "$compose_cid")" = "$compose_cid|true" ] ||
    fail 'Verified detached Compose container is not running'
  wait_for_target_readiness "$handoff_container_id"
  [ "$ready" = 1 ] && [ "$ready_surface" = activated ] ||
    fail 'Detached Compose-managed v2 container did not become active; inspect container logs and re-run --detach-backfill-source'
  probe_external_cpa_from_container "$handoff_container_id" ||
    fail 'Detached Compose-managed v2 container is not reachable from external CPA network or upstream endpoint'
  phase=handed-off
  write_state
}
detach_handed_off_backfill_source() {
  [ "$target_topology" = single-bind-data ] && [ "$manifest_version" = 2 ] ||
    fail 'Backfill source detach is supported only for --target-data-dir (single-bind-data) operations'
  case "$phase" in
    handed-off|handoff-detaching) ;;
    *) fail "Backfill source detach requires handed-off phase (current phase: $phase)" ;;
  esac
  docker compose version >/dev/null 2>&1 || fail 'Docker Compose v2 CLI (docker compose) is required'
  [ "$(docker image inspect --format '{{.Id}}' "$image_id")" = "$image_id" ] ||
    fail 'Pinned target image is not locally available; restore that exact image'
  check_source_identity
  verify_original_stopped_posture active_upgrade
  verify_original_restart_policies neutralized
  validate_target_data_dir_ready "$target_data_dir" 0
  validate_handoff_files_and_project
  cleanup_leftover_retired_target
  if [ "$phase" = handed-off ]; then
    if [ "${handoff_backfill_active:-0}" = 0 ]; then
      verify_handed_off_compose_live
      say 'Backfill source mount is already detached.'
      print_handoff_summary
      exit 0
    fi
    verify_compose_container_identity "$handoff_container_id"
    [ "$(inspect "$handoff_container_id" '{{.State.Running}}')" = true ] ||
      fail 'Handed-off Compose container is not running; start it with docker compose before detaching backfill source'
    query_container_upgrade_status_json "$handoff_container_id" 'backfill source detach'
    parse_upgrade_status_backfill "$queried_status_json"
    [ "$backfill_present" = 1 ] && [ "$backfill_status" = completed ] && [ "$backfill_can_remove" = 1 ] ||
      fail "Cannot detach backfill source mount yet: historical backfill status is '${backfill_status:-absent}' (canRemoveSourceMount=$backfill_can_remove); wait until status is completed with canRemoveSourceMount=true"
    probe_external_cpa_from_container "$handoff_container_id" ||
      fail 'Cannot verify CPA routing and reachability before detaching backfill source mount'
  fi
  perform_backfill_source_detach
  ui_origin="$(resolve_ui_origin)"
  say 'Detached completed historical backfill source mount; Compose service now runs with clean /data mount.'
  say "Management console: ${ui_origin}${active_control_path}"
  print_handoff_summary
  exit 0
}
if [ "$detach_backfill_source" = 1 ]; then
  detach_handed_off_backfill_source
fi
if [ "$handoff_compose" = 1 ]; then
  [ "$target_topology" = single-bind-data ] && [ "$manifest_version" = 2 ] ||
    fail 'Compose handoff is supported only for --target-data-dir (single-bind-data) operations; use bin/cpamp-docker-storage.sh migrate for volume deployments'
  case "$phase" in
    deployed|handoff-prepared|handoff-stopped|handoff-detaching|handed-off) ;;
    *) fail "Upgrade must reach deployed phase before Compose handoff (current phase: $phase)" ;;
  esac
  docker compose version >/dev/null 2>&1 || fail 'Docker Compose v2 CLI (docker compose) is required for Compose handoff'
  [ "$(docker image inspect --format '{{.Id}}' "$image_id")" = "$image_id" ] || fail 'Pinned target image is not locally available; restore that exact image'
  check_source_identity
  verify_original_stopped_posture active_upgrade
  verify_original_restart_policies neutralized
  validate_target_data_dir_ready "$target_data_dir" 0
  validate_handoff_files_and_project

  if [ "$phase" = handoff-detaching ]; then
    cleanup_leftover_retired_target
    perform_backfill_source_detach
    ui_origin="$(resolve_ui_origin)"
    say 'Compose handoff is complete and completed backfill source mount has been detached.'
    say "Management console: ${ui_origin}${active_control_path}"
    print_handoff_summary
    exit 0
  fi

  if [ "$phase" = handed-off ]; then
    cleanup_leftover_retired_target
    if [ "${handoff_backfill_active:-0}" = 1 ]; then
      verify_compose_container_identity "$handoff_container_id"
      if [ "$(inspect "$handoff_container_id" '{{.State.Running}}')" != true ]; then
        fail 'Handed-off Compose container is not running; start it with docker compose'
      fi
      query_container_upgrade_status_json "$handoff_container_id" 'Compose handoff'
      parse_upgrade_status_backfill "$queried_status_json"
      [ "$backfill_present" = 1 ] ||
        fail 'Deferred upgrade status is missing historicalBackfill metadata; inspect upgrade status before Compose handoff'
      if [ "$backfill_status" = failed ]; then
        fail 'Deferred historical backfill entered terminal failed state; inspect cpamp upgrade status and container logs'
      fi
      if [ "$backfill_can_remove" = 1 ]; then
        probe_external_cpa_from_container "$handoff_container_id" ||
          fail 'Cannot verify CPA routing and reachability before detaching backfill source mount'
        perform_backfill_source_detach
        ui_origin="$(resolve_ui_origin)"
        say 'Compose handoff is complete and completed backfill source mount has been detached.'
        say "Management console: ${ui_origin}${active_control_path}"
        print_handoff_summary
        exit 0
      fi
      wait_for_target_readiness "$handoff_container_id"
      [ "$ready" = 1 ] && [ "$ready_surface" = activated ] ||
        fail 'Handed-off Compose container is not ready'
      probe_external_cpa_from_container "$handoff_container_id" ||
        fail 'Handed-off Compose container cannot reach the configured external CPA endpoint or shared network'
      say 'Compose handoff is already complete (deferred historical backfill active).'
      say "Historical backfill status: ${backfill_status:-unknown}"
      print_handoff_summary
      printf 'Once backfill completes, detach the legacy source mount: bash %q --state-dir %q --detach-backfill-source\n' "$0" "$state_dir"
      exit 0
    fi
    verify_handed_off_compose_live
    say 'Compose handoff is already complete.'
    print_handoff_summary
    exit 0
  fi

  handoff_confirmed=0
  handoff_prevalidated=0
  if [ "$phase" = deployed ]; then
    target_identity
    [ "$(inspect "$target_id" '{{.State.Running}}')" = true ] ||
      fail 'Upgrade target container is not running; resume normal upgrade first before Compose handoff'
    query_container_upgrade_status_json "$target_id" 'Compose handoff'
    handoff_status_json="$queried_status_json"
    handoff_status_err="$queried_status_err"
    parse_upgrade_status_backfill "$handoff_status_json"
    if [ "$status_recorded" != 1 ] || [ "$status_op_present" != 1 ] || [ "$status_op_stage" != complete ] || [ "$status_routing_committed" != 1 ]; then
      if [ -n "$handoff_status_err" ]; then
        fail "Upgrade has not completed reconciliation and activation yet; finish in the Upgrade UI before Compose handoff ($handoff_status_err)"
      fi
      fail 'Upgrade has not completed reconciliation and activation yet; finish in the Upgrade UI before Compose handoff'
    fi
    next_handoff_backfill_active='0'
    if [ "$history_mode" = deferred ]; then
      [ "$backfill_present" = 1 ] ||
        fail 'Deferred upgrade status is missing historicalBackfill metadata; inspect upgrade status before Compose handoff'
      if [ "$backfill_status" = failed ]; then
        fail 'Deferred historical backfill is in failed state; inspect upgrade status and logs before Compose handoff'
      elif [ "$backfill_can_remove" = 1 ]; then
        next_handoff_backfill_active='0'
      else
        next_handoff_backfill_active='1'
      fi
    else
      if [ "$backfill_present" = 1 ] && { [ "$backfill_status" != completed ] || [ "$backfill_can_remove" != 1 ]; }; then
        fail "Full-mode upgrade unexpectedly has incomplete deferred historical backfill (status: ${backfill_status:-unknown})"
      fi
    fi
    run_storage_check_probe "$target_data_dir" expect-storage-id "$target_storage_id"
    probe_external_cpa_from_container "$target_id" || fail 'Cannot verify CPA routing and reachability before Compose handoff'
    if [ "$next_handoff_backfill_active" = 1 ]; then
      say "Deferred historical backfill status is '${backfill_status}'; Compose handoff will keep $source_type:$source_source mounted read-only at /upgrade/source."
    fi
    confirm 'Type HANDOFF to stop the temporary upgrade container and hand off to Docker Compose:' HANDOFF
    handoff_confirmed=1
    handoff_backfill_active="$next_handoff_backfill_active"
    write_handoff_env_and_override "$has_handoff_keys"
    build_handoff_compose_cmd
    validate_handoff_compose_project_and_config
    has_handoff_keys=1
    handoff_container_id=''
    phase=handoff-prepared
    write_state
    handoff_prevalidated=1
  fi

  if [ "$phase" = handoff-prepared ]; then
    [ "$handoff_confirmed" = 1 ] || { confirm 'Type HANDOFF to stop the temporary upgrade container and hand off to Docker Compose:' HANDOFF; handoff_confirmed=1; }
    if [ "$handoff_prevalidated" != 1 ]; then
      target_identity
      write_handoff_env_and_override "$has_handoff_keys"
      build_handoff_compose_cmd
      validate_handoff_compose_project_and_config
    fi
    target_running="$(inspect "$target_id" '{{.State.Running}}')" || fail 'Cannot inspect upgrade container before handoff'
    case "$target_running" in
      true)
        if [ "$handoff_prevalidated" != 1 ]; then
          probe_external_cpa_from_container "$target_id" || fail 'Cannot verify CPA routing and reachability before stopping upgrade container'
        fi ;;
      false) ;; *) fail 'Unknown upgrade container state' ;;
    esac
    docker update --restart no "$target_id" >/dev/null
    if [ "$target_running" = true ]; then
      docker stop --time 150 "$target_id" >/dev/null
    fi
    [ "$(inspect "$target_id" '{{.State.Running}}')" = false ] || fail 'Upgrade container did not stop cleanly for Compose handoff'
    phase=handoff-stopped
    write_state
    handoff_prevalidated=2
  fi

  if [ "$phase" = handoff-stopped ]; then
    if [ "$handoff_prevalidated" != 2 ]; then
      if [ -n "$target_id" ] && docker inspect "$target_id" >/dev/null 2>&1; then
        target_identity
        [ "$(inspect "$target_id" '{{.State.Running}}')" = false ] || fail 'Upgrade container must remain stopped during Compose handoff'
      fi
      [ -f "$handoff_env_file" ] && [ ! -L "$handoff_env_file" ] || fail "Missing Compose env file: $handoff_env_file"
      write_handoff_env_and_override "$has_handoff_keys"
      build_handoff_compose_cmd
      validate_handoff_compose_project_and_config
    fi
    if [ -z "$handoff_container_id" ]; then
      run_handoff_compose_with_inherited_env "${compose_cmd[@]}" up --no-deps --no-build --no-start cpamp >/dev/null
      compose_cid="$(run_handoff_compose "${compose_cmd[@]}" ps -aq cpamp)"
      [[ "$compose_cid" =~ ^[a-f0-9]{64}$ ]] || fail "Docker Compose did not return a valid single container ID for cpamp (got: ${compose_cid:-empty})"
      verify_compose_container_identity "$compose_cid"
      handoff_container_id="$compose_cid"
      write_state
    else
      compose_cid="$handoff_container_id"
      verify_compose_container_identity "$compose_cid"
    fi
    if [ "$(inspect "$compose_cid" '{{.State.Running}}')" != true ]; then
      docker start "$compose_cid" >/dev/null
    fi
    [ "$(docker inspect --format '{{.Id}}|{{.State.Running}}' "$compose_cid")" = "$compose_cid|true" ] || fail 'Verified Compose container is not running'
    wait_for_target_readiness "$handoff_container_id"
    [ "$ready" = 1 ] && [ "$ready_surface" = activated ] ||
      fail 'Compose-managed v2 container did not become active; inspect container logs and re-run --handoff-compose'
    probe_external_cpa_from_container "$handoff_container_id" ||
      fail 'Compose-managed v2 container is not reachable from external CPA network or upstream endpoint'
    # Checkpoint handed-off BEFORE removing the retired temporary upgrade container.
    phase=handed-off
    write_state
    if [ -n "$target_id" ]; then
      cleanup_target_match="$(docker ps -aq --filter "id=$target_id")" || fail 'Failed to query temporary upgrade container during cleanup'
      if [ -n "$cleanup_target_match" ]; then
        [ "$(inspect "$target_id" '{{.State.Running}}')" = false ] || fail 'Temporary upgrade container must remain stopped before removal'
        docker container rm "$target_id" >/dev/null
      fi
      target_id=''
      write_state
    fi
    ui_origin="$(resolve_ui_origin)"
    say 'Compose handoff complete: v2 service is now managed by Docker Compose.'
    say "Management console: ${ui_origin}${active_control_path}"
    print_handoff_summary
    if [ "${handoff_backfill_active:-0}" = 1 ]; then
      say 'Deferred historical backfill is active; legacy source remains mounted read-only at /upgrade/source.'
      printf 'Once backfill completes, detach the legacy source mount: bash %q --state-dir %q --detach-backfill-source\n' "$0" "$state_dir"
    fi
    exit 0
  fi
fi
case "$phase" in
  handoff-prepared|handoff-stopped)
    fail 'Compose handoff is already in progress; use --status with the same --state-dir for read-only inspection, --handoff-compose to complete handoff, or --rollback for recovery' ;;
  handoff-detaching)
    fail 'Backfill source detach is already in progress; use --status with the same --state-dir for read-only inspection, --detach-backfill-source or --handoff-compose to complete detach, or --rollback for recovery' ;;
  handed-off)
    fail 'Upgrade has already handed off to Docker Compose; use --status with the same --state-dir for read-only inspection, or --rollback for recovery' ;;
esac
if [ "$resume" = 0 ]; then
  confirm 'Type UPGRADE to stop the identified Manager and prepare the new deployment:' UPGRADE
  confirm_cpa_stop_import
  if [[ ! "$image" =~ ^sha256:[a-f0-9]{64}$ ]]; then
    say "Prefetching explicit image $image before stopping any source service."
    docker pull "$image"
  fi
  image_ref="$image"; image_id="$(docker image inspect --format '{{.Id}}' "$image")"
  image_version="$(image_label "$image_id" org.opencontainers.image.version)"; image_revision="$(image_label "$image_id" org.opencontainers.image.revision)"
  [[ "$image_id" =~ ^sha256:[a-f0-9]{64}$ ]] || fail 'Image has no immutable content identity'
  [[ "$image_version" =~ $v2_release_re ]] || fail 'Image must identify a v2 Manager release'
  [[ "$image_revision" =~ ^[a-f0-9]{40}$ ]] || fail 'Image lacks a full source revision'
  if [ -n "$extra_network" ]; then
    resolve_extra_network "$extra_network"
    extra_network="$resolved_extra_network"
  fi
  [ "$(docker image inspect --format '{{.Id}}' "$image_id")" = "$image_id" ] || fail 'Pinned target image is not locally available; restore that exact image'
  verify_managed_image_has_cpa "$image_id"
  check_source_identity
  verify_original_stopped_posture recorded_only
  verify_original_restart_policies exact_recorded
  mkdir -m 700 "$state_dir" || fail "State directory already exists; pass that exact --state-dir without conflicting discovery flags to resume: $state_dir"
  state_dir_uncommitted=1
  acquire_state_lock
  probe_daemon_bind_sources init
  has_target_mount_sources=1
  check_state_dir_isolation
  ensure_scratch_dir_ready
  write_state
else
  if [ -n "$extra_network" ]; then
    resolve_extra_network "$extra_network"
    extra_network="$resolved_extra_network"
  fi
  [ "$(docker image inspect --format '{{.Id}}' "$image_id")" = "$image_id" ] || fail 'Pinned target image is not locally available; restore that exact image'
  target_exists=0
  if [ -n "$target_id" ] || docker inspect "$target_name" >/dev/null 2>&1; then
    target_exists=1
  fi
  if [ "$target_exists" = 0 ] && [ "$mode" = managed ] && [ "$cpa_stop_import_authorized" != 1 ]; then
    confirm_cpa_stop_import
    persist_public_host_update=1
  fi
  if [ "$persist_public_host_update" = 1 ]; then write_state; fi
fi
if [ "$resume" = 0 ]; then
  target_exists=0
  if [ -n "$target_id" ] || docker inspect "$target_name" >/dev/null 2>&1; then
    target_exists=1
  fi
fi
if [ "$target_exists" = 1 ]; then
  case "$phase" in
    reconcile-pending|reconciled|deployed) ;;
    *) fail 'Target container already exists before offline migration completed; preserve state and inspect' ;;
  esac
  need_manifest_sync=0
  if [ "$has_target_mount_sources" = 0 ]; then
    probe_daemon_bind_sources resume
    has_target_mount_sources=1
    check_state_dir_isolation
    need_manifest_sync=1
  fi
  target_identity
  if [ "$phase" != deployed ] || [ "$need_manifest_sync" = 1 ]; then
    phase=deployed; write_state
  fi
  ensure_networks
  verify_original_stopped_posture active_upgrade
  verify_original_restart_policies transition_allowed
  neutralize_always_restart_policies
  verify_original_restart_policies neutralized
  verify_original_stopped_posture active_upgrade
  docker start "$target_id" >/dev/null
else
  [ "$phase" != deployed ] && [ -z "$target_id" ] || fail 'Recorded target disappeared; preserve v2 volumes and recover the original deployment, do not repeat migration'
  [ "$mode" != managed ] || [ "$cpa_stop_import_authorized" = 1 ] || fail 'Managed mode requires explicit CPA stop/import authorization'
  check_source_identity
  if [ "$phase" = prepared ]; then
    if [ "$resume" = 1 ]; then
      verify_managed_image_has_cpa "$image_id"
    fi
    estimate_volume_source_size_prestop "$image_id"
    if [ "$target_topology" = single-bind-data ]; then
      if [ "$resume" = 1 ]; then
        saved_daemon_data_src="$target_data_daemon_source"
        probe_daemon_bind_sources resume
        has_target_mount_sources=1
        [ -z "$saved_daemon_data_src" ] || [ "$target_data_daemon_source" = "$saved_daemon_data_src" ] ||
          fail 'Daemon bind mount source for target data directory changed across resume'
        check_state_dir_isolation
      fi
      if [ -n "$target_storage_id" ]; then
        validate_target_data_dir_ready "$target_data_dir" 0
        run_storage_check_probe "$target_data_dir" require-empty-or-self-init "$target_storage_id"
      else
        validate_target_data_dir_ready "$target_data_dir" 1
        if [ "$resume" = 1 ]; then
          run_storage_check_probe "$target_data_dir" require-empty
        fi
      fi
    fi
    verify_original_stopped_posture recorded_only
    verify_original_restart_policies transition_allowed
    neutralize_always_restart_policies
    if [ "$manager_running" = true ] && [ "$(inspect "$manager_id" '{{.State.Running}}')" = true ]; then
      docker stop --time 150 "$manager_id" >/dev/null
    fi
    [ "$(inspect "$manager_id" '{{.State.Running}}')" = false ] || fail 'Original Manager did not stop cleanly'
    if [ "$mode" = managed ]; then
      if [ "$cpa_running" = true ] && [ "$(inspect "$cpa_id" '{{.State.Running}}')" = true ]; then
        docker stop --time 150 "$cpa_id" >/dev/null
      fi
      [ "$(inspect "$cpa_id" '{{.State.Running}}')" = false ] || fail 'Original CPA did not stop cleanly'
    fi
    verify_original_stopped_posture active_upgrade
    verify_original_restart_policies neutralized
    phase=stopped; write_state
  else
    verify_original_stopped_posture active_upgrade
    verify_original_restart_policies transition_allowed
    neutralize_always_restart_policies
    verify_original_restart_policies neutralized
    verify_original_stopped_posture active_upgrade
  fi
  assert_distinct_operation_volumes
  scratch_mount=(); scratch_args=()
  if [ -n "$scratch_dir" ]; then
    ensure_scratch_dir_ready
    scratch_mount=(--mount "type=bind,src=$scratch_dir,dst=/upgrade/scratch")
    scratch_args=(--scratch-dir /upgrade/scratch)
  fi
  if [ "$target_topology" = single-bind-data ]; then
    validate_target_data_dir_ready "$target_data_dir" 0
    if [ "$phase" = stopped ]; then
      if [ -z "$target_storage_id" ]; then
        target_storage_id="$(generate_storage_id)" || exit 1
        write_state
      fi
      run_storage_check_probe "$target_data_dir" require-empty-or-self-init "$target_storage_id"
    else
      [ -n "$target_storage_id" ] || fail 'Resumed single-bind-data manifest lacks recorded target_storage_id'
      run_storage_check_probe "$target_data_dir" expect-storage-id "$target_storage_id"
    fi
    ensure_volume "$backup_volume"
    common=(--rm --no-healthcheck --network none --user 0:0 --mount "$(mount_arg "$source_type" "$source_source" /upgrade/source ,readonly)" --mount "type=bind,src=$target_data_dir,dst=/data" --mount "type=volume,src=$backup_volume,dst=/upgrade/backup" ${scratch_mount[@]+"${scratch_mount[@]}"} --env USAGE_DB_PATH=/data/usage.sqlite --env CPAMP_DATA_KEY_PATH=/data/data.key --entrypoint /usr/local/bin/cpamp "$image_id")
  else
    ensure_volume "$target_volume"; ensure_volume "$backup_volume"; ensure_volume "$runtime_volume"
    common=(--rm --no-healthcheck --network none --user 0:0 --mount "$(mount_arg "$source_type" "$source_source" /upgrade/source ,readonly)" --mount "type=volume,src=$target_volume,dst=/data" --mount "type=volume,src=$backup_volume,dst=/upgrade/backup" ${scratch_mount[@]+"${scratch_mount[@]}"} --env USAGE_DB_PATH=/data/usage.sqlite --env CPAMP_DATA_KEY_PATH=/data/data.key --entrypoint /usr/local/bin/cpamp "$image_id")
  fi
  version_args=(); [ -z "$source_version" ] || version_args=(--source-version "$source_version")
  history_args=()
  if [ "$history_mode" = deferred ]; then
    history_args=(--history-mode deferred)
    [ -z "$hot_window" ] || history_args+=(--hot-window "$hot_window")
  fi
  # No acknowledgement flags: any decision belongs to the authenticated UI.
  if [ "$phase" = stopped ]; then
    say '[Upgrade] Original Manager stopped. Running offline preflight...'
    docker run "${common[@]}" upgrade preflight --legacy /upgrade/source --target-dir /data --bundle /upgrade/backup/bundle ${scratch_args[@]+"${scratch_args[@]}"} ${version_args[@]+"${version_args[@]}"} ${history_args[@]+"${history_args[@]}"}
    phase=preflighted; write_state
  fi
  say '[Upgrade] Preflight ready. Running offline copy-in and backup verification (live progress streams to stderr)...'
  docker run "${common[@]}" upgrade run --legacy /upgrade/source --target /data --bundle /upgrade/backup/bundle ${scratch_args[@]+"${scratch_args[@]}"} ${version_args[@]+"${version_args[@]}"} ${history_args[@]+"${history_args[@]}"}
  if [ "$phase" = preflighted ]; then phase=copied-in; write_state; fi
  say '[Upgrade] Copy-in finished. Running offline reconciliation...'
  reconcile_code=0
  reconcile_json="$(docker run "${common[@]}" upgrade reconcile --legacy /upgrade/source --target /data --bundle /upgrade/backup/bundle ${scratch_args[@]+"${scratch_args[@]}"} ${version_args[@]+"${version_args[@]}"} --json)" || reconcile_code=$?
  reconcile_error_code=''
  reconcile_code_re='"errorCode"[[:space:]]*:[[:space:]]*"([^"]+)"'
  reconcile_ready_re='"ready"[[:space:]]*:[[:space:]]*true'
  reconcile_recorded_true_re='"recorded"[[:space:]]*:[[:space:]]*true'
  reconcile_recorded_false_re='"recorded"[[:space:]]*:[[:space:]]*false'
  if [[ "$reconcile_json" =~ $reconcile_code_re ]]; then
    reconcile_error_code="${BASH_REMATCH[1]}"
  fi
  if [ "$reconcile_code" -eq 0 ]; then
    [[ "$reconcile_json" =~ $reconcile_ready_re ]] &&
      [[ "$reconcile_json" =~ $reconcile_recorded_true_re ]] &&
      [ -z "$reconcile_error_code" ] ||
      fail 'Reconcile returned exit 0 without a recorded ready report; originals remain stopped, inspect before resuming'
    phase=reconciled; write_state
  elif [ "$reconcile_code" -eq 1 ] &&
       [ "$reconcile_error_code" = upgrade_reconcile_mismatch ] &&
       [[ "$reconcile_json" =~ $reconcile_ready_re ]] &&
       [[ "$reconcile_json" =~ $reconcile_recorded_false_re ]]; then
    say 'Reconciliation requires a recorded decision (upgrade_reconcile_mismatch). Opening Upgrade-only UI; no gaps have been silently accepted.'
    phase=reconcile-pending; write_state
  else
    fail "Reconcile refused (${reconcile_error_code:-exit $reconcile_code}); originals remain stopped, resume the same state after correction"
  fi
  if [ "$has_target_mount_sources" = 0 ]; then
    probe_daemon_bind_sources resume
    has_target_mount_sources=1
    check_state_dir_isolation
    write_state
  fi
  publish_args=()
  if [ "${host_ips:-*}" = '*' ]; then
    publish_args=(--publish "$host_port:18317")
  else
    IFS=, read -r -a publish_ip_list <<< "$host_ips"
    for publish_ip in "${publish_ip_list[@]}"; do
      [[ "$publish_ip" != *:* ]] || publish_ip="[$publish_ip]"
      publish_args+=(--publish "${publish_ip}:$host_port:18317")
    done
  fi
  extra_env_args=()
  [ -z "$manager_tz" ] || extra_env_args+=(--env "TZ=$manager_tz")
  if [ -n "$inherited_env_names" ]; then
    IFS=, read -r -a create_inherited_list <<< "$inherited_env_names"
    for inherited_name in "${create_inherited_list[@]}"; do
      env_scalar_value "--inherit-env $inherited_name" "$manager_id" "$inherited_name"
      [ "$resolved_env_defined" = 1 ] || fail "Original Manager no longer defines --inherit-env variable: $inherited_name"
      extra_env_args+=(--env "$inherited_name=$resolved_env_value")
    done
  fi
  build_target_mounts
  deployment=(create --name "$target_name" --label "dev.cpamp.upgrade.operation=$operation" --restart unless-stopped --stop-timeout 150
    "${publish_args[@]}" "${target_mount_args[@]}"
    --env CPAMP_UPGRADE_WORKER_SOCKET=/run/cpamp-upgrade/worker.sock --env CPAMP_UPGRADE_SOURCE_ROOT=/upgrade/source
    --add-host host.docker.internal:host-gateway)
  if [ "$history_mode" = deferred ]; then
    deployment+=(--env CPAMP_BACKFILL_READER_SOCKET=/run/cpamp-backfill/reader.sock)
  fi
  if [ "$mode" = managed ]; then
    deployment+=(--env CPAMP_UPGRADE_CPA_ROOT=/upgrade/cpa)
    if [ -n "$cpa_auth_source" ]; then deployment+=(--env CPAMP_UPGRADE_CPA_AUTH_ROOT=/upgrade/auths); fi
  fi
  [ -z "$cpa_version" ] || deployment+=(--env "CPAMP_UPGRADE_CPA_VERSION=$cpa_version")
  [ -z "$public_origin" ] || deployment+=(--env "CPAMP_PUBLIC_ORIGIN=$public_origin")
  if [ "$target_topology" = single-bind-data ]; then
    deployment+=(--env "CPAMP_STORAGE_ID=$target_storage_id")
  fi
  if [ "${#extra_env_args[@]}" -gt 0 ]; then
    deployment+=("${extra_env_args[@]}")
  fi
  IFS=, read -r -a attach_networks <<< "$networks"
  deployment+=(--network "${attach_networks[0]}" "$image_id")
  created_id="$(docker "${deployment[@]}")"
  [[ "$created_id" =~ ^[a-f0-9]{64}$ ]] || fail 'Docker create did not return a valid container identity'
  target_id="$created_id"; phase=deployed; write_state
  target_identity
  ensure_networks
  docker start "$target_id" >/dev/null
fi
# Bounded readiness observation, not an operation retry. No admin key is needed.
wait_for_target_readiness "$target_id"
[ "$ready" = 1 ] || fail 'Target UI or committed canonical management route is not ready; inspect only this target container and re-run the same --state-dir. No automatic rollback was attempted'
ui_origin="$(resolve_ui_origin)"
if [ "$ready_surface" = activated ]; then
  say 'Upgrade complete: v2 service is active (Upgrade-only bootstrap UI is retired).'
  say "Management console: ${ui_origin}${active_control_path}"
  say 'Authenticate with your Manager admin key.'
else
  say "Upgrade UI: $ui_origin/.well-known/cpamp-bootstrap/ui"
  say 'Authenticate with your existing Manager admin key. Complete reconciliation, choose CPA mode/plugins, verify and activate in the UI.'
  if [ "$mode" = external ]; then
    say 'External CPA stays running. Existing Docker DNS networks and host.docker.internal are retained. If the copied CPA URL uses localhost/127.0.0.1, choose a reachable external URL in the UI; that address now names the new container.'
  else
    say 'Original CPA is stopped for a stable managed import. The external alternative requires a separately running reachable CPA; original objects remain available for explicit recovery.'
  fi
fi
if [ "$target_topology" = single-bind-data ]; then
  say "Target data directory: $target_data_dir"
  say "Storage ID: $target_storage_id"
  say "Backup volume: $backup_volume"
  if [ "$ready_surface" = activated ]; then
    printf 'Compose handoff: bash %q --state-dir %q --handoff-compose\n' "$0" "$state_dir"
  else
    printf 'After activating in the Upgrade UI, hand off to Compose: bash %q --state-dir %q --handoff-compose\n' "$0" "$state_dir"
  fi
else
  say "Target volume: $target_volume"
  say "Backup volume: $backup_volume"
  say "Runtime volume: $runtime_volume"
fi
print_storage_layout managed
printf 'Read-only upgrade inspection: bash %q --status --state-dir %q\n' "$0" "$state_dir"
if [ "$history_mode" = deferred ]; then
  say "Deferred historical backfill: background backfill starts after UI activation; keep legacy source mount until completed."
fi
printf 'Resume: bash %q --state-dir %q\n' "$0" "$state_dir"
printf 'Explicit rollback (v2-only writes are not merged): bash %q --state-dir %q --rollback\n' "$0" "$state_dir"

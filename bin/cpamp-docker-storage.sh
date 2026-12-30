#!/usr/bin/env bash
# Opt-in host bind storage helper for CPAMP v2:
#   prepare  Prepare and verify a POSIX host directory for docker-compose.bind.yml
#   migrate  Copy existing Docker named volumes into a prepared host bind directory
#            using tar --numeric-owner while keeping original volumes untouched.
set -euo pipefail
umask 022
export LC_ALL=C

fail() { printf 'Storage helper error: %s\n' "$*" >&2; exit 1; }
say() { printf '%s\n' "$*"; }

usage() {
  cat <<'USAGE'
Usage:
  bash bin/cpamp-docker-storage.sh prepare --data-dir PATH [options]
  bash bin/cpamp-docker-storage.sh migrate --target-data-dir PATH [options]

prepare options:
  --data-dir PATH          host directory to bind at /data (required)
  --create                 create --data-dir if it does not exist
  --image REF              target v2 image for cpamp-launcher probe (default: seakee/cpamp:latest)
  --target-image REF       alias for --image
  --pull                   pull target image before running storage-check
  --allow-existing         verify an existing non-empty directory instead of requiring empty
  --storage-id ID          initialize or verify an explicit CPAMP_STORAGE_ID
  --env-file PATH          write CPAMP_DATA_DIR, CPAMP_STORAGE_ID, and CPAMP_IMAGE to an env file

migrate options:
  --target-data-dir PATH   empty host directory target for /data (required)
  --create                 create --target-data-dir if it does not exist
  --container NAME_OR_ID   source v2 Docker container (auto-detects /data and /runtime volumes)
  --data-volume NAME       explicit source named volume for /data
  --runtime-volume NAME    optional explicit source named volume for /runtime
  --target-image REF       target v2 image with storage-check (default: seakee/cpamp:latest)
  --image REF              alias for --target-image
  --pull                   pull --target-image before running pre-stop checks
  --env-file PATH          write CPAMP_DATA_DIR, CPAMP_STORAGE_ID, and CPAMP_IMAGE to an env file
  --confirm                stop running source container and copy without interactive prompt

Original named volumes are always mounted read-only and preserved untouched for rollback.
USAGE
}

scalar() {
  [ -n "$2" ] || fail "$1 is empty"
  [[ "$2" != *[$'\001'-$'\037'$'\177']* ]] || fail "$1 contains control characters"
}

mount_value() {
  scalar "$1" "$2"
  [[ "$2" != *,* ]] || fail "$1 contains a Docker mount separator (,)"
  [[ "$2" != *\"* ]] || fail "$1 contains double-quote characters"
}

object_name() {
  [[ "$2" =~ ^[A-Za-z0-9][A-Za-z0-9_.-]*$ ]] || fail "Invalid $1: $2"
}

valid_storage_id() {
  local id="$1"
  [[ "$id" =~ ^[A-Za-z0-9][A-Za-z0-9._:-]{7,127}$ ]] && [[ "$id" != *..* ]]
}

validate_host_dir_syntax() {
  local label="$1" p="$2"
  mount_value "$label" "$p"
  [[ "$p" == /* ]] || fail "$label must be an absolute host directory path: $p"
  [[ "$p" != *//* ]] && [[ "$p" != */. ]] && [[ "$p" != */.. ]] &&
    [[ "$p" != */./* ]] && [[ "$p" != */../* ]] || fail "$label must not contain dot segments or //: $p"
  [ "$p" = / ] || p="${p%/}"
  [ "$p" != / ] || fail "$label cannot be /"
  printf '%s\n' "$p"
}

canonical_dir() {
  local dir="$1"
  (cd -- "$dir" 2>/dev/null && pwd -P) || fail "Unable to resolve directory path: $dir"
}

prepare_host_dir() {
  local label="$1" raw_path="$2" allow_create="$3" require_empty="$4" clean_path='' entries='' first_entry=''
  clean_path="$(validate_host_dir_syntax "$label" "$raw_path")" || exit 1
  if [ -L "$clean_path" ]; then
    fail "$label must not be a symbolic link: $clean_path"
  fi
  if [ ! -e "$clean_path" ]; then
    if [ "$allow_create" = 1 ]; then
      mkdir -p -- "$clean_path" || fail "Failed to create $label: $clean_path"
    else
      fail "$label does not exist: $clean_path (create it or pass --create)"
    fi
  fi
  [ -d "$clean_path" ] && [ ! -L "$clean_path" ] || fail "$label must be a real directory: $clean_path"
  clean_path="$(canonical_dir "$clean_path")" || exit 1
  [ "$clean_path" != / ] || fail "$label cannot resolve to /"
  if [ "$require_empty" = 1 ]; then
    entries="$(LC_ALL=C ls -A -- "$clean_path" && printf .)" ||
      fail "Failed to inspect $label entries: $clean_path"
    entries="${entries%.}"
    if [ -n "$entries" ]; then
      first_entry="${entries%%$'\n'*}"
      fail "$label is not empty: $clean_path (found ${first_entry:-<entry>})"
    fi
  fi
  printf '%s\n' "$clean_path"
}

ensure_image_available() {
  local img="$1" should_pull="$2"
  if [ "$should_pull" = 1 ]; then
    say "Pulling image $img..."
    docker pull "$img" >/dev/null
  fi
  if ! docker image inspect --format '{{.Id}}' "$img" >/dev/null 2>&1; then
    fail "Docker image not found locally: $img (pull it first or pass --pull)"
  fi
}

parse_upgrade_status_backfill() {
  local json="$1" parsed=''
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
        if (k == "historicalBackfill") {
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
    printf "%d|%s|%d\n", bf_present, bf_status, bf_can
  }' <<< "$json")" || fail 'Failed to parse upgrade status JSON historicalBackfill state'
  IFS='|' read -r backfill_present backfill_status backfill_can_remove <<< "$parsed"
  case "$backfill_present" in 0|1) ;; *) fail 'Invalid parsed backfill presence flag' ;; esac
  case "$backfill_can_remove" in 0|1) ;; *) fail 'Invalid parsed backfill detach readiness flag' ;; esac
}

check_deferred_backfill_gate() {
  local container_id="$1" container_running="$2" data_volume="$3" target_image="$4"
  local status_json='' status_err='' status_rc=0 diag_err_file=''
  diag_err_file="$(mktemp)" || diag_err_file=''
  if [ -n "$container_id" ] && [ "$container_running" = true ]; then
    if [ -n "$diag_err_file" ]; then
      status_json="$(docker exec --user 10002:10002 "$container_id" /bin/sh -ceu 'if [ ! -e /data/usage.sqlite ] && [ ! -L /data/usage.sqlite ]; then printf "%s\n" "{\"recorded\":false}"; exit 0; fi; exec /usr/local/bin/cpamp upgrade status --json --db-path /data/usage.sqlite' 2>"$diag_err_file")" || status_rc=$?
      status_err="$(cat "$diag_err_file" 2>/dev/null || true)"
      rm -f "$diag_err_file"
    else
      status_json="$(docker exec --user 10002:10002 "$container_id" /bin/sh -ceu 'if [ ! -e /data/usage.sqlite ] && [ ! -L /data/usage.sqlite ]; then printf "%s\n" "{\"recorded\":false}"; exit 0; fi; exec /usr/local/bin/cpamp upgrade status --json --db-path /data/usage.sqlite' 2>&1)" || status_rc=$?
      status_err="$status_json"
    fi
    if [ "$status_rc" -ne 0 ]; then
      fail "Failed to inspect deferred historical backfill status on running container $container_id (exit $status_rc)${status_err:+: $status_err}"
    fi
  else
    if [ -n "$diag_err_file" ]; then
      status_json="$(docker run --rm --no-healthcheck --network none --user 0:0 \
        --mount "type=volume,src=$data_volume,dst=/src-data,readonly" \
        --entrypoint /bin/sh "$target_image" \
        -ceu 'if [ ! -e /src-data/usage.sqlite ] && [ ! -L /src-data/usage.sqlite ]; then printf "%s\n" "{\"recorded\":false}"; exit 0; fi; exec /usr/local/bin/cpamp upgrade status --json --db-path /src-data/usage.sqlite' 2>"$diag_err_file")" || status_rc=$?
      status_err="$(cat "$diag_err_file" 2>/dev/null || true)"
      rm -f "$diag_err_file"
    else
      status_json="$(docker run --rm --no-healthcheck --network none --user 0:0 \
        --mount "type=volume,src=$data_volume,dst=/src-data,readonly" \
        --entrypoint /bin/sh "$target_image" \
        -ceu 'if [ ! -e /src-data/usage.sqlite ] && [ ! -L /src-data/usage.sqlite ]; then printf "%s\n" "{\"recorded\":false}"; exit 0; fi; exec /usr/local/bin/cpamp upgrade status --json --db-path /src-data/usage.sqlite' 2>&1)" || status_rc=$?
      status_err="$status_json"
    fi
    if [ "$status_rc" -ne 0 ]; then
      fail "Failed to inspect deferred historical backfill status in volume $data_volume (exit $status_rc)${status_err:+: $status_err}"
    fi
  fi
  parse_upgrade_status_backfill "$status_json"
  if [ "$backfill_present" = 1 ]; then
    if [ "$backfill_status" != completed ] || [ "$backfill_can_remove" != 1 ]; then
      fail "Refusing storage migration while deferred historical backfill is incomplete (status=${backfill_status:-unknown}, canRemoveSourceMount=${backfill_can_remove:-0}); wait for backfill completion before migrating storage"
    fi
  fi
}

parse_storage_id_from_json() {
  local json="$1"
  if [[ "$json" =~ \"storageId\"[[:space:]]*:[[:space:]]*\"([^\"]+)\" ]]; then
    printf '%s\n' "${BASH_REMATCH[1]}"
    return 0
  fi
  return 1
}

run_storage_check() {
  local img="$1" host_dir="$2" require_empty="$3" init_id="$4" expect_id="$5" out_json=''
  local args=(--data-dir /data)
  storage_check_error=''
  resolved_storage_id=''
  [ "$require_empty" = 0 ] || args+=(--require-empty)
  [ "$init_id" = 0 ] || args+=(--init-storage-id)
  [ -z "$expect_id" ] || args+=(--expect-storage-id "$expect_id")
  [ -z "${6:-}" ] || args+=("--promote-migration-stage=$6")
  args+=(--json)
  if ! out_json="$(docker run --rm --no-healthcheck --network none --user 0:0 \
    --mount "type=bind,src=$host_dir,dst=/data" \
    --entrypoint /usr/local/bin/cpamp-launcher \
    "$img" storage-check "${args[@]}" 2>&1)"; then
    if [[ "$out_json" == *'unsupported'*'storage-check'* ]] || [[ "$out_json" == *'unknown'*'storage-check'* ]] || [[ "$out_json" != *'"ok"'* ]]; then
      storage_check_error="storage-check failed for $host_dir using image $img (${out_json:-command failed}); pass --target-image <v2-image> (--pull) with a release supporting 'cpamp-launcher storage-check'"
    else
      storage_check_error="storage-check failed for $host_dir: ${out_json:-see stderr above}"
    fi
    return 1
  fi
  if ! [[ "$out_json" =~ \"ok\"[[:space:]]*:[[:space:]]*true ]]; then
    storage_check_error="storage-check did not report ok=true for $host_dir: $out_json"
    return 1
  fi
  resolved_storage_id="$(parse_storage_id_from_json "$out_json" || true)"
  return 0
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

resolve_env_file_path() {
  local raw_path="$1" canon_parent='' base='' abs_path=''
  scalar --env-file "$raw_path"
  [[ "$raw_path" != */ ]] || fail "--env-file must not end with '/': $raw_path"
  [ ! -L "$raw_path" ] || fail "--env-file must not be a symlink: $raw_path"
  case "$raw_path" in
    /*) abs_path="$raw_path" ;;
    *) abs_path="$(pwd -P)/$raw_path" ;;
  esac
  base="${abs_path##*/}"
  [ -n "$base" ] && [ "$base" != '.' ] && [ "$base" != '..' ] || fail "Invalid --env-file filename: $raw_path"
  local parent="${abs_path%/*}"
  parent="${parent:-/}"
  [ -d "$parent" ] || fail "Parent directory for --env-file does not exist: $parent"
  [ ! -L "$parent" ] || [ "$parent" = /tmp ] || [ "$parent" = /var ] ||
    fail "--env-file parent directory must not be a symlink: $parent"
  canon_parent="$(canonical_dir "$parent")" || exit 1
  printf '%s/%s\n' "${canon_parent%/}" "$base"
}

validate_env_file_path() {
  local raw_path="$1" data_dir="$2" allow_existing_managed="${3:-0}" resolved='' first_line=''
  [ ! -L "$raw_path" ] || fail "--env-file must not be a symlink: $raw_path"
  resolved="$(resolve_env_file_path "$raw_path")" || exit 1
  [ ! -L "$resolved" ] || fail "--env-file must not be a symlink: $resolved"
  [ ! -d "$resolved" ] || fail "--env-file cannot be a directory: $resolved"
  case "$resolved" in
    "$data_dir"|"$data_dir"/*|*/manifest|*/.lock|*/.lock/*|*.json|*.key|*.pem|*.crt|*.yml|*.yaml|*.sqlite|*.sqlite-wal|*.sqlite-shm|*/.cpamp-storage-id)
      fail "--env-file cannot target data directory, state/config files, or credential paths: $resolved" ;;
  esac
  if [ -e "$resolved" ]; then
    [ -f "$resolved" ] || fail "--env-file path is not a regular file: $resolved"
    if [ "$allow_existing_managed" != 1 ]; then
      fail "Refusing to overwrite existing file at --env-file: $resolved"
    fi
    IFS= read -r first_line < "$resolved" || true
    [[ "$first_line" == '# Managed by CPAMP'* || "$first_line" == '# Managed by CPA Manager Plus'* ]] ||
      fail "Refusing to overwrite unmanaged existing file at --env-file: $resolved"
  fi
  resolved_env_file="$resolved"
}

write_compose_env_file() {
  local env_path="$1" data_dir="$2" storage_id="$3" target_img="$4" allow_existing_managed="${5:-0}" tmp=''
  validate_env_file_path "$env_path" "$data_dir" "$allow_existing_managed"
  env_path="$resolved_env_file"
  tmp="${env_path}.$$.new"
  [ ! -e "$tmp" ] && [ ! -L "$tmp" ] || fail "Unexpected staging file: $tmp"
  (
    umask 022
    set -o noclobber
    printf '# Managed by CPAMP (v2-host-bind-storage)\n'
    printf 'CPAMP_DATA_DIR=%s\n' "$(dotenv_quote data_dir "$data_dir")"
    printf 'CPAMP_STORAGE_ID=%s\n' "$(dotenv_quote storage_id "$storage_id")"
    printf 'CPAMP_IMAGE=%s\n' "$(dotenv_quote target_image "$target_img")"
  ) > "$tmp"
  chmod 644 "$tmp"
  mv "$tmp" "$env_path"
  [ ! -L "$env_path" ] || fail "--env-file became a symlink: $env_path"
}

confirm_migrate() {
  local reply='' confirmed="$1"
  [ "$confirmed" = 1 ] && return 0
  [ -t 0 ] || fail 'Confirmation required; review the migration plan and pass --confirm'
  printf 'Type MIGRATE to stop the source container and copy data into the host directory: '
  IFS= read -r reply
  [ "$reply" = MIGRATE ] || fail 'Migration cancelled; no source container or volume was modified'
}

print_bind_storage_notes() {
  say 'The host directory mounts at /data and holds usage.sqlite and data.key.'
  say 'Managed CPA paths relative to this directory: runtime/supervisor/destination/{config.yaml,auth/} (live config and OAuth credentials), runtime/gateway/{plugins/,data/} (plugins and plugin data).'
  say 'Host ls of restricted runtime paths may require sudo/root because directories use numeric container ownership and modes such as 0710/0700.'
  say 'For subsequent Compose commands use the same -f files and --env-file (if used), and preserve the original ports, networks, and project name.'
}

cmd_prepare() {
  local data_dir='' create_dir=0 image='' target_image='' pull_image=0
  local allow_existing=0 storage_id='' env_file='' require_empty=1
  while [ "$#" -gt 0 ]; do
    case "$1" in
      --help|-h) usage; exit 0 ;;
      --create) create_dir=1; shift ;;
      --pull) pull_image=1; shift ;;
      --allow-existing) allow_existing=1; shift ;;
      --data-dir|--image|--target-image|--storage-id|--env-file)
        [ "$#" -ge 2 ] || fail "Missing value for $1"
        scalar "$1" "$2"
        case "$1" in
          --data-dir) data_dir="$2" ;;
          --image) image="$2" ;;
          --target-image) target_image="$2" ;;
          --storage-id) storage_id="$2" ;;
          --env-file) env_file="$2" ;;
        esac
        shift 2 ;;
      *) fail "Unknown prepare option: $1" ;;
    esac
  done
  if [ -n "$target_image" ] && [ -n "$image" ] && [ "$target_image" != "$image" ]; then
    fail "Conflicting --target-image ($target_image) and --image ($image)"
  fi
  image="${target_image:-${image:-seakee/cpamp:latest}}"
  [ -n "$data_dir" ] || fail '--data-dir is required'
  if [ -n "$storage_id" ]; then
    valid_storage_id "$storage_id" || fail "Invalid --storage-id: $storage_id"
  fi
  if [ "$allow_existing" = 1 ]; then
    require_empty=0
  fi
  command -v docker >/dev/null 2>&1 || fail 'Docker CLI is required'
  if [ -n "$env_file" ]; then
    scalar --env-file "$env_file"
    [[ "$env_file" != */ ]] || fail "--env-file must not end with '/': $env_file"
    [ ! -L "$env_file" ] || fail "--env-file must not be a symlink: $env_file"
  fi
  data_dir="$(prepare_host_dir --data-dir "$data_dir" "$create_dir" "$require_empty")" || exit 1
  if [ -n "$env_file" ]; then
    validate_env_file_path "$env_file" "$data_dir" "$allow_existing"
  fi
  ensure_image_available "$image" "$pull_image"

  run_storage_check "$image" "$data_dir" "$require_empty" 1 "$storage_id" || fail "$storage_check_error"
  [ -n "$resolved_storage_id" ] || fail "storage-check did not return a storageId for $data_dir"

  if [ -n "$env_file" ]; then
    write_compose_env_file "$env_file" "$data_dir" "$resolved_storage_id" "$image" "$allow_existing"
  fi
  say 'Host bind storage directory prepared and verified.'
  say "CPAMP_DATA_DIR=$data_dir"
  say "CPAMP_STORAGE_ID=$resolved_storage_id"
  say "CPAMP_IMAGE=$image"
  if [ -n "$env_file" ]; then
    say "Env file written: $resolved_env_file"
    printf 'Start Compose: docker compose -f docker-compose.bind.yml --env-file %q up -d\n' "$resolved_env_file"
  else
    printf 'Start Compose: CPAMP_IMAGE=%q CPAMP_DATA_DIR=%q CPAMP_STORAGE_ID=%q docker compose -f docker-compose.bind.yml up -d\n' "$image" "$data_dir" "$resolved_storage_id"
  fi
  print_bind_storage_notes
}

check_no_other_running_holders() {
  local vol="$1" ignore_cid="$2" holders='' cid=''
  holders="$(docker ps -q --filter "volume=$vol")" || fail "Failed to inspect running holders for volume $vol"
  while IFS= read -r cid; do
    [ -n "$cid" ] || continue
    if [ -n "$ignore_cid" ]; then
      cid="$(docker inspect --format '{{.Id}}' "$cid")" || fail "Failed to inspect container $cid holding volume $vol"
      [ "$cid" != "$ignore_cid" ] || continue
    fi
    fail "Volume $vol is currently mounted by running container $cid; stop it before migrating"
  done <<< "$holders"
}

check_zero_running_holders() {
  local vol="$1" holders=''
  holder_check_error=''
  if ! holders="$(docker ps -q --filter "volume=$vol")"; then
    holder_check_error="Failed to verify zero running holders for volume $vol"
    return 1
  fi
  if [ -n "$holders" ]; then
    holder_check_error="Volume $vol is still mounted by a running container ($holders); stop all holders first"
    return 1
  fi
  return 0
}

rollback_failed_migrate() {
  # Bash dynamically scopes these locals to cmd_migrate. An empty stage means
  # either nothing has been allocated or promotion has begun: never clean root.
  local reason="$1" incomplete=0
  if [ -n "$stage" ]; then
    case "$stage" in
      .cpamp-migrate-staging-[A-Za-z0-9][A-Za-z0-9][A-Za-z0-9][A-Za-z0-9][A-Za-z0-9][A-Za-z0-9])
        docker run --rm --no-healthcheck --network none --user 0:0 \
          --mount "type=bind,src=$target_data_dir,dst=/dst" --entrypoint /bin/sh "$target_image" \
          -ceu 'cd /dst; [ "$(stat -c %d:%i "$1")" = "$2" ] && rm -rf -- "$1"' sh "$stage" "$stage_key" || incomplete=1 ;;
      *) incomplete=1 ;;
    esac
  fi
  if [ "$did_update_restart" = 1 ]; then
    docker update --restart "$container_restart_policy" "$container_id" >/dev/null || incomplete=1
  fi
  if [ "$did_stop_container" = 1 ]; then
    docker start "$container_id" >/dev/null || incomplete=1
  fi
  [ "$incomplete" = 0 ] || fail "$reason (rollback incomplete; inspect $target_data_dir and the source container $container_id)"
  fail "$reason (source state restored; original volumes and other target entries preserved)"
}
cmd_migrate() {
  local target_data_dir='' create_dir=0 container_arg='' data_volume='' runtime_volume=''
  local image='' target_image='' source_image='' pull_image=0 env_file='' confirmed=0
  local container_id='' container_running='false' container_restart_policy='no'

  while [ "$#" -gt 0 ]; do
    case "$1" in
      --help|-h) usage; exit 0 ;;
      --create) create_dir=1; shift ;;
      --pull) pull_image=1; shift ;;
      --confirm) confirmed=1; shift ;;
      --target-data-dir|--container|--data-volume|--runtime-volume|--target-image|--image|--env-file)
        [ "$#" -ge 2 ] || fail "Missing value for $1"
        scalar "$1" "$2"
        case "$1" in
          --target-data-dir) target_data_dir="$2" ;;
          --container) container_arg="$2" ;;
          --data-volume) data_volume="$2" ;;
          --runtime-volume) runtime_volume="$2" ;;
          --target-image) target_image="$2" ;;
          --image) image="$2" ;;
          --env-file) env_file="$2" ;;
        esac
        shift 2 ;;
      *) fail "Unknown migrate option: $1" ;;
    esac
  done

  if [ -n "$target_image" ] && [ -n "$image" ] && [ "$target_image" != "$image" ]; then
    fail "Conflicting --target-image ($target_image) and --image ($image)"
  fi
  target_image="${target_image:-${image:-seakee/cpamp:latest}}"

  [ -n "$target_data_dir" ] || fail '--target-data-dir is required'
  [ -z "$container_arg" ] || object_name container "$container_arg"
  [ -z "$data_volume" ] || object_name data-volume "$data_volume"
  [ -z "$runtime_volume" ] || object_name runtime-volume "$runtime_volume"
  if [ -n "$env_file" ]; then
    scalar --env-file "$env_file"
    [[ "$env_file" != */ ]] || fail "--env-file must not end with '/': $env_file"
    [ ! -L "$env_file" ] || fail "--env-file must not be a symlink: $env_file"
  fi
  validate_host_dir_syntax --target-data-dir "$target_data_dir" >/dev/null
  if [ "$confirmed" != 1 ] && [ ! -t 0 ]; then
    fail 'Confirmation required; review the migration plan and pass --confirm'
  fi
  command -v docker >/dev/null 2>&1 || fail 'Docker CLI is required'

  if [ -z "$container_arg" ] && [ -z "$data_volume" ]; then
    local discovered='' count=0 candidate=''
    discovered="$(docker ps -aq --filter label=com.docker.compose.service=cpamp)" || fail 'Failed to query Docker containers'
    while IFS= read -r candidate; do
      [ -n "$candidate" ] || continue
      container_arg="$candidate"
      count=$((count + 1))
    done <<< "$discovered"
    [ "$count" = 1 ] || fail 'Specify --container or --data-volume explicitly (no unique Compose cpamp container found)'
  fi

  if [ -n "$container_arg" ]; then
    container_id="$(docker inspect --format '{{.Id}}' "$container_arg" 2>/dev/null)" || fail "Container not found: $container_arg"
    [[ "$container_id" =~ ^[a-f0-9]{64}$ ]] || fail "Invalid container identity: $container_id"
    container_running="$(docker inspect --format '{{.State.Running}}' "$container_id")"
    container_restart_policy="$(docker inspect --format '{{.HostConfig.RestartPolicy.Name}}' "$container_id" 2>/dev/null || printf 'no')"
    source_image="$(docker inspect --format '{{.Image}}' "$container_id" 2>/dev/null || true)"
    local mount_lines='' m_type='' m_name='' m_src='' m_dst='' m_rw=''
    local found_data_type='' found_data_src='' found_rt_type='' found_rt_src=''
    mount_lines="$(docker inspect --format '{{range .Mounts}}{{.Type}}|{{.Name}}|{{.Destination}}|{{.RW}}|{{.Source}}{{"\n"}}{{end}}' "$container_id")"
    while IFS='|' read -r m_type m_name m_dst m_rw m_src; do
      [ -n "$m_type" ] || continue
      if [ "$m_dst" = /data ]; then
        found_data_type="$m_type"
        found_data_src="${m_name:-$m_src}"
      elif [ "$m_dst" = /runtime ]; then
        found_rt_type="$m_type"
        found_rt_src="${m_name:-$m_src}"
      fi
    done <<< "$mount_lines"
    [ "$found_data_type" = volume ] && [ -n "$found_data_src" ] ||
      fail "Container $container_arg /data mount is not a Docker named volume (found type=${found_data_type:-missing})"
    if [ -n "$data_volume" ] && [ "$data_volume" != "$found_data_src" ]; then
      fail "--data-volume ($data_volume) disagrees with container /data volume ($found_data_src)"
    fi
    data_volume="$found_data_src"
    if [ -n "$found_rt_type" ]; then
      [ "$found_rt_type" = volume ] && [ -n "$found_rt_src" ] ||
        fail "Container $container_arg /runtime mount is not a Docker named volume (found type=$found_rt_type)"
      if [ -n "$runtime_volume" ] && [ "$runtime_volume" != "$found_rt_src" ]; then
        fail "--runtime-volume ($runtime_volume) disagrees with container /runtime volume ($found_rt_src)"
      fi
      runtime_volume="$found_rt_src"
    fi
  fi

  [ -n "$data_volume" ] || fail 'Unable to determine source /data volume'
  if [ -n "$runtime_volume" ] && [ "$runtime_volume" = "$data_volume" ]; then
    fail "--runtime-volume and --data-volume must be distinct volumes ($data_volume)"
  fi

  docker volume inspect "$data_volume" >/dev/null 2>&1 || fail "Source data volume does not exist: $data_volume"
  if [ -n "$runtime_volume" ]; then
    docker volume inspect "$runtime_volume" >/dev/null 2>&1 || fail "Source runtime volume does not exist: $runtime_volume"
  fi

  check_no_other_running_holders "$data_volume" "$container_id"
  if [ -n "$runtime_volume" ]; then
    check_no_other_running_holders "$runtime_volume" "$container_id"
  fi

  # Confirm interactive invocations BEFORE creating --target-data-dir if needed, after read-only inspection.
  if [ ! -e "$target_data_dir" ] && [ "$create_dir" = 1 ]; then
    confirm_migrate "$confirmed"
    confirmed=1
  fi

  # Pre-stop validation: check empty target host dir, env file path, and POSIX storage capabilities using --target-image before stopping anything.
  local stage='' stage_key=''
  target_data_dir="$(prepare_host_dir --target-data-dir "$target_data_dir" "$create_dir" 1)" || exit 1
  if [ -n "$env_file" ]; then
    validate_env_file_path "$env_file" "$target_data_dir" 0
  fi
  ensure_image_available "$target_image" "$pull_image"
  run_storage_check "$target_image" "$target_data_dir" 1 0 '' || fail "$storage_check_error"
  check_deferred_backfill_gate "$container_id" "$container_running" "$data_volume" "$target_image"

  if [ -n "$runtime_volume" ]; then
    docker run --rm --no-healthcheck --network none --user 0:0 \
      --mount "type=volume,src=$data_volume,dst=/src-data,readonly" \
      --entrypoint /bin/sh "$target_image" \
      -ceu '[ ! -e /src-data/runtime ] || { [ -d /src-data/runtime ] && [ ! -L /src-data/runtime ] && [ -z "$(ls -A /src-data/runtime)" ]; } || { echo "Refusing split-volume migration: source data volume already has non-empty /runtime" >&2; exit 1; }' ||
      fail "Source data volume $data_volume already has non-empty /runtime alongside separate runtime volume $runtime_volume"
  fi

  say "Source data volume (preserved read-only): $data_volume"
  if [ -n "$runtime_volume" ]; then
    say "Source runtime volume (preserved read-only): $runtime_volume -> $target_data_dir/runtime"
  fi
  [ -z "$container_id" ] || say "Source container (running=$container_running${source_image:+, image=$source_image}): $container_id"
  say "Target host directory: $target_data_dir"
  say "Target v2 image: $target_image"
  say 'Original Docker volumes will NOT be deleted or modified.'

  confirm_migrate "$confirmed"

  local did_update_restart=0 did_stop_container=0
  if [ -n "$container_id" ] && [ "$container_running" = true ]; then
    if [ "$container_restart_policy" = always ]; then
      docker update --restart no "$container_id" >/dev/null || fail "Failed to clear restart policy on $container_id"
      did_update_restart=1
    fi
    say "Stopping source container $container_id..."
    if ! docker stop --time 150 "$container_id" >/dev/null; then
      rollback_failed_migrate "Failed to stop source container $container_id"
    fi
    did_stop_container=1
    if [ "$(docker inspect --format '{{.State.Running}}' "$container_id" 2>/dev/null || printf true)" != false ]; then
      rollback_failed_migrate "Source container $container_id did not stop cleanly"
    fi
  fi

  if ! check_zero_running_holders "$data_volume"; then
    rollback_failed_migrate "$holder_check_error"
  fi
  if [ -n "$runtime_volume" ]; then
    if ! check_zero_running_holders "$runtime_volume"; then
      rollback_failed_migrate "$holder_check_error"
    fi
  fi

  # Re-verify target directory is still empty right before tar extraction.
  if ! (prepare_host_dir --target-data-dir "$target_data_dir" 0 1) >/dev/null; then
    rollback_failed_migrate "Target directory $target_data_dir changed before extraction"
  fi

  local allocation
  allocation="$(docker run --rm --no-healthcheck --network none --user 0:0 \
    --mount "type=bind,src=$target_data_dir,dst=/dst" --entrypoint /bin/sh "$target_image" -ceu '
      cd /dst
      entries=$(LC_ALL=C ls -A -- . && printf .) || exit 1
      entries=${entries%.}
      [ -z "$entries" ] || exit 1
      umask 077
      dir=$(mktemp -d .cpamp-migrate-staging-XXXXXX)
      chmod 0700 "$dir"
      mkdir "$dir/tree"
      stat -c "%n|%d:%i" "$dir"')" || rollback_failed_migrate 'Target is no longer empty or staging allocation failed'
  [[ "$allocation" =~ ^(\.cpamp-migrate-staging-[[:alnum:]]{6})\|([0-9]+:[0-9]+)$ ]] || rollback_failed_migrate 'Invalid staging allocation'
  stage="${BASH_REMATCH[1]}"; stage_key="${BASH_REMATCH[2]}"

  local vol subdir tar_copy_script
  tar_copy_script='umask 0
src=/src-data
dst=/dst-data
if [ "$1" = runtime ]; then
  dst=/dst-data/runtime
  # Only a missing or empty real directory is safe to replace.
  if [ -e "$dst" ] || [ -L "$dst" ]; then rmdir "$dst"; fi
  mkdir "$dst"
fi
work=$(mktemp -d /tmp/cpamp-tar.XXXXXX)
trap '\''rm -rf -- "$work"'\'' EXIT
mkfifo "$work/pipe"
tar -C "$src" --numeric-owner -cf - . >"$work/pipe" &
producer=$!
consumer_rc=0; producer_rc=0
tar -C "$dst" --numeric-owner -xf - <"$work/pipe" || consumer_rc=$?
wait "$producer" || producer_rc=$?
[ "$consumer_rc:$producer_rc" = 0:0 ] || { echo "tar copy failed (producer=$producer_rc consumer=$consumer_rc)" >&2; exit 1; }
entries() {
  (cd "$1" && find . -mindepth 1 -print0) >"$work/list" || { echo "find failed: $1" >&2; return 1; }
  LC_ALL=C sort -z "$work/list" >"$2" || { echo "sort failed: $1" >&2; return 1; }
}
entries "$src" "$work/source"
entries "$dst" "$work/copied"
cmp "$work/source" "$work/copied" || { echo "copied entry tree mismatch" >&2; exit 1; }'
  for subdir in data runtime; do
    if [ "$subdir" = data ]; then vol="$data_volume"; else vol="$runtime_volume"; fi
    [ -n "$vol" ] || continue
    say "Copying $vol into private staging (tar --numeric-owner)..."
    docker run --rm --no-healthcheck --network none --user 0:0 \
      --mount "type=volume,src=$vol,dst=/src-data,readonly" \
      --mount "type=bind,src=$target_data_dir/$stage/tree,dst=/dst-data" \
      --entrypoint /bin/sh "$target_image" -ceu "$tar_copy_script" sh "$subdir" || rollback_failed_migrate "Copying $vol failed"
  done

  # Re-verify zero running holders AFTER copy so concurrent writers that started mid-copy fail closed.
  if ! check_zero_running_holders "$data_volume"; then
    rollback_failed_migrate "$holder_check_error"
  fi
  if [ -n "$runtime_volume" ]; then
    if ! check_zero_running_holders "$runtime_volume"; then
      rollback_failed_migrate "$holder_check_error"
    fi
  fi

  local publish_stage="$stage"
  stage='' # From this point never undo published entries, including on storage-check failure.
  if ! run_storage_check "$target_image" "$target_data_dir" 0 1 '' "$publish_stage" || [ -z "$resolved_storage_id" ]; then
    rollback_failed_migrate "${storage_check_error:-Post-copy storage verification failed for $target_data_dir}"
  fi

  if [ -n "$env_file" ]; then
    if ! (write_compose_env_file "$env_file" "$target_data_dir" "$resolved_storage_id" "$target_image" 0); then
      rollback_failed_migrate "Failed to write env file $env_file"
    fi
  fi

  say 'Named-volume to host-bind migration complete.'
  say "CPAMP_DATA_DIR=$target_data_dir"
  say "CPAMP_STORAGE_ID=$resolved_storage_id"
  say "CPAMP_IMAGE=$target_image"
  say "Preserved backup volume(s): $data_volume${runtime_volume:+, $runtime_volume}"
  if [ -n "$env_file" ]; then
    say "Env file written: $resolved_env_file"
    printf 'Start Compose: docker compose -f docker-compose.bind.yml --env-file %q up -d\n' "$resolved_env_file"
  else
    printf 'Start Compose: CPAMP_IMAGE=%q CPAMP_DATA_DIR=%q CPAMP_STORAGE_ID=%q docker compose -f docker-compose.bind.yml up -d\n' "$target_image" "$target_data_dir" "$resolved_storage_id"
  fi
  print_bind_storage_notes
}

[ "$#" -gt 0 ] || { usage >&2; exit 1; }
subcommand="$1"; shift
case "$subcommand" in
  --help|-h|help) usage; exit 0 ;;
  prepare) cmd_prepare "$@" ;;
  migrate) cmd_migrate "$@" ;;
  *) fail "Unknown subcommand: $subcommand (expected prepare or migrate)" ;;
esac

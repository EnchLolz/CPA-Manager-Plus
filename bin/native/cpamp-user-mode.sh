#!/usr/bin/env bash
# CPAMP v2 Linux User-Mode External-Only Control Module
# Sourced by cpampctl when --user-mode is explicitly selected or when targeting
# a persisted user-mode instance (.cpamp-user-mode.json / .cpamp-user-mode-instance).

USER_MODE_CONFIG_FILE=".cpamp-user-mode.json"
USER_MODE_MARKER_FILE=".cpamp-user-mode-instance"
USER_MODE_SCHEMA_VERSION=1
USER_MODE_DEPLOYMENT="user-external"
USER_MODE_PROFILE="linux-user-external"
UM_LOCK_DIR=""

user_mode_err() {
  printf '[cpamp-user-mode] ERROR: %s\n' "$*" >&2
}

user_mode_info() {
  printf '[cpamp-user-mode] %s\n' "$*"
}

user_mode_require_linux() {
  local os_name
  os_name="$(uname -s 2>/dev/null || echo unknown)"
  if [ "${os_name}" != "Linux" ] && [ "${CPAMP_USER_MODE_ALLOW_NON_LINUX_TEST:-0}" != "1" ]; then
    user_mode_err "Linux user-mode deployment is only supported on Linux (detected: ${os_name})."
    return 1
  fi
  return 0
}

user_mode_reject_root() {
  local uid
  uid="$(id -u)"
  if [ "${uid}" -eq 0 ]; then
    user_mode_err "Refusing to run user-mode operation as root (uid 0 / sudo). Run as the owning non-root user account."
    return 1
  fi
  return 0
}

user_mode_reject_conflicting_env() {
  local key val
  for key in \
    CPAMP_RUNTIME_URL \
    CPAMP_RUNTIME_TOKEN_FILE \
    CPAMP_RUNTIME_TOKEN \
    CPAMP_RUNTIME_CPA_UID \
    CPAMP_RUNTIME_CPA_GID \
    CPAMP_LAUNCHER_CONTROL_URL \
    CPAMP_LAUNCHER_TOKEN_FILE; do
    val="${!key:-}"
    if [ -n "${val}" ]; then
      user_mode_err "Refusing user-external operation while conflicting embedded/slot variable ${key} is set."
      return 1
    fi
  done
  return 0
}

user_mode_has_marker_or_config() {
  local dir="$1"
  [ -n "${dir}" ] && {
    [ -e "${dir}/${USER_MODE_CONFIG_FILE}" ] ||
    [ -L "${dir}/${USER_MODE_CONFIG_FILE}" ] ||
    [ -e "${dir}/${USER_MODE_MARKER_FILE}" ] ||
    [ -L "${dir}/${USER_MODE_MARKER_FILE}" ]
  }
}

user_mode_canon_dir() {
  local path="$1"
  if [ -z "${path}" ]; then
    return 1
  fi
  if [ -d "${path}" ]; then
    (cd "${path}" 2>/dev/null && pwd -P) || return 1
    return 0
  fi
  local parent base canon_parent
  parent="$(dirname "${path}")"
  base="$(basename "${path}")"
  [ "${base}" != . ] && [ "${base}" != .. ] || return 1
  canon_parent="$(user_mode_canon_dir "${parent}")" || return 1
  printf '%s/%s\n' "${canon_parent%/}" "${base}"
}

user_mode_stat_uid() {
  local path="$1"
  if stat -c '%u' "${path}" 2>/dev/null; then
    return 0
  fi
  stat -f '%u' "${path}" 2>/dev/null
}

user_mode_stat_perm() {
  local path="$1"
  if stat -c '%a' "${path}" 2>/dev/null; then
    return 0
  fi
  stat -f '%Lp' "${path}" 2>/dev/null
}

user_mode_check_no_symlink_path() {
  local target="$1"
  if [ -z "${target}" ] || [ "${target}" = "/" ]; then
    user_mode_err "Refusing unsafe target path: '${target}'"
    return 1
  fi
  if [ -L "${target}" ]; then
    user_mode_err "Refusing symlink path: ${target}"
    return 1
  fi
  case "${target}" in
    /opt | /opt/* | /var/lib/cpamp | /var/lib/cpamp/* | /etc | /etc/* | /usr | /usr/* | /bin | /sbin | /lib | /lib64 | /root | /root/*)
      user_mode_err "Refusing system-managed directory for user-mode deployment: ${target}. Use a private user-writable directory."
      return 1
      ;;
  esac
  return 0
}

user_mode_validate_dir_owned() {
  local dir="$1"
  local label="${2:-directory}"
  if [ -L "${dir}" ] || [ ! -d "${dir}" ]; then
    user_mode_err "${label} must be a real non-symlink directory: ${dir}"
    return 1
  fi
  local owner_uid current_uid
  owner_uid="$(user_mode_stat_uid "${dir}")" || {
    user_mode_err "Cannot inspect ownership of ${label}: ${dir}"
    return 1
  }
  current_uid="$(id -u)"
  if [ "${owner_uid}" != "${current_uid}" ]; then
    user_mode_err "${label} (${dir}) is owned by uid ${owner_uid}, expected current uid ${current_uid}."
    return 1
  fi
  return 0
}

# Ensures target_dir exists as a private (0700) real directory owned by current UID.
# Rejects symlinks or foreign ownership BEFORE creating or chmodding anything.
user_mode_ensure_private_dir() {
  local dir="$1"
  local label="${2:-directory}"
  local allow_create="${3:-1}"
  if [ -z "${dir}" ] || [ "${dir}" = "/" ]; then
    user_mode_err "Invalid ${label}: '${dir}'"
    return 1
  fi
  if [ -L "${dir}" ]; then
    user_mode_err "Refusing symlink ${label}: ${dir}"
    return 1
  fi
  if [ -e "${dir}" ]; then
    user_mode_validate_dir_owned "${dir}" "${label}" || return 1
    chmod 0700 "${dir}" || return 1
    return 0
  fi
  if [ "${allow_create}" != "1" ]; then
    user_mode_err "${label} does not exist: ${dir}"
    return 1
  fi
  local parent
  parent="$(dirname "${dir}")"
  user_mode_validate_dir_owned "${parent}" "parent of ${label}" || return 1
  mkdir -m 0700 "${dir}" || {
    user_mode_err "Failed to create ${label}: ${dir}"
    return 1
  }
  return 0
}

user_mode_json_escape() {
  local s="$1"
  s="${s//\\/\\\\}"
  s="${s//\"/\\\"}"
  printf '%s' "${s}"
}

user_mode_reject_unsafe_chars() {
  local label="$1"
  local val="$2"
  case "${val}" in
    *$'\n'* | *$'\r'* | *$'\t'* | *\"* | *\\*)
      user_mode_err "Invalid characters in ${label}."
      return 1
      ;;
  esac
  return 0
}

user_mode_validate_host_port() {
  local label="$1"
  local addr="$2"
  local require_loopback="${3:-0}"
  if [[ ! "${addr}" =~ ^(\[[0-9a-fA-F:]+\]|[A-Za-z0-9._-]+):([0-9]+)$ ]]; then
    user_mode_err "Invalid ${label} '${addr}': expected host:port."
    return 1
  fi
  local host="${BASH_REMATCH[1]}"
  local port="${BASH_REMATCH[2]}"
  if [[ "${port}" =~ ^0 ]] || [ "$((10#${port}))" -lt 1 ] || [ "$((10#${port}))" -gt 65535 ]; then
    user_mode_err "Invalid port in ${label} '${addr}'."
    return 1
  fi
  if [ "${require_loopback}" = "1" ]; then
    case "${host}" in
      127.0.0.1 | localhost | "[::1]") ;;
      *)
        user_mode_err "${label} '${addr}' must use a loopback host (127.0.0.1, localhost, or [::1])."
        return 1
        ;;
    esac
  fi
  return 0
}

user_mode_port_of() {
  local addr="$1"
  printf '%s\n' "${addr##*:}"
}

user_mode_probe_addr_of() {
  local addr="$1"
  local host="${addr%:*}"
  local port="${addr##*:}"
  case "${host}" in
    0.0.0.0 | "*") printf '127.0.0.1:%s\n' "${port}" ;;
    "[::]") printf '[::1]:%s\n' "${port}" ;;
    *) printf '%s\n' "${addr}" ;;
  esac
}

user_mode_detect_system_conflict() {
  local target_home="$1"
  local target_data="${2:-${target_home}/data}"
  local target_run="${3:-${target_home}/run}"

  if user_mode_has_marker_or_config "${target_home}"; then
    return 0
  fi

  local check_dir owner_uid
  for check_dir in "${target_home}" "${target_data}" "${target_run}"; do
    if [ -e "${check_dir}" ]; then
      owner_uid="$(user_mode_stat_uid "${check_dir}" 2>/dev/null || echo "")"
      if [ "${owner_uid}" = "0" ]; then
        user_mode_err "Target path ${check_dir} is owned by root (uid 0). Refusing to switch a system installation to user mode."
        return 1
      fi
    fi
  done

  if [ -e "${target_run}/runtime-supervisor.pid" ] || \
     [ -e "${target_run}/slot-state.json" ] || \
     [ -e "${target_data}/runtime/cpamp/slot-state.json" ] || \
     [ -e "${target_data}/runtime/slot-state.json" ] || \
     [ -e "${target_data}/slot-state.json" ]; then
    user_mode_err "Target directory ${target_home} contains system/3-process runtime or slot state. Refusing to treat it as a user-mode instance."
    return 1
  fi

  local unit_file
  for unit_file in /etc/systemd/system/cpamp*.service /lib/systemd/system/cpamp*.service /usr/lib/systemd/system/cpamp*.service; do
    if [ -f "${unit_file}" ] && grep -Fq "${target_home}" "${unit_file}" 2>/dev/null; then
      user_mode_err "Systemd unit ${unit_file} references ${target_home}. Refusing to convert a systemd-managed installation to user mode."
      return 1
    fi
  done

  return 0
}

user_mode_write_config_atomic() {
  local target_home="$1"
  local data_dir="$2"
  local run_dir="$3"
  local log_dir="$4"
  local backup_dir="$5"
  local http_addr="$6"
  local manager_addr="$7"
  local ingress_control_addr="$8"
  local public_origin="$9"
  local drain_timeout_sec="${10:-30}"

  local uid gid cfg_path marker_path tmp_file
  uid="$(id -u)"
  gid="$(id -g)"
  cfg_path="${target_home}/${USER_MODE_CONFIG_FILE}"
  marker_path="${target_home}/${USER_MODE_MARKER_FILE}"

  user_mode_reject_unsafe_chars "home_dir" "${target_home}" || return 1
  user_mode_reject_unsafe_chars "data_dir" "${data_dir}" || return 1
  user_mode_reject_unsafe_chars "run_dir" "${run_dir}" || return 1
  user_mode_reject_unsafe_chars "log_dir" "${log_dir}" || return 1
  user_mode_reject_unsafe_chars "backup_dir" "${backup_dir}" || return 1
  user_mode_reject_unsafe_chars "public_origin" "${public_origin}" || return 1

  tmp_file="$(mktemp "${target_home}/.cpamp-user-mode.json.tmp.XXXXXX")" || return 1
  chmod 0600 "${tmp_file}"
  cat > "${tmp_file}" <<EOF
{
  "schema_version": ${USER_MODE_SCHEMA_VERSION},
  "deployment_mode": "${USER_MODE_DEPLOYMENT}",
  "owner_uid": ${uid},
  "owner_gid": ${gid},
  "home_dir": "$(user_mode_json_escape "${target_home}")",
  "data_dir": "$(user_mode_json_escape "${data_dir}")",
  "run_dir": "$(user_mode_json_escape "${run_dir}")",
  "log_dir": "$(user_mode_json_escape "${log_dir}")",
  "backup_dir": "$(user_mode_json_escape "${backup_dir}")",
  "http_addr": "$(user_mode_json_escape "${http_addr}")",
  "manager_addr": "$(user_mode_json_escape "${manager_addr}")",
  "ingress_control_addr": "$(user_mode_json_escape "${ingress_control_addr}")",
  "public_origin": "$(user_mode_json_escape "${public_origin}")",
  "drain_timeout_sec": ${drain_timeout_sec}
}
EOF
  mv -f "${tmp_file}" "${cfg_path}"
  chmod 0600 "${cfg_path}"

  local marker_tmp
  marker_tmp="$(mktemp "${target_home}/.cpamp-user-mode-instance.tmp.XXXXXX")" || return 1
  chmod 0600 "${marker_tmp}"
  printf 'deployment_mode=%s\nowner_uid=%s\n' "${USER_MODE_DEPLOYMENT}" "${uid}" > "${marker_tmp}"
  mv -f "${marker_tmp}" "${marker_path}"
  chmod 0600 "${marker_path}"
  return 0
}

user_mode_json_get_str() {
  local file="$1"
  local key="$2"
  awk -v k="\"${key}\"" '
    index($0, k) {
      sub("^.*" k "[[:space:]]*:[[:space:]]*\"", "")
      sub("\"[[:space:]]*,?[[:space:]]*$", "")
      print
      exit
    }
  ' "${file}"
}

user_mode_json_get_int() {
  local file="$1"
  local key="$2"
  awk -v k="\"${key}\"" '
    index($0, k) {
      sub("^.*" k "[[:space:]]*:[[:space:]]*", "")
      sub(",?[[:space:]]*$", "")
      print
      exit
    }
  ' "${file}"
}

# Loads and strictly validates .cpamp-user-mode.json into UM_* globals.
user_mode_load_config() {
  local target_home="$1"
  local canon_home cfg_path marker_path perm owner_uid current_uid current_gid

  user_mode_reject_conflicting_env || return 1

  canon_home="$(user_mode_canon_dir "${target_home}")" || {
    user_mode_err "Cannot resolve user-mode home directory: ${target_home}"
    return 1
  }
  user_mode_validate_dir_owned "${canon_home}" "instance home directory" || return 1

  cfg_path="${canon_home}/${USER_MODE_CONFIG_FILE}"
  marker_path="${canon_home}/${USER_MODE_MARKER_FILE}"

  if [ -L "${cfg_path}" ]; then
    user_mode_err "Refusing symlink user-mode configuration: ${cfg_path}"
    return 1
  fi
  if [ ! -f "${cfg_path}" ]; then
    if [ -e "${marker_path}" ] || [ -L "${marker_path}" ]; then
      user_mode_err "User-mode configuration ${cfg_path} is missing while ${marker_path} exists. Refusing to fall back to system mode. Restore ${USER_MODE_CONFIG_FILE} from backup before retrying."
    else
      user_mode_err "User-mode configuration ${cfg_path} not found. Initialize explicitly with: ./cpampctl install --user-mode (or migrate-from-v1 --user-mode)."
    fi
    return 1
  fi

  # Delegate authoritative strict JSON/schema/UID/port validation to Go launcher when present.
  local launcher_bin="${canon_home}/bin/cpamp-launcher"
  if [ -f "${launcher_bin}" ] && [ ! -L "${launcher_bin}" ] && [ -x "${launcher_bin}" ] && [ "$(uname -s 2>/dev/null)" = "Linux" ]; then
    if ! "${launcher_bin}" user-config-check --home="${canon_home}"; then
      return 1
    fi
  fi

  owner_uid="$(user_mode_stat_uid "${cfg_path}")" || {
    user_mode_err "Cannot stat ${cfg_path}"
    return 1
  }
  current_uid="$(id -u)"
  current_gid="$(id -g)"
  if [ "${owner_uid}" != "${current_uid}" ]; then
    user_mode_err "User-mode configuration ${cfg_path} is owned by uid ${owner_uid}; refusing to run as uid ${current_uid}."
    return 1
  fi
  perm="$(user_mode_stat_perm "${cfg_path}")"
  if [ $((8#${perm} & 077)) -ne 0 ]; then
    user_mode_err "User-mode configuration ${cfg_path} has unsafe permissions (${perm}); expected 0600. Fix with: chmod 0600 '${cfg_path}'"
    return 1
  fi

  UM_SCHEMA_VERSION="$(user_mode_json_get_int "${cfg_path}" "schema_version")"
  UM_DEPLOYMENT_MODE="$(user_mode_json_get_str "${cfg_path}" "deployment_mode")"
  UM_OWNER_UID="$(user_mode_json_get_int "${cfg_path}" "owner_uid")"
  UM_OWNER_GID="$(user_mode_json_get_int "${cfg_path}" "owner_gid")"
  UM_HOME_DIR="$(user_mode_json_get_str "${cfg_path}" "home_dir")"
  UM_DATA_DIR="$(user_mode_json_get_str "${cfg_path}" "data_dir")"
  UM_RUN_DIR="$(user_mode_json_get_str "${cfg_path}" "run_dir")"
  UM_LOG_DIR="$(user_mode_json_get_str "${cfg_path}" "log_dir")"
  UM_BACKUP_DIR="$(user_mode_json_get_str "${cfg_path}" "backup_dir")"
  UM_HTTP_ADDR="$(user_mode_json_get_str "${cfg_path}" "http_addr")"
  UM_MANAGER_ADDR="$(user_mode_json_get_str "${cfg_path}" "manager_addr")"
  UM_INGRESS_CONTROL_ADDR="$(user_mode_json_get_str "${cfg_path}" "ingress_control_addr")"
  UM_PUBLIC_ORIGIN="$(user_mode_json_get_str "${cfg_path}" "public_origin")"
  UM_DRAIN_TIMEOUT_SEC="$(user_mode_json_get_int "${cfg_path}" "drain_timeout_sec")"
  UM_DRAIN_TIMEOUT_SEC="${UM_DRAIN_TIMEOUT_SEC:-30}"

  if [ "${UM_SCHEMA_VERSION}" != "${USER_MODE_SCHEMA_VERSION}" ] || [ "${UM_DEPLOYMENT_MODE}" != "${USER_MODE_DEPLOYMENT}" ]; then
    user_mode_err "Corrupt or unsupported user-mode configuration in ${cfg_path}. Refusing to fall back to system mode."
    return 1
  fi
  if [ "${UM_OWNER_UID}" != "${current_uid}" ] || [ "${UM_OWNER_GID}" != "${current_gid}" ]; then
    user_mode_err "User-mode instance owner (${UM_OWNER_UID}:${UM_OWNER_GID}) does not match current account (${current_uid}:${current_gid}). Refusing operation."
    return 1
  fi
  local cfg_canon_home
  cfg_canon_home="$(user_mode_canon_dir "${UM_HOME_DIR}" 2>/dev/null || echo "")"
  if [ -z "${cfg_canon_home}" ] || [ "${cfg_canon_home}" != "${canon_home}" ]; then
    user_mode_err "User-mode configuration home_dir (${UM_HOME_DIR}) does not match target directory (${canon_home}). Refusing cross-instance operation."
    return 1
  fi
  if [ -z "${UM_DATA_DIR}" ] || [ -z "${UM_RUN_DIR}" ] || [ -z "${UM_LOG_DIR}" ] || [ -z "${UM_BACKUP_DIR}" ] || [ -z "${UM_HTTP_ADDR}" ] || [ -z "${UM_MANAGER_ADDR}" ] || [ -z "${UM_INGRESS_CONTROL_ADDR}" ]; then
    user_mode_err "Incomplete user-mode configuration in ${cfg_path}. Refusing operation."
    return 1
  fi
  local run_owner_file="${UM_RUN_DIR}/.cpamp-instance-home"
  if [ -e "${run_owner_file}" ] || [ -L "${run_owner_file}" ]; then
    if [ -L "${run_owner_file}" ] || [ ! -f "${run_owner_file}" ] || [ "$(cat "${run_owner_file}")" != "${canon_home}" ]; then
      user_mode_err "Invalid or foreign instance owner marker ${run_owner_file}; refusing operation for ${canon_home}."
      return 1
    fi
  fi
  return 0
}

user_mode_query_pid_start() {
  local pid="$1"
  if [ -r "/proc/${pid}/stat" ]; then
    awk '
      {
        idx = match($0, /\)[^)]*$/)
        if (idx > 0) {
          rest = substr($0, idx + 2)
          n = split(rest, f, /[[:space:]]+/)
          if (n >= 20) {
            print f[20]
            exit
          }
        }
      }
    ' "/proc/${pid}/stat" 2>/dev/null && return 0
  fi
  ps -o lstart= -p "${pid}" 2>/dev/null | sed 's/^[[:space:]]*//;s/[[:space:]]*$//'
}

user_mode_query_pid_cmd() {
  local pid="$1"
  if [ -r "/proc/${pid}/cmdline" ]; then
    tr '\0' ' ' < "/proc/${pid}/cmdline" 2>/dev/null | sed 's/[[:space:]]*$//'
    return 0
  fi
  ps -o command= -p "${pid}" 2>/dev/null | sed 's/^[[:space:]]*//;s/[[:space:]]*$//'
}

user_mode_query_pid_uid() {
  local pid="$1"
  if [ -r "/proc/${pid}/status" ]; then
    awk '/^Uid:/ { print $2; exit }' "/proc/${pid}/status" 2>/dev/null && return 0
  fi
  ps -o uid= -p "${pid}" 2>/dev/null | tr -d '[:space:]'
}

# Acquires an exclusive atomic lifecycle lock under ${UM_HOME_DIR} to serialize
# concurrent start/stop/restart/upgrade/migrate commands.
user_mode_acquire_lifecycle_lock() {
  local home="$1"
  local lock_dir="${home}/.cpamp-user-lifecycle.lock"
  if [ -L "${lock_dir}" ]; then
    user_mode_err "Refusing symlink lifecycle lock at ${lock_dir}."
    return 1
  fi
  local attempts=0
  while ! mkdir -m 0700 "${lock_dir}" 2>/dev/null; do
    # Inspect holder; reclaim only if holder PID+start is verified dead.
    if [ -f "${lock_dir}/owner" ]; then
      local hpid="" hstart="" line
      while IFS= read -r line || [ -n "${line}" ]; do
        case "${line}" in
          pid=*) hpid="${line#pid=}" ;;
          start=*) hstart="${line#start=}" ;;
        esac
      done < "${lock_dir}/owner"
      if [[ "${hpid}" =~ ^[1-9][0-9]*$ ]]; then
        if ! kill -0 "${hpid}" 2>/dev/null; then
          rm -rf "${lock_dir}" 2>/dev/null || true
          continue
        fi
        local live_start
        live_start="$(user_mode_query_pid_start "${hpid}" 2>/dev/null || echo "")"
        if [ -n "${hstart}" ] && [ -n "${live_start}" ] && [ "${live_start}" != "${hstart}" ]; then
          rm -rf "${lock_dir}" 2>/dev/null || true
          continue
        fi
      fi
    fi
    attempts=$((attempts + 1))
    if [ "${attempts}" -ge 25 ]; then
      user_mode_err "Another user-mode lifecycle operation is already in progress for ${home} (${lock_dir})."
      return 1
    fi
    sleep 0.2
  done
  local my_start
  my_start="$(user_mode_query_pid_start "$$" 2>/dev/null || echo "")"
  printf 'pid=%s\nstart=%s\n' "$$" "${my_start}" > "${lock_dir}/owner"
  chmod 0600 "${lock_dir}/owner"
  UM_LOCK_DIR="${lock_dir}"
  return 0
}

user_mode_release_lifecycle_lock() {
  if [ -n "${UM_LOCK_DIR}" ] && [ -d "${UM_LOCK_DIR}" ] && [ ! -L "${UM_LOCK_DIR}" ]; then
    rm -rf "${UM_LOCK_DIR}" 2>/dev/null || true
  fi
  UM_LOCK_DIR=""
}

# Sets UM_REC_STATE (missing|active|stale|invalid|conflict), UM_REC_PID, UM_REC_START.
# Optional expected_role (launcher|manager|ingress) verifies process owner UID and binary/command.
user_mode_inspect_pid_file() {
  local file="$1"
  local expected_role="${2:-}"
  UM_REC_STATE="missing"
  UM_REC_PID=""
  UM_REC_START=""
  if [ ! -e "${file}" ]; then
    return 0
  fi
  if [ -L "${file}" ] || [ ! -f "${file}" ]; then
    UM_REC_STATE="invalid"
    return 0
  fi
  local pid="" start="" binary="" line
  while IFS= read -r line || [ -n "${line}" ]; do
    case "${line}" in
      pid=*) pid="${line#pid=}" ;;
      start=*) start="${line#start=}" ;;
      binary=*) binary="${line#binary=}" ;;
    esac
  done < "${file}"
  if [[ ! "${pid}" =~ ^[1-9][0-9]*$ ]]; then
    UM_REC_STATE="invalid"
    return 0
  fi
  UM_REC_PID="${pid}"
  UM_REC_START="${start}"
  if ! kill -0 "${pid}" 2>/dev/null; then
    UM_REC_STATE="stale"
    return 0
  fi
  if [ -z "${start}" ]; then
    UM_REC_STATE="conflict"
    return 0
  fi
  local live_start live_uid current_uid
  live_start="$(user_mode_query_pid_start "${pid}" 2>/dev/null || echo "")"
  if [ -z "${live_start}" ] || [ "${live_start}" != "${start}" ]; then
    UM_REC_STATE="stale"
    return 0
  fi
  current_uid="$(id -u)"
  live_uid="$(user_mode_query_pid_uid "${pid}" 2>/dev/null || echo "")"
  if [ -n "${live_uid}" ] && [ "${live_uid}" != "${current_uid}" ]; then
    UM_REC_STATE="conflict"
    return 0
  fi
  if [ -n "${expected_role}" ]; then
    # On Linux, prefer kernel /proc/<pid>/exe + NUL-delimited /proc/<pid>/cmdline over
    # PID-record text or flattened command substrings so identity cannot be spoofed.
    if [ -r "/proc/${pid}/cmdline" ] && [ -L "/proc/${pid}/exe" ]; then
      local live_exe="" expected_exe=""
      live_exe="$(readlink "/proc/${pid}/exe" 2>/dev/null || echo "")"
      live_exe="${live_exe% (deleted)}"
      case "${expected_role}" in
        launcher) expected_exe="${UM_HOME_DIR:-}/bin/cpamp-launcher" ;;
        manager)  expected_exe="${UM_HOME_DIR:-}/bin/cpamp" ;;
        ingress)  expected_exe="${UM_HOME_DIR:-}/bin/cpamp-ingress" ;;
      esac
      local argv_list=()
      local arg=""
      while IFS= read -r -d '' arg; do
        argv_list+=("${arg}")
      done < "/proc/${pid}/cmdline" 2>/dev/null || true
      # On Linux, require exact kernel /proc/<pid>/exe match for compiled ELF binaries.
      # Script interpreter argv[1] match is permitted ONLY when expected_exe itself is a
      # non-ELF script (shebang '#!') and the kernel exe is a shell/env interpreter.
      local exe_ok=0
      if [ -n "${expected_exe}" ]; then
        if [ "${live_exe}" = "${expected_exe}" ]; then
          exe_ok=1
        elif [ -r "${expected_exe}" ] && [ "$(head -c 2 "${expected_exe}" 2>/dev/null || true)" = "#!" ]; then
          case "$(basename "${live_exe}")" in
            sh|bash|dash|env)
              if [ "${#argv_list[@]}" -ge 2 ] && [ "${argv_list[1]}" = "${expected_exe}" ]; then
                exe_ok=1
              fi
              ;;
          esac
        fi
      fi
      if [ "${exe_ok}" -ne 1 ]; then
        UM_REC_STATE="conflict"
        return 0
      fi
      if [ "${expected_role}" = "launcher" ] && [ -n "${UM_HOME_DIR:-}" ]; then
        local has_mode=0 has_home=0 idx=0
        while [ "${idx}" -lt "${#argv_list[@]}" ]; do
          case "${argv_list[${idx}]}" in
            --mode=native-user) has_mode=1 ;;
            --mode)
              if [ $((idx + 1)) -lt "${#argv_list[@]}" ] && [ "${argv_list[$((idx + 1))]}" = "native-user" ]; then
                has_mode=1
              fi
              ;;
            --home="${UM_HOME_DIR}") has_home=1 ;;
            --home)
              if [ $((idx + 1)) -lt "${#argv_list[@]}" ] && [ "${argv_list[$((idx + 1))]}" = "${UM_HOME_DIR}" ]; then
                has_home=1
              fi
              ;;
          esac
          idx=$((idx + 1))
        done
        if [ "${has_mode}" -ne 1 ] || [ "${has_home}" -ne 1 ]; then
          UM_REC_STATE="conflict"
          return 0
        fi
      fi
    else
      local live_cmd
      live_cmd="$(user_mode_query_pid_cmd "${pid}" 2>/dev/null || echo "")"
      case "${expected_role}" in
        launcher)
          if [[ "${live_cmd}" != *"cpamp-launcher"* ]] || [[ "${live_cmd}" != *"native-user"* ]]; then
            UM_REC_STATE="conflict"
            return 0
          fi
          if [ -n "${UM_HOME_DIR:-}" ] && [[ " ${live_cmd} " != *" --home=${UM_HOME_DIR} "* ]] && [[ " ${live_cmd} " != *" --home ${UM_HOME_DIR} "* ]]; then
            UM_REC_STATE="conflict"
            return 0
          fi
          ;;
        manager)
          if [[ "${live_cmd}" != *"cpamp"* ]] || [[ "${live_cmd}" == *"cpamp-ingress"* ]] || [[ "${live_cmd}" == *"cpamp-launcher"* ]]; then
            UM_REC_STATE="conflict"
            return 0
          fi
          if [ -n "${UM_HOME_DIR:-}" ] && [[ " ${live_cmd} " != *" ${UM_HOME_DIR}/bin/cpamp "* ]] && [[ "${live_cmd}" != "${UM_HOME_DIR}/bin/cpamp"* ]]; then
            UM_REC_STATE="conflict"
            return 0
          fi
          ;;
        ingress)
          if [[ "${live_cmd}" != *"cpamp-ingress"* ]]; then
            UM_REC_STATE="conflict"
            return 0
          fi
          if [ -n "${UM_HOME_DIR:-}" ] && [[ " ${live_cmd} " != *" ${UM_HOME_DIR}/bin/cpamp-ingress "* ]] && [[ "${live_cmd}" != "${UM_HOME_DIR}/bin/cpamp-ingress"* ]]; then
            UM_REC_STATE="conflict"
            return 0
          fi
          ;;
      esac
    fi
  fi
  UM_REC_STATE="active"
  return 0
}

user_mode_pid_matches_pinned() {
  local pid="$1"
  local pinned_start="$2"
  if ! kill -0 "${pid}" 2>/dev/null; then
    return 1
  fi
  local live_start
  live_start="$(user_mode_query_pid_start "${pid}" 2>/dev/null || echo "")"
  [ -n "${live_start}" ] && [ "${live_start}" = "${pinned_start}" ]
}

user_mode_stop_verified_pid() {
  local file="$1"
  local role="$2"
  local timeout_sec="${3:-15}"
  user_mode_inspect_pid_file "${file}" "${role}"
  case "${UM_REC_STATE}" in
    missing) return 0 ;;
    stale | invalid)
      rm -f "${file}"
      return 0
      ;;
    conflict)
      user_mode_err "Refusing to signal ${role}: PID file ${file} could not be strongly verified for this instance."
      return 1
      ;;
    active)
      # Pin original PID + start marker so escalation NEVER signals a reused or replaced process.
      local pinned_pid="${UM_REC_PID}"
      local pinned_start="${UM_REC_START}"
      kill -TERM "${pinned_pid}" 2>/dev/null || true
      local waited=0
      while [ "${waited}" -lt $((timeout_sec * 5)) ]; do
        if ! user_mode_pid_matches_pinned "${pinned_pid}" "${pinned_start}"; then
          rm -f "${file}"
          return 0
        fi
        sleep 0.2
        waited=$((waited + 1))
      done
      if user_mode_pid_matches_pinned "${pinned_pid}" "${pinned_start}"; then
        kill -KILL "${pinned_pid}" 2>/dev/null || true
        sleep 0.3
      fi
      if user_mode_pid_matches_pinned "${pinned_pid}" "${pinned_start}"; then
        user_mode_err "Failed to stop ${role} (PID ${pinned_pid})."
        return 1
      fi
      rm -f "${file}"
      return 0
      ;;
  esac
}

user_mode_check_no_upgrade_lock() {
  local target_home="$1"
  local lock_dir="${target_home}/.upgrade.lock"
  if [ -L "${lock_dir}" ]; then
    user_mode_err "Refusing to proceed: symlink upgrade lock detected at ${lock_dir}."
    return 1
  fi
  if [ -d "${lock_dir}" ]; then
    local lock_token="${CPAMP_UPGRADE_LOCK_TOKEN:-}"
    if [ -n "${lock_token}" ] && [ -f "${lock_dir}/token" ] && [ "$(cat "${lock_dir}/token" 2>/dev/null)" = "${lock_token}" ]; then
      return 0
    fi
    if [ -e "${lock_dir}/swapping" ]; then
      user_mode_err "Incomplete upgrade swap detected (${lock_dir}/swapping). Resolve or restore from backup before starting."
      return 1
    fi
    if [ -f "${lock_dir}/pid" ]; then
      local lpid
      lpid="$(cat "${lock_dir}/pid" 2>/dev/null || echo "")"
      if [[ "${lpid}" =~ ^[1-9][0-9]*$ ]] && kill -0 "${lpid}" 2>/dev/null; then
        user_mode_err "Another upgrade operation (PID ${lpid}) holds ${lock_dir}."
        return 1
      fi
    fi
    user_mode_err "Stale upgrade lock exists at ${lock_dir}. Inspect and clean it after confirming no upgrade is running."
    return 1
  fi
  return 0
}

user_mode_start_locked() {
  user_mode_validate_dir_owned "${UM_DATA_DIR}" "data directory" || return 1
  user_mode_ensure_private_dir "${UM_RUN_DIR}" "run directory" 1 || return 1
  user_mode_ensure_private_dir "${UM_LOG_DIR}" "log directory" 1 || return 1

  # Verify run_dir is not bound to another instance before touching any PID/log state.
  local run_owner_file="${UM_RUN_DIR}/.cpamp-instance-home"
  if [ -L "${run_owner_file}" ]; then
    user_mode_err "Refusing symlink run-dir owner marker: ${run_owner_file}"
    return 1
  fi
  if [ -f "${run_owner_file}" ]; then
    local bound_home
    bound_home="$(cat "${run_owner_file}" 2>/dev/null | tr -d '\r\n')"
    if [ -n "${bound_home}" ] && [ "${bound_home}" != "${UM_HOME_DIR}" ]; then
      user_mode_err "run_dir (${UM_RUN_DIR}) is bound to another instance (${bound_home}). Refusing cross-instance operation."
      return 1
    fi
  fi

  local launcher_bin="${UM_HOME_DIR}/bin/cpamp-launcher"
  if [ -L "${launcher_bin}" ] || [ ! -x "${launcher_bin}" ]; then
    user_mode_err "User-mode launcher binary not found or not executable: ${launcher_bin}"
    return 1
  fi

  local pid_file="${UM_RUN_DIR}/cpamp.pid"
  local mgr_pid_file="${UM_RUN_DIR}/manager.pid"
  local ing_pid_file="${UM_RUN_DIR}/ingress.pid"
  local ready_file="${UM_RUN_DIR}/launcher.ready"
  local log_file="${UM_LOG_DIR}/cpamp.log"
  if [ -L "${log_file}" ]; then
    user_mode_err "Refusing symlink log file: ${log_file}"
    return 1
  fi

  user_mode_inspect_pid_file "${pid_file}" "launcher"
  case "${UM_REC_STATE}" in
    active)
      local lpid="${UM_REC_PID}"
      user_mode_inspect_pid_file "${mgr_pid_file}" "manager"
      local mgr_state="${UM_REC_STATE}"
      user_mode_inspect_pid_file "${ing_pid_file}" "ingress"
      local ing_state="${UM_REC_STATE}"
      if [ "${mgr_state}" = "active" ] && [ "${ing_state}" = "active" ] && [ -f "${ready_file}" ] && [ ! -L "${ready_file}" ]; then
        user_mode_info "cpamp (user-external) is already running (PID ${lpid}, listen ${UM_HTTP_ADDR})."
        return 0
      fi
      user_mode_info "Existing user-mode instance (PID ${lpid}) is degraded; stopping before restart."
      user_mode_stop_locked || return 1
      ;;
    conflict)
      user_mode_err "PID conflict in ${pid_file}; refusing to start."
      return 1
      ;;
    stale | invalid)
      rm -f "${pid_file}" "${ready_file}"
      ;;
  esac

  user_mode_stop_verified_pid "${ing_pid_file}" "ingress" 10 || return 1
  user_mode_stop_verified_pid "${mgr_pid_file}" "manager" 10 || return 1
  rm -f "${ready_file}"

  touch "${log_file}"
  chmod 0600 "${log_file}"

  local startup_timeout="${CPAMP_STARTUP_TIMEOUT_SEC:-30}"
  if [[ ! "${startup_timeout}" =~ ^[1-9][0-9]*$ ]]; then
    startup_timeout=30
  fi

  local candidate_tok="${UM_UPGRADE_CANDIDATE_TOKEN:-}"
  if [ -n "${candidate_tok}" ]; then
    nohup env -u CPAMP_UPGRADE_LOCK_TOKEN \
      CPAMP_USER_UPGRADE_CANDIDATE_TOKEN="${candidate_tok}" \
      "${launcher_bin}" --mode=native-user --home="${UM_HOME_DIR}" \
      >> "${log_file}" 2>&1 < /dev/null &
  else
    nohup env -u CPAMP_UPGRADE_LOCK_TOKEN -u CPAMP_USER_UPGRADE_CANDIDATE_TOKEN \
      "${launcher_bin}" --mode=native-user --home="${UM_HOME_DIR}" \
      >> "${log_file}" 2>&1 < /dev/null &
  fi
  local spawned_pid=$!
  local spawned_start
  spawned_start="$(user_mode_query_pid_start "${spawned_pid}" 2>/dev/null || echo "")"

  local waited=0
  local max_ticks=$((startup_timeout * 5))
  while [ "${waited}" -lt "${max_ticks}" ]; do
    if ! kill -0 "${spawned_pid}" 2>/dev/null; then
      user_mode_err "cpamp-launcher exited during startup. Recent log:"
      tail -n 30 "${log_file}" >&2 || true
      return 1
    fi
    if [ -f "${ready_file}" ] && [ ! -L "${ready_file}" ]; then
      user_mode_inspect_pid_file "${mgr_pid_file}" "manager"
      local m_state="${UM_REC_STATE}" m_pid="${UM_REC_PID}"
      user_mode_inspect_pid_file "${ing_pid_file}" "ingress"
      local i_state="${UM_REC_STATE}" i_pid="${UM_REC_PID}"
      if [ "${m_state}" = "active" ] && [ "${i_state}" = "active" ]; then
        user_mode_info "cpamp (user-external) started (launcher PID ${spawned_pid}, manager PID ${m_pid}, ingress PID ${i_pid})."
        user_mode_info "Listen: ${UM_HTTP_ADDR} | Public origin: ${UM_PUBLIC_ORIGIN}"
        user_mode_info "Log: ${log_file}"
        return 0
      fi
    fi
    sleep 0.2
    waited=$((waited + 1))
  done

  user_mode_err "Timed out waiting ${startup_timeout}s for cpamp (user-external) readiness; initiating graceful stop."
  if [ -n "${spawned_start}" ] && user_mode_pid_matches_pinned "${spawned_pid}" "${spawned_start}"; then
    kill -TERM "${spawned_pid}" 2>/dev/null || true
    local stop_wait=0
    local stop_ticks=$(((UM_DRAIN_TIMEOUT_SEC + 15) * 5))
    while [ "${stop_wait}" -lt "${stop_ticks}" ]; do
      if ! user_mode_pid_matches_pinned "${spawned_pid}" "${spawned_start}"; then
        break
      fi
      sleep 0.2
      stop_wait=$((stop_wait + 1))
    done
    if user_mode_pid_matches_pinned "${spawned_pid}" "${spawned_start}"; then
      kill -KILL "${spawned_pid}" 2>/dev/null || true
      sleep 0.3
    fi
  fi
  user_mode_stop_verified_pid "${ing_pid_file}" "ingress" 10 || true
  user_mode_stop_verified_pid "${mgr_pid_file}" "manager" 10 || true
  rm -f "${ready_file}" "${pid_file}"
  tail -n 30 "${log_file}" >&2 || true
  return 1
}

user_mode_stop_locked() {
  local pid_file="${UM_RUN_DIR}/cpamp.pid"
  local mgr_pid_file="${UM_RUN_DIR}/manager.pid"
  local ing_pid_file="${UM_RUN_DIR}/ingress.pid"
  local ready_file="${UM_RUN_DIR}/launcher.ready"
  local drain_file="${UM_RUN_DIR}/launcher.drain"
  local token_file="${UM_RUN_DIR}/ingress-control.token"

  local stop_budget=$((UM_DRAIN_TIMEOUT_SEC + 25))
  local had_running=0

  user_mode_inspect_pid_file "${pid_file}" "launcher"
  if [ "${UM_REC_STATE}" = "active" ]; then
    had_running=1
  fi

  user_mode_stop_verified_pid "${pid_file}" "launcher" "${stop_budget}" || return 1

  # Only clean up stray children if strongly verified as belonging to this instance.
  # Never probes or signals external CPA processes.
  user_mode_inspect_pid_file "${ing_pid_file}" "ingress"
  [ "${UM_REC_STATE}" = "active" ] && had_running=1
  user_mode_stop_verified_pid "${ing_pid_file}" "ingress" 15 || return 1

  user_mode_inspect_pid_file "${mgr_pid_file}" "manager"
  [ "${UM_REC_STATE}" = "active" ] && had_running=1
  user_mode_stop_verified_pid "${mgr_pid_file}" "manager" 15 || return 1

  rm -f "${ready_file}" "${drain_file}" "${token_file}"
  if [ "${had_running}" -eq 1 ]; then
    user_mode_info "cpamp (user-external) stopped. External CPA was not touched."
  else
    user_mode_info "cpamp (user-external) is not running."
  fi
  return 0
}

user_mode_start() {
  local target_home="$1"
  user_mode_require_linux || return 1
  user_mode_reject_root || return 1
  user_mode_check_no_upgrade_lock "${target_home}" || return 1
  user_mode_load_config "${target_home}" || return 1
  user_mode_acquire_lifecycle_lock "${UM_HOME_DIR}" || return 1
  local rc=0
  user_mode_start_locked || rc=$?
  user_mode_release_lifecycle_lock
  return "${rc}"
}

user_mode_stop() {
  local target_home="$1"
  user_mode_require_linux || return 1
  user_mode_reject_root || return 1
  user_mode_load_config "${target_home}" || return 1
  user_mode_acquire_lifecycle_lock "${UM_HOME_DIR}" || return 1
  local rc=0
  user_mode_stop_locked || rc=$?
  user_mode_release_lifecycle_lock
  return "${rc}"
}

user_mode_restart() {
  local target_home="$1"
  user_mode_require_linux || return 1
  user_mode_reject_root || return 1
  user_mode_check_no_upgrade_lock "${target_home}" || return 1
  user_mode_load_config "${target_home}" || return 1
  user_mode_acquire_lifecycle_lock "${UM_HOME_DIR}" || return 1
  local rc=0
  if user_mode_stop_locked; then
    user_mode_start_locked || rc=$?
  else
    rc=$?
  fi
  user_mode_release_lifecycle_lock
  return "${rc}"
}

user_mode_status() {
  local target_home="$1"
  user_mode_require_linux || return 1
  user_mode_reject_root || return 1
  user_mode_load_config "${target_home}" || return 1

  local pid_file="${UM_RUN_DIR}/cpamp.pid"
  local mgr_pid_file="${UM_RUN_DIR}/manager.pid"
  local ing_pid_file="${UM_RUN_DIR}/ingress.pid"
  local ready_file="${UM_RUN_DIR}/launcher.ready"
  local log_file="${UM_LOG_DIR}/cpamp.log"

  user_mode_inspect_pid_file "${pid_file}" "launcher"
  case "${UM_REC_STATE}" in
    active)
      local lpid="${UM_REC_PID}" degraded=0
      echo "cpamp (user-external) is running with PID ${lpid}"
      user_mode_inspect_pid_file "${mgr_pid_file}" "manager"
      if [ "${UM_REC_STATE}" = "active" ]; then
        echo "manager: running (PID ${UM_REC_PID})"
      else
        echo "manager: stopped"
        degraded=1
      fi
      user_mode_inspect_pid_file "${ing_pid_file}" "ingress"
      if [ "${UM_REC_STATE}" = "active" ]; then
        echo "ingress: running (PID ${UM_REC_PID})"
      else
        echo "ingress: stopped"
        degraded=1
      fi
      echo "Mode: ${USER_MODE_DEPLOYMENT} (2-process: manager + ingress; external CPA unmanaged)"
      echo "Listen: ${UM_HTTP_ADDR}"
      echo "Public origin: ${UM_PUBLIC_ORIGIN}"
      echo "Data dir: ${UM_DATA_DIR}"
      echo "PID file: ${pid_file}"
      echo "Log: ${log_file}"
      if [ "${degraded}" -ne 0 ] || [ ! -f "${ready_file}" ] || [ -L "${ready_file}" ]; then
        user_mode_err "cpamp (user-external) is degraded: one or more managed processes or ready state is missing."
        return 1
      fi
      return 0
      ;;
    missing)
      echo "cpamp (user-external) is not running"
      echo "Data dir: ${UM_DATA_DIR}"
      return 1
      ;;
    stale | invalid)
      echo "cpamp (user-external) is not running; stale PID file: ${pid_file}"
      return 1
      ;;
    conflict)
      user_mode_err "Status unknown: ${pid_file} points to a running process that could not be strongly verified."
      return 1
      ;;
  esac
}

user_mode_access() {
  local target_home="$1"
  shift
  local subcmd="${1:-show}"
  if [ "$#" -gt 0 ]; then
    shift
  fi
  if [ "${subcmd}" != "show" ]; then
    user_mode_err "Unsupported access subcommand '${subcmd}'. Usage: cpampctl access show [--user-mode] [--home <dir>]"
    return 1
  fi

  user_mode_require_linux || return 1
  user_mode_reject_root || return 1
  user_mode_load_config "${target_home}" || return 1

  local manager_bin="${UM_HOME_DIR}/bin/cpamp"
  if [ -L "${manager_bin}" ] || [ ! -x "${manager_bin}" ]; then
    user_mode_err "Manager binary not found or not executable: ${manager_bin}"
    return 1
  fi

  local token_file="${UM_RUN_DIR}/ingress-control.token"
  if [ -L "${token_file}" ] || [ ! -f "${token_file}" ]; then
    user_mode_err "Instance ingress control token is missing (${token_file}). Start this user-mode instance first with: ./cpampctl start"
    return 1
  fi

  # Strip --user-mode/--home and reject BOTH single-dash and double-dash Go flag overrides
  # so this instance's control token is never redirected to another endpoint or DB.
  local forwarded=()
  while [ "$#" -gt 0 ]; do
    case "$1" in
      --user-mode) shift ;;
      --home) shift 2 ;;
      --home=*) shift ;;
      -db-path | -db-path=* | --db-path | --db-path=* | \
      -ingress-control-url | -ingress-control-url=* | --ingress-control-url | --ingress-control-url=* | \
      -origin | -origin=* | --origin | --origin=*)
        user_mode_err "Refusing override flag '$1' in user-mode access show; control URL, DB path, and origin are bound to this instance."
        return 1
        ;;
      *) forwarded+=("$1"); shift ;;
    esac
  done

  env -u CPAMP_INGRESS_CONTROL_TOKEN \
    CPAMP_DEPLOYMENT_PROFILE="${USER_MODE_PROFILE}" \
    CPAMP_INGRESS_CONTROL_REQUIRE_TOKEN=1 \
    CPAMP_INGRESS_CONTROL_TOKEN_FILE="${token_file}" \
    CPAMP_INGRESS_CONTROL_URL="http://${UM_INGRESS_CONTROL_ADDR}" \
    CPAMP_PUBLIC_ORIGIN="${UM_PUBLIC_ORIGIN}" \
    "${manager_bin}" access show \
      --db-path "${UM_DATA_DIR}/usage.sqlite" \
      --origin "${UM_PUBLIC_ORIGIN}" \
      --ingress-control-url "http://${UM_INGRESS_CONTROL_ADDR}" \
      ${forwarded[@]+"${forwarded[@]}"}
}

user_mode_logs() {
  local target_home="$1"
  shift
  user_mode_require_linux || return 1
  user_mode_reject_root || return 1
  user_mode_load_config "${target_home}" || return 1

  local log_file="${UM_LOG_DIR}/cpamp.log"
  local option="80"
  while [ "$#" -gt 0 ]; do
    case "$1" in
      --user-mode) shift ;;
      --home) shift 2 ;;
      --home=*) shift ;;
      *) option="$1"; shift ;;
    esac
  done

  if [ "${option}" != "-f" ] && [ "${option}" != "--follow" ] && ! [[ "${option}" =~ ^[1-9][0-9]*$ ]]; then
    user_mode_err "Invalid log option: ${option}"
    return 1
  fi
  if [ -L "${log_file}" ] || [ ! -f "${log_file}" ]; then
    user_mode_err "Log file does not exist yet: ${log_file}"
    return 1
  fi
  if [ "${option}" = "-f" ] || [ "${option}" = "--follow" ]; then
    tail -n 80 -f "${log_file}"
    return 0
  fi
  tail -n "${option}" "${log_file}"
}

user_mode_copy_bundle_files() {
  local src_dir="$1"
  local dst_dir="$2"
  local canon_src canon_dst
  canon_src="$(user_mode_canon_dir "${src_dir}")" || return 1
  canon_dst="$(user_mode_canon_dir "${dst_dir}")" || return 1
  if [ "${canon_src}" = "${canon_dst}" ]; then
    return 0
  fi

  user_mode_ensure_private_dir "${canon_dst}" "target home directory" 1 || return 1
  user_mode_ensure_private_dir "${canon_dst}/bin" "target bin directory" 1 || return 1

  local required_bins=("cpamp" "cpamp-ingress" "cpamp-launcher")
  local b
  for b in "${required_bins[@]}"; do
    if [ -L "${canon_src}/bin/${b}" ] || [ ! -f "${canon_src}/bin/${b}" ] || [ ! -x "${canon_src}/bin/${b}" ]; then
      user_mode_err "Missing required binary in source bundle: ${canon_src}/bin/${b}"
      return 1
    fi
  done

  local src_ctl="${canon_src}/cpampctl"
  [ -f "${src_ctl}" ] || src_ctl="${canon_src}/cpampctl.sh"
  if [ -L "${src_ctl}" ] || [ ! -f "${src_ctl}" ]; then
    user_mode_err "Missing cpampctl script in source bundle: ${canon_src}"
    return 1
  fi

  local src_helper="${canon_src}/bin/cpamp-user-mode.sh"
  [ -f "${src_helper}" ] || src_helper="${canon_src}/cpamp-user-mode.sh"
  if [ -L "${src_helper}" ] || [ ! -f "${src_helper}" ]; then
    user_mode_err "Missing cpamp-user-mode.sh helper in source bundle: ${canon_src}"
    return 1
  fi

  cp -f "${src_ctl}" "${canon_dst}/cpampctl" && chmod 0755 "${canon_dst}/cpampctl" || return 1
  cp -f "${src_helper}" "${canon_dst}/bin/cpamp-user-mode.sh" && chmod 0755 "${canon_dst}/bin/cpamp-user-mode.sh" || return 1
  for b in "${required_bins[@]}"; do
    cp -f "${canon_src}/bin/${b}" "${canon_dst}/bin/${b}" && chmod 0755 "${canon_dst}/bin/${b}" || return 1
  done
  if [ -f "${canon_src}/bin/cpamp-native-launcher" ] && [ ! -L "${canon_src}/bin/cpamp-native-launcher" ]; then
    cp -f "${canon_src}/bin/cpamp-native-launcher" "${canon_dst}/bin/cpamp-native-launcher" && chmod 0755 "${canon_dst}/bin/cpamp-native-launcher" || return 1
  fi
  if [ -f "${canon_src}/VERSION" ] && [ ! -L "${canon_src}/VERSION" ]; then
    cp -f "${canon_src}/VERSION" "${canon_dst}/VERSION" && chmod 0644 "${canon_dst}/VERSION" || return 1
  fi
  return 0
}

user_mode_install() {
  local default_target_home="$1"
  shift
  user_mode_require_linux || return 1
  user_mode_reject_root || return 1
  user_mode_reject_conflicting_env || return 1

  local target_home="${default_target_home}"
  local http_addr="127.0.0.1:18317"
  local manager_addr="127.0.0.1:18319"
  local ingress_control_addr="127.0.0.1:18320"
  local public_origin=""
  local data_dir=""
  local run_dir=""
  local log_dir=""
  local backup_dir=""
  local drain_timeout_sec=30
  local no_start=0

  while [ "$#" -gt 0 ]; do
    case "$1" in
      --user-mode) shift ;;
      --home) target_home="$2"; shift 2 ;;
      --home=*) target_home="${1#--home=}"; shift ;;
      --http-addr) http_addr="$2"; shift 2 ;;
      --http-addr=*) http_addr="${1#--http-addr=}"; shift ;;
      --manager-addr) manager_addr="$2"; shift 2 ;;
      --manager-addr=*) manager_addr="${1#--manager-addr=}"; shift ;;
      --ingress-control-addr) ingress_control_addr="$2"; shift 2 ;;
      --ingress-control-addr=*) ingress_control_addr="${1#--ingress-control-addr=}"; shift ;;
      --public-origin) public_origin="$2"; shift 2 ;;
      --public-origin=*) public_origin="${1#--public-origin=}"; shift ;;
      --data-dir) data_dir="$2"; shift 2 ;;
      --data-dir=*) data_dir="${1#--data-dir=}"; shift ;;
      --run-dir) run_dir="$2"; shift 2 ;;
      --run-dir=*) run_dir="${1#--run-dir=}"; shift ;;
      --log-dir) log_dir="$2"; shift 2 ;;
      --log-dir=*) log_dir="${1#--log-dir=}"; shift ;;
      --backup-dir) backup_dir="$2"; shift 2 ;;
      --backup-dir=*) backup_dir="${1#--backup-dir=}"; shift ;;
      --drain-timeout) drain_timeout_sec="$2"; shift 2 ;;
      --drain-timeout=*) drain_timeout_sec="${1#--drain-timeout=}"; shift ;;
      --no-start) no_start=1; shift ;;
      *)
        user_mode_err "Unknown option for install --user-mode: $1"
        return 1
        ;;
    esac
  done

  user_mode_check_no_symlink_path "${target_home}" || return 1
  if [ -e "${target_home}" ]; then
    user_mode_validate_dir_owned "${target_home}" "target home directory" || return 1
  else
    local home_parent
    home_parent="$(dirname "${target_home}")"
    user_mode_validate_dir_owned "${home_parent}" "parent of target home directory" || return 1
    mkdir -m 0700 "${target_home}" || return 1
  fi

  local canon_home
  canon_home="$(user_mode_canon_dir "${target_home}")" || return 1
  data_dir="${data_dir:-${canon_home}/data}"
  run_dir="${run_dir:-${canon_home}/run}"
  log_dir="${log_dir:-${canon_home}/logs}"
  backup_dir="${backup_dir:-${canon_home}/backups}"

  user_mode_check_no_symlink_path "${data_dir}" || return 1
  user_mode_check_no_symlink_path "${run_dir}" || return 1
  user_mode_check_no_symlink_path "${log_dir}" || return 1
  user_mode_check_no_symlink_path "${backup_dir}" || return 1

  user_mode_detect_system_conflict "${canon_home}" "${data_dir}" "${run_dir}" || return 1

  if user_mode_has_marker_or_config "${canon_home}"; then
    user_mode_err "Target ${canon_home} is already configured as a user-mode instance. Refusing to overwrite. Use './cpampctl start' or './cpampctl initialize'."
    return 1
  fi
  if [ -e "${data_dir}/usage.sqlite" ] || [ -e "${data_dir}/data.key" ]; then
    user_mode_err "Target data directory ${data_dir} already contains database or key files. Refusing to overwrite existing data. Use migrate-from-v1 --user-mode or choose a fresh directory."
    return 1
  fi

  user_mode_validate_host_port "http_addr" "${http_addr}" 0 || return 1
  user_mode_validate_host_port "manager_addr" "${manager_addr}" 1 || return 1
  user_mode_validate_host_port "ingress_control_addr" "${ingress_control_addr}" 1 || return 1

  local p_http p_mgr p_ctrl
  p_http="$(user_mode_port_of "${http_addr}")"
  p_mgr="$(user_mode_port_of "${manager_addr}")"
  p_ctrl="$(user_mode_port_of "${ingress_control_addr}")"
  if [ "${p_http}" = "${p_mgr}" ] || [ "${p_http}" = "${p_ctrl}" ] || [ "${p_mgr}" = "${p_ctrl}" ]; then
    user_mode_err "Ports for --http-addr (${p_http}), --manager-addr (${p_mgr}), and --ingress-control-addr (${p_ctrl}) must be distinct."
    return 1
  fi

  if [ -z "${public_origin}" ]; then
    public_origin="http://$(user_mode_probe_addr_of "${http_addr}")"
  fi
  public_origin="${public_origin%/}"
  if [[ ! "${public_origin}" =~ ^https?://[^/?#]+$ ]]; then
    user_mode_err "Invalid --public-origin '${public_origin}': expected http(s)://host[:port]."
    return 1
  fi
  if [[ ! "${drain_timeout_sec}" =~ ^[1-9][0-9]*$ ]] || [ "${drain_timeout_sec}" -gt 90 ]; then
    user_mode_err "Invalid --drain-timeout '${drain_timeout_sec}': expected integer 1..90."
    return 1
  fi

  # Copy bundle files if installing to a different directory than the extracted package.
  local bundle_src="${script_dir}"
  user_mode_copy_bundle_files "${bundle_src}" "${canon_home}" || return 1

  local manager_bin="${canon_home}/bin/cpamp"
  local ingress_bin="${canon_home}/bin/cpamp-ingress"
  local launcher_bin="${canon_home}/bin/cpamp-launcher"
  local req_bin
  for req_bin in "${manager_bin}" "${ingress_bin}" "${launcher_bin}"; do
    if [ -L "${req_bin}" ] || [ ! -x "${req_bin}" ]; then
      user_mode_err "Required executable missing or not executable: ${req_bin}"
      return 1
    fi
  done

  user_mode_ensure_private_dir "${data_dir}" "data directory" 1 || return 1
  user_mode_ensure_private_dir "${run_dir}" "run directory" 1 || return 1
  user_mode_ensure_private_dir "${log_dir}" "log directory" 1 || return 1
  user_mode_ensure_private_dir "${backup_dir}" "backup directory" 1 || return 1

  user_mode_write_config_atomic \
    "${canon_home}" "${data_dir}" "${run_dir}" "${log_dir}" "${backup_dir}" \
    "${http_addr}" "${manager_addr}" "${ingress_control_addr}" "${public_origin}" "${drain_timeout_sec}" || return 1

  if [ "$(uname -s 2>/dev/null)" = "Linux" ]; then
    if ! "${launcher_bin}" user-config-check --home="${canon_home}"; then
      rm -f "${canon_home}/${USER_MODE_CONFIG_FILE}" "${canon_home}/${USER_MODE_MARKER_FILE}"
      return 1
    fi
  fi

  user_mode_info "Initializing Fresh External user-mode store at ${data_dir}..."
  local init_out=""
  if ! init_out="$(env -i \
    PATH="${PATH:-/usr/local/bin:/usr/bin:/bin}" \
    HOME="${HOME:-}" \
    TMPDIR="${TMPDIR:-/tmp}" \
    TZ="${TZ:-}" \
    LANG="${LANG:-}" \
    LC_ALL="${LC_ALL:-}" \
    CPAMP_DEPLOYMENT_PROFILE="${USER_MODE_PROFILE}" \
    CPAMP_DATA_DIR="${data_dir}" \
    USAGE_DB_PATH="${data_dir}/usage.sqlite" \
    CPA_MANAGER_DATA_KEY_PATH="${data_dir}/data.key" \
    CPAMP_PUBLIC_ORIGIN="${public_origin}" \
    "${manager_bin}" initialize)"; then
    user_mode_err "Fresh initialization failed. Inspect the error above; no background service was started."
    return 1
  fi

  if [ "${no_start}" -eq 0 ]; then
    user_mode_start "${canon_home}" || return 1
  fi

  echo ""
  echo "=== CPAMP v2 User-Mode External Installation Ready ==="
  echo "Instance home:  ${canon_home}"
  echo "Data directory: ${data_dir}"
  echo "Listen address: ${http_addr}"
  echo "Public origin:  ${public_origin}"
  echo "Deployment:     ${USER_MODE_DEPLOYMENT} (2-process: manager + ingress; independent external CPA)"
  local full_setup_url=""
  local rel_handoff
  rel_handoff="$(printf '%s\n' "${init_out}" | grep -E '^/\.well-known/cpamp-bootstrap/ui#handoff=' | head -n 1 || true)"
  if [ -n "${rel_handoff}" ]; then
    full_setup_url="${UM_PUBLIC_ORIGIN}${rel_handoff}"
  fi
  echo ""
  echo "--- One-Time Setup Claim (NOT written to logs) ---"
  if [ -n "${full_setup_url}" ]; then
    echo "Setup URL: ${full_setup_url}"
  else
    printf '%s\n' "${init_out}"
  fi
  echo "--------------------------------------------------"
  echo ""
  echo "Next steps:"
  echo "  1. Open the setup URL above in your browser, set your administrator key, and connect your independent External CPA."
  echo "  2. Daily commands (from ${canon_home}):"
  echo "       ./cpampctl status | start | stop | restart | access show | logs"
  echo "  3. If the one-time setup link expires before completion:"
  echo "       ./cpampctl stop && ./cpampctl initialize && ./cpampctl start"
  return 0
}

user_mode_initialize() {
  local target_home="$1"
  user_mode_require_linux || return 1
  user_mode_reject_root || return 1
  user_mode_load_config "${target_home}" || return 1

  local manager_bin="${UM_HOME_DIR}/bin/cpamp"
  if [ -L "${manager_bin}" ] || [ ! -x "${manager_bin}" ]; then
    user_mode_err "Manager binary not found or not executable: ${manager_bin}"
    return 1
  fi

  local pid_file="${UM_RUN_DIR}/cpamp.pid"
  user_mode_inspect_pid_file "${pid_file}" "launcher"
  if [ "${UM_REC_STATE}" = "active" ]; then
    user_mode_err "Stop this user-mode instance before reissuing a setup claim: ./cpampctl stop"
    return 1
  fi

  env -i \
    PATH="${PATH:-/usr/local/bin:/usr/bin:/bin}" \
    HOME="${HOME:-}" \
    TMPDIR="${TMPDIR:-/tmp}" \
    TZ="${TZ:-}" \
    LANG="${LANG:-}" \
    LC_ALL="${LC_ALL:-}" \
    CPAMP_DEPLOYMENT_PROFILE="${USER_MODE_PROFILE}" \
    CPAMP_DATA_DIR="${UM_DATA_DIR}" \
    USAGE_DB_PATH="${UM_DATA_DIR}/usage.sqlite" \
    CPA_MANAGER_DATA_KEY_PATH="${UM_DATA_DIR}/data.key" \
    CPAMP_PUBLIC_ORIGIN="${UM_PUBLIC_ORIGIN}" \
    "${manager_bin}" initialize
}

user_mode_validate_control_prefix() {
  local p="$1"
  if [[ ! "${p}" =~ ^/[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)*$ ]]; then
    user_mode_err "Invalid --control-base-path '${p}': expected a clean path prefix such as /cpamp-admin."
    return 1
  fi
  case "${p}" in
    /v0 | /v0/* | /v1 | /v1/* | /v1beta | /v1beta/* | /health | /health/* | /.well-known | /.well-known/*)
      user_mode_err "Reserved --control-base-path '${p}' is not allowed."
      return 1
      ;;
  esac
  return 0
}

user_mode_json_extract_stage() {
  printf '%s' "$1" | awk '
    match($0, /"stage"[[:space:]]*:[[:space:]]*"[^"]*"/) {
      s = substr($0, RSTART, RLENGTH)
      sub(/^"stage"[[:space:]]*:[[:space:]]*"/, "", s)
      sub(/"$/, "", s)
      print s
      exit
    }
  '
}

user_mode_status_has_domain() {
  local status_json="$1"
  local domain="$2"
  printf '%s' "${status_json}" | grep -Fq "\"${domain}\""
}

user_mode_migrate_from_v1() {
  local default_target_home="$1"
  shift
  user_mode_require_linux || return 1
  user_mode_reject_root || return 1
  user_mode_reject_conflicting_env || return 1

  local target_home="${default_target_home}"
  local legacy_dir=""
  local source_version=""
  local data_dir=""
  local run_dir=""
  local log_dir=""
  local backup_dir=""
  local http_addr="127.0.0.1:18317"
  local manager_addr="127.0.0.1:18319"
  local ingress_control_addr="127.0.0.1:18320"
  local public_origin=""
  local control_base_path="/cpamp-admin"
  local external_url=""
  local external_key_file=""
  local cpa_version=""
  local history_mode="full"
  local hot_window=""
  local drain_timeout_sec=30
  local mode="dry-run"
  local seen_dry_run=0
  local seen_confirm=0
  local seen_rollback=0
  local rollback_dry_run=0
  local acknowledge_v2_usage=0
  local acknowledge_parity_gaps=0
  local reprove=0
  local no_start=0
  local v1_pid_file=""
  local v1_port="18317"
  local ack_days=()

  while [ "$#" -gt 0 ]; do
    case "$1" in
      --user-mode) shift ;;
      --dry-run) seen_dry_run=1; shift ;;
      --confirm) seen_confirm=1; shift ;;
      --rollback) seen_rollback=1; shift ;;
      --acknowledge-v2-usage) acknowledge_v2_usage=1; shift ;;
      --acknowledge-parity-gaps) acknowledge_parity_gaps=1; shift ;;
      --acknowledge) ack_days+=("$2"); shift 2 ;;
      --acknowledge=*) ack_days+=("${1#--acknowledge=}"); shift ;;
      --reprove) reprove=1; shift ;;
      --no-start) no_start=1; shift ;;
      --home) target_home="$2"; shift 2 ;;
      --home=*) target_home="${1#--home=}"; shift ;;
      --legacy | --source-data-dir) legacy_dir="$2"; shift 2 ;;
      --legacy=* | --source-data-dir=*) legacy_dir="${1#*=}"; shift ;;
      --source-version) source_version="$2"; shift 2 ;;
      --source-version=*) source_version="${1#--source-version=}"; shift ;;
      --data-dir) data_dir="$2"; shift 2 ;;
      --data-dir=*) data_dir="${1#--data-dir=}"; shift ;;
      --run-dir) run_dir="$2"; shift 2 ;;
      --run-dir=*) run_dir="${1#--run-dir=}"; shift ;;
      --log-dir) log_dir="$2"; shift 2 ;;
      --log-dir=*) log_dir="${1#--log-dir=}"; shift ;;
      --backup-dir | --bundle | --backup) backup_dir="$2"; shift 2 ;;
      --backup-dir=* | --bundle=* | --backup=*) backup_dir="${1#*=}"; shift ;;
      --http-addr) http_addr="$2"; shift 2 ;;
      --http-addr=*) http_addr="${1#--http-addr=}"; shift ;;
      --manager-addr) manager_addr="$2"; shift 2 ;;
      --manager-addr=*) manager_addr="${1#--manager-addr=}"; shift ;;
      --ingress-control-addr) ingress_control_addr="$2"; shift 2 ;;
      --ingress-control-addr=*) ingress_control_addr="${1#--ingress-control-addr=}"; shift ;;
      --public-origin) public_origin="$2"; shift 2 ;;
      --public-origin=*) public_origin="${1#--public-origin=}"; shift ;;
      --control-base-path) control_base_path="$2"; shift 2 ;;
      --control-base-path=*) control_base_path="${1#--control-base-path=}"; shift ;;
      --cpa-base-url | --external-url) external_url="$2"; shift 2 ;;
      --cpa-base-url=* | --external-url=*) external_url="${1#*=}"; shift ;;
      --management-key-file | --external-key-file) external_key_file="$2"; shift 2 ;;
      --management-key-file=* | --external-key-file=*) external_key_file="${1#*=}"; shift ;;
      --cpa-version) cpa_version="$2"; shift 2 ;;
      --cpa-version=*) cpa_version="${1#--cpa-version=}"; shift ;;
      --history-mode) history_mode="$2"; shift 2 ;;
      --history-mode=*) history_mode="${1#--history-mode=}"; shift ;;
      --hot-window) hot_window="$2"; shift 2 ;;
      --hot-window=*) hot_window="${1#--hot-window=}"; shift ;;
      --drain-timeout) drain_timeout_sec="$2"; shift 2 ;;
      --drain-timeout=*) drain_timeout_sec="${1#--drain-timeout=}"; shift ;;
      --v1-pid-file) v1_pid_file="$2"; shift 2 ;;
      --v1-pid-file=*) v1_pid_file="${1#--v1-pid-file=}"; shift ;;
      --v1-port) v1_port="$2"; shift 2 ;;
      --v1-port=*) v1_port="${1#--v1-port=}"; shift ;;
      *)
        user_mode_err "Unknown option for migrate-from-v1 --user-mode: $1"
        return 1
        ;;
    esac
  done

  # Resolve mode deterministically and reject conflicting flag combinations.
  if [ "${seen_confirm}" -eq 1 ] && [ "${seen_dry_run}" -eq 1 ]; then
    user_mode_err "Conflicting flags: --dry-run cannot be combined with --confirm."
    return 1
  fi
  if [ "${seen_confirm}" -eq 1 ] && [ "${seen_rollback}" -eq 1 ]; then
    user_mode_err "Conflicting flags: --confirm cannot be combined with --rollback."
    return 1
  fi
  if [ "${seen_rollback}" -eq 1 ]; then
    mode="rollback"
    if [ "${seen_dry_run}" -eq 1 ]; then
      rollback_dry_run=1
    fi
  elif [ "${seen_confirm}" -eq 1 ]; then
    mode="confirm"
  else
    mode="dry-run"
  fi

  if [ -z "${legacy_dir}" ]; then
    user_mode_err "migrate-from-v1 --user-mode requires --legacy <v1-data-dir>."
    return 1
  fi
  if [ -L "${legacy_dir}" ] || [ ! -d "${legacy_dir}" ]; then
    user_mode_err "Legacy 1.x source directory does not exist or is a symlink: ${legacy_dir}"
    return 1
  fi
  local canon_legacy
  canon_legacy="$(user_mode_canon_dir "${legacy_dir}")" || return 1

  user_mode_check_no_symlink_path "${target_home}" || return 1
  local canon_home
  canon_home="$(user_mode_canon_dir "${target_home}")" || return 1

  # If this is already a configured user-mode instance, load its persisted layout for rollback/resume.
  if [ -f "${canon_home}/${USER_MODE_CONFIG_FILE}" ]; then
    user_mode_load_config "${canon_home}" || return 1
    if [ "${data_dir:-${UM_DATA_DIR}}" != "${UM_DATA_DIR}" ] || [ "${run_dir:-${UM_RUN_DIR}}" != "${UM_RUN_DIR}" ] || [ "${log_dir:-${UM_LOG_DIR}}" != "${UM_LOG_DIR}" ]; then
      user_mode_err "Migration cannot override the existing instance data, run, or log directory."
      return 1
    fi
    if [ "${mode}" = "confirm" ]; then
      user_mode_err "This user-mode instance is already configured. Use cpampctl start, or choose a separate migration target."
      return 1
    fi
    data_dir="${UM_DATA_DIR}"
    run_dir="${UM_RUN_DIR}"
    log_dir="${UM_LOG_DIR}"
    backup_dir="${backup_dir:-${UM_BACKUP_DIR}}"
    http_addr="${UM_HTTP_ADDR}"
    manager_addr="${UM_MANAGER_ADDR}"
    ingress_control_addr="${UM_INGRESS_CONTROL_ADDR}"
    public_origin="${UM_PUBLIC_ORIGIN}"
    drain_timeout_sec="${UM_DRAIN_TIMEOUT_SEC}"
  else
    data_dir="${data_dir:-${canon_home}/data}"
    run_dir="${run_dir:-${canon_home}/run}"
    log_dir="${log_dir:-${canon_home}/logs}"
    backup_dir="${backup_dir:-${canon_home}/backups/v1-migration}"
  fi

  local manager_bin="${canon_home}/bin/cpamp"
  if [ ! -x "${manager_bin}" ] && [ -x "${script_dir}/bin/cpamp" ]; then
    manager_bin="${script_dir}/bin/cpamp"
  fi
  if [ -L "${manager_bin}" ] || [ ! -x "${manager_bin}" ]; then
    user_mode_err "Manager binary not found or not executable: ${manager_bin}"
    return 1
  fi

  # --- ROLLBACK PATH ---
  if [ "${mode}" = "rollback" ]; then
    if [ ! -f "${backup_dir}/manifest.json" ] && [ ! -f "${backup_dir}/thin-reference-manifest.json" ]; then
      if [ -f "${backup_dir}/v1-migration/manifest.json" ] || [ -f "${backup_dir}/v1-migration/thin-reference-manifest.json" ]; then
        backup_dir="${backup_dir}/v1-migration"
      fi
    fi
    if [ ! -f "${backup_dir}/manifest.json" ] && [ ! -f "${backup_dir}/thin-reference-manifest.json" ]; then
      user_mode_err "Migration backup bundle (${backup_dir}/manifest.json or thin-reference-manifest.json) is missing; refusing rollback without a verified backup bundle."
      return 1
    fi
    if [ ! -f "${data_dir}/usage.sqlite" ]; then
      user_mode_err "No v2 database found at ${data_dir}/usage.sqlite to roll back."
      return 1
    fi

    local check_json v1_ev v1_tok v2_ev v2_tok new_ev new_tok has_new
    if [ "${rollback_dry_run}" -eq 1 ]; then
      if ! check_json="$("${manager_bin}" upgrade rollback-check --legacy "${canon_legacy}" --target "${data_dir}" --bundle "${backup_dir}" --json)"; then
        user_mode_err "Failed to verify rollback bundle and v1/v2 usage state before rollback."
        return 1
      fi
      v1_ev="$(printf '%s' "${check_json}" | awk -F'[,:}]' '{for(i=1;i<=NF;i++) if($i ~ /"v1_events"/){print $(i+1); exit}}' | tr -d ' ')"
      v1_tok="$(printf '%s' "${check_json}" | awk -F'[,:}]' '{for(i=1;i<=NF;i++) if($i ~ /"v1_tokens"/){print $(i+1); exit}}' | tr -d ' ')"
      v2_ev="$(printf '%s' "${check_json}" | awk -F'[,:}]' '{for(i=1;i<=NF;i++) if($i ~ /"v2_events"/){print $(i+1); exit}}' | tr -d ' ')"
      v2_tok="$(printf '%s' "${check_json}" | awk -F'[,:}]' '{for(i=1;i<=NF;i++) if($i ~ /"v2_tokens"/){print $(i+1); exit}}' | tr -d ' ')"
      new_ev="$(printf '%s' "${check_json}" | awk -F'[,:}]' '{for(i=1;i<=NF;i++) if($i ~ /"new_v2_events"/){print $(i+1); exit}}' | tr -d ' ')"
      new_tok="$(printf '%s' "${check_json}" | awk -F'[,:}]' '{for(i=1;i<=NF;i++) if($i ~ /"new_v2_tokens"/){print $(i+1); exit}}' | tr -d ' ')"
      has_new="$(printf '%s' "${check_json}" | grep -q '"has_new_v2_usage":true' && echo 1 || echo 0)"
      echo "=== CPAMP v2 User-Mode Rollback Dry-Run (read-only) ==="
      echo "1.x source data: ${canon_legacy} (${v1_ev:-0} events, ${v1_tok:-0} tokens)"
      echo "v2 target data:  ${data_dir} (${v2_ev:-0} events, ${v2_tok:-0} tokens)"
      echo "Backup bundle:   ${backup_dir}"
      if [ "${has_new}" -eq 1 ]; then
        echo "WARNING: v2 has recorded +${new_ev} new usage events (+${new_tok} tokens) since migration."
        echo "         Returning to the original 1.x database will NOT automatically backfill these v2 events."
        echo "         Rollback will first create a full backup of the v2 data directory and requires --acknowledge-v2-usage."
      else
        echo "New v2 usage since migration: none"
      fi
      echo "No service was stopped and no files were modified."
      return 0
    fi

    # Always verify backup bundle binding + usage delta BEFORE stopping v2.
    if ! check_json="$("${manager_bin}" upgrade rollback-check --legacy "${canon_legacy}" --target "${data_dir}" --bundle "${backup_dir}" --json)"; then
      user_mode_err "Failed to verify rollback bundle binding and v1/v2 usage state before stopping v2."
      return 1
    fi
    if [ "${acknowledge_v2_usage}" -ne 1 ]; then
      new_ev="$(printf '%s' "${check_json}" | awk -F'[,:}]' '{for(i=1;i<=NF;i++) if($i ~ /"new_v2_events"/){print $(i+1); exit}}' | tr -d ' ')"
      new_tok="$(printf '%s' "${check_json}" | awk -F'[,:}]' '{for(i=1;i<=NF;i++) if($i ~ /"new_v2_tokens"/){print $(i+1); exit}}' | tr -d ' ')"
      has_new="$(printf '%s' "${check_json}" | grep -q '"has_new_v2_usage":true' && echo 1 || echo 0)"
      if [ "${has_new}" -eq 1 ]; then
        user_mode_err "v2 has recorded +${new_ev} new usage events (+${new_tok} tokens) since migration."
        user_mode_err "Rolling back to 1.x will NOT backfill new v2 usage into the 1.x database."
        user_mode_err "Re-run with --rollback --acknowledge-v2-usage to back up v2 data first and stop v2 safely."
        return 1
      fi
    fi

    # Hold lifecycle lock continuously across stop -> final usage/bundle check -> pre-rollback backup -> rollback --prepare.
    user_mode_acquire_lifecycle_lock "${canon_home}" || return 1
    local rb_rc=0
    local pre_rb_dir=""
    while true; do
      if [ -f "${canon_home}/${USER_MODE_CONFIG_FILE}" ]; then
        if ! user_mode_load_config "${canon_home}"; then
          rb_rc=1; break
        fi
      else
        UM_HOME_DIR="${canon_home}"
        UM_DATA_DIR="${data_dir}"
        UM_RUN_DIR="${run_dir}"
        UM_DRAIN_TIMEOUT_SEC="${drain_timeout_sec}"
      fi
      # Always stop any running or orphaned instance processes even on an unconfigured interrupted target.
      if ! user_mode_stop_locked; then
        rb_rc=1; break
      fi

      # Re-check usage delta and bundle binding AFTER v2 is completely stopped so no live writes can slip in.
      if ! check_json="$("${manager_bin}" upgrade rollback-check --legacy "${canon_legacy}" --target "${data_dir}" --bundle "${backup_dir}" --json)"; then
        user_mode_err "Failed to inspect stopped v1/v2 usage state and bundle binding during rollback."
        rb_rc=1; break
      fi
      new_ev="$(printf '%s' "${check_json}" | awk -F'[,:}]' '{for(i=1;i<=NF;i++) if($i ~ /"new_v2_events"/){print $(i+1); exit}}' | tr -d ' ')"
      new_tok="$(printf '%s' "${check_json}" | awk -F'[,:}]' '{for(i=1;i<=NF;i++) if($i ~ /"new_v2_tokens"/){print $(i+1); exit}}' | tr -d ' ')"
      has_new="$(printf '%s' "${check_json}" | grep -q '"has_new_v2_usage":true' && echo 1 || echo 0)"
      if [ "${has_new}" -eq 1 ] && [ "${acknowledge_v2_usage}" -ne 1 ]; then
        user_mode_err "v2 recorded +${new_ev} new usage events (+${new_tok} tokens) right before stop; re-run with --rollback --acknowledge-v2-usage (v2 remains stopped)."
        rb_rc=1; break
      fi

      local ts pre_rb_parent="${canon_home}/backups"
      ts="$(date -u +%Y%m%dT%H%M%SZ)"
      if ! user_mode_ensure_private_dir "${pre_rb_parent}" "rollback backup root" 1; then
        rb_rc=1; break
      fi
      pre_rb_dir="${pre_rb_parent}/v2-pre-rollback-${ts}"
      if ! mkdir -m 0700 "${pre_rb_dir}" "${pre_rb_dir}/data"; then
        rb_rc=1; break
      fi
      if ! cp -a "${data_dir}/." "${pre_rb_dir}/data/"; then
        user_mode_err "Failed to create full v2 pre-rollback backup at ${pre_rb_dir}/data."
        rb_rc=1; break
      fi
      chmod -R go-rwx "${pre_rb_dir}"
      if [ -f "${canon_home}/${USER_MODE_CONFIG_FILE}" ]; then
        cp -f "${canon_home}/${USER_MODE_CONFIG_FILE}" "${pre_rb_dir}/${USER_MODE_CONFIG_FILE}"
        chmod 0600 "${pre_rb_dir}/${USER_MODE_CONFIG_FILE}"
      fi
      user_mode_info "Preserved full v2 pre-rollback backup at: ${pre_rb_dir}"

      local mgr_port rb_port
      mgr_port="$(user_mode_port_of "${manager_addr}")"
      rb_port="${v1_port}"
      if [ "${rb_port}" = "${mgr_port}" ]; then
        rb_port=$((mgr_port + 10))
      fi

      if "${manager_bin}" upgrade rollback --prepare \
        --legacy "${canon_legacy}" \
        --target "${data_dir}" \
        --volume "${canon_legacy}" \
        --backup "${backup_dir}" \
        --manager-addr "${manager_addr}" \
        --port "${rb_port}"; then
        :
      else
        rb_rc=$?
        user_mode_err "upgrade rollback --prepare reported an error (see above). v2 remains stopped and backed up at ${pre_rb_dir}."
        break
      fi
      break
    done
    user_mode_release_lifecycle_lock
    if [ "${rb_rc}" -ne 0 ]; then
      return "${rb_rc}"
    fi

    echo ""
    echo "=== CPAMP v2 User-Mode Rollback Prepared ==="
    echo "v2 service is stopped (External CPA was untouched)."
    echo "v2 pre-rollback backup preserved at: ${pre_rb_dir}"
    if [ "${has_new}" -eq 1 ]; then
      echo "Note: +${new_ev} events (+${new_tok} tokens) recorded only in v2 are preserved in ${pre_rb_dir}."
    fi
    echo "Next step: start your original 1.x Native Manager pointing at ${canon_legacy}."
    echo "IMPORTANT: Do NOT run 1.x and v2 simultaneously against the same External CPA queue."
    return 0
  fi

  # --- DRY-RUN & CONFIRM VALIDATIONS ---
  user_mode_detect_system_conflict "${canon_home}" "${data_dir}" "${run_dir}" || return 1
  user_mode_validate_host_port "http_addr" "${http_addr}" 0 || return 1
  user_mode_validate_host_port "manager_addr" "${manager_addr}" 1 || return 1
  user_mode_validate_host_port "ingress_control_addr" "${ingress_control_addr}" 1 || return 1
  user_mode_validate_control_prefix "${control_base_path}" || return 1

  local p_http p_mgr p_ctrl
  p_http="$(user_mode_port_of "${http_addr}")"
  p_mgr="$(user_mode_port_of "${manager_addr}")"
  p_ctrl="$(user_mode_port_of "${ingress_control_addr}")"
  if [ "${p_http}" = "${p_mgr}" ] || [ "${p_http}" = "${p_ctrl}" ] || [ "${p_mgr}" = "${p_ctrl}" ]; then
    user_mode_err "Ports for --http-addr (${p_http}), --manager-addr (${p_mgr}), and --ingress-control-addr (${p_ctrl}) must be distinct."
    return 1
  fi

  if [ -z "${public_origin}" ]; then
    public_origin="http://$(user_mode_probe_addr_of "${http_addr}")"
  fi
  public_origin="${public_origin%/}"
  if [[ ! "${public_origin}" =~ ^https?://[^/?#]+$ ]]; then
    user_mode_err "Invalid --public-origin '${public_origin}'."
    return 1
  fi

  # --- DRY-RUN PATH (strictly read-only: never writes, creates dirs, or stops services) ---
  if [ "${mode}" = "dry-run" ]; then
    local preflight_target_dir="${data_dir}"
    local pf_args=(
      upgrade preflight
      --legacy "${canon_legacy}"
      --target-dir "${preflight_target_dir}"
      --bundle "${backup_dir}"
      --history-mode "${history_mode}"
    )
    [ -n "${source_version}" ] && pf_args+=(--source-version "${source_version}")
    [ -n "${hot_window}" ] && pf_args+=(--hot-window "${hot_window}")

    echo "=== CPAMP v2 User-Mode Migration Dry-Run (read-only) ==="
    echo "1.x source data: ${canon_legacy}"
    echo "v2 instance:     ${canon_home} (data: ${data_dir})"
    echo "Backup bundle:   ${backup_dir}"
    echo "Control prefix:  ${control_base_path}"
    echo "Listen / Origin: ${http_addr} (${public_origin})"
    echo ""
    "${manager_bin}" "${pf_args[@]}" || return $?
    echo ""
    echo "Cutover notices:"
    echo "  - Stop your 1.x Manager BEFORE running --confirm (1.x and v2 must never consume the same CPA queue concurrently)."
    echo "  - Requests arriving while both 1.x and v2 are stopped may exceed CPA's redis-usage-queue-retention-seconds window; zero-loss across downtime is not guaranteed."
    echo "  - No files were written and no service was stopped during this dry-run."
    return 0
  fi

  # --- CONFIRM / RESUME PATH ---
  if [ -z "${external_url}" ] || [ -z "${external_key_file}" ]; then
    user_mode_err "migrate-from-v1 --user-mode --confirm requires --cpa-base-url <url> and --management-key-file <0600-file>."
    return 1
  fi
  if [ -L "${external_key_file}" ] || [ ! -f "${external_key_file}" ]; then
    user_mode_err "Management key file does not exist or is a symlink: ${external_key_file}"
    return 1
  fi

  # Ensure v1 is not running if a v1 PID file was provided.
  if [ -n "${v1_pid_file}" ] && [ -f "${v1_pid_file}" ]; then
    local v1_pid
    v1_pid="$(awk -F= '/^pid=/{print $2; exit} /^[0-9]+$/{print $1; exit}' "${v1_pid_file}" 2>/dev/null || echo "")"
    if [[ "${v1_pid}" =~ ^[1-9][0-9]*$ ]] && kill -0 "${v1_pid}" 2>/dev/null; then
      user_mode_err "1.x Manager (PID ${v1_pid} from ${v1_pid_file}) appears to be running. Stop 1.x first so 1.x and v2 never consume the same CPA usage queue concurrently."
      return 1
    fi
  fi

  # Resolve paths before checking containment, including a missing backup parent.
  data_dir="$(user_mode_canon_dir "${data_dir}")" || return 1
  run_dir="$(user_mode_canon_dir "${run_dir}")" || return 1
  log_dir="$(user_mode_canon_dir "${log_dir}")" || return 1
  backup_dir="$(user_mode_canon_dir "${backup_dir}")" || return 1
  local p_a
  for p_a in "${canon_home}" "${data_dir}" "${run_dir}" "${log_dir}" "${backup_dir}"; do
    if [ "${p_a}" = "${canon_legacy}" ] || [[ "${p_a}" == "${canon_legacy}/"* ]] || [[ "${canon_legacy}" == "${p_a}/"* ]]; then
      user_mode_err "Refusing migration: path '${p_a}' overlaps or nests with 1.x source directory '${canon_legacy}'."
      return 1
    fi
  done
  if [ "${backup_dir}" = "${data_dir}" ] || [[ "${backup_dir}" == "${data_dir}/"* ]] || [[ "${data_dir}" == "${backup_dir}/"* ]]; then
    user_mode_err "Refusing migration: backup bundle '${backup_dir}' must not overlap or nest inside v2 data directory '${data_dir}'."
    return 1
  fi

  # Create target home / copy bundle / ensure private dirs + backup parent dir BEFORE running upgrade steps.
  if [ ! -e "${canon_home}" ]; then
    local home_parent
    home_parent="$(dirname "${canon_home}")"
    user_mode_validate_dir_owned "${home_parent}" "parent of target home" || return 1
    mkdir -m 0700 "${canon_home}" || return 1
  fi
  user_mode_acquire_lifecycle_lock "${canon_home}" || return 1
  local rc=0 launcher_bin="${canon_home}/bin/cpamp-launcher" backup_parent

  while true; do
    if user_mode_has_marker_or_config "${canon_home}"; then
      user_mode_err "Target became a configured instance; refusing migration into it."
      rc=1; break
    fi
    user_mode_copy_bundle_files "${script_dir}" "${canon_home}" || { rc=$?; break; }
    manager_bin="${canon_home}/bin/cpamp"
    user_mode_ensure_private_dir "${data_dir}" "data directory" 1 || { rc=$?; break; }
    user_mode_ensure_private_dir "${run_dir}" "run directory" 1 || { rc=$?; break; }
    user_mode_ensure_private_dir "${log_dir}" "log directory" 1 || { rc=$?; break; }
    backup_parent="$(dirname "${backup_dir}")"
    if [ ! -d "${backup_parent}" ]; then
      (umask 077; mkdir -p "${backup_parent}") || { rc=$?; break; }
    fi
    user_mode_validate_dir_owned "${backup_parent}" "backup parent directory" || { rc=$?; break; }

    local status_json="" stage=""
    if [ -f "${data_dir}/usage.sqlite" ]; then
      status_json="$("${manager_bin}" upgrade status --db-path "${data_dir}/usage.sqlite" --legacy "${canon_legacy}" --bundle "${backup_dir}" --json)" || { rc=$?; break; }
      stage="$(user_mode_json_extract_stage "${status_json}")"
      if [ -z "${stage}" ]; then
        user_mode_err "Existing database at ${data_dir}/usage.sqlite has no recorded migration; refusing to overwrite."
        rc=1; break
      fi
    fi
    user_mode_info "Migration starting/resuming from stage: ${stage:-initial}"

    # Step 1/5: preflight + backup + copy-in (skip when source_copy already succeeded).
    if [ "${stage}" != "complete" ] && ! user_mode_status_has_domain "${status_json}" "source_copy"; then
      local run_args=(
        upgrade run
        --legacy "${canon_legacy}"
        --target "${data_dir}"
        --bundle "${backup_dir}"
        --history-mode "${history_mode}"
      )
      [ -n "${source_version}" ] && run_args+=(--source-version "${source_version}")
      [ -n "${hot_window}" ] && run_args+=(--hot-window "${hot_window}")
      user_mode_info "Step 1/5: Running upgrade preflight + backup + copy-in..."
      if "${manager_bin}" "${run_args[@]}"; then :; else rc=$?; break; fi
      if status_json="$("${manager_bin}" upgrade status --db-path "${data_dir}/usage.sqlite" --json)"; then
        stage="$(user_mode_json_extract_stage "${status_json}")"
      else
        rc=$?; break
      fi
    fi

    # Step 2/5: reconcile (skip when coverage reconciliation already succeeded).
    if [ "${stage}" != "complete" ] && ! user_mode_status_has_domain "${status_json}" "coverage"; then
      local rec_args=(
        upgrade reconcile
        --legacy "${canon_legacy}"
        --target "${data_dir}"
        --bundle "${backup_dir}"
      )
      [ -n "${source_version}" ] && rec_args+=(--source-version "${source_version}")
      [ "${acknowledge_parity_gaps}" -eq 1 ] && rec_args+=(--acknowledge-parity-gaps)
      local d
      for d in ${ack_days[@]+"${ack_days[@]}"}; do
        rec_args+=(--acknowledge "${d}")
      done
      user_mode_info "Step 2/5: Reconciling copied usage & pricing against 1.x source..."
      if "${manager_bin}" "${rec_args[@]}"; then :; else rc=$?; break; fi
      if status_json="$("${manager_bin}" upgrade status --db-path "${data_dir}/usage.sqlite" --json)"; then
        stage="$(user_mode_json_extract_stage "${status_json}")"
      else
        rc=$?; break
      fi
    fi

    # Step 3-5: external-connect + seal proved CPA connection + verify.
    if [ "${stage}" != "complete" ]; then
      # External-connect checks the supplied URL and key against a recorded proof on resume.
      local ec_args=(
        upgrade external-connect
        --target "${data_dir}"
        --legacy "${canon_legacy}"
        --bundle "${backup_dir}"
        --cpa-base-url "${external_url}"
        --management-key-file "${external_key_file}"
      )
      [ -n "${cpa_version}" ] && ec_args+=(--cpa-version "${cpa_version}")
      [ "${reprove}" -eq 1 ] && ec_args+=(--reprove)
      user_mode_info "Step 3/5: Proving or validating the recorded External CPA connection..."
      "${manager_bin}" "${ec_args[@]}" || { rc=$?; break; }

      user_mode_info "Step 4/5: Sealing proved External CPA connection into Manager store..."
      if "${manager_bin}" store-cpa-connection \
        --cpa-base-url "${external_url}" \
        --management-key-file "${external_key_file}" \
        --db-path "${data_dir}/usage.sqlite" \
        --data-key-path "${data_dir}/data.key" \
        --repair-conflict; then :; else rc=$?; break; fi

      user_mode_info "Step 5/5: Running upgrade verify & locking control route (${control_base_path})..."
      if "${manager_bin}" upgrade verify \
        --legacy "${canon_legacy}" \
        --target "${data_dir}" \
        --bundle "${backup_dir}" \
        --control-base-path "${control_base_path}"; then :; else rc=$?; break; fi
    else
      user_mode_info "Upgrade operation reports complete; verifying supplied legacy source, backup bundle, and control route match recorded operation..."
      if "${manager_bin}" upgrade rollback-check \
        --legacy "${canon_legacy}" \
        --target "${data_dir}" \
        --bundle "${backup_dir}" \
        --json >/dev/null; then :; else rc=$?; break; fi
      if "${manager_bin}" upgrade verify \
        --legacy "${canon_legacy}" \
        --target "${data_dir}" \
        --bundle "${backup_dir}" \
        --control-base-path "${control_base_path}"; then :; else rc=$?; break; fi
    fi

    # Persist user-mode configuration atomically.
    if user_mode_write_config_atomic \
      "${canon_home}" "${data_dir}" "${run_dir}" "${log_dir}" "${canon_home}/backups" \
      "${http_addr}" "${manager_addr}" "${ingress_control_addr}" "${public_origin}" "${drain_timeout_sec}"; then :; else rc=$?; break; fi

    if [ "$(uname -s 2>/dev/null)" = "Linux" ]; then
      if "${launcher_bin}" user-config-check --home="${canon_home}"; then :; else rc=$?; break; fi
    fi
    break
  done
  user_mode_release_lifecycle_lock
  if [ "${rc}" -ne 0 ]; then
    user_mode_err "Migration did not complete (exit ${rc}). Original 1.x data at ${canon_legacy} was not modified. Fix the issue above and re-run the same --confirm command to resume."
    return "${rc}"
  fi

  if [ "${no_start}" -eq 0 ]; then
    user_mode_start "${canon_home}" || return 1
    echo ""
    user_mode_access "${canon_home}" show || true
  fi

  echo ""
  echo "=== CPAMP v2 User-Mode Migration Complete ==="
  echo "Instance home:   ${canon_home}"
  echo "Management URL:  ${public_origin}${control_base_path}"
  echo "External CPA:    ${external_url} (lifecycle independent)"
  echo "Backup bundle:   ${backup_dir}"
  echo "IMPORTANT: Keep your 1.x Manager stopped so only v2 consumes the CPA usage queue."
  echo "           Requests during the 1.x -> v2 downtime window may fall outside CPA's retention window."
  return 0
}

user_mode_semver_gte() {
  if declare -F semver_v2_gte >/dev/null 2>&1; then
    LC_ALL=C semver_v2_gte "$1" "$2"
    return $?
  fi
  local a="${1#v}" b="${2#v}"
  a="${a%%+*}"; b="${b%%+*}"
  local re='^([0-9]+)\.([0-9]+)\.([0-9]+)(-([0-9A-Za-z.-]+))?$'
  [[ "${a}" =~ ${re} ]] || return 1
  local a0="${BASH_REMATCH[1]}" a1="${BASH_REMATCH[2]}" a2="${BASH_REMATCH[3]}" ap="${BASH_REMATCH[5]}"
  [[ "${b}" =~ ${re} ]] || return 1
  local b0="${BASH_REMATCH[1]}" b1="${BASH_REMATCH[2]}" b2="${BASH_REMATCH[3]}" bp="${BASH_REMATCH[5]}"
  if [ "$((10#${a0}))" -ne "$((10#${b0}))" ]; then [ "$((10#${a0}))" -gt "$((10#${b0}))" ]; return $?; fi
  if [ "$((10#${a1}))" -ne "$((10#${b1}))" ]; then [ "$((10#${a1}))" -gt "$((10#${b1}))" ]; return $?; fi
  if [ "$((10#${a2}))" -ne "$((10#${b2}))" ]; then [ "$((10#${a2}))" -gt "$((10#${b2}))" ]; return $?; fi
  [ -z "${ap}" ] && return 0
  [ -z "${bp}" ] && return 1
  [ "${ap}" = "${bp}" ] || [[ "${ap}" > "${bp}" ]]
}

user_mode_sha256_file() {
  local file="$1"
  if [ -L "${file}" ]; then
    return 1
  fi
  if [ ! -e "${file}" ]; then
    printf 'absent'
    return 0
  fi
  if [ ! -f "${file}" ] || [ ! -r "${file}" ]; then
    return 1
  fi
  local digest=""
  if command -v sha256sum >/dev/null 2>&1; then
    digest="$(sha256sum "${file}" 2>/dev/null | awk '{print $1}')"
  elif command -v shasum >/dev/null 2>&1; then
    digest="$(shasum -a 256 "${file}" 2>/dev/null | awk '{print $1}')"
  else
    digest="$(cksum "${file}" 2>/dev/null | awk '{print $1 ":" $2}')"
  fi
  if [ -z "${digest}" ]; then
    return 1
  fi
  printf '%s' "${digest}"
}

user_mode_db_fingerprint() {
  local data_dir="$1"
  local h1 h2
  h1="$(user_mode_sha256_file "${data_dir}/usage.sqlite")" || return 1
  h2="$(user_mode_sha256_file "${data_dir}/usage.sqlite-wal")" || return 1
  printf '%s|%s' "${h1}" "${h2}"
}

user_mode_extract_package_to_stage() {
  local pkg="$1"
  local stage_root="$2"
  if [ -d "${pkg}" ] && [ ! -L "${pkg}" ]; then
    cp -R "${pkg}/." "${stage_root}/" || return 1
  elif [ -f "${pkg}" ] && [ ! -L "${pkg}" ]; then
    # Reject archive entries containing path traversal or absolute paths.
    local bad_entries
    bad_entries="$(tar -tzf "${pkg}" 2>/dev/null | awk '/^\// || /(^|\/)\.\.(\/|$)/ { print; exit }')"
    if [ -n "${bad_entries}" ]; then
      user_mode_err "Refusing archive with unsafe entry path: ${bad_entries}"
      return 1
    fi
    tar -xzf "${pkg}" -C "${stage_root}" || {
      user_mode_err "Failed to extract upgrade package: ${pkg}"
      return 1
    }
  else
    user_mode_err "Upgrade package must be an existing .tar.gz archive or directory: ${pkg}"
    return 1
  fi

  # Handle single top-level directory inside release tarballs.
  if [ -d "${stage_root}/bin" ]; then
    printf '%s\n' "${stage_root}"
    return 0
  fi
  local subdirs=()
  local entry
  for entry in "${stage_root}"/*; do
    if [ -d "${entry}" ] && [ ! -L "${entry}" ]; then
      subdirs+=("${entry}")
    fi
  done
  if [ "${#subdirs[@]}" -eq 1 ] && [ -d "${subdirs[0]}/bin" ]; then
    printf '%s\n' "${subdirs[0]}"
    return 0
  fi
  user_mode_err "Unrecognized package layout in ${pkg}: expected bin/ directory."
  return 1
}

user_mode_upgrade() {
  local default_target_home="$1"
  shift
  user_mode_require_linux || return 1
  user_mode_reject_root || return 1
  user_mode_reject_conflicting_env || return 1

  local target_home="${default_target_home}"
  local package_path=""
  local dry_run=0

  while [ "$#" -gt 0 ]; do
    case "$1" in
      --user-mode) shift ;;
      --dry-run) dry_run=1; shift ;;
      --home) target_home="$2"; shift 2 ;;
      --home=*) target_home="${1#--home=}"; shift ;;
      --package | --archive | --from) package_path="$2"; shift 2 ;;
      --package=* | --archive=* | --from=*) package_path="${1#*=}"; shift ;;
      *)
        user_mode_err "Unknown option for upgrade --user-mode: $1"
        return 1
        ;;
    esac
  done

  if [ -z "${package_path}" ]; then
    user_mode_err "upgrade --user-mode requires --package <release.tar.gz|extracted-dir>."
    return 1
  fi

  user_mode_check_no_upgrade_lock "${target_home}" || return 1
  user_mode_load_config "${target_home}" || return 1
  user_mode_validate_dir_owned "${UM_DATA_DIR}" "data directory" || return 1

  # Refuse if any conflicting slot state exists.
  if [ -e "${UM_DATA_DIR}/runtime/cpamp/slot-state.json" ] || \
     [ -e "${UM_DATA_DIR}/runtime/slot-state.json" ] || \
     [ -e "${UM_RUN_DIR}/slot-state.json" ]; then
    user_mode_err "Refusing user-mode offline upgrade: conflicting slot-state.json found. Resolve slot state before upgrading."
    return 1
  fi

  local stage_root stage_dir
  stage_root="$(mktemp -d "${TMPDIR:-/tmp}/cpamp-user-upgrade.XXXXXX")" || return 1
  chmod 0700 "${stage_root}"
  _UM_UPGRADE_STAGE_ROOT="${stage_root}"
  trap 'rm -rf "${_UM_UPGRADE_STAGE_ROOT:-}" 2>/dev/null || true; _UM_UPGRADE_STAGE_ROOT=""' RETURN

  stage_dir="$(user_mode_extract_package_to_stage "${package_path}" "${stage_root}")" || return 1

  # Validate required user-mode binaries & scripts inside candidate package.
  local req_bins=("cpamp" "cpamp-ingress" "cpamp-launcher")
  local b
  for b in "${req_bins[@]}"; do
    if [ -L "${stage_dir}/bin/${b}" ] || [ ! -f "${stage_dir}/bin/${b}" ] || [ ! -x "${stage_dir}/bin/${b}" ]; then
      user_mode_err "Candidate package is missing executable bin/${b}."
      return 1
    fi
  done
  local stage_ctl="${stage_dir}/cpampctl"
  [ -f "${stage_ctl}" ] || stage_ctl="${stage_dir}/cpampctl.sh"
  if [ -L "${stage_ctl}" ] || [ ! -f "${stage_ctl}" ]; then
    user_mode_err "Candidate package is missing cpampctl."
    return 1
  fi
  local stage_helper="${stage_dir}/bin/cpamp-user-mode.sh"
  [ -f "${stage_helper}" ] || stage_helper="${stage_dir}/cpamp-user-mode.sh"
  if [ -L "${stage_helper}" ] || [ ! -f "${stage_helper}" ]; then
    user_mode_err "Candidate package is missing bin/cpamp-user-mode.sh (package does not support user-external mode)."
    return 1
  fi

  # Verify executable & user-mode compatibility on this host BEFORE touching the instance.
  local new_version="unknown"
  if [ -f "${stage_dir}/VERSION" ] && [ ! -L "${stage_dir}/VERSION" ]; then
    new_version="$(cat "${stage_dir}/VERSION" 2>/dev/null | tr -d '\r\n')"
  fi
  if [ "$(uname -s 2>/dev/null)" = "Linux" ]; then
    if ! "${stage_dir}/bin/cpamp-launcher" user-config-check --home="${UM_HOME_DIR}" >/dev/null 2>&1; then
      user_mode_err "Candidate package bin/cpamp-launcher failed compatibility check (user-config-check) against ${UM_HOME_DIR}."
      return 1
    fi
  fi
  if ! "${stage_dir}/bin/cpamp" --version >/dev/null 2>&1 && ! "${stage_dir}/bin/cpamp" version >/dev/null 2>&1; then
    if ! "${stage_dir}/bin/cpamp" --help >/dev/null 2>&1; then
      user_mode_err "Candidate package bin/cpamp failed to execute on this host (check OS/architecture compatibility)."
      return 1
    fi
  fi
  # Verify candidate bin/cpamp-ingress supports bounded no-listen --version check on this host.
  if ! "${stage_dir}/bin/cpamp-ingress" --version >/dev/null 2>&1; then
    user_mode_err "Candidate package bin/cpamp-ingress failed --version compatibility check on this host."
    return 1
  fi

  local old_version="unknown"
  if [ -f "${UM_HOME_DIR}/VERSION" ] && [ ! -L "${UM_HOME_DIR}/VERSION" ]; then
    old_version="$(cat "${UM_HOME_DIR}/VERSION" 2>/dev/null | tr -d '\r\n')"
  fi
  if [ "${old_version}" != "unknown" ] || [ "${new_version}" != "unknown" ]; then
    if ! user_mode_semver_gte "${new_version}" "${old_version}"; then
      user_mode_err "Cannot replace ${old_version} with ${new_version}: use a native release of the same or newer version, or restore matching programs and data from backup."
      return 1
    fi
  fi

  local was_running=0
  user_mode_inspect_pid_file "${UM_RUN_DIR}/cpamp.pid" "launcher"
  if [ "${UM_REC_STATE}" = "active" ]; then
    was_running=1
  fi

  if [ "${dry_run}" -eq 1 ]; then
    echo "=== CPAMP v2 User-Mode Offline Upgrade Dry-Run ==="
    echo "Instance home:     ${UM_HOME_DIR}"
    echo "Current version:   ${old_version}"
    echo "Candidate version: ${new_version}"
    echo "Current state:     $([ "${was_running}" -eq 1 ] && echo running || echo stopped)"
    echo "Package verified:  ${package_path}"
    echo "Preserved paths:   ${UM_HOME_DIR}/${USER_MODE_CONFIG_FILE}, ${UM_DATA_DIR}, ${UM_BACKUP_DIR}, ${UM_LOG_DIR}"
    echo "No files were modified and no service was stopped."
    return 0
  fi

  user_mode_acquire_lifecycle_lock "${UM_HOME_DIR}" || return 1

  # A concurrent upgrade may have swapped VERSION while this package was staged.
  if [ "$(cat "${UM_HOME_DIR}/VERSION" 2>/dev/null | tr -d '\r\n')" != "${old_version}" ]; then
    user_mode_release_lifecycle_lock
    user_mode_err "The installed version changed while staging the package. Re-run the upgrade."
    return 1
  fi
  was_running=0
  user_mode_inspect_pid_file "${UM_RUN_DIR}/cpamp.pid" "launcher"
  if [ "${UM_REC_STATE}" = "active" ]; then
    was_running=1
  fi

  # Acquire .upgrade.lock so cpamp-launcher refuses concurrent starts mid-swap.
  local upg_lock="${UM_HOME_DIR}/.upgrade.lock"
  if ! mkdir -m 0700 "${upg_lock}" 2>/dev/null; then
    user_mode_release_lifecycle_lock
    user_mode_err "Could not acquire upgrade lock at ${upg_lock}."
    return 1
  fi
  printf '%s\n' "$$" > "${upg_lock}/pid"
  chmod 0600 "${upg_lock}/pid"

  local cleanup_upgrade_locks
  cleanup_upgrade_locks() {
    rm -rf "${upg_lock}" 2>/dev/null || true
    user_mode_release_lifecycle_lock
  }

  # Always stop any running or orphaned instance processes before backing up or fingerprinting DB.
  if [ "${was_running}" -eq 1 ]; then
    user_mode_info "Stopping running user-mode instance before package replacement..."
  fi
  if ! user_mode_stop_locked; then
    cleanup_upgrade_locks
    user_mode_err "Could not verify instance processes stopped before upgrade; aborting."
    return 1
  fi

  # Create full pre-upgrade backup (previous binaries + full data dir + user-mode config).
  user_mode_ensure_private_dir "${UM_BACKUP_DIR}" "backup directory" 1 || {
    cleanup_upgrade_locks
    return 1
  }
  local ts pre_upg_dir
  ts="$(date -u +%Y%m%dT%H%M%SZ)"
  pre_upg_dir="${UM_BACKUP_DIR}/pre-upgrade-${ts}"
  mkdir -m 0700 "${pre_upg_dir}" "${pre_upg_dir}/prev-bin" "${pre_upg_dir}/data" || {
    cleanup_upgrade_locks
    return 1
  }

  cp -f "${UM_HOME_DIR}/cpampctl" "${pre_upg_dir}/prev-bin/cpampctl" || {
    cleanup_upgrade_locks; user_mode_err "Failed to back up cpampctl."; return 1
  }
  cp -f "${UM_HOME_DIR}/bin/cpamp-user-mode.sh" "${pre_upg_dir}/prev-bin/cpamp-user-mode.sh" || {
    cleanup_upgrade_locks; user_mode_err "Failed to back up bin/cpamp-user-mode.sh."; return 1
  }
  for b in "${req_bins[@]}"; do
    cp -f "${UM_HOME_DIR}/bin/${b}" "${pre_upg_dir}/prev-bin/${b}" || {
      cleanup_upgrade_locks
      user_mode_err "Failed to back up existing bin/${b}."
      return 1
    }
  done
  if [ -f "${UM_HOME_DIR}/bin/cpamp-native-launcher" ] && [ ! -L "${UM_HOME_DIR}/bin/cpamp-native-launcher" ]; then
    cp -f "${UM_HOME_DIR}/bin/cpamp-native-launcher" "${pre_upg_dir}/prev-bin/cpamp-native-launcher" || {
      cleanup_upgrade_locks; user_mode_err "Failed to back up bin/cpamp-native-launcher."; return 1
    }
  fi
  [ -f "${UM_HOME_DIR}/VERSION" ] && cp -f "${UM_HOME_DIR}/VERSION" "${pre_upg_dir}/prev-bin/VERSION"
  cp -a "${UM_DATA_DIR}/." "${pre_upg_dir}/data/" || {
    cleanup_upgrade_locks
    user_mode_err "Failed to back up data directory ${UM_DATA_DIR}."
    return 1
  }
  cp -f "${UM_HOME_DIR}/${USER_MODE_CONFIG_FILE}" "${pre_upg_dir}/${USER_MODE_CONFIG_FILE}"
  chmod -R go-rwx "${pre_upg_dir}"
  user_mode_info "Pre-upgrade backup saved at: ${pre_upg_dir}"

  local db_hash_before
  if ! db_hash_before="$(user_mode_db_fingerprint "${UM_DATA_DIR}")"; then
    cleanup_upgrade_locks
    user_mode_err "Failed to compute pre-upgrade database fingerprint at ${UM_DATA_DIR}; aborting."
    return 1
  fi

  local restore_prev_binaries
  restore_prev_binaries() {
    cp -f "${pre_upg_dir}/prev-bin/cpampctl" "${UM_HOME_DIR}/cpampctl" && chmod 0755 "${UM_HOME_DIR}/cpampctl" || return 1
    cp -f "${pre_upg_dir}/prev-bin/cpamp-user-mode.sh" "${UM_HOME_DIR}/bin/cpamp-user-mode.sh" && chmod 0755 "${UM_HOME_DIR}/bin/cpamp-user-mode.sh" || return 1
    for b in "${req_bins[@]}"; do
      cp -f "${pre_upg_dir}/prev-bin/${b}" "${UM_HOME_DIR}/bin/${b}" && chmod 0755 "${UM_HOME_DIR}/bin/${b}" || return 1
    done
    if [ -f "${pre_upg_dir}/prev-bin/cpamp-native-launcher" ]; then
      cp -f "${pre_upg_dir}/prev-bin/cpamp-native-launcher" "${UM_HOME_DIR}/bin/cpamp-native-launcher" && chmod 0755 "${UM_HOME_DIR}/bin/cpamp-native-launcher" || return 1
    fi
    if [ -f "${pre_upg_dir}/prev-bin/VERSION" ]; then
      cp -f "${pre_upg_dir}/prev-bin/VERSION" "${UM_HOME_DIR}/VERSION" && chmod 0644 "${UM_HOME_DIR}/VERSION" || return 1
    fi
    return 0
  }

  # Swap program binaries & scripts atomically while holding .upgrade.lock/swapping;
  # NEVER touch data/, config, keys, or backups.
  : > "${upg_lock}/swapping"
  local swap_ok=1
  cp -f "${stage_ctl}" "${UM_HOME_DIR}/cpampctl.new" && chmod 0755 "${UM_HOME_DIR}/cpampctl.new" && mv -f "${UM_HOME_DIR}/cpampctl.new" "${UM_HOME_DIR}/cpampctl" || swap_ok=0
  cp -f "${stage_helper}" "${UM_HOME_DIR}/bin/cpamp-user-mode.sh.new" && chmod 0755 "${UM_HOME_DIR}/bin/cpamp-user-mode.sh.new" && mv -f "${UM_HOME_DIR}/bin/cpamp-user-mode.sh.new" "${UM_HOME_DIR}/bin/cpamp-user-mode.sh" || swap_ok=0
  for b in "${req_bins[@]}"; do
    cp -f "${stage_dir}/bin/${b}" "${UM_HOME_DIR}/bin/${b}.new" && chmod 0755 "${UM_HOME_DIR}/bin/${b}.new" && mv -f "${UM_HOME_DIR}/bin/${b}.new" "${UM_HOME_DIR}/bin/${b}" || swap_ok=0
  done
  if [ -f "${stage_dir}/bin/cpamp-native-launcher" ] && [ ! -L "${stage_dir}/bin/cpamp-native-launcher" ]; then
    cp -f "${stage_dir}/bin/cpamp-native-launcher" "${UM_HOME_DIR}/bin/cpamp-native-launcher.new" && chmod 0755 "${UM_HOME_DIR}/bin/cpamp-native-launcher.new" && mv -f "${UM_HOME_DIR}/bin/cpamp-native-launcher.new" "${UM_HOME_DIR}/bin/cpamp-native-launcher" || swap_ok=0
  fi
  if [ -f "${stage_dir}/VERSION" ] && [ ! -L "${stage_dir}/VERSION" ]; then
    cp -f "${stage_dir}/VERSION" "${UM_HOME_DIR}/VERSION" && chmod 0644 "${UM_HOME_DIR}/VERSION" || swap_ok=0
  fi

  if [ "${swap_ok}" -ne 1 ]; then
    user_mode_err "Failed while replacing binaries; restoring previous binaries from ${pre_upg_dir}/prev-bin..."
    if ! restore_prev_binaries; then
      user_mode_err "Binary restoration failed; leaving ${upg_lock} in place to prevent half-swapped startup. Restore manually from ${pre_upg_dir}/prev-bin."
      user_mode_release_lifecycle_lock
      return 1
    fi
    rm -f "${upg_lock}/swapping"
    rm -rf "${upg_lock}"
    if [ "${was_running}" -eq 1 ]; then
      user_mode_start_locked || true
    fi
    user_mode_release_lifecycle_lock
    return 1
  fi

  # Keep .upgrade.lock continuously armed through candidate startup AND any failure recovery!
  # Only this upgrade's own candidate launch receives the per-upgrade 0600 candidate token.
  rm -f "${upg_lock}/swapping"
  local candidate_token=""
  if [ -r /dev/urandom ]; then
    candidate_token="$(od -An -tx1 -N16 /dev/urandom 2>/dev/null | tr -d ' \n')"
  fi
  if [ -z "${candidate_token}" ]; then
    candidate_token="upg-$$-$(date +%s)"
  fi
  (umask 077; printf '%s\n' "${candidate_token}" > "${upg_lock}/candidate.token")

  if [ "${was_running}" -eq 1 ]; then
    user_mode_info "Starting upgraded user-mode instance..."
    if ! UM_UPGRADE_CANDIDATE_TOKEN="${candidate_token}" user_mode_start_locked; then
      user_mode_err "Upgraded instance failed to become ready."
      # Revoke candidate token immediately while keeping .upgrade.lock continuously armed
      # across stop verification, DB fingerprinting, and binary restoration.
      rm -f "${upg_lock}/candidate.token"
      if ! user_mode_stop_locked; then
        user_mode_err "Failed to confirm upgraded processes stopped; leaving ${upg_lock} armed and refusing automatic downgrade. Recover manually from ${pre_upg_dir}."
        user_mode_release_lifecycle_lock
        return 1
      fi
      local db_hash_after=""
      if ! db_hash_after="$(user_mode_db_fingerprint "${UM_DATA_DIR}")" || [ "${db_hash_before}" != "${db_hash_after}" ]; then
        # Database changed/migrated (or fingerprint unreadable) during failed upgrade start: FORBID binary-only downgrade!
        rm -rf "${upg_lock}"
        user_mode_err "Database ${UM_DATA_DIR}/usage.sqlite (or WAL) changed during startup (or could not be verified unchanged)."
        user_mode_err "Direct binary-only downgrade is FORBIDDEN because the older binary may not read a newer schema."
        user_mode_err "Instance remains safely stopped. To recover to the previous version AND matching data, run:"
        user_mode_err "  1) cp -f '${pre_upg_dir}/prev-bin/cpampctl' '${UM_HOME_DIR}/cpampctl'"
        user_mode_err "     cp -f '${pre_upg_dir}/prev-bin/cpamp-user-mode.sh' '${UM_HOME_DIR}/bin/cpamp-user-mode.sh'"
        user_mode_err "     cp -f '${pre_upg_dir}/prev-bin/cpamp' '${pre_upg_dir}/prev-bin/cpamp-ingress' '${pre_upg_dir}/prev-bin/cpamp-launcher' '${UM_HOME_DIR}/bin/'"
        user_mode_err "  2) Move '${UM_DATA_DIR}' aside to an unused path, then restore '${pre_upg_dir}/data' to '${UM_DATA_DIR}' (keep both copies)."
        user_mode_err "  3) '${UM_HOME_DIR}/cpampctl' start"
        user_mode_release_lifecycle_lock
        return 1
      fi
      user_mode_info "Database was unchanged; rolling back binaries to ${old_version} and restarting..."
      : > "${upg_lock}/swapping"
      if ! restore_prev_binaries; then
        user_mode_err "Failed to restore previous binaries from ${pre_upg_dir}/prev-bin; leaving ${upg_lock} in place."
        user_mode_release_lifecycle_lock
        return 1
      fi
      rm -f "${upg_lock}/swapping"
      rm -rf "${upg_lock}"
      user_mode_start_locked || true
      user_mode_release_lifecycle_lock
      return 1
    fi
    rm -rf "${upg_lock}"
  else
    rm -rf "${upg_lock}"
    user_mode_info "Instance was stopped prior to upgrade; keeping it stopped. Start when ready with: ./cpampctl start"
  fi

  user_mode_release_lifecycle_lock
  echo ""
  echo "=== CPAMP v2 User-Mode Offline Upgrade Complete ==="
  echo "Instance home:    ${UM_HOME_DIR}"
  echo "Version:          ${old_version} -> ${new_version}"
  echo "State preserved:  $([ "${was_running}" -eq 1 ] && echo running || echo stopped)"
  echo "Backup location:  ${pre_upg_dir}"
  return 0
}

cpamp_user_mode_extract_home() {
  local default_home="$1"
  shift
  local resolved="${default_home}"
  while [ "$#" -gt 0 ]; do
    case "$1" in
      --home)
        if [ "$#" -ge 2 ]; then
          resolved="$2"
          shift 2
          continue
        fi
        ;;
      --home=*)
        resolved="${1#--home=}"
        ;;
    esac
    shift
  done
  printf '%s\n' "${resolved}"
}

cpamp_user_mode_has_flag() {
  local arg
  for arg in "$@"; do
    if [ "${arg}" = "--user-mode" ]; then
      return 0
    fi
  done
  return 1
}

cpamp_user_mode_main() {
  local cmd="$1"
  shift
  local default_home="${home_dir:-${script_dir}}"
  local target_home
  target_home="$(cpamp_user_mode_extract_home "${default_home}" "$@")"

  case "${cmd}" in
    start)
      user_mode_start "${target_home}"
      ;;
    stop)
      user_mode_stop "${target_home}"
      ;;
    restart)
      user_mode_restart "${target_home}"
      ;;
    status)
      user_mode_status "${target_home}"
      ;;
    access)
      user_mode_access "${target_home}" "$@"
      ;;
    logs)
      user_mode_logs "${target_home}" "$@"
      ;;
    install)
      if ! cpamp_user_mode_has_flag "$@"; then
        user_mode_err "Target ${target_home} is a user-mode instance. Pass --user-mode explicitly."
        return 1
      fi
      user_mode_install "${target_home}" "$@"
      ;;
    initialize)
      user_mode_initialize "${target_home}" "$@"
      ;;
    migrate-from-v1)
      if ! cpamp_user_mode_has_flag "$@"; then
        user_mode_err "Target ${target_home} is a user-mode instance. Pass --user-mode explicitly."
        return 1
      fi
      user_mode_migrate_from_v1 "${target_home}" "$@"
      ;;
    upgrade)
      if ! cpamp_user_mode_has_flag "$@"; then
        user_mode_err "Target ${target_home} is a user-mode instance. Refusing system upgrade; pass --user-mode explicitly."
        return 1
      fi
      user_mode_upgrade "${target_home}" "$@"
      ;;
    recover-slot)
      user_mode_err "Slot recovery does not apply to user-external instances. Use stop / offline upgrade / backup recovery instead."
      return 1
      ;;
    *)
      user_mode_err "Unsupported command '${cmd}' for user-mode instance."
      return 1
      ;;
  esac
}

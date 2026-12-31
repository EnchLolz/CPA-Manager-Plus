#!/usr/bin/env bash
set -euo pipefail
umask 077

script_name="$(basename "$0")"
script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
app_name="cpamp"
if [[ "${script_name}" == cpa-manager-plusctl* ]] || {
  [ ! -e "${script_dir}/cpamp" ] && [ ! -e "${script_dir}/bin/cpamp" ] && [ -e "${script_dir}/cpa-manager-plus" ]
}; then
  app_name="cpa-manager-plus"
fi

resolve_path() {
  local path="$1"
  if command -v realpath >/dev/null 2>&1; then
    realpath "${path}" 2>/dev/null || printf '%s\n' "${path}"
    return
  fi
  if command -v readlink >/dev/null 2>&1; then
    readlink -f "${path}" 2>/dev/null || printf '%s\n' "${path}"
    return
  fi

  if [ -d "${path}" ]; then
    (
      cd "${path}" 2>/dev/null && pwd -P
    ) || printf '%s\n' "${path}"
    return
  fi

  (
    cd "$(dirname "${path}")" 2>/dev/null && printf '%s/%s\n' "$(pwd -P)" "$(basename "${path}")"
  ) || printf '%s\n' "${path}"
}

if [ -n "${CPAMP_HOME:-${CPA_MANAGER_PLUS_HOME:-}}" ]; then
  home_dir="$(resolve_path "${CPAMP_HOME:-${CPA_MANAGER_PLUS_HOME}}")"
elif [ "$(basename "${script_dir}")" = "bin" ] && {
  [ -e "${script_dir}/cpamp" ] ||
    [ -e "${script_dir}/../cpampctl" ] ||
    [ -e "${script_dir}/../cpamp.service" ]
}; then
  home_dir="$(cd "${script_dir}/.." && pwd -P)"
else
  home_dir="${script_dir}"
fi

default_data_dir="${home_dir}/data"
default_run_dir="${home_dir}/run"
default_log_dir="${home_dir}/logs"
binary="${CPAMP_BIN:-"${CPA_MANAGER_PLUS_BIN:-"${home_dir}/${app_name}"}"}"
data_dir="${USAGE_DATA_DIR:-"${CPAMP_DATA_DIR:-"${CPA_MANAGER_PLUS_DATA_DIR:-"${default_data_dir}"}"}"}"
run_dir="${CPAMP_RUN_DIR:-"${CPA_MANAGER_PLUS_RUN_DIR:-"${default_run_dir}"}"}"
log_dir="${CPAMP_LOG_DIR:-"${CPA_MANAGER_PLUS_LOG_DIR:-"${default_log_dir}"}"}"
pid_file="${CPAMP_PID_FILE:-"${CPA_MANAGER_PLUS_PID_FILE:-"${run_dir}/${app_name}.pid"}"}"
log_file="${CPAMP_LOG_FILE:-"${CPA_MANAGER_PLUS_LOG_FILE:-"${log_dir}/${app_name}.log"}"}"
manage_data_dir="false"
manage_run_dir="false"
manage_log_dir="false"

if [ -z "${USAGE_DATA_DIR:-}" ] && [ -z "${CPAMP_DATA_DIR:-}" ] && [ -z "${CPA_MANAGER_PLUS_DATA_DIR:-}" ]; then
  manage_data_dir="true"
fi
if [ -z "${CPAMP_RUN_DIR:-}" ] && [ -z "${CPA_MANAGER_PLUS_RUN_DIR:-}" ]; then
  manage_run_dir="true"
fi
if [ -z "${CPAMP_LOG_DIR:-}" ] && [ -z "${CPA_MANAGER_PLUS_LOG_DIR:-}" ]; then
  manage_log_dir="true"
fi

bin_dir="${CPAMP_BIN_DIR:-"${home_dir}/bin"}"
runtime_supervisor_bin="${CPAMP_RUNTIME_SUPERVISOR_BIN:-"${bin_dir}/cpamp-runtime-supervisor"}"
manager_bin="${CPAMP_MANAGER_BIN:-"${CPAMP_BIN:-"${bin_dir}/cpamp"}"}"
ingress_bin="${CPAMP_INGRESS_BIN:-"${bin_dir}/cpamp-ingress"}"
cpa_bin="${CPAMP_CPA_EXECUTABLE:-"${bin_dir}/cli-proxy-api"}"

resolve_launcher_bin() {
  local candidate
  for candidate in \
    "${CPAMP_LAUNCHER:-}" \
    "${bin_dir}/cpamp-native-launcher" \
    "${home_dir}/cpamp-native-launcher" \
    "${script_dir}/cpamp-native-launcher" \
    "${script_dir}/bin/cpamp-native-launcher" \
    "${bin_dir}/cpamp-launcher" \
    "${home_dir}/bin/cpamp-launcher" \
    "${script_dir}/cpamp-launcher" \
    "${script_dir}/bin/cpamp-launcher"; do
    if [ -n "${candidate}" ] && [ -f "${candidate}" ] && [ -x "${candidate}" ]; then
      resolve_path "${candidate}"
      return 0
    fi
  done
  return 1
}

is_v2_mode() {
  if [ "${CPAMP_NATIVE_MODE:-}" = "v1" ]; then
    return 1
  fi
  if [ "${CPAMP_NATIVE_MODE:-}" = "v2" ] ||
    [ -n "${CPAMP_LAUNCHER:-}" ] ||
    [ -n "${CPAMP_RUNTIME_SUPERVISOR_BIN:-}" ] ||
    [ -n "${CPAMP_INGRESS_BIN:-}" ] ||
    [ -n "${CPAMP_MANAGER_BIN:-}" ]; then
    return 0
  fi
  if [ -z "${CPAMP_BIN:-}" ] &&
    [ -x "${runtime_supervisor_bin}" ] &&
    [ -x "${manager_bin}" ] &&
    [ -x "${ingress_bin}" ]; then
    return 0
  fi
  if [ -f "${run_dir}/launcher.ready" ] ||
    [ -f "${run_dir}/runtime-supervisor.pid" ] ||
    [ -f "${run_dir}/manager.pid" ] ||
    [ -f "${run_dir}/ingress.pid" ] ||
    [ -f "${run_dir}/cpa-instance.provenance" ]; then
    return 0
  fi
  return 1
}

record_format=""
record_pid=""
record_start=""
record_binary=""
record_command=""
record_state=""

usage() {
  cat <<EOF
Usage: $(basename "$0") <command> [args...]

Commands:
  install [opts]         Install systemd unit and initialize v2 native directories
  upgrade [opts]         Atomically upgrade an existing v2 native installation
  recover-slot [opts]    Recover an unfinished slot transaction while stopped
  migrate-from-v1 [opts] Migrate a stopped 1.x Native installation to v2 Native
  start [args...]        Start cpamp in the background
  stop                   Stop the background process(es)
  restart                Restart the background process(es)
  status                 Show process status
  access show [opts]     Show saved management/inference access prefixes
  logs [lines|-f|--follow]
                         Print recent logs, or follow with -f/--follow

install options:
  --unit-dir DIR        systemd unit directory, default: /etc/systemd/system
  --service-name NAME   Unit name, default: cpamp.service
  --home DIR            Installation root, default: ${home_dir}
  --http-addr ADDR      Public ingress listen address (writes unit and cpamp.env HTTP_ADDR)
  --refresh             Rewrite the unit file and daemon-reload without enabling
  --start               Start the service after installing or refreshing
  --no-systemctl        Write the unit without daemon-reload/enable/start

upgrade options:
  --home DIR            Target installation root, default: /opt/cpamp
  --service-name NAME   Unit name, default: cpamp.service
  --unit-dir DIR        systemd unit directory, default: /etc/systemd/system
  --no-systemctl        Skip systemctl stop/daemon-reload/start
  --no-restart          Do not restart the service after upgrading

recover-slot options:
  --home DIR            Installation root, default: ${home_dir}
  --confirm-stopped     Confirm the service and its processes are stopped (required)
  --service-name NAME   Unit name to check, default: cpamp.service
  --launcher ABS_PATH   Trusted compatible launcher, default: HOME/bin/cpamp-launcher
  Runtime paths from HOME/cpamp.env and the caller environment are preserved.
  Export matching settings from custom systemd Environment/EnvironmentFile
  directives and drop-ins before recovery; they are not discovered here.

migrate-from-v1 options:
  --from-home DIR       1.x Native installation root, default: /opt/cpa-manager-plus
  --from-service NAME   1.x systemd unit name, default: cpa-manager-plus.service
  --from-data-dir DIR   1.x data directory (auto-detected if omitted)
  --from-cpa-dir DIR    1.x managed CPA directory with config.yaml (auto-detected if present)
  --from-cpa-version VER
                        Confirmed 1.x CPA v8 release (alias: --cpa-version; required for unversioned config.yaml)
  --from-cpa-service NAME
                        1.x CPA systemd unit to stop/disable on migration and restore on rollback
  --source-version VER  Optional 1.x source release version (source schema is qualified if omitted)
  --home DIR            Target v2 installation root, default: /opt/cpamp
  --state-dir DIR       Upgrade state directory, default: /var/lib/cpamp-v2-upgrade
  --scratch-dir DIR     Optional isolated scratch directory for upgrade staging
  --public-origin URL   Public HTTP(S) origin written as CPAMP_PUBLIC_ORIGIN in cpamp.env
  --http-addr ADDR      Public ingress listen address (default: 0.0.0.0:18317; persisted in unit and cpamp.env)
  --user NAME           Service account (must match install root default if given)
  --group NAME          Service group (must match install root default if given)
  --unit-dir DIR        systemd unit directory, default: /etc/systemd/system
  --service-name NAME   Target v2 systemd unit name, default: cpamp.service
  --no-systemctl        Skip systemctl stop/disable/enable/start calls
  --confirm             Execute the migration (without this flag, prints read-only plan)
  --rollback            Stop/disable v2 and restore/start the recorded 1.x service

access show options:
  --home DIR            Installation root, default: ${home_dir}
  --service-name NAME   Unit name, default: cpamp.service
  --unit-dir DIR        systemd unit directory, default: /etc/systemd/system

install creates the dedicated unprivileged CPA identity (CPAMP_CPA_USER,
default cpamp-cpa) when absent, sets the Docker-equivalent ownership layout,
and writes a hardened unit. The launcher itself must run as root so the
Runtime Supervisor can drop only CPA; --user/--group are therefore rejected.
Environment overrides:
  CPAMP_HOME      Installation root directory
  CPAMP_BIN       Binary path
  CPAMP_RUN_DIR   Runtime directory, default: ./run
  CPAMP_LOG_DIR   Log directory, default: ./logs
  CPAMP_PID_FILE  PID file path
  CPAMP_LOG_FILE  Log file path
  CPAMP_CPA_USER             Dedicated CPA account name, default: cpamp-cpa
  CPAMP_RUNTIME_CPA_UID      CPA child UID (must be paired with GID)
  CPAMP_RUNTIME_CPA_GID      CPA child GID
EOF
}

reset_record() {
  record_format=""
  record_pid=""
  record_start=""
  record_binary=""
  record_command=""
  record_state=""
}

read_pid_record_from() {
  local target_pid_file="$1"
  reset_record

  if [ ! -f "${target_pid_file}" ]; then
    return 1
  fi

  reject_unsafe_runtime_file "${target_pid_file}"
  reject_unsafe_runtime_file_parent "${target_pid_file}"

  local content=""
  if ! content="$(cat "${target_pid_file}" 2>/dev/null)"; then
    return 1
  fi

  local line saw_metadata=0
  while IFS= read -r line || [ -n "${line}" ]; do
    case "${line}" in
      pid=*)
        record_pid="${line#pid=}"
        saw_metadata=1
        ;;
      start=*)
        record_start="${line#start=}"
        saw_metadata=1
        ;;
      binary=*)
        record_binary="${line#binary=}"
        saw_metadata=1
        ;;
      command=*)
        record_command="${line#command=}"
        saw_metadata=1
        ;;
      '')
        ;;
      *)
        if [ "${saw_metadata}" -eq 0 ] && [[ "${line}" =~ ^[0-9]+$ ]]; then
          record_pid="${line}"
          record_format="legacy"
        fi
        ;;
    esac
  done <<<"${content}"

  if ! [[ "${record_pid}" =~ ^[0-9]+$ ]]; then
    return 1
  fi

  if [ "${saw_metadata}" -eq 1 ]; then
    record_format="metadata"
  fi

  return 0
}

read_pid_record() {
  read_pid_record_from "${pid_file}"
}

is_pid_running() {
  local pid="$1"
  kill -0 "${pid}" >/dev/null 2>&1
}

process_start_marker() {
  local pid="$1"

  if [ -r "/proc/${pid}/stat" ]; then
    awk '{print $22}' "/proc/${pid}/stat" 2>/dev/null
    return
  fi

  ps -ww -p "${pid}" -o lstart= 2>/dev/null | awk '{$1=$1;print}'
}

process_executable_path() {
  local pid="$1"
  local resolved_process
  if [ -L "/proc/${pid}/exe" ]; then
    resolved_process="$(resolve_path "/proc/${pid}/exe")"
    [ -n "${resolved_process}" ] && printf '%s\n' "${resolved_process}"
    return
  fi

  if command -v lsof >/dev/null 2>&1; then
    lsof -a -p "${pid}" -d txt -Fn 2>/dev/null | sed -n 's/^n//p' | head -n 1
    return
  fi
}

process_command_line() {
  local pid="$1"
  ps -ww -p "${pid}" -o command= 2>/dev/null | sed 's/^[[:space:]]*//'
}

set_pid_record_state_for() {
  local target_pid_file="$1"
  local current_binary current_command current_start

  if [ -L "${target_pid_file}" ]; then
    echo "Refusing to use symlinked runtime file: ${target_pid_file}" >&2
    exit 1
  fi

  if [ ! -f "${target_pid_file}" ]; then
    if [ -e "${target_pid_file}" ]; then
      echo "Refusing to use non-regular runtime file: ${target_pid_file}" >&2
      exit 1
    fi
    record_state="missing"
    return
  fi

  if ! read_pid_record_from "${target_pid_file}"; then
    record_state="invalid"
    return
  fi

  if ! is_pid_running "${record_pid}"; then
    record_state="stale"
    return
  fi

  if [ "${record_format}" != "metadata" ] || [ -z "${record_start}" ]; then
    record_state="conflict"
    return
  fi

  current_start="$(process_start_marker "${record_pid}")"
  if [ -z "${current_start}" ] || [ "${current_start}" != "${record_start}" ]; then
    record_state="conflict"
    return
  fi

  current_binary="$(process_executable_path "${record_pid}" || true)"
  if [ -n "${current_binary}" ] && [ -n "${record_binary}" ]; then
    if [ "${current_binary}" = "${record_binary}" ]; then
      record_state="active"
      return
    fi

    record_state="conflict"
    return
  fi

  current_command="$(process_command_line "${record_pid}")"
  if [ -n "${current_command}" ] && [ -n "${record_command}" ] && [ "${current_command}" = "${record_command}" ]; then
    record_state="active"
    return
  fi

  record_state="conflict"
}

set_pid_record_state() {
  set_pid_record_state_for "${pid_file}"
}

inspect_instance_pid() {
  local target_pid_file="$1"
  local saved_format="${record_format}"
  local saved_pid="${record_pid}"
  local saved_start="${record_start}"
  local saved_binary="${record_binary}"
  local saved_command="${record_command}"
  local saved_state="${record_state}"
  local mapped_state="conflict"

  set_pid_record_state_for "${target_pid_file}"
  case "${record_state}" in
    missing) mapped_state="absent" ;;
    active) mapped_state="running" ;;
    stale) mapped_state="stale" ;;
    invalid) mapped_state="invalid" ;;
    conflict) mapped_state="conflict" ;;
    *) mapped_state="conflict" ;;
  esac

  record_format="${saved_format}"
  record_pid="${saved_pid}"
  record_start="${saved_start}"
  record_binary="${saved_binary}"
  record_command="${saved_command}"
  record_state="${saved_state}"

  printf '%s\n' "${mapped_state}"
}

running_pid() {
  set_pid_record_state
  if [ "${record_state}" = "active" ]; then
    printf '%s\n' "${record_pid}"
    return 0
  fi

  return 1
}

recorded_instance_running() {
  local current_start

  if ! read_pid_record; then
    return 1
  fi

  if [ "${record_format}" != "metadata" ] || [ -z "${record_start}" ]; then
    return 1
  fi

  if ! is_pid_running "${record_pid}"; then
    return 1
  fi

  current_start="$(process_start_marker "${record_pid}")"
  [ -n "${current_start}" ] && [ "${current_start}" = "${record_start}" ]
}

ensure_private_dir() {
  local dir="$1"
  local manage_existing="${2:-false}"

  if [ -z "${dir}" ]; then
    return 0
  fi

  if [ "${dir}" = "." ]; then
    dir="$(pwd -P)"
  fi

  if [ -d "${dir}" ]; then
    if [ -L "${dir}" ]; then
      echo "Refusing to use symlinked runtime directory: ${dir}" >&2
      exit 1
    fi

    if [ "${manage_existing}" = "true" ]; then
      chmod 700 "${dir}"
    else
      reject_unsafe_custom_dir "${dir}"
    fi
    return 0
  fi

  (umask 077 && mkdir -p "${dir}")
  chmod 700 "${dir}"
}

path_mode() {
  local path="$1"

  if stat -c '%a' "${path}" >/dev/null 2>&1; then
    stat -c '%a' "${path}"
    return
  fi

  stat -f '%Lp' "${path}"
}

path_owner_and_mode() {
  local path="$1"

  if stat -c '%u:%g:%a' "${path}" >/dev/null 2>&1; then
    stat -c '%u:%g:%a' "${path}"
    return 0
  fi

  stat -f '%u:%g:%Lp' "${path}"
}

is_group_or_world_writable_mode() {
  local mode="$1"
  local perms group other

  perms="${mode}"
  while [ "${#perms}" -lt 3 ]; do
    perms="0${perms}"
  done
  perms="${perms: -3}"
  group="${perms:1:1}"
  other="${perms:2:1}"

  [ $((10#${group} & 2)) -ne 0 ] || [ $((10#${other} & 2)) -ne 0 ]
}

reject_unsafe_custom_dir() {
  local dir="$1"
  local mode

  mode="$(path_mode "${dir}")"
  if is_group_or_world_writable_mode "${mode}"; then
    echo "Refusing to use unsafe runtime directory: ${dir} must not be group- or world-writable." >&2
    exit 1
  fi
}

reject_unsafe_runtime_file() {
  local file="$1"

  if [ -L "${file}" ]; then
    echo "Refusing to use symlinked runtime file: ${file}" >&2
    exit 1
  fi

  if [ -e "${file}" ] && [ ! -f "${file}" ]; then
    echo "Refusing to use non-regular runtime file: ${file}" >&2
    exit 1
  fi
}

# `gateway_dir` belongs to the unprivileged CPA identity once installed. Root
# must never follow a path inside it: a planted symlink would let the child
# redirect a privileged chown or chmod onto any root-owned file.
reject_symlinks_under() {
  local dir="$1"
  local found

  [ -d "${dir}" ] || return 0
  found="$(find "${dir}" -type l -print 2>/dev/null | sed -n '1p')"
  if [ -n "${found}" ]; then
    echo "Refusing to continue: ${found} is a symlink inside ${dir}, which belongs to the CPA identity" >&2
    exit 1
  fi
}

is_managed_runtime_dir() {
  local dir="$1"

  { [ "${dir}" = "${run_dir}" ] && [ "${manage_run_dir}" = "true" ]; } ||
    { [ "${dir}" = "${log_dir}" ] && [ "${manage_log_dir}" = "true" ]; } ||
    { [ "${dir}" = "${data_dir}" ] && [ "${manage_data_dir}" = "true" ]; }
}

reject_unsafe_runtime_file_parent() {
  local file="$1"
  local parent_dir

  parent_dir="$(dirname "${file}")"
  if [ -z "${parent_dir}" ] || [ ! -e "${parent_dir}" ]; then
    return 0
  fi

  if [ -L "${parent_dir}" ]; then
    echo "Refusing to use symlinked runtime directory: ${parent_dir}" >&2
    exit 1
  fi

  if [ ! -d "${parent_dir}" ]; then
    echo "Refusing to use non-directory runtime path: ${parent_dir}" >&2
    exit 1
  fi

  if ! is_managed_runtime_dir "${parent_dir}"; then
    reject_unsafe_custom_dir "${parent_dir}"
  fi
}

prepare_private_file() {
  local file="$1"
  local parent_dir

  reject_unsafe_runtime_file "${file}"
  parent_dir="$(dirname "${file}")"
  if [ "${parent_dir}" = "${run_dir}" ]; then
    ensure_private_dir "${parent_dir}" "${manage_run_dir}"
  elif [ "${parent_dir}" = "${log_dir}" ]; then
    ensure_private_dir "${parent_dir}" "${manage_log_dir}"
  elif [ "${parent_dir}" = "${data_dir}" ]; then
    ensure_private_dir "${parent_dir}" "${manage_data_dir}"
  else
    ensure_private_dir "${parent_dir}" "false"
  fi

  (umask 077 && touch "${file}")
  chmod 600 "${file}"
}

prepare_runtime_paths() {
  ensure_private_dir "${run_dir}" "${manage_run_dir}"
  ensure_private_dir "${log_dir}" "${manage_log_dir}"
  prepare_private_file "${log_file}"
}

write_pid_record() {
  local pid="$1"
  local current_binary current_command current_start tmp_file

  current_start="$(process_start_marker "${pid}")"
  current_binary="$(process_executable_path "${pid}" || true)"
  current_command="$(process_command_line "${pid}")"

  if [ -z "${current_start}" ] || { [ -z "${current_binary}" ] && [ -z "${current_command}" ]; }; then
    return 1
  fi

  tmp_file="${pid_file}.tmp.$$"
  prepare_private_file "${tmp_file}"
  {
    printf 'pid=%s\n' "${pid}"
    printf 'start=%s\n' "${current_start}"
    printf 'binary=%s\n' "${current_binary}"
    printf 'command=%s\n' "${current_command}"
  } >"${tmp_file}"
  chmod 600 "${tmp_file}"
  mv -f "${tmp_file}" "${pid_file}"
  chmod 600 "${pid_file}"
}

child_pid_if_active() {
  local child_file="$1"
  local saved_format="${record_format}"
  local saved_pid="${record_pid}"
  local saved_start="${record_start}"
  local saved_binary="${record_binary}"
  local saved_command="${record_command}"
  local saved_state="${record_state}"
  local active_pid=""

  set_pid_record_state_for "${child_file}"
  if [ "${record_state}" = "active" ]; then
    active_pid="${record_pid}"
  fi

  record_format="${saved_format}"
  record_pid="${saved_pid}"
  record_start="${saved_start}"
  record_binary="${saved_binary}"
  record_command="${saved_command}"
  record_state="${saved_state}"

  if [ -n "${active_pid}" ]; then
    printf '%s\n' "${active_pid}"
    return 0
  fi
  return 1
}

all_v2_children_active() {
  child_pid_if_active "${run_dir}/runtime-supervisor.pid" >/dev/null 2>&1 &&
    child_pid_if_active "${run_dir}/manager.pid" >/dev/null 2>&1 &&
    child_pid_if_active "${run_dir}/ingress.pid" >/dev/null 2>&1
}

# The Supervisor never stops its CPA child (its Close contract leaves that to a
# container runtime) and a crashed launcher cannot either, so `cleanup_v2_children`
# would otherwise leave cli-proxy-api holding the CPA port and the next start
# would fail with "cpa-gateway port ... already bound".
expected_cpa_uid() {
  local cpa_user="${CPAMP_CPA_USER:-cpamp-cpa}"

  if [ -n "${CPAMP_RUNTIME_CPA_UID:-}" ]; then
    printf '%s\n' "${CPAMP_RUNTIME_CPA_UID}"
    return 0
  fi
  if [ "$(id -u)" -eq 0 ] && [ "$(uname -s)" = "Linux" ]; then
    if [[ "${cpa_user}" =~ ^[a-z_][a-z0-9_-]*$ ]] && id -u "${cpa_user}" >/dev/null 2>&1; then
      id -u "${cpa_user}"
    else
      printf '10001\n'
    fi
    return 0
  fi
  id -u
}

listening_pids_on_port() {
  local port="$1"
  local hex_port inodes inode pid fd target file

  if [ -d /proc/net ]; then
    hex_port="$(printf '%04X' "$((10#${port}))")"
    inodes="$(
      for file in /proc/net/tcp /proc/net/tcp6; do
        [ -r "${file}" ] || continue
        awk -v wanted="${hex_port}" '
          NR > 1 && $4 == "0A" && $10 != "0" && $10 != "" {
            count = split($2, parts, ":")
            if (count >= 2 && parts[count] == wanted) print $10
          }
        ' "${file}"
      done
    )"
    [ -n "${inodes}" ] || return 0
    for pid in /proc/[0-9]*; do
      pid="${pid#/proc/}"
      [ -d "/proc/${pid}/fd" ] || continue
      for fd in "/proc/${pid}/fd/"*; do
        [ -L "${fd}" ] || continue
        target="$(readlink "${fd}" 2>/dev/null || true)"
        case "${target}" in
          socket:\[*\])
            inode="${target#socket:[}"
            inode="${inode%]}"
            ;;
          *) continue ;;
        esac
        if printf '%s\n' "${inodes}" | grep -qx "${inode}"; then
          printf '%s\n' "${pid}"
          break
        fi
      done
    done
    return 0
  fi

  if command -v lsof >/dev/null 2>&1; then
    lsof -nP -a -iTCP:"${port}" -sTCP:LISTEN -t 2>/dev/null | sort -u || true
  fi
}

# Instance-scoped provenance for the CPA child, mirroring the launcher. The
# Supervisor spawns CPA with `-config <runtime_root>/.../config.yaml` once a
# destination is staged and otherwise inherits the Gateway directory as its
# working directory, so both the entry point and the runtime configuration lie
# inside this installation. A process that only listens on the CPA port, or only
# carries a matching argv substring under the same UID, is untrusted and is left
# untouched for the operator.
#
# The launcher-written record pins a pid and start time; it is advisory. `ctl`
# decides attribution from live process state (identity, entry point, runtime
# configuration) and only accepts a record whose pinned start time still matches
# the live process, so a stale or forged file can never widen what is signalled.
cpa_runtime_root() {
  local runtime_data_dir="${CPAMP_RUNTIME_DATA_DIR:-"${data_dir}/runtime"}"
  local journal_path="${CPAMP_RUNTIME_JOURNAL_PATH:-"${runtime_data_dir}/supervisor/operations.sqlite"}"

  dirname "$(dirname "${journal_path}")"
}

cpa_supervisor_dir() {
  local runtime_data_dir="${CPAMP_RUNTIME_DATA_DIR:-"${data_dir}/runtime"}"
  local journal_path="${CPAMP_RUNTIME_JOURNAL_PATH:-"${runtime_data_dir}/supervisor/operations.sqlite"}"

  dirname "${journal_path}"
}

is_instance_cpa_executable_path() {
  local candidate_path="$1"
  local primary_cpa_bin="$2"
  local sup_dir="$3"
  local stage_prefix rel_path seg

  [ -n "${candidate_path}" ] || return 1
  if [ -n "${primary_cpa_bin}" ] && [ "${candidate_path}" = "${primary_cpa_bin}" ]; then
    return 0
  fi

  [ -n "${sup_dir}" ] || return 1
  while [ "${sup_dir}" != "/" ] && [ "${sup_dir%/}" != "${sup_dir}" ]; do
    sup_dir="${sup_dir%/}"
  done
  stage_prefix="${sup_dir}/artifacts/cpa/"
  case "${candidate_path}" in
    "${stage_prefix}"*/cli-proxy-api)
      rel_path="${candidate_path#"${stage_prefix}"}"
      seg="${rel_path%/cli-proxy-api}"
      [ -n "${seg}" ] || return 1
      case "${seg}" in
        */* | . | .. | *..*) return 1 ;;
      esac
      return 0
      ;;
  esac
  return 1
}

cpa_provenance_file() {
  printf '%s\n' "${run_dir}/cpa-instance.provenance"
}

process_stat_field() {
  local pid="$1"
  local field="$2"
  local line

  [ -r "/proc/${pid}/stat" ] || return 1
  line="$(sed 's/^[0-9]* (.*) //' "/proc/${pid}/stat" 2>/dev/null || true)"
  [ -n "${line}" ] || return 1
  printf '%s\n' "${line}" | awk -v field="${field}" '{print $field}'
}

process_parent_pid() {
  local pid="$1"
  local parent=""

  parent="$(process_stat_field "${pid}" 2 || true)"
  if [ -n "${parent}" ]; then
    printf '%s\n' "${parent}"
    return 0
  fi
  ps -o ppid= -p "${pid}" 2>/dev/null | tr -d ' ' || true
}

process_is_descendant_of() {
  local pid="$1"
  local ancestor="$2"
  local current="${pid}"
  local depth=0

  [ -n "${ancestor}" ] || return 1
  while [ -n "${current}" ] && [ "${depth}" -lt 32 ]; do
    if [ "${current}" = "${ancestor}" ]; then
      return 0
    fi
    case "${current}" in
      0 | 1) return 1 ;;
    esac
    current="$(process_parent_pid "${current}" || true)"
    depth=$((depth + 1))
  done
  return 1
}

process_argv_tokens() {
  local pid="$1"

  if [ -r "/proc/${pid}/cmdline" ]; then
    tr '\0' '\n' <"/proc/${pid}/cmdline" 2>/dev/null || true
    return 0
  fi
  ps -ww -p "${pid}" -o args= 2>/dev/null | tr ' ' '\n'
}

process_working_directory() {
  local pid="$1"
  local cwd=""

  if [ -L "/proc/${pid}/cwd" ]; then
    cwd="$(resolve_path "/proc/${pid}/cwd")"
    [ -n "${cwd}" ] && printf '%s\n' "${cwd}"
    return 0
  fi
  if command -v lsof >/dev/null 2>&1; then
    lsof -a -p "${pid}" -d cwd -Fn 2>/dev/null | sed -n 's/^n//p' | head -n 1
  fi
}

cpa_provenance_record_start() {
  local provenance_file="$1"
  local wanted="$2"
  local record_pid record_start record_rest

  [ -f "${provenance_file}" ] || return 1
  while IFS='|' read -r record_pid record_start record_rest; do
    case "${record_pid}" in
      '' | '#'* | instance) continue ;;
    esac
    if [ "${record_pid}" = "${wanted}" ]; then
      printf '%s\n' "${record_start}"
      return 0
    fi
  done <"${provenance_file}"
  return 1
}

cpa_process_matches_instance() {
  local pid="$1"
  local runtime_root="$2"
  local supervisor_dir="${3:-$(cpa_supervisor_dir)}"
  local owner exe cwd token previous
  local entry_ok=0
  local config_ok=0

  [ -n "${runtime_root}" ] || return 1
  [ -n "${pid}" ] || return 1
  [ "${pid}" = "$$" ] && return 1
  is_pid_running "${pid}" || return 1

  owner="$(ps -o uid= -p "${pid}" 2>/dev/null | tr -d ' ' || true)"
  [ -n "${owner}" ] && [ "${owner}" = "$(expected_cpa_uid)" ] || return 1

  exe="$(process_executable_path "${pid}" || true)"
  if [ -n "${exe}" ] && is_instance_cpa_executable_path "${exe}" "${cpa_bin}" "${supervisor_dir}"; then
    entry_ok=1
  fi

  previous=""
  while IFS= read -r token; do
    if [ "${entry_ok}" -eq 0 ] && is_instance_cpa_executable_path "${token}" "${cpa_bin}" "${supervisor_dir}"; then
      entry_ok=1
    fi
    case "${token}" in
      -config=*)
        case "${token#-config=}" in
          "${runtime_root}"/*) config_ok=1 ;;
        esac
        ;;
      *)
        if [ "${previous}" = "-config" ]; then
          case "${token}" in
            "${runtime_root}"/*) config_ok=1 ;;
          esac
        fi
        ;;
    esac
    previous="${token}"
  done <<<"$(process_argv_tokens "${pid}")"

  if [ "${config_ok}" -eq 0 ]; then
    cwd="$(process_working_directory "${pid}" || true)"
    case "${cwd}" in
      "${runtime_root}" | "${runtime_root}"/*) config_ok=1 ;;
    esac
  fi

  [ "${entry_ok}" -eq 1 ] && [ "${config_ok}" -eq 1 ]
}

# Attribution requires the instance tuple *and* a pin written by the launcher, or
# a live place in the running Supervisor's process tree. Without one of those the
# process is not this installation's child and must not be signalled.
cpa_process_is_instance_owned() {
  local pid="$1"
  local runtime_root="$2"
  local provenance_file="$3"
  local supervisor_dir="${4:-$(cpa_supervisor_dir)}"
  local recorded supervisor_pid

  cpa_process_matches_instance "${pid}" "${runtime_root}" "${supervisor_dir}" || return 1

  recorded="$(cpa_provenance_record_start "${provenance_file}" "${pid}" || true)"
  if [ -n "${recorded}" ]; then
    [ "${recorded}" = "$(process_start_marker "${pid}")" ]
    return $?
  fi

  supervisor_pid="$(child_pid_if_active "${run_dir}/runtime-supervisor.pid" 2>/dev/null || true)"
  process_is_descendant_of "${pid}" "${supervisor_pid}"
}

reap_orphaned_cpa_processes() {
  local address runtime_root supervisor_dir provenance_file stage_prefix=""
  local port candidates pid pids="" i alive

  address="$(resolve_cpa_address)"
  runtime_root="$(cpa_runtime_root)"
  supervisor_dir="$(cpa_supervisor_dir)"
  provenance_file="$(cpa_provenance_file)"
  if [ -n "${supervisor_dir}" ]; then
    stage_prefix="${supervisor_dir%/}/artifacts/cpa/"
  fi

  port="$(printf '%s\n' "${address}" | sed -n 's/.*://p')"
  case "${port}" in
    '' | *[!0-9]*) return 0 ;;
  esac

  candidates="$(
    listening_pids_on_port "${port}"
    # The entry point travels through the environment: as an awk operand it
    # would match the command line of the collector itself.
    ps -ww -eo pid=,args= 2>/dev/null |
      CPAMP_CPA_ENTRY_POINT="${cpa_bin}" CPAMP_CPA_STAGE_PREFIX="${stage_prefix}" awk '
        (ENVIRON["CPAMP_CPA_ENTRY_POINT"] != "" && index($0, ENVIRON["CPAMP_CPA_ENTRY_POINT"]) > 0) ||
        (ENVIRON["CPAMP_CPA_STAGE_PREFIX"] != "" && index($0, ENVIRON["CPAMP_CPA_STAGE_PREFIX"]) > 0) {
          print $1
        }
      '
  )"

  for pid in $(printf '%s\n' "${candidates}" | sed '/^[[:space:]]*$/d' | sort -u); do
    [ "${pid}" = "$$" ] && continue
    is_pid_running "${pid}" || continue
    if ! cpa_process_is_instance_owned "${pid}" "${runtime_root}" "${provenance_file}" "${supervisor_dir}"; then
      echo "Refusing to signal PID ${pid} on ${address}: it cannot be attributed to this installation; operator intervention required" >&2
      continue
    fi
    echo "Stopping orphaned CPA child (PID ${pid}) on ${address}" >&2
    kill -TERM "${pid}" >/dev/null 2>&1 || true
    pids="${pids}${pid}"$'\n'
  done

  [ -n "${pids}" ] || return 0
  i=0
  while [ "${i}" -lt 50 ]; do
    alive=0
    for pid in ${pids}; do
      if is_pid_running "${pid}"; then
        alive=1
      fi
    done
    [ "${alive}" -eq 0 ] && return 0
    sleep 0.1
    i=$((i + 1))
  done
  for pid in ${pids}; do
    if is_pid_running "${pid}"; then
      # Re-validate the same identity on the same PID: a reused PID must never
      # receive this escalation.
      if ! cpa_process_is_instance_owned "${pid}" "${runtime_root}" "${provenance_file}" "${supervisor_dir}"; then
        echo "Refusing to SIGKILL PID ${pid} on ${address}: its instance provenance no longer matches" >&2
        continue
      fi
      echo "Orphaned CPA child (PID ${pid}) did not exit; sending SIGKILL" >&2
      kill -KILL "${pid}" >/dev/null 2>&1 || true
    fi
  done
}

_collect_attributable_cpa_candidates() {
  local port="$1"
  local inst_cpa_bin="$2"
  local inst_provenance_file="$3"
  local inst_supervisor_dir="${4:-}"
  local stage_prefix=""
  local record_pid record_start record_rest

  if [ -n "${inst_supervisor_dir}" ]; then
    stage_prefix="${inst_supervisor_dir%/}/artifacts/cpa/"
  fi
  if [ -n "${port}" ]; then
    listening_pids_on_port "${port}"
  fi
  ps -ww -eo pid=,args= 2>/dev/null |
    CPAMP_CPA_ENTRY_POINT="${inst_cpa_bin}" CPAMP_CPA_STAGE_PREFIX="${stage_prefix}" awk '
      (ENVIRON["CPAMP_CPA_ENTRY_POINT"] != "" && index($0, ENVIRON["CPAMP_CPA_ENTRY_POINT"]) > 0) ||
      (ENVIRON["CPAMP_CPA_STAGE_PREFIX"] != "" && index($0, ENVIRON["CPAMP_CPA_STAGE_PREFIX"]) > 0) {
        print $1
      }
    '
  if [ -f "${inst_provenance_file}" ] && [ ! -L "${inst_provenance_file}" ]; then
    while IFS='|' read -r record_pid record_start record_rest; do
      case "${record_pid}" in
        '' | '#'* | instance) continue ;;
      esac
      printf '%s\n' "${record_pid}"
    done <"${inst_provenance_file}"
  fi
}

find_attributable_cpa_pids_for_instance() {
  local inst_run_dir="$1"
  local inst_data_dir="$2"
  local inst_cpa_bin="$3"
  local inst_cpa_addr="${4:-}"
  local inst_cpa_uid="${5:-}"
  local inst_runtime_data_dir="${CPAMP_RUNTIME_DATA_DIR:-"${inst_data_dir}/runtime"}"
  local inst_journal_path="${CPAMP_RUNTIME_JOURNAL_PATH:-"${inst_runtime_data_dir}/supervisor/operations.sqlite"}"
  local inst_supervisor_dir inst_runtime_root
  inst_supervisor_dir="$(dirname "${inst_journal_path}")"
  inst_runtime_root="$(dirname "${inst_supervisor_dir}")"
  local inst_provenance_file="${inst_run_dir}/cpa-instance.provenance"
  local address="" port="" candidates="" pid

  if [ -f "${inst_run_dir}/cpa.address" ] && [ ! -L "${inst_run_dir}/cpa.address" ]; then
    address="$(sed -n '1p' "${inst_run_dir}/cpa.address" 2>/dev/null | tr -d '[:space:]' || true)"
  fi
  if [ -z "${address}" ] || ! split_host_port "${address}" >/dev/null 2>&1; then
    if [ -n "${inst_cpa_addr}" ]; then
      address="${inst_cpa_addr}"
    else
      address="$(cpa_address_from_environment)"
    fi
  fi

  port="$(printf '%s\n' "${address}" | sed -n 's/.*://p')"
  case "${port}" in
    '' | *[!0-9]*) port="" ;;
  esac

  candidates="$(_collect_attributable_cpa_candidates "${port}" "${inst_cpa_bin}" "${inst_provenance_file}" "${inst_supervisor_dir}")"

  (
    run_dir="${inst_run_dir}"
    data_dir="${inst_data_dir}"
    cpa_bin="${inst_cpa_bin}"
    if [ -n "${inst_cpa_uid}" ]; then
      export CPAMP_RUNTIME_CPA_UID="${inst_cpa_uid}"
    fi
    for pid in $(printf '%s\n' "${candidates}" | sed '/^[[:space:]]*$/d' | sort -u); do
      [ "${pid}" = "$$" ] && continue
      is_pid_running "${pid}" || continue
      if cpa_process_is_instance_owned "${pid}" "${inst_runtime_root}" "${inst_provenance_file}" "${inst_supervisor_dir}"; then
        printf '%s\n' "${pid}"
      fi
    done
  )
}

cleanup_v2_children() {
  local child_name child_file child_pid
  for child_name in ingress manager runtime-supervisor; do
    child_file="${run_dir}/${child_name}.pid"
    if child_pid="$(child_pid_if_active "${child_file}" 2>/dev/null)"; then
      kill -TERM "${child_pid}" >/dev/null 2>&1 || true
      local i=0
      while [ "${i}" -lt 50 ]; do
        if ! is_pid_running "${child_pid}"; then
          break
        fi
        sleep 0.1
        i=$((i + 1))
      done
      if is_pid_running "${child_pid}"; then
        local verified_child_pid=""
        verified_child_pid="$(child_pid_if_active "${child_file}" 2>/dev/null || true)"
        if [ "${verified_child_pid}" = "${child_pid}" ]; then
          kill -KILL "${child_pid}" >/dev/null 2>&1 || true
        fi
      fi
    fi
    rm -f "${child_file}"
  done
  reap_orphaned_cpa_processes
  rm -f "${run_dir}/launcher.ready" "${run_dir}/launcher.drain"
}

start_v2_app() {
  local launcher_bin
  if ! launcher_bin="$(resolve_launcher_bin)"; then
    echo "Launcher is not executable: ${bin_dir}/cpamp-native-launcher" >&2
    exit 1
  fi

  set_pid_record_state
  case "${record_state}" in
    active)
      if all_v2_children_active; then
        echo "${app_name} is already running with PID ${record_pid}"
        return 0
      fi
      stop_app >/dev/null 2>&1 || true
      ;;
    missing)
      ;;
    stale | invalid)
      rm -f "${pid_file}"
      ;;
    conflict)
      echo "Refusing to start: ${pid_file} points to a running process that could not be strongly verified." >&2
      exit 1
      ;;
  esac

  prepare_runtime_paths
  if [ "$(dirname "${pid_file}")" = "${run_dir}" ]; then
    ensure_private_dir "${run_dir}" "${manage_run_dir}"
  else
    ensure_private_dir "$(dirname "${pid_file}")" "false"
  fi

  cleanup_v2_children
  rm -f "${pid_file}"

  local pid
  (
    cd "${home_dir}"
    export CPAMP_HOME="${home_dir}"
    export CPAMP_RUN_DIR="${run_dir}"
    export CPAMP_LOG_DIR="${log_dir}"
    export CPAMP_PID_FILE="${pid_file}"
    export CPAMP_LOG_FILE="${log_file}"
    # Hand the launcher the address this installation resolves, so `start` and
    # `stop` always agree and neither falls back to a hardcoded 8317.
    launcher_cpa_address="${CPAMP_RUNTIME_CPA_ADDR:-}"
    if [ -z "${launcher_cpa_address}" ]; then
      launcher_cpa_address="$(resolve_cpa_address_for_instance "${run_dir}")"
    fi
    export CPAMP_RUNTIME_CPA_ADDR="${launcher_cpa_address}"
    export CPAMP_RUNTIME_CPA_LISTEN_LOOPBACK=1
    unset CPAMP_UPGRADE_LOCK_TOKEN
    if [ "$(basename "${launcher_bin}")" = "cpamp-launcher" ]; then
      export CPAMP_NATIVE_DATA_DIR="${data_dir}"
      export CPAMP_NATIVE_RUN_DIR="${run_dir}"
      export CPAMP_NATIVE_LOG_DIR="${log_dir}"
      export CPAMP_NATIVE_PID_FILE="${pid_file}"
      export CPAMP_NATIVE_LOG_FILE="${log_file}"
      exec nohup "${launcher_bin}" --mode=native --home="${home_dir}" "$@"
    else
      exec nohup "${launcher_bin}" "$@"
    fi
  ) >>"${log_file}" 2>&1 &
  pid="$!"

  local timeout_sec="${CPAMP_STARTUP_TIMEOUT_SEC:-30}"
  local max_ticks=$((timeout_sec * 10))
  local tick=0
  local is_darwin_go_launcher=0
  if [ "$(uname -s)" = "Darwin" ] && [ "$(basename "${launcher_bin}")" = "cpamp-launcher" ]; then
    is_darwin_go_launcher=1
  fi
  while [ "${tick}" -lt "${max_ticks}" ]; do
    if ! is_pid_running "${pid}"; then
      break
    fi
    if [ -f "${run_dir}/launcher.ready" ] && { [ "${is_darwin_go_launcher}" -eq 1 ] || all_v2_children_active; }; then
      if write_pid_record "${pid}" && pid="$(running_pid)"; then
        local r_pid m_pid i_pid
        r_pid="$(child_pid_if_active "${run_dir}/runtime-supervisor.pid" || true)"
        m_pid="$(child_pid_if_active "${run_dir}/manager.pid" || true)"
        i_pid="$(child_pid_if_active "${run_dir}/ingress.pid" || true)"
        echo "${app_name} started with PID ${pid}"
        if [ -n "${r_pid}" ] || [ -n "${m_pid}" ] || [ -n "${i_pid}" ]; then
          echo "Components: runtime-supervisor (PID ${r_pid:-n/a}), manager (PID ${m_pid:-n/a}), ingress (PID ${i_pid:-n/a})"
        fi
        echo "Log: ${log_file}"
        return 0
      fi
    fi
    sleep 0.1
    tick=$((tick + 1))
  done

  kill "${pid}" >/dev/null 2>&1 || true
  cleanup_v2_children
  rm -f "${pid_file}"
  echo "${app_name} failed to start. Recent log output:" >&2
  if [ -f "${log_file}" ]; then
    tail -n 40 "${log_file}" >&2
  fi
  exit 1
}

start_app() {
  ensure_no_active_upgrade_lock "${home_dir}" "start"
  if is_v2_mode; then
    start_v2_app "$@"
    return 0
  fi

  local launch_binary="${binary}"
  if [[ "${launch_binary}" != /* ]]; then
    launch_binary="$(resolve_path "${launch_binary}")"
  fi

  if [ ! -x "${launch_binary}" ]; then
    echo "Binary is not executable: ${binary}" >&2
    exit 1
  fi

  set_pid_record_state
  case "${record_state}" in
    active)
      echo "${app_name} is already running with PID ${record_pid}"
      return 0
      ;;
    missing)
      ;;
    stale | invalid)
      rm -f "${pid_file}"
      ;;
    conflict)
      echo "Refusing to start: ${pid_file} points to a running process that could not be strongly verified." >&2
      exit 1
      ;;
  esac

  prepare_runtime_paths
  if [ "$(dirname "${pid_file}")" = "${run_dir}" ]; then
    ensure_private_dir "${run_dir}" "${manage_run_dir}"
  else
    ensure_private_dir "$(dirname "${pid_file}")" "false"
  fi

  rm -f "${pid_file}"

  local pid
  (cd "${script_dir}" && exec nohup "${launch_binary}" "$@") >>"${log_file}" 2>&1 &
  pid="$!"

  sleep 1
  if write_pid_record "${pid}" && pid="$(running_pid)"; then
    echo "${app_name} started with PID ${pid}"
    echo "Log: ${log_file}"
    return 0
  fi

  kill "${pid}" >/dev/null 2>&1 || true
  rm -f "${pid_file}"
  echo "${app_name} failed to start. Recent log output:" >&2
  if [ -f "${log_file}" ]; then
    tail -n 40 "${log_file}" >&2
  fi
  exit 1
}

restart_app() {
  ensure_no_active_upgrade_lock "${home_dir}" "restart"
  stop_app
  start_app "$@"
}

_parsed_drain_valid=0
_parsed_drain_canonical="90s"
_parsed_drain_sec=90

_parse_drain_timeout_core() {
  local raw="${1:-}"
  local trimmed canonical rest num_part unit int_part frac_part
  local unit_ns mult pow10 max_int_digits int_ns frac_ns
  local frac_padded frac_head sub_digits drain_sec
  local total_ns=0
  local max_ns=3600000000000
  local saved_lc_all="${LC_ALL-}"
  local had_lc_all=0

  _parsed_drain_valid=0
  _parsed_drain_canonical="90s"
  _parsed_drain_sec=90

  if [ "${LC_ALL+x}" = "x" ]; then
    had_lc_all=1
  fi

  trimmed="${raw#"${raw%%[![:space:]]*}"}"
  trimmed="${trimmed%"${trimmed##*[![:space:]]}"}"
  if [ -z "${trimmed}" ]; then
    _parsed_drain_valid=1
    _parsed_drain_canonical="90s"
    _parsed_drain_sec=90
    return 0
  fi

  if [ "${#trimmed}" -gt 32 ]; then
    return 0
  fi

  if [[ "${trimmed}" =~ ^[0123456789]+$ ]]; then
    int_part="${trimmed#"${trimmed%%[!0]*}"}"
    if [ -z "${int_part}" ] || [ "${#int_part}" -gt 4 ] ||
      [ "$((10#${int_part}))" -lt 1 ] || [ "$((10#${int_part}))" -gt 3600 ]; then
      return 0
    fi
    _parsed_drain_valid=1
    _parsed_drain_sec="$((10#${int_part}))"
    _parsed_drain_canonical="${_parsed_drain_sec}s"
    return 0
  fi

  canonical="${trimmed}"
  if [ "${canonical:0:1}" = "+" ]; then
    canonical="${canonical:1}"
  fi
  canonical="${canonical//$'\xc2\xb5'/u}"
  canonical="${canonical//$'\xce\xbc'/u}"

  if [ -z "${canonical}" ] || [ "${#canonical}" -gt 32 ]; then
    return 0
  fi

  LC_ALL=C
  rest="${canonical}"
  while [ -n "${rest}" ]; do
    if [[ "${rest}" =~ ^([0123456789]+(\.[0123456789]*)?|\.[0123456789]+)(ns|us|ms|h|m|s)(.*)$ ]]; then
      num_part="${BASH_REMATCH[1]}"
      unit="${BASH_REMATCH[3]}"
      rest="${BASH_REMATCH[4]}"
    else
      total_ns=-1
      break
    fi

    case "${unit}" in
      ns) unit_ns=1;             mult=1;  pow10=0;  max_int_digits=13 ;;
      us) unit_ns=1000;          mult=1;  pow10=3;  max_int_digits=10 ;;
      ms) unit_ns=1000000;       mult=1;  pow10=6;  max_int_digits=7  ;;
      s)  unit_ns=1000000000;    mult=1;  pow10=9;  max_int_digits=4  ;;
      m)  unit_ns=60000000000;   mult=6;  pow10=10; max_int_digits=2  ;;
      h)  unit_ns=3600000000000; mult=36; pow10=11; max_int_digits=1  ;;
      *)  total_ns=-1; break ;;
    esac

    if [[ "${num_part}" == *.* ]]; then
      int_part="${num_part%%.*}"
      frac_part="${num_part#*.}"
    else
      int_part="${num_part}"
      frac_part=""
    fi

    int_part="${int_part#"${int_part%%[!0]*}"}"
    int_ns=0
    if [ -n "${int_part}" ]; then
      if [ "${#int_part}" -gt "${max_int_digits}" ]; then
        total_ns=-1
        break
      fi
      int_ns=$((10#${int_part} * unit_ns))
    fi

    frac_ns=0
    if [ -n "${frac_part}" ] && [ "${pow10}" -gt 0 ]; then
      frac_padded="${frac_part}00000000000000"
      frac_head="${frac_padded:0:${pow10}}"
      frac_ns=$((10#${frac_head} * mult))
      sub_digits="${frac_padded:${pow10}:3}"
      frac_ns=$((frac_ns + (10#${sub_digits} * mult) / 1000))
    fi

    total_ns=$((total_ns + int_ns + frac_ns))
    if [ "${total_ns}" -gt "${max_ns}" ]; then
      total_ns=-1
      break
    fi
  done

  if [ "${had_lc_all}" -eq 1 ]; then
    export LC_ALL="${saved_lc_all}"
  else
    unset LC_ALL
  fi

  if [ "${total_ns}" -le 0 ] || [ "${total_ns}" -gt "${max_ns}" ]; then
    return 0
  fi

  drain_sec=$(((total_ns + 999999999) / 1000000000))
  if [ "${drain_sec}" -lt 1 ] || [ "${drain_sec}" -gt 3600 ]; then
    return 0
  fi

  _parsed_drain_valid=1
  _parsed_drain_canonical="${canonical}"
  _parsed_drain_sec="${drain_sec}"
}

resolve_drain_timeout_sec() {
  local raw="${1:-}"
  local trimmed="${raw#"${raw%%[![:space:]]*}"}"
  trimmed="${trimmed%"${trimmed##*[![:space:]]}"}"
  _parse_drain_timeout_core "${raw}"
  if [ "${_parsed_drain_valid}" -ne 1 ]; then
    echo "Invalid CPAMP_DRAIN_TIMEOUT (${trimmed}); falling back to 90s" >&2
    printf '90\n'
    return 0
  fi
  printf '%s\n' "${_parsed_drain_sec}"
}


_parse_env_file_kv() {
  local env_file="$1"
  local callback_fn="$2"
  local raw_line tab_scrubbed trimmed key val parsed_val ch rest i len escaped closed tail

  while IFS= read -r raw_line || [ -n "${raw_line}" ]; do
    raw_line="${raw_line%$'\r'}"
    tab_scrubbed="${raw_line//$'\t'/ }"
    case "${tab_scrubbed}" in
      *[[:cntrl:]]*)
        echo "Refusing control character in EnvironmentFile: ${env_file}" >&2
        exit 1
        ;;
    esac

    trimmed="${raw_line#"${raw_line%%[![:space:]]*}"}"
    trimmed="${trimmed%"${trimmed##*[![:space:]]}"}"
    case "${trimmed}" in
      '' | '#'* | ';'*) continue ;;
    esac

    if [[ "${trimmed}" =~ ^export[[:space:]]+(.*)$ ]]; then
      trimmed="${BASH_REMATCH[1]}"
      trimmed="${trimmed#"${trimmed%%[![:space:]]*}"}"
    fi

    if ! [[ "${trimmed}" =~ ^([A-Za-z_][A-Za-z0-9_]*)=(.*)$ ]]; then
      continue
    fi
    key="${BASH_REMATCH[1]}"
    val="${BASH_REMATCH[2]}"
    val="${val#"${val%%[![:space:]]*}"}"

    parsed_val=""
    if [[ "${val}" == \"* ]]; then
      rest="${val:1}"
      len="${#rest}"
      i=0
      escaped=0
      closed=0
      while [ "${i}" -lt "${len}" ]; do
        ch="${rest:${i}:1}"
        if [ "${escaped}" -eq 1 ]; then
          if [ "${ch}" = '"' ] || [ "${ch}" = '\' ] || [ "${ch}" = '$' ]; then
            parsed_val="${parsed_val}${ch}"
          else
            parsed_val="${parsed_val}\\${ch}"
          fi
          escaped=0
          i=$((i + 1))
          continue
        fi
        if [ "${ch}" = '\' ]; then
          escaped=1
          i=$((i + 1))
          continue
        fi
        if [ "${ch}" = '"' ]; then
          closed=1
          tail="${rest:$((i + 1))}"
          tail="${tail#"${tail%%[![:space:]]*}"}"
          if [ -n "${tail}" ] && [[ "${tail}" != \#* ]] && [[ "${tail}" != \;* ]]; then
            echo "Refusing malformed quoted value in EnvironmentFile: ${env_file} (key ${key})" >&2
            exit 1
          fi
          break
        fi
        parsed_val="${parsed_val}${ch}"
        i=$((i + 1))
      done
      if [ "${closed}" -ne 1 ]; then
        echo "Refusing unterminated double-quoted value in EnvironmentFile: ${env_file} (key ${key})" >&2
        exit 1
      fi
    elif [[ "${val}" == \'* ]]; then
      rest="${val:1}"
      if [[ "${rest}" != *\'* ]]; then
        echo "Refusing unterminated single-quoted value in EnvironmentFile: ${env_file} (key ${key})" >&2
        exit 1
      fi
      parsed_val="${rest%%\'*}"
      tail="${rest#*\'}"
      tail="${tail#"${tail%%[![:space:]]*}"}"
      if [ -n "${tail}" ] && [[ "${tail}" != \#* ]] && [[ "${tail}" != \;* ]]; then
        echo "Refusing malformed single-quoted value in EnvironmentFile: ${env_file} (key ${key})" >&2
        exit 1
      fi
    else
      if [[ "${val}" == \#* ]]; then
        val=""
      else
        val="${val%%[[:space:]]#*}"
      fi
      val="${val%"${val##*[![:space:]]}"}"
      parsed_val="${val}"
    fi

    "${callback_fn}" "${key}" "${parsed_val}"
  done <"${env_file}"
}

_env_lookup_key=""
_env_lookup_val=""
_capture_env_lookup_val() {
  if [ "$1" = "${_env_lookup_key}" ]; then
    _env_lookup_val="$2"
  fi
}

_read_env_file_key() {
  local env_path="$1"
  local target_key="$2"

  if [ ! -e "${env_path}" ] && [ ! -L "${env_path}" ]; then
    return 0
  fi
  if [ -L "${env_path}" ]; then
    echo "Refusing symlinked cpamp.env file: ${env_path}" >&2
    return 1
  fi
  if [ ! -f "${env_path}" ]; then
    echo "Refusing non-regular cpamp.env path: ${env_path}" >&2
    return 1
  fi
  if [ ! -r "${env_path}" ]; then
    echo "Permission denied reading ${env_path}; re-run with sudo or adjust permissions." >&2
    return 1
  fi

  _env_lookup_key="${target_key}"
  _env_lookup_val=""
  _parse_env_file_kv "${env_path}" "_capture_env_lookup_val"
  if [ -n "${_env_lookup_val}" ]; then
    printf '%s\n' "${_env_lookup_val}"
  fi
}

_upsert_cpamp_env_kv() {
  local env_path="$1"
  local target_key="$2"
  local target_val="$3"
  local tmp_file="${env_path}.tmp.$$"
  local raw_line trimmed replaced=0 copy_failed=0

  if ! [[ "${target_key}" =~ ^[A-Za-z_][A-Za-z0-9_]*$ ]]; then
    echo "Invalid environment key name: ${target_key}" >&2
    exit 1
  fi
  require_safe_unit_value "${target_key}" "${target_val}"

  if [ -L "${env_path}" ]; then
    echo "Refusing symlinked cpamp.env file: ${env_path}" >&2
    exit 1
  fi
  if [ -e "${env_path}" ] && [ ! -f "${env_path}" ]; then
    echo "Refusing non-regular cpamp.env path: ${env_path}" >&2
    exit 1
  fi
  if [ -e "${env_path}" ] && [ ! -r "${env_path}" ]; then
    echo "Permission denied reading ${env_path}; re-run with sudo or adjust permissions." >&2
    exit 1
  fi
  if [ -L "${tmp_file}" ]; then
    echo "Refusing symlinked temporary cpamp.env file: ${tmp_file}" >&2
    exit 1
  fi
  if [ -e "${tmp_file}" ] && [ ! -f "${tmp_file}" ]; then
    echo "Refusing non-regular temporary cpamp.env path: ${tmp_file}" >&2
    exit 1
  fi

  if ! : >"${tmp_file}"; then
    rm -f "${tmp_file}" 2>/dev/null || true
    exit 1
  fi
  if [ -f "${env_path}" ]; then
    if ! {
      while IFS= read -r raw_line || [ -n "${raw_line}" ]; do
        raw_line="${raw_line%$'\r'}"
        trimmed="${raw_line#"${raw_line%%[![:space:]]*}"}"
        if [[ "${trimmed}" =~ ^(export[[:space:]]+)?([A-Za-z_][A-Za-z0-9_]*)=(.*)$ ]] &&
          [ "${BASH_REMATCH[2]}" = "${target_key}" ]; then
          if [ "${replaced}" -eq 0 ]; then
            printf '%s=%s\n' "${target_key}" "${target_val}" >>"${tmp_file}" || { copy_failed=1; break; }
            replaced=1
          fi
          continue
        fi
        printf '%s\n' "${raw_line}" >>"${tmp_file}" || { copy_failed=1; break; }
      done <"${env_path}"
    }; then
      copy_failed=1
    fi
  fi
  if [ "${copy_failed}" -eq 0 ] && [ "${replaced}" -eq 0 ]; then
    printf '%s=%s\n' "${target_key}" "${target_val}" >>"${tmp_file}" || copy_failed=1
  fi
  if [ "${copy_failed}" -ne 0 ]; then
    rm -f "${tmp_file}" 2>/dev/null || true
    exit 1
  fi
  chmod 0600 "${tmp_file}" || {
    rm -f "${tmp_file}" 2>/dev/null || true
    exit 1
  }
  if [ "$(id -u)" -eq 0 ]; then
    chown -h 0:0 "${tmp_file}" 2>/dev/null || true
  fi
  mv -f "${tmp_file}" "${env_path}" || {
    rm -f "${tmp_file}" 2>/dev/null || true
    exit 1
  }
  chmod 0600 "${env_path}"
}

_read_unit_env_kv() {
  local unit_file="$1"
  local callback_fn="$2"
  local in_service=0 raw_line trimmed_line env_rhs token_kv k v

  while IFS= read -r raw_line || [ -n "${raw_line}" ]; do
    raw_line="${raw_line%$'\r'}"
    trimmed_line="${raw_line#"${raw_line%%[![:space:]]*}"}"
    trimmed_line="${trimmed_line%"${trimmed_line##*[![:space:]]}"}"
    case "${trimmed_line}" in
      '' | '#'* | ';'*) continue ;;
      '[Service]') in_service=1; continue ;;
      '['*']') in_service=0; continue ;;
    esac
    [ "${in_service}" -eq 1 ] || continue
    if [[ "${trimmed_line}" =~ ^Environment[[:space:]]*=(.*)$ ]]; then
      env_rhs="${BASH_REMATCH[1]}"
      while true; do
        env_rhs="${env_rhs#"${env_rhs%%[![:space:]]*}"}"
        [ -n "${env_rhs}" ] || break
        if [[ "${env_rhs}" == \"* ]]; then
          env_rhs="${env_rhs:1}"
          if [[ "${env_rhs}" == *\"* ]]; then
            token_kv="${env_rhs%%\"*}"
            env_rhs="${env_rhs#*\"}"
          else
            token_kv="${env_rhs}"
            env_rhs=""
          fi
        elif [[ "${env_rhs}" == \'* ]]; then
          env_rhs="${env_rhs:1}"
          if [[ "${env_rhs}" == *\'* ]]; then
            token_kv="${env_rhs%%\'*}"
            env_rhs="${env_rhs#*\'}"
          else
            token_kv="${env_rhs}"
            env_rhs=""
          fi
        else
          token_kv="${env_rhs%%[[:space:]]*}"
          if [ "${token_kv}" = "${env_rhs}" ]; then
            env_rhs=""
          else
            env_rhs="${env_rhs#*[[:space:]]}"
          fi
        fi
        case "${token_kv}" in
          *=*)
            k="${token_kv%%=*}"
            v="${token_kv#*=}"
            "${callback_fn}" "${k}" "${v}"
            ;;
        esac
      done
    fi
  done <"${unit_file}"
}

_acc_unit_USAGE_DB_PATH=""
_acc_unit_CPAMP_HOME=""
_acc_unit_USAGE_DATA_DIR=""
_acc_unit_CPAMP_DATA_DIR=""
_acc_unit_CPAMP_INGRESS_CONTROL_ADDR=""
_acc_unit_CPAMP_INGRESS_CONTROL_URL=""
_acc_file_USAGE_DB_PATH=""
_acc_file_USAGE_DATA_DIR=""
_acc_file_CPAMP_DATA_DIR=""
_acc_file_CPAMP_PUBLIC_ORIGIN=""
_acc_file_CPAMP_INGRESS_CONTROL_ADDR=""
_acc_file_CPAMP_INGRESS_CONTROL_URL=""
_acc_file_CPAMP_INGRESS_CONTROL_TOKEN=""

_access_capture_unit_env() {
  case "$1" in
    CPAMP_HOME) _acc_unit_CPAMP_HOME="$2" ;;
    USAGE_DB_PATH) _acc_unit_USAGE_DB_PATH="$2" ;;
    USAGE_DATA_DIR) _acc_unit_USAGE_DATA_DIR="$2" ;;
    CPAMP_DATA_DIR) _acc_unit_CPAMP_DATA_DIR="$2" ;;
    CPAMP_INGRESS_CONTROL_ADDR) _acc_unit_CPAMP_INGRESS_CONTROL_ADDR="$2" ;;
    CPAMP_INGRESS_CONTROL_URL) _acc_unit_CPAMP_INGRESS_CONTROL_URL="$2" ;;
  esac
  return 0
}

_access_capture_file_env() {
  case "$1" in
    USAGE_DB_PATH) _acc_file_USAGE_DB_PATH="$2" ;;
    USAGE_DATA_DIR) _acc_file_USAGE_DATA_DIR="$2" ;;
    CPAMP_DATA_DIR) _acc_file_CPAMP_DATA_DIR="$2" ;;
    CPAMP_PUBLIC_ORIGIN) _acc_file_CPAMP_PUBLIC_ORIGIN="$2" ;;
    CPAMP_INGRESS_CONTROL_ADDR) _acc_file_CPAMP_INGRESS_CONTROL_ADDR="$2" ;;
    CPAMP_INGRESS_CONTROL_URL) _acc_file_CPAMP_INGRESS_CONTROL_URL="$2" ;;
    CPAMP_INGRESS_CONTROL_TOKEN) _acc_file_CPAMP_INGRESS_CONTROL_TOKEN="$2" ;;
  esac
  return 0
}

_normalize_ingress_control_url() {
  local raw="$1"
  local trimmed scheme rest lower_scheme

  trimmed="${raw#"${raw%%[![:space:]]*}"}"
  trimmed="${trimmed%"${trimmed##*[![:space:]]}"}"
  if [[ "${trimmed}" =~ ^([hH][tT][tT][pP][sS]?)://(.*)$ ]]; then
    scheme="${BASH_REMATCH[1]}"
    rest="${BASH_REMATCH[2]}"
    lower_scheme="$(printf '%s' "${scheme}" | tr '[:upper:]' '[:lower:]')"
    printf '%s://%s\n' "${lower_scheme}" "${rest}"
    return 0
  fi
  printf 'http://%s\n' "${trimmed}"
}

access_app() {
  if [ "$#" -eq 0 ]; then
    echo "Usage: $(basename "$0") access show [opts...]" >&2
    exit 1
  fi
  case "$1" in
    -h | --help)
      usage
      return 0
      ;;
    show)
      shift
      ;;
    *)
      echo "Unknown access subcommand: $1 (supported: show)" >&2
      exit 1
      ;;
  esac

  local target_home="${home_dir}"
  local service_name="${CPAMP_SERVICE_NAME:-cpamp.service}"
  local unit_dir="${CPAMP_SYSTEMD_DIR:-/etc/systemd/system}"
  local service_name_explicit=0
  local unit_dir_explicit=0
  local opt_val=""
  local passthrough_args=()

  while [ "$#" -gt 0 ]; do
    case "$1" in
      -h | --help)
        usage
        return 0
        ;;
      --home)
        [ "$#" -ge 2 ] || { echo "Missing value for --home" >&2; exit 1; }
        [ -n "$2" ] || { echo "Missing value for --home" >&2; exit 1; }
        target_home="$(resolve_path "$2")"
        shift 2
        ;;
      --home=*)
        opt_val="${1#--home=}"
        [ -n "${opt_val}" ] || { echo "Missing value for --home" >&2; exit 1; }
        target_home="$(resolve_path "${opt_val}")"
        shift
        ;;
      --service-name)
        [ "$#" -ge 2 ] || { echo "Missing value for --service-name" >&2; exit 1; }
        [ -n "$2" ] || { echo "Missing value for --service-name" >&2; exit 1; }
        service_name="$2"
        service_name_explicit=1
        shift 2
        ;;
      --service-name=*)
        opt_val="${1#--service-name=}"
        [ -n "${opt_val}" ] || { echo "Missing value for --service-name" >&2; exit 1; }
        service_name="${opt_val}"
        service_name_explicit=1
        shift
        ;;
      --unit-dir)
        [ "$#" -ge 2 ] || { echo "Missing value for --unit-dir" >&2; exit 1; }
        [ -n "$2" ] || { echo "Missing value for --unit-dir" >&2; exit 1; }
        unit_dir="$2"
        unit_dir_explicit=1
        shift 2
        ;;
      --unit-dir=*)
        opt_val="${1#--unit-dir=}"
        [ -n "${opt_val}" ] || { echo "Missing value for --unit-dir" >&2; exit 1; }
        unit_dir="${opt_val}"
        unit_dir_explicit=1
        shift
        ;;
      --)
        shift
        while [ "$#" -gt 0 ]; do
          passthrough_args+=("$1")
          shift
        done
        break
        ;;
      *)
        passthrough_args+=("$1")
        shift
        ;;
    esac
  done

  case "${service_name}" in
    *.service) ;;
    *) service_name="${service_name}.service" ;;
  esac
  require_install_service_name "${service_name}"
  while [ "${unit_dir}" != "/" ] && [ "${unit_dir%/}" != "${unit_dir}" ]; do
    unit_dir="${unit_dir%/}"
  done

  local cpamp_bin="${CPAMP_MANAGER_BIN:-${CPAMP_BIN:-${target_home}/bin/cpamp}}"
  if [ -z "${cpamp_bin}" ] || [ -L "${cpamp_bin}" ] || [ ! -f "${cpamp_bin}" ] || [ ! -x "${cpamp_bin}" ]; then
    echo "Missing executable cpamp binary: ${cpamp_bin}" >&2
    exit 1
  fi

  _acc_unit_USAGE_DB_PATH=""
  _acc_unit_CPAMP_HOME=""
  _acc_unit_USAGE_DATA_DIR=""
  _acc_unit_CPAMP_DATA_DIR=""
  _acc_unit_CPAMP_INGRESS_CONTROL_ADDR=""
  _acc_unit_CPAMP_INGRESS_CONTROL_URL=""
  _acc_file_USAGE_DB_PATH=""
  _acc_file_USAGE_DATA_DIR=""
  _acc_file_CPAMP_DATA_DIR=""
  _acc_file_CPAMP_PUBLIC_ORIGIN=""
  _acc_file_CPAMP_INGRESS_CONTROL_ADDR=""
  _acc_file_CPAMP_INGRESS_CONTROL_URL=""
  _acc_file_CPAMP_INGRESS_CONTROL_TOKEN=""

  local unit_path="${unit_dir}/${service_name}"
  if [ ! -L "${unit_path}" ] && [ -f "${unit_path}" ] && [ -r "${unit_path}" ]; then
    _read_unit_env_kv "${unit_path}" "_access_capture_unit_env"
  fi
  local unit_home_trimmed="" canon_unit_home="" canon_target_home=""
  if [ "${service_name_explicit}" -eq 0 ] && [ "${unit_dir_explicit}" -eq 0 ] && [ -n "${_acc_unit_CPAMP_HOME}" ]; then
    unit_home_trimmed="$(_trim_ws "${_acc_unit_CPAMP_HOME}")"
    if [ -n "${unit_home_trimmed}" ]; then
      canon_unit_home="$(resolve_path "${unit_home_trimmed}")"
      while [ "${canon_unit_home}" != "/" ] && [ "${canon_unit_home%/}" != "${canon_unit_home}" ]; do
        canon_unit_home="${canon_unit_home%/}"
      done
      canon_target_home="$(resolve_path "${target_home}")"
      while [ "${canon_target_home}" != "/" ] && [ "${canon_target_home%/}" != "${canon_target_home}" ]; do
        canon_target_home="${canon_target_home%/}"
      done
      if [ "${canon_unit_home}" != "${canon_target_home}" ]; then
        _acc_unit_CPAMP_HOME=""
        _acc_unit_USAGE_DB_PATH=""
        _acc_unit_USAGE_DATA_DIR=""
        _acc_unit_CPAMP_DATA_DIR=""
        _acc_unit_CPAMP_INGRESS_CONTROL_ADDR=""
        _acc_unit_CPAMP_INGRESS_CONTROL_URL=""
      fi
    fi
  fi

  local env_file="${target_home}/cpamp.env"
  if [ -L "${env_file}" ]; then
    echo "Refusing symlinked cpamp.env file: ${env_file}" >&2
    exit 1
  fi
  if [ -e "${env_file}" ]; then
    if [ ! -f "${env_file}" ]; then
      echo "Refusing non-regular cpamp.env path: ${env_file}" >&2
      exit 1
    fi
    if [ ! -r "${env_file}" ]; then
      echo "Permission denied reading ${env_file}; re-run with sudo so cpampctl access show can read instance settings." >&2
      exit 1
    fi
    _parse_env_file_kv "${env_file}" "_access_capture_file_env"
  fi

  local caller_data_dir="" env_data_dir="" unit_data_dir=""
  if [ -n "${USAGE_DATA_DIR:-}" ]; then
    caller_data_dir="${USAGE_DATA_DIR}"
  elif [ -n "${CPAMP_DATA_DIR:-}" ]; then
    caller_data_dir="${CPAMP_DATA_DIR}"
  fi
  if [ -n "${_acc_file_USAGE_DATA_DIR}" ]; then
    env_data_dir="${_acc_file_USAGE_DATA_DIR}"
  elif [ -n "${_acc_file_CPAMP_DATA_DIR}" ]; then
    env_data_dir="${_acc_file_CPAMP_DATA_DIR}"
  fi
  if [ -n "${_acc_unit_USAGE_DATA_DIR}" ]; then
    unit_data_dir="${_acc_unit_USAGE_DATA_DIR}"
  elif [ -n "${_acc_unit_CPAMP_DATA_DIR}" ]; then
    unit_data_dir="${_acc_unit_CPAMP_DATA_DIR}"
  fi

  local resolved_data_dir=""
  if [ -n "${caller_data_dir}" ]; then
    resolved_data_dir="${caller_data_dir}"
  elif [ -n "${env_data_dir}" ]; then
    resolved_data_dir="${env_data_dir}"
  elif [ -n "${unit_data_dir}" ]; then
    resolved_data_dir="${unit_data_dir}"
  else
    resolved_data_dir="${target_home%/}/data"
  fi

  local resolved_db_path=""
  if [ -n "${USAGE_DB_PATH:-}" ]; then
    resolved_db_path="${USAGE_DB_PATH}"
  elif [ -n "${caller_data_dir}" ]; then
    resolved_db_path="${caller_data_dir%/}/usage.sqlite"
  elif [ -n "${_acc_file_USAGE_DB_PATH}" ]; then
    resolved_db_path="${_acc_file_USAGE_DB_PATH}"
  elif [ -n "${env_data_dir}" ]; then
    resolved_db_path="${env_data_dir%/}/usage.sqlite"
  elif [ -n "${_acc_unit_USAGE_DB_PATH}" ]; then
    resolved_db_path="${_acc_unit_USAGE_DB_PATH}"
  elif [ -n "${unit_data_dir}" ]; then
    resolved_db_path="${unit_data_dir%/}/usage.sqlite"
  else
    resolved_db_path="${target_home%/}/data/usage.sqlite"
  fi

  local caller_control_url="" caller_control_addr=""
  local env_control_url="" env_control_addr=""
  local unit_control_url="" unit_control_addr=""
  caller_control_url="$(_trim_ws "${CPAMP_INGRESS_CONTROL_URL:-}")"
  caller_control_addr="$(_trim_ws "${CPAMP_INGRESS_CONTROL_ADDR:-}")"
  env_control_url="$(_trim_ws "${_acc_file_CPAMP_INGRESS_CONTROL_URL}")"
  env_control_addr="$(_trim_ws "${_acc_file_CPAMP_INGRESS_CONTROL_ADDR}")"
  unit_control_url="$(_trim_ws "${_acc_unit_CPAMP_INGRESS_CONTROL_URL}")"
  unit_control_addr="$(_trim_ws "${_acc_unit_CPAMP_INGRESS_CONTROL_ADDR}")"

  local resolved_public_origin="${CPAMP_PUBLIC_ORIGIN:-"${_acc_file_CPAMP_PUBLIC_ORIGIN}"}"
  local resolved_control_addr="${caller_control_addr:-"${env_control_addr:-"${unit_control_addr}"}"}"
  local control_target_configured=0
  local resolved_control_url=""
  if [ -n "${caller_control_url}" ]; then
    resolved_control_url="${caller_control_url}"
    control_target_configured=1
  elif [ -n "${caller_control_addr}" ]; then
    resolved_control_url="$(_normalize_ingress_control_url "${caller_control_addr}")"
    control_target_configured=1
  elif [ -n "${env_control_url}" ]; then
    resolved_control_url="${env_control_url}"
    control_target_configured=1
  elif [ -n "${env_control_addr}" ]; then
    resolved_control_url="$(_normalize_ingress_control_url "${env_control_addr}")"
    control_target_configured=1
  elif [ -n "${unit_control_url}" ]; then
    resolved_control_url="${unit_control_url}"
    control_target_configured=1
  elif [ -n "${unit_control_addr}" ]; then
    resolved_control_url="$(_normalize_ingress_control_url "${unit_control_addr}")"
    control_target_configured=1
  else
    resolved_control_url="http://127.0.0.1:18320"
  fi
  local resolved_control_token=""
  if [ "${control_target_configured}" -eq 1 ]; then
    resolved_control_token="${CPAMP_INGRESS_CONTROL_TOKEN:-"${_acc_file_CPAMP_INGRESS_CONTROL_TOKEN}"}"
  elif [ -n "${_acc_file_CPAMP_INGRESS_CONTROL_TOKEN}" ]; then
    resolved_control_token="${_acc_file_CPAMP_INGRESS_CONTROL_TOKEN}"
  fi

  export CPAMP_HOME="${target_home}"
  export USAGE_DATA_DIR="${resolved_data_dir}"
  export USAGE_DB_PATH="${resolved_db_path}"
  export CPAMP_INGRESS_CONTROL_URL="${resolved_control_url}"
  if [ -n "${resolved_control_addr}" ]; then
    export CPAMP_INGRESS_CONTROL_ADDR="${resolved_control_addr}"
  else
    unset CPAMP_INGRESS_CONTROL_ADDR
  fi
  if [ -n "${resolved_public_origin}" ]; then
    export CPAMP_PUBLIC_ORIGIN="${resolved_public_origin}"
  fi
  if [ -n "${resolved_control_token}" ]; then
    export CPAMP_INGRESS_CONTROL_TOKEN="${resolved_control_token}"
  else
    unset CPAMP_INGRESS_CONTROL_TOKEN
  fi

  exec "${cpamp_bin}" access show ${passthrough_args[@]+"${passthrough_args[@]}"}
}

_stop_env_drain_raw=""
_capture_stop_env_drain() {
  if [ "$1" = "CPAMP_DRAIN_TIMEOUT" ]; then
    _stop_env_drain_raw="$2"
  fi
}

resolve_active_instance_drain_sec() {
  local raw_val="" trimmed_val="" int_part="" drain_line=""

  if [ ! -L "${run_dir}/launcher.drain" ] && [ -f "${run_dir}/launcher.drain" ]; then
    raw_val="$(sed -n '1p' "${run_dir}/launcher.drain" 2>/dev/null | tr -d '\r' || true)"
    trimmed_val="${raw_val#"${raw_val%%[![:space:]]*}"}"
    trimmed_val="${trimmed_val%"${trimmed_val##*[![:space:]]}"}"
    if [[ "${trimmed_val}" =~ ^[0123456789]+$ ]]; then
      int_part="${trimmed_val#"${trimmed_val%%[!0]*}"}"
      if [ -n "${int_part}" ] && [ "${#int_part}" -le 4 ] &&
        [ "$((10#${int_part}))" -ge 1 ] && [ "$((10#${int_part}))" -le 3600 ]; then
        printf '%s\n' "$((10#${int_part}))"
        return 0
      fi
    fi
  fi

  if [ ! -L "${run_dir}/launcher.ready" ] && [ -f "${run_dir}/launcher.ready" ]; then
    while IFS= read -r drain_line || [ -n "${drain_line}" ]; do
      drain_line="${drain_line%$'\r'}"
      case "${drain_line}" in
        drain_timeout_sec=*)
          raw_val="${drain_line#drain_timeout_sec=}"
          trimmed_val="${raw_val#"${raw_val%%[![:space:]]*}"}"
          trimmed_val="${trimmed_val%"${trimmed_val##*[![:space:]]}"}"
          if [[ "${trimmed_val}" =~ ^[0123456789]+$ ]]; then
            int_part="${trimmed_val#"${trimmed_val%%[!0]*}"}"
            if [ -n "${int_part}" ] && [ "${#int_part}" -le 4 ] &&
              [ "$((10#${int_part}))" -ge 1 ] && [ "$((10#${int_part}))" -le 3600 ]; then
              printf '%s\n' "$((10#${int_part}))"
              return 0
            fi
          fi
          ;;
      esac
    done <"${run_dir}/launcher.ready"
  fi

  if [ -n "${CPAMP_DRAIN_TIMEOUT:-}" ]; then
    resolve_drain_timeout_sec "${CPAMP_DRAIN_TIMEOUT}"
    return 0
  fi

  if [ ! -L "${home_dir}/cpamp.env" ] && [ -f "${home_dir}/cpamp.env" ]; then
    _stop_env_drain_raw=""
    _parse_env_file_kv "${home_dir}/cpamp.env" "_capture_stop_env_drain"
    if [ -n "${_stop_env_drain_raw}" ]; then
      resolve_drain_timeout_sec "${_stop_env_drain_raw}"
      return 0
    fi
  fi

  printf '90\n'
}
stop_app() {
  set_pid_record_state
  case "${record_state}" in
    missing)
      if is_v2_mode; then
        cleanup_v2_children
      fi
      echo "${app_name} is not running"
      return 0
      ;;
    stale | invalid)
      rm -f "${pid_file}"
      if is_v2_mode; then
        cleanup_v2_children
      fi
      echo "Removed stale PID file for ${app_name}"
      return 0
      ;;
    conflict)
      echo "Refusing to stop: ${pid_file} points to a running process that could not be strongly verified." >&2
      exit 1
      ;;
  esac

  local pid="${record_pid}"
  local drain_sec=90
  if is_v2_mode; then
    drain_sec="$(resolve_active_instance_drain_sec)"
  fi

  kill "${pid}"
  if is_v2_mode; then
    local stop_timeout min_stop_timeout raw_stop
    min_stop_timeout=$((drain_sec + 45))
    if [ -n "${CPAMP_STOP_TIMEOUT_SEC:-}" ]; then
      if [[ "${CPAMP_STOP_TIMEOUT_SEC}" =~ ^[0123456789]+$ ]] &&
        [ "${#CPAMP_STOP_TIMEOUT_SEC}" -le 5 ] &&
        [ "$((10#${CPAMP_STOP_TIMEOUT_SEC}))" -ge 1 ]; then
        raw_stop="$((10#${CPAMP_STOP_TIMEOUT_SEC}))"
        stop_timeout="${raw_stop}"
        if [ "${stop_timeout}" -lt "${min_stop_timeout}" ]; then
          echo "Clamping CPAMP_STOP_TIMEOUT_SEC (${raw_stop}s -> ${min_stop_timeout}s) to honor active ${drain_sec}s Ingress drain budget" >&2
          stop_timeout="${min_stop_timeout}"
        fi
      else
        echo "Invalid CPAMP_STOP_TIMEOUT_SEC (${CPAMP_STOP_TIMEOUT_SEC}); computing bounded default" >&2
        stop_timeout=$((drain_sec + 45))
      fi
    else
      stop_timeout=$((drain_sec + 45))
    fi
    local max_ticks=$((stop_timeout * 10))
    local tick=0
    while [ "${tick}" -lt "${max_ticks}" ]; do
      if ! recorded_instance_running &&
        ! child_pid_if_active "${run_dir}/ingress.pid" >/dev/null 2>&1 &&
        ! child_pid_if_active "${run_dir}/manager.pid" >/dev/null 2>&1 &&
        ! child_pid_if_active "${run_dir}/runtime-supervisor.pid" >/dev/null 2>&1; then
        reap_orphaned_cpa_processes
        rm -f "${pid_file}" "${run_dir}/launcher.ready" "${run_dir}/launcher.drain" \
          "${run_dir}/ingress.pid" "${run_dir}/manager.pid" "${run_dir}/runtime-supervisor.pid"
        echo "${app_name} stopped"
        return 0
      fi
      sleep 0.1
      tick=$((tick + 1))
    done
    cleanup_v2_children
    if ! recorded_instance_running; then
      rm -f "${pid_file}"
      echo "${app_name} stopped"
      return 0
    fi
    echo "${app_name} did not stop within ${stop_timeout} seconds. PID: ${pid}" >&2
    exit 1
  fi

  for _ in 1 2 3 4 5 6 7 8 9 10; do
    if ! recorded_instance_running; then
      rm -f "${pid_file}"
      echo "${app_name} stopped"
      return 0
    fi
    sleep 1
  done

  echo "${app_name} did not stop within 10 seconds. PID: ${pid}" >&2
  exit 1
}

status_app() {
  set_pid_record_state
  case "${record_state}" in
    active)
      echo "${app_name} is running with PID ${record_pid}"
      if is_v2_mode; then
        local degraded=0 c_name c_pid
        for c_name in runtime-supervisor manager ingress; do
          if c_pid="$(child_pid_if_active "${run_dir}/${c_name}.pid" 2>/dev/null)"; then
            echo "${c_name}: running (PID ${c_pid})"
          else
            echo "${c_name}: stopped"
            degraded=1
          fi
        done
        echo "PID file: ${pid_file}"
        echo "Log: ${log_file}"
        if [ "${degraded}" -ne 0 ] || [ ! -f "${run_dir}/launcher.ready" ] || [ -L "${run_dir}/launcher.ready" ]; then
          echo "${app_name} is degraded: one or more v2 child processes are not running" >&2
          return 1
        fi
        return 0
      fi
      echo "PID file: ${pid_file}"
      echo "Log: ${log_file}"
      return 0
      ;;
    missing)
      echo "${app_name} is not running"
      return 1
      ;;
    stale | invalid)
      echo "${app_name} is not running; stale PID file: ${pid_file}"
      return 1
      ;;
    conflict)
      echo "${app_name} status is unknown; ${pid_file} points to a running process that could not be strongly verified."
      return 1
      ;;
  esac
}

show_logs() {
  if [ "$#" -gt 1 ]; then
    echo "Usage: $(basename "$0") logs [lines|-f|--follow]" >&2
    exit 1
  fi

  local option="${1:-80}"
  if [ "${option}" != "-f" ] && [ "${option}" != "--follow" ] && ! [[ "${option}" =~ ^[1-9][0-9]*$ ]]; then
    echo "Invalid log line count: ${option}" >&2
    exit 1
  fi

  if [ ! -f "${log_file}" ]; then
    echo "Log file does not exist yet: ${log_file}" >&2
    exit 1
  fi

  if [ "${option}" = "-f" ] || [ "${option}" = "--follow" ]; then
    tail -n 80 -f "${log_file}"
    return 0
  fi

  tail -n "${option}" "${log_file}"
}

split_host_port() {
  local addr="$1"
  local host port

  if [[ "${addr}" =~ ^\[([^]]+)\]:([0-9]+)$ ]]; then
    host="[${BASH_REMATCH[1]}]"
    port="${BASH_REMATCH[2]}"
  elif [[ "${addr}" =~ ^([^:]*):([0-9]+)$ ]]; then
    host="${BASH_REMATCH[1]}"
    port="${BASH_REMATCH[2]}"
  else
    return 1
  fi
  # A port reaches $((...)) and printf '%04X' as a numeric operand; a
  # non-canonical string such as "08317" would be read as octal (or rejected by
  # the shell) instead of the decimal the operator meant, so only canonical
  # decimal spellings are accepted.
  case "${port}" in
    '' | 0*) return 1 ;;
  esac
  if [ "${#port}" -gt 5 ]; then
    return 1
  fi
  if [ "$((10#${port}))" -lt 1 ] || [ "$((10#${port}))" -gt 65535 ]; then
    return 1
  fi
  printf '%s\n%s\n' "${host}" "${port}"
}

read_persisted_cpa_address() {
  local source_run_dir="${1:-${run_dir}}"
  local persisted="${source_run_dir}/cpa.address"
  local candidate=""

  if [ -f "${persisted}" ] && [ ! -L "${persisted}" ]; then
    candidate="$(sed -n '1p' "${persisted}" 2>/dev/null | tr -d '[:space:]')"
    if [ -n "${candidate}" ] && split_host_port "${candidate}" >/dev/null 2>&1; then
      printf '%s\n' "${candidate}"
      return 0
    fi
  fi
  return 1
}

cpa_address_from_environment() {
  local candidate

  if [ -n "${CPAMP_RUNTIME_CPA_ADDR:-}" ]; then
    candidate="${CPAMP_RUNTIME_CPA_ADDR}"
  elif [ -n "${CPAMP_CPA_PORT:-}" ]; then
    candidate="127.0.0.1:${CPAMP_CPA_PORT}"
  elif [ -n "${CPAMP_GATEWAY_URL:-}" ]; then
    candidate="$(extract_host_port_from_url "${CPAMP_GATEWAY_URL}")"
  elif [ -n "${CPA_UPSTREAM_URL:-}" ]; then
    candidate="$(extract_host_port_from_url "${CPA_UPSTREAM_URL}")"
  else
    candidate="127.0.0.1:8317"
  fi
  printf '%s\n' "${candidate}"
}

# One resolver for the CPA loopback address so `ctl` and the launcher can never
# disagree. The launcher records the address it actually used in
# ${run_dir}/cpa.address; that record wins because a stop must target the running
# instance, not whatever this shell happens to export.
resolve_cpa_address() {
  read_persisted_cpa_address || cpa_address_from_environment
}

# `start` and `install` are acting on a specific instance, so they resolve in
# this order: explicit override, that instance's own recorded address, then the
# documented default. `start` passes this installation's run directory and
# `install` passes the target's, so installing instance B never inherits
# instance A's port and a restart can never drift back to the hardcoded 8317.
resolve_cpa_address_for_instance() {
  local instance_run_dir="$1"

  if [ -n "${CPAMP_RUNTIME_CPA_ADDR:-}" ] || [ -n "${CPAMP_CPA_PORT:-}" ] ||
    [ -n "${CPAMP_GATEWAY_URL:-}" ] || [ -n "${CPA_UPSTREAM_URL:-}" ]; then
    cpa_address_from_environment
    return 0
  fi
  read_persisted_cpa_address "${instance_run_dir}" || printf '%s\n' "127.0.0.1:8317"
}

extract_host_port_from_url() {
  local raw="$1"
  local stripped="${raw#http://}"
  stripped="${stripped#https://}"
  stripped="${stripped%%/*}"
  printf '%s\n' "${stripped}"
}

require_safe_unit_value() {
  local label="$1"
  local value="$2"

  # systemd expands `$` in ExecStart= and Environment= values, treats `"` as a
  # quote delimiter, interprets `%` as a specifier, and swallows `\` as an
  # escape character - a value carrying any of them would not be written
  # verbatim into the unit. Control characters are refused outright; printable
  # non-ASCII stays allowed so a UTF-8 install path still works.
  case "${value}" in
    '')
      echo "Refusing to write an empty ${label} into the systemd unit" >&2
      exit 1
      ;;
    *[[:space:]]* | *[[:cntrl:]]* | *'"'* | *'%'* | *'\'* | *'$'*)
      echo "Refusing to write ${label} into the systemd unit: ${value}" >&2
      exit 1
      ;;
  esac
}

require_safe_account_name() {
  local label="$1"
  local value="$2"

  if ! [[ "${value}" =~ ^[a-z_][a-z0-9_-]*$ ]]; then
    echo "Invalid ${label}: ${value} (must match [a-z_][a-z0-9_-]*)" >&2
    exit 1
  fi
}

require_absolute_install_path() {
  local label="$1"
  local value="$2"

  case "${value}" in
    /*) ;;
    *)
      echo "${label} must be an absolute path: ${value}" >&2
      exit 1
      ;;
  esac
  require_safe_unit_value "${label}" "${value}"
}

require_install_home() {
  local value="$1"

  require_absolute_install_path "install home" "${value}"
  case "${value}" in
    /home/* | /root | /root/* | /run/user/*)
      echo "Refusing to install under ${value}: ProtectHome masks /home, /root and /run/user" >&2
      exit 1
      ;;
  esac
}

require_install_service_name() {
  local name="$1"

  if ! [[ "${name}" =~ ^[A-Za-z0-9][A-Za-z0-9_.@-]*\.service$ ]]; then
    echo "Invalid systemd service name: ${name}" >&2
    exit 1
  fi
}

require_unit_address() {
  local label="$1"
  local addr="$2"
  local loopback_only="$3"
  local parsed host port

  parsed="$(split_host_port "${addr}")" || {
    echo "Invalid ${label} address: ${addr}" >&2
    exit 1
  }
  host="$(printf '%s\n' "${parsed}" | sed -n '1p')"
  port="$(printf '%s\n' "${parsed}" | sed -n '2p')"
  if [ "${loopback_only}" = "true" ]; then
    case "${host}" in
      127.0.0.1 | localhost | "[::1]") ;;
      *)
        echo "Refusing non-loopback internal address for ${label}: ${addr}" >&2
        exit 1
        ;;
    esac
  fi
  require_safe_unit_value "${label} address" "${addr}"
}

resolve_cpa_identity() {
  local cpa_user="${CPAMP_CPA_USER:-cpamp-cpa}"
  local uid="${CPAMP_RUNTIME_CPA_UID:-}"
  local gid="${CPAMP_RUNTIME_CPA_GID:-}"
  local target_home="$1"

  require_safe_account_name "CPAMP_CPA_USER" "${cpa_user}"

  # A half-configured identity used to be silently completed from the account
  # database, which could hand CPA a UID/GID pair the operator never chose.
  if { [ -n "${uid}" ] && [ -z "${gid}" ]; } || { [ -z "${uid}" ] && [ -n "${gid}" ]; }; then
    echo "CPAMP_RUNTIME_CPA_UID and CPAMP_RUNTIME_CPA_GID must be configured together" >&2
    exit 1
  fi

  if [ -z "${uid}" ] && id -u "${cpa_user}" >/dev/null 2>&1; then
    uid="$(id -u "${cpa_user}")"
    gid="$(id -g "${cpa_user}")"
  fi

  if [ -z "${uid}" ] && [ "$(id -u)" -eq 0 ] && command -v useradd >/dev/null 2>&1; then
    if ! id -u "${cpa_user}" >/dev/null 2>&1; then
      useradd --system --home-dir "${target_home}" --no-create-home \
        --shell /usr/sbin/nologin "${cpa_user}" >/dev/null 2>&1 || true
    fi
    if id -u "${cpa_user}" >/dev/null 2>&1; then
      uid="$(id -u "${cpa_user}")"
      gid="$(id -g "${cpa_user}")"
    fi
  fi

  if [ -z "${uid}" ] || [ -z "${gid}" ]; then
    uid="10001"
    gid="10001"
    if [ "$(id -u)" -eq 0 ]; then
      echo "Warning: could not create ${cpa_user}; using UID/GID ${uid}:${gid}" >&2
    fi
  fi

  case "${uid}" in
    '' | *[!0-9]*)
      echo "CPAMP_RUNTIME_CPA_UID must be a positive decimal integer" >&2
      exit 1
      ;;
  esac
  case "${gid}" in
    '' | *[!0-9]*)
      echo "CPAMP_RUNTIME_CPA_GID must be a positive decimal integer" >&2
      exit 1
      ;;
  esac
  if [ "${uid}" -eq 0 ] || [ "${gid}" -eq 0 ]; then
    echo "The CPA child identity must not be root (UID/GID must be non-zero)" >&2
    exit 1
  fi

  cpa_uid="${uid}"
  cpa_gid="${gid}"
  cpa_user_name="${cpa_user}"
}

# Docker's ownership layout, reproduced for the native install: private
# Supervisor state and the token stay root-owned, Supervisor directories are
# root:<cpa gid> 0710 so the CPA child can traverse but not read them, and the
# Gateway tree belongs to the CPA identity.
#
# NH1: runtime_root lives inside data_dir, and the dropped CPA child needs a
# traverse bit on every directory above its config, auth dir and executable.
# data_dir therefore becomes `root:<cpa gid>` 0710 (traverse only) while every
# Manager-owned entry inside it is forced back to `0:0` with `0600`/`0700`.
apply_install_ownership() {
  local target_data_dir="$1"
  local target_run_dir="$2"
  local target_log_dir="$3"
  local target_token_file="$4"
  local runtime_root="${target_data_dir}/runtime"
  local supervisor_dir="${runtime_root}/supervisor"
  local gateway_dir="${runtime_root}/gateway"
  local path manager_data_path

  # The Gateway tree belongs to the CPA identity, so refuse a planted link
  # before anything here (root or not) walks it.
  reject_symlinks_under "${gateway_dir}"

  if [ -z "${cpa_uid:-}" ] || [ "$(id -u)" -ne 0 ]; then
    return 0
  fi

  for path in \
    "${target_run_dir}" \
    "${target_log_dir}" \
    "${target_token_file}" \
    "${runtime_root}" \
    "${supervisor_dir}" \
    "${supervisor_dir}/active" \
    "${supervisor_dir}/active/cpa"; do
    [ -e "${path}" ] || continue
    if ! chown -h 0:0 "${path}"; then
      echo "Failed to keep ${path} owned by root" >&2
      exit 1
    fi
  done

  for manager_data_path in "${target_data_dir}"/*; do
    [ -e "${manager_data_path}" ] || continue
    [ "${manager_data_path}" = "${runtime_root}" ] && continue
    if [ -L "${manager_data_path}" ]; then
      echo "Refusing to continue: ${manager_data_path} is a symlink inside the Manager data directory" >&2
      exit 1
    fi
    if [ -d "${manager_data_path}" ]; then
      # Recursively drop every group/other bit so nothing Manager-owned inside
      # the (now group-traversable) data directory is reachable by cpamp-cpa.
      if ! chown -R -h 0:0 "${manager_data_path}" ||
        ! chmod 0700 "${manager_data_path}" ||
        ! chmod -R go-rwx "${manager_data_path}"; then
        echo "Failed to keep ${manager_data_path} root-only" >&2
        exit 1
      fi
    else
      if ! chown -h 0:0 "${manager_data_path}" || ! chmod 0600 "${manager_data_path}"; then
        echo "Failed to keep ${manager_data_path} root-only" >&2
        exit 1
      fi
    fi
  done

  for path in "${supervisor_dir}" "${supervisor_dir}/artifacts" "${supervisor_dir}/artifacts/cpa"; do
    [ -d "${path}" ] || continue
    if ! chown -h 0:"${cpa_gid}" "${path}" || ! chmod 0710 "${path}"; then
      echo "Failed to hand ${path} to root:${cpa_gid} with mode 0710" >&2
      exit 1
    fi
  done

  for path in "${target_run_dir}" "${target_log_dir}" "${supervisor_dir}/active" "${supervisor_dir}/active/cpa"; do
    [ -d "${path}" ] || continue
    chmod 0700 "${path}"
  done
  if [ -d "${runtime_root}" ]; then
    chmod 0711 "${runtime_root}"
  fi
  if [ -f "${target_token_file}" ]; then
    chmod 0600 "${target_token_file}"
  fi
  if ! chown -h 0:"${cpa_gid}" "${target_data_dir}" || ! chmod 0710 "${target_data_dir}"; then
    echo "Failed to make ${target_data_dir} traversable for group ${cpa_gid} (mode 0710)" >&2
    exit 1
  fi

  # Mutate the Gateway tree only while root owns it, then hand it to the child.
  reject_symlinks_under "${gateway_dir}"
  if [ -d "${gateway_dir}" ]; then
    if ! chown -h 0:0 "${gateway_dir}" || ! chmod 0700 "${gateway_dir}"; then
      echo "Failed to take temporary ownership of ${gateway_dir}" >&2
      exit 1
    fi
    for path in "${gateway_dir}" "${gateway_dir}/auth" "${gateway_dir}/logs" "${gateway_dir}/plugins"; do
      [ -d "${path}" ] || continue
      if [ -L "${path}" ] || ! chmod 0700 "${path}"; then
        echo "Failed to restrict ${path} to the CPA identity" >&2
        exit 1
      fi
    done
    for path in "${gateway_dir}"/*; do
      [ -f "${path}" ] && [ ! -L "${path}" ] || continue
      chmod 0600 "${path}"
    done
    if ! chown -R -h "${cpa_uid}:${cpa_gid}" "${gateway_dir}"; then
      echo "Failed to hand the Gateway directory ${gateway_dir} to ${cpa_uid}:${cpa_gid}" >&2
      exit 1
    fi
  fi
}

xml_escape() {
  local s="$1"
  s="${s//&/&amp;}"
  s="${s//</&lt;}"
  s="${s//>/&gt;}"
  s="${s//\"/&quot;}"
  s="${s//\'/&apos;}"
  printf '%s' "${s}"
}

install_darwin_launchagent() {
  local plist_dir="${CPAMP_LAUNCHAGENT_DIR:-${HOME}/Library/LaunchAgents}"
  local label="${CPAMP_LAUNCHAGENT_LABEL:-io.cpamp.native}"
  local skip_launchctl="${CPAMP_SKIP_LAUNCHCTL:-0}"
  local target_home="${home_dir}"

  while [ "$#" -gt 0 ]; do
    case "$1" in
      --plist-dir)
        [ "$#" -ge 2 ] || { echo "Missing value for --plist-dir" >&2; exit 1; }
        plist_dir="$2"
        shift 2
        ;;
      --label | --service-name)
        [ "$#" -ge 2 ] || { echo "Missing value for $1" >&2; exit 1; }
        label="${2%.plist}"
        shift 2
        ;;
      --home)
        [ "$#" -ge 2 ] || { echo "Missing value for --home" >&2; exit 1; }
        target_home="$(resolve_path "$2")"
        shift 2
        ;;
      --no-launchctl | --no-systemctl)
        skip_launchctl="1"
        shift
        ;;
      *)
        echo "Unknown macOS install option: $1" >&2
        exit 1
        ;;
    esac
  done

  local target_bin_dir="${CPAMP_BIN_DIR:-${target_home}/bin}"
  local target_launcher_bin="${CPAMP_LAUNCHER:-${target_bin_dir}/cpamp-launcher}"
  if [ ! -x "${target_launcher_bin}" ]; then
    if ! target_launcher_bin="$(home_dir="${target_home}" bin_dir="${target_bin_dir}" resolve_launcher_bin)"; then
      echo "Missing executable launcher: ${target_bin_dir}/cpamp-launcher" >&2
      exit 1
    fi
  fi

  mkdir -p "${target_home}/run" "${target_home}/logs" "${target_home}/data" "${plist_dir}"
  chmod 700 "${target_home}/run" "${target_home}/logs" "${target_home}/data"

  local plist_path="${plist_dir}/${label}.plist"
  local esc_label esc_launcher esc_home esc_log_dir
  esc_label="$(xml_escape "${label}")"
  esc_launcher="$(xml_escape "${target_launcher_bin}")"
  esc_home="$(xml_escape "${target_home}")"
  esc_log_dir="$(xml_escape "${target_home}/logs")"
  cat >"${plist_path}" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>${esc_label}</string>
  <key>ProgramArguments</key>
  <array>
    <string>${esc_launcher}</string>
    <string>--mode=native</string>
    <string>--home=${esc_home}</string>
  </array>
  <key>WorkingDirectory</key>
  <string>${esc_home}</string>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
  <key>StandardOutPath</key>
  <string>${esc_log_dir}/cpamp.log</string>
  <key>StandardErrorPath</key>
  <string>${esc_log_dir}/cpamp.err.log</string>
</dict>
</plist>
EOF
  chmod 644 "${plist_path}"

  if [ "${skip_launchctl}" != "1" ]; then
    launchctl unload "${plist_path}" >/dev/null 2>&1 || true
    launchctl load "${plist_path}"
  fi

  echo "Installed macOS LaunchAgent: ${plist_path}"
  echo "Home: ${target_home}"
  echo "Launcher: ${target_launcher_bin}"
}

_args_contain_linux_systemd_flag() {
  local arg
  for arg in "$@"; do
    case "${arg}" in
      --unit-dir | --state-dir | --rollback | --from-service | --v2-service | --public-origin | --bundle-dir | --user | --group)
        return 0
        ;;
    esac
  done
  return 1
}

_is_protected_nonboolean_enablement_state() {
  # Avoid `|` alternation here: bash 3.2 lexes it as `||` after a compound
  # command (e.g. inside an `if [[ ... ]]` block), mis-matching literals.
  case "${1:-}" in
    masked) return 0 ;;
    masked-runtime) return 0 ;;
    static) return 0 ;;
    enabled-runtime) return 0 ;;
    linked) return 0 ;;
    linked-runtime) return 0 ;;
    indirect) return 0 ;;
    generated) return 0 ;;
    transient) return 0 ;;
    alias) return 0 ;;
  esac
  return 1
}

_is_known_systemd_enablement_state() {
  case "${1:-}" in
    enabled) return 0 ;;
    enabled-runtime) return 0 ;;
    linked) return 0 ;;
    linked-runtime) return 0 ;;
    alias) return 0 ;;
    masked) return 0 ;;
    masked-runtime) return 0 ;;
    static) return 0 ;;
    indirect) return 0 ;;
    disabled) return 0 ;;
    generated) return 0 ;;
    transient) return 0 ;;
    not-found) return 0 ;;
    bad) return 0 ;;
  esac
  return 1
}

_is_standard_systemd_unit_dir() {
  case "${1:-}" in
    /etc/systemd/system) return 0 ;;
    /run/systemd/system) return 0 ;;
    /usr/local/lib/systemd/system) return 0 ;;
    /usr/lib/systemd/system) return 0 ;;
    /lib/systemd/system) return 0 ;;
  esac
  return 1
}

_contains_tsv_unsafe() {
  case "${1:-}" in
    *$'\t'* | *$'\r'* | *$'\n'*) return 0 ;;
  esac
  return 1
}

_file_meta_sig() {
  local p="$1"
  local sig=""
  if sig="$(stat -c '%a:%u:%g' "${p}" 2>/dev/null)" && [ -n "${sig}" ]; then
    printf '%s\n' "${sig}"
    return 0
  fi
  if sig="$(stat -f '%Lp:%u:%g' "${p}" 2>/dev/null)" && [ -n "${sig}" ]; then
    printf '%s\n' "${sig}"
    return 0
  fi
  return 1
}

_file_content_digest() {
  local p="$1"
  local raw="" d="" c1="" c2="" _rest=""
  if command -v sha256sum >/dev/null 2>&1; then
    raw="$(sha256sum "${p}" 2>/dev/null)" || return 1
    d="${raw%%[[:space:]]*}"
    [ -n "${d}" ] || return 1
    printf 'sha256:%s\n' "${d}"
    return 0
  elif command -v shasum >/dev/null 2>&1; then
    raw="$(shasum -a 256 "${p}" 2>/dev/null)" || return 1
    d="${raw%%[[:space:]]*}"
    [ -n "${d}" ] || return 1
    printf 'sha256:%s\n' "${d}"
    return 0
  else
    raw="$(cksum "${p}" 2>/dev/null)" || return 1
    read -r c1 c2 _rest <<<"${raw}" || return 1
    [ -n "${c1}" ] && [ -n "${c2}" ] || return 1
    printf 'cksum:%s:%s\n' "${c1}" "${c2}"
    return 0
  fi
}

_systemd_enablement_state=""
_systemd_enablement_query_failed=0
_systemd_enablement_rc=0
_systemd_enablement_raw_nonempty=0
_query_systemd_enablement_state() {
  local sbin="$1"
  local sname="$2"
  local out="" first_line="" rc=0
  local restore_errexit=0

  _systemd_enablement_state=""
  _systemd_enablement_query_failed=0
  _systemd_enablement_rc=0
  _systemd_enablement_raw_nonempty=0
  case "$-" in *e*) restore_errexit=1 ;; esac
  set +e
  out="$("${sbin}" is-enabled "${sname}" 2>/dev/null)"
  rc=$?
  [ "${restore_errexit}" -eq 1 ] && set -e
  _systemd_enablement_rc="${rc}"

  if [ -z "${out}" ]; then
    _systemd_enablement_query_failed=1
    return 0
  fi
  _systemd_enablement_raw_nonempty=1

  IFS= read -r first_line <<<"${out}" || true
  first_line="${first_line%$'\r'}"
  first_line="${first_line#"${first_line%%[![:space:]]*}"}"
  first_line="${first_line%"${first_line##*[![:space:]]}"}"
  if [ -z "${first_line}" ] || ! _is_known_systemd_enablement_state "${first_line}"; then
    _systemd_enablement_query_failed=1
    return 0
  fi
  _systemd_enablement_state="${first_line}"
  return 0
}

_query_systemd_enablement_state_in_scope() {
  _query_systemd_enablement_state "$1" "$2"
}

_eff_unit_path=""
_eff_unit_origin="none"
_eff_unit_kind="absent"
_eff_unit_is_persistent_mask=0
_eff_unit_is_runtime_mask=0
_eff_unit_shadowed_by_higher=0
_eff_unit_shadowed_by_path=""

_classify_effective_unit_candidate() {
  local cand="$1"
  local origin="$2"
  local link_target=""
  _eff_unit_path="${cand}"
  _eff_unit_origin="${origin}"
  if [ -L "${cand}" ]; then
    if ! link_target="$(readlink "${cand}" 2>/dev/null)"; then
      _eff_unit_kind="other"
      return 0
    fi
    if [ "${link_target}" = "/dev/null" ]; then
      _eff_unit_kind="masked_symlink"
      if [ "${origin}" = "runtime" ] || [ "${origin}" = "generator" ] || [ "${origin}" = "transient" ]; then
        _eff_unit_is_runtime_mask=1
      else
        _eff_unit_is_persistent_mask=1
      fi
    else
      _eff_unit_kind="symlink"
    fi
  elif [ ! -f "${cand}" ]; then
    _eff_unit_kind="other"
  elif [ ! -s "${cand}" ]; then
    _eff_unit_kind="masked_empty"
    if [ "${origin}" = "runtime" ] || [ "${origin}" = "generator" ] || [ "${origin}" = "transient" ]; then
      _eff_unit_is_runtime_mask=1
    else
      _eff_unit_is_persistent_mask=1
    fi
  else
    _eff_unit_kind="regular"
  fi
  return 0
}

_resolve_effective_systemd_unit() {
  local udir="$1"
  local sname="$2"
  _eff_unit_path=""
  _eff_unit_origin="none"
  _eff_unit_kind="absent"
  _eff_unit_is_persistent_mask=0
  _eff_unit_is_runtime_mask=0
  _eff_unit_shadowed_by_higher=0
  _eff_unit_shadowed_by_path=""

  if _is_standard_systemd_unit_dir "${udir}"; then
    local pair origin dir cand
    if [ "${udir}" = "/etc/systemd/system" ]; then
      for pair in \
        "transient:/run/systemd/transient" \
        "generator:/run/systemd/generator.early" \
        "persistent:/etc/systemd/system" \
        "runtime:/run/systemd/system" \
        "generator:/run/systemd/generator" \
        "vendor:/usr/local/lib/systemd/system" \
        "vendor:/usr/lib/systemd/system" \
        "vendor:/lib/systemd/system" \
        "generator:/run/systemd/generator.late"; do
        origin="${pair%%:*}"
        dir="${pair#*:}"
        cand="${dir}/${sname}"
        if [ -e "${cand}" ] || [ -L "${cand}" ]; then
          _classify_effective_unit_candidate "${cand}" "${origin}"
          return 0
        fi
      done
      return 0
    fi

    local udir_origin="vendor"
    for pair in \
      "transient:/run/systemd/transient" \
      "generator:/run/systemd/generator.early" \
      "persistent:/etc/systemd/system" \
      "runtime:/run/systemd/system" \
      "generator:/run/systemd/generator" \
      "vendor:/usr/local/lib/systemd/system" \
      "vendor:/usr/lib/systemd/system" \
      "vendor:/lib/systemd/system" \
      "generator:/run/systemd/generator.late"; do
      origin="${pair%%:*}"
      dir="${pair#*:}"
      if [ "${dir}" = "${udir}" ]; then
        udir_origin="${origin}"
        break
      fi
      cand="${dir}/${sname}"
      if [ -e "${cand}" ] || [ -L "${cand}" ]; then
        _eff_unit_shadowed_by_higher=1
        _eff_unit_shadowed_by_path="${cand}"
        return 0
      fi
    done
    cand="${udir}/${sname}"
    if [ -e "${cand}" ] || [ -L "${cand}" ]; then
      _classify_effective_unit_candidate "${cand}" "${udir_origin}"
    fi
    return 0
  fi

  local custom_cand="${udir}/${sname}"
  if [ -e "${custom_cand}" ] || [ -L "${custom_cand}" ]; then
    _classify_effective_unit_candidate "${custom_cand}" "persistent"
  fi
  return 0
}

_verify_systemctl_unit_dir_scope() {
  local sbin="$1"
  local sname="$2"
  local udir="$3"
  local upath="$4"
  if [ -z "${CPAMP_SYSTEMCTL_BIN:-}" ] && ! _is_standard_systemd_unit_dir "${udir}"; then
    echo "Refusing to drive host systemctl against non-systemd --unit-dir (${udir}); re-run with --no-systemctl or use a standard systemd unit directory." >&2
    return 1
  fi
  local raw_frag="" frag=""
  local restore_errexit=0
  case "$-" in *e*) restore_errexit=1 ;; esac
  set +e
  raw_frag="$("${sbin}" show -p FragmentPath --value "${sname}" 2>/dev/null)"
  [ "${restore_errexit}" -eq 1 ] && set -e
  if [ -n "${raw_frag}" ]; then
    IFS= read -r frag <<<"${raw_frag}" || true
    frag="${frag%$'\r'}"
    frag="${frag#"${frag%%[![:space:]]*}"}"
    frag="${frag%"${frag##*[![:space:]]}"}"
  fi
  case "${frag}" in
    /*)
      if [ "${frag}" != "${upath}" ] && [ "${_eff_unit_path:-}" != "${frag}" ]; then
        echo "Refusing systemd operation: systemctl FragmentPath (${frag}) does not match target unit directory (${upath}); pass --no-systemctl or matching --unit-dir." >&2
        return 1
      fi
      ;;
  esac
  return 0
}

_extracted_has_install=0
_extracted_install_lines=""
_extracted_has_also=0
_extract_unit_install_section() {
  local unit_file="$1"
  local in_install=0 raw_line tab_scrubbed trimmed_line also_rhs
  _extracted_has_install=0
  _extracted_install_lines=""
  _extracted_has_also=0
  [ -f "${unit_file}" ] && [ ! -L "${unit_file}" ] || return 1
  while IFS= read -r raw_line || [ -n "${raw_line}" ]; do
    raw_line="${raw_line%$'\r'}"
    tab_scrubbed="${raw_line//$'\t'/ }"
    case "${tab_scrubbed}" in
      *[[:cntrl:]]*)
        echo "Refusing systemd unit with control character in ${unit_file}" >&2
        return 1
        ;;
    esac
    trimmed_line="${raw_line#"${raw_line%%[![:space:]]*}"}"
    trimmed_line="${trimmed_line%"${trimmed_line##*[![:space:]]}"}"
    case "${trimmed_line}" in
      '' | '#'* | ';'*) continue ;;
      '[Install]')
        in_install=1
        _extracted_has_install=1
        continue
        ;;
      '['*']')
        in_install=0
        continue
        ;;
    esac
    [ "${in_install}" -eq 1 ] || continue
    if [[ "${trimmed_line}" == *'\' ]]; then
      echo "Refusing systemd unit with unsupported multiline line continuation in [Install] of ${unit_file}: ${trimmed_line}" >&2
      return 1
    fi
    if [[ "${trimmed_line}" =~ ^Also[[:space:]]*=(.*)$ ]]; then
      also_rhs="${BASH_REMATCH[1]}"
      also_rhs="${also_rhs#"${also_rhs%%[![:space:]]*}"}"
      also_rhs="${also_rhs%"${also_rhs##*[![:space:]]}"}"
      if [ -n "${also_rhs}" ]; then
        _extracted_has_also=1
      fi
    fi
    _extracted_install_lines="${_extracted_install_lines}${trimmed_line}
"
  done <"${unit_file}"
  return 0
}

_install_also_found=0
_scan_unit_install_also() {
  local unit_file="$1"
  local saved_has_install="${_extracted_has_install}"
  local saved_install_lines="${_extracted_install_lines}"
  local saved_has_also="${_extracted_has_also}"
  _install_also_found=0
  if ! _extract_unit_install_section "${unit_file}"; then
    _extracted_has_install="${saved_has_install}"
    _extracted_install_lines="${saved_install_lines}"
    _extracted_has_also="${saved_has_also}"
    return 1
  fi
  _install_also_found="${_extracted_has_also}"
  _extracted_has_install="${saved_has_install}"
  _extracted_install_lines="${saved_install_lines}"
  _extracted_has_also="${saved_has_also}"
  return 0
}

_dropin_dirs_list=()
_applicable_systemd_dropin_dirs() {
  local udir="$1"
  local sname="$2"
  local upath="${udir}/${sname}"
  _dropin_dirs_list=()
  if _is_standard_systemd_unit_dir "${udir}"; then
    _dropin_dirs_list+=("/etc/systemd/system/${sname}.d")
    _dropin_dirs_list+=("/run/systemd/system/${sname}.d")
    if [ "${udir}" != "/etc/systemd/system" ] && [ "${udir}" != "/run/systemd/system" ]; then
      _dropin_dirs_list+=("${upath}.d")
    fi
  else
    _dropin_dirs_list+=("${upath}.d")
  fi
}

_write_service_policy_meta() {
  local meta_file="$1"
  local p_enablement="$2"
  local p_was_systemd_active="$3"
  local p_was_ctl_active="$4"
  local p_had_existing_unit="$5"
  local p_unit_is_masked_symlink="$6"
  local p_unit_is_masked_empty="$7"
  local p_unit_is_runtime_masked_symlink="$8"
  local p_effective_unit_file="$9"
  local p_effective_unit_origin="${10}"
  local p_had_existing_dropin_dir="${11}"
  local p_unit_meta_sig="${12}"
  local p_unit_has_also="${13}"
  local p_unit_is_runtime_masked="${14:-0}"
  local p_unit_is_runtime_masked_kind="${15:-none}"
  local p_effective_runtime_mask_path="${16:-}"
  local tmp_file="${meta_file}.tmp.$$"
  if [ -L "${tmp_file}" ]; then
    return 1
  fi
  if ! printf '%s\n' \
    "enablement_state=${p_enablement}" \
    "was_systemd_active=${p_was_systemd_active}" \
    "was_ctl_active=${p_was_ctl_active}" \
    "had_existing_unit=${p_had_existing_unit}" \
    "unit_is_masked_symlink=${p_unit_is_masked_symlink}" \
    "unit_is_masked_empty=${p_unit_is_masked_empty}" \
    "unit_is_runtime_masked=${p_unit_is_runtime_masked}" \
    "unit_is_runtime_masked_symlink=${p_unit_is_runtime_masked_symlink}" \
    "unit_is_runtime_masked_kind=${p_unit_is_runtime_masked_kind}" \
    "effective_runtime_mask_path=${p_effective_runtime_mask_path}" \
    "effective_unit_file=${p_effective_unit_file}" \
    "effective_unit_origin=${p_effective_unit_origin}" \
    "had_existing_dropin_dir=${p_had_existing_dropin_dir}" \
    "unit_meta_sig=${p_unit_meta_sig}" \
    "unit_has_also=${p_unit_has_also}" >"${tmp_file}"; then
    rm -f "${tmp_file}" 2>/dev/null || true
    return 1
  fi
  if ! chmod 0600 "${tmp_file}"; then
    rm -f "${tmp_file}" 2>/dev/null || true
    return 1
  fi
  if ! mv -f "${tmp_file}" "${meta_file}"; then
    rm -f "${tmp_file}" 2>/dev/null || true
    return 1
  fi
  return 0
}

_alias_target_matches_service() {
  local alias_path="$1"
  local target="$2"
  local sname="$3"
  local upath="$4"
  local bdir="$5"
  if [ "${target}" = "${sname}" ] ||
    [ "${target}" = "./${sname}" ] ||
    [ "${target}" = "${upath}" ] ||
    [ "${target}" = "${bdir}/${sname}" ] ||
    [ "${target}" = "/etc/systemd/system/${sname}" ] ||
    [ "${target}" = "/run/systemd/system/${sname}" ] ||
    [ "${target}" = "/usr/local/lib/systemd/system/${sname}" ] ||
    [ "${target}" = "/usr/lib/systemd/system/${sname}" ] ||
    [ "${target}" = "/lib/systemd/system/${sname}" ]; then
    return 0
  fi
  local target_base=""
  target_base="$(basename -- "${target}")"
  if [ "${target_base}" != "${sname}" ]; then
    return 1
  fi
  local alias_dir="" target_dir="" resolved_target_dir="" resolved_upath_dir="" resolved_bdir=""
  alias_dir="$(dirname -- "${alias_path}")"
  target_dir="$(dirname -- "${target}")"
  case "${target}" in
    /*) resolved_target_dir="$(resolve_path "${target_dir}")" ;;
    *) resolved_target_dir="$(resolve_path "${alias_dir}/${target_dir}")" ;;
  esac
  resolved_upath_dir="$(resolve_path "$(dirname -- "${upath}")")"
  resolved_bdir="$(resolve_path "${bdir}")"
  if [ "${resolved_target_dir}" = "${resolved_upath_dir}" ] || [ "${resolved_target_dir}" = "${resolved_bdir}" ]; then
    return 0
  fi
  return 1
}

_collect_systemd_enablement_links() {
  local udir="$1"
  local sname="$2"
  local out_file="$3"
  local upath="${udir}/${sname}"
  local tmp_file="${out_file}.tmp.$$"
  local restore_noglob=0
  case "$-" in *f*) restore_noglob=1 ;; esac
  set +f
  if [ -L "${tmp_file}" ] || ! : >"${tmp_file}"; then
    [ "${restore_noglob}" -eq 1 ] && set -f
    rm -f "${tmp_file}" 2>/dev/null || true
    return 1
  fi
  local base_dirs=()
  if _is_standard_systemd_unit_dir "${udir}"; then
    base_dirs+=("/etc/systemd/system" "/run/systemd/system")
    if [ "${udir}" != "/etc/systemd/system" ] && [ "${udir}" != "/run/systemd/system" ]; then
      base_dirs+=("${udir}")
    fi
  else
    base_dirs+=("${udir}")
  fi
  local bdir dep_dir cand alias_cand target
  for bdir in "${base_dirs[@]}"; do
    [ -d "${bdir}" ] || continue
    for dep_dir in "${bdir}"/*.wants "${bdir}"/*.requires "${bdir}"/*.upholds; do
      [ ! -L "${dep_dir}" ] && [ -d "${dep_dir}" ] || continue
      cand="${dep_dir}/${sname}"
      if [ -L "${cand}" ]; then
        if ! target="$(readlink "${cand}")"; then
          [ "${restore_noglob}" -eq 1 ] && set -f
          rm -f "${tmp_file}" 2>/dev/null || true
          return 1
        fi
        if _contains_tsv_unsafe "${cand}" || _contains_tsv_unsafe "${target}"; then
          echo "Refusing unsafe enablement symlink containing TAB/CR/LF: ${cand}" >&2
          [ "${restore_noglob}" -eq 1 ] && set -f
          rm -f "${tmp_file}" 2>/dev/null || true
          return 1
        fi
        if ! printf '%s\t%s\n' "${cand}" "${target}" >>"${tmp_file}"; then
          [ "${restore_noglob}" -eq 1 ] && set -f
          rm -f "${tmp_file}" 2>/dev/null || true
          return 1
        fi
      fi
    done
    for alias_cand in "${bdir}"/*.service; do
      [ -L "${alias_cand}" ] || continue
      if [ "${alias_cand}" = "${upath}" ] || [ "${alias_cand}" = "${bdir}/${sname}" ]; then
        continue
      fi
      if ! target="$(readlink "${alias_cand}")"; then
        [ "${restore_noglob}" -eq 1 ] && set -f
        rm -f "${tmp_file}" 2>/dev/null || true
        return 1
      fi
      if _alias_target_matches_service "${alias_cand}" "${target}" "${sname}" "${upath}" "${bdir}"; then
        if _contains_tsv_unsafe "${alias_cand}" || _contains_tsv_unsafe "${target}"; then
          echo "Refusing unsafe alias symlink containing TAB/CR/LF: ${alias_cand}" >&2
          [ "${restore_noglob}" -eq 1 ] && set -f
          rm -f "${tmp_file}" 2>/dev/null || true
          return 1
        fi
        if ! printf '%s\t%s\n' "${alias_cand}" "${target}" >>"${tmp_file}"; then
          [ "${restore_noglob}" -eq 1 ] && set -f
          rm -f "${tmp_file}" 2>/dev/null || true
          return 1
        fi
      fi
    done
  done
  [ "${restore_noglob}" -eq 1 ] && set -f
  if ! LC_ALL=C sort "${tmp_file}" >"${out_file}"; then
    rm -f "${tmp_file}" "${out_file}" 2>/dev/null || true
    return 1
  fi
  if ! chmod 0600 "${out_file}"; then
    rm -f "${tmp_file}" "${out_file}" 2>/dev/null || true
    return 1
  fi
  rm -f "${tmp_file}" 2>/dev/null || true
  return 0
}

_snapshot_effective_dropins_manifest() {
  local udir="$1"
  local sname="$2"
  local out_manifest="$3"
  local tmp_file="${out_manifest}.tmp.$$"
  local restore_noglob=0
  case "$-" in *f*) restore_noglob=1 ;; esac
  set +f
  if [ -L "${tmp_file}" ] || ! : >"${tmp_file}"; then
    [ "${restore_noglob}" -eq 1 ] && set -f
    rm -f "${tmp_file}" 2>/dev/null || true
    return 1
  fi
  _applicable_systemd_dropin_dirs "${udir}" "${sname}"
  local d_dir link_target d_sig f f_sig f_dig
  for d_dir in "${_dropin_dirs_list[@]}"; do
    if _contains_tsv_unsafe "${d_dir}"; then
      echo "Refusing unsafe drop-in directory path containing TAB/CR/LF: ${d_dir}" >&2
      [ "${restore_noglob}" -eq 1 ] && set -f
      rm -f "${tmp_file}" 2>/dev/null || true
      return 1
    fi
    if [ -L "${d_dir}" ]; then
      if ! link_target="$(readlink "${d_dir}")"; then
        [ "${restore_noglob}" -eq 1 ] && set -f
        rm -f "${tmp_file}" 2>/dev/null || true
        return 1
      fi
      if _contains_tsv_unsafe "${link_target}"; then
        [ "${restore_noglob}" -eq 1 ] && set -f
        rm -f "${tmp_file}" 2>/dev/null || true
        return 1
      fi
      if ! printf 'DIR\t%s\tSYMLINK:%s\n' "${d_dir}" "${link_target}" >>"${tmp_file}"; then
        [ "${restore_noglob}" -eq 1 ] && set -f
        rm -f "${tmp_file}" 2>/dev/null || true
        return 1
      fi
    elif [ ! -e "${d_dir}" ]; then
      if ! printf 'DIR\t%s\tABSENT\n' "${d_dir}" >>"${tmp_file}"; then
        [ "${restore_noglob}" -eq 1 ] && set -f
        rm -f "${tmp_file}" 2>/dev/null || true
        return 1
      fi
    elif [ ! -d "${d_dir}" ]; then
      if ! printf 'DIR\t%s\tNONDIR\n' "${d_dir}" >>"${tmp_file}"; then
        [ "${restore_noglob}" -eq 1 ] && set -f
        rm -f "${tmp_file}" 2>/dev/null || true
        return 1
      fi
    else
      if ! d_sig="$(_file_meta_sig "${d_dir}")"; then
        [ "${restore_noglob}" -eq 1 ] && set -f
        rm -f "${tmp_file}" 2>/dev/null || true
        return 1
      fi
      if ! printf 'DIR\t%s\tPRESENT:%s\n' "${d_dir}" "${d_sig}" >>"${tmp_file}"; then
        [ "${restore_noglob}" -eq 1 ] && set -f
        rm -f "${tmp_file}" 2>/dev/null || true
        return 1
      fi
      for f in "${d_dir}"/*.conf; do
        [ -e "${f}" ] || [ -L "${f}" ] || continue
        if _contains_tsv_unsafe "${f}"; then
          echo "Refusing unsafe drop-in file path containing TAB/CR/LF: ${f}" >&2
          [ "${restore_noglob}" -eq 1 ] && set -f
          rm -f "${tmp_file}" 2>/dev/null || true
          return 1
        fi
        if [ -L "${f}" ]; then
          if ! link_target="$(readlink "${f}")"; then
            [ "${restore_noglob}" -eq 1 ] && set -f
            rm -f "${tmp_file}" 2>/dev/null || true
            return 1
          fi
          if _contains_tsv_unsafe "${link_target}"; then
            [ "${restore_noglob}" -eq 1 ] && set -f
            rm -f "${tmp_file}" 2>/dev/null || true
            return 1
          fi
          if ! printf 'FILE\t%s\tSYMLINK:%s\n' "${f}" "${link_target}" >>"${tmp_file}"; then
            [ "${restore_noglob}" -eq 1 ] && set -f
            rm -f "${tmp_file}" 2>/dev/null || true
            return 1
          fi
        elif [ -f "${f}" ]; then
          if ! f_sig="$(_file_meta_sig "${f}")"; then
            [ "${restore_noglob}" -eq 1 ] && set -f
            rm -f "${tmp_file}" 2>/dev/null || true
            return 1
          fi
          if ! f_dig="$(_file_content_digest "${f}")"; then
            [ "${restore_noglob}" -eq 1 ] && set -f
            rm -f "${tmp_file}" 2>/dev/null || true
            return 1
          fi
          if ! printf 'FILE\t%s\tREGULAR:%s:%s\n' "${f}" "${f_sig}" "${f_dig}" >>"${tmp_file}"; then
            [ "${restore_noglob}" -eq 1 ] && set -f
            rm -f "${tmp_file}" 2>/dev/null || true
            return 1
          fi
        else
          if ! printf 'FILE\t%s\tNONREGULAR\n' "${f}" >>"${tmp_file}"; then
            [ "${restore_noglob}" -eq 1 ] && set -f
            rm -f "${tmp_file}" 2>/dev/null || true
            return 1
          fi
        fi
      done
    fi
  done
  [ "${restore_noglob}" -eq 1 ] && set -f
  if ! LC_ALL=C sort "${tmp_file}" >"${out_manifest}"; then
    rm -f "${tmp_file}" "${out_manifest}" 2>/dev/null || true
    return 1
  fi
  if ! chmod 0600 "${out_manifest}"; then
    rm -f "${tmp_file}" "${out_manifest}" 2>/dev/null || true
    return 1
  fi
  rm -f "${tmp_file}" 2>/dev/null || true
  return 0
}

install_service() {
  if [ "$(uname -s)" = "Darwin" ] && [ -z "${CPAMP_SYSTEMCTL_BIN:-}" ] && [ "${CPAMP_TEST_LINUX_SYSTEMD:-0}" != "1" ] && ! _args_contain_linux_systemd_flag "$@"; then
    install_darwin_launchagent "$@"
    return 0
  fi
  local unit_dir="${CPAMP_SYSTEMD_DIR:-/etc/systemd/system}"
  local service_name="${CPAMP_SERVICE_NAME:-cpamp.service}"
  local skip_systemctl="${CPAMP_SKIP_SYSTEMCTL:-0}"
  local target_home="${home_dir}"
  local refresh_only="0"
  local start_after_install="0"
  local omit_install_section="0"
  local opt_http_addr=""
  local opt_http_addr_set=0

  while [ "$#" -gt 0 ]; do
    case "$1" in
      --unit-dir)
        [ "$#" -ge 2 ] || { echo "Missing value for --unit-dir" >&2; exit 1; }
        unit_dir="$2"
        shift 2
        ;;
      --service-name)
        [ "$#" -ge 2 ] || { echo "Missing value for --service-name" >&2; exit 1; }
        service_name="$2"
        shift 2
        ;;
      --home)
        [ "$#" -ge 2 ] || { echo "Missing value for --home" >&2; exit 1; }
        target_home="$(resolve_path "$2")"
        shift 2
        ;;
      --http-addr)
        [ "$#" -ge 2 ] || { echo "Missing value for --http-addr" >&2; exit 1; }
        opt_http_addr="$2"
        opt_http_addr_set=1
        shift 2
        ;;
      --user | --group)
        echo "install ${1} is not supported: the launcher must run as root so the Runtime Supervisor can drop CPA to its dedicated identity" >&2
        exit 1
        ;;
      --no-systemctl)
        skip_systemctl="1"
        shift
        ;;
      --refresh)
        refresh_only="1"
        shift
        ;;
      --start)
        start_after_install="1"
        shift
        ;;
      --omit-install-section)
        omit_install_section="1"
        shift
        ;;
      *)
        echo "Unknown install option: $1" >&2
        exit 1
        ;;
    esac
  done

  if [ "${start_after_install}" = "1" ] && [ "${skip_systemctl}" = "1" ]; then
    echo "install --start cannot be combined with --no-systemctl" >&2
    exit 1
  fi
  if [ "${omit_install_section}" = "1" ] && [ "${refresh_only}" != "1" ]; then
    echo "install --omit-install-section is only supported with --refresh" >&2
    exit 1
  fi
  if [ "${opt_http_addr_set}" -eq 1 ]; then
    require_unit_address "public ingress" "${opt_http_addr}" "false"
  fi
  case "${service_name}" in
    *.service) ;;
    *) service_name="${service_name}.service" ;;
  esac
  require_install_service_name "${service_name}"
  require_absolute_install_path "unit directory" "${unit_dir}"
  while [ "${unit_dir}" != "/" ] && [ "${unit_dir%/}" != "${unit_dir}" ]; do
    unit_dir="${unit_dir%/}"
  done
  require_install_home "${target_home}"
  ensure_no_active_upgrade_lock "${target_home}" "install"

  local systemctl_bin="${CPAMP_SYSTEMCTL_BIN:-}"
  if [ -z "${systemctl_bin}" ] && command -v systemctl >/dev/null 2>&1 && [ "$(id -u)" -eq 0 ]; then
    systemctl_bin="systemctl"
  fi
  if [ "${start_after_install}" = "1" ] && [ -z "${systemctl_bin}" ]; then
    echo "install --start requires systemctl (run as root on a systemd host or set CPAMP_SYSTEMCTL_BIN)" >&2
    exit 1
  fi

  local unit_path="${unit_dir}/${service_name}"
  local pre_install_enablement=""
  local install_section_lines=""
  _resolve_effective_systemd_unit "${unit_dir}" "${service_name}"
  if [ "${_eff_unit_shadowed_by_higher}" -eq 1 ]; then
    echo "Refusing install: ${unit_path} is shadowed by ${_eff_unit_shadowed_by_path}" >&2
    exit 1
  fi
  case "${_eff_unit_kind}" in
    masked_symlink)
      if [ "${_eff_unit_is_runtime_mask}" -eq 1 ]; then
        echo "Refusing to overwrite masked systemd unit (runtime-masked at ${_eff_unit_path} -> /dev/null); unmask ${service_name} first." >&2
      else
        echo "Refusing to overwrite masked systemd unit (${_eff_unit_path} -> /dev/null); unmask ${service_name} first." >&2
      fi
      exit 1
      ;;
    masked_empty)
      echo "Refusing to overwrite masked systemd unit (0-byte ${_eff_unit_path}); unmask ${service_name} first." >&2
      exit 1
      ;;
    symlink)
      echo "Refusing symlinked systemd unit path: ${_eff_unit_path}" >&2
      exit 1
      ;;
    other)
      echo "Refusing non-regular systemd unit path: ${_eff_unit_path}" >&2
      exit 1
      ;;
    regular)
      if [ "${_eff_unit_origin}" != "persistent" ]; then
        echo "Refusing install: effective systemd unit ${_eff_unit_path} has ${_eff_unit_origin} origin; refusing to shadow it with ${unit_path}" >&2
        exit 1
      fi
      ;;
  esac

  if [ "${skip_systemctl}" != "1" ] && [ -n "${systemctl_bin}" ]; then
    if [ -z "${CPAMP_SYSTEMCTL_BIN:-}" ] || [ "${_eff_unit_kind}" != "absent" ]; then
      if ! _verify_systemctl_unit_dir_scope "${systemctl_bin}" "${service_name}" "${unit_dir}" "${unit_path}"; then
        exit 1
      fi
    fi
  fi

  if [ "${skip_systemctl}" != "1" ] && [ -n "${systemctl_bin}" ] && [ "${_eff_unit_kind}" != "absent" ]; then
    _query_systemd_enablement_state_in_scope "${systemctl_bin}" "${service_name}"
    if [ "${_systemd_enablement_query_failed}" -eq 1 ]; then
      echo "Failed to query systemd enablement state for ${service_name}" >&2
      exit 1
    fi
    pre_install_enablement="${_systemd_enablement_state}"
    case "${pre_install_enablement}" in
      masked | masked-runtime | linked | linked-runtime | generated | transient | alias)
        echo "Refusing to overwrite ${pre_install_enablement} systemd unit ${service_name}; manage or unmask it explicitly first." >&2
        exit 1
        ;;
    esac
    if [ "${pre_install_enablement}" = "static" ]; then
      omit_install_section="1"
    fi
  fi

  if [ "${omit_install_section}" -ne 1 ]; then
    if [ -n "${CPAMP_PRESERVED_INSTALL_LINES:-}" ]; then
      local pi_line pi_scrubbed pi_trimmed
      while IFS= read -r pi_line || [ -n "${pi_line}" ]; do
        pi_line="${pi_line%$'\r'}"
        pi_scrubbed="${pi_line//$'\t'/ }"
        case "${pi_scrubbed}" in
          *[[:cntrl:]]*)
            echo "Refusing install: control character in CPAMP_PRESERVED_INSTALL_LINES" >&2
            exit 1
            ;;
        esac
        pi_trimmed="${pi_line#"${pi_line%%[![:space:]]*}"}"
        pi_trimmed="${pi_trimmed%"${pi_trimmed##*[![:space:]]}"}"
        [ -n "${pi_trimmed}" ] || continue
        if [[ "${pi_trimmed}" == *'\' ]]; then
          echo "Refusing install: unsupported line continuation in CPAMP_PRESERVED_INSTALL_LINES" >&2
          exit 1
        fi
        install_section_lines="${install_section_lines}${pi_trimmed}
"
      done <<<"${CPAMP_PRESERVED_INSTALL_LINES}"
    elif [ "${refresh_only}" = "1" ] && [ "${_eff_unit_kind}" = "regular" ] && [ -f "${unit_path}" ]; then
      if ! _extract_unit_install_section "${unit_path}"; then
        exit 1
      fi
      if [ "${_extracted_has_install}" -eq 0 ] || [ -z "${_extracted_install_lines}" ]; then
        omit_install_section="1"
      else
        install_section_lines="${_extracted_install_lines}"
      fi
    elif [ "${_eff_unit_kind}" = "regular" ] && [ -f "${unit_path}" ] &&
      { [ "${pre_install_enablement}" = "indirect" ] || [ "${pre_install_enablement}" = "enabled-runtime" ]; }; then
      if ! _extract_unit_install_section "${unit_path}"; then
        exit 1
      fi
      if [ "${_extracted_has_install}" -eq 0 ] || [ -z "${_extracted_install_lines}" ]; then
        omit_install_section="1"
      else
        install_section_lines="${_extracted_install_lines}"
      fi
    fi
  fi

  local target_bin_dir="${CPAMP_BIN_DIR:-"${target_home}/bin"}"
  local target_runtime_bin="${CPAMP_RUNTIME_SUPERVISOR_BIN:-"${target_bin_dir}/cpamp-runtime-supervisor"}"
  local target_manager_bin="${CPAMP_MANAGER_BIN:-"${CPAMP_BIN:-"${target_bin_dir}/cpamp"}"}"
  local target_ingress_bin="${CPAMP_INGRESS_BIN:-"${target_bin_dir}/cpamp-ingress"}"
  local target_cpa_bin="${CPAMP_CPA_EXECUTABLE:-"${target_bin_dir}/cli-proxy-api"}"
  local target_launcher_bin="${CPAMP_LAUNCHER:-"${target_bin_dir}/cpamp-native-launcher"}"

  if [ -n "${CPAMP_LAUNCHER:-}" ]; then
    if [ -L "${target_launcher_bin}" ] || [ ! -f "${target_launcher_bin}" ] || [ ! -x "${target_launcher_bin}" ]; then
      echo "Configured launcher is missing, symlinked, or not executable: ${target_launcher_bin}" >&2
      exit 1
    fi
  elif [ ! -x "${target_launcher_bin}" ]; then
    if ! target_launcher_bin="$(resolve_launcher_bin)"; then
      echo "Missing executable launcher: ${target_bin_dir}/cpamp-native-launcher" >&2
      exit 1
    fi
  fi

  local pair comp_name comp_bin
  for pair in \
    "runtime-supervisor:${target_runtime_bin}" \
    "manager:${target_manager_bin}" \
    "ingress:${target_ingress_bin}" \
    "cli-proxy-api:${target_cpa_bin}"; do
    comp_name="${pair%%:*}"
    comp_bin="${pair#*:}"
    if [ -L "${comp_bin}" ] || [ ! -f "${comp_bin}" ] || [ ! -x "${comp_bin}" ]; then
      echo "Missing or non-executable ${comp_name} binary for install: ${comp_bin}" >&2
      exit 1
    fi
  done

  local raw_drain="${CPAMP_DRAIN_TIMEOUT:-90s}"
  if [ -n "${CPAMP_DRAIN_TIMEOUT+x}" ] && [ -n "${CPAMP_DRAIN_TIMEOUT}" ]; then
    local drain_trimmed_check="${CPAMP_DRAIN_TIMEOUT#"${CPAMP_DRAIN_TIMEOUT%%[![:space:]]*}"}"
    if [ -z "${drain_trimmed_check}" ]; then
      echo "Invalid CPAMP_DRAIN_TIMEOUT: whitespace-only duration" >&2
      exit 1
    fi
  fi
  _parse_drain_timeout_core "${raw_drain}"
  if [ "${_parsed_drain_valid}" -ne 1 ]; then
    echo "Invalid CPAMP_DRAIN_TIMEOUT: ${raw_drain} (must be a positive duration between 1ns and 3600s)" >&2
    exit 1
  fi
  local validated_drain="${_parsed_drain_canonical}"
  local drain_sec="${_parsed_drain_sec}"
  require_safe_unit_value "drain timeout" "${validated_drain}"
  local unit_stop_sec=$((drain_sec + 60))
  if [ "${unit_stop_sec}" -lt 150 ]; then
    unit_stop_sec=150
  fi

  local target_data_dir="${USAGE_DATA_DIR:-"${CPAMP_DATA_DIR:-"${target_home}/data"}"}"
  local target_run_dir="${CPAMP_RUN_DIR:-"${target_home}/run"}"
  local target_log_dir="${CPAMP_LOG_DIR:-"${target_home}/logs"}"
  local target_token_file="${CPAMP_RUNTIME_TOKEN_FILE:-"${target_run_dir}/runtime-token"}"
  local target_db_path="${USAGE_DB_PATH:-"${target_data_dir}/usage.sqlite"}"
  local explicit_data_key_path="${CPAMP_DATA_KEY_PATH:-"${CPA_MANAGER_DATA_KEY_PATH:-}"}"
  local target_data_key_path="${explicit_data_key_path:-"${target_data_dir}/data.key"}"

  local target_manage_data="${manage_data_dir}"
  local target_manage_run="${manage_run_dir}"
  local target_manage_log="${manage_log_dir}"
  if [ "${target_data_dir}" = "${target_home}/data" ]; then target_manage_data="true"; fi
  if [ "${target_run_dir}" = "${target_home}/run" ]; then target_manage_run="true"; fi
  if [ "${target_log_dir}" = "${target_home}/logs" ]; then target_manage_log="true"; fi

  ensure_private_dir "${target_data_dir}" "${target_manage_data}"
  ensure_private_dir "${target_run_dir}" "${target_manage_run}"
  ensure_private_dir "${target_log_dir}" "${target_manage_log}"

  local runtime_root="${target_data_dir}/runtime"
  local supervisor_dir="${runtime_root}/supervisor"
  local gateway_dir="${runtime_root}/gateway"
  local priv_dir
  for priv_dir in \
    "${runtime_root}" \
    "${supervisor_dir}" \
    "${supervisor_dir}/artifacts" \
    "${supervisor_dir}/artifacts/cpa" \
    "${supervisor_dir}/active" \
    "${supervisor_dir}/active/cpa" \
    "${gateway_dir}" \
    "${gateway_dir}/auth" \
    "${gateway_dir}/logs" \
    "${gateway_dir}/plugins"; do
    ensure_private_dir "${priv_dir}" "true"
  done

  reject_unsafe_runtime_file "${target_token_file}"
  reject_unsafe_runtime_file_parent "${target_token_file}"
  if [ ! -f "${target_token_file}" ]; then
    local token_tmp="${target_token_file}.tmp.$$"
    prepare_private_file "${token_tmp}"
    dd if=/dev/urandom bs=32 count=1 2>/dev/null | od -An -tx1 | tr -d ' \n' >"${token_tmp}"
    chmod 0600 "${token_tmp}"
    mv -f "${token_tmp}" "${target_token_file}"
  fi
  chmod 0600 "${target_token_file}"

  cpa_uid=""
  cpa_gid=""
  cpa_user_name=""
  resolve_cpa_identity "${target_home}"
  apply_install_ownership "${target_data_dir}" "${target_run_dir}" "${target_log_dir}" "${target_token_file}"

  if [ -L "${unit_dir}" ]; then
    echo "Refusing symlinked unit directory: ${unit_dir}" >&2
    exit 1
  fi
  mkdir -p "${unit_dir}"

  local target_env_file="${target_home}/cpamp.env"
  local env_file_http_addr=""
  local public_http_addr=""
  if [ "${opt_http_addr_set}" -eq 1 ]; then
    if [ -L "${target_env_file}" ]; then
      echo "Refusing symlinked cpamp.env file: ${target_env_file}" >&2
      exit 1
    fi
    if [ -e "${target_env_file}" ] && [ ! -f "${target_env_file}" ]; then
      echo "Refusing non-regular cpamp.env path: ${target_env_file}" >&2
      exit 1
    fi
    if [ -e "${target_env_file}" ] && [ ! -r "${target_env_file}" ]; then
      echo "Permission denied reading ${target_env_file}; re-run with sudo or adjust permissions." >&2
      exit 1
    fi
    public_http_addr="${opt_http_addr}"
  else
    env_file_http_addr="$(_read_env_file_key "${target_env_file}" "HTTP_ADDR")" || exit 1
    if [ "${refresh_only}" = "1" ] && [ "${CPAMP_INTERNAL_UNIT_REFRESH:-0}" = "1" ] && [ -n "${env_file_http_addr}" ]; then
      public_http_addr="${env_file_http_addr}"
    elif [ -z "${HTTP_ADDR:-}" ] && [ -z "${CPAMP_INGRESS_ADDR:-}" ]; then
      if [ -n "${env_file_http_addr}" ]; then
        public_http_addr="${env_file_http_addr}"
      else
        public_http_addr="0.0.0.0:18317"
      fi
    else
      public_http_addr="${HTTP_ADDR:-"${CPAMP_INGRESS_ADDR:-0.0.0.0:18317}"}"
      if [ -n "${env_file_http_addr}" ] && [ "${public_http_addr}" != "${env_file_http_addr}" ]; then
        echo "Note: ${target_env_file} defines HTTP_ADDR=${env_file_http_addr}, which overrides unit Environment=\"HTTP_ADDR=${public_http_addr}\" at runtime; pass --http-addr ${public_http_addr} to update both." >&2
      fi
    fi
  fi
  local runtime_addr="${CPAMP_RUNTIME_ADDR:-127.0.0.1:18318}"
  local manager_addr="${CPAMP_MANAGER_ADDR:-127.0.0.1:18319}"
  local ingress_control_addr="${CPAMP_INGRESS_CONTROL_ADDR:-127.0.0.1:18320}"
  local cpa_addr
  cpa_addr="$(resolve_cpa_address_for_instance "${target_run_dir}")"

  require_unit_address "public ingress" "${public_http_addr}" "false"
  require_unit_address "runtime" "${runtime_addr}" "true"
  require_unit_address "manager" "${manager_addr}" "true"
  require_unit_address "ingress-control" "${ingress_control_addr}" "true"
  require_unit_address "cpa" "${cpa_addr}" "true"
  require_absolute_install_path "data directory" "${target_data_dir}"
  require_absolute_install_path "run directory" "${target_run_dir}"
  require_absolute_install_path "log directory" "${target_log_dir}"
  require_absolute_install_path "database path" "${target_db_path}"
  require_absolute_install_path "data key path" "${target_data_key_path}"
  require_absolute_install_path "runtime token path" "${target_token_file}"
  require_safe_unit_value "launcher path" "${target_launcher_bin}"
  require_safe_unit_value "CPA executable" "${target_cpa_bin}"

  local rw_paths="${target_data_dir} ${target_run_dir} ${target_log_dir}"
  local extra_file extra_dir
  for extra_file in "${target_db_path}" "${target_data_key_path}" "${target_token_file}"; do
    extra_dir="$(dirname "${extra_file}")"
    case "${extra_dir}" in
      "${target_data_dir}" | "${target_data_dir}"/* | \
      "${target_run_dir}" | "${target_run_dir}"/* | \
      "${target_log_dir}" | "${target_log_dir}"/*)
        continue
        ;;
    esac
    case " ${rw_paths} " in
      *" ${extra_dir} "*) continue ;;
    esac
    if [ -d "${extra_dir}" ]; then
      rw_paths="${rw_paths} ${extra_dir}"
    fi
  done
  if [ -n "${CPAMP_PRESERVED_RW_PATHS:-}" ]; then
    local preserved_rw_line preserved_rw preserved_rw_check rw_seen existing_rw
    local restore_noglob=0
    case "$-" in *f*) restore_noglob=1 ;; esac
    set -f
    while IFS= read -r preserved_rw_line || [ -n "${preserved_rw_line}" ]; do
      for preserved_rw in ${preserved_rw_line}; do
        [ -n "${preserved_rw}" ] || continue
        require_safe_unit_value "preserved ReadWritePaths entry" "${preserved_rw}"
        preserved_rw_check="${preserved_rw#-}"
        case "${preserved_rw_check}" in
          /*) ;;
          *)
            [ "${restore_noglob}" -eq 0 ] && set +f
            echo "Refusing non-absolute preserved ReadWritePaths entry: ${preserved_rw}" >&2
            exit 1
            ;;
        esac
        rw_seen=0
        for existing_rw in ${rw_paths}; do
          if [ "${existing_rw}" = "${preserved_rw}" ]; then
            rw_seen=1
            break
          fi
        done
        if [ "${rw_seen}" -eq 0 ]; then
          rw_paths="${rw_paths} ${preserved_rw}"
        fi
      done
    done <<<"${CPAMP_PRESERVED_RW_PATHS}"
    [ "${restore_noglob}" -eq 0 ] && set +f
  fi

  local env_file_lines=""
  if [ -n "${CPAMP_PRESERVED_ENV_FILES:-}" ]; then
    local ef_line ef_check
    while IFS= read -r ef_line || [ -n "${ef_line}" ]; do
      [ -n "${ef_line}" ] || continue
      ef_check="${ef_line#-}"
      require_absolute_install_path "preserved EnvironmentFile path" "${ef_check}"
      env_file_lines="${env_file_lines}EnvironmentFile=${ef_line}
"
    done <<<"${CPAMP_PRESERVED_ENV_FILES}"
  fi
  if [ -z "${env_file_lines}" ]; then
    env_file_lines="EnvironmentFile=-${target_home}/cpamp.env
"
  fi

  local cleaned_env_file_lines=""
  cleaned_env_file_lines="$(printf '%s' "${env_file_lines}" | sed '/^$/d')" || {
    echo "Failed to prepare EnvironmentFile directives for ${unit_path}" >&2
    exit 1
  }
  local unit_tmp="${unit_path}.tmp.$$"
  if [ -L "${unit_tmp}" ]; then
    echo "Refusing symlinked temporary unit path: ${unit_tmp}" >&2
    exit 1
  fi
  if ! cat <<EOF >"${unit_tmp}"; then
[Unit]
Description=CPAMP v2 (3-Process Native Service: Runtime Supervisor, Manager, Ingress)
Documentation=https://github.com/cpamp-hq/cpamp
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
WorkingDirectory=${target_home}
Environment="CPAMP_HOME=${target_home}"
Environment="HTTP_ADDR=${public_http_addr}"
Environment="USAGE_DATA_DIR=${target_data_dir}"
Environment="USAGE_DB_PATH=${target_db_path}"
EOF
    rm -f "${unit_tmp}" 2>/dev/null || true
    exit 1
  fi
  if [ -n "${explicit_data_key_path}" ]; then
    printf 'Environment="CPAMP_DATA_KEY_PATH=%s"\n' "${explicit_data_key_path}" >>"${unit_tmp}" || {
      rm -f "${unit_tmp}" 2>/dev/null || true
      exit 1
    }
  fi
  if ! cat <<EOF >>"${unit_tmp}"; then
Environment="CPAMP_RUN_DIR=${target_run_dir}"
Environment="CPAMP_LOG_DIR=${target_log_dir}"
Environment="CPAMP_RUNTIME_TOKEN_FILE=${target_token_file}"
Environment="CPAMP_CPA_EXECUTABLE=${target_cpa_bin}"
Environment="CPAMP_RUNTIME_ADDR=${runtime_addr}"
Environment="CPAMP_MANAGER_ADDR=${manager_addr}"
Environment="CPAMP_INGRESS_CONTROL_ADDR=${ingress_control_addr}"
Environment="CPAMP_RUNTIME_CPA_ADDR=${cpa_addr}"
Environment="CPAMP_RUNTIME_CPA_LISTEN_LOOPBACK=1"
Environment="CPAMP_DRAIN_TIMEOUT=${validated_drain}"
Environment="CPAMP_RUNTIME_CPA_UID=${cpa_uid}"
Environment="CPAMP_RUNTIME_CPA_GID=${cpa_gid}"
Environment="CPAMP_SERVICE_STOP_TIMEOUT_SEC=${unit_stop_sec}"
${cleaned_env_file_lines}
ExecStart=${target_launcher_bin}
KillMode=mixed
KillSignal=SIGTERM
TimeoutStopSec=${unit_stop_sec}
Restart=on-failure
RestartSec=5
UMask=0077
ProtectSystem=strict
ReadWritePaths=${rw_paths}
ProtectHome=true
PrivateDevices=true
PrivateTmp=true
NoNewPrivileges=true
RestrictSUIDSGID=true
LockPersonality=true
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectKernelLogs=true
ProtectControlGroups=true
ProtectClock=true
ProtectHostname=true
RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6
SystemCallArchitectures=native
CapabilityBoundingSet=CAP_CHOWN CAP_DAC_OVERRIDE CAP_FOWNER CAP_KILL CAP_SETGID CAP_SETUID
EOF
    rm -f "${unit_tmp}" 2>/dev/null || true
    exit 1
  fi
  if [ "${omit_install_section}" -ne 1 ]; then
    if [ -n "${install_section_lines}" ]; then
      printf '\n[Install]\n%s' "${install_section_lines}" >>"${unit_tmp}" || {
        rm -f "${unit_tmp}" 2>/dev/null || true
        exit 1
      }
    else
      printf '\n[Install]\nWantedBy=multi-user.target\n' >>"${unit_tmp}" || {
        rm -f "${unit_tmp}" 2>/dev/null || true
        exit 1
      }
    fi
  fi
  chmod 0644 "${unit_tmp}" || {
    rm -f "${unit_tmp}" 2>/dev/null || true
    exit 1
  }
  if [ "$(id -u)" -eq 0 ]; then
    chown -h 0:0 "${unit_tmp}" || {
      rm -f "${unit_tmp}" 2>/dev/null || true
      exit 1
    }
  fi
  if [ "${opt_http_addr_set}" -eq 1 ]; then
    if ! ( _upsert_cpamp_env_kv "${target_env_file}" "HTTP_ADDR" "${opt_http_addr}" ); then
      rm -f "${unit_tmp}" 2>/dev/null || true
      exit 1
    fi
  fi
  mv -f "${unit_tmp}" "${unit_path}" || {
    rm -f "${unit_tmp}" 2>/dev/null || true
    exit 1
  }

  if [ "${skip_systemctl}" != "1" ] && [ -n "${systemctl_bin}" ]; then
    if [ "${refresh_only}" = "1" ]; then
      "${systemctl_bin}" daemon-reload
    else
      "${systemctl_bin}" daemon-reload
      if _is_protected_nonboolean_enablement_state "${pre_install_enablement}"; then
        echo "Preserving existing systemd enablement state for ${service_name} (${pre_install_enablement}); skipping systemctl enable."
      else
        "${systemctl_bin}" enable "${service_name}"
      fi
    fi
    if [ "${start_after_install}" = "1" ]; then
      case "${pre_install_enablement}" in
        masked | masked-runtime)
          echo "Refusing to start ${service_name}: unit is ${pre_install_enablement}" >&2
          exit 1
          ;;
      esac
      "${systemctl_bin}" start "${service_name}"
    fi
  fi

  echo "Installed systemd unit: ${unit_path}"
  echo "CPA child identity: ${cpa_user_name} (UID ${cpa_uid}, GID ${cpa_gid})"
}

_cpamp_upgrade_stage_dir=""
_cpamp_upgrade_pre_swap_backup_dir=""
_cpamp_upgrade_lock_dir=""
_cpamp_upgrade_lock_token=""
_cpamp_swap_incomplete=0
_cpamp_cleanup_upgrade_dirs() {
  if [ -n "${_cpamp_upgrade_stage_dir:-}" ] && [ -d "${_cpamp_upgrade_stage_dir}" ] && [ ! -L "${_cpamp_upgrade_stage_dir}" ]; then
    rm -rf "${_cpamp_upgrade_stage_dir}" || true
  fi
  _cpamp_upgrade_stage_dir=""
  if [ -n "${_cpamp_upgrade_pre_swap_backup_dir:-}" ] && [ -d "${_cpamp_upgrade_pre_swap_backup_dir}" ] && [ ! -L "${_cpamp_upgrade_pre_swap_backup_dir}" ]; then
    rm -rf "${_cpamp_upgrade_pre_swap_backup_dir}" || true
  fi
  _cpamp_upgrade_pre_swap_backup_dir=""
  if [ "${_cpamp_swap_incomplete:-0}" -eq 1 ]; then
    if [ -n "${_cpamp_upgrade_lock_dir:-}" ] && [ -d "${_cpamp_upgrade_lock_dir}" ]; then
      echo "CRITICAL: Incomplete upgrade swap; preserving lock ${_cpamp_upgrade_lock_dir} until manual recovery" >&2
    fi
    _cpamp_upgrade_lock_dir=""
    return 0
  fi
  if [ -n "${_cpamp_upgrade_lock_dir:-}" ] && [ -d "${_cpamp_upgrade_lock_dir}" ] && [ ! -L "${_cpamp_upgrade_lock_dir}" ]; then
    rm -f \
      "${_cpamp_upgrade_lock_dir}/pid" "${_cpamp_upgrade_lock_dir}/pid.tmp" \
      "${_cpamp_upgrade_lock_dir}/token" "${_cpamp_upgrade_lock_dir}/token.tmp" \
      "${_cpamp_upgrade_lock_dir}/swapping" "${_cpamp_upgrade_lock_dir}/swapping.tmp" \
      2>/dev/null || true
    rmdir "${_cpamp_upgrade_lock_dir}" 2>/dev/null || rm -rf "${_cpamp_upgrade_lock_dir}" 2>/dev/null || true
  fi
  _cpamp_upgrade_lock_dir=""
}

lock_pid_is_alive() {
  local pid="$1"
  if kill -0 "${pid}" >/dev/null 2>&1; then
    return 0
  fi
  if ps -p "${pid}" -o pid= >/dev/null 2>&1; then
    return 0
  fi
  return 1
}

ensure_no_active_upgrade_lock() {
  local target_root="$1"
  local op_name="$2"
  local lock_dir="${target_root}/.upgrade.lock"
  local existing_pid="" existing_token="" ticks=0 lock_active=0

  if [ -L "${lock_dir}" ]; then
    echo "Refusing ${op_name}: unsafe symlinked upgrade lock ${lock_dir}" >&2
    exit 1
  fi
  if [ ! -e "${lock_dir}" ]; then
    return 0
  fi
  if [ ! -d "${lock_dir}" ]; then
    echo "Refusing ${op_name}: invalid upgrade lock path ${lock_dir}" >&2
    exit 1
  fi
  if [ -L "${lock_dir}/pid" ] || [ -L "${lock_dir}/token" ]; then
    echo "Refusing ${op_name}: unsafe symlinked upgrade lock metadata in ${lock_dir}" >&2
    exit 1
  fi
  if [ -f "${lock_dir}/pid" ]; then
    existing_pid="$(sed -n '1p' "${lock_dir}/pid" 2>/dev/null | tr -d '[:space:]' || true)"
  fi
  while [ -z "${existing_pid}" ] && [ -d "${lock_dir}" ] && [ "${ticks}" -lt 5 ]; do
    sleep 0.1
    ticks=$((ticks + 1))
    if [ -f "${lock_dir}/pid" ] && [ ! -L "${lock_dir}/pid" ]; then
      existing_pid="$(sed -n '1p' "${lock_dir}/pid" 2>/dev/null | tr -d '[:space:]' || true)"
    fi
  done
  if [ ! -d "${lock_dir}" ]; then
    return 0
  fi

  if [ -e "${lock_dir}/swapping" ] || [ -L "${lock_dir}/swapping" ]; then
    lock_active=1
  elif [ -z "${existing_pid}" ] || ! [[ "${existing_pid}" =~ ^[1-9][0-9]*$ ]]; then
    lock_active=1
  elif lock_pid_is_alive "${existing_pid}"; then
    lock_active=1
  fi

  if [ "${lock_active}" -eq 1 ]; then
    if [ -f "${lock_dir}/token" ] && [ ! -L "${lock_dir}/token" ]; then
      existing_token="$(sed -n '1p' "${lock_dir}/token" 2>/dev/null | tr -d '[:space:]' || true)"
    fi
    if [ -n "${CPAMP_UPGRADE_LOCK_TOKEN:-}" ] &&
      [ -n "${existing_token}" ] &&
      [ "${CPAMP_UPGRADE_LOCK_TOKEN}" = "${existing_token}" ]; then
      return 0
    fi
    echo "Refusing ${op_name}: an in-place upgrade is currently in progress at ${target_root}" >&2
    exit 1
  fi
  return 0
}

enter_upgrade_swap_phase() {
  local lock_dir="$1"
  [ -d "${lock_dir}" ] || return 0
  printf '%s\n' "$$" >"${lock_dir}/swapping.tmp"
  chmod 0600 "${lock_dir}/swapping.tmp" 2>/dev/null || true
  mv -f "${lock_dir}/swapping.tmp" "${lock_dir}/swapping"
}

leave_upgrade_swap_phase() {
  local lock_dir="$1"
  rm -f "${lock_dir}/swapping" "${lock_dir}/swapping.tmp" 2>/dev/null || true
}

acquire_upgrade_lock() {
  local lock_dir="$1"
  local wait_ticks=0 existing_pid rand_hex

  if [ -L "${lock_dir}" ]; then
    echo "Refusing upgrade: lock path ${lock_dir} is a symlink" >&2
    exit 1
  fi
  if [ -e "${lock_dir}" ] && [ ! -d "${lock_dir}" ]; then
    echo "Refusing upgrade: lock path ${lock_dir} is not a directory" >&2
    exit 1
  fi

  if ! mkdir "${lock_dir}" 2>/dev/null; then
    if [ -L "${lock_dir}" ] || { [ -e "${lock_dir}" ] && [ ! -d "${lock_dir}" ]; }; then
      echo "Refusing upgrade: unsafe lock path ${lock_dir}" >&2
      exit 1
    fi
    while [ -d "${lock_dir}" ] && [ ! -e "${lock_dir}/pid" ] && [ "${wait_ticks}" -lt 5 ]; do
      sleep 0.1
      wait_ticks=$((wait_ticks + 1))
    done
    if [ -d "${lock_dir}" ]; then
      if [ -L "${lock_dir}/pid" ] || [ ! -f "${lock_dir}/pid" ]; then
        echo "Refusing concurrent upgrade: lock ${lock_dir} exists without a verifiable PID file" >&2
        exit 1
      fi
      existing_pid="$(sed -n '1p' "${lock_dir}/pid" 2>/dev/null | tr -d '[:space:]' || true)"
      if ! [[ "${existing_pid}" =~ ^[1-9][0-9]*$ ]]; then
        echo "Refusing concurrent upgrade: lock ${lock_dir} has invalid PID record" >&2
        exit 1
      fi
      if lock_pid_is_alive "${existing_pid}"; then
        echo "Refusing concurrent upgrade: another upgrade is active (PID ${existing_pid}, lock ${lock_dir})" >&2
        exit 1
      fi
      if [ -e "${lock_dir}/swapping" ] || [ -L "${lock_dir}/swapping" ]; then
        echo "Refusing upgrade: incomplete upgrade swap lock detected at ${lock_dir}; manual recovery required" >&2
        exit 1
      fi
      echo "Clearing stale upgrade lock at ${lock_dir} (dead PID ${existing_pid})" >&2
      rm -f \
        "${lock_dir}/pid" "${lock_dir}/pid.tmp" \
        "${lock_dir}/token" "${lock_dir}/token.tmp" \
        "${lock_dir}/swapping" "${lock_dir}/swapping.tmp" \
        2>/dev/null || true
      rmdir "${lock_dir}" 2>/dev/null || {
        echo "Failed to clear stale upgrade lock at ${lock_dir}" >&2
        exit 1
      }
    fi
    if ! mkdir "${lock_dir}" 2>/dev/null; then
      echo "Refusing concurrent upgrade: failed to acquire exclusive lock ${lock_dir}" >&2
      exit 1
    fi
  fi

  chmod 0700 "${lock_dir}" 2>/dev/null || true
  _cpamp_upgrade_lock_dir="${lock_dir}"
  trap '_cpamp_cleanup_upgrade_dirs' EXIT
  rand_hex="$(dd if=/dev/urandom bs=8 count=1 2>/dev/null | od -An -tx1 | tr -d ' \n' || printf '0000')"
  _cpamp_upgrade_lock_token="$$:$(date +%s):${rand_hex}"
  printf '%s\n' "${_cpamp_upgrade_lock_token}" >"${lock_dir}/token.tmp"
  chmod 0600 "${lock_dir}/token.tmp" 2>/dev/null || true
  mv -f "${lock_dir}/token.tmp" "${lock_dir}/token"
  printf '%s\n' "$$" >"${lock_dir}/pid.tmp"
  chmod 0600 "${lock_dir}/pid.tmp" 2>/dev/null || true
  mv -f "${lock_dir}/pid.tmp" "${lock_dir}/pid"
}


_extract_json_string_field() {
  local json_file="$1"
  local field_name="$2"
  if [ -L "${json_file}" ] || [ ! -f "${json_file}" ]; then
    return 0
  fi
  sed -n "s/.*\"${field_name}\"[[:space:]]*:[[:space:]]*\"\\([^\"]*\\)\".*/\\1/p" "${json_file}" 2>/dev/null | head -n 1
}

_compare_decimal_digits() {
  local a="$1"
  local b="$2"
  if [ "${#a}" -lt "${#b}" ]; then
    printf '%s\n' "-1"
    return 0
  fi
  if [ "${#a}" -gt "${#b}" ]; then
    printf '%s\n' "1"
    return 0
  fi
  if [ "${a}" = "${b}" ]; then
    printf '%s\n' "0"
  elif [[ "${a}" < "${b}" ]]; then
    printf '%s\n' "-1"
  else
    printf '%s\n' "1"
  fi
}

_is_valid_semver_ident_list() {
  local LC_ALL=C
  local raw="${1:-}"
  local reject_numeric_leading_zero="${2:-0}"
  if [ -z "${raw}" ]; then
    return 1
  fi
  case "${raw}" in
    .* | *. | *..*) return 1 ;;
  esac
  local IFS='.'
  local parts=()
  read -r -a parts <<<"${raw}"
  if [ "${#parts[@]}" -eq 0 ]; then
    return 1
  fi
  local part=""
  for part in "${parts[@]}"; do
    if [ -z "${part}" ] || ! [[ "${part}" =~ ^[0-9A-Za-z-]+$ ]]; then
      return 1
    fi
    if [ "${reject_numeric_leading_zero}" -eq 1 ] && [[ "${part}" =~ ^[0-9]+$ ]] && [[ "${part}" =~ ^0[0-9]+$ ]]; then
      return 1
    fi
  done
  return 0
}

# _is_valid_base_semver_v2 matches Go ParseSemVerV2 / NormalizeVersionTag:
# optional leading 'v', valid SemVer 2.0 core MAJOR.MINOR.PATCH, optional
# valid SemVer 2.0 prerelease (no leading-zero numeric identifiers), and
# optional valid SemVer 2.0 '+build' metadata; length <= 128.
_is_valid_base_semver_v2() {
  local LC_ALL=C
  local ver="${1:-}"
  if [ -z "${ver}" ] || [ "${#ver}" -gt 128 ]; then
    return 1
  fi
  case "${ver}" in
    *$'\n'* | *[[:space:]]* | *[[:cntrl:]]* | */* | *\\*) return 1 ;;
  esac
  local body="${ver}"
  case "${body}" in
    v*) body="${body#v}" ;;
  esac
  if [ -z "${body}" ]; then
    return 1
  fi
  local build=""
  if [[ "${body}" == *+* ]]; then
    build="${body#*+}"
    body="${body%%+*}"
    _is_valid_semver_ident_list "${build}" 0 || return 1
  fi
  local pre=""
  if [[ "${body}" == *-* ]]; then
    pre="${body#*-}"
    body="${body%%-*}"
    _is_valid_semver_ident_list "${pre}" 1 || return 1
  fi
  if ! [[ "${body}" =~ ^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]]; then
    return 1
  fi
  return 0
}

# _is_valid_canonical_slot_version matches Go ValidateCanonicalSlotVersion:
# leading 'v', major == "2", valid SemVer 2.0, no '+' build metadata, no
# leading zeros in numeric prerelease identifiers, length <= 128.
_is_valid_canonical_slot_version() {
  local LC_ALL=C
  local ver="${1:-}"
  if [ -z "${ver}" ] || [ "${#ver}" -gt 128 ]; then
    return 1
  fi
  case "${ver}" in
    v2.*) ;;
    *) return 1 ;;
  esac
  case "${ver}" in
    *$'\n'* | *[[:space:]]* | *[[:cntrl:]]* | */* | *\\* | *+* | *..*) return 1 ;;
  esac
  _is_valid_base_semver_v2 "${ver}"
}

_ascii_lt() {
  local LC_ALL=C
  [[ "$1" < "$2" ]]
}

# semver_v2_gte returns 0 (true) when SemVer 2.0 tag $1 >= $2 (matching Go
# CompareSemVerV2: optional leading 'v' and validated '+build' metadata ignored
# in precedence). Validates BOTH inputs completely up front before comparing.
semver_v2_gte() {
  local LC_ALL=C
  local raw_a="${1:-}"
  local raw_b="${2:-}"
  if ! _is_valid_base_semver_v2 "${raw_a}" || ! _is_valid_base_semver_v2 "${raw_b}"; then
    return 1
  fi
  raw_a="${raw_a#v}"
  raw_b="${raw_b#v}"
  raw_a="${raw_a%%+*}"
  raw_b="${raw_b%%+*}"

  local core_a="${raw_a%%-*}"
  local pre_a=""
  if [[ "${raw_a}" == *-* ]]; then
    pre_a="${raw_a#*-}"
  fi
  local core_b="${raw_b%%-*}"
  local pre_b=""
  if [[ "${raw_b}" == *-* ]]; then
    pre_b="${raw_b#*-}"
  fi
  local IFS='.'
  local parts_a=() parts_b=()
  read -r -a parts_a <<<"${core_a}"
  read -r -a parts_b <<<"${core_b}"
  local idx cmp_res
  for idx in 0 1 2; do
    cmp_res="$(_compare_decimal_digits "${parts_a[${idx}]}" "${parts_b[${idx}]}")"
    if [ "${cmp_res}" = "1" ]; then
      return 0
    elif [ "${cmp_res}" = "-1" ]; then
      return 1
    fi
  done

  if [ -z "${pre_a}" ] && [ -z "${pre_b}" ]; then
    return 0
  fi
  if [ -z "${pre_a}" ]; then
    return 0
  fi
  if [ -z "${pre_b}" ]; then
    return 1
  fi

  local pre_parts_a=() pre_parts_b=()
  read -r -a pre_parts_a <<<"${pre_a}"
  read -r -a pre_parts_b <<<"${pre_b}"
  local limit="${#pre_parts_a[@]}"
  if [ "${#pre_parts_b[@]}" -gt "${limit}" ]; then
    limit="${#pre_parts_b[@]}"
  fi
  idx=0
  while [ "${idx}" -lt "${limit}" ]; do
    if [ "${idx}" -ge "${#pre_parts_a[@]}" ]; then
      return 1
    fi
    if [ "${idx}" -ge "${#pre_parts_b[@]}" ]; then
      return 0
    fi
    local pa="${pre_parts_a[${idx}]}"
    local pb="${pre_parts_b[${idx}]}"
    if [ "${pa}" != "${pb}" ]; then
      local a_num=0 b_num=0
      [[ "${pa}" =~ ^[0-9]+$ ]] && a_num=1
      [[ "${pb}" =~ ^[0-9]+$ ]] && b_num=1
      if [ "${a_num}" -eq 1 ] && [ "${b_num}" -eq 1 ]; then
        cmp_res="$(_compare_decimal_digits "${pa}" "${pb}")"
        [ "${cmp_res}" != "-1" ]
        return $?
      elif [ "${a_num}" -ne "${b_num}" ]; then
        [ "${a_num}" -eq 0 ]
        return $?
      else
        if _ascii_lt "${pa}" "${pb}"; then
          return 1
        fi
        return 0
      fi
    fi
    idx=$((idx + 1))
  done
  return 0
}

_trim_ws() {
  local val="${1:-}"
  val="${val#"${val%%[![:space:]]*}"}"
  val="${val%"${val##*[![:space:]]}"}"
  printf '%s\n' "${val}"
}

# _go_clean_path matches Go filepath.Clean lexical semantics for both absolute
# and relative paths.
_go_clean_path() {
  local raw="${1:-}"
  if [ -z "${raw}" ]; then
    printf '.\n'
    return 0
  fi
  local rooted=0
  case "${raw}" in
    /*) rooted=1 ;;
  esac
  local rem="${raw}/"
  local seg=""
  local parts=()
  local count=0
  while [ -n "${rem}" ]; do
    seg="${rem%%/*}"
    rem="${rem#*/}"
    if [ -z "${seg}" ] || [ "${seg}" = "." ]; then
      continue
    elif [ "${seg}" = ".." ]; then
      if [ "${count}" -gt 0 ] && [ "${parts[$((count - 1))]}" != ".." ]; then
        count=$((count - 1))
        unset "parts[${count}]"
      elif [ "${rooted}" -eq 0 ]; then
        parts[${count}]=".."
        count=$((count + 1))
      fi
    else
      parts[${count}]="${seg}"
      count=$((count + 1))
    fi
  done
  if [ "${count}" -eq 0 ]; then
    if [ "${rooted}" -eq 1 ]; then
      printf '/\n'
    else
      printf '.\n'
    fi
    return 0
  fi
  local out="" idx=0
  if [ "${rooted}" -eq 1 ]; then
    while [ "${idx}" -lt "${count}" ]; do
      out="${out}/${parts[${idx}]}"
      idx=$((idx + 1))
    done
  else
    out="${parts[0]}"
    idx=1
    while [ "${idx}" -lt "${count}" ]; do
      out="${out}/${parts[${idx}]}"
      idx=$((idx + 1))
    done
  fi
  printf '%s\n' "${out}"
}

# _go_dirname matches Go filepath.Dir semantics for both absolute and relative paths.
_go_dirname() {
  local cleaned
  cleaned="$(_go_clean_path "${1:-}")"
  if [ "${cleaned}" = "/" ]; then
    printf '/\n'
    return 0
  fi
  case "${cleaned}" in
    */*)
      local dir="${cleaned%/*}"
      if [ -z "${dir}" ]; then
        printf '/\n'
      else
        printf '%s\n' "${dir}"
      fi
      ;;
    *)
      printf '.\n'
      ;;
  esac
}

_lexical_clean_abs_path() {
  local base_dir="$1"
  local raw_path="$2"
  local combined="${raw_path}"
  case "${combined}" in
    /*) ;;
    *)
      if [ "${base_dir}" = "/" ]; then
        combined="/${combined}"
      else
        combined="${base_dir%/}/${combined}"
      fi
      ;;
  esac
  _go_clean_path "${combined}"
}

_normalize_os_root_symlinks() {
  local p="$1"
  if [ "$(uname -s 2>/dev/null || true)" = "Darwin" ]; then
    case "${p}" in
      /var) printf '/private/var\n'; return 0 ;;
      /var/*) printf '/private%s\n' "${p}"; return 0 ;;
      /tmp) printf '/private/tmp\n'; return 0 ;;
      /tmp/*) printf '/private%s\n' "${p}"; return 0 ;;
      /etc) printf '/private/etc\n'; return 0 ;;
      /etc/*) printf '/private%s\n' "${p}"; return 0 ;;
    esac
  fi
  printf '%s\n' "${p}"
}

_upgrade_refusal_phase_note() {
  local phase="${1:-pre_stop}"
  case "${phase}" in
    quiesced_before_swap)
      printf '%s' "services were already stopped for quiescence; installation files were NOT replaced and the previously running service remains stopped pending manual recovery"
      ;;
    post_swap_before_restart)
      printf '%s' "installation files were swapped; rolling back before restarting services"
      ;;
    post_install_cleanup)
      printf '%s' "upgrade already completed; skipping post-install slot cleanup"
      ;;
    *)
      printf '%s' "refusing before stopping services or modifying installation files"
      ;;
  esac
}

_eff_runtime_root=""
_eff_cpamp_dir=""
_eff_slot_state_file=""
_eff_slots_dir=""

_validate_runtime_dir_chain() {
  local target_dir="$1"
  local phase_note="$2"
  local norm_target
  norm_target="$(_normalize_os_root_symlinks "${target_dir}")"
  if [ -z "${norm_target}" ] || [ "${norm_target}" = "/" ]; then
    echo "Refusing upgrade: runtime root '${target_dir}' is invalid; ${phase_note}." >&2
    return 1
  fi
  case "${norm_target}" in
    /*) ;;
    *)
      echo "Refusing upgrade: runtime root '${target_dir}' must be an absolute path; ${phase_note}." >&2
      return 1
      ;;
  esac
  local rel="${norm_target#/}"
  local cur=""
  local rem="${rel}/"
  local seg=""
  while [ -n "${rem}" ]; do
    seg="${rem%%/*}"
    rem="${rem#*/}"
    [ -z "${seg}" ] && continue
    cur="${cur}/${seg}"
    if [ -L "${cur}" ]; then
      echo "Refusing upgrade: runtime path component is a symlink (${cur}); ${phase_note}." >&2
      return 1
    fi
    if [ ! -e "${cur}" ]; then
      break
    fi
    if [ ! -d "${cur}" ]; then
      echo "Refusing upgrade: runtime path component ${cur} is not a directory; ${phase_note}." >&2
      return 1
    fi
    if [ ! -x "${cur}" ]; then
      echo "Refusing upgrade: runtime path component ${cur} is not readable or searchable; ${phase_note}." >&2
      return 1
    fi
    if [ "${cur}" = "${norm_target}" ] && [ ! -r "${cur}" ]; then
      echo "Refusing upgrade: runtime path component ${cur} is not readable or searchable; ${phase_note}." >&2
      return 1
    fi
  done
  return 0
}

_resolve_canonical_runtime_root() {
  local target_home="$1"
  local eff_data_dir="$2"
  local eff_runtime_data_dir="$3"
  local eff_journal_path="$4"
  local phase="${5:-pre_stop}"
  local phase_note
  phase_note="$(_upgrade_refusal_phase_note "${phase}")"

  _eff_runtime_root=""
  _eff_cpamp_dir=""
  _eff_slot_state_file=""
  _eff_slots_dir=""

  eff_data_dir="$(_trim_ws "${eff_data_dir}")"
  eff_runtime_data_dir="$(_trim_ws "${eff_runtime_data_dir}")"
  eff_journal_path="$(_trim_ws "${eff_journal_path}")"

  local clean_home clean_data_dir raw_rt rel_or_abs_rt
  clean_home="$(_lexical_clean_abs_path "/" "${target_home}")"
  if [ -z "${eff_data_dir}" ]; then
    eff_data_dir="${clean_home}/data"
  fi
  clean_data_dir="$(_lexical_clean_abs_path "${clean_home}" "${eff_data_dir}")"

  if [ -n "${eff_journal_path}" ]; then
    # Match Go resolveNativePathsAndAddrs exactly:
    # runtimeRoot = filepath.Dir(filepath.Dir(filepath.Clean(journalPath)))
    # BEFORE anchoring relative results against target_home (WorkingDirectory).
    rel_or_abs_rt="$(_go_dirname "$(_go_dirname "$(_go_clean_path "${eff_journal_path}")")")"
    _eff_runtime_root="$(_lexical_clean_abs_path "${clean_home}" "${rel_or_abs_rt}")"
  else
    raw_rt="${eff_runtime_data_dir:-"${clean_data_dir}/runtime"}"
    _eff_runtime_root="$(_lexical_clean_abs_path "${clean_home}" "${raw_rt}")"
  fi

  if [ -z "${_eff_runtime_root}" ] || [ "${_eff_runtime_root}" = "/" ]; then
    echo "Refusing upgrade: resolved runtime root '${_eff_runtime_root}' is invalid; ${phase_note}." >&2
    return 1
  fi

  if ! _validate_runtime_dir_chain "${_eff_runtime_root}" "${phase_note}"; then
    return 1
  fi

  _eff_cpamp_dir="${_eff_runtime_root}/cpamp"
  _eff_slot_state_file="${_eff_cpamp_dir}/slot-state.json"
  _eff_slots_dir="${_eff_cpamp_dir}/slots"

  if [ -L "${_eff_cpamp_dir}" ]; then
    echo "Refusing upgrade: slot-state path is a symlink (${_eff_slot_state_file}); ${phase_note}." >&2
    return 1
  fi
  if [ -e "${_eff_cpamp_dir}" ]; then
    if [ ! -d "${_eff_cpamp_dir}" ] || [ ! -r "${_eff_cpamp_dir}" ] || [ ! -x "${_eff_cpamp_dir}" ]; then
      echo "Refusing upgrade: slot metadata directory ${_eff_cpamp_dir} is not a readable/searchable directory; ${phase_note}." >&2
      return 1
    fi
  fi
  if [ -L "${_eff_slot_state_file}" ]; then
    echo "Refusing upgrade: slot-state path is a symlink (${_eff_slot_state_file}); ${phase_note}." >&2
    return 1
  fi
  if [ -e "${_eff_slot_state_file}" ]; then
    if [ ! -f "${_eff_slot_state_file}" ]; then
      echo "Refusing upgrade: slot-state path ${_eff_slot_state_file} exists but is not a regular file; ${phase_note}." >&2
      return 1
    fi
    if [ ! -r "${_eff_slot_state_file}" ]; then
      echo "Refusing upgrade: slot-state file ${_eff_slot_state_file} is not readable; ${phase_note}." >&2
      return 1
    fi
  fi
  return 0
}

_has_strict_json_parser() {
  command -v python3 >/dev/null 2>&1 || command -v node >/dev/null 2>&1
}

_parse_slot_state_json_strict() {
  local json_file="$1"
  if [ -L "${json_file}" ] || [ ! -f "${json_file}" ] || [ ! -r "${json_file}" ]; then
    echo "Strict JSON parse failed: unreadable or non-regular file ${json_file}" >&2
    return 1
  fi
  if command -v python3 >/dev/null 2>&1; then
    python3 - "${json_file}" <<'PY'
import json, os, re, stat, sys

MAX_SLOT_STATE_BYTES = 256 * 1024
INT32_MAX = 2147483647
ALLOWED_FIELDS = {
    "schema_version": "int",
    "state": "str",
    "active_slot": "str",
    "previous_slot": "str",
    "base_version_at_switch": "str",
    "trial_id": "str",
    "trial_boot_count": "int",
    "active_attempt_id": "str",
    "last_attempt_id": "str",
    "snapshot_dir": "str",
    "schema_generation": "int",
    "previous_schema_generation": "int",
    "last_failure_code": "str",
    "last_rolled_back_slot": "str",
    "pending_supervisor_pgid": "int",
    "outcome": "str",
    "updated_at": "str",
}
SLOT_VER_RE = re.compile(r"^v2\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$", re.ASCII)
ASCII_DIGITS_RE = re.compile(r"^[0-9]+$", re.ASCII)

def is_valid_canonical_slot_version(ver):
    if not ver or len(ver) > 128 or ver.strip() != ver:
        return False
    if "/" in ver or "\\" in ver or "+" in ver or ".." in ver:
        return False
    if not SLOT_VER_RE.match(ver):
        return False
    if "-" in ver:
        pre = ver.split("-", 1)[1]
        for ident in pre.split("."):
            if ASCII_DIGITS_RE.match(ident) and len(ident) > 1 and ident[0] == "0":
                return False
    return True

def no_dup_pairs_ci(pairs):
    obj = {}
    seen_lower = set()
    for k, v in pairs:
        kl = k.lower()
        if kl in seen_lower:
            raise ValueError("duplicate JSON key: " + k)
        seen_lower.add(kl)
        obj[k] = v
    return obj

def reject_const(val):
    raise ValueError("invalid JSON constant: " + val)

def has_ctrl(s):
    return any(ord(ch) < 0x20 or ord(ch) == 0x7F for ch in s)

try:
    path = sys.argv[1]
    euid = os.geteuid()
    parent_dir = os.path.dirname(path) or "."
    parent_st = os.lstat(parent_dir)
    if not stat.S_ISDIR(parent_st.st_mode):
        raise ValueError("cpamp directory must be a non-symlink directory")
    if parent_st.st_uid != euid:
        raise ValueError("untrusted owner uid on cpamp directory")
    if euid == 0 and parent_st.st_gid != 0:
        raise ValueError("untrusted owner gid on cpamp directory")
    if (stat.S_IMODE(parent_st.st_mode) & 0o022) != 0:
        raise ValueError("cpamp directory must not be group/world writable")

    st_info = os.lstat(path)
    if not stat.S_ISREG(st_info.st_mode):
        raise ValueError("slot-state.json must be a regular non-symlink file")
    if st_info.st_uid != euid:
        raise ValueError("untrusted owner uid on slot-state.json")
    if euid == 0 and st_info.st_gid != 0:
        raise ValueError("untrusted owner gid on slot-state.json")
    if (stat.S_IMODE(st_info.st_mode) & 0o7777) != 0o600:
        raise ValueError("slot-state.json must have exact mode 0600")
    if st_info.st_size > MAX_SLOT_STATE_BYTES:
        raise ValueError("slot-state.json exceeds maximum size")
    with open(path, "rb") as fh:
        raw_bytes = fh.read(MAX_SLOT_STATE_BYTES + 1)
    if len(raw_bytes) > MAX_SLOT_STATE_BYTES:
        raise ValueError("slot-state.json exceeds maximum size")
    raw = raw_bytes.decode("utf-8")
    doc = json.loads(raw, object_pairs_hook=no_dup_pairs_ci, parse_constant=reject_const)
    if not isinstance(doc, dict):
        raise ValueError("root must be JSON object")
    for k, v in doc.items():
        expected_type = ALLOWED_FIELDS.get(k)
        if expected_type is None:
            raise ValueError("unrecognized slot-state field: " + k)
        if expected_type == "int":
            if type(v) is not int or v < 0 or v > INT32_MAX:
                raise ValueError("field " + k + " must be integer in range 0..2147483647")
        elif expected_type == "str":
            if type(v) is not str:
                raise ValueError("field " + k + " must be string")
            if has_ctrl(v):
                raise ValueError("control character in slot-state field: " + k)
    sv = doc.get("schema_version")
    if type(sv) is not int or sv not in (1, 2):
        raise ValueError("schema_version must be integer 1 or 2")
    st = doc.get("state")
    if type(st) is not str or st not in ("none", "trial", "committed", "rolled_back", "recovery_required", "awaiting_group_exit", "decided"):
        raise ValueError("invalid state")
    if sv == 2 and st not in ("trial", "awaiting_group_exit", "recovery_required", "decided"):
        raise ValueError("invalid schema_version 2 state")
    if sv == 1 and st == "decided":
        raise ValueError("decided requires schema_version 2")
    outcome = doc.get("outcome", "")
    if (st == "decided" and outcome not in ("commit", "rollback")) or (st != "decided" and outcome != ""):
        raise ValueError("invalid outcome")
    pgid = doc.get("pending_supervisor_pgid", 0)
    if (st == "awaiting_group_exit" and pgid <= 1) or (st != "awaiting_group_exit" and pgid != 0):
        raise ValueError("invalid pending_supervisor_pgid")
    active = doc.get("active_slot", "")
    prev = doc.get("previous_slot", "")
    last_rb = doc.get("last_rolled_back_slot", "")
    if active != "" and not is_valid_canonical_slot_version(active):
        raise ValueError("invalid active_slot: " + active)
    if prev != "" and not is_valid_canonical_slot_version(prev):
        raise ValueError("invalid previous_slot: " + prev)
    if last_rb != "" and not is_valid_canonical_slot_version(last_rb):
        raise ValueError("invalid last_rolled_back_slot: " + last_rb)
    if (st in ("trial", "committed", "recovery_required", "awaiting_group_exit") or (st == "decided" and outcome == "commit")) and active == "":
        raise ValueError("active_slot is required for state " + st)
    if st == "none" and active != "":
        raise ValueError("active_slot must be empty for state none")
    snap = doc.get("snapshot_dir", "")
    sys.stdout.write("1:" + st + "\n2:" + active + "\n3:" + snap + "\n")
except Exception as exc:
    sys.stderr.write("slot-state.json validation failed: " + str(exc) + "\n")
    sys.exit(1)
PY
    return $?
  elif command -v node >/dev/null 2>&1; then
    node - "${json_file}" <<'JS'
const fs = require('fs');
const pathMod = require('path');
const MAX_SLOT_STATE_BYTES = 256 * 1024;
const INT32_MAX = 2147483647;
const ALLOWED_FIELDS = Object.assign(Object.create(null), {
  schema_version: 'int',
  state: 'str',
  active_slot: 'str',
  previous_slot: 'str',
  base_version_at_switch: 'str',
  trial_id: 'str',
  trial_boot_count: 'int',
  active_attempt_id: 'str',
  last_attempt_id: 'str',
  snapshot_dir: 'str',
  schema_generation: 'int',
  previous_schema_generation: 'int',
  last_failure_code: 'str',
  last_rolled_back_slot: 'str',
  pending_supervisor_pgid: 'int',
  outcome: 'str',
  updated_at: 'str',
});
const SLOT_VER_RE = /^v2\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$/;
function fail(msg) {
  process.stderr.write('slot-state.json validation failed: ' + msg + '\n');
  process.exit(1);
}
function isValidCanonicalSlotVersion(ver) {
  if (!ver || ver.length > 128 || ver.trim() !== ver) return false;
  if (ver.includes('/') || ver.includes('\\') || ver.includes('+') || ver.includes('..')) return false;
  if (!SLOT_VER_RE.test(ver)) return false;
  const dashIdx = ver.indexOf('-');
  if (dashIdx >= 0) {
    const pre = ver.slice(dashIdx + 1);
    for (const ident of pre.split('.')) {
      if (/^[0-9]+$/.test(ident) && ident.length > 1 && ident[0] === '0') return false;
    }
  }
  return true;
}
const filePath = process.argv[2];
const euid = typeof process.geteuid === 'function' ? process.geteuid() : 0;
const parentDir = pathMod.dirname(filePath);
let parentSt;
try { parentSt = fs.lstatSync(parentDir); } catch (e) { fail('parent lstat failed: ' + e.message); }
if (!parentSt.isDirectory() || parentSt.isSymbolicLink()) fail('cpamp directory must be a non-symlink directory');
if (parentSt.uid !== euid) fail('untrusted owner uid on cpamp directory');
if (euid === 0 && parentSt.gid !== 0) fail('untrusted owner gid on cpamp directory');
if ((parentSt.mode & 0o022) !== 0) fail('cpamp directory must not be group/world writable');

let stInfo;
try { stInfo = fs.lstatSync(filePath); } catch (e) { fail('lstat failed: ' + e.message); }
if (!stInfo.isFile() || stInfo.isSymbolicLink()) fail('slot-state.json must be a regular non-symlink file');
if (stInfo.uid !== euid) fail('untrusted owner uid on slot-state.json');
if (euid === 0 && stInfo.gid !== 0) fail('untrusted owner gid on slot-state.json');
if ((stInfo.mode & 0o7777) !== 0o600) fail('slot-state.json must have exact mode 0600');
if (stInfo.size > MAX_SLOT_STATE_BYTES) fail('slot-state.json exceeds maximum size');
let rawBuf;
try { rawBuf = fs.readFileSync(filePath); } catch (e) { fail('read failed: ' + e.message); }
if (rawBuf.length > MAX_SLOT_STATE_BYTES) fail('slot-state.json exceeds maximum size');
const src = rawBuf.toString('utf8');
let i = 0;
const n = src.length;
let depth = 0;
function ws() {
  while (i < n && (src[i] === ' ' || src[i] === '\t' || src[i] === '\r' || src[i] === '\n')) i++;
}
function parseString() {
  if (src[i] !== '"') fail('expected string');
  i++;
  let out = '';
  while (i < n) {
    const ch = src[i++];
    if (ch === '"') return out;
    const code = ch.charCodeAt(0);
    if (code < 0x20) fail('unescaped control char');
    if (ch === '\\') {
      if (i >= n) fail('unterminated escape');
      const e = src[i++];
      if (e === '"' || e === '\\' || e === '/') out += e;
      else if (e === 'b') out += '\b';
      else if (e === 'f') out += '\f';
      else if (e === 'n') out += '\n';
      else if (e === 'r') out += '\r';
      else if (e === 't') out += '\t';
      else if (e === 'u') {
        const hex = src.slice(i, i + 4);
        if (!/^[0-9a-fA-F]{4}$/.test(hex)) fail('invalid unicode escape');
        i += 4;
        out += String.fromCharCode(parseInt(hex, 16));
      } else {
        fail('invalid escape');
      }
    } else {
      out += ch;
    }
  }
  fail('unterminated string');
}
function parseNumber() {
  const start = i;
  if (src[i] === '-') i++;
  if (i >= n) fail('invalid number');
  if (src[i] === '0') {
    i++;
  } else if (src[i] >= '1' && src[i] <= '9') {
    while (i < n && src[i] >= '0' && src[i] <= '9') i++;
  } else {
    fail('invalid number');
  }
  let isFloat = false;
  if (i < n && src[i] === '.') {
    isFloat = true;
    i++;
    if (i >= n || src[i] < '0' || src[i] > '9') fail('invalid fraction');
    while (i < n && src[i] >= '0' && src[i] <= '9') i++;
  }
  if (i < n && (src[i] === 'e' || src[i] === 'E')) {
    isFloat = true;
    i++;
    if (i < n && (src[i] === '+' || src[i] === '-')) i++;
    if (i >= n || src[i] < '0' || src[i] > '9') fail('invalid exponent');
    while (i < n && src[i] >= '0' && src[i] <= '9') i++;
  }
  const val = Number(src.slice(start, i));
  if (!Number.isFinite(val)) fail('non-finite number');
  return { __num: true, val, isFloat };
}
function parseArray() {
  if (++depth > 64) fail('nesting too deep');
  i++; ws();
  const arr = [];
  if (i < n && src[i] === ']') { i++; depth--; return arr; }
  while (true) {
    arr.push(parseValue());
    ws();
    if (i < n && src[i] === ',') { i++; ws(); continue; }
    if (i < n && src[i] === ']') { i++; depth--; return arr; }
    fail('expected , or ]');
  }
}
function parseObject() {
  if (++depth > 64) fail('nesting too deep');
  i++; ws();
  const obj = Object.create(null);
  const seenLower = new Set();
  if (i < n && src[i] === '}') { i++; depth--; return obj; }
  while (true) {
    ws();
    if (src[i] !== '"') fail('expected key');
    const k = parseString();
    const kl = k.toLowerCase();
    if (seenLower.has(kl)) fail('duplicate JSON key: ' + k);
    seenLower.add(kl);
    ws();
    if (src[i] !== ':') fail('expected :');
    i++;
    obj[k] = parseValue();
    ws();
    if (i < n && src[i] === ',') { i++; continue; }
    if (i < n && src[i] === '}') { i++; depth--; return obj; }
    fail('expected , or }');
  }
}
function parseValue() {
  ws();
  if (i >= n) fail('unexpected end of JSON');
  const ch = src[i];
  if (ch === '{') return parseObject();
  if (ch === '[') return parseArray();
  if (ch === '"') return parseString();
  if (ch === '-' || (ch >= '0' && ch <= '9')) return parseNumber();
  if (src.startsWith('true', i)) { i += 4; return true; }
  if (src.startsWith('false', i)) { i += 5; return false; }
  if (src.startsWith('null', i)) { i += 4; return null; }
  fail('unexpected token');
}
const root = parseValue();
ws();
if (i !== n) fail('trailing bytes after JSON document');
if (!root || typeof root !== 'object' || Array.isArray(root) || root.__num) fail('root must be JSON object');
for (const k of Object.keys(root)) {
  if (!Object.prototype.hasOwnProperty.call(ALLOWED_FIELDS, k)) {
    fail('unrecognized slot-state field: ' + k);
  }
  const expectedType = ALLOWED_FIELDS[k];
  const v = root[k];
  if (expectedType === 'int') {
    if (
      !v ||
      typeof v !== 'object' ||
      v.__num !== true ||
      v.isFloat ||
      !Number.isSafeInteger(v.val) ||
      v.val < 0 ||
      v.val > INT32_MAX
    ) {
      fail('field ' + k + ' must be integer in range 0..2147483647');
    }
  } else if (expectedType === 'str') {
    if (typeof v !== 'string') fail('field ' + k + ' must be string');
    if (/[\x00-\x1f\x7f]/.test(v)) fail('control character in slot-state field: ' + k);
  }
}
const sv = root.schema_version;
if (!sv || typeof sv !== 'object' || sv.__num !== true || sv.isFloat || ![1, 2].includes(sv.val)) fail('schema_version must be integer 1 or 2');
const st = root.state;
const validStates = new Set(['none', 'trial', 'committed', 'rolled_back', 'recovery_required', 'awaiting_group_exit', 'decided']);
if (typeof st !== 'string' || !validStates.has(st)) fail('invalid state');
if (sv.val === 2 && !['trial', 'awaiting_group_exit', 'recovery_required', 'decided'].includes(st)) fail('invalid schema_version 2 state');
if (sv.val === 1 && st === 'decided') fail('decided requires schema_version 2');
const outcome = root.outcome === undefined ? '' : root.outcome;
if ((st === 'decided' && !['commit', 'rollback'].includes(outcome)) || (st !== 'decided' && outcome !== '')) fail('invalid outcome');
const pgid = root.pending_supervisor_pgid === undefined ? 0 : root.pending_supervisor_pgid.val;
if ((st === 'awaiting_group_exit' && pgid <= 1) || (st !== 'awaiting_group_exit' && pgid !== 0)) fail('invalid pending_supervisor_pgid');
const active = Object.prototype.hasOwnProperty.call(root, 'active_slot') ? root.active_slot : '';
const prev = Object.prototype.hasOwnProperty.call(root, 'previous_slot') ? root.previous_slot : '';
const lastRb = Object.prototype.hasOwnProperty.call(root, 'last_rolled_back_slot') ? root.last_rolled_back_slot : '';
if (active !== '' && !isValidCanonicalSlotVersion(active)) fail('invalid active_slot: ' + active);
if (prev !== '' && !isValidCanonicalSlotVersion(prev)) fail('invalid previous_slot: ' + prev);
if (lastRb !== '' && !isValidCanonicalSlotVersion(lastRb)) fail('invalid last_rolled_back_slot: ' + lastRb);
if ((['trial', 'committed', 'recovery_required', 'awaiting_group_exit'].includes(st) || (st === 'decided' && outcome === 'commit')) && active === '') fail('active_slot required');
if (st === 'none' && active !== '') fail('active_slot must be empty for none');
const snap = Object.prototype.hasOwnProperty.call(root, 'snapshot_dir') ? root.snapshot_dir : '';
process.stdout.write('1:' + st + '\n2:' + active + '\n3:' + snap + '\n');
JS
    return $?
  else
    echo "Refusing upgrade: strict JSON parser unavailable (requires python3 or node) to validate ${json_file}." >&2
    return 1
  fi
}

_parse_provenance_version_strict() {
  local json_file="$1"
  if [ -L "${json_file}" ] || [ ! -f "${json_file}" ] || [ ! -r "${json_file}" ]; then
    echo "Strict JSON parse failed: unreadable or non-regular file ${json_file}" >&2
    return 1
  fi
  if command -v python3 >/dev/null 2>&1; then
    python3 - "${json_file}" <<'PY'
import json, os, re, stat, sys

MAX_PROVENANCE_BYTES = 256 * 1024
CORE_RE = re.compile(r"^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$", re.ASCII)
IDENT_RE = re.compile(r"^[0-9A-Za-z-]+$", re.ASCII)
DIGITS_RE = re.compile(r"^[0-9]+$", re.ASCII)
NON_SEMVER_LABEL_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._+-]*$", re.ASCII)

def is_valid_ident_list(raw, reject_numeric_leading_zero):
    if not raw:
        return False
    parts = raw.split(".")
    for p in parts:
        if not p or not IDENT_RE.match(p):
            return False
        if reject_numeric_leading_zero and DIGITS_RE.match(p) and len(p) > 1 and p[0] == "0":
            return False
    return True

def is_valid_semver_v2(raw):
    if not raw or len(raw) > 128:
        return False
    body = raw[1:] if raw[0] == "v" else raw
    if not body:
        return False
    if "+" in body:
        body, build_meta = body.split("+", 1)
        if not is_valid_ident_list(build_meta, False):
            return False
    if "-" in body:
        body, pre = body.split("-", 1)
        if not is_valid_ident_list(pre, True):
            return False
    return bool(CORE_RE.match(body))

def is_valid_non_semver_build_label(raw):
    if not raw or len(raw) > 128 or raw.lower() == "unknown":
        return False
    if "0" <= raw[0] <= "9":
        return False
    if raw[0] in ("v", "V") and len(raw) > 1 and ("0" <= raw[1] <= "9"):
        return False
    return bool(NON_SEMVER_LABEL_RE.match(raw))

def no_dup_pairs_ci(pairs):
    obj = {}
    seen_lower = set()
    for k, v in pairs:
        kl = k.lower()
        if kl in seen_lower:
            raise ValueError("duplicate JSON key: " + k)
        seen_lower.add(kl)
        obj[k] = v
    return obj

def reject_const(val):
    raise ValueError("invalid JSON constant: " + val)

try:
    path = sys.argv[1]
    st_info = os.lstat(path)
    if not stat.S_ISREG(st_info.st_mode):
        raise ValueError("provenance.json must be a regular non-symlink file")
    if st_info.st_size > MAX_PROVENANCE_BYTES:
        raise ValueError("provenance.json exceeds maximum size")
    with open(path, "rb") as fh:
        raw_bytes = fh.read(MAX_PROVENANCE_BYTES + 1)
    if len(raw_bytes) > MAX_PROVENANCE_BYTES:
        raise ValueError("provenance.json exceeds maximum size")
    raw = raw_bytes.decode("utf-8")
    doc = json.loads(raw, object_pairs_hook=no_dup_pairs_ci, parse_constant=reject_const)
    if not isinstance(doc, dict):
        raise ValueError("root must be JSON object")
    if "version" not in doc:
        raise ValueError("missing canonical version field")
    ver = doc["version"]
    if type(ver) is not str or ver == "":
        raise ValueError("version must be a non-empty string")
    if any(ord(ch) < 0x20 or ord(ch) == 0x7F for ch in ver):
        raise ValueError("control character in provenance version")
    trimmed = ver.strip()
    if not is_valid_semver_v2(trimmed) and not is_valid_non_semver_build_label(trimmed):
        raise ValueError("invalid provenance version: " + ver)
    sys.stdout.write(trimmed + "\n")
except Exception as exc:
    sys.stderr.write("provenance.json validation failed: " + str(exc) + "\n")
    sys.exit(1)
PY
    return $?
  elif command -v node >/dev/null 2>&1; then
    node - "${json_file}" <<'JS'
const fs = require('fs');
const MAX_PROVENANCE_BYTES = 256 * 1024;
const CORE_RE = /^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$/;
const IDENT_RE = /^[0-9A-Za-z-]+$/;
const DIGITS_RE = /^[0-9]+$/;
const NON_SEMVER_LABEL_RE = /^[A-Za-z0-9][A-Za-z0-9._+-]*$/;
function fail(msg) {
  process.stderr.write('provenance.json validation failed: ' + msg + '\n');
  process.exit(1);
}
function isValidIdentList(raw, rejectNumericLeadingZero) {
  if (!raw) return false;
  for (const p of raw.split('.')) {
    if (!p || !IDENT_RE.test(p)) return false;
    if (rejectNumericLeadingZero && DIGITS_RE.test(p) && p.length > 1 && p[0] === '0') return false;
  }
  return true;
}
function isValidSemVerV2(raw) {
  if (!raw || raw.length > 128) return false;
  let body = raw[0] === 'v' ? raw.slice(1) : raw;
  if (!body) return false;
  const plusIdx = body.indexOf('+');
  if (plusIdx >= 0) {
    const buildMeta = body.slice(plusIdx + 1);
    body = body.slice(0, plusIdx);
    if (!isValidIdentList(buildMeta, false)) return false;
  }
  const dashIdx = body.indexOf('-');
  if (dashIdx >= 0) {
    const pre = body.slice(dashIdx + 1);
    body = body.slice(0, dashIdx);
    if (!isValidIdentList(pre, true)) return false;
  }
  return CORE_RE.test(body);
}
function isValidNonSemVerBuildLabel(raw) {
  if (!raw || raw.length > 128 || raw.toLowerCase() === 'unknown') return false;
  if (raw[0] >= '0' && raw[0] <= '9') return false;
  if ((raw[0] === 'v' || raw[0] === 'V') && raw.length > 1 && raw[1] >= '0' && raw[1] <= '9') return false;
  return NON_SEMVER_LABEL_RE.test(raw);
}
let stInfo;
try { stInfo = fs.lstatSync(process.argv[2]); } catch (e) { fail('lstat failed: ' + e.message); }
if (!stInfo.isFile() || stInfo.isSymbolicLink()) fail('provenance.json must be a regular non-symlink file');
if (stInfo.size > MAX_PROVENANCE_BYTES) fail('provenance.json exceeds maximum size');
let rawBuf;
try { rawBuf = fs.readFileSync(process.argv[2]); } catch (e) { fail('read failed: ' + e.message); }
if (rawBuf.length > MAX_PROVENANCE_BYTES) fail('provenance.json exceeds maximum size');
const src = rawBuf.toString('utf8');
let i = 0;
const n = src.length;
let depth = 0;
function ws() {
  while (i < n && (src[i] === ' ' || src[i] === '\t' || src[i] === '\r' || src[i] === '\n')) i++;
}
function parseString() {
  if (src[i] !== '"') fail('expected string');
  i++;
  let out = '';
  while (i < n) {
    const ch = src[i++];
    if (ch === '"') return out;
    const code = ch.charCodeAt(0);
    if (code < 0x20) fail('unescaped control char');
    if (ch === '\\') {
      if (i >= n) fail('unterminated escape');
      const e = src[i++];
      if (e === '"' || e === '\\' || e === '/') out += e;
      else if (e === 'b') out += '\b';
      else if (e === 'f') out += '\f';
      else if (e === 'n') out += '\n';
      else if (e === 'r') out += '\r';
      else if (e === 't') out += '\t';
      else if (e === 'u') {
        const hex = src.slice(i, i + 4);
        if (!/^[0-9a-fA-F]{4}$/.test(hex)) fail('invalid unicode escape');
        i += 4;
        out += String.fromCharCode(parseInt(hex, 16));
      } else {
        fail('invalid escape');
      }
    } else {
      out += ch;
    }
  }
  fail('unterminated string');
}
function parseNumber() {
  const start = i;
  if (src[i] === '-') i++;
  if (i >= n) fail('invalid number');
  if (src[i] === '0') i++;
  else if (src[i] >= '1' && src[i] <= '9') { while (i < n && src[i] >= '0' && src[i] <= '9') i++; }
  else fail('invalid number');
  if (i < n && src[i] === '.') {
    i++;
    if (i >= n || src[i] < '0' || src[i] > '9') fail('invalid fraction');
    while (i < n && src[i] >= '0' && src[i] <= '9') i++;
  }
  if (i < n && (src[i] === 'e' || src[i] === 'E')) {
    i++;
    if (i < n && (src[i] === '+' || src[i] === '-')) i++;
    if (i >= n || src[i] < '0' || src[i] > '9') fail('invalid exponent');
    while (i < n && src[i] >= '0' && src[i] <= '9') i++;
  }
  if (!Number.isFinite(Number(src.slice(start, i)))) fail('non-finite number');
  return 0;
}
function parseArray() {
  if (++depth > 64) fail('nesting too deep');
  i++; ws();
  const arr = [];
  if (i < n && src[i] === ']') { i++; depth--; return arr; }
  while (true) {
    arr.push(parseValue());
    ws();
    if (i < n && src[i] === ',') { i++; ws(); continue; }
    if (i < n && src[i] === ']') { i++; depth--; return arr; }
    fail('expected , or ]');
  }
}
function parseObject() {
  if (++depth > 64) fail('nesting too deep');
  i++; ws();
  const obj = Object.create(null);
  const seenLower = new Set();
  if (i < n && src[i] === '}') { i++; depth--; return obj; }
  while (true) {
    ws();
    if (src[i] !== '"') fail('expected key');
    const k = parseString();
    const kl = k.toLowerCase();
    if (seenLower.has(kl)) fail('duplicate JSON key: ' + k);
    seenLower.add(kl);
    ws();
    if (src[i] !== ':') fail('expected :');
    i++;
    obj[k] = parseValue();
    ws();
    if (i < n && src[i] === ',') { i++; continue; }
    if (i < n && src[i] === '}') { i++; depth--; return obj; }
    fail('expected , or }');
  }
}
function parseValue() {
  ws();
  if (i >= n) fail('unexpected end of JSON');
  const ch = src[i];
  if (ch === '{') return parseObject();
  if (ch === '[') return parseArray();
  if (ch === '"') return parseString();
  if (ch === '-' || (ch >= '0' && ch <= '9')) return parseNumber();
  if (src.startsWith('true', i)) { i += 4; return true; }
  if (src.startsWith('false', i)) { i += 5; return false; }
  if (src.startsWith('null', i)) { i += 4; return null; }
  fail('unexpected token');
}
const root = parseValue();
ws();
if (i !== n) fail('trailing bytes after JSON document');
if (!root || typeof root !== 'object' || Array.isArray(root)) fail('root must be JSON object');
if (!Object.prototype.hasOwnProperty.call(root, 'version')) fail('missing canonical version field');
const ver = root.version;
if (typeof ver !== 'string' || ver === '' || /[\x00-\x1f\x7f]/.test(ver)) fail('invalid version');
const trimmed = ver.trim();
if (!isValidSemVerV2(trimmed) && !isValidNonSemVerBuildLabel(trimmed)) fail('invalid provenance version: ' + ver);
process.stdout.write(trimmed + '\n');
JS
    return $?
  else
    echo "Refusing upgrade: strict JSON parser unavailable (requires python3 or node) to validate ${json_file}." >&2
    return 1
  fi
}

_verify_trusted_slots_dir() {
  local target_dir="$1"
  if [ -L "${target_dir}" ] || [ ! -d "${target_dir}" ]; then
    return 1
  fi
  if command -v python3 >/dev/null 2>&1; then
    python3 - "${target_dir}" <<'PY'
import os, stat, sys
try:
    st = os.lstat(sys.argv[1])
    if not stat.S_ISDIR(st.st_mode):
        sys.exit(1)
    euid = os.geteuid()
    if st.st_uid != euid:
        sys.exit(1)
    if euid == 0 and st.st_gid != 0:
        sys.exit(1)
    if (stat.S_IMODE(st.st_mode) & 0o022) != 0:
        sys.exit(1)
    sys.exit(0)
except Exception:
    sys.exit(1)
PY
    return $?
  elif command -v node >/dev/null 2>&1; then
    node - "${target_dir}" <<'JS'
const fs = require('fs');
try {
  const st = fs.lstatSync(process.argv[2]);
  if (!st.isDirectory() || st.isSymbolicLink()) process.exit(1);
  const euid = typeof process.geteuid === 'function' ? process.geteuid() : 0;
  if (st.uid !== euid) process.exit(1);
  if (euid === 0 && st.gid !== 0) process.exit(1);
  if ((st.mode & 0o022) !== 0) process.exit(1);
  process.exit(0);
} catch {
  process.exit(1);
}
JS
    return $?
  fi
  local st_out="" st_uid="" st_gid="" st_mode=""
  if st_out="$(stat -c '%u %g %a' "${target_dir}" 2>/dev/null)"; then
    :
  elif st_out="$(stat -f '%u %g %Lp' "${target_dir}" 2>/dev/null)"; then
    :
  else
    return 1
  fi
  read -r st_uid st_gid st_mode <<<"${st_out}"
  local expected_uid
  expected_uid="$(id -u)"
  [ "${st_uid}" = "${expected_uid}" ] || return 1
  if [ "${expected_uid}" -eq 0 ] && [ "${st_gid}" != "0" ]; then
    return 1
  fi
  case "${st_mode}" in
    '' | *[!0-7]*) return 1 ;;
  esac
  if [ $(( 8#${st_mode} & 8#022 )) -ne 0 ]; then
    return 1
  fi
  return 0
}

_read_parsed_slot_state_lines() {
  local payload="$1"
  local line1="" line2="" line3=""
  {
    IFS= read -r line1 || true
    IFS= read -r line2 || true
    IFS= read -r line3 || true
  } <<EOF
${payload}
EOF
  _parsed_slot_state="${line1#1:}"
  _parsed_active_slot="${line2#2:}"
  _parsed_snapshot_dir="${line3#3:}"
}

_check_bash_slot_state() {
  if [ "$#" -ne 4 ]; then
    echo "Refusing Bash launcher: invalid slot-state check arguments." >&2
    return 1
  fi
  # The launcher's shell paths are not whitespace-trimmed. Do not let the
  # upgrade resolver normalize a different path or hide a symlink behind '..'.
  local path_arg
  for path_arg in "$2" "$3" "$4"; do
    if [ "${path_arg}" != "$(_trim_ws "${path_arg}")" ]; then
      echo "Refusing Bash launcher: unsafe whitespace in runtime path." >&2
      return 1
    fi
    case "/${path_arg}/" in
      */../*) echo "Refusing Bash launcher: unsafe runtime path component '..'." >&2; return 1 ;;
    esac
  done
  # A relative journal can resolve via a symlink before Bash takes dirname,
  # while the slot resolver takes dirname first. Never check a different root.
  if [ -n "$4" ] && [[ "$4" != /* ]]; then
    echo "Refusing Bash launcher: CPAMP_RUNTIME_JOURNAL_PATH must be absolute." >&2
    return 1
  fi
  _resolve_canonical_runtime_root "$1" "$2" "$3" "$4" || return 1
  if [ ! -e "${_eff_slot_state_file}" ] && [ ! -L "${_eff_slot_state_file}" ]; then
    return 0
  fi
  local payload _parsed_slot_state="" _parsed_active_slot="" _parsed_snapshot_dir=""
  if ! payload="$(_parse_slot_state_json_strict "${_eff_slot_state_file}")"; then
    echo "Refusing Bash launcher: invalid slot-state.json at ${_eff_slot_state_file}." >&2
    return 1
  fi
  _read_parsed_slot_state_lines "${payload}"
  case "${_parsed_slot_state}" in
    none|rolled_back)
      if [ -z "${_parsed_active_slot}" ]; then return 0; fi
      ;;
  esac
  echo "Refusing Bash launcher: slot-state.json has state ${_parsed_slot_state} or an active slot." >&2
  return 1
}

_check_upgrade_slot_state_preflight() {
  local target_home="$1"
  local eff_data_dir="$2"
  local eff_runtime_data_dir="$3"
  local eff_journal_path="$4"
  local staged_provenance_file="$5"
  local phase="${6:-pre_stop}"
  local phase_note
  phase_note="$(_upgrade_refusal_phase_note "${phase}")"

  if ! _resolve_canonical_runtime_root \
    "${target_home}" \
    "${eff_data_dir}" \
    "${eff_runtime_data_dir}" \
    "${eff_journal_path}" \
    "${phase}"; then
    exit 1
  fi
  local eff_slot_state_file="${_eff_slot_state_file}"

  if [ ! -e "${eff_slot_state_file}" ] && [ ! -L "${eff_slot_state_file}" ]; then
    if [ "${phase}" = "pre_stop" ] && _has_strict_json_parser; then
      if ! _parse_provenance_version_strict "${staged_provenance_file}" >/dev/null; then
        echo "Refusing upgrade: malformed or invalid staged provenance.json at ${staged_provenance_file} (${phase_note})." >&2
        exit 1
      fi
    fi
    return 0
  fi

  local parsed_payload="" staged_bundle_version=""
  if ! parsed_payload="$(_parse_slot_state_json_strict "${eff_slot_state_file}")"; then
    echo "Refusing upgrade: malformed or invalid slot-state.json at ${eff_slot_state_file} (${phase_note}). Inspect or repair ${eff_slot_state_file} before retrying." >&2
    exit 1
  fi
  local _parsed_slot_state="" _parsed_active_slot="" _parsed_snapshot_dir=""
  _read_parsed_slot_state_lines "${parsed_payload}"
  local prev_slot_state="${_parsed_slot_state}"
  local prev_active_slot="${_parsed_active_slot}"
  local prev_snapshot_dir="${_parsed_snapshot_dir}"

  if ! staged_bundle_version="$(_parse_provenance_version_strict "${staged_provenance_file}")"; then
    echo "Refusing upgrade: malformed or invalid staged provenance.json at ${staged_provenance_file} (${phase_note})." >&2
    exit 1
  fi

  local restore_guidance=""
  if [ -n "${prev_snapshot_dir}" ]; then
    if [[ "${prev_snapshot_dir}" =~ ^[A-Za-z0-9_./:@=-]+$ ]]; then
      restore_guidance="cpamp restore-pre-migrate --snapshot-dir ${prev_snapshot_dir} --confirm"
    else
      # Bash 3.2 cannot reliably parse inline single-quote escapes inside
      # ${var//pat/rep}; hold the pattern and replacement in variables.
      local sq="'" sq_rep="'\\''"
      local quoted_snap="${prev_snapshot_dir//${sq}/${sq_rep}}"
      restore_guidance="cpamp restore-pre-migrate --snapshot-dir '${quoted_snap}' --confirm"
    fi
  else
    restore_guidance="inspect ${eff_slot_state_file} and data directory state (or run 'cpamp restore-pre-migrate --latest --confirm' if a pre-migration snapshot exists)"
  fi

  case "${prev_slot_state}" in
    decided)
      echo "Refusing upgrade: slot transaction is decided but not yet published (${phase_note}). Stop the service, then run cpampctl recover-slot --confirm-stopped with a compatible launcher; do not restore a snapshot." >&2
      exit 1
      ;;
    awaiting_group_exit)
      echo "Refusing upgrade: slot transaction is awaiting_group_exit (${phase_note}). Stop the service, ensure the old process group is gone, then run cpampctl recover-slot --confirm-stopped with a compatible launcher." >&2
      exit 1
      ;;
    recovery_required)
      echo "Refusing upgrade: slot-state.json is in recovery_required for slot ${prev_active_slot:-<unknown>} (${phase_note}). Preserving slot-state.json, slots/, and snapshot untouched. Stop the service and run cpampctl recover-slot --confirm-stopped with a compatible launcher; do not restore snapshots manually unless recovery instructions require it (${restore_guidance})." >&2
      exit 1
      ;;
    trial)
      # Unfinished trial: refuse unconditionally, regardless of whether the
      # staged bundle version is below, equal to, above, empty, or non-SemVer
      # relative to active_slot. A full-package upgrade must never stop an
      # active trial or overwrite its base rollback target.
      echo "Refusing upgrade: unfinished slot trial ${prev_active_slot:-<unknown>} cannot be silently reset, pruned, or interrupted by full-package upgrade (staged bundle version ${staged_bundle_version:-<unknown>}; ${phase_note}). Preserving slot-state.json, slots/, and snapshot untouched. Stop the service and run cpampctl recover-slot --confirm-stopped with a compatible launcher; manual snapshot restore only if recovery instructions require it: ${restore_guidance}" >&2
      exit 1
      ;;
    none|committed|rolled_back)
      ;;
    *)
      echo "Refusing upgrade: unrecognized or corrupt state '${prev_slot_state}' in ${eff_slot_state_file} (${phase_note}); refusing to silently reset slot-state.json. Inspect or repair ${eff_slot_state_file} before retrying." >&2
      exit 1
      ;;
  esac
}

_check_upgrade_slot_state_preflight_all() {
  local target_home="$1"
  local eff_data_dir="$2"
  local eff_runtime_data_dir="$3"
  local eff_journal_path="$4"
  local inst_data_dir="$5"
  local inst_runtime_data_dir="$6"
  local inst_journal_path="$7"
  local staged_provenance_file="$8"
  local phase="${9:-pre_stop}"

  _check_upgrade_slot_state_preflight \
    "${target_home}" \
    "${eff_data_dir}" \
    "${eff_runtime_data_dir}" \
    "${eff_journal_path}" \
    "${staged_provenance_file}" \
    "${phase}"
  local primary_runtime_root="${_eff_runtime_root}"
  local inst_runtime_root=""

  if [ -n "${inst_data_dir}" ] || [ -n "${inst_runtime_data_dir}" ] || [ -n "${inst_journal_path}" ]; then
    if ! _resolve_canonical_runtime_root \
      "${target_home}" \
      "${inst_data_dir:-"${target_home}/data"}" \
      "${inst_runtime_data_dir}" \
      "${inst_journal_path}" \
      "${phase}"; then
      exit 1
    fi
    inst_runtime_root="${_eff_runtime_root}"
    if [ "${inst_runtime_root}" != "${primary_runtime_root}" ]; then
      _check_upgrade_slot_state_preflight \
        "${target_home}" \
        "${inst_data_dir:-"${target_home}/data"}" \
        "${inst_runtime_data_dir}" \
        "${inst_journal_path}" \
        "${staged_provenance_file}" \
        "${phase}"
    fi
  fi

  # Always also check the installation's default runtime root
  # (${target_home}/data/runtime) whenever it differs from the caller-effective
  # and installed-unit runtime roots (including portable installs with no
  # systemd unit or parsed env).
  local default_data_dir="${target_home}/data"
  if ! _resolve_canonical_runtime_root \
    "${target_home}" \
    "${default_data_dir}" \
    "" \
    "" \
    "${phase}"; then
    exit 1
  fi
  local default_runtime_root="${_eff_runtime_root}"
  if [ "${default_runtime_root}" != "${primary_runtime_root}" ] &&
    [ "${default_runtime_root}" != "${inst_runtime_root}" ]; then
    _check_upgrade_slot_state_preflight \
      "${target_home}" \
      "${default_data_dir}" \
      "" \
      "" \
      "${staged_provenance_file}" \
      "${phase}"
  fi
}
_systemd_unit_state=""
_systemd_load_state=""
_systemd_active_state=""
_systemd_sub_state=""

_try_inspect_systemd_unit_state() {
  local sbin="$1"
  local sname="$2"
  local out="" rc=0 is_active_rc=0
  local parsed_lines=()
  local raw_l extra_idx
  local load_state active_state sub_state
  local restore_errexit=0

  case "$-" in *e*) restore_errexit=1 ;; esac

  _systemd_unit_state="unknown"
  _systemd_load_state=""
  _systemd_active_state=""
  _systemd_sub_state=""

  set +e
  out="$("${sbin}" show -p LoadState,ActiveState,SubState --value "${sname}" 2>&1)"
  rc=$?
  [ "${restore_errexit}" -eq 1 ] && set -e
  if [ "${rc}" -ne 0 ]; then
    echo "Failed to query systemd state for ${sname}: ${out}" >&2
    return 1
  fi

  while IFS= read -r raw_l || [ -n "${raw_l}" ]; do
    raw_l="${raw_l%$'\r'}"
    raw_l="${raw_l#"${raw_l%%[![:space:]]*}"}"
    raw_l="${raw_l%"${raw_l##*[![:space:]]}"}"
    parsed_lines+=("${raw_l}")
  done <<<"${out}"

  if [ "${#parsed_lines[@]}" -lt 3 ] ||
    [ -z "${parsed_lines[0]}" ] ||
    [ -z "${parsed_lines[1]}" ] ||
    [ -z "${parsed_lines[2]}" ]; then
    echo "Failed to query systemd state for ${sname}: unexpected systemctl show output: ${out}" >&2
    return 1
  fi
  extra_idx=3
  while [ "${extra_idx}" -lt "${#parsed_lines[@]}" ]; do
    if [ -n "${parsed_lines[${extra_idx}]}" ]; then
      echo "Failed to query systemd state for ${sname}: unexpected extra output from systemctl show" >&2
      return 1
    fi
    extra_idx=$((extra_idx + 1))
  done

  load_state="${parsed_lines[0]}"
  active_state="${parsed_lines[1]}"
  sub_state="${parsed_lines[2]}"
  _systemd_load_state="${load_state}"
  _systemd_active_state="${active_state}"
  _systemd_sub_state="${sub_state}"

  set +e
  "${sbin}" is-active --quiet "${sname}" >/dev/null 2>&1
  is_active_rc=$?
  [ "${restore_errexit}" -eq 1 ] && set -e

  if [ "${load_state}" = "not-found" ]; then
    if [ "${is_active_rc}" -eq 0 ]; then
      _systemd_unit_state="busy"
      return 0
    fi
    _systemd_unit_state="stopped"
    return 0
  fi

  if [ "${is_active_rc}" -eq 0 ]; then
    _systemd_unit_state="busy"
    return 0
  fi

  if [ "${active_state}" = "inactive" ] && [ "${sub_state}" = "dead" ]; then
    _systemd_unit_state="stopped"
    return 0
  fi

  if [ "${active_state}" = "failed" ] && [ "${sub_state}" != "auto-restart" ] && [ "${sub_state}" != "activating" ]; then
    _systemd_unit_state="stopped"
    return 0
  fi

  _systemd_unit_state="busy"
  return 0
}

inspect_systemd_unit_state() {
  if ! _try_inspect_systemd_unit_state "$1" "$2"; then
    exit 1
  fi
}

systemctl_unit_is_active_healthy() {
  local sbin="$1"
  local sname="$2"
  local out="" rc=0 is_active_rc=0
  local parsed_lines=()
  local raw_l extra_idx
  local restore_errexit=0

  case "$-" in *e*) restore_errexit=1 ;; esac

  set +e
  "${sbin}" is-active --quiet "${sname}" >/dev/null 2>&1
  is_active_rc=$?
  out="$("${sbin}" show -p LoadState,ActiveState,SubState --value "${sname}" 2>&1)"
  rc=$?
  [ "${restore_errexit}" -eq 1 ] && set -e
  if [ "${is_active_rc}" -ne 0 ] || [ "${rc}" -ne 0 ]; then
    return 1
  fi

  while IFS= read -r raw_l || [ -n "${raw_l}" ]; do
    raw_l="${raw_l%$'\r'}"
    raw_l="${raw_l#"${raw_l%%[![:space:]]*}"}"
    raw_l="${raw_l%"${raw_l##*[![:space:]]}"}"
    parsed_lines+=("${raw_l}")
  done <<<"${out}"

  if [ "${#parsed_lines[@]}" -lt 3 ]; then
    return 1
  fi
  extra_idx=3
  while [ "${extra_idx}" -lt "${#parsed_lines[@]}" ]; do
    if [ -n "${parsed_lines[${extra_idx}]}" ]; then
      return 1
    fi
    extra_idx=$((extra_idx + 1))
  done

  [ "${parsed_lines[0]}" = "loaded" ] &&
    [ "${parsed_lines[1]}" = "active" ] &&
    [ "${parsed_lines[2]}" = "running" ]
}

wait_for_systemd_unit_ready() {
  local sbin="$1"
  local sname="$2"
  local target_run_dir="$3"
  local startup_timeout="${CPAMP_STARTUP_TIMEOUT_SEC:-30}"
  if ! [[ "${startup_timeout}" =~ ^[1-9][0-9]*$ ]]; then
    startup_timeout=30
  fi
  local max_ticks=$((startup_timeout * 10))
  local tick=0

  while [ "${tick}" -lt "${max_ticks}" ]; do
    if ! systemctl_unit_is_active_healthy "${sbin}" "${sname}"; then
      return 1
    fi
    if [ -f "${target_run_dir}/launcher.ready" ] && [ ! -L "${target_run_dir}/launcher.ready" ] &&
      (child_pid_if_active "${target_run_dir}/runtime-supervisor.pid") >/dev/null 2>&1 &&
      (child_pid_if_active "${target_run_dir}/manager.pid") >/dev/null 2>&1 &&
      (child_pid_if_active "${target_run_dir}/ingress.pid") >/dev/null 2>&1; then
      if systemctl_unit_is_active_healthy "${sbin}" "${sname}"; then
        return 0
      fi
      return 1
    fi
    sleep 0.1
    tick=$((tick + 1))
  done

  return 1
}

verify_staged_release_dir() {
  local sdir="$1"
  local sym entry req_rel req_abs mode

  sym="$(find "${sdir}" -type l -print 2>/dev/null | sed -n '1p')"
  if [ -n "${sym}" ]; then
    echo "Staged release verification failed: refusing symlink ${sym}" >&2
    exit 1
  fi

  local bin_count=0
  for entry in "${sdir}/bin/"*; do
    [ -e "${entry}" ] || continue
    if [ -L "${entry}" ] || [ ! -f "${entry}" ] || [ ! -x "${entry}" ]; then
      echo "Staged release verification failed: ${entry} must be a regular non-symlink executable" >&2
      exit 1
    fi
    mode="$(path_mode "${entry}")"
    if is_group_or_world_writable_mode "${mode}"; then
      echo "Staged release verification failed: ${entry} must not be group- or world-writable (mode ${mode})" >&2
      exit 1
    fi
    bin_count=$((bin_count + 1))
  done
  if [ "${bin_count}" -lt 5 ]; then
    echo "Staged release verification failed: incomplete bin directory in ${sdir}" >&2
    exit 1
  fi

  for req_rel in \
    bin/cpamp \
    bin/cpamp-ingress \
    bin/cpamp-runtime-supervisor \
    bin/cli-proxy-api \
    bin/cpamp-native-launcher \
    cpamp-native-launcher \
    cpampctl; do
    req_abs="${sdir}/${req_rel}"
    if [ -L "${req_abs}" ] || [ ! -f "${req_abs}" ] || [ ! -x "${req_abs}" ]; then
      echo "Staged release verification failed: ${req_rel} must be a regular non-symlink executable" >&2
      exit 1
    fi
    mode="$(path_mode "${req_abs}")"
    if is_group_or_world_writable_mode "${mode}"; then
      echo "Staged release verification failed: ${req_rel} must not be group- or world-writable (mode ${mode})" >&2
      exit 1
    fi
  done

  for req_rel in \
    cpamp.service \
    share/cpamp/provenance.json \
    share/cpamp/runtime/seed-lineage.json; do
    req_abs="${sdir}/${req_rel}"
    if [ -L "${req_abs}" ] || [ ! -f "${req_abs}" ] || [ ! -r "${req_abs}" ]; then
      echo "Staged release verification failed: ${req_rel} must be a regular readable non-symlink file" >&2
      exit 1
    fi
    if [ -x "${req_abs}" ]; then
      echo "Staged release verification failed: ${req_rel} must not have executable bits" >&2
      exit 1
    fi
    mode="$(path_mode "${req_abs}")"
    if is_group_or_world_writable_mode "${mode}"; then
      echo "Staged release verification failed: ${req_rel} must not be group- or world-writable (mode ${mode})" >&2
      exit 1
    fi
  done
}

upgrade_app() {
  local unit_dir="${CPAMP_SYSTEMD_DIR:-/etc/systemd/system}"
  local service_name="${CPAMP_SERVICE_NAME:-cpamp.service}"
  local skip_systemctl="${CPAMP_SKIP_SYSTEMCTL:-0}"
  local no_restart="0"
  local raw_target_home="/opt/cpamp"
  local target_home

  while [ "$#" -gt 0 ]; do
    case "$1" in
      --home)
        [ "$#" -ge 2 ] || { echo "Missing value for --home" >&2; exit 1; }
        raw_target_home="$2"
        shift 2
        ;;
      --service-name)
        [ "$#" -ge 2 ] || { echo "Missing value for --service-name" >&2; exit 1; }
        service_name="$2"
        shift 2
        ;;
      --unit-dir)
        [ "$#" -ge 2 ] || { echo "Missing value for --unit-dir" >&2; exit 1; }
        unit_dir="$2"
        shift 2
        ;;
      --no-systemctl)
        skip_systemctl="1"
        shift
        ;;
      --no-restart)
        no_restart="1"
        shift
        ;;
      *)
        echo "Unknown upgrade option: $1" >&2
        exit 1
        ;;
    esac
  done

  if [ "$(id -u)" -ne 0 ] && [ "${CPAMP_TEST_ALLOW_NON_ROOT_UPGRADE:-0}" != "1" ]; then
    echo "Refusing to run upgrade without root privileges; re-run via sudo (e.g. sudo $0 upgrade --home ${raw_target_home})." >&2
    exit 1
  fi

  case "${service_name}" in
    *.service) ;;
    *) service_name="${service_name}.service" ;;
  esac
  require_install_service_name "${service_name}"
  require_absolute_install_path "unit directory" "${unit_dir}"
  while [ "${unit_dir}" != "/" ] && [ "${unit_dir%/}" != "${unit_dir}" ]; do
    unit_dir="${unit_dir%/}"
  done
  require_install_home "${raw_target_home}"
  while [ "${raw_target_home}" != "/" ] && [ "${raw_target_home%/}" != "${raw_target_home}" ]; do
    raw_target_home="${raw_target_home%/}"
  done
  if [ "${raw_target_home}" = "/" ]; then
    echo "Refusing to upgrade with install home set to /" >&2
    exit 1
  fi
  case "${raw_target_home}/" in
    *//* | */./* | */../*)
      echo "Refusing unsafe target home path with unexpected components: ${raw_target_home}" >&2
      exit 1
      ;;
  esac
  if [ -L "${raw_target_home}" ] || [ ! -d "${raw_target_home}" ]; then
    echo "Target installation directory does not exist or is a symlink: ${raw_target_home}" >&2
    exit 1
  fi

  target_home="$(resolve_path "${raw_target_home}")"
  while [ "${target_home}" != "/" ] && [ "${target_home%/}" != "${target_home}" ]; do
    target_home="${target_home%/}"
  done
  require_install_home "${target_home}"
  if [ "${target_home}" = "/" ] || [ -L "${target_home}" ] || [ ! -d "${target_home}" ]; then
    echo "Target installation directory does not exist or is a symlink: ${target_home}" >&2
    exit 1
  fi
  case "${target_home}/" in
    *//* | */./* | */../*)
      echo "Refusing unsafe resolved target home path: ${target_home}" >&2
      exit 1
      ;;
  esac
  case "${target_home}" in
    / | /bin | /boot | /dev | /etc | /lib | /lib64 | /opt | /proc | /sbin | /sys | /tmp | /usr | /var)
      echo "Refusing upgrade into system directory: ${target_home}" >&2
      exit 1
      ;;
  esac

  local check_prefix="" seg saved_ifs="${IFS}"
  IFS='/'
  for seg in ${target_home#/}; do
    if [ -z "${seg}" ] || [ "${seg}" = "." ] || [ "${seg}" = ".." ]; then
      IFS="${saved_ifs}"
      echo "Refusing unexpected path component (${seg}) in ${target_home}" >&2
      exit 1
    fi
    check_prefix="${check_prefix}/${seg}"
    if [ -L "${check_prefix}" ] || [ ! -d "${check_prefix}" ]; then
      IFS="${saved_ifs}"
      echo "Refusing target home with symlink or non-directory component: ${check_prefix}" >&2
      exit 1
    fi
  done
  IFS="${saved_ifs}"

  local has_ctl_marker=0 has_v2_manager=0 has_v2_ingress=0 has_v2_supervisor=0
  if [ -f "${target_home}/cpampctl" ] && [ ! -L "${target_home}/cpampctl" ]; then
    has_ctl_marker=1
  fi
  if [ -d "${target_home}/bin" ] && [ ! -L "${target_home}/bin" ]; then
    if [ -f "${target_home}/bin/cpamp" ] && [ ! -L "${target_home}/bin/cpamp" ]; then
      has_v2_manager=1
    fi
    if [ -f "${target_home}/bin/cpamp-ingress" ] && [ ! -L "${target_home}/bin/cpamp-ingress" ]; then
      has_v2_ingress=1
    fi
    if [ -f "${target_home}/bin/cpamp-runtime-supervisor" ] && [ ! -L "${target_home}/bin/cpamp-runtime-supervisor" ]; then
      has_v2_supervisor=1
    fi
  fi
  if [ "${has_ctl_marker}" -eq 0 ] || [ "${has_v2_manager}" -eq 0 ] ||
    [ "${has_v2_ingress}" -eq 0 ] || [ "${has_v2_supervisor}" -eq 0 ]; then
    if { [ -e "${target_home}/cpa-manager-plus" ] || [ -L "${target_home}/cpa-manager-plus" ] ||
      [ -e "${target_home}/run.sh" ] || [ -L "${target_home}/run.sh" ]; } &&
      { [ "${has_v2_manager}" -eq 0 ] || [ "${has_v2_ingress}" -eq 0 ] || [ "${has_v2_supervisor}" -eq 0 ]; }; then
      echo "Refusing in-place upgrade: ${target_home} appears to be a 1.x Native installation; run the 1.x -> v2 migration workflow instead" >&2
      exit 1
    fi
    echo "Refusing upgrade: ${target_home} does not look like an existing CPAMP Native installation (missing regular non-symlink v2 files in ${target_home})." >&2
    exit 1
  fi

  if [ "$(id -u)" -eq 0 ]; then
    local target_stat target_uid target_gid target_mode
    target_stat="$(path_owner_and_mode "${target_home}")" || {
      echo "Failed to inspect ownership and permissions of ${target_home}" >&2
      exit 1
    }
    IFS=':' read -r target_uid target_gid target_mode <<<"${target_stat}"
    if [ "${target_uid}" != "0" ] || [ "${target_gid}" != "0" ]; then
      echo "Refusing upgrade: ${target_home} must be owned by 0:0 (found ${target_uid}:${target_gid})" >&2
      exit 1
    fi
    if is_group_or_world_writable_mode "${target_mode}"; then
      echo "Refusing upgrade: ${target_home} must not be group- or world-writable (mode ${target_mode})" >&2
      exit 1
    fi
  fi

  local source_dir
  source_dir="$(resolve_path "${script_dir}")"
  case "${source_dir}" in
    "${target_home}" | "${target_home}"/*)
      echo "Refusing upgrade from inside target installation (${source_dir}); extract the new release outside ${target_home} first." >&2
      exit 1
      ;;
  esac
  case "${target_home}" in
    "${source_dir}" | "${source_dir}"/*)
      echo "Refusing upgrade into a subdirectory of the source bundle (${target_home} inside ${source_dir})." >&2
      exit 1
      ;;
  esac

  if [ -L "${unit_dir}" ]; then
    echo "Refusing symlinked unit directory: ${unit_dir}" >&2
    exit 1
  fi
  local unit_path="${unit_dir}/${service_name}"
  local unit_is_masked_symlink=0
  local unit_is_masked_empty=0
  local unit_is_runtime_masked=0
  local unit_is_runtime_masked_symlink=0
  local unit_is_runtime_masked_kind="none"
  local effective_unit_file=""
  local effective_unit_origin="none"
  local effective_runtime_mask_path=""
  local effective_persistent_mask_path=""
  _resolve_effective_systemd_unit "${unit_dir}" "${service_name}"
  if [ "${_eff_unit_shadowed_by_higher}" -eq 1 ]; then
    echo "Refusing upgrade: ${unit_path} is shadowed by ${_eff_unit_shadowed_by_path}" >&2
    exit 1
  fi
  effective_unit_origin="${_eff_unit_origin}"
  case "${_eff_unit_kind}" in
    masked_symlink)
      if [ "${_eff_unit_is_runtime_mask}" -eq 1 ]; then
        unit_is_runtime_masked=1
        unit_is_runtime_masked_symlink=1
        unit_is_runtime_masked_kind="symlink"
        effective_runtime_mask_path="${_eff_unit_path}"
      else
        unit_is_masked_symlink=1
        effective_persistent_mask_path="${_eff_unit_path}"
      fi
      ;;
    masked_empty)
      if [ "${_eff_unit_is_runtime_mask}" -eq 1 ]; then
        unit_is_runtime_masked=1
        unit_is_runtime_masked_symlink=0
        unit_is_runtime_masked_kind="empty"
        effective_runtime_mask_path="${_eff_unit_path}"
      else
        unit_is_masked_empty=1
        effective_persistent_mask_path="${_eff_unit_path}"
      fi
      ;;
    symlink)
      echo "Refusing symlinked systemd unit path: ${_eff_unit_path}" >&2
      exit 1
      ;;
    other)
      echo "Refusing non-regular systemd unit path: ${_eff_unit_path}" >&2
      exit 1
      ;;
    regular)
      effective_unit_file="${_eff_unit_path}"
      ;;
  esac

  local parsed_HTTP_ADDR="" parsed_CPAMP_INGRESS_ADDR="" parsed_USAGE_DATA_DIR=""
  local parsed_CPAMP_DATA_DIR="" parsed_USAGE_DB_PATH=""
  local parsed_CPAMP_DATA_KEY_PATH="" parsed_CPA_MANAGER_DATA_KEY_PATH="" parsed_CPAMP_RUN_DIR=""
  local parsed_CPAMP_LOG_DIR="" parsed_CPAMP_RUNTIME_TOKEN_FILE=""
  local parsed_CPAMP_CPA_EXECUTABLE="" parsed_CPAMP_RUNTIME_ADDR=""
  local parsed_CPAMP_MANAGER_ADDR="" parsed_CPAMP_INGRESS_CONTROL_ADDR=""
  local parsed_CPAMP_RUNTIME_CPA_ADDR="" parsed_CPAMP_CPA_PORT=""
  local parsed_CPAMP_GATEWAY_URL="" parsed_CPA_UPSTREAM_URL=""
  local parsed_CPAMP_DRAIN_TIMEOUT="" parsed_CPAMP_RUNTIME_CPA_UID=""
  local parsed_CPAMP_RUNTIME_CPA_GID="" parsed_CPAMP_CPA_USER=""
  local parsed_CPAMP_RUNTIME_DATA_DIR="" parsed_CPAMP_RUNTIME_JOURNAL_PATH=""
  local parsed_CPAMP_LAUNCHER=""
  local preserved_env_files="" preserved_rw_paths=""
  local merged_env_entries=()
  local merged_env_files=()
  local _preserve_env_files=()
  local _preserve_rw_paths=()

  _set_parsed_unit_var() {
    case "$1" in
      HTTP_ADDR) parsed_HTTP_ADDR="$2" ;;
      CPAMP_INGRESS_ADDR) parsed_CPAMP_INGRESS_ADDR="$2" ;;
      USAGE_DATA_DIR) parsed_USAGE_DATA_DIR="$2" ;;
      CPAMP_DATA_DIR) parsed_CPAMP_DATA_DIR="$2" ;;
      USAGE_DB_PATH) parsed_USAGE_DB_PATH="$2" ;;
      CPAMP_DATA_KEY_PATH) parsed_CPAMP_DATA_KEY_PATH="$2" ;;
      CPA_MANAGER_DATA_KEY_PATH) parsed_CPA_MANAGER_DATA_KEY_PATH="$2" ;;
      CPAMP_RUN_DIR) parsed_CPAMP_RUN_DIR="$2" ;;
      CPAMP_LOG_DIR) parsed_CPAMP_LOG_DIR="$2" ;;
      CPAMP_RUNTIME_TOKEN_FILE) parsed_CPAMP_RUNTIME_TOKEN_FILE="$2" ;;
      CPAMP_CPA_EXECUTABLE) parsed_CPAMP_CPA_EXECUTABLE="$2" ;;
      CPAMP_RUNTIME_ADDR) parsed_CPAMP_RUNTIME_ADDR="$2" ;;
      CPAMP_MANAGER_ADDR) parsed_CPAMP_MANAGER_ADDR="$2" ;;
      CPAMP_INGRESS_CONTROL_ADDR) parsed_CPAMP_INGRESS_CONTROL_ADDR="$2" ;;
      CPAMP_RUNTIME_CPA_ADDR) parsed_CPAMP_RUNTIME_CPA_ADDR="$2" ;;
      CPAMP_CPA_PORT) parsed_CPAMP_CPA_PORT="$2" ;;
      CPAMP_GATEWAY_URL) parsed_CPAMP_GATEWAY_URL="$2" ;;
      CPA_UPSTREAM_URL) parsed_CPA_UPSTREAM_URL="$2" ;;
      CPAMP_DRAIN_TIMEOUT) parsed_CPAMP_DRAIN_TIMEOUT="$2" ;;
      CPAMP_RUNTIME_CPA_UID) parsed_CPAMP_RUNTIME_CPA_UID="$2" ;;
      CPAMP_RUNTIME_CPA_GID) parsed_CPAMP_RUNTIME_CPA_GID="$2" ;;
      CPAMP_CPA_USER) parsed_CPAMP_CPA_USER="$2" ;;
      CPAMP_RUNTIME_DATA_DIR) parsed_CPAMP_RUNTIME_DATA_DIR="$2" ;;
      CPAMP_RUNTIME_JOURNAL_PATH) parsed_CPAMP_RUNTIME_JOURNAL_PATH="$2" ;;
    esac
  }

  _applicable_systemd_dropin_dirs "${unit_dir}" "${service_name}"
  local dropin_dirs=("${_dropin_dirs_list[@]}")
  local dropin_basenames=()
  local dropin_files=()
  local raw_dropin_bases="" sorted_dropin_bases="" d_dir d_conf b_name d_cand d_lt
  local restore_noglob_d=0
  case "$-" in *f*) restore_noglob_d=1 ;; esac
  set +f
  for d_dir in "${dropin_dirs[@]}"; do
    if [ -L "${d_dir}" ]; then
      [ "${restore_noglob_d}" -eq 1 ] && set -f
      echo "Refusing symlinked systemd drop-in directory: ${d_dir}" >&2
      exit 1
    fi
    if [ -e "${d_dir}" ] && [ ! -d "${d_dir}" ]; then
      [ "${restore_noglob_d}" -eq 1 ] && set -f
      echo "Refusing non-directory systemd drop-in path: ${d_dir}" >&2
      exit 1
    fi
    [ -d "${d_dir}" ] || continue
    for d_conf in "${d_dir}"/*.conf; do
      [ -e "${d_conf}" ] || [ -L "${d_conf}" ] || continue
      if _contains_tsv_unsafe "${d_conf}"; then
        [ "${restore_noglob_d}" -eq 1 ] && set -f
        echo "Refusing unsafe systemd drop-in path containing TAB/CR/LF: ${d_conf}" >&2
        exit 1
      fi
      b_name="$(basename -- "${d_conf}")"
      raw_dropin_bases="${raw_dropin_bases}${b_name}
"
    done
  done
  [ "${restore_noglob_d}" -eq 1 ] && set -f
  if [ -n "${raw_dropin_bases}" ]; then
    if ! sorted_dropin_bases="$(printf '%s' "${raw_dropin_bases}" | LC_ALL=C sort -u)"; then
      echo "Refusing upgrade: failed to sort systemd drop-in basenames" >&2
      exit 1
    fi
    if [ -n "${sorted_dropin_bases}" ]; then
      while IFS= read -r b_name || [ -n "${b_name}" ]; do
        [ -n "${b_name}" ] || continue
        dropin_basenames+=("${b_name}")
      done <<<"${sorted_dropin_bases}"
    fi
  fi
  if [ "${#dropin_basenames[@]}" -gt 0 ]; then
    for b_name in "${dropin_basenames[@]}"; do
      for d_dir in "${dropin_dirs[@]}"; do
        [ -d "${d_dir}" ] || continue
        d_cand="${d_dir}/${b_name}"
        if [ -L "${d_cand}" ]; then
          if ! d_lt="$(readlink "${d_cand}" 2>/dev/null)"; then
            echo "Refusing unreadable systemd drop-in symlink: ${d_cand}" >&2
            exit 1
          fi
          if [ "${d_lt}" = "/dev/null" ]; then
            break
          fi
          echo "Refusing unsafe systemd drop-in file: ${d_cand}" >&2
          exit 1
        elif [ -e "${d_cand}" ]; then
          if [ ! -f "${d_cand}" ]; then
            echo "Refusing unsafe systemd drop-in file: ${d_cand}" >&2
            exit 1
          fi
          dropin_files+=("${d_cand}")
          break
        fi
      done
    done
  fi

  local unit_working_dir_seen=0 unit_working_dir_val=""
  local unit_exec_start_count=0 unit_exec_start_val=""
  local unit_user_val="" unit_group_val=""
  local unit_direct_runtime_env_override=0
  local surviving_CPAMP_RUNTIME_DATA_DIR="" surviving_CPAMP_RUNTIME_JOURNAL_PATH=""
  local dropin_env_entries=()
  local unit_has_install_section=0
  local preserved_install_lines=""
  local unit_has_also=0

  _parse_systemd_service_file() {
    local unit_src="$1"
    local is_base_unit="$2"
    local in_service=0 raw_line tab_scrubbed trimmed_line
    local env_rhs token_kv k v exec_rhs wd_rhs ef_rhs ef_tok ef_check rw_rhs rw_tok rw_check rw_entry optional_prefix
    local u_val g_val
    local restore_noglob=0
    local already_seen=0 existing_entry

    while IFS= read -r raw_line || [ -n "${raw_line}" ]; do
      raw_line="${raw_line%$'\r'}"
      tab_scrubbed="${raw_line//$'\t'/ }"
      case "${tab_scrubbed}" in
        *[[:cntrl:]]*)
          echo "Refusing upgrade: control character in systemd file ${unit_src}" >&2
          exit 1
          ;;
      esac
      trimmed_line="${raw_line#"${raw_line%%[![:space:]]*}"}"
      trimmed_line="${trimmed_line%"${trimmed_line##*[![:space:]]}"}"
      case "${trimmed_line}" in
        '' | '#'* | ';'*) continue ;;
        '[Service]') in_service=1; continue ;;
        '[Install]')
          in_service=0
          if [ "${is_base_unit}" -eq 1 ]; then
            unit_has_install_section=1
          fi
          continue
          ;;
        '['*']') in_service=0; continue ;;
      esac
      [ "${in_service}" -eq 1 ] || continue

      if [[ "${trimmed_line}" == *'\' ]]; then
        echo "Refusing upgrade: unsupported multiline line continuation in ${unit_src}: ${trimmed_line}" >&2
        exit 1
      fi

      if [[ "${trimmed_line}" =~ ^EnvironmentFile[[:space:]]*=(.*)$ ]]; then
        ef_rhs="${BASH_REMATCH[1]}"
        ef_rhs="${ef_rhs#"${ef_rhs%%[![:space:]]*}"}"
        ef_rhs="${ef_rhs%"${ef_rhs##*[![:space:]]}"}"
        case "${ef_rhs}" in
          *'"'* | *"'"* | *'\'* | *'$'* | *'%'* | *[[:cntrl:]]*)
            echo "Refusing upgrade: EnvironmentFile in ${unit_src} uses unsupported quoting or special characters: ${ef_rhs}" >&2
            exit 1
            ;;
        esac
        if [ -z "${ef_rhs}" ]; then
          merged_env_files=()
          _preserve_env_files=()
        else
          restore_noglob=0
          case "$-" in *f*) restore_noglob=1 ;; esac
          set -f
          for ef_tok in ${ef_rhs}; do
            ef_check="${ef_tok#-}"
            require_absolute_install_path "systemd EnvironmentFile path" "${ef_check}"
            merged_env_files+=("${ef_tok}")
            if [ "${is_base_unit}" -eq 1 ]; then
              already_seen=0
              if [ "${#_preserve_env_files[@]}" -gt 0 ]; then
                for existing_entry in "${_preserve_env_files[@]}"; do
                  if [ "${existing_entry}" = "${ef_tok}" ]; then
                    already_seen=1
                    break
                  fi
                done
              fi
              if [ "${already_seen}" -eq 0 ]; then
                _preserve_env_files+=("${ef_tok}")
              fi
            fi
          done
          [ "${restore_noglob}" -eq 0 ] && set +f
        fi
      elif [[ "${trimmed_line}" =~ ^Environment[[:space:]]*=(.*)$ ]]; then
        env_rhs="${BASH_REMATCH[1]}"
        env_rhs="${env_rhs#"${env_rhs%%[![:space:]]*}"}"
        env_rhs="${env_rhs%"${env_rhs##*[![:space:]]}"}"
        if [ -z "${env_rhs}" ]; then
          merged_env_entries=()
          if [ "${is_base_unit}" -eq 1 ]; then
            unit_direct_runtime_env_override=0
          else
            unit_direct_runtime_env_override=0
            dropin_env_entries=()
          fi
        else
          while true; do
            env_rhs="${env_rhs#"${env_rhs%%[![:space:]]*}"}"
            [ -n "${env_rhs}" ] || break
            if [[ "${env_rhs}" == \"* ]]; then
              env_rhs="${env_rhs:1}"
              if [[ "${env_rhs}" == *\"* ]]; then
                token_kv="${env_rhs%%\"*}"
                env_rhs="${env_rhs#*\"}"
              else
                token_kv="${env_rhs}"
                env_rhs=""
              fi
            elif [[ "${env_rhs}" == \'* ]]; then
              env_rhs="${env_rhs:1}"
              if [[ "${env_rhs}" == *\'* ]]; then
                token_kv="${env_rhs%%\'*}"
                env_rhs="${env_rhs#*\'}"
              else
                token_kv="${env_rhs}"
                env_rhs=""
              fi
            else
              token_kv="${env_rhs%%[[:space:]]*}"
              if [ "${token_kv}" = "${env_rhs}" ]; then
                env_rhs=""
              else
                env_rhs="${env_rhs#*[[:space:]]}"
              fi
            fi
            case "${token_kv}" in
              *=*)
                k="${token_kv%%=*}"
                v="${token_kv#*=}"
                merged_env_entries+=("${k}=${v}")
                if [ "${k}" = "CPAMP_RUNTIME_DATA_DIR" ] || [ "${k}" = "CPAMP_RUNTIME_JOURNAL_PATH" ]; then
                  if [ "${is_base_unit}" -eq 1 ]; then
                    unit_direct_runtime_env_override=1
                  else
                    dropin_env_entries+=("${k}=${v}")
                  fi
                fi
                ;;
            esac
          done
        fi
      elif [[ "${trimmed_line}" =~ ^ReadWritePaths[[:space:]]*=(.*)$ ]]; then
        rw_rhs="${BASH_REMATCH[1]}"
        rw_rhs="${rw_rhs#"${rw_rhs%%[![:space:]]*}"}"
        rw_rhs="${rw_rhs%"${rw_rhs##*[![:space:]]}"}"
        case "${rw_rhs}" in
          *'"'* | *"'"* | *'\'* | *'$'* | *'%'* | *[[:cntrl:]]*)
            echo "Refusing upgrade: ReadWritePaths in ${unit_src} uses unsupported quoting or special characters that cannot be safely preserved: ${rw_rhs}" >&2
            exit 1
            ;;
        esac
        if [ -z "${rw_rhs}" ]; then
          _preserve_rw_paths=()
        else
          restore_noglob=0
          case "$-" in *f*) restore_noglob=1 ;; esac
          set -f
          for rw_tok in ${rw_rhs}; do
            optional_prefix=""
            rw_check="${rw_tok}"
            if [[ "${rw_tok}" == -* ]]; then
              optional_prefix="-"
              rw_check="${rw_tok#-}"
            fi
            case "${rw_check}" in
              /*) ;;
              *)
                [ "${restore_noglob}" -eq 0 ] && set +f
                echo "Refusing upgrade: ReadWritePaths entry in ${unit_src} must be an absolute path: ${rw_tok}" >&2
                exit 1
                ;;
            esac
            require_safe_unit_value "ReadWritePaths entry" "${rw_tok}"
            rw_entry="${optional_prefix}${rw_check}"
            already_seen=0
            if [ "${#_preserve_rw_paths[@]}" -gt 0 ]; then
              for existing_entry in "${_preserve_rw_paths[@]}"; do
                if [ "${existing_entry}" = "${rw_entry}" ]; then
                  already_seen=1
                  break
                fi
              done
            fi
            if [ "${already_seen}" -eq 0 ]; then
              _preserve_rw_paths+=("${rw_entry}")
            fi
          done
          [ "${restore_noglob}" -eq 0 ] && set +f
        fi
      elif [[ "${trimmed_line}" =~ ^WorkingDirectory[[:space:]]*=(.*)$ ]]; then
        wd_rhs="${BASH_REMATCH[1]}"
        wd_rhs="${wd_rhs#"${wd_rhs%%[![:space:]]*}"}"
        wd_rhs="${wd_rhs%"${wd_rhs##*[![:space:]]}"}"
        unit_working_dir_seen=1
        if [ -z "${wd_rhs}" ]; then
          unit_working_dir_val=""
        else
          wd_rhs="${wd_rhs#-}"
          if [[ "${wd_rhs}" == \"*\" ]] && [ "${#wd_rhs}" -ge 2 ]; then
            wd_rhs="${wd_rhs#\"}"
            wd_rhs="${wd_rhs%\"}"
          fi
          case "${wd_rhs}" in
            *'"'* | *"'"* | *'\'* | *'$'* | *'%'* | *[[:space:]]* | *[[:cntrl:]]*)
              echo "Refusing upgrade: WorkingDirectory in ${unit_src} uses unsupported quoting or special characters: ${wd_rhs}" >&2
              exit 1
              ;;
          esac
          unit_working_dir_val="${wd_rhs}"
        fi
      elif [[ "${trimmed_line}" =~ ^ExecStart[[:space:]]*=(.*)$ ]]; then
        exec_rhs="${BASH_REMATCH[1]}"
        exec_rhs="${exec_rhs#"${exec_rhs%%[![:space:]]*}"}"
        exec_rhs="${exec_rhs%"${exec_rhs##*[![:space:]]}"}"
        if [ -z "${exec_rhs}" ]; then
          unit_exec_start_val=""
          unit_exec_start_count=0
        else
          case "${exec_rhs}" in
            *'$'* | *'%'* | *[[:cntrl:]]*)
              echo "Refusing upgrade: ExecStart in ${unit_src} uses unsupported specifiers or control characters: ${exec_rhs}" >&2
              exit 1
              ;;
          esac
          while [[ "${exec_rhs}" =~ ^[-@+!:] ]]; do
            exec_rhs="${exec_rhs:1}"
          done
          exec_rhs="${exec_rhs#"${exec_rhs%%[![:space:]]*}"}"
          if [[ "${exec_rhs}" == \"* ]]; then
            exec_rhs="${exec_rhs:1}"
            if [[ "${exec_rhs}" != *\"* ]]; then
              echo "Refusing upgrade: unterminated quoted ExecStart in ${unit_src}" >&2
              exit 1
            fi
            exec_rhs="${exec_rhs%%\"*}"
          else
            exec_rhs="${exec_rhs%%[[:space:]]*}"
          fi
          unit_exec_start_count=$((unit_exec_start_count + 1))
          unit_exec_start_val="${exec_rhs}"
        fi
      elif [[ "${trimmed_line}" =~ ^User[[:space:]]*=(.*)$ ]]; then
        u_val="${BASH_REMATCH[1]}"
        u_val="${u_val#"${u_val%%[![:space:]]*}"}"
        u_val="${u_val%"${u_val##*[![:space:]]}"}"
        unit_user_val="${u_val}"
      elif [[ "${trimmed_line}" =~ ^Group[[:space:]]*=(.*)$ ]]; then
        g_val="${BASH_REMATCH[1]}"
        g_val="${g_val#"${g_val%%[![:space:]]*}"}"
        g_val="${g_val%"${g_val##*[![:space:]]}"}"
        unit_group_val="${g_val}"
      fi
    done <"${unit_src}"
  }

  if [ -n "${effective_unit_file}" ]; then
    _parse_systemd_service_file "${effective_unit_file}" 1
    if ! _extract_unit_install_section "${effective_unit_file}"; then
      exit 1
    fi
    unit_has_install_section="${_extracted_has_install}"
    preserved_install_lines="${_extracted_install_lines}"
    unit_has_also="${_extracted_has_also}"
  elif [ "${unit_is_masked_symlink}" -eq 0 ] && [ "${unit_is_masked_empty}" -eq 0 ] && [ "${unit_is_runtime_masked}" -eq 0 ] &&
    [ -f "${target_home}/cpamp.env" ] && [ ! -L "${target_home}/cpamp.env" ]; then
    merged_env_files+=("${target_home}/cpamp.env")
  fi

  if [ "${unit_is_masked_symlink}" -eq 0 ] && [ "${unit_is_masked_empty}" -eq 0 ] && [ "${unit_is_runtime_masked}" -eq 0 ] &&
    [ "${#dropin_files[@]}" -gt 0 ]; then
    local df_path
    for df_path in "${dropin_files[@]}"; do
      _parse_systemd_service_file "${df_path}" 0
      if ! _scan_unit_install_also "${df_path}"; then
        exit 1
      fi
      if [ "${_install_also_found}" -eq 1 ]; then
        unit_has_also=1
      fi
    done
  fi

  if [ "${#merged_env_entries[@]}" -gt 0 ]; then
    local env_entry
    for env_entry in "${merged_env_entries[@]}"; do
      _set_parsed_unit_var "${env_entry%%=*}" "${env_entry#*=}"
    done
  fi

  if [ "${#dropin_env_entries[@]}" -gt 0 ]; then
    local dropin_env_entry
    for dropin_env_entry in "${dropin_env_entries[@]}"; do
      case "${dropin_env_entry%%=*}" in
        CPAMP_RUNTIME_DATA_DIR) surviving_CPAMP_RUNTIME_DATA_DIR="${dropin_env_entry#*=}" ;;
        CPAMP_RUNTIME_JOURNAL_PATH) surviving_CPAMP_RUNTIME_JOURNAL_PATH="${dropin_env_entry#*=}" ;;
      esac
    done
  fi

  _set_parsed_envfile_var() {
    _set_parsed_unit_var "$1" "$2"
    case "$1" in
      CPAMP_RUNTIME_DATA_DIR) surviving_CPAMP_RUNTIME_DATA_DIR="$2" ;;
      CPAMP_RUNTIME_JOURNAL_PATH) surviving_CPAMP_RUNTIME_JOURNAL_PATH="$2" ;;
    esac
  }

  if [ "${#merged_env_files[@]}" -gt 0 ]; then
    local ef_entry ef_optional ef_path
    for ef_entry in "${merged_env_files[@]}"; do
      ef_optional=0
      ef_path="${ef_entry}"
      if [[ "${ef_entry}" == -* ]]; then
        ef_optional=1
        ef_path="${ef_entry#-}"
      fi
      if [ -L "${ef_path}" ]; then
        echo "Refusing upgrade: symlinked EnvironmentFile ${ef_path}" >&2
        exit 1
      fi
      if [ -e "${ef_path}" ] && [ ! -f "${ef_path}" ]; then
        echo "Refusing upgrade: non-regular EnvironmentFile ${ef_path}" >&2
        exit 1
      fi
      if [ -f "${ef_path}" ]; then
        _parse_env_file_kv "${ef_path}" "_set_parsed_envfile_var"
      elif [ "${ef_optional}" -eq 0 ]; then
        echo "Refusing upgrade: missing required EnvironmentFile ${ef_path}" >&2
        exit 1
      fi
    done
  fi

  if [ "${#_preserve_env_files[@]}" -gt 0 ]; then
    preserved_env_files="$(printf '%s\n' "${_preserve_env_files[@]}")"
  fi
  if [ "${#_preserve_rw_paths[@]}" -gt 0 ]; then
    preserved_rw_paths="$(printf '%s\n' "${_preserve_rw_paths[@]}")"
  fi

  if [ -n "${unit_user_val}" ] && [ "${unit_user_val}" != "root" ] && [ "${unit_user_val}" != "0" ]; then
    echo "Refusing upgrade: systemd unit configures User=${unit_user_val}; v2 native launcher must run as root" >&2
    exit 1
  fi
  if [ -n "${unit_group_val}" ] && [ "${unit_group_val}" != "root" ] && [ "${unit_group_val}" != "0" ]; then
    echo "Refusing upgrade: systemd unit configures Group=${unit_group_val}; v2 native launcher must run as root" >&2
    exit 1
  fi

  if [ -n "${effective_unit_file}" ] || [ "${unit_working_dir_seen}" -eq 1 ]; then
    if [ "${unit_working_dir_seen}" -eq 0 ] || [ -z "${unit_working_dir_val}" ]; then
      echo "Refusing upgrade: systemd unit ${effective_unit_file:-drop-in} is missing WorkingDirectory=${target_home}" >&2
      exit 1
    fi
    if [ -L "${unit_working_dir_val}" ]; then
      echo "Refusing upgrade: systemd WorkingDirectory must not be a symlink (${unit_working_dir_val})" >&2
      exit 1
    fi
    local wd_resolved="${unit_working_dir_val}"
    if [ -d "${wd_resolved}" ]; then
      wd_resolved="$(resolve_path "${wd_resolved}")"
    fi
    while [ "${wd_resolved}" != "/" ] && [ "${wd_resolved%/}" != "${wd_resolved}" ]; do
      wd_resolved="${wd_resolved%/}"
    done
    if [ "${wd_resolved}" != "${target_home}" ]; then
      echo "Refusing upgrade: systemd unit WorkingDirectory (${unit_working_dir_val}) does not match target installation ${target_home}" >&2
      exit 1
    fi
  fi

  if [ -n "${effective_unit_file}" ] || [ "${unit_exec_start_count}" -gt 0 ]; then
    if [ "${unit_exec_start_count}" -gt 1 ]; then
      echo "Refusing upgrade: systemd unit ${effective_unit_file:-drop-in} defines multiple ExecStart directives" >&2
      exit 1
    fi
    if [ -z "${unit_exec_start_val}" ]; then
      echo "Refusing upgrade: systemd unit ${effective_unit_file:-drop-in} is missing ExecStart for ${target_home}" >&2
      exit 1
    fi
    if [ -L "${unit_exec_start_val}" ]; then
      echo "Refusing upgrade: systemd ExecStart must not be a symlink (${unit_exec_start_val})" >&2
      exit 1
    fi
    local exec_dir exec_base exec_resolved="${unit_exec_start_val}"
    exec_dir="$(dirname "${unit_exec_start_val}")"
    exec_base="$(basename "${unit_exec_start_val}")"
    if [ -d "${exec_dir}" ]; then
      exec_resolved="$(resolve_path "${exec_dir}")/${exec_base}"
    fi
    if [ "${exec_resolved}" != "${target_home}/bin/cpamp-native-launcher" ] &&
      [ "${exec_resolved}" != "${target_home}/cpamp-native-launcher" ]; then
      echo "Refusing upgrade: systemd unit ExecStart (${unit_exec_start_val}) does not belong to target installation ${target_home}" >&2
      exit 1
    fi
    if [ "${exec_resolved}" = "${target_home}/cpamp-native-launcher" ]; then
      parsed_CPAMP_LAUNCHER="${target_home}/cpamp-native-launcher"
    fi
  fi

  local eff_data_dir eff_run_dir eff_log_dir eff_cpa_bin eff_cpa_uid eff_cpa_addr eff_pid_file
  local eff_runtime_data_dir eff_journal_path eff_cpa_user
  eff_data_dir="${USAGE_DATA_DIR:-"${CPAMP_DATA_DIR:-"${parsed_USAGE_DATA_DIR:-"${parsed_CPAMP_DATA_DIR:-"${target_home}/data"}"}"}"}"
  eff_run_dir="${CPAMP_RUN_DIR:-"${parsed_CPAMP_RUN_DIR:-"${target_home}/run"}"}"
  eff_log_dir="${CPAMP_LOG_DIR:-"${parsed_CPAMP_LOG_DIR:-"${target_home}/logs"}"}"
  eff_cpa_bin="${CPAMP_CPA_EXECUTABLE:-"${parsed_CPAMP_CPA_EXECUTABLE:-"${target_home}/bin/cli-proxy-api"}"}"
  eff_cpa_uid="${CPAMP_RUNTIME_CPA_UID:-"${parsed_CPAMP_RUNTIME_CPA_UID:-}"}"
  eff_cpa_user="${CPAMP_CPA_USER:-"${parsed_CPAMP_CPA_USER:-}"}"
  eff_runtime_data_dir="${CPAMP_RUNTIME_DATA_DIR:-"${parsed_CPAMP_RUNTIME_DATA_DIR:-}"}"
  eff_journal_path="${CPAMP_RUNTIME_JOURNAL_PATH:-"${parsed_CPAMP_RUNTIME_JOURNAL_PATH:-}"}"
  if [ -n "${CPAMP_RUNTIME_CPA_ADDR:-}" ] || [ -n "${CPAMP_CPA_PORT:-}" ] ||
    [ -n "${CPAMP_GATEWAY_URL:-}" ] || [ -n "${CPA_UPSTREAM_URL:-}" ]; then
    eff_cpa_addr="$(cpa_address_from_environment)"
  elif [ -n "${parsed_CPAMP_RUNTIME_CPA_ADDR}" ] || [ -n "${parsed_CPAMP_CPA_PORT}" ] ||
    [ -n "${parsed_CPAMP_GATEWAY_URL}" ] || [ -n "${parsed_CPA_UPSTREAM_URL}" ]; then
    eff_cpa_addr="$(
      CPAMP_RUNTIME_CPA_ADDR="${parsed_CPAMP_RUNTIME_CPA_ADDR}" \
        CPAMP_CPA_PORT="${parsed_CPAMP_CPA_PORT}" \
        CPAMP_GATEWAY_URL="${parsed_CPAMP_GATEWAY_URL}" \
        CPA_UPSTREAM_URL="${parsed_CPA_UPSTREAM_URL}" \
        cpa_address_from_environment
    )"
  else
    eff_cpa_addr="127.0.0.1:8317"
  fi
  eff_pid_file="${CPAMP_PID_FILE:-"${eff_run_dir}/${app_name}.pid"}"

  run_with_target_unit_env() {
    (
      export CPAMP_HOME="${target_home}"
      if [ -z "${HTTP_ADDR+x}" ] && [ -z "${CPAMP_INGRESS_ADDR+x}" ]; then
        if [ -n "${parsed_HTTP_ADDR}" ]; then
          export HTTP_ADDR="${parsed_HTTP_ADDR}"
        elif [ -n "${parsed_CPAMP_INGRESS_ADDR}" ]; then
          export CPAMP_INGRESS_ADDR="${parsed_CPAMP_INGRESS_ADDR}"
        fi
      fi
      if [ -z "${USAGE_DATA_DIR+x}" ] && [ -z "${CPAMP_DATA_DIR+x}" ]; then
        if [ -n "${parsed_USAGE_DATA_DIR}" ]; then
          export USAGE_DATA_DIR="${parsed_USAGE_DATA_DIR}"
        elif [ -n "${parsed_CPAMP_DATA_DIR}" ]; then
          export CPAMP_DATA_DIR="${parsed_CPAMP_DATA_DIR}"
        fi
      fi
      if [ -z "${USAGE_DB_PATH+x}" ] && [ -n "${parsed_USAGE_DB_PATH}" ]; then
        export USAGE_DB_PATH="${parsed_USAGE_DB_PATH}"
      fi
      if [ -z "${CPAMP_DATA_KEY_PATH+x}" ] && [ -z "${CPA_MANAGER_DATA_KEY_PATH+x}" ]; then
        if [ -n "${parsed_CPAMP_DATA_KEY_PATH}" ]; then
          export CPAMP_DATA_KEY_PATH="${parsed_CPAMP_DATA_KEY_PATH}"
        elif [ -n "${parsed_CPA_MANAGER_DATA_KEY_PATH}" ]; then
          export CPAMP_DATA_KEY_PATH="${parsed_CPA_MANAGER_DATA_KEY_PATH}"
        fi
      fi
      if [ -z "${CPAMP_RUN_DIR+x}" ] && [ -n "${parsed_CPAMP_RUN_DIR}" ]; then
        export CPAMP_RUN_DIR="${parsed_CPAMP_RUN_DIR}"
      fi
      if [ -z "${CPAMP_LOG_DIR+x}" ] && [ -n "${parsed_CPAMP_LOG_DIR}" ]; then
        export CPAMP_LOG_DIR="${parsed_CPAMP_LOG_DIR}"
      fi
      if [ -z "${CPAMP_RUNTIME_TOKEN_FILE+x}" ] && [ -n "${parsed_CPAMP_RUNTIME_TOKEN_FILE}" ]; then
        export CPAMP_RUNTIME_TOKEN_FILE="${parsed_CPAMP_RUNTIME_TOKEN_FILE}"
      fi
      if [ -z "${CPAMP_CPA_EXECUTABLE+x}" ] && [ -n "${parsed_CPAMP_CPA_EXECUTABLE}" ]; then
        export CPAMP_CPA_EXECUTABLE="${parsed_CPAMP_CPA_EXECUTABLE}"
      fi
      if [ -z "${CPAMP_RUNTIME_ADDR+x}" ] && [ -n "${parsed_CPAMP_RUNTIME_ADDR}" ]; then
        export CPAMP_RUNTIME_ADDR="${parsed_CPAMP_RUNTIME_ADDR}"
      fi
      if [ -z "${CPAMP_MANAGER_ADDR+x}" ] && [ -n "${parsed_CPAMP_MANAGER_ADDR}" ]; then
        export CPAMP_MANAGER_ADDR="${parsed_CPAMP_MANAGER_ADDR}"
      fi
      if [ -z "${CPAMP_INGRESS_CONTROL_ADDR+x}" ] && [ -n "${parsed_CPAMP_INGRESS_CONTROL_ADDR}" ]; then
        export CPAMP_INGRESS_CONTROL_ADDR="${parsed_CPAMP_INGRESS_CONTROL_ADDR}"
      fi
      if [ -z "${CPAMP_RUNTIME_CPA_ADDR+x}" ] && [ -z "${CPAMP_CPA_PORT+x}" ] &&
        [ -z "${CPAMP_GATEWAY_URL+x}" ] && [ -z "${CPA_UPSTREAM_URL+x}" ]; then
        if [ -n "${parsed_CPAMP_RUNTIME_CPA_ADDR}" ]; then
          export CPAMP_RUNTIME_CPA_ADDR="${parsed_CPAMP_RUNTIME_CPA_ADDR}"
        elif [ -n "${parsed_CPAMP_CPA_PORT}" ]; then
          export CPAMP_CPA_PORT="${parsed_CPAMP_CPA_PORT}"
        elif [ -n "${parsed_CPAMP_GATEWAY_URL}" ]; then
          export CPAMP_GATEWAY_URL="${parsed_CPAMP_GATEWAY_URL}"
        elif [ -n "${parsed_CPA_UPSTREAM_URL}" ]; then
          export CPA_UPSTREAM_URL="${parsed_CPA_UPSTREAM_URL}"
        fi
      fi
      if [ -z "${CPAMP_DRAIN_TIMEOUT+x}" ] && [ -n "${parsed_CPAMP_DRAIN_TIMEOUT}" ]; then
        export CPAMP_DRAIN_TIMEOUT="${parsed_CPAMP_DRAIN_TIMEOUT}"
      fi
      if [ -z "${CPAMP_RUNTIME_CPA_UID+x}" ] && [ -z "${CPAMP_RUNTIME_CPA_GID+x}" ] &&
        [ -n "${parsed_CPAMP_RUNTIME_CPA_UID}" ] && [ -n "${parsed_CPAMP_RUNTIME_CPA_GID}" ]; then
        export CPAMP_RUNTIME_CPA_UID="${parsed_CPAMP_RUNTIME_CPA_UID}"
        export CPAMP_RUNTIME_CPA_GID="${parsed_CPAMP_RUNTIME_CPA_GID}"
      fi
      if [ -z "${CPAMP_CPA_USER+x}" ] && [ -n "${parsed_CPAMP_CPA_USER}" ]; then
        export CPAMP_CPA_USER="${parsed_CPAMP_CPA_USER}"
      fi
      if [ -z "${CPAMP_RUNTIME_DATA_DIR+x}" ] && [ -n "${parsed_CPAMP_RUNTIME_DATA_DIR}" ]; then
        export CPAMP_RUNTIME_DATA_DIR="${parsed_CPAMP_RUNTIME_DATA_DIR}"
      fi
      if [ -z "${CPAMP_RUNTIME_JOURNAL_PATH+x}" ] && [ -n "${parsed_CPAMP_RUNTIME_JOURNAL_PATH}" ]; then
        export CPAMP_RUNTIME_JOURNAL_PATH="${parsed_CPAMP_RUNTIME_JOURNAL_PATH}"
      fi
      if [ -z "${CPAMP_LAUNCHER+x}" ] && [ -n "${parsed_CPAMP_LAUNCHER}" ]; then
        export CPAMP_LAUNCHER="${parsed_CPAMP_LAUNCHER}"
      fi
      exec "$@"
    )
  }

  local upgrade_lock_dir="${target_home}/.upgrade.lock"
  acquire_upgrade_lock "${upgrade_lock_dir}"
  _cpamp_swap_incomplete=0
  local _cpamp_upgrade_rollback_armed=0
  local _cpamp_post_start_phase=0
  local _cpamp_in_signal_handler=0
  _cpamp_handle_upgrade_signal() {
    local sig="$1"
    if [ "${_cpamp_in_signal_handler}" -eq 1 ]; then
      return 0
    fi
    _cpamp_in_signal_handler=1
    echo "Upgrade interrupted by SIG${sig}" >&2
    if [ "${_cpamp_swap_incomplete:-0}" -eq 1 ]; then
      rollback_and_fail "Upgrade swap interrupted by SIG${sig}; rolling back"
    elif [ "${_cpamp_upgrade_rollback_armed:-0}" -eq 1 ]; then
      rollback_and_fail "Upgrade interrupted by SIG${sig}; rolling back"
    fi
    exit 1
  }
  trap '_cpamp_handle_upgrade_signal INT' INT
  trap '_cpamp_handle_upgrade_signal TERM' TERM

  local check_dir sym
  for check_dir in "${source_dir}/bin" "${source_dir}/share"; do
    if [ -L "${check_dir}" ] || [ ! -d "${check_dir}" ]; then
      echo "Invalid release bundle: missing non-symlink directory ${check_dir}" >&2
      exit 1
    fi
    sym="$(find "${check_dir}" -type l -print 2>/dev/null | sed -n '1p')"
    if [ -n "${sym}" ]; then
      echo "Invalid release bundle: refusing symlink ${sym}" >&2
      exit 1
    fi
  done
  for check_dir in "${source_dir}/licenses" "${source_dir}/docs"; do
    [ -e "${check_dir}" ] || [ -L "${check_dir}" ] || continue
    if [ -L "${check_dir}" ] || [ ! -d "${check_dir}" ]; then
      echo "Invalid release bundle: ${check_dir} must be a non-symlink directory" >&2
      exit 1
    fi
    sym="$(find "${check_dir}" -type l -print 2>/dev/null | sed -n '1p')"
    if [ -n "${sym}" ]; then
      echo "Invalid release bundle: refusing symlink ${sym}" >&2
      exit 1
    fi
  done

  local req_file req_path
  for req_file in \
    bin/cpamp \
    bin/cpamp-ingress \
    bin/cpamp-runtime-supervisor \
    bin/cli-proxy-api \
    bin/cpamp-native-launcher \
    cpamp-native-launcher \
    cpampctl \
    cpamp.service \
    share/cpamp/provenance.json \
    share/cpamp/runtime/seed-lineage.json; do
    req_path="${source_dir}/${req_file}"
    if [ -L "${req_path}" ] || [ ! -f "${req_path}" ]; then
      echo "Invalid release bundle: missing regular non-symlink file ${req_file} in ${source_dir}" >&2
      exit 1
    fi
  done

  local stage_dir="${target_home}/.upgrade-stage.$$"
  local backup_dir="${target_home}/.upgrade-backup.$$"
  if [ -e "${stage_dir}" ] || [ -L "${stage_dir}" ] || [ -e "${backup_dir}" ] || [ -L "${backup_dir}" ]; then
    echo "Upgrade temporary directory already exists under ${target_home}; clear stale .upgrade-* paths and retry" >&2
    exit 1
  fi

  _cpamp_upgrade_stage_dir="${stage_dir}"
  (umask 022 && mkdir -m 0755 "${stage_dir}")

  local release_items=(
    bin
    share
    licenses
    docs
    cpamp-native-launcher
    cpampctl
    cpamp.service
    README.md
    README_CN.md
    README_JA.md
    LICENSE
    THIRD_PARTY_NOTICES.txt
  )
  local copied_items=()
  local item
  for item in "${release_items[@]}"; do
    if [ -L "${source_dir}/${item}" ]; then
      echo "Invalid release bundle: refusing symlink ${source_dir}/${item}" >&2
      exit 1
    fi
    if [ -e "${source_dir}/${item}" ]; then
      cp -R "${source_dir}/${item}" "${stage_dir}/${item}"
      copied_items+=("${item}")
    fi
  done

  chmod -R go-w "${stage_dir}"
  find "${stage_dir}" -type d -exec chmod 0755 {} +
  find "${stage_dir}" -type f -exec chmod 0644 {} +
  find "${stage_dir}/bin" -type f -exec chmod 0755 {} +
  chmod 0755 "${stage_dir}/cpamp-native-launcher" "${stage_dir}/cpampctl"
  if [ "$(id -u)" -eq 0 ]; then
    chown -R -h 0:0 "${stage_dir}"
  fi

  verify_staged_release_dir "${stage_dir}"
  local inst_data_dir="" inst_runtime_data_dir="" inst_journal_path=""
  if [ -n "${effective_unit_file}" ] || [ -n "${parsed_USAGE_DATA_DIR}" ] || [ -n "${parsed_CPAMP_DATA_DIR}" ] || [ -n "${parsed_CPAMP_RUNTIME_DATA_DIR}" ] || [ -n "${parsed_CPAMP_RUNTIME_JOURNAL_PATH}" ]; then
    inst_data_dir="${parsed_USAGE_DATA_DIR:-"${parsed_CPAMP_DATA_DIR:-"${target_home}/data"}"}"
    inst_runtime_data_dir="${parsed_CPAMP_RUNTIME_DATA_DIR:-}"
    inst_journal_path="${parsed_CPAMP_RUNTIME_JOURNAL_PATH:-}"
  fi
  _check_upgrade_slot_state_preflight_all \
    "${target_home}" \
    "${eff_data_dir}" \
    "${eff_runtime_data_dir}" \
    "${eff_journal_path}" \
    "${inst_data_dir}" \
    "${inst_runtime_data_dir}" \
    "${inst_journal_path}" \
    "${stage_dir}/share/cpamp/provenance.json" \
    "pre_stop"
  if [ "${unit_direct_runtime_env_override}" -eq 1 ]; then
    local _pre_refresh_rt="" _post_refresh_rt=""
    if ! _resolve_canonical_runtime_root \
      "${target_home}" \
      "${inst_data_dir:-"${target_home}/data"}" \
      "${inst_runtime_data_dir}" \
      "${inst_journal_path}" \
      "pre_stop"; then
      exit 1
    fi
    _pre_refresh_rt="${_eff_runtime_root}"
    if ! _resolve_canonical_runtime_root \
      "${target_home}" \
      "${eff_data_dir}" \
      "${surviving_CPAMP_RUNTIME_DATA_DIR}" \
      "${surviving_CPAMP_RUNTIME_JOURNAL_PATH}" \
      "pre_stop"; then
      exit 1
    fi
    _post_refresh_rt="${_eff_runtime_root}"
    if [ "${_pre_refresh_rt}" != "${_post_refresh_rt}" ]; then
      echo "Refusing upgrade: base systemd unit ${effective_unit_file} directly declares CPAMP_RUNTIME_DATA_DIR/CPAMP_RUNTIME_JOURNAL_PATH (resolving to ${_pre_refresh_rt}), which unit refresh would drop and switch to ${_post_refresh_rt} (refusing before stopping services or modifying installation files). Move CPAMP_RUNTIME_DATA_DIR/CPAMP_RUNTIME_JOURNAL_PATH into ${target_home}/cpamp.env or a systemd drop-in under ${unit_path}.d/ before retrying." >&2
      exit 1
    fi
  fi

  local systemctl_bin="${CPAMP_SYSTEMCTL_BIN:-}"
  if [ -z "${systemctl_bin}" ] && command -v systemctl >/dev/null 2>&1 && [ "$(id -u)" -eq 0 ]; then
    systemctl_bin="systemctl"
  fi

  local pid_state cpa_pids
  pid_state="$(inspect_instance_pid "${eff_pid_file}")"
  if [ "${pid_state}" = "conflict" ]; then
    echo "Refusing upgrade: ${eff_pid_file} points to a running process that could not be strongly verified." >&2
    exit 1
  fi

  if [ "${skip_systemctl}" != "1" ] && [ -n "${systemctl_bin}" ]; then
    if ! _verify_systemctl_unit_dir_scope "${systemctl_bin}" "${service_name}" "${unit_dir}" "${unit_path}"; then
      exit 1
    fi
    inspect_systemd_unit_state "${systemctl_bin}" "${service_name}"
  fi
  local pre_upgrade_enablement_state=""
  if [ "${skip_systemctl}" != "1" ] && [ -n "${systemctl_bin}" ]; then
    _query_systemd_enablement_state_in_scope "${systemctl_bin}" "${service_name}"
    if [ "${_systemd_enablement_query_failed}" -eq 1 ]; then
      if [ "${_systemd_enablement_rc}" -eq 0 ] ||
        [ "${_systemd_enablement_raw_nonempty}" -eq 1 ] ||
        [ -n "${effective_unit_file}" ] ||
        [ "${unit_is_masked_symlink}" -eq 1 ] ||
        [ "${unit_is_masked_empty}" -eq 1 ] ||
        [ "${unit_is_runtime_masked}" -eq 1 ] ||
        [ "${_systemd_load_state}" != "not-found" ]; then
        echo "Failed to query systemd enablement state for ${service_name}" >&2
        exit 1
      fi
      pre_upgrade_enablement_state=""
    elif [ -z "${effective_unit_file}" ] &&
      [ "${unit_is_masked_symlink}" -eq 0 ] &&
      [ "${unit_is_masked_empty}" -eq 0 ] &&
      [ "${unit_is_runtime_masked}" -eq 0 ] &&
      [ "${_systemd_load_state}" = "not-found" ] &&
      [ "${_systemd_enablement_state}" = "not-found" ]; then
      pre_upgrade_enablement_state=""
    else
      pre_upgrade_enablement_state="${_systemd_enablement_state}"
    fi
  fi
  if [ "${unit_is_masked_symlink}" -eq 1 ] || [ "${unit_is_masked_empty}" -eq 1 ]; then
    pre_upgrade_enablement_state="masked"
  elif [ "${unit_is_runtime_masked}" -eq 1 ] && [ -z "${pre_upgrade_enablement_state}" ]; then
    pre_upgrade_enablement_state="masked-runtime"
  fi
  if [ "${pre_upgrade_enablement_state}" = "bad" ]; then
    echo "Refusing upgrade: systemd unit ${service_name} is in 'bad' enablement state; repair or fix the unit before upgrading." >&2
    exit 1
  fi

  local pre_systemd_busy=0
  local was_systemd_active=0
  local was_ctl_active=0
  if [ "${skip_systemctl}" != "1" ] && [ -n "${systemctl_bin}" ]; then
    if [ "${_systemd_unit_state}" = "busy" ]; then
      pre_systemd_busy=1
    fi
    case "${_systemd_active_state}" in
      active | activating | reloading)
        was_systemd_active=1
        ;;
    esac
  fi
  if [ "${was_systemd_active}" -eq 0 ] && [ "${pre_systemd_busy}" -eq 0 ] && [ "${pid_state}" = "running" ]; then
    was_ctl_active=1
  fi

  local moved_to_backup=()
  local moved_into_target=()
  local had_existing_unit=0
  local had_existing_dropin_dir=0
  local unit_meta_sig=""
  local unit_install_attempted=0
  local rollback_ok=1
  if ! _resolve_canonical_runtime_root \
    "${target_home}" \
    "${eff_data_dir}" \
    "${eff_runtime_data_dir}" \
    "${eff_journal_path}" \
    "pre_stop"; then
    exit 1
  fi
  local eff_runtime_root="${_eff_runtime_root}"
  local eff_slot_state_file="${_eff_slot_state_file}"
  local eff_slots_dir="${_eff_slots_dir}"
  local slot_state_reset_performed=0
  local new_bundle_version=""

  # Capture complete pre-upgrade unit, drop-in, and enablement policy snapshots BEFORE stopping any running service.
  if ! (umask 077 && mkdir -m 0700 "${backup_dir}"); then
    echo "Upgrade failed while creating backup directory ${backup_dir}; aborting before stop" >&2
    exit 1
  fi
  _cpamp_upgrade_pre_swap_backup_dir="${backup_dir}"
  if [ "${unit_is_masked_symlink}" -eq 0 ] && [ "${unit_is_masked_empty}" -eq 0 ] && [ "${unit_path}" != "${effective_runtime_mask_path}" ] && [ ! -L "${unit_path}" ] && [ -f "${unit_path}" ]; then
    if ! cp -p "${unit_path}" "${backup_dir}/unit.service"; then
      echo "Upgrade failed while backing up ${unit_path}; aborting before stop" >&2
      exit 1
    fi
    if ! unit_meta_sig="$(_file_meta_sig "${unit_path}")"; then
      echo "Upgrade failed while inspecting metadata of ${unit_path}; aborting before stop" >&2
      exit 1
    fi
    had_existing_unit=1
  fi

  if ! (umask 077 && mkdir -m 0700 "${backup_dir}/dropins"); then
    echo "Upgrade failed while creating drop-in backup root; aborting before stop" >&2
    exit 1
  fi
  local di_idx=0 di_dir di_stat di_uid di_gid di_mode di_owner b_conf b_base b_lt
  local restore_noglob_bak=0
  case "$-" in *f*) restore_noglob_bak=1 ;; esac
  set +f
  for di_dir in "${dropin_dirs[@]}"; do
    if [ -L "${di_dir}" ]; then
      [ "${restore_noglob_bak}" -eq 1 ] && set -f
      echo "Refusing symlinked systemd drop-in directory: ${di_dir}" >&2
      exit 1
    elif [ -e "${di_dir}" ] && [ ! -d "${di_dir}" ]; then
      [ "${restore_noglob_bak}" -eq 1 ] && set -f
      echo "Refusing non-directory systemd drop-in path: ${di_dir}" >&2
      exit 1
    elif [ -d "${di_dir}" ]; then
      had_existing_dropin_dir=1
      if ! di_stat="$(path_owner_and_mode "${di_dir}")"; then
        [ "${restore_noglob_bak}" -eq 1 ] && set -f
        echo "Upgrade failed while inspecting ownership and permissions of ${di_dir}; aborting before stop" >&2
        exit 1
      fi
      IFS=':' read -r di_uid di_gid di_mode <<<"${di_stat}"
      if [ -z "${di_uid}" ] || [ -z "${di_gid}" ] || [ -z "${di_mode}" ]; then
        [ "${restore_noglob_bak}" -eq 1 ] && set -f
        echo "Upgrade failed while parsing ownership and permissions of ${di_dir}; aborting before stop" >&2
        exit 1
      fi
      di_owner="${di_uid}:${di_gid}"
      if ! (umask 077 && mkdir -m 0700 "${backup_dir}/dropins/${di_idx}"); then
        [ "${restore_noglob_bak}" -eq 1 ] && set -f
        echo "Upgrade failed while creating drop-in backup directory for ${di_dir}; aborting before stop" >&2
        exit 1
      fi
      if ! printf 'path=%s\nstate=PRESENT\nmode=%s\nowner=%s\n' "${di_dir}" "${di_mode}" "${di_owner}" >"${backup_dir}/dropins/${di_idx}.meta" ||
        ! chmod 0600 "${backup_dir}/dropins/${di_idx}.meta"; then
        [ "${restore_noglob_bak}" -eq 1 ] && set -f
        echo "Upgrade failed while recording drop-in metadata for ${di_dir}; aborting before stop" >&2
        exit 1
      fi
      for b_conf in "${di_dir}"/*.conf; do
        [ -e "${b_conf}" ] || [ -L "${b_conf}" ] || continue
        b_base="$(basename -- "${b_conf}")"
        if [ -L "${b_conf}" ]; then
          if ! b_lt="$(readlink "${b_conf}")" || ! ln -sfn "${b_lt}" "${backup_dir}/dropins/${di_idx}/${b_base}"; then
            [ "${restore_noglob_bak}" -eq 1 ] && set -f
            echo "Upgrade failed while backing up drop-in symlink ${b_conf}; aborting before stop" >&2
            exit 1
          fi
        elif [ -f "${b_conf}" ]; then
          if ! cp -p "${b_conf}" "${backup_dir}/dropins/${di_idx}/${b_base}"; then
            [ "${restore_noglob_bak}" -eq 1 ] && set -f
            echo "Upgrade failed while backing up drop-in ${b_conf}; aborting before stop" >&2
            exit 1
          fi
        else
          [ "${restore_noglob_bak}" -eq 1 ] && set -f
          echo "Refusing non-regular systemd drop-in file: ${b_conf}" >&2
          exit 1
        fi
      done
    else
      if ! printf 'path=%s\nstate=ABSENT\nmode=\nowner=\n' "${di_dir}" >"${backup_dir}/dropins/${di_idx}.meta" ||
        ! chmod 0600 "${backup_dir}/dropins/${di_idx}.meta"; then
        [ "${restore_noglob_bak}" -eq 1 ] && set -f
        echo "Upgrade failed while recording absent drop-in metadata for ${di_dir}; aborting before stop" >&2
        exit 1
      fi
    fi
    di_idx=$((di_idx + 1))
  done
  [ "${restore_noglob_bak}" -eq 1 ] && set -f

  if ! _snapshot_effective_dropins_manifest "${unit_dir}" "${service_name}" "${backup_dir}/dropins.manifest"; then
    echo "Upgrade failed while capturing drop-in manifest; aborting before stop" >&2
    exit 1
  fi
  if ! _collect_systemd_enablement_links "${unit_dir}" "${service_name}" "${backup_dir}/enablement-links.tsv"; then
    echo "Upgrade failed while capturing systemd enablement links; aborting before stop" >&2
    exit 1
  fi
  if ! _write_service_policy_meta \
    "${backup_dir}/service-policy.meta" \
    "${pre_upgrade_enablement_state}" \
    "${was_systemd_active}" \
    "${was_ctl_active}" \
    "${had_existing_unit}" \
    "${unit_is_masked_symlink}" \
    "${unit_is_masked_empty}" \
    "${unit_is_runtime_masked_symlink}" \
    "${effective_unit_file}" \
    "${effective_unit_origin}" \
    "${had_existing_dropin_dir}" \
    "${unit_meta_sig}" \
    "${unit_has_also}" \
    "${unit_is_runtime_masked}" \
    "${unit_is_runtime_masked_kind}" \
    "${effective_runtime_mask_path}"; then
    echo "Upgrade failed while persisting service policy metadata; aborting before stop" >&2
    exit 1
  fi

  enter_upgrade_swap_phase "${upgrade_lock_dir}"

  if [ "${skip_systemctl}" != "1" ] && [ -n "${systemctl_bin}" ] && [ "${pre_systemd_busy}" -eq 1 ]; then
    "${systemctl_bin}" stop "${service_name}"
  fi

  pid_state="$(inspect_instance_pid "${eff_pid_file}")"
  if [ "${pid_state}" = "conflict" ]; then
    echo "Refusing upgrade: ${eff_pid_file} points to a running process that could not be strongly verified." >&2
    exit 1
  fi
  cpa_pids="$(
    if [ -n "${eff_runtime_data_dir}" ]; then export CPAMP_RUNTIME_DATA_DIR="${eff_runtime_data_dir}"; fi
    if [ -n "${eff_journal_path}" ]; then export CPAMP_RUNTIME_JOURNAL_PATH="${eff_journal_path}"; fi
    if [ -n "${eff_cpa_user}" ]; then export CPAMP_CPA_USER="${eff_cpa_user}"; fi
    find_attributable_cpa_pids_for_instance "${eff_run_dir}" "${eff_data_dir}" "${eff_cpa_bin}" "${eff_cpa_addr}" "${eff_cpa_uid}"
  )"
  if [ "${pid_state}" = "running" ] ||
    child_pid_if_active "${eff_run_dir}/ingress.pid" >/dev/null 2>&1 ||
    child_pid_if_active "${eff_run_dir}/manager.pid" >/dev/null 2>&1 ||
    child_pid_if_active "${eff_run_dir}/runtime-supervisor.pid" >/dev/null 2>&1 ||
    [ -n "${cpa_pids}" ]; then
    local stop_ctl_bin="${target_home}/cpampctl"
    if [ ! -x "${stop_ctl_bin}" ] || [ -L "${stop_ctl_bin}" ]; then
      stop_ctl_bin="${source_dir}/cpampctl"
    fi
    CPAMP_UPGRADE_LOCK_TOKEN="${_cpamp_upgrade_lock_token}" run_with_target_unit_env "${stop_ctl_bin}" stop
  fi

  # Hard quiescence verification before moving any file in target_home.
  if [ "${skip_systemctl}" != "1" ] && [ -n "${systemctl_bin}" ]; then
    inspect_systemd_unit_state "${systemctl_bin}" "${service_name}"
    if [ "${_systemd_unit_state}" = "busy" ]; then
      echo "Refusing upgrade: systemd unit ${service_name} is still active or transitioning after stop (${_systemd_load_state}/${_systemd_active_state}/${_systemd_sub_state})" >&2
      exit 1
    fi
  fi
  pid_state="$(inspect_instance_pid "${eff_pid_file}")"
  if [ "${pid_state}" != "absent" ] && [ "${pid_state}" != "stale" ]; then
    echo "Refusing upgrade: launcher PID state at ${eff_pid_file} is ${pid_state} (expected absent or stale)" >&2
    exit 1
  fi
  local q_child q_pid
  for q_child in ingress manager runtime-supervisor; do
    if q_pid="$(child_pid_if_active "${eff_run_dir}/${q_child}.pid" 2>/dev/null)"; then
      echo "Refusing upgrade: ${q_child} is still running (PID ${q_pid}) after stop" >&2
      exit 1
    fi
  done
  cpa_pids="$(
    if [ -n "${eff_runtime_data_dir}" ]; then export CPAMP_RUNTIME_DATA_DIR="${eff_runtime_data_dir}"; fi
    if [ -n "${eff_journal_path}" ]; then export CPAMP_RUNTIME_JOURNAL_PATH="${eff_journal_path}"; fi
    if [ -n "${eff_cpa_user}" ]; then export CPAMP_CPA_USER="${eff_cpa_user}"; fi
    find_attributable_cpa_pids_for_instance "${eff_run_dir}" "${eff_data_dir}" "${eff_cpa_bin}" "${eff_cpa_addr}" "${eff_cpa_uid}"
  )"
  if [ -n "${cpa_pids}" ]; then
    echo "Refusing upgrade: attributable CPA child process(es) still running (${cpa_pids}) after stop" >&2
    exit 1
  fi

  # Re-check slot-state right after hard quiescence verification, before
  # moving any file in target_home. Closing the preflight-to-quiescence window
  # keeps an unfinished trial or recovery state from being reset/pruned;
  # exiting here leaves target_home intact and lets the EXIT trap remove
  # .upgrade.lock, stage_dir, and pre-swap backup_dir.
  _check_upgrade_slot_state_preflight_all \
    "${target_home}" \
    "${eff_data_dir}" \
    "${eff_runtime_data_dir}" \
    "${eff_journal_path}" \
    "${inst_data_dir}" \
    "${inst_runtime_data_dir}" \
    "${inst_journal_path}" \
    "${stage_dir}/share/cpamp/provenance.json" \
    "quiesced_before_swap"

  if ! _resolve_canonical_runtime_root \
    "${target_home}" \
    "${eff_data_dir}" \
    "${eff_runtime_data_dir}" \
    "${eff_journal_path}" \
    "quiesced_before_swap"; then
    exit 1
  fi
  eff_runtime_root="${_eff_runtime_root}"
  eff_slot_state_file="${_eff_slot_state_file}"
  eff_slots_dir="${_eff_slots_dir}"

  _is_allowed_enablement_link_path() {
    local cand_path="$1"
    if [ -z "${cand_path}" ] || _contains_tsv_unsafe "${cand_path}"; then
      return 1
    fi
    case "${cand_path}" in
      */../* | */..) return 1 ;;
    esac
    if [ "${cand_path}" = "${unit_path}" ]; then
      return 1
    fi
    if _is_standard_systemd_unit_dir "${unit_dir}"; then
      if [ "${cand_path}" = "/etc/systemd/system/${service_name}" ] ||
        [ "${cand_path}" = "/run/systemd/system/${service_name}" ]; then
        return 1
      fi
      case "${cand_path}" in
        /etc/systemd/system/*) return 0 ;;
        /run/systemd/system/*) return 0 ;;
        "${unit_dir}"/*) return 0 ;;
      esac
      return 1
    fi
    case "${cand_path}" in
      "${unit_dir}"/*) return 0 ;;
    esac
    return 1
  }
  rollback_upgrade_swap() {
    set +e
    rollback_ok=1
    local r_item
    local removed_targets=" "
    if [ "${#moved_into_target[@]}" -gt 0 ]; then
      for r_item in "${moved_into_target[@]}"; do
        removed_targets="${removed_targets}${r_item} "
        if [ -e "${target_home}/${r_item}" ] || [ -L "${target_home}/${r_item}" ]; then
          if ! rm -rf "${target_home}/${r_item}"; then
            echo "Rollback error: failed to remove ${target_home}/${r_item}" >&2
            rollback_ok=0
          fi
        fi
      done
    fi
    if [ "${#copied_items[@]}" -gt 0 ]; then
      for r_item in "${copied_items[@]}"; do
        case "${removed_targets}" in
          *" ${r_item} "*) continue ;;
        esac
        if [ ! -e "${stage_dir}/${r_item}" ] && [ ! -L "${stage_dir}/${r_item}" ]; then
          removed_targets="${removed_targets}${r_item} "
          if [ -e "${target_home}/${r_item}" ] || [ -L "${target_home}/${r_item}" ]; then
            if ! rm -rf "${target_home}/${r_item}"; then
              echo "Rollback error: failed to remove ${target_home}/${r_item}" >&2
              rollback_ok=0
            fi
          fi
        fi
      done
    fi
    local restored_backups=" "
    if [ "${#moved_to_backup[@]}" -gt 0 ]; then
      for r_item in "${moved_to_backup[@]}"; do
        restored_backups="${restored_backups}${r_item} "
        if [ -e "${backup_dir}/${r_item}" ] || [ -L "${backup_dir}/${r_item}" ]; then
          if [ -e "${target_home}/${r_item}" ] || [ -L "${target_home}/${r_item}" ]; then
            rm -rf "${target_home}/${r_item}" 2>/dev/null || true
          fi
          if ! mv "${backup_dir}/${r_item}" "${target_home}/${r_item}"; then
            echo "Rollback error: failed to restore ${target_home}/${r_item}" >&2
            rollback_ok=0
          fi
        else
          echo "Rollback error: missing backup entry ${backup_dir}/${r_item}" >&2
          rollback_ok=0
        fi
      done
    fi
    for r_item in "${release_items[@]}"; do
      case "${restored_backups}" in
        *" ${r_item} "*) continue ;;
      esac
      if [ -e "${backup_dir}/${r_item}" ] || [ -L "${backup_dir}/${r_item}" ]; then
        if [ -e "${target_home}/${r_item}" ] || [ -L "${target_home}/${r_item}" ]; then
          rm -rf "${target_home}/${r_item}" 2>/dev/null || true
        fi
        if ! mv "${backup_dir}/${r_item}" "${target_home}/${r_item}"; then
          echo "Rollback error: failed to restore ${target_home}/${r_item}" >&2
          rollback_ok=0
        fi
      fi
    done
    if [ "${unit_install_attempted}" -eq 1 ] || [ -f "${backup_dir}/service-policy.meta" ]; then
      if [ "${unit_is_masked_symlink}" -eq 1 ]; then
        if [ "${effective_persistent_mask_path}" = "${unit_path}" ]; then
          local rb_cur_unit_target=""
          if [ -L "${unit_path}" ]; then
            rb_cur_unit_target="$(readlink "${unit_path}" 2>/dev/null || true)"
          fi
          if [ ! -L "${unit_path}" ] || [ "${rb_cur_unit_target}" != "/dev/null" ]; then
            if ! ln -sfn /dev/null "${unit_path}"; then
              echo "Rollback error: failed to restore masked symlink ${unit_path} -> /dev/null" >&2
              rollback_ok=0
            fi
          fi
        elif [ -f "${unit_path}" ] || [ -L "${unit_path}" ]; then
          if ! rm -f "${unit_path}"; then
            echo "Rollback error: failed to remove ${unit_path}" >&2
            rollback_ok=0
          fi
        fi
      elif [ "${unit_is_masked_empty}" -eq 1 ]; then
        if [ "${effective_persistent_mask_path}" = "${unit_path}" ]; then
          if [ -L "${unit_path}" ] || [ ! -f "${unit_path}" ] || [ -s "${unit_path}" ]; then
            if ! : >"${unit_path}.rollback.$$" ||
              ! chmod 0644 "${unit_path}.rollback.$$" ||
              ! mv -f "${unit_path}.rollback.$$" "${unit_path}"; then
              rm -f "${unit_path}.rollback.$$" 2>/dev/null || true
              echo "Rollback error: failed to restore 0-byte masked unit ${unit_path}" >&2
              rollback_ok=0
            fi
          fi
        elif [ -f "${unit_path}" ] || [ -L "${unit_path}" ]; then
          if ! rm -f "${unit_path}"; then
            echo "Rollback error: failed to remove ${unit_path}" >&2
            rollback_ok=0
          fi
        fi
      elif [ "${had_existing_unit}" -eq 1 ]; then
        if [ -f "${backup_dir}/unit.service" ]; then
          if ! cp -p "${backup_dir}/unit.service" "${unit_path}.rollback.$$" ||
            ! mv -f "${unit_path}.rollback.$$" "${unit_path}"; then
            rm -f "${unit_path}.rollback.$$" 2>/dev/null || true
            echo "Rollback error: failed to restore ${unit_path}" >&2
            rollback_ok=0
          fi
        else
          echo "Rollback error: missing unit backup ${backup_dir}/unit.service" >&2
          rollback_ok=0
        fi
      elif [ "${unit_path}" != "${effective_runtime_mask_path}" ]; then
        if [ -f "${unit_path}" ] || [ -L "${unit_path}" ]; then
          if ! rm -f "${unit_path}"; then
            echo "Rollback error: failed to remove ${unit_path}" >&2
            rollback_ok=0
          fi
        fi
      fi

      local rb_di_idx=0 rb_di_meta rb_di_path rb_di_state rb_di_mode rb_di_owner rb_meta_line
      local rb_cur_conf rb_cur_base rb_bak_conf rb_bak_base rb_bak_lt rb_extra_conf
      while [ "${rb_di_idx}" -lt "${#dropin_dirs[@]}" ]; do
        rb_di_meta="${backup_dir}/dropins/${rb_di_idx}.meta"
        if [ ! -f "${rb_di_meta}" ]; then
          echo "Rollback error: missing drop-in metadata ${rb_di_meta}" >&2
          rollback_ok=0
          rb_di_idx=$((rb_di_idx + 1))
          continue
        fi
        rb_di_path=""
        rb_di_state=""
        rb_di_mode=""
        rb_di_owner=""
        while IFS= read -r rb_meta_line || [ -n "${rb_meta_line}" ]; do
          case "${rb_meta_line}" in
            path=*) rb_di_path="${rb_meta_line#path=}" ;;
            state=*) rb_di_state="${rb_meta_line#state=}" ;;
            mode=*) rb_di_mode="${rb_meta_line#mode=}" ;;
            owner=*) rb_di_owner="${rb_meta_line#owner=}" ;;
          esac
        done <"${rb_di_meta}"
        if [ "${rb_di_state}" = "PRESENT" ]; then
          if [ ! -d "${backup_dir}/dropins/${rb_di_idx}" ] || [ -L "${backup_dir}/dropins/${rb_di_idx}" ]; then
            echo "Rollback error: missing drop-in backup ${backup_dir}/dropins/${rb_di_idx}" >&2
            rollback_ok=0
          elif [ -L "${rb_di_path}" ]; then
            echo "Rollback error: drop-in directory became a symlink: ${rb_di_path}" >&2
            rollback_ok=0
          else
            if [ ! -d "${rb_di_path}" ]; then
              if ! mkdir -p "${rb_di_path}"; then
                echo "Rollback error: failed to recreate drop-in directory ${rb_di_path}" >&2
                rollback_ok=0
              fi
            fi
            if [ -d "${rb_di_path}" ]; then
              for rb_cur_conf in "${rb_di_path}"/*.conf; do
                [ -e "${rb_cur_conf}" ] || [ -L "${rb_cur_conf}" ] || continue
                rb_cur_base="$(basename "${rb_cur_conf}")"
                if [ ! -f "${backup_dir}/dropins/${rb_di_idx}/${rb_cur_base}" ] && [ ! -L "${backup_dir}/dropins/${rb_di_idx}/${rb_cur_base}" ]; then
                  if ! rm -f "${rb_cur_conf}"; then
                    echo "Rollback error: failed to remove unexpected drop-in ${rb_cur_conf}" >&2
                    rollback_ok=0
                  fi
                fi
              done
              for rb_bak_conf in "${backup_dir}/dropins/${rb_di_idx}"/*.conf; do
                [ -e "${rb_bak_conf}" ] || [ -L "${rb_bak_conf}" ] || continue
                rb_bak_base="$(basename "${rb_bak_conf}")"
                if [ -L "${rb_bak_conf}" ]; then
                  if ! rb_bak_lt="$(readlink "${rb_bak_conf}")" || ! ln -sfn "${rb_bak_lt}" "${rb_di_path}/${rb_bak_base}"; then
                    echo "Rollback error: failed to restore drop-in symlink ${rb_di_path}/${rb_bak_base}" >&2
                    rollback_ok=0
                  fi
                else
                  if [ -L "${rb_di_path}/${rb_bak_base}" ]; then
                    rm -f "${rb_di_path}/${rb_bak_base}" 2>/dev/null || true
                  fi
                  if ! cp -p "${rb_bak_conf}" "${rb_di_path}/${rb_bak_base}.rollback.$$" ||
                    ! mv -f "${rb_di_path}/${rb_bak_base}.rollback.$$" "${rb_di_path}/${rb_bak_base}"; then
                    rm -f "${rb_di_path}/${rb_bak_base}.rollback.$$" 2>/dev/null || true
                    echo "Rollback error: failed to restore drop-in ${rb_di_path}/${rb_bak_base}" >&2
                    rollback_ok=0
                  fi
                fi
              done
              if [ "$(id -u)" -eq 0 ] && [ -n "${rb_di_owner}" ]; then
                if ! chown "${rb_di_owner}" "${rb_di_path}"; then
                  echo "Rollback error: failed to restore ownership (${rb_di_owner}) on ${rb_di_path}" >&2
                  rollback_ok=0
                fi
              fi
              if [ -n "${rb_di_mode}" ]; then
                if ! chmod "${rb_di_mode}" "${rb_di_path}"; then
                  echo "Rollback error: failed to restore permissions (${rb_di_mode}) on ${rb_di_path}" >&2
                  rollback_ok=0
                fi
              fi
            fi
          fi
        elif [ "${rb_di_state}" = "ABSENT" ]; then
          if [ -L "${rb_di_path}" ]; then
            echo "Rollback error: unexpected symlinked drop-in directory ${rb_di_path}" >&2
            rollback_ok=0
          elif [ -e "${rb_di_path}" ] && [ ! -d "${rb_di_path}" ]; then
            echo "Rollback error: unexpected non-directory drop-in path ${rb_di_path}" >&2
            rollback_ok=0
          elif [ -d "${rb_di_path}" ]; then
            for rb_extra_conf in "${rb_di_path}"/*.conf; do
              [ -e "${rb_extra_conf}" ] || [ -L "${rb_extra_conf}" ] || continue
              if ! rm -f "${rb_extra_conf}"; then
                echo "Rollback error: failed to remove unexpected drop-in ${rb_extra_conf}" >&2
                rollback_ok=0
              fi
            done
            if ! rmdir "${rb_di_path}" 2>/dev/null; then
              echo "Rollback error: failed to remove unexpected drop-in directory ${rb_di_path}" >&2
              rollback_ok=0
            fi
          fi
        fi
        rb_di_idx=$((rb_di_idx + 1))
      done

      if [ -f "${backup_dir}/enablement-links.tsv" ]; then
        local rb_cur_links="${backup_dir}/.rb-current-links.$$"
        local rb_link_path rb_link_target rb_link_dir rb_actual_target
        if _collect_systemd_enablement_links "${unit_dir}" "${service_name}" "${rb_cur_links}"; then
          while IFS=$'\t' read -r rb_link_path rb_link_target || [ -n "${rb_link_path}" ]; do
            [ -n "${rb_link_path}" ] || continue
            if ! _is_allowed_enablement_link_path "${rb_link_path}"; then
              echo "Rollback error: refusing out-of-scope enablement link path ${rb_link_path}" >&2
              rollback_ok=0
              continue
            fi
            if ! grep -Fqx -- "${rb_link_path}"$'\t'"${rb_link_target}" "${backup_dir}/enablement-links.tsv" 2>/dev/null; then
              if [ ! -L "${rb_link_path}" ]; then
                echo "Rollback error: refusing to remove non-symlink enablement path ${rb_link_path}" >&2
                rollback_ok=0
              elif ! rm -f "${rb_link_path}"; then
                echo "Rollback error: failed to remove unexpected enablement symlink ${rb_link_path}" >&2
                rollback_ok=0
              fi
            fi
          done <"${rb_cur_links}"
        else
          echo "Rollback error: failed to collect current enablement symlinks" >&2
          rollback_ok=0
        fi
        rm -f "${rb_cur_links}" 2>/dev/null || true

        while IFS=$'\t' read -r rb_link_path rb_link_target || [ -n "${rb_link_path}" ] || [ -n "${rb_link_target}" ]; do
          if [ -z "${rb_link_path}" ] && [ -z "${rb_link_target}" ]; then
            continue
          fi
          if [ -z "${rb_link_path}" ]; then
            echo "Rollback error: malformed empty enablement symlink path" >&2
            rollback_ok=0
            continue
          fi
          if [ -z "${rb_link_target}" ]; then
            echo "Rollback error: malformed empty enablement symlink target for ${rb_link_path}" >&2
            rollback_ok=0
            continue
          fi
          if ! _is_allowed_enablement_link_path "${rb_link_path}" || _contains_tsv_unsafe "${rb_link_target}"; then
            echo "Rollback error: refusing unsafe enablement link record ${rb_link_path}" >&2
            rollback_ok=0
            continue
          fi
          rb_actual_target=""
          if [ -L "${rb_link_path}" ]; then
            rb_actual_target="$(readlink "${rb_link_path}" 2>/dev/null || true)"
          fi
          if [ ! -L "${rb_link_path}" ] || [ "${rb_actual_target}" != "${rb_link_target}" ]; then
            if [ -e "${rb_link_path}" ] && [ ! -L "${rb_link_path}" ]; then
              echo "Rollback error: refusing to overwrite non-symlink path ${rb_link_path}" >&2
              rollback_ok=0
              continue
            fi
            rb_link_dir="$(dirname -- "${rb_link_path}")"
            if [ -L "${rb_link_dir}" ]; then
              echo "Rollback error: refusing symlinked enablement directory ${rb_link_dir}" >&2
              rollback_ok=0
              continue
            fi
            if [ -e "${rb_link_dir}" ] && [ ! -d "${rb_link_dir}" ]; then
              echo "Rollback error: refusing non-directory enablement directory ${rb_link_dir}" >&2
              rollback_ok=0
              continue
            fi
            if [ ! -d "${rb_link_dir}" ]; then
              if ! mkdir -p -m 0755 "${rb_link_dir}"; then
                echo "Rollback error: failed to create enablement directory ${rb_link_dir}" >&2
                rollback_ok=0
                continue
              fi
            fi
            if ! ln -sfn "${rb_link_target}" "${rb_link_path}"; then
              echo "Rollback error: failed to restore enablement symlink ${rb_link_path} -> ${rb_link_target}" >&2
              rollback_ok=0
            fi
          fi
        done <"${backup_dir}/enablement-links.tsv"
      else
        echo "Rollback error: missing enablement links backup ${backup_dir}/enablement-links.tsv" >&2
        rollback_ok=0
      fi

      if [ "${skip_systemctl}" != "1" ] && [ -n "${systemctl_bin}" ]; then
        if ! "${systemctl_bin}" daemon-reload >/dev/null 2>&1; then
          echo "Rollback error: systemctl daemon-reload failed after restoring ${unit_path}" >&2
          rollback_ok=0
        fi

        local post_rb_state="" verified_state=""
        local expect_absent_unit=0
        if [ "${had_existing_unit}" -eq 0 ] &&
          [ "${unit_is_masked_symlink}" -eq 0 ] &&
          [ "${unit_is_masked_empty}" -eq 0 ] &&
          [ "${unit_is_runtime_masked}" -eq 0 ] &&
          [ -z "${pre_upgrade_enablement_state}" ]; then
          expect_absent_unit=1
        fi
        _query_systemd_enablement_state_in_scope "${systemctl_bin}" "${service_name}"
        post_rb_state="${_systemd_enablement_state}"
        if [ "${_systemd_enablement_query_failed}" -eq 1 ]; then
          if [ "${expect_absent_unit}" -ne 1 ] || [ "${_systemd_enablement_rc}" -eq 0 ] || [ "${_systemd_enablement_raw_nonempty}" -eq 1 ]; then
            echo "Rollback error: failed to query systemd enablement state for ${service_name}" >&2
            rollback_ok=0
          fi
        elif [ "${unit_has_also}" -eq 0 ]; then
          if [ "${pre_upgrade_enablement_state}" = "enabled" ] && [ "${post_rb_state}" = "disabled" ]; then
            if ! "${systemctl_bin}" enable "${service_name}" >/dev/null 2>&1 ||
              ! "${systemctl_bin}" daemon-reload >/dev/null 2>&1; then
              echo "Rollback error: failed to restore enabled state for ${service_name}" >&2
              rollback_ok=0
            fi
          elif [ "${pre_upgrade_enablement_state}" = "disabled" ] && [ "${post_rb_state}" = "enabled" ]; then
            if ! "${systemctl_bin}" disable "${service_name}" >/dev/null 2>&1 ||
              ! "${systemctl_bin}" daemon-reload >/dev/null 2>&1; then
              echo "Rollback error: failed to restore disabled state for ${service_name}" >&2
              rollback_ok=0
            fi
          fi
        fi

        if [ "${expect_absent_unit}" -eq 1 ]; then
          if ! _try_inspect_systemd_unit_state "${systemctl_bin}" "${service_name}" ||
            [ "${_systemd_unit_state}" = "unknown" ] ||
            [ "${_systemd_load_state}" != "not-found" ]; then
            echo "Rollback error: failed to confirm absent/not-found unit state for ${service_name} (LoadState=${_systemd_load_state:-unknown})" >&2
            rollback_ok=0
          fi
        fi

        _query_systemd_enablement_state_in_scope "${systemctl_bin}" "${service_name}"
        verified_state="${_systemd_enablement_state}"
        if [ "${expect_absent_unit}" -eq 1 ]; then
          if [ "${_systemd_enablement_query_failed}" -eq 1 ] &&
            { [ "${_systemd_enablement_rc}" -eq 0 ] || [ "${_systemd_enablement_raw_nonempty}" -eq 1 ]; }; then
            echo "Rollback error: invalid is-enabled output after rollback for ${service_name}" >&2
            rollback_ok=0
          elif [ "${_systemd_enablement_query_failed}" -eq 0 ] && [ -n "${verified_state}" ] && [ "${verified_state}" != "not-found" ]; then
            echo "Rollback error: enablement state mismatch after rollback (expected absent/not-found, got ${verified_state})" >&2
            rollback_ok=0
          fi
        elif [ "${_systemd_enablement_query_failed}" -eq 1 ]; then
          echo "Rollback error: failed to query systemd enablement state for ${service_name}" >&2
          rollback_ok=0
        elif [ -n "${pre_upgrade_enablement_state}" ] && [ "${verified_state}" != "${pre_upgrade_enablement_state}" ]; then
          echo "Rollback error: enablement state mismatch after rollback (expected ${pre_upgrade_enablement_state}, got ${verified_state})" >&2
          rollback_ok=0
        fi
      fi

      if [ "${unit_is_masked_symlink}" -eq 1 ]; then
        local rb_mask_path="${effective_persistent_mask_path:-${unit_path}}"
        local rb_verify_target=""
        if [ -L "${rb_mask_path}" ]; then
          rb_verify_target="$(readlink "${rb_mask_path}" 2>/dev/null || true)"
        fi
        if [ ! -L "${rb_mask_path}" ] || [ "${rb_verify_target}" != "/dev/null" ]; then
          echo "Rollback error: masked symlink verification failed for ${rb_mask_path}" >&2
          rollback_ok=0
        fi
        if [ "${rb_mask_path}" != "${unit_path}" ] && { [ -e "${unit_path}" ] || [ -L "${unit_path}" ]; }; then
          echo "Rollback error: unexpected unit path remains after rollback: ${unit_path}" >&2
          rollback_ok=0
        fi
      elif [ "${unit_is_masked_empty}" -eq 1 ]; then
        local rb_mask_path="${effective_persistent_mask_path:-${unit_path}}"
        if [ -L "${rb_mask_path}" ] || [ ! -f "${rb_mask_path}" ] || [ -s "${rb_mask_path}" ]; then
          echo "Rollback error: 0-byte masked unit verification failed for ${rb_mask_path}" >&2
          rollback_ok=0
        fi
        if [ "${rb_mask_path}" != "${unit_path}" ] && { [ -e "${unit_path}" ] || [ -L "${unit_path}" ]; }; then
          echo "Rollback error: unexpected unit path remains after rollback: ${unit_path}" >&2
          rollback_ok=0
        fi
      elif [ "${had_existing_unit}" -eq 1 ]; then
        local rb_unit_sig=""
        if [ -L "${unit_path}" ] || [ ! -f "${unit_path}" ] ||
          ! cmp -s "${backup_dir}/unit.service" "${unit_path}" ||
          ! rb_unit_sig="$(_file_meta_sig "${unit_path}")" ||
          [ "${rb_unit_sig}" != "${unit_meta_sig}" ]; then
          echo "Rollback error: unit file verification failed for ${unit_path}" >&2
          rollback_ok=0
        fi
      elif [ "${unit_path}" != "${effective_runtime_mask_path}" ]; then
        if [ -e "${unit_path}" ] || [ -L "${unit_path}" ]; then
          echo "Rollback error: unexpected unit path remains after rollback: ${unit_path}" >&2
          rollback_ok=0
        fi
      fi

      if [ "${unit_is_runtime_masked}" -eq 1 ] && [ -n "${effective_runtime_mask_path}" ]; then
        if [ "${unit_is_runtime_masked_kind}" = "empty" ]; then
          if [ -L "${effective_runtime_mask_path}" ] || [ ! -f "${effective_runtime_mask_path}" ] || [ -s "${effective_runtime_mask_path}" ]; then
            echo "Rollback error: runtime mask verification failed for ${effective_runtime_mask_path}" >&2
            rollback_ok=0
          fi
        else
          local rb_rt_target=""
          if [ -L "${effective_runtime_mask_path}" ]; then
            rb_rt_target="$(readlink "${effective_runtime_mask_path}" 2>/dev/null || true)"
          fi
          if [ ! -L "${effective_runtime_mask_path}" ] || [ "${rb_rt_target}" != "/dev/null" ]; then
            echo "Rollback error: runtime mask verification failed for ${effective_runtime_mask_path}" >&2
            rollback_ok=0
          fi
        fi
      fi

      if [ -f "${backup_dir}/enablement-links.tsv" ]; then
        local rb_verify_links="${backup_dir}/.rb-verify-links.$$"
        if ! _collect_systemd_enablement_links "${unit_dir}" "${service_name}" "${rb_verify_links}" ||
          ! cmp -s "${backup_dir}/enablement-links.tsv" "${rb_verify_links}"; then
          echo "Rollback error: enablement symlink verification mismatch after rollback" >&2
          rollback_ok=0
        fi
        rm -f "${rb_verify_links}" 2>/dev/null || true
      else
        echo "Rollback error: missing enablement links backup ${backup_dir}/enablement-links.tsv" >&2
        rollback_ok=0
      fi

      if [ -f "${backup_dir}/dropins.manifest" ]; then
        local rb_verify_dropins="${backup_dir}/.rb-verify-dropins.$$"
        if ! _snapshot_effective_dropins_manifest "${unit_dir}" "${service_name}" "${rb_verify_dropins}" ||
          ! cmp -s "${backup_dir}/dropins.manifest" "${rb_verify_dropins}"; then
          echo "Rollback error: drop-in manifest verification mismatch after rollback" >&2
          rollback_ok=0
        fi
        rm -f "${rb_verify_dropins}" 2>/dev/null || true
      else
        echo "Rollback error: missing drop-in manifest ${backup_dir}/dropins.manifest" >&2
        rollback_ok=0
      fi
    fi
    if [ "${slot_state_reset_performed}" -eq 1 ] && [ -f "${backup_dir}/slot-state.json.bak" ] && [ ! -L "${eff_slot_state_file}" ]; then
      if ! cp -p "${backup_dir}/slot-state.json.bak" "${eff_slot_state_file}.rollback.$$" ||
        ! mv -f "${eff_slot_state_file}.rollback.$$" "${eff_slot_state_file}"; then
        rm -f "${eff_slot_state_file}.rollback.$$" 2>/dev/null || true
        echo "Rollback error: failed to restore ${eff_slot_state_file}" >&2
        rollback_ok=0
      fi
    fi
    if [ "${rollback_ok}" -eq 1 ]; then
      rm -rf "${backup_dir}" 2>/dev/null || true
    else
      echo "CRITICAL: Rollback encountered errors; backup preserved at ${backup_dir}" >&2
    fi
  }

  rollback_and_fail() {
    local reason="$1"
    local restore_restart_failed=0
    _cpamp_in_signal_handler=1
    echo "${reason}" >&2
    if [ "${_cpamp_post_start_phase:-0}" -eq 1 ]; then
      set +e
      if [ "${skip_systemctl}" != "1" ] && [ -n "${systemctl_bin}" ]; then
        "${systemctl_bin}" stop "${service_name}" >/dev/null 2>&1 || true
      fi
      local rb_partial_stop_ctl="${target_home}/cpampctl"
      if [ ! -x "${rb_partial_stop_ctl}" ] || [ -L "${rb_partial_stop_ctl}" ]; then
        rb_partial_stop_ctl="${source_dir}/cpampctl"
      fi
      run_with_target_unit_env "${rb_partial_stop_ctl}" stop >/dev/null 2>&1 || true
      _cpamp_post_start_phase=0
      set -e
    fi
    _cpamp_swap_incomplete=1
    enter_upgrade_swap_phase "${upgrade_lock_dir}" || true
    rollback_upgrade_swap
    if [ "${rollback_ok}" -eq 1 ]; then
      _cpamp_swap_incomplete=0
      _cpamp_upgrade_rollback_armed=0
      leave_upgrade_swap_phase "${upgrade_lock_dir}"
      trap - INT TERM
      if [ "${no_restart}" != "1" ]; then
        if [ "${was_systemd_active}" -eq 1 ] && [ "${skip_systemctl}" != "1" ] && [ -n "${systemctl_bin}" ] &&
          [ "${unit_is_masked_symlink}" -eq 0 ] &&
          [ "${unit_is_masked_empty}" -eq 0 ] &&
          [ "${unit_is_runtime_masked}" -eq 0 ] &&
          [ "${pre_upgrade_enablement_state}" != "masked" ] &&
          [ "${pre_upgrade_enablement_state}" != "masked-runtime" ]; then
          set +e
          rm -f "${eff_run_dir}/launcher.ready"
          if ! "${systemctl_bin}" start "${service_name}" ||
            ! wait_for_systemd_unit_ready "${systemctl_bin}" "${service_name}" "${eff_run_dir}"; then
            restore_restart_failed=1
          fi
          set -e
        elif [ "${was_ctl_active}" -eq 1 ]; then
          set +e
          if ! CPAMP_UPGRADE_LOCK_TOKEN="${_cpamp_upgrade_lock_token}" run_with_target_unit_env "${target_home}/cpampctl" start ||
            ! run_with_target_unit_env "${target_home}/cpampctl" status >/dev/null 2>&1; then
            restore_restart_failed=1
          fi
          set -e
        fi
      fi
      if [ "${restore_restart_failed}" -eq 1 ]; then
        echo "Warning: rollback restored files cleanly, but failed to restart previously active instance" >&2
      fi
    fi
    exit 1
  }

  _cpamp_upgrade_pre_swap_backup_dir=""
  _cpamp_upgrade_rollback_armed=1
  _cpamp_swap_incomplete=1

  for item in "${release_items[@]}"; do
    if [ -e "${target_home}/${item}" ] || [ -L "${target_home}/${item}" ]; then
      if ! mv "${target_home}/${item}" "${backup_dir}/${item}"; then
        rollback_and_fail "Upgrade failed while backing up ${item}; rolling back"
      fi
      moved_to_backup+=("${item}")
    fi
  done

  for item in "${copied_items[@]}"; do
    if ! mv "${stage_dir}/${item}" "${target_home}/${item}"; then
      rollback_and_fail "Upgrade failed while installing ${item}; rolling back"
    fi
    moved_into_target+=("${item}")
  done

  if ! _resolve_canonical_runtime_root \
    "${target_home}" \
    "${eff_data_dir}" \
    "${eff_runtime_data_dir}" \
    "${eff_journal_path}" \
    "post_swap_before_restart"; then
    rollback_and_fail "Upgrade failed: runtime slot-state path validation failed after file swap; rolling back"
  fi
  eff_runtime_root="${_eff_runtime_root}"
  eff_slot_state_file="${_eff_slot_state_file}"
  eff_slots_dir="${_eff_slots_dir}"
  if [ -e "${eff_slot_state_file}" ] || [ -L "${eff_slot_state_file}" ]; then
    if ! new_bundle_version="$(_parse_provenance_version_strict "${target_home}/share/cpamp/provenance.json")"; then
      rollback_and_fail "Upgrade failed: installed provenance.json failed strict validation; rolling back"
    fi
    local reset_parsed_payload=""
    if ! reset_parsed_payload="$(_parse_slot_state_json_strict "${eff_slot_state_file}")"; then
      rollback_and_fail "Upgrade failed: slot-state.json failed strict validation after swap; rolling back"
    fi
    local _parsed_slot_state="" _parsed_active_slot="" _parsed_snapshot_dir=""
    _read_parsed_slot_state_lines "${reset_parsed_payload}"
    local prev_slot_state="${_parsed_slot_state}"
    local prev_active_slot="${_parsed_active_slot}"
    if [ "${prev_slot_state}" = "trial" ] || [ "${prev_slot_state}" = "recovery_required" ] || [ "${prev_slot_state}" = "awaiting_group_exit" ] || [ "${prev_slot_state}" = "decided" ]; then
      rollback_and_fail "Upgrade failed: slot-state.json transitioned to ${prev_slot_state} before reset; rolling back"
    fi
    if { [ "${prev_slot_state}" = "committed" ] || [ "${prev_slot_state}" = "rolled_back" ]; } &&
      [ -n "${prev_active_slot}" ] && semver_v2_gte "${new_bundle_version}" "${prev_active_slot}"; then
      if cp -p "${eff_slot_state_file}" "${backup_dir}/slot-state.json.bak" 2>/dev/null; then
        local now_utc=""
        now_utc="$(date -u '+%Y-%m-%dT%H:%M:%SZ' 2>/dev/null || printf '1970-01-01T00:00:00Z')"
        local reset_tmp="${eff_slot_state_file}.tmp.$$"
        (
          umask 077
          cat >"${reset_tmp}" <<EOF
{
  "schema_version": 1,
  "state": "none",
  "active_slot": "",
  "previous_slot": "",
  "base_version_at_switch": "",
  "trial_id": "",
  "snapshot_dir": "",
  "schema_generation": 1,
  "previous_schema_generation": 1,
  "last_failure_code": "",
  "last_rolled_back_slot": "",
  "updated_at": "${now_utc}"
}
EOF
        )
        chmod 0600 "${reset_tmp}" 2>/dev/null || true
        if [ "$(id -u)" -eq 0 ]; then
          chown -h 0:0 "${reset_tmp}" 2>/dev/null || true
        fi
        if mv -f "${reset_tmp}" "${eff_slot_state_file}"; then
          slot_state_reset_performed=1
        else
          rm -f "${reset_tmp}" 2>/dev/null || true
        fi
      fi
    fi
  fi
  unit_install_attempted=1
  local skip_unit_rewrite=0
  local skip_unit_reason=""
  if [ "${unit_is_masked_symlink}" -eq 1 ] ||
    [ "${unit_is_masked_empty}" -eq 1 ] ||
    [ "${unit_is_runtime_masked}" -eq 1 ] ||
    [ "${pre_upgrade_enablement_state}" = "masked" ] ||
    [ "${pre_upgrade_enablement_state}" = "masked-runtime" ]; then
    skip_unit_rewrite=1
    skip_unit_reason="${pre_upgrade_enablement_state:-masked}"
  elif [ "${effective_unit_origin}" = "vendor" ] ||
    [ "${effective_unit_origin}" = "runtime" ] ||
    [ "${effective_unit_origin}" = "generator" ] ||
    [ "${effective_unit_origin}" = "transient" ]; then
    skip_unit_rewrite=1
    skip_unit_reason="${effective_unit_origin}"
  elif [ "${had_existing_unit}" -eq 0 ] &&
    _is_protected_nonboolean_enablement_state "${pre_upgrade_enablement_state}"; then
    skip_unit_rewrite=1
    skip_unit_reason="${pre_upgrade_enablement_state}"
  else
    case "${pre_upgrade_enablement_state}" in
      linked | linked-runtime | generated | transient | alias)
        skip_unit_rewrite=1
        skip_unit_reason="${pre_upgrade_enablement_state}"
        ;;
    esac
  fi

  if [ "${skip_unit_rewrite}" -eq 1 ]; then
    echo "Preserving ${skip_unit_reason} systemd unit (${service_name}); skipping unit rewrite."
    if [ "${skip_systemctl}" != "1" ] && [ -n "${systemctl_bin}" ]; then
      if ! "${systemctl_bin}" daemon-reload; then
        rollback_and_fail "Upgrade failed while reloading systemd for ${skip_unit_reason} unit; rolling back"
      fi
    fi
  else
    local install_args=(install --refresh --home "${target_home}" --service-name "${service_name}" --unit-dir "${unit_dir}")
    if [ "${pre_upgrade_enablement_state}" = "static" ] ||
      { [ -n "${effective_unit_file}" ] && { [ "${unit_has_install_section}" -eq 0 ] || [ -z "${preserved_install_lines}" ]; }; }; then
      install_args+=(--omit-install-section)
    fi
    if [ "${skip_systemctl}" = "1" ]; then
      install_args+=(--no-systemctl)
    fi
    if ! CPAMP_UPGRADE_LOCK_TOKEN="${_cpamp_upgrade_lock_token}" \
      CPAMP_INTERNAL_UNIT_REFRESH=1 \
      CPAMP_PRESERVED_ENV_FILES="${preserved_env_files%$'\n'}" \
      CPAMP_PRESERVED_RW_PATHS="${preserved_rw_paths%$'\n'}" \
      CPAMP_PRESERVED_INSTALL_LINES="${preserved_install_lines%$'\n'}" \
      run_with_target_unit_env "${target_home}/cpampctl" "${install_args[@]}"; then
      rollback_and_fail "Upgrade failed while refreshing service configuration; rolling back"
    fi
  fi

  # Mandatory post-refresh policy verification on the success path before accepting or starting.
  local post_refresh_links="${backup_dir}/.post-refresh-links.$$"
  if ! _collect_systemd_enablement_links "${unit_dir}" "${service_name}" "${post_refresh_links}" ||
    ! cmp -s "${backup_dir}/enablement-links.tsv" "${post_refresh_links}"; then
    rm -f "${post_refresh_links}" 2>/dev/null || true
    rollback_and_fail "Upgrade post-refresh policy verification failed (enablement links drifted); rolling back"
  fi
  rm -f "${post_refresh_links}" 2>/dev/null || true

  local post_refresh_dropins="${backup_dir}/.post-refresh-dropins.$$"
  if ! _snapshot_effective_dropins_manifest "${unit_dir}" "${service_name}" "${post_refresh_dropins}" ||
    ! cmp -s "${backup_dir}/dropins.manifest" "${post_refresh_dropins}"; then
    rm -f "${post_refresh_dropins}" 2>/dev/null || true
    rollback_and_fail "Upgrade post-refresh policy verification failed (drop-in manifest drifted); rolling back"
  fi
  rm -f "${post_refresh_dropins}" 2>/dev/null || true

  if [ "${unit_is_masked_symlink}" -eq 1 ]; then
    local pr_mask_path="${effective_persistent_mask_path:-${unit_path}}"
    local pr_unit_target=""
    if [ -L "${pr_mask_path}" ]; then
      pr_unit_target="$(readlink "${pr_mask_path}" 2>/dev/null || true)"
    fi
    if [ ! -L "${pr_mask_path}" ] || [ "${pr_unit_target}" != "/dev/null" ]; then
      rollback_and_fail "Upgrade post-refresh policy verification failed (masked symlink drifted); rolling back"
    fi
    if [ "${pr_mask_path}" != "${unit_path}" ] && { [ -e "${unit_path}" ] || [ -L "${unit_path}" ]; }; then
      rollback_and_fail "Upgrade post-refresh policy verification failed (unexpected unit created at ${unit_path}); rolling back"
    fi
  elif [ "${unit_is_masked_empty}" -eq 1 ]; then
    local pr_mask_path="${effective_persistent_mask_path:-${unit_path}}"
    if [ -L "${pr_mask_path}" ] || [ ! -f "${pr_mask_path}" ] || [ -s "${pr_mask_path}" ]; then
      rollback_and_fail "Upgrade post-refresh policy verification failed (0-byte masked unit drifted); rolling back"
    fi
    if [ "${pr_mask_path}" != "${unit_path}" ] && { [ -e "${unit_path}" ] || [ -L "${unit_path}" ]; }; then
      rollback_and_fail "Upgrade post-refresh policy verification failed (unexpected unit created at ${unit_path}); rolling back"
    fi
  fi
  if [ "${unit_is_runtime_masked}" -eq 1 ] && [ -n "${effective_runtime_mask_path}" ]; then
    if [ "${unit_is_runtime_masked_kind}" = "empty" ]; then
      if [ -L "${effective_runtime_mask_path}" ] || [ ! -f "${effective_runtime_mask_path}" ] || [ -s "${effective_runtime_mask_path}" ]; then
        rollback_and_fail "Upgrade post-refresh policy verification failed (runtime mask drifted); rolling back"
      fi
    else
      local pr_rt_target=""
      if [ -L "${effective_runtime_mask_path}" ]; then
        pr_rt_target="$(readlink "${effective_runtime_mask_path}" 2>/dev/null || true)"
      fi
      if [ ! -L "${effective_runtime_mask_path}" ] || [ "${pr_rt_target}" != "/dev/null" ]; then
        rollback_and_fail "Upgrade post-refresh policy verification failed (runtime mask drifted); rolling back"
      fi
    fi
  fi

  if [ "${skip_systemctl}" != "1" ] && [ -n "${systemctl_bin}" ]; then
    _query_systemd_enablement_state_in_scope "${systemctl_bin}" "${service_name}"
    if [ "${_systemd_enablement_query_failed}" -eq 1 ]; then
      rollback_and_fail "Upgrade post-refresh policy verification failed (is-enabled query failed); rolling back"
    fi
    if [ "${had_existing_unit}" -eq 0 ] &&
      [ "${unit_is_masked_symlink}" -eq 0 ] &&
      [ "${unit_is_masked_empty}" -eq 0 ] &&
      [ "${unit_is_runtime_masked}" -eq 0 ] &&
      [ -z "${pre_upgrade_enablement_state}" ]; then
      if [ "${_systemd_enablement_state}" != "disabled" ]; then
        rollback_and_fail "Upgrade post-refresh policy verification failed (newly created unit expected disabled, got ${_systemd_enablement_state}); rolling back"
      fi
    elif [ -n "${pre_upgrade_enablement_state}" ] && [ "${_systemd_enablement_state}" != "${pre_upgrade_enablement_state}" ]; then
      rollback_and_fail "Upgrade post-refresh policy verification failed (expected ${pre_upgrade_enablement_state}, got ${_systemd_enablement_state}); rolling back"
    fi
  fi

  _cpamp_swap_incomplete=0
  if [ "${no_restart}" != "1" ]; then
    leave_upgrade_swap_phase "${upgrade_lock_dir}"
    local start_mode="none" start_ok=1 start_rc=0
    if [ "${was_systemd_active}" -eq 1 ] && [ "${skip_systemctl}" != "1" ] && [ -n "${systemctl_bin}" ]; then
      if [ "${unit_is_masked_symlink}" -eq 1 ] ||
        [ "${unit_is_masked_empty}" -eq 1 ] ||
        [ "${unit_is_runtime_masked}" -eq 1 ] ||
        [ "${pre_upgrade_enablement_state}" = "masked" ] ||
        [ "${pre_upgrade_enablement_state}" = "masked-runtime" ]; then
        start_mode="none"
      else
        start_mode="systemd"
      fi
    elif [ "${was_ctl_active}" -eq 1 ]; then
      start_mode="ctl"
    fi

    if [ "${start_mode}" = "systemd" ]; then
      _cpamp_post_start_phase=1
      set +e
      rm -f "${eff_run_dir}/launcher.ready"
      if "${systemctl_bin}" start "${service_name}"; then
        if wait_for_systemd_unit_ready "${systemctl_bin}" "${service_name}" "${eff_run_dir}"; then
          start_rc=0
        else
          start_rc=$?
        fi
      else
        start_rc=$?
      fi
      set -e
      if [ "${start_rc}" -ne 0 ]; then
        start_ok=0
        "${systemctl_bin}" stop "${service_name}" >/dev/null 2>&1 || true
        local partial_stop_ctl="${target_home}/cpampctl"
        if [ ! -x "${partial_stop_ctl}" ] || [ -L "${partial_stop_ctl}" ]; then
          partial_stop_ctl="${source_dir}/cpampctl"
        fi
        run_with_target_unit_env "${partial_stop_ctl}" stop >/dev/null 2>&1 || true
        _cpamp_post_start_phase=0
      fi
    elif [ "${start_mode}" = "ctl" ]; then
      _cpamp_post_start_phase=1
      set +e
      CPAMP_UPGRADE_LOCK_TOKEN="${_cpamp_upgrade_lock_token}" \
        run_with_target_unit_env "${target_home}/cpampctl" start
      start_rc=$?
      if [ "${start_rc}" -eq 0 ]; then
        run_with_target_unit_env "${target_home}/cpampctl" status >/dev/null 2>&1
        start_rc=$?
      fi
      set -e
      if [ "${start_rc}" -ne 0 ]; then
        start_ok=0
        local partial_stop_ctl="${target_home}/cpampctl"
        if [ ! -x "${partial_stop_ctl}" ] || [ -L "${partial_stop_ctl}" ]; then
          partial_stop_ctl="${source_dir}/cpampctl"
        fi
        run_with_target_unit_env "${partial_stop_ctl}" stop >/dev/null 2>&1 || true
        _cpamp_post_start_phase=0
      fi
    else
      if [ "${unit_is_masked_symlink}" -eq 1 ] ||
        [ "${unit_is_masked_empty}" -eq 1 ] ||
        [ "${unit_is_runtime_masked}" -eq 1 ] ||
        [ "${pre_upgrade_enablement_state}" = "masked" ] ||
        [ "${pre_upgrade_enablement_state}" = "masked-runtime" ]; then
        echo "Upgrade complete (unit ${service_name} is ${pre_upgrade_enablement_state:-masked}; leaving stopped)."
      else
        echo "Upgrade complete (instance was stopped before upgrade; leaving stopped)."
      fi
    fi

    if [ "${start_ok}" -ne 1 ]; then
      rollback_and_fail "Upgrade failed during post-upgrade start/readiness check; rolling back"
    fi
  else
    leave_upgrade_swap_phase "${upgrade_lock_dir}"
    echo "Upgrade complete (--no-restart)."
  fi

  _cpamp_upgrade_rollback_armed=0
  _cpamp_post_start_phase=0
  trap - INT TERM

  if [ "${slot_state_reset_performed}" -eq 1 ] && [ -n "${new_bundle_version}" ]; then
    if _resolve_canonical_runtime_root \
      "${target_home}" \
      "${eff_data_dir}" \
      "${eff_runtime_data_dir}" \
      "${eff_journal_path}" \
      "post_install_cleanup" &&
      [ ! -L "${_eff_slots_dir}" ] && [ -d "${_eff_slots_dir}" ] &&
      [ -r "${_eff_slots_dir}" ] && [ -x "${_eff_slots_dir}" ]; then
      if ! _verify_trusted_slots_dir "${_eff_slots_dir}"; then
        echo "Warning: skipping post-install slot pruning because ${_eff_slots_dir} failed ownership/permission checks." >&2
      else
        local prune_parsed_payload=""
        if prune_parsed_payload="$(_parse_slot_state_json_strict "${_eff_slot_state_file}")"; then
          local _parsed_slot_state="" _parsed_active_slot="" _parsed_snapshot_dir=""
          _read_parsed_slot_state_lines "${prune_parsed_payload}"
          if [ "${_parsed_slot_state}" = "none" ] && [ -z "${_parsed_active_slot}" ]; then
            local slot_dir_candidate slot_ver_name
            for slot_dir_candidate in "${_eff_slots_dir}"/v*; do
              [ -e "${slot_dir_candidate}" ] || continue
              [ -L "${slot_dir_candidate}" ] && continue
              [ -d "${slot_dir_candidate}" ] || continue
              slot_ver_name="${slot_dir_candidate##*/}"
              case "${slot_ver_name}" in
                *$'\n'*) continue ;;
              esac
              LC_ALL=C _is_valid_canonical_slot_version "${slot_ver_name}" || continue
              if LC_ALL=C semver_v2_gte "${new_bundle_version}" "${slot_ver_name}"; then
                chmod -R u+w "${slot_dir_candidate}" 2>/dev/null || true
                rm -rf "${slot_dir_candidate}" 2>/dev/null || true
              fi
            done
          fi
        fi
      fi
    fi
  fi
  rm -rf "${backup_dir}" "${stage_dir}"
  _cpamp_upgrade_stage_dir=""
  _cpamp_cleanup_upgrade_dirs
  trap - INT TERM EXIT
}

_cpamp_migrate_lock_dir=""
_cpamp_migrate_stage_dir=""

_cpamp_cleanup_migrate_state() {
  if [ -n "${_cpamp_migrate_stage_dir:-}" ] && [ -d "${_cpamp_migrate_stage_dir}" ] && [ ! -L "${_cpamp_migrate_stage_dir}" ]; then
    rm -rf "${_cpamp_migrate_stage_dir}" 2>/dev/null || true
  fi
  _cpamp_migrate_stage_dir=""
  if [ -n "${_cpamp_migrate_lock_dir:-}" ] && [ -d "${_cpamp_migrate_lock_dir}" ] && [ ! -L "${_cpamp_migrate_lock_dir}" ]; then
    rm -f "${_cpamp_migrate_lock_dir}/pid" "${_cpamp_migrate_lock_dir}/pid.tmp" 2>/dev/null || true
    rmdir "${_cpamp_migrate_lock_dir}" 2>/dev/null || true
  fi
  _cpamp_migrate_lock_dir=""
}

_acquire_migrate_state_lock() {
  local lock_dir="$1"
  local wait_ticks=0 existing_pid=""

  if [ -L "${lock_dir}" ]; then
    echo "Refusing migrate-from-v1: lock path ${lock_dir} is a symlink" >&2
    exit 1
  fi
  if [ -e "${lock_dir}" ] && [ ! -d "${lock_dir}" ]; then
    echo "Refusing migrate-from-v1: lock path ${lock_dir} is not a directory" >&2
    exit 1
  fi

  if ! mkdir "${lock_dir}" 2>/dev/null; then
    if [ -L "${lock_dir}" ] || { [ -e "${lock_dir}" ] && [ ! -d "${lock_dir}" ]; }; then
      echo "Refusing migrate-from-v1: unsafe lock path ${lock_dir}" >&2
      exit 1
    fi
    while [ -d "${lock_dir}" ] && [ ! -e "${lock_dir}/pid" ] && [ "${wait_ticks}" -lt 5 ]; do
      sleep 0.1
      wait_ticks=$((wait_ticks + 1))
    done
    if [ -d "${lock_dir}" ]; then
      if [ -L "${lock_dir}/pid" ] || [ ! -f "${lock_dir}/pid" ]; then
        echo "Refusing concurrent migrate-from-v1: lock ${lock_dir} exists without a verifiable PID file" >&2
        exit 1
      fi
      existing_pid="$(sed -n '1p' "${lock_dir}/pid" 2>/dev/null | tr -d '[:space:]' || true)"
      if ! [[ "${existing_pid}" =~ ^[1-9][0-9]*$ ]]; then
        echo "Refusing concurrent migrate-from-v1: lock ${lock_dir} has invalid PID record" >&2
        exit 1
      fi
      if lock_pid_is_alive "${existing_pid}"; then
        echo "Refusing concurrent migrate-from-v1: another migration is active (PID ${existing_pid}, lock ${lock_dir})" >&2
        exit 1
      fi
      echo "Clearing stale migration lock at ${lock_dir} (dead PID ${existing_pid})" >&2
      rm -f "${lock_dir}/pid" "${lock_dir}/pid.tmp" 2>/dev/null || true
      rmdir "${lock_dir}" 2>/dev/null || {
        echo "Failed to clear stale migration lock at ${lock_dir}" >&2
        exit 1
      }
    fi
    if ! mkdir "${lock_dir}" 2>/dev/null; then
      echo "Refusing concurrent migrate-from-v1: failed to acquire lock ${lock_dir}" >&2
      exit 1
    fi
  fi

  chmod 0700 "${lock_dir}" 2>/dev/null || true
  _cpamp_migrate_lock_dir="${lock_dir}"
  trap '_cpamp_cleanup_migrate_state' EXIT
  printf '%s\n' "$$" >"${lock_dir}/pid.tmp"
  chmod 0600 "${lock_dir}/pid.tmp" 2>/dev/null || true
  mv -f "${lock_dir}/pid.tmp" "${lock_dir}/pid"
}

_is_dir_empty_posix() {
  local dir="$1"
  local entries="" ls_rc=0
  if [ ! -d "${dir}" ] || [ -L "${dir}" ]; then
    return 1
  fi
  entries="$(ls -A "${dir}")" || ls_rc=$?
  if [ "${ls_rc}" -ne 0 ]; then
    return 1
  fi
  [ -z "${entries}" ]
}

_reject_protected_system_path() {
  local label="$1"
  local path="$2"
  case "${path}" in
    / | /bin | /boot | /dev | /etc | /lib | /lib64 | /opt | /proc | /sbin | /sys | /tmp | /usr | /var | /home | /root | /run | /private | /private/tmp | /private/var)
      echo "Refusing ${label} set to protected directory: ${path}" >&2
      exit 1
      ;;
  esac
}

_reject_protect_home_path() {
  local label="$1"
  local path="$2"
  case "${path}" in
    /home | /home/* | /root | /root/* | /run/user | /run/user/*)
      echo "Refusing ${label} under ${path}: cpamp.service uses ProtectHome=true, which hides /home, /root, and /run/user; relocate ${label} outside /home, /root, and /run/user (e.g. under /opt or /var/lib) or pass --no-systemctl." >&2
      exit 1
      ;;
  esac
}

_check_prefix_no_symlinks() {
  local label="$1"
  local path="$2"
  local os_name="$3"
  local check_prefix="" seg saved_ifs="${IFS}"
  local restore_noglob=0

  case "$-" in *f*) restore_noglob=1 ;; esac
  set -f
  IFS='/'
  for seg in ${path#/}; do
    if [ -z "${seg}" ] || [ "${seg}" = "." ] || [ "${seg}" = ".." ]; then
      IFS="${saved_ifs}"
      if [ "${restore_noglob}" -eq 0 ]; then
        set +f
      fi
      echo "Refusing unexpected path component (${seg}) in ${label}: ${path}" >&2
      exit 1
    fi
    check_prefix="${check_prefix}/${seg}"
    if [ -L "${check_prefix}" ]; then
      if [ "${os_name}" = "Darwin" ] && { [ "${check_prefix}" = "/tmp" ] || [ "${check_prefix}" = "/var" ]; }; then
        continue
      fi
      IFS="${saved_ifs}"
      if [ "${restore_noglob}" -eq 0 ]; then
        set +f
      fi
      echo "Refusing symlinked path component in ${label}: ${check_prefix}" >&2
      exit 1
    fi
  done
  IFS="${saved_ifs}"
  if [ "${restore_noglob}" -eq 0 ]; then
    set +f
  fi
}

_canonicalize_migrate_path() {
  local label="$1"
  local raw_path="$2"
  local os_name
  os_name="$(uname -s)"

  require_absolute_install_path "${label}" "${raw_path}"
  while [ "${raw_path}" != "/" ] && [ "${raw_path%/}" != "${raw_path}" ]; do
    raw_path="${raw_path%/}"
  done
  if [ "${raw_path}" = "/" ]; then
    echo "Refusing ${label} set to /" >&2
    exit 1
  fi
  case "${raw_path}/" in
    *//* | */./* | */../*)
      echo "Refusing unsafe ${label} path with unexpected components: ${raw_path}" >&2
      exit 1
      ;;
  esac
  if [ -L "${raw_path}" ]; then
    echo "Refusing symlinked ${label}: ${raw_path}" >&2
    exit 1
  fi
  _check_prefix_no_symlinks "${label}" "${raw_path}" "${os_name}"

  local anc="${raw_path}" tail="" canon_anc="" canon=""
  while [ ! -e "${anc}" ]; do
    if [ -L "${anc}" ]; then
      echo "Refusing symlinked ${label}: ${anc}" >&2
      exit 1
    fi
    tail="/${anc##*/}${tail}"
    anc="${anc%/*}"
    anc="${anc:-/}"
    [ "${anc}" = "/" ] && break
  done

  if [ -L "${anc}" ]; then
    if [ "${os_name}" = "Darwin" ] && { [ "${anc}" = "/tmp" ] || [ "${anc}" = "/var" ]; }; then
      canon_anc="$(resolve_path "${anc}")"
    else
      echo "Refusing symlinked ${label} ancestor: ${anc}" >&2
      exit 1
    fi
  else
    canon_anc="$(resolve_path "${anc}")"
  fi
  while [ "${canon_anc}" != "/" ] && [ "${canon_anc%/}" != "${canon_anc}" ]; do
    canon_anc="${canon_anc%/}"
  done
  if [ "${canon_anc}" = "/" ]; then
    canon="${tail:-/}"
  else
    canon="${canon_anc}${tail}"
  fi
  if [ -L "${canon}" ]; then
    echo "Refusing symlinked ${label}: ${canon}" >&2
    exit 1
  fi
  _check_prefix_no_symlinks "${label}" "${canon}" "${os_name}"
  _reject_protected_system_path "${label}" "${canon}"
  printf '%s\n' "${canon}"
}

_paths_overlap() {
  local a="$1"
  local b="$2"
  while [ "${a}" != "/" ] && [ "${a%/}" != "${a}" ]; do a="${a%/}"; done
  while [ "${b}" != "/" ] && [ "${b%/}" != "${b}" ]; do b="${b%/}"; done
  if [ "${a}" = "${b}" ]; then
    return 0
  fi
  case "${a}" in
    "${b}/"*) return 0 ;;
  esac
  case "${b}" in
    "${a}/"*) return 0 ;;
  esac
  return 1
}

_normalize_public_origin() {
  local raw="$1"
  local scheme="" rest="" authority="" host="" port=""

  case "${raw}" in
    '' | *[[:space:]]* | *[[:cntrl:]]* | *'$'* | *'"'* | *"'"* | *'\'* | *'@'* | *'?'* | *'#'*)
      echo "Invalid --public-origin URL (expected http(s)://host[:port] without userinfo/query/fragment): ${raw}" >&2
      exit 1
      ;;
  esac
  case "${raw}" in
    http://*)
      scheme="http"
      rest="${raw#http://}"
      ;;
    https://*)
      scheme="https"
      rest="${raw#https://}"
      ;;
    *)
      echo "Invalid --public-origin scheme (must start with http:// or https://): ${raw}" >&2
      exit 1
      ;;
  esac
  rest="${rest%/}"
  case "${rest}" in
    '' | */*)
      echo "Invalid --public-origin URL (must not contain a path): ${raw}" >&2
      exit 1
      ;;
  esac
  authority="${rest}"
  if [[ "${authority}" == \[* ]]; then
    if [[ "${authority}" =~ ^(\[[0-9A-Fa-f:]+\])(:([0-9]+))?$ ]]; then
      host="${BASH_REMATCH[1]}"
      port="${BASH_REMATCH[3]:-}"
    else
      echo "Invalid --public-origin IPv6 authority: ${raw}" >&2
      exit 1
    fi
  elif [[ "${authority}" == *:* ]]; then
    host="${authority%%:*}"
    port="${authority#*:}"
    if [ -z "${host}" ] || [[ "${port}" == *:* ]]; then
      echo "Invalid --public-origin authority: ${raw}" >&2
      exit 1
    fi
  else
    host="${authority}"
  fi
  if ! [[ "${host}" =~ ^([A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?)*|\[[0-9A-Fa-f:]+\])$ ]]; then
    echo "Invalid --public-origin host: ${raw}" >&2
    exit 1
  fi
  if [ -n "${port}" ]; then
    case "${port}" in
      '' | 0* | *[!0-9]*)
        echo "Invalid --public-origin port: ${raw}" >&2
        exit 1
        ;;
    esac
    if [ "${#port}" -gt 5 ] || [ "$((10#${port}))" -lt 1 ] || [ "$((10#${port}))" -gt 65535 ]; then
      echo "Invalid --public-origin port range: ${raw}" >&2
      exit 1
    fi
    printf '%s://%s:%s\n' "${scheme}" "${host}" "${port}"
  else
    printf '%s://%s\n' "${scheme}" "${host}"
  fi
}

_v1_scan_data_dir=""
_v1_scan_db_path=""
_v1_scan_config_path=""

_v1_capture_env_kv() {
  case "$1" in
    USAGE_DATA_DIR)
      if [ -n "$2" ]; then
        _v1_scan_data_dir="$2"
      fi
      ;;
    CPAMP_DATA_DIR)
      if [ -z "${_v1_scan_data_dir}" ] && [ -n "$2" ]; then
        _v1_scan_data_dir="$2"
      fi
      ;;
    USAGE_DB_PATH)
      if [ -n "$2" ]; then
        _v1_scan_db_path="$2"
      fi
      ;;
    CPA_MANAGER_CONFIG)
      if [ -n "$2" ]; then
        _v1_scan_config_path="$2"
      fi
      ;;
  esac
  return 0
}

_v1_scan_systemd_unit() {
  local unit_file="$1"
  local in_service=0 raw_line trimmed_line env_rhs token_kv k v ef_rhs ef_tok ef_path
  local restore_noglob=0

  while IFS= read -r raw_line || [ -n "${raw_line}" ]; do
    raw_line="${raw_line%$'\r'}"
    trimmed_line="${raw_line#"${raw_line%%[![:space:]]*}"}"
    trimmed_line="${trimmed_line%"${trimmed_line##*[![:space:]]}"}"
    case "${trimmed_line}" in
      '' | '#'* | ';'*) continue ;;
      '[Service]') in_service=1; continue ;;
      '['*']') in_service=0; continue ;;
    esac
    [ "${in_service}" -eq 1 ] || continue
    if [[ "${trimmed_line}" =~ ^Environment[[:space:]]*=(.*)$ ]]; then
      env_rhs="${BASH_REMATCH[1]}"
      while true; do
        env_rhs="${env_rhs#"${env_rhs%%[![:space:]]*}"}"
        [ -n "${env_rhs}" ] || break
        if [[ "${env_rhs}" == \"* ]]; then
          env_rhs="${env_rhs:1}"
          if [[ "${env_rhs}" == *\"* ]]; then
            token_kv="${env_rhs%%\"*}"
            env_rhs="${env_rhs#*\"}"
          else
            token_kv="${env_rhs}"
            env_rhs=""
          fi
        elif [[ "${env_rhs}" == \'* ]]; then
          env_rhs="${env_rhs:1}"
          if [[ "${env_rhs}" == *\'* ]]; then
            token_kv="${env_rhs%%\'*}"
            env_rhs="${env_rhs#*\'}"
          else
            token_kv="${env_rhs}"
            env_rhs=""
          fi
        else
          token_kv="${env_rhs%%[[:space:]]*}"
          if [ "${token_kv}" = "${env_rhs}" ]; then
            env_rhs=""
          else
            env_rhs="${env_rhs#*[[:space:]]}"
          fi
        fi
        case "${token_kv}" in
          *=*)
            k="${token_kv%%=*}"
            v="${token_kv#*=}"
            _v1_capture_env_kv "${k}" "${v}"
            ;;
        esac
      done
    elif [[ "${trimmed_line}" =~ ^EnvironmentFile[[:space:]]*=(.*)$ ]]; then
      ef_rhs="${BASH_REMATCH[1]}"
      ef_rhs="${ef_rhs#"${ef_rhs%%[![:space:]]*}"}"
      ef_rhs="${ef_rhs%"${ef_rhs##*[![:space:]]}"}"
      restore_noglob=0
      case "$-" in *f*) restore_noglob=1 ;; esac
      set -f
      for ef_tok in ${ef_rhs}; do
        ef_path="${ef_tok#-}"
        if [ -f "${ef_path}" ] && [ ! -L "${ef_path}" ]; then
          _parse_env_file_kv "${ef_path}" "_v1_capture_env_kv"
        fi
      done
      if [ "${restore_noglob}" -eq 0 ]; then
        set +f
      fi
    fi
  done <"${unit_file}"
}

_v1_scan_run_sh() {
  local run_sh="$1"
  local raw_line trimmed key val
  while IFS= read -r raw_line || [ -n "${raw_line}" ]; do
    raw_line="${raw_line%$'\r'}"
    trimmed="${raw_line#"${raw_line%%[![:space:]]*}"}"
    trimmed="${trimmed%"${trimmed##*[![:space:]]}"}"
    case "${trimmed}" in
      '' | '#'*) continue ;;
    esac
    if [[ "${trimmed}" =~ ^export[[:space:]]+(.*)$ ]]; then
      trimmed="${BASH_REMATCH[1]}"
      trimmed="${trimmed#"${trimmed%%[![:space:]]*}"}"
    fi
    if [[ "${trimmed}" =~ ^(USAGE_DATA_DIR|CPAMP_DATA_DIR|USAGE_DB_PATH|CPA_MANAGER_CONFIG)=(.*)$ ]]; then
      key="${BASH_REMATCH[1]}"
      val="${BASH_REMATCH[2]}"
      val="${val#"${val%%[![:space:]]*}"}"
      val="${val%"${val##*[![:space:]]}"}"
      if [[ "${val}" == \'*\' ]] && [ "${#val}" -ge 2 ]; then
        val="${val#\'}"
        val="${val%\'}"
      elif [[ "${val}" == \"*\" ]] && [ "${#val}" -ge 2 ]; then
        val="${val#\"}"
        val="${val%\"}"
      fi
      val="${val//\\ / }"
      case "${val}" in
        /*) _v1_capture_env_kv "${key}" "${val}" ;;
      esac
    fi
  done <"${run_sh}"
}

_v1_extract_json_datadir() {
  local cfg_file="$1"
  local raw_dir="" cfg_dir=""
  if [ -L "${cfg_file}" ] || [ ! -f "${cfg_file}" ]; then
    return 1
  fi
  raw_dir="$(_extract_json_string_field "${cfg_file}" "dataDir")"
  [ -n "${raw_dir}" ] || return 1
  case "${raw_dir}" in
    /*)
      printf '%s\n' "${raw_dir}"
      return 0
      ;;
    *)
      cfg_dir="$(dirname "${cfg_file}")"
      if [ -d "${cfg_dir}/${raw_dir}" ] && [ ! -L "${cfg_dir}/${raw_dir}" ]; then
        resolve_path "${cfg_dir}/${raw_dir}"
        return 0
      fi
      ;;
  esac
  return 1
}

_detect_v1_data_dir() {
  local from_home="$1"
  local from_service="$2"
  local unit_dir="$3"
  local cand="" cfg_cand=""

  _v1_scan_data_dir=""
  _v1_scan_db_path=""
  _v1_scan_config_path=""

  for cand in \
    "${unit_dir}/${from_service}" \
    "/etc/systemd/system/${from_service}" \
    "/usr/lib/systemd/system/${from_service}" \
    "/lib/systemd/system/${from_service}" \
    "${from_home}/${from_service}"; do
    if [ -L "${cand}" ]; then
      echo "Refusing symlinked 1.x systemd unit: ${cand}" >&2
      exit 1
    fi
    if [ -f "${cand}" ]; then
      _v1_scan_systemd_unit "${cand}"
      break
    fi
  done

  if [ -z "${_v1_scan_data_dir}" ] && [ -z "${_v1_scan_db_path}" ]; then
    if [ -L "${from_home}/run.sh" ]; then
      echo "Refusing symlinked 1.x run script: ${from_home}/run.sh" >&2
      exit 1
    fi
    if [ -f "${from_home}/run.sh" ]; then
      _v1_scan_run_sh "${from_home}/run.sh"
    fi
  fi

  if [ -n "${_v1_scan_data_dir}" ]; then
    printf '%s\n' "${_v1_scan_data_dir}"
    return 0
  fi
  if [ -n "${_v1_scan_db_path}" ]; then
    dirname "${_v1_scan_db_path}"
    return 0
  fi
  if [ -n "${_v1_scan_config_path}" ]; then
    if cfg_cand="$(_v1_extract_json_datadir "${_v1_scan_config_path}" 2>/dev/null)"; then
      printf '%s\n' "${cfg_cand}"
      return 0
    fi
  fi
  for cfg_cand in "${from_home}/config.json" "${from_home}"/runtime/*/config.json; do
    [ -e "${cfg_cand}" ] || [ -L "${cfg_cand}" ] || continue
    if [ -L "${cfg_cand}" ]; then
      echo "Refusing symlinked 1.x config file: ${cfg_cand}" >&2
      exit 1
    fi
    if _v1_extract_json_datadir "${cfg_cand}" 2>/dev/null; then
      return 0
    fi
  done

  printf '%s/data\n' "${from_home}"
}

_is_wildcard_listen_host() {
  case "$1" in
    '' | 0.0.0.0 | '[::]' | '::') return 0 ;;
    *) return 1 ;;
  esac
}

_public_origin_host() {
  local raw="$1"
  local authority="${raw#"${raw%%[![:space:]]*}"}"
  authority="${authority%"${authority##*[![:space:]]}"}"
  if [[ "${authority}" =~ ^[hH][tT][tT][pP][sS]?://(.*)$ ]]; then
    authority="${BASH_REMATCH[1]}"
  fi
  authority="${authority%%/*}"
  authority="${authority%%\?*}"
  authority="${authority%%#*}"
  authority="${authority##*@}"
  if [[ "${authority}" == \[* ]]; then
    if [[ "${authority}" == *\]* ]]; then
      printf '%s\n' "${authority%%\]*}]"
    else
      printf '%s\n' "${authority}"
    fi
    return 0
  fi
  printf '%s\n' "${authority%%:*}"
}

_validate_v1_cpa_version() {
  local ver="$1"
  local semver_re='^[vV]?([0-9]{1,9})\.([0-9]{1,9})\.([0-9]{1,9})(-[0-9A-Za-z._-]+)?(\+[0-9A-Za-z.+_-]+)?$'
  local major minor patch pre

  require_safe_unit_value "1.x CPA version" "${ver}"
  if ! [[ "${ver}" =~ ${semver_re} ]]; then
    echo "Invalid 1.x CPA release version: ${ver} (expected exact v8.x semver, e.g., 8.0.63 or v8.0.63)" >&2
    exit 1
  fi
  major="$((10#${BASH_REMATCH[1]}))"
  minor="$((10#${BASH_REMATCH[2]}))"
  patch="$((10#${BASH_REMATCH[3]}))"
  pre="${BASH_REMATCH[4]:-}"
  if [ "${major}" -lt 8 ] || { [ "${major}" -eq 8 ] && [ "${minor}" -eq 0 ] && [ "${patch}" -eq 0 ] && [ -n "${pre}" ]; }; then
    echo "Unsupported 1.x CPA release (${ver}): CPA must be v8.0.0 or a later v8 release" >&2
    exit 1
  fi
  if [ "${major}" -ne 8 ]; then
    echo "Unsupported 1.x CPA major release (${ver}): only CPA v8 releases (v8.0.0 or later v8) are supported" >&2
    exit 1
  fi
}

_v1_cpa_cfg_version_state=""
_v1_cpa_cfg_version_observed=""
_inspect_v1_cpa_config_version() {
  local config_path="$1"
  local utf8_bom raw_line val line_no=0
  local seen_doc_start=0 seen_doc_content=0 key_count=0
  local doc_end_re='^\.\.\.([[:space:]]|$)'
  local doc_start_re='^---([[:space:]]|$)'
  local blank_or_comment_re='^[[:space:]]*(#.*)?$'
  local key_re='^(config-version|"config-version"|'\''config-version'\'')[[:space:]]*:([[:space:]].*|$)'
  local inline_comment_re='[[:space:]]+#.*$'

  _v1_cpa_cfg_version_state="v7_unversioned"
  _v1_cpa_cfg_version_observed=""

  if [ ! -r "${config_path}" ]; then
    echo "Refusing migrate-from-v1: cannot read 1.x CPA config.yaml: ${config_path}" >&2
    exit 1
  fi

  utf8_bom="$(printf '\357\273\277')"
  while IFS= read -r raw_line || [ -n "${raw_line}" ]; do
    line_no=$((line_no + 1))
    if [ "${line_no}" -eq 1 ]; then
      raw_line="${raw_line#"${utf8_bom}"}"
    fi
    raw_line="${raw_line%$'\r'}"
    if [[ "${raw_line}" =~ ${doc_end_re} ]]; then
      break
    fi
    if [[ "${raw_line}" =~ ${doc_start_re} ]]; then
      if [ "${seen_doc_start}" -eq 1 ] || [ "${seen_doc_content}" -eq 1 ]; then
        break
      fi
      seen_doc_start=1
      continue
    fi
    if [[ "${raw_line}" =~ ${blank_or_comment_re} ]]; then
      continue
    fi
    if [ "${seen_doc_start}" -eq 0 ] && [ "${seen_doc_content}" -eq 0 ] && [[ "${raw_line}" == %* ]]; then
      continue
    fi
    seen_doc_content=1
    if [[ "${raw_line}" =~ ${key_re} ]]; then
      key_count=$((key_count + 1))
      if [ "${key_count}" -gt 1 ]; then
        _v1_cpa_cfg_version_state="unsupported"
        _v1_cpa_cfg_version_observed="duplicate config-version"
        return 0
      fi
      val="${BASH_REMATCH[2]}"
      if [[ "${val}" =~ ${inline_comment_re} ]]; then
        val="${val%"${BASH_REMATCH[0]}"}"
      fi
      val="${val#"${val%%[![:space:]]*}"}"
      val="${val%"${val##*[![:space:]]}"}"
      if [ "${val}" = "8" ]; then
        _v1_cpa_cfg_version_state="v8_explicit"
        _v1_cpa_cfg_version_observed="8"
      else
        val="${val//[[:cntrl:]]/}"
        _v1_cpa_cfg_version_state="unsupported"
        _v1_cpa_cfg_version_observed="${val:-<empty>}"
        return 0
      fi
    fi
  done <"${config_path}"
}

_path_matches_cpa_dir() {
  local candidate="$1"
  local base_dir="$2"

  candidate="${candidate% (deleted)}"
  [ -n "${candidate}" ] && [ -n "${base_dir}" ] || return 1
  if [ "${candidate}" = "${base_dir}" ]; then
    return 0
  fi
  case "${candidate}" in
    "${base_dir}/"*) return 0 ;;
    *) return 1 ;;
  esac
}

_is_cpa_process_name() {
  local name="$1"
  local restore_ncm=0 rc=1

  shopt -q nocasematch && restore_ncm=1
  shopt -s nocasematch
  case "${name}" in
    cli-proxy-api* | cliproxyapi*) rc=0 ;;
  esac
  [ "${restore_ncm}" -eq 0 ] && shopt -u nocasematch
  return "${rc}"
}

_find_live_cpa_pids() {
  local cpa_dir="$1"
  local restore_noglob=0

  if [ -n "${CPAMP_TEST_CPA_LIVE_PIDS:-}" ]; then
    local hooked="${CPAMP_TEST_CPA_LIVE_PIDS//,/ }"
    local out="" tok
    case "$-" in *f*) restore_noglob=1 ;; esac
    set -f
    for tok in ${hooked}; do
      [ -n "${tok}" ] || continue
      out="${out:+${out} }${tok}"
    done
    [ "${restore_noglob}" -eq 0 ] && set +f
    if [ -n "${out}" ]; then
      printf '%s\n' "${out}"
    fi
    return 0
  fi

  if [ "$(uname -s)" != "Linux" ] || [ ! -d /proc ] || [ ! -r /proc ]; then
    return 0
  fi
  while [ "${cpa_dir}" != "/" ] && [ "${cpa_dir%/}" != "${cpa_dir}" ]; do
    cpa_dir="${cpa_dir%/}"
  done
  [ -n "${cpa_dir}" ] || return 0

  local ancestors="|"
  local cur="${BASHPID:-$$}"
  local depth=0 stat_line after_comm _proc_state ppid
  while [ -n "${cur}" ] && [ "${depth}" -lt 64 ]; do
    case "${cur}" in
      '' | *[!0-9]*) break ;;
    esac
    case "${ancestors}" in
      *"|${cur}|"*) break ;;
    esac
    ancestors="${ancestors}${cur}|"
    [ "${cur}" = "1" ] && break
    [ -r "/proc/${cur}/stat" ] || break
    stat_line="$(cat "/proc/${cur}/stat" 2>/dev/null || true)"
    [ -n "${stat_line}" ] || break
    after_comm="${stat_line##*)}"
    read -r _proc_state ppid _ <<<"${after_comm}" || break
    cur="${ppid:-}"
    depth=$((depth + 1))
  done
  case "${ancestors}" in
    *"|$$|"*) ;;
    *) ancestors="${ancestors}$$|" ;;
  esac

  local entry pid exe_target exe_clean exe_base comm_name matched cwd_target cmd_arg fd_link fd_target label matches=""
  case "$-" in *f*) restore_noglob=1 ;; esac
  set +f
  for entry in /proc/[0-9]*; do
    [ -d "${entry}" ] || continue
    pid="${entry#/proc/}"
    case "${pid}" in
      '' | *[!0-9]*) continue ;;
    esac
    case "${ancestors}" in
      *"|${pid}|"*) continue ;;
    esac

    matched=0
    exe_target="$(readlink "${entry}/exe" 2>/dev/null || true)"
    exe_clean="${exe_target% (deleted)}"
    exe_base="${exe_clean##*/}"
    if [ -n "${exe_clean}" ]; then
      case "${exe_clean}" in
        "${cpa_dir}/"*) matched=1 ;;
      esac
    fi

    comm_name=""
    if [ "${matched}" -eq 0 ]; then
      if [ -r "${entry}/comm" ]; then
        { IFS= read -r comm_name <"${entry}/comm"; } 2>/dev/null || comm_name=""
        comm_name="${comm_name%$'\r'}"
      fi
      if _is_cpa_process_name "${comm_name}" || _is_cpa_process_name "${exe_base}"; then
        cwd_target="$(readlink "${entry}/cwd" 2>/dev/null || true)"
        if _path_matches_cpa_dir "${cwd_target}" "${cpa_dir}"; then
          matched=1
        fi
        if [ "${matched}" -eq 0 ] && [ -r "${entry}/cmdline" ]; then
          {
            while IFS= read -r -d '' cmd_arg || [ -n "${cmd_arg}" ]; do
              if _path_matches_cpa_dir "${cmd_arg}" "${cpa_dir}"; then
                matched=1
                break
              fi
              case "${cmd_arg}" in
                *=*)
                  if _path_matches_cpa_dir "${cmd_arg#*=}" "${cpa_dir}"; then
                    matched=1
                    break
                  fi
                  ;;
              esac
            done <"${entry}/cmdline"
          } 2>/dev/null || true
        fi
        if [ "${matched}" -eq 0 ] && [ -d "${entry}/fd" ] && [ -r "${entry}/fd" ]; then
          for fd_link in "${entry}/fd/"*; do
            [ -L "${fd_link}" ] || continue
            fd_target="$(readlink "${fd_link}" 2>/dev/null || true)"
            if _path_matches_cpa_dir "${fd_target}" "${cpa_dir}"; then
              matched=1
              break
            fi
          done
        fi
      fi
    fi

    if [ "${matched}" -eq 1 ]; then
      label="${comm_name:-${exe_base:-cpa}}"
      matches="${matches:+${matches} }${pid}(${label})"
    fi
  done
  [ "${restore_noglob}" -eq 1 ] && set -f
  if [ -n "${matches}" ]; then
    printf '%s\n' "${matches}"
  fi
}

_write_migrate_manifest() {
  local manifest_path="$1"
  local tmp_file="${manifest_path}.tmp.$$"

  if [ -L "${manifest_path}" ] || [ -L "${tmp_file}" ]; then
    echo "Refusing symlinked migration manifest path: ${manifest_path}" >&2
    exit 1
  fi
  {
    printf 'manifest_version\t1\n'
    printf 'from_home\t%s\n' "${_mig_from_home}"
    printf 'from_service\t%s\n' "${_mig_from_service}"
    printf 'from_data_dir\t%s\n' "${_mig_from_data_dir}"
    printf 'from_cpa_dir\t%s\n' "${_mig_from_cpa_dir}"
    if [ -n "${_mig_from_cpa_version:-}" ]; then
      printf 'from_cpa_version\t%s\n' "${_mig_from_cpa_version}"
    fi
    if [ -n "${_mig_from_cpa_service:-}" ]; then
      printf 'from_cpa_service\t%s\n' "${_mig_from_cpa_service}"
      printf 'from_cpa_service_was_active\t%s\n' "${_mig_from_cpa_active:-false}"
      printf 'from_cpa_service_was_enabled\t%s\n' "${_mig_from_cpa_enabled:-false}"
    fi
    printf 'source_version\t%s\n' "${_mig_source_version}"
    printf 'from_service_was_active\t%s\n' "${_mig_from_active}"
    printf 'from_service_was_enabled\t%s\n' "${_mig_from_enabled}"
    printf 'target_home\t%s\n' "${_mig_target_home}"
    printf 'target_data_dir\t%s\n' "${_mig_target_data_dir}"
    if [ -n "${_mig_target_run_dir:-}" ]; then
      printf 'target_run_dir\t%s\n' "${_mig_target_run_dir}"
    fi
    printf 'bundle_dir\t%s\n' "${_mig_bundle_dir}"
    printf 'v2_service\t%s\n' "${_mig_v2_service}"
    printf 'unit_dir\t%s\n' "${_mig_unit_dir}"
    printf 'public_origin\t%s\n' "${_mig_public_origin}"
    if [ -n "${_mig_http_addr:-}" ]; then
      printf 'http_addr\t%s\n' "${_mig_http_addr}"
    fi
    printf 'phase\t%s\n' "${_mig_phase}"
  } >"${tmp_file}"
  chmod 0600 "${tmp_file}"
  if [ "$(id -u)" -eq 0 ]; then
    chown -h 0:0 "${tmp_file}" 2>/dev/null || true
  fi
  mv -f "${tmp_file}" "${manifest_path}"
  chmod 0600 "${manifest_path}"
}

_read_migrate_manifest() {
  local manifest_path="$1"
  local line k v rest
  local seen_keys="|"

  if [ -L "${manifest_path}" ] || [ ! -f "${manifest_path}" ]; then
    echo "Missing or unsafe migration state manifest: ${manifest_path}" >&2
    exit 1
  fi

  _mig_manifest_version=""
  _mig_from_home=""
  _mig_from_service=""
  _mig_from_data_dir=""
  _mig_from_cpa_dir=""
  _mig_from_cpa_version=""
  _mig_from_cpa_service=""
  _mig_from_cpa_active="false"
  _mig_from_cpa_enabled="false"
  _mig_source_version=""
  _mig_from_active=""
  _mig_from_enabled=""
  _mig_target_home=""
  _mig_target_data_dir=""
  _mig_target_run_dir=""
  _mig_bundle_dir=""
  _mig_v2_service=""
  _mig_unit_dir=""
  _mig_public_origin=""
  _mig_http_addr=""
  _mig_phase=""

  while IFS= read -r line || [ -n "${line}" ]; do
    line="${line%$'\r'}"
    [ -n "${line}" ] || continue
    case "${line}" in
      *$'\t'*) ;;
      *)
        echo "Corrupt migration manifest (missing tab separator): ${manifest_path}" >&2
        exit 1
        ;;
    esac
    k="${line%%$'\t'*}"
    rest="${line#*$'\t'}"
    case "${rest}" in
      *$'\t'*)
        echo "Corrupt migration manifest (unexpected tab in value for ${k}): ${manifest_path}" >&2
        exit 1
        ;;
    esac
    v="${rest}"
    case "${v}" in
      *[[:cntrl:]]*)
        echo "Corrupt migration manifest (control character in ${k}): ${manifest_path}" >&2
        exit 1
        ;;
    esac
    case "${seen_keys}" in
      *"|${k}|"*)
        echo "Corrupt migration manifest (duplicate key ${k}): ${manifest_path}" >&2
        exit 1
        ;;
    esac
    seen_keys="${seen_keys}${k}|"
    case "${k}" in
      manifest_version) _mig_manifest_version="${v}" ;;
      from_home) _mig_from_home="${v}" ;;
      from_service) _mig_from_service="${v}" ;;
      from_data_dir) _mig_from_data_dir="${v}" ;;
      from_cpa_dir) _mig_from_cpa_dir="${v}" ;;
      from_cpa_version) _mig_from_cpa_version="${v}" ;;
      from_cpa_service) _mig_from_cpa_service="${v}" ;;
      from_cpa_service_was_active) _mig_from_cpa_active="${v}" ;;
      from_cpa_service_was_enabled) _mig_from_cpa_enabled="${v}" ;;
      source_version) _mig_source_version="${v}" ;;
      from_service_was_active) _mig_from_active="${v}" ;;
      from_service_was_enabled) _mig_from_enabled="${v}" ;;
      target_home) _mig_target_home="${v}" ;;
      target_data_dir) _mig_target_data_dir="${v}" ;;
      target_run_dir) _mig_target_run_dir="${v}" ;;
      bundle_dir) _mig_bundle_dir="${v}" ;;
      v2_service) _mig_v2_service="${v}" ;;
      unit_dir) _mig_unit_dir="${v}" ;;
      public_origin) _mig_public_origin="${v}" ;;
      http_addr) _mig_http_addr="${v}" ;;
      phase) _mig_phase="${v}" ;;
      *)
        echo "Corrupt migration manifest (unknown key ${k}): ${manifest_path}" >&2
        exit 1
        ;;
    esac
  done <"${manifest_path}"

  if [ "${_mig_manifest_version}" != "1" ]; then
    echo "Unsupported or missing migration manifest_version in ${manifest_path}" >&2
    exit 1
  fi
  if [ -z "${_mig_from_home}" ] || [ -z "${_mig_from_service}" ] ||
    [ -z "${_mig_from_data_dir}" ] || [ -z "${_mig_target_home}" ] ||
    [ -z "${_mig_target_data_dir}" ] || [ -z "${_mig_bundle_dir}" ] ||
    [ -z "${_mig_v2_service}" ] || [ -z "${_mig_unit_dir}" ]; then
    echo "Corrupt migration manifest (missing required fields): ${manifest_path}" >&2
    exit 1
  fi
  case "${_mig_from_active}" in
    true | false | unknown) ;;
    *) echo "Corrupt migration manifest (invalid from_service_was_active): ${manifest_path}" >&2; exit 1 ;;
  esac
  case "${_mig_from_enabled}" in
    true | false | unknown) ;;
    *) echo "Corrupt migration manifest (invalid from_service_was_enabled): ${manifest_path}" >&2; exit 1 ;;
  esac
  case "${_mig_phase}" in
    stopped | preflighted | copied-in | reconcile-pending | reconciled | deployed | rolled-back) ;;
    *) echo "Corrupt migration manifest (invalid phase ${_mig_phase}): ${manifest_path}" >&2; exit 1 ;;
  esac
  require_install_service_name "${_mig_from_service}"
  require_install_service_name "${_mig_v2_service}"
  require_absolute_install_path "recorded from_home" "${_mig_from_home}"
  require_absolute_install_path "recorded from_data_dir" "${_mig_from_data_dir}"
  require_absolute_install_path "recorded target_home" "${_mig_target_home}"
  require_absolute_install_path "recorded target_data_dir" "${_mig_target_data_dir}"
  if [ -n "${_mig_target_run_dir}" ]; then
    require_absolute_install_path "recorded target_run_dir" "${_mig_target_run_dir}"
  fi
  require_absolute_install_path "recorded bundle_dir" "${_mig_bundle_dir}"
  require_absolute_install_path "recorded unit_dir" "${_mig_unit_dir}"
  if [ -n "${_mig_from_cpa_dir}" ]; then
    require_absolute_install_path "recorded from_cpa_dir" "${_mig_from_cpa_dir}"
  fi
  if [ -n "${_mig_from_cpa_version}" ]; then
    _validate_v1_cpa_version "${_mig_from_cpa_version}"
  fi
  if [ -n "${_mig_from_cpa_service}" ]; then
    require_install_service_name "${_mig_from_cpa_service}"
    case "${_mig_from_cpa_active}" in
      true | false | unknown) ;;
      *) echo "Corrupt migration manifest (invalid from_cpa_service_was_active): ${manifest_path}" >&2; exit 1 ;;
    esac
    case "${_mig_from_cpa_enabled}" in
      true | false | unknown) ;;
      *) echo "Corrupt migration manifest (invalid from_cpa_service_was_enabled): ${manifest_path}" >&2; exit 1 ;;
    esac
  else
    case "${_mig_from_cpa_active}" in
      '' | true | false | unknown) ;;
      *) echo "Corrupt migration manifest (invalid from_cpa_service_was_active): ${manifest_path}" >&2; exit 1 ;;
    esac
    case "${_mig_from_cpa_enabled}" in
      '' | true | false | unknown) ;;
      *) echo "Corrupt migration manifest (invalid from_cpa_service_was_enabled): ${manifest_path}" >&2; exit 1 ;;
    esac
  fi
  if [ -n "${_mig_http_addr}" ]; then
    require_unit_address "recorded http_addr" "${_mig_http_addr}" "false"
  fi
}

_upsert_cpamp_env() {
  local env_path="$1"
  local worker_socket="$2"
  local source_root="$3"
  local bundle_dir="$4"
  local cpa_root="$5"
  local public_origin="$6"
  local cpa_version="${7:-}"
  local http_addr="${8:-}"
  local tmp_file="${env_path}.tmp.$$"
  local existing_origin=""
  local raw_line trimmed key

  if [ -L "${env_path}" ]; then
    echo "Refusing symlinked cpamp.env file: ${env_path}" >&2
    exit 1
  fi
  if [ -e "${env_path}" ] && [ ! -f "${env_path}" ]; then
    echo "Refusing non-regular cpamp.env path: ${env_path}" >&2
    exit 1
  fi

  if [ -L "${tmp_file}" ]; then
    echo "Refusing symlinked temporary cpamp.env file: ${tmp_file}" >&2
    exit 1
  fi

  : >"${tmp_file}"
  if [ -f "${env_path}" ]; then
    while IFS= read -r raw_line || [ -n "${raw_line}" ]; do
      raw_line="${raw_line%$'\r'}"
      trimmed="${raw_line#"${raw_line%%[![:space:]]*}"}"
      if [[ "${trimmed}" =~ ^(export[[:space:]]+)?([A-Za-z_][A-Za-z0-9_]*)=(.*)$ ]]; then
        key="${BASH_REMATCH[2]}"
        case "${key}" in
          CPAMP_UPGRADE_WORKER_SOCKET | CPAMP_UPGRADE_SOURCE_ROOT | CPAMP_UPGRADE_BUNDLE_DIR | \
          CPAMP_UPGRADE_CPA_ROOT | CPAMP_UPGRADE_CPA_VERSION | CPAMP_UPGRADE_MANAGER_UID | \
          CPAMP_UPGRADE_MANAGER_GID | CPAMP_LEGACY_ROOT)
            continue
            ;;
          HTTP_ADDR)
            if [ -n "${http_addr}" ]; then
              continue
            fi
            ;;
          CPAMP_PUBLIC_ORIGIN)
            if [ -z "${public_origin}" ]; then
              existing_origin="${BASH_REMATCH[3]}"
              existing_origin="${existing_origin#\"}"
              existing_origin="${existing_origin%\"}"
              existing_origin="${existing_origin#\'}"
              existing_origin="${existing_origin%\'}"
              printf '%s\n' "${raw_line}" >>"${tmp_file}"
            fi
            continue
            ;;
        esac
      fi
      printf '%s\n' "${raw_line}" >>"${tmp_file}"
    done <"${env_path}"
  fi

  require_safe_unit_value "CPAMP_UPGRADE_WORKER_SOCKET" "${worker_socket}"
  require_safe_unit_value "CPAMP_UPGRADE_SOURCE_ROOT" "${source_root}"
  require_safe_unit_value "CPAMP_UPGRADE_BUNDLE_DIR" "${bundle_dir}"
  printf 'CPAMP_UPGRADE_WORKER_SOCKET=%s\n' "${worker_socket}" >>"${tmp_file}"
  printf 'CPAMP_UPGRADE_SOURCE_ROOT=%s\n' "${source_root}" >>"${tmp_file}"
  printf 'CPAMP_UPGRADE_BUNDLE_DIR=%s\n' "${bundle_dir}" >>"${tmp_file}"
  printf 'CPAMP_UPGRADE_MANAGER_UID=0\n' >>"${tmp_file}"
  printf 'CPAMP_UPGRADE_MANAGER_GID=0\n' >>"${tmp_file}"
  if [ -n "${cpa_root}" ]; then
    require_safe_unit_value "CPAMP_UPGRADE_CPA_ROOT" "${cpa_root}"
    printf 'CPAMP_UPGRADE_CPA_ROOT=%s\n' "${cpa_root}" >>"${tmp_file}"
  fi
  if [ -n "${cpa_version}" ]; then
    require_safe_unit_value "CPAMP_UPGRADE_CPA_VERSION" "${cpa_version}"
    printf 'CPAMP_UPGRADE_CPA_VERSION=%s\n' "${cpa_version}" >>"${tmp_file}"
  fi
  if [ -n "${public_origin}" ]; then
    require_safe_unit_value "CPAMP_PUBLIC_ORIGIN" "${public_origin}"
    printf 'CPAMP_PUBLIC_ORIGIN=%s\n' "${public_origin}" >>"${tmp_file}"
  fi
  if [ -n "${http_addr}" ]; then
    require_safe_unit_value "HTTP_ADDR" "${http_addr}"
    printf 'HTTP_ADDR=%s\n' "${http_addr}" >>"${tmp_file}"
  fi
  chmod 0600 "${tmp_file}"
  if [ "$(id -u)" -eq 0 ]; then
    chown -h 0:0 "${tmp_file}" 2>/dev/null || true
  fi
  mv -f "${tmp_file}" "${env_path}"
  chmod 0600 "${env_path}"

  if [ -z "${public_origin}" ] && [ -n "${existing_origin}" ]; then
    _mig_effective_public_origin="${existing_origin}"
  else
    _mig_effective_public_origin="${public_origin}"
  fi
}

_stage_bundle_to_target_home() {
  local src_bundle="$1"
  local dst_home="$2"
  local sym item
  local stage_dir="${dst_home}/.migrate-stage.$$"
  local release_items=(
    bin
    share
    licenses
    docs
    cpamp-native-launcher
    cpampctl
    cpamp.service
    README.md
    README_CN.md
    README_JA.md
    LICENSE
    THIRD_PARTY_NOTICES.txt
  )

  sym="$(find "${src_bundle}" -type l -print 2>/dev/null | sed -n '1p')"
  if [ -n "${sym}" ]; then
    echo "Invalid v2 release bundle: refusing symlink ${sym}" >&2
    exit 1
  fi
  if [ -e "${stage_dir}" ] || [ -L "${stage_dir}" ]; then
    echo "Refusing pre-existing migration stage directory: ${stage_dir}" >&2
    exit 1
  fi
  _cpamp_migrate_stage_dir="${stage_dir}"
  (umask 022 && mkdir -m 0755 "${stage_dir}")

  local copied_items=()
  for item in "${release_items[@]}"; do
    if [ -L "${src_bundle}/${item}" ]; then
      echo "Invalid v2 release bundle: refusing symlink ${src_bundle}/${item}" >&2
      exit 1
    fi
    if [ -e "${src_bundle}/${item}" ]; then
      cp -R "${src_bundle}/${item}" "${stage_dir}/${item}"
      copied_items+=("${item}")
    fi
  done

  chmod -R go-w "${stage_dir}"
  find "${stage_dir}" -type d -exec chmod 0755 {} +
  find "${stage_dir}" -type f -exec chmod 0644 {} +
  find "${stage_dir}/bin" -type f -exec chmod 0755 {} +
  if [ -f "${stage_dir}/cpamp-native-launcher" ]; then
    chmod 0755 "${stage_dir}/cpamp-native-launcher"
  fi
  if [ -f "${stage_dir}/cpampctl" ]; then
    chmod 0755 "${stage_dir}/cpampctl"
  fi
  if [ "$(id -u)" -eq 0 ]; then
    chown -R -h 0:0 "${stage_dir}"
  fi
  verify_staged_release_dir "${stage_dir}"

  if [ "${#copied_items[@]}" -gt 0 ]; then
    for item in "${copied_items[@]}"; do
      if [ -e "${dst_home}/${item}" ] || [ -L "${dst_home}/${item}" ]; then
        rm -rf "${dst_home}/${item}"
      fi
      mv "${stage_dir}/${item}" "${dst_home}/${item}"
    done
  fi
  rm -rf "${stage_dir}"
  _cpamp_migrate_stage_dir=""
}

_print_preflight_blocked_summary() {
  local raw_json="${1:-}"
  [ -n "${raw_json}" ] || return 0
  if command -v python3 >/dev/null 2>&1; then
    python3 -c '
import json, sys
raw = sys.stdin.read().strip()
try:
    data = json.loads(raw)
except Exception:
    sys.exit(0)
if not isinstance(data, dict):
    sys.exit(0)
blocked = [str(x) for x in (data.get("blocked") or []) if x]
if blocked:
    print("Preflight blocked codes: " + ", ".join(blocked))
unexpected = [str(x) for x in (data.get("unexpectedTables") or []) if x]
if unexpected:
    print("Unexpected tables (outside verified v1.14.x): " + ", ".join(unexpected))
    print("Hint: only verified CPAMP v1.14.x tables are admitted; verify the source database was not modified by external tools, forks, or v2.")
for chk in (data.get("checks") or []):
    if isinstance(chk, dict) and chk.get("status") == "blocked":
        name = chk.get("name", "")
        code = chk.get("code", "")
        detail = chk.get("detail", "")
        print(f"Blocked check [{name}] ({code}): {detail}")
' <<< "${raw_json}" >&2 && return 0
  fi
  if command -v node >/dev/null 2>&1; then
    node -e '
const fs = require("fs");
const raw = fs.readFileSync(0, "utf8").trim();
let data;
try { data = JSON.parse(raw); } catch { process.exit(0); }
if (!data || typeof data !== "object") process.exit(0);
const blocked = Array.isArray(data.blocked) ? data.blocked.filter(Boolean) : [];
if (blocked.length) console.log("Preflight blocked codes: " + blocked.join(", "));
const unexpected = Array.isArray(data.unexpectedTables) ? data.unexpectedTables.filter(Boolean) : [];
if (unexpected.length) {
  console.log("Unexpected tables (outside verified v1.14.x): " + unexpected.join(", "));
  console.log("Hint: only verified CPAMP v1.14.x tables are admitted; verify the source database was not modified by external tools, forks, or v2.");
}
for (const chk of (Array.isArray(data.checks) ? data.checks : [])) {
  if (chk && chk.status === "blocked") {
    console.log(`Blocked check [${chk.name || ""}] (${chk.code || ""}): ${chk.detail || ""}`);
  }
}
' <<< "${raw_json}" >&2 && return 0
  fi
  local re_blocked='"blocked"[[:space:]]*:[[:space:]]*\[([^]]*)\]'
  if [[ "${raw_json}" =~ ${re_blocked} ]]; then
    local cleaned_blocked
    cleaned_blocked="$(printf '%s' "${BASH_REMATCH[1]}" | tr -d '"[:space:]')"
    [ -n "${cleaned_blocked}" ] && echo "Preflight blocked codes: ${cleaned_blocked}" >&2
  fi
  local re_unexpected='"unexpectedTables"[[:space:]]*:[[:space:]]*\[([^]]*)\]'
  if [[ "${raw_json}" =~ ${re_unexpected} ]]; then
    local cleaned_unexpected
    cleaned_unexpected="$(printf '%s' "${BASH_REMATCH[1]}" | tr -d '"[:space:]')"
    if [ -n "${cleaned_unexpected}" ]; then
      echo "Unexpected tables (outside verified v1.14.x): ${cleaned_unexpected}" >&2
      echo "Hint: only verified CPAMP v1.14.x tables are admitted; verify the source database was not modified by external tools, forks, or v2." >&2
    fi
  fi
}

_json_escape_fallback() {
  local s="$1"
  s="${s//\\/\\\\}"
  s="${s//\"/\\\"}"
  s="${s//$'\n'/\\n}"
  s="${s//$'\r'/\\r}"
  s="${s//$'\t'/\\t}"
  printf '%s' "${s}"
}

_shell_quote_posix() {
  local s="$1"
  printf "'%s'" "$(printf '%s' "${s}" | sed "s/'/'\\\\''/g")"
}

_parse_darwin_preflight_json() {
  local json_file="$1"
  if ! command -v python3 >/dev/null 2>&1; then
    printf 'error:python3_missing\n'
    return 0
  fi
  python3 - "$json_file" <<'PY'
import json, sys
def no_dups(pairs):
    d = {}
    for k, v in pairs:
        if k in d:
            raise ValueError("duplicate key")
        d[k] = v
    return d
def reject_const(val):
    raise ValueError(f"invalid constant: {val}")
try:
    with open(sys.argv[1], "r", encoding="utf-8") as fh:
        obj = json.load(fh, object_pairs_hook=no_dups, parse_constant=reject_const)
except Exception:
    print("error:invalid_json")
    sys.exit(0)
if not isinstance(obj, dict):
    print("error:invalid_json")
elif isinstance(obj.get("ready"), bool) and obj["ready"] is True:
    print("ok")
elif isinstance(obj.get("ready"), bool) and obj["ready"] is False:
    print("blocked")
else:
    print("error:missing_ready")
PY
}

_parse_darwin_reconcile_json() {
  local rc="$1"
  local json_file="$2"
  if ! command -v python3 >/dev/null 2>&1; then
    printf 'error:python3_missing\n'
    return 0
  fi
  python3 - "$rc" "$json_file" <<'PY'
import json, sys
def no_dups(pairs):
    d = {}
    for k, v in pairs:
        if k in d:
            raise ValueError("duplicate key")
        d[k] = v
    return d
def reject_const(val):
    raise ValueError(f"invalid constant: {val}")
rc = int(sys.argv[1])
try:
    with open(sys.argv[2], "r", encoding="utf-8") as fh:
        obj = json.load(fh, object_pairs_hook=no_dups, parse_constant=reject_const)
except Exception:
    print("error:invalid_json")
    sys.exit(0)
if not isinstance(obj, dict):
    print("error:invalid_json")
    sys.exit(0)
err_code = obj.get("errorCode", "")
if err_code is None:
    err_code = ""
if not isinstance(err_code, str):
    print("error:invalid_error_code")
    sys.exit(0)
preflight = obj.get("preflight")
report = obj.get("report")
preflight_ready = isinstance(preflight, dict) and isinstance(preflight.get("ready"), bool) and preflight["ready"] is True
report_recorded_true = isinstance(report, dict) and isinstance(report.get("recorded"), bool) and report["recorded"] is True
report_recorded_false = isinstance(report, dict) and isinstance(report.get("recorded"), bool) and report["recorded"] is False
if rc == 0:
    if preflight_ready and report_recorded_true and err_code == "":
        print("ok")
    else:
        print("error:unrecorded")
elif rc == 1 and err_code == "upgrade_reconcile_mismatch" and preflight_ready and report_recorded_false:
    print("mismatch")
else:
    print(f"error:{err_code or f'exit_{rc}'}")
PY
}


_canonicalize_darwin_migrate_path() {
  local label="$1"
  local raw_path="$2"
  case "${raw_path}" in
    '')
      echo "Refusing empty ${label}" >&2
      exit 1
      ;;
    *[[:cntrl:]]*)
      echo "Refusing unsafe ${label} with control characters" >&2
      exit 1
      ;;
    /*) ;;
    *) raw_path="${PWD%/}/${raw_path}" ;;
  esac
  while [ "${raw_path}" != "/" ] && [ "${raw_path%/}" != "${raw_path}" ]; do
    raw_path="${raw_path%/}"
  done
  if [ "${raw_path}" = "/" ]; then
    echo "Refusing ${label} set to /" >&2
    exit 1
  fi
  case "${raw_path}/" in
    *//* | */./* | */../*)
      echo "Refusing unsafe ${label} path with unexpected components: ${raw_path}" >&2
      exit 1
      ;;
  esac
  if [ -L "${raw_path}" ]; then
    echo "Refusing symlinked ${label}: ${raw_path}" >&2
    exit 1
  fi
  _check_prefix_no_symlinks "${label}" "${raw_path}" "Darwin"

  local anc="${raw_path}" tail="" canon_anc="" canon=""
  while [ ! -e "${anc}" ]; do
    if [ -L "${anc}" ]; then
      echo "Refusing symlinked ${label}: ${anc}" >&2
      exit 1
    fi
    tail="/${anc##*/}${tail}"
    anc="${anc%/*}"
    anc="${anc:-/}"
    [ "${anc}" = "/" ] && break
  done

  if [ -L "${anc}" ]; then
    if [ "${anc}" = "/tmp" ] || [ "${anc}" = "/var" ]; then
      canon_anc="$(resolve_path "${anc}")"
    else
      echo "Refusing symlinked ${label} ancestor: ${anc}" >&2
      exit 1
    fi
  else
    canon_anc="$(resolve_path "${anc}")"
  fi
  while [ "${canon_anc}" != "/" ] && [ "${canon_anc%/}" != "${canon_anc}" ]; do
    canon_anc="${canon_anc%/}"
  done
  if [ "${canon_anc}" = "/" ]; then
    canon="${tail:-/}"
  else
    canon="${canon_anc}${tail}"
  fi
  if [ -L "${canon}" ]; then
    echo "Refusing symlinked ${label}: ${canon}" >&2
    exit 1
  fi
  _check_prefix_no_symlinks "${label}" "${canon}" "Darwin"
  _reject_protected_system_path "${label}" "${canon}"
  printf '%s\n' "${canon}"
}

_darwin_check_paths_overlap_physical() {
  python3 - "$@" <<'PY'
import os, stat, sys, unicodedata

args = sys.argv[1:]
if "--" not in args:
    sys.exit(2)
sep = args.index("--")
left_paths = args[:sep]
right_paths = args[sep + 1:]

def ancestor_chain(p):
    p = os.path.normpath(p)
    parts = []
    cur = p
    out = []
    while True:
        try:
            st = os.lstat(cur)
            if not stat.S_ISDIR(st.st_mode):
                raise NotADirectoryError(cur)
            # Treat equivalent spellings of missing components conservatively:
            # they may resolve to the same name on the destination volume.
            tail = tuple(unicodedata.normalize("NFD", name.casefold()) for name in reversed(parts))
            out.append(((st.st_dev, st.st_ino), tail))
        except FileNotFoundError:
            pass
        parent, base = os.path.split(cur)
        if parent == cur:
            break
        if base:
            parts.append(base)
        cur = parent
    return out

def same_or_desc(a, b):
    ca = ancestor_chain(a)
    cb = ancestor_chain(b)
    if not ca or not cb:
        return False
    a_id, a_tail = ca[0]
    for b_id, b_tail in cb:
        if b_id == a_id and len(b_tail) >= len(a_tail) and b_tail[:len(a_tail)] == a_tail:
            return True
    return False

try:
    for a in left_paths:
        for b in right_paths:
            if same_or_desc(a, b) or same_or_desc(b, a):
                sys.exit(f"Refusing overlapping physical paths ({a} and {b}).")
except OSError as exc:
    sys.exit(f"Refusing migration: unable to verify physical path separation: {exc}")
PY
}

_darwin_check_target_data_dir_mode() {
  local dir_path="$1"
  local mode_out=""
  mode_out="$(python3 - "$dir_path" <<'PY'
import os, stat, sys
st = os.lstat(sys.argv[1])
mode = stat.S_IMODE(st.st_mode)
print(f"{'ok' if (mode & 0o077) == 0 else 'bad'}:{mode:04o}")
PY
)"
  case "${mode_out}" in
    ok:*) return 0 ;;
    bad:*)
      echo "Refusing target data directory with group/world permissions (${mode_out#bad:}): ${dir_path}. Run chmod 700 first." >&2
      exit 1
      ;;
    *)
      echo "Refusing target data directory with unreadable permissions: ${dir_path}" >&2
      exit 1
      ;;
  esac
}

_write_darwin_migrate_evidence() {
  local state_dir="$1"
  local status="$2"
  local from_home="$3"
  local legacy_data_dir="$4"
  local target_data_dir="$5"
  local bundle_dir="$6"
  local err_msg="${7:-}"
  if [ -L "${state_dir}" ]; then
    echo "Refusing symlinked migration state directory: ${state_dir}" >&2
    exit 1
  fi
  if [ -e "${state_dir}" ] && [ ! -d "${state_dir}" ]; then
    echo "Refusing non-directory migration state path: ${state_dir}" >&2
    exit 1
  fi
  (umask 077 && mkdir -p "${state_dir}")
  chmod 700 "${state_dir}"
  local ts
  ts="$(date -u '+%Y-%m-%dT%H:%M:%SZ')"
  local state_file="${state_dir}/migrate-from-v1-state.json"
  if [ -L "${state_file}" ]; then
    echo "Refusing symlinked migration state file: ${state_file}" >&2
    exit 1
  fi
  if [ -e "${state_file}" ] && [ ! -f "${state_file}" ]; then
    echo "Refusing non-regular migration state file: ${state_file}" >&2
    exit 1
  fi
  local tmp_file
  tmp_file="$(umask 077 && mktemp "${state_dir}/.migrate-from-v1-state.tmp.XXXXXX")"
  if [ -L "${tmp_file}" ] || [ ! -f "${tmp_file}" ]; then
    rm -f "${tmp_file}" 2>/dev/null || true
    echo "Refusing unsafe temporary migration state file: ${tmp_file}" >&2
    exit 1
  fi
  if command -v python3 >/dev/null 2>&1; then
    python3 -c '
import json, sys
out_path, status, from_home, legacy_data_dir, target_data_dir, bundle_dir, state_dir, ts, err_msg = sys.argv[1:10]
payload = {
    "status": status,
    "fromHome": from_home,
    "legacyDataDir": legacy_data_dir,
    "targetDataDir": target_data_dir,
    "bundleDir": bundle_dir,
    "stateDir": state_dir,
    "updatedAtUtc": ts,
    "error": err_msg,
}
with open(out_path, "w", encoding="utf-8") as fh:
    json.dump(payload, fh, indent=2)
    fh.write("\n")
' "${tmp_file}" "${status}" "${from_home}" "${legacy_data_dir}" "${target_data_dir}" "${bundle_dir}" "${state_dir}" "${ts}" "${err_msg}"
  else
    printf '{\n  "status": "%s",\n  "fromHome": "%s",\n  "legacyDataDir": "%s",\n  "targetDataDir": "%s",\n  "bundleDir": "%s",\n  "stateDir": "%s",\n  "updatedAtUtc": "%s",\n  "error": "%s"\n}\n' \
      "$(_json_escape_fallback "${status}")" \
      "$(_json_escape_fallback "${from_home}")" \
      "$(_json_escape_fallback "${legacy_data_dir}")" \
      "$(_json_escape_fallback "${target_data_dir}")" \
      "$(_json_escape_fallback "${bundle_dir}")" \
      "$(_json_escape_fallback "${state_dir}")" \
      "$(_json_escape_fallback "${ts}")" \
      "$(_json_escape_fallback "${err_msg}")" >"${tmp_file}"
  fi
  chmod 600 "${tmp_file}"
  mv -f "${tmp_file}" "${state_file}"
  chmod 600 "${state_file}"
}

_darwin_pid_belongs_to_home() {
  local expected_home="$1"
  local pid_bin="$2"
  local norm_home="${expected_home%/}"
  if [ -z "${norm_home}" ] || [ -z "${pid_bin}" ]; then
    return 1
  fi
  case "${pid_bin}" in
    "${norm_home}/"*) return 0 ;;
    *) return 1 ;;
  esac
}

migrate_from_v1_darwin() {
  local from_home=""
  local from_cpa_dir=""
  local external_cpa_url=""
  local from_cpa_version_set=0
  local from_cpa_version_flag="--from-cpa-version"
  local from_cpa_service_set=0
  local http_addr_set=0
  local target_home="${CPAMP_HOME:-${CPA_MANAGER_PLUS_HOME:-${home_dir}}}"
  local scratch_dir=""
  local dry_run=0
  local confirm=0

  while [ "$#" -gt 0 ]; do
    case "$1" in
      --from-home | --from-dir)
        [ "$#" -ge 2 ] || { echo "Missing value for $1" >&2; exit 1; }
        from_home="$2"
        shift 2
        ;;
      --from-cpa-dir)
        [ "$#" -ge 2 ] || { echo "Missing value for --from-cpa-dir" >&2; exit 1; }
        from_cpa_dir="$2"
        shift 2
        ;;
      --from-cpa-version | --cpa-version)
        [ "$#" -ge 2 ] || { echo "Missing value for $1" >&2; exit 1; }
        from_cpa_version_flag="$1"
        from_cpa_version_set=1
        shift 2
        ;;
      --from-cpa-service)
        [ "$#" -ge 2 ] || { echo "Missing value for --from-cpa-service" >&2; exit 1; }
        from_cpa_service_set=1
        shift 2
        ;;
      --http-addr)
        [ "$#" -ge 2 ] || { echo "Missing value for --http-addr" >&2; exit 1; }
        http_addr_set=1
        shift 2
        ;;
      --external-cpa-url)
        [ "$#" -ge 2 ] || { echo "Missing value for --external-cpa-url" >&2; exit 1; }
        external_cpa_url="$2"
        shift 2
        ;;
      --home)
        [ "$#" -ge 2 ] || { echo "Missing value for --home" >&2; exit 1; }
        target_home="$2"
        shift 2
        ;;
      --scratch-dir)
        [ "$#" -ge 2 ] || { echo "Missing value for --scratch-dir" >&2; exit 1; }
        scratch_dir="$2"
        shift 2
        ;;
      --dry-run)
        dry_run=1
        shift
        ;;
      --confirm)
        confirm=1
        shift
        ;;
      --no-systemctl)
        shift
        ;;
      *)
        echo "Unknown macOS migrate-from-v1 option: $1" >&2
        exit 1
        ;;
    esac
  done

  if [ -n "${from_cpa_dir}" ]; then
    echo "--from-cpa-dir is not supported by macOS migrate-from-v1: macOS migrate-from-v1 currently migrates 1.x Manager data only." >&2
    exit 1
  fi
  if [ "${from_cpa_version_set}" -eq 1 ]; then
    echo "${from_cpa_version_flag} is not supported by macOS migrate-from-v1: macOS migrate-from-v1 currently migrates 1.x Manager data only." >&2
    exit 1
  fi
  if [ "${from_cpa_service_set}" -eq 1 ]; then
    echo "--from-cpa-service is not supported by macOS migrate-from-v1: macOS migrate-from-v1 currently migrates 1.x Manager data only." >&2
    exit 1
  fi
  if [ -n "${external_cpa_url}" ]; then
    echo "--external-cpa-url is not supported by macOS migrate-from-v1: macOS migrate-from-v1 currently migrates 1.x Manager data only." >&2
    exit 1
  fi
  if [ "${http_addr_set}" -eq 1 ]; then
    echo "--http-addr is not supported by macOS migrate-from-v1: configure HTTP_ADDR in cpamp.env instead." >&2
    exit 1
  fi
  if [ "${dry_run}" -eq 1 ] && [ "${confirm}" -eq 1 ]; then
    echo "--dry-run and --confirm cannot be combined." >&2
    exit 1
  fi
  if [ "${dry_run}" -eq 0 ] && [ "${confirm}" -eq 0 ]; then
    echo "migrate-from-v1 on macOS requires --confirm for non-dry-run execution (or pass --dry-run to preview)." >&2
    exit 1
  fi

  if ! command -v python3 >/dev/null 2>&1 || ! python3 -c 'import json, os, stat' >/dev/null 2>&1; then
    echo "migrate-from-v1 on macOS requires a working python3 in PATH." >&2
    exit 1
  fi

  if [ -z "${from_home}" ]; then
    echo "migrate-from-v1 on macOS requires --from-home <dir> (or --from-dir <dir>)" >&2
    exit 1
  fi

  local canon_from_home canon_target_home legacy_data_dir raw_target_data_dir target_data_dir bundle_parent bundle_dir state_dir canon_scratch_dir=""
  local data_dir_overridden=0
  canon_from_home="$(_canonicalize_darwin_migrate_path "source home (--from-home)" "${from_home}")"
  if [ ! -d "${canon_from_home}" ]; then
    echo "1.x source directory does not exist: ${canon_from_home}" >&2
    exit 1
  fi
  canon_target_home="$(_canonicalize_darwin_migrate_path "target home (--home)" "${target_home}")"
  local target_manager_bin="${CPAMP_MANAGER_BIN:-${canon_target_home}/bin/cpamp}"
  if [ ! -x "${target_manager_bin}" ]; then
    echo "v2 manager binary is missing or not executable: ${target_manager_bin}" >&2
    exit 1
  fi
  if [ -d "${canon_from_home}/data" ] || [ -L "${canon_from_home}/data" ]; then
    legacy_data_dir="$(_canonicalize_darwin_migrate_path "1.x data directory" "${canon_from_home}/data")"
  else
    legacy_data_dir="${canon_from_home}"
  fi
  if [ -n "${USAGE_DATA_DIR:-}" ] || [ -n "${CPAMP_DATA_DIR:-}" ] || [ -n "${CPA_MANAGER_PLUS_DATA_DIR:-}" ]; then
    raw_target_data_dir="${USAGE_DATA_DIR:-"${CPAMP_DATA_DIR:-"${CPA_MANAGER_PLUS_DATA_DIR}"}"}"
    data_dir_overridden=1
  else
    raw_target_data_dir="${canon_target_home}/data"
  fi
  target_data_dir="$(_canonicalize_darwin_migrate_path "target data directory" "${raw_target_data_dir}")"
  bundle_parent="$(_canonicalize_darwin_migrate_path "backup parent directory" "${canon_target_home}/upgrade-backups")"
  bundle_dir="$(_canonicalize_darwin_migrate_path "backup bundle directory" "${bundle_parent}/upgrade-bundle")"
  state_dir="$(_canonicalize_darwin_migrate_path "migration state directory" "${canon_target_home}/upgrade-state")"
  if [ -n "${scratch_dir}" ]; then
    canon_scratch_dir="$(_canonicalize_darwin_migrate_path "scratch directory (--scratch-dir)" "${scratch_dir}")"
  fi

  if [ -e "${target_data_dir}" ]; then
    if [ ! -d "${target_data_dir}" ] || [ -L "${target_data_dir}" ]; then
      echo "Refusing non-directory or symlinked target data path: ${target_data_dir}" >&2
      exit 1
    fi
    _darwin_check_target_data_dir_mode "${target_data_dir}"
  fi

  local src_p dst_p
  for src_p in "${canon_from_home}" "${legacy_data_dir}"; do
    for dst_p in "${canon_target_home}" "${target_data_dir}" "${bundle_parent}" "${bundle_dir}" "${state_dir}" ${canon_scratch_dir:+"${canon_scratch_dir}"}; do
      if _paths_overlap "${src_p}" "${dst_p}"; then
        echo "Refusing overlapping source (${src_p}) and target (${dst_p}) paths." >&2
        exit 1
      fi
    done
  done
  _darwin_check_paths_overlap_physical "${canon_from_home}" "${legacy_data_dir}" -- \
    "${canon_target_home}" "${target_data_dir}" "${bundle_parent}" "${bundle_dir}" "${state_dir}" ${canon_scratch_dir:+"${canon_scratch_dir}"}
  if _paths_overlap "${state_dir}" "${bundle_parent}" || \
     _paths_overlap "${state_dir}" "${bundle_dir}" || \
     _paths_overlap "${state_dir}" "${target_data_dir}" || \
     _paths_overlap "${bundle_parent}" "${target_data_dir}" || \
     _paths_overlap "${bundle_dir}" "${target_data_dir}"; then
    echo "Refusing overlapping target migration paths (data=${target_data_dir}, backup=${bundle_dir}, state=${state_dir})." >&2
    exit 1
  fi
  _darwin_check_paths_overlap_physical "${state_dir}" -- "${bundle_parent}" "${bundle_dir}" "${target_data_dir}"
  _darwin_check_paths_overlap_physical "${bundle_parent}" "${bundle_dir}" -- "${target_data_dir}"
  if [ -n "${canon_scratch_dir}" ]; then
    if _paths_overlap "${canon_scratch_dir}" "${target_data_dir}" || \
       _paths_overlap "${canon_scratch_dir}" "${bundle_parent}" || \
       _paths_overlap "${canon_scratch_dir}" "${bundle_dir}" || \
       _paths_overlap "${canon_scratch_dir}" "${state_dir}"; then
      echo "Refusing overlapping scratch directory (${canon_scratch_dir}) and target migration paths." >&2
      exit 1
    fi
    _darwin_check_paths_overlap_physical "${canon_scratch_dir}" -- "${target_data_dir}" "${bundle_parent}" "${bundle_dir}" "${state_dir}"
  fi

  local scratch_args=()
  if [ -n "${canon_scratch_dir}" ]; then
    scratch_args+=(--scratch-dir "${canon_scratch_dir}")
  fi

  if [ "${dry_run}" -eq 1 ]; then
    "${target_manager_bin}" upgrade preflight --legacy "${legacy_data_dir}" --target-dir "${target_data_dir}" --bundle "${bundle_dir}" ${scratch_args[@]+"${scratch_args[@]}"}
    echo "Dry-run preflight completed."
    return 0
  fi

  _write_darwin_migrate_evidence "${state_dir}" "stopping_v1" "${canon_from_home}" "${legacy_data_dir}" "${target_data_dir}" "${bundle_dir}"
  local legacy_name legacy_pid_file current_bin orig_start now_start now_bin stopped_legacy_v1=0
  for legacy_name in cpa-manager-plus cpamp; do
    legacy_pid_file="${canon_from_home}/run/${legacy_name}.pid"
    if [ ! -e "${legacy_pid_file}" ] && [ ! -L "${legacy_pid_file}" ]; then
      continue
    fi
    set_pid_record_state_for "${legacy_pid_file}"
    case "${record_state}" in
      active)
        current_bin="$(process_executable_path "${record_pid}" || true)"
        orig_start="$(process_start_marker "${record_pid}" || true)"
        if [ -z "${orig_start}" ] || ! _darwin_pid_belongs_to_home "${canon_from_home}" "${current_bin}"; then
          echo "Refusing to stop 1.x ${legacy_name}: PID ${record_pid} from ${legacy_pid_file} does not belong to ${canon_from_home}." >&2
          exit 1
        fi
        echo "Stopping running 1.x ${legacy_name} (PID ${record_pid})..."
        kill "${record_pid}" >/dev/null 2>&1 || true
        sleep 2
        if is_pid_running "${record_pid}"; then
          now_start="$(process_start_marker "${record_pid}" || true)"
          now_bin="$(process_executable_path "${record_pid}" || true)"
          if [ -n "${now_start}" ] && [ "${now_start}" = "${orig_start}" ] && \
             [ -n "${now_bin}" ] && [ "${now_bin}" = "${current_bin}" ] && \
             _darwin_pid_belongs_to_home "${canon_from_home}" "${now_bin}"; then
            kill -KILL "${record_pid}" >/dev/null 2>&1 || true
            local kill_wait=0
            while [ "${kill_wait}" -lt 50 ]; do
              if ! is_pid_running "${record_pid}"; then
                break
              fi
              now_start="$(process_start_marker "${record_pid}" || true)"
              if [ -n "${now_start}" ] && [ "${now_start}" != "${orig_start}" ]; then
                break
              fi
              sleep 0.1
              kill_wait=$((kill_wait + 1))
            done
          elif [ -z "${now_start}" ] || [ -z "${now_bin}" ]; then
            echo "Refusing to proceed: unable to verify PID ${record_pid} identity during stop wait." >&2
            exit 1
          fi
        fi
        if is_pid_running "${record_pid}"; then
          now_start="$(process_start_marker "${record_pid}" || true)"
          if [ -z "${now_start}" ] || [ "${now_start}" = "${orig_start}" ]; then
            echo "Failed to confirm 1.x ${legacy_name} (PID ${record_pid}) stopped; refusing to proceed with migration." >&2
            exit 1
          fi
        fi
        stopped_legacy_v1=1
        ;;
      conflict)
        echo "Refusing to stop 1.x ${legacy_name}: PID file ${legacy_pid_file} points to a running process (PID ${record_pid:-unknown}) that could not be strongly verified." >&2
        exit 1
        ;;
      missing | stale | invalid)
        ;;
      *)
        echo "Refusing to stop 1.x ${legacy_name}: unexpected PID state (${record_state}) for ${legacy_pid_file}." >&2
        exit 1
        ;;
    esac
  done

  local created_target_data_dir=0
  if [ ! -e "${target_data_dir}" ]; then
    (umask 077 && mkdir -p "${target_data_dir}")
    chmod 0700 "${target_data_dir}"
    created_target_data_dir=1
  fi
  local created_bundle_parent=0
  if [ ! -e "${bundle_parent}" ]; then
    (umask 077 && mkdir -p "${bundle_parent}")
    chmod 0700 "${bundle_parent}"
    created_bundle_parent=1
  else
    if [ ! -d "${bundle_parent}" ] || [ -L "${bundle_parent}" ]; then
      echo "Refusing non-directory or symlinked backup parent directory: ${bundle_parent}" >&2
      _write_darwin_migrate_evidence "${state_dir}" "failed" "${canon_from_home}" "${legacy_data_dir}" "${target_data_dir}" "${bundle_dir}" "unsafe backup parent"
      exit 1
    fi
    chmod 0700 "${bundle_parent}"
  fi

  local q_mgr q_legacy q_target q_bundle q_ctl q_scratch="" scratch_hint="" data_env_hint=""
  q_mgr="$(_shell_quote_posix "${target_manager_bin}")"
  q_legacy="$(_shell_quote_posix "${legacy_data_dir}")"
  q_target="$(_shell_quote_posix "${target_data_dir}")"
  q_bundle="$(_shell_quote_posix "${bundle_dir}")"
  q_ctl="$(_shell_quote_posix "${canon_target_home}/cpampctl")"
  if [ -n "${canon_scratch_dir}" ]; then
    q_scratch="$(_shell_quote_posix "${canon_scratch_dir}")"
    scratch_hint=" --scratch-dir ${q_scratch}"
  fi
  if [ "${data_dir_overridden}" -eq 1 ]; then
    data_env_hint="USAGE_DATA_DIR=${q_target} "
  fi

  _write_darwin_migrate_evidence "${state_dir}" "running" "${canon_from_home}" "${legacy_data_dir}" "${target_data_dir}" "${bundle_dir}"

  local preflight_rc=0 preflight_stdout_file preflight_stderr_file preflight_verdict=""
  preflight_stdout_file="$(umask 077 && mktemp "${state_dir}/.preflight-out.XXXXXX")"
  preflight_stderr_file="$(umask 077 && mktemp "${state_dir}/.preflight-err.XXXXXX")"
  set +e
  "${target_manager_bin}" upgrade preflight --legacy "${legacy_data_dir}" --target-dir "${target_data_dir}" --bundle "${bundle_dir}" ${scratch_args[@]+"${scratch_args[@]}"} --json >"${preflight_stdout_file}" 2>"${preflight_stderr_file}"
  preflight_rc=$?
  set -e
  preflight_verdict="$(_parse_darwin_preflight_json "${preflight_stdout_file}")"
  if [ "${preflight_rc}" -ne 0 ] || [ "${preflight_verdict}" != "ok" ]; then
    echo "Upgrade preflight failed or blocked migration (${preflight_verdict:-exit_${preflight_rc}}):" >&2
    if [ -s "${preflight_stdout_file}" ]; then
      _print_preflight_blocked_summary "$(cat "${preflight_stdout_file}")"
      cat "${preflight_stdout_file}" >&2
    fi
    if [ -s "${preflight_stderr_file}" ]; then
      cat "${preflight_stderr_file}" >&2
    fi
    rm -f "${preflight_stdout_file}" "${preflight_stderr_file}"
    if [ "${created_target_data_dir}" -eq 1 ] && _is_dir_empty_posix "${target_data_dir}"; then
      rmdir "${target_data_dir}" 2>/dev/null || true
    fi
    if [ "${created_bundle_parent}" -eq 1 ] && _is_dir_empty_posix "${bundle_parent}"; then
      rmdir "${bundle_parent}" 2>/dev/null || true
    fi
    if [ "${stopped_legacy_v1}" -eq 1 ]; then
      echo "Note: the 1.x Manager process was stopped before preflight failed, and 1.x data at ${legacy_data_dir} was left untouched. You may restart 1.x safely." >&2
    fi
    _write_darwin_migrate_evidence "${state_dir}" "failed" "${canon_from_home}" "${legacy_data_dir}" "${target_data_dir}" "${bundle_dir}" "preflight failed (${preflight_verdict:-exit_${preflight_rc}})"
    exit 1
  fi
  rm -f "${preflight_stdout_file}" "${preflight_stderr_file}"

  if ! "${target_manager_bin}" upgrade run --legacy "${legacy_data_dir}" --target "${target_data_dir}" --bundle "${bundle_dir}" ${scratch_args[@]+"${scratch_args[@]}"}; then
    if [ "${stopped_legacy_v1}" -eq 1 ]; then
      echo "Note: the 1.x Manager process was stopped; 1.x data at ${legacy_data_dir} was not modified." >&2
    fi
    _write_darwin_migrate_evidence "${state_dir}" "failed" "${canon_from_home}" "${legacy_data_dir}" "${target_data_dir}" "${bundle_dir}" "run failed"
    exit 1
  fi

  local reconcile_code=0 reconcile_stdout_file reconcile_stderr_file reconcile_verdict=""
  reconcile_stdout_file="$(umask 077 && mktemp "${state_dir}/.reconcile-out.XXXXXX")"
  reconcile_stderr_file="$(umask 077 && mktemp "${state_dir}/.reconcile-err.XXXXXX")"
  set +e
  "${target_manager_bin}" upgrade reconcile --legacy "${legacy_data_dir}" --target "${target_data_dir}" --bundle "${bundle_dir}" --json ${scratch_args[@]+"${scratch_args[@]}"} >"${reconcile_stdout_file}" 2>"${reconcile_stderr_file}"
  reconcile_code=$?
  set -e
  reconcile_verdict="$(_parse_darwin_reconcile_json "${reconcile_code}" "${reconcile_stdout_file}")"
  if [ "${reconcile_verdict}" = "ok" ]; then
    rm -f "${reconcile_stdout_file}" "${reconcile_stderr_file}"
  elif [ "${reconcile_verdict}" = "mismatch" ]; then
    _write_darwin_migrate_evidence "${state_dir}" "reconcile-pending" "${canon_from_home}" "${legacy_data_dir}" "${target_data_dir}" "${bundle_dir}" "upgrade_reconcile_mismatch"
    [ -s "${reconcile_stdout_file}" ] && cat "${reconcile_stdout_file}" >&2
    [ -s "${reconcile_stderr_file}" ] && cat "${reconcile_stderr_file}" >&2
    rm -f "${reconcile_stdout_file}" "${reconcile_stderr_file}"
    echo "Reconciliation requires an explicit operator decision (upgrade_reconcile_mismatch); no discrepancies were silently accepted." >&2
    echo "Review the mismatch report above, then acknowledge each affected UTC day (replace YYYY-MM-DD and repeat --acknowledge per affected day) before connecting CPA and running verify:" >&2
    echo "  ${q_mgr} upgrade reconcile --legacy ${q_legacy} --target ${q_target} --bundle ${q_bundle}${scratch_hint} --acknowledge 'YYYY-MM-DD'" >&2
    exit 1
  else
    local err_detail="${reconcile_verdict#error:}"
    echo "Reconcile refused (${err_detail:-exit_${reconcile_code}})." >&2
    [ -s "${reconcile_stdout_file}" ] && cat "${reconcile_stdout_file}" >&2
    [ -s "${reconcile_stderr_file}" ] && cat "${reconcile_stderr_file}" >&2
    rm -f "${reconcile_stdout_file}" "${reconcile_stderr_file}"
    if [ "${stopped_legacy_v1}" -eq 1 ]; then
      echo "Note: the 1.x Manager process was stopped; 1.x data at ${legacy_data_dir} was left untouched." >&2
    fi
    _write_darwin_migrate_evidence "${state_dir}" "failed" "${canon_from_home}" "${legacy_data_dir}" "${target_data_dir}" "${bundle_dir}" "reconcile failed (${err_detail:-exit_${reconcile_code}})"
    exit 1
  fi

  _write_darwin_migrate_evidence "${state_dir}" "reconciled" "${canon_from_home}" "${legacy_data_dir}" "${target_data_dir}" "${bundle_dir}"
  echo "Manager data copy-in and reconciliation from 1.x to v2 completed."
  echo "Target data directory: ${target_data_dir}"
  echo "Backup bundle: ${bundle_dir}"
  echo "Migration state: ${state_dir}/migrate-from-v1-state.json"
  echo "Next steps to finish v2 activation (desktop migrate-from-v1 completes via these External CPA CLI steps, not Upgrade UI Managed import; legacy Managed CPA import is Linux-only):"
  echo "  1. Connect your External CPA v8 instance (replace the URL and management key file path with your values):"
  echo "     ${q_mgr} upgrade external-connect --cpa-base-url 'http://127.0.0.1:8317' --management-key-file '/path/to/cpa-management.key' --legacy ${q_legacy} --target ${q_target} --bundle ${q_bundle}${scratch_hint}"
  echo "  2. Verify and commit the v2 management route (/console is an example control prefix — replace it with your own private canonical prefix before running verify; committed routes are protected after verify):"
  echo "     ${q_mgr} upgrade verify --legacy ${q_legacy} --target ${q_target} --bundle ${q_bundle}${scratch_hint} --control-base-path /console"
  echo "  3. Start v2 and inspect routes:"
  echo "     ${data_env_hint}${q_ctl} start"
  echo "     ${data_env_hint}${q_ctl} access show"
}

_resolve_migrate_ctl_display() {
  local target_home="$1"
  local candidate="${target_home}/cpampctl"
  if [ -x "${candidate}" ] && [ ! -L "${candidate}" ]; then
    printf '%s\n' "${candidate}"
    return 0
  fi
  printf '%s/%s\n' "${script_dir}" "$(basename "${BASH_SOURCE[0]}")"
}

_format_migrate_rollback_cmd() {
  local ctl_path="$1"
  local state_dir_val="$2"
  local target_home_val="$3"
  local no_sys="$4"
  local q_ctl q_state q_home cmd
  q_ctl="$(_shell_quote_posix "${ctl_path}")"
  q_state="$(_shell_quote_posix "${state_dir_val}")"
  cmd="sudo ${q_ctl} migrate-from-v1 --state-dir ${q_state}"
  if [ "${target_home_val}" != "/opt/cpamp" ]; then
    q_home="$(_shell_quote_posix "${target_home_val}")"
    cmd="${cmd} --home ${q_home}"
  fi
  if [ "${no_sys}" = "1" ]; then
    cmd="${cmd} --no-systemctl"
  fi
  cmd="${cmd} --rollback"
  printf '%s\n' "${cmd}"
}

migrate_from_v1() {
  if [ "$(uname -s)" = "Darwin" ] && [ -z "${CPAMP_SYSTEMCTL_BIN:-}" ] && [ "${CPAMP_TEST_LINUX_SYSTEMD:-0}" != "1" ] && ! _args_contain_linux_systemd_flag "$@"; then
    migrate_from_v1_darwin "$@"
    return 0
  fi
  local raw_from_home="/opt/cpa-manager-plus"
  local from_service="cpa-manager-plus.service"
  local raw_from_data_dir=""
  local raw_from_cpa_dir=""
  local raw_from_cpa_version=""
  local from_cpa_version_set=0
  local from_cpa_service=""
  local from_cpa_service_set=0
  local source_version=""
  local source_version_set=0
  local raw_target_home="/opt/cpamp"
  local raw_state_dir="/var/lib/cpamp-v2-upgrade"
  local raw_scratch_dir=""
  local raw_public_origin=""
  local opt_http_addr=""
  local opt_http_addr_set=0
  local opt_user=""
  local opt_group=""
  local unit_dir="${CPAMP_SYSTEMD_DIR:-/etc/systemd/system}"
  local v2_service_name="${CPAMP_SERVICE_NAME:-cpamp.service}"
  local skip_systemctl="${CPAMP_SKIP_SYSTEMCTL:-0}"
  local do_confirm=0
  local do_rollback=0

  while [ "$#" -gt 0 ]; do
    case "$1" in
      --from-home)
        [ "$#" -ge 2 ] || { echo "Missing value for --from-home" >&2; exit 1; }
        raw_from_home="$2"
        shift 2
        ;;
      --from-service)
        [ "$#" -ge 2 ] || { echo "Missing value for --from-service" >&2; exit 1; }
        from_service="$2"
        shift 2
        ;;
      --from-data-dir)
        [ "$#" -ge 2 ] || { echo "Missing value for --from-data-dir" >&2; exit 1; }
        raw_from_data_dir="$2"
        shift 2
        ;;
      --from-cpa-dir)
        [ "$#" -ge 2 ] || { echo "Missing value for --from-cpa-dir" >&2; exit 1; }
        raw_from_cpa_dir="$2"
        shift 2
        ;;
      --from-cpa-version | --cpa-version)
        [ "$#" -ge 2 ] || { echo "Missing value for $1" >&2; exit 1; }
        raw_from_cpa_version="$2"
        from_cpa_version_set=1
        shift 2
        ;;
      --from-cpa-service)
        [ "$#" -ge 2 ] || { echo "Missing value for --from-cpa-service" >&2; exit 1; }
        from_cpa_service="$2"
        from_cpa_service_set=1
        shift 2
        ;;
      --source-version)
        [ "$#" -ge 2 ] || { echo "Missing value for --source-version" >&2; exit 1; }
        source_version="$2"
        source_version_set=1
        shift 2
        ;;
      --home)
        [ "$#" -ge 2 ] || { echo "Missing value for --home" >&2; exit 1; }
        raw_target_home="$2"
        shift 2
        ;;
      --state-dir)
        [ "$#" -ge 2 ] || { echo "Missing value for --state-dir" >&2; exit 1; }
        raw_state_dir="$2"
        shift 2
        ;;
      --scratch-dir)
        [ "$#" -ge 2 ] || { echo "Missing value for --scratch-dir" >&2; exit 1; }
        raw_scratch_dir="$2"
        shift 2
        ;;
      --public-origin)
        [ "$#" -ge 2 ] || { echo "Missing value for --public-origin" >&2; exit 1; }
        raw_public_origin="$2"
        shift 2
        ;;
      --http-addr)
        [ "$#" -ge 2 ] || { echo "Missing value for --http-addr" >&2; exit 1; }
        opt_http_addr="$2"
        opt_http_addr_set=1
        shift 2
        ;;
      --user)
        [ "$#" -ge 2 ] || { echo "Missing value for --user" >&2; exit 1; }
        opt_user="$2"
        shift 2
        ;;
      --group)
        [ "$#" -ge 2 ] || { echo "Missing value for --group" >&2; exit 1; }
        opt_group="$2"
        shift 2
        ;;
      --unit-dir)
        [ "$#" -ge 2 ] || { echo "Missing value for --unit-dir" >&2; exit 1; }
        unit_dir="$2"
        shift 2
        ;;
      --service-name)
        [ "$#" -ge 2 ] || { echo "Missing value for --service-name" >&2; exit 1; }
        v2_service_name="$2"
        shift 2
        ;;
      --no-systemctl)
        skip_systemctl="1"
        shift
        ;;
      --confirm)
        do_confirm=1
        shift
        ;;
      --rollback)
        do_rollback=1
        shift
        ;;
      -h | --help)
        usage
        return 0
        ;;
      *)
        echo "Unknown migrate-from-v1 option: $1" >&2
        exit 1
        ;;
    esac
  done

  if [ "${do_confirm}" -eq 1 ] && [ "${do_rollback}" -eq 1 ]; then
    echo "Refusing migrate-from-v1: --confirm and --rollback cannot be combined" >&2
    exit 1
  fi

  if [ -n "${opt_user}" ]; then
    require_safe_account_name "--user" "${opt_user}"
    if [ "${opt_user}" != "root" ]; then
      echo "migrate-from-v1 --user ${opt_user} is not supported: the v2 launcher must run as root so the Runtime Supervisor can drop CPA to CPAMP_CPA_USER" >&2
      exit 1
    fi
  fi
  if [ -n "${opt_group}" ]; then
    require_safe_account_name "--group" "${opt_group}"
    if [ "${opt_group}" != "root" ]; then
      echo "migrate-from-v1 --group ${opt_group} is not supported: the v2 launcher must run as root so the Runtime Supervisor can drop CPA to CPAMP_CPA_USER" >&2
      exit 1
    fi
  fi

  local systemctl_bin=""
  if [ "${skip_systemctl}" != "1" ]; then
    systemctl_bin="${CPAMP_SYSTEMCTL_BIN:-}"
    if [ -z "${systemctl_bin}" ] && command -v systemctl >/dev/null 2>&1 && [ "$(id -u)" -eq 0 ]; then
      systemctl_bin="systemctl"
    fi
  fi

  if [ "${do_rollback}" -eq 1 ]; then
    if [ "$(id -u)" -ne 0 ] && [ "${CPAMP_TEST_ALLOW_NON_ROOT_UPGRADE:-0}" != "1" ]; then
      echo "Refusing to run migrate-from-v1 --rollback without root privileges; re-run via sudo." >&2
      exit 1
    fi
    local canon_state_dir
    canon_state_dir="$(_canonicalize_migrate_path "state directory" "${raw_state_dir}")"
    if [ -L "${canon_state_dir}" ] || [ ! -d "${canon_state_dir}" ]; then
      echo "Rollback refused: state directory does not exist or is a symlink: ${canon_state_dir}" >&2
      exit 1
    fi
    local manifest_path="${canon_state_dir}/manifest"
    _acquire_migrate_state_lock "${canon_state_dir}/.lock"
    _read_migrate_manifest "${manifest_path}"

    if [ -L "${_mig_from_home}" ] || [ -L "${_mig_from_data_dir}" ] || { [ -n "${_mig_from_cpa_dir}" ] && [ -L "${_mig_from_cpa_dir}" ]; }; then
      echo "Rollback refused: recorded 1.x source path is a symlink" >&2
      exit 1
    fi

    if [ -n "${systemctl_bin}" ]; then
      inspect_systemd_unit_state "${systemctl_bin}" "${_mig_v2_service}"
      if [ "${_systemd_unit_state}" = "busy" ]; then
        "${systemctl_bin}" stop "${_mig_v2_service}"
        local wait_idx=0
        while [ "${wait_idx}" -lt 50 ]; do
          inspect_systemd_unit_state "${systemctl_bin}" "${_mig_v2_service}"
          [ "${_systemd_unit_state}" = "stopped" ] && break
          sleep 0.1
          wait_idx=$((wait_idx + 1))
        done
        if [ "${_systemd_unit_state}" = "busy" ]; then
          echo "Rollback failed: v2 unit ${_mig_v2_service} remained active after stop" >&2
          exit 1
        fi
      fi
      if "${systemctl_bin}" is-enabled "${_mig_v2_service}" >/dev/null 2>&1; then
        "${systemctl_bin}" disable "${_mig_v2_service}" >/dev/null 2>&1 || "${systemctl_bin}" disable "${_mig_v2_service}"
      fi
    fi

    local v2_ctl="${_mig_target_home}/cpampctl"
    local v2_env_file="${_mig_target_home}/cpamp.env"
    local v2_run_dir="${_mig_target_run_dir:-}"
    if [ -z "${v2_run_dir}" ]; then
      v2_run_dir="${_mig_target_home}/run"
      local env_run_dir=""
      if [ -f "${v2_env_file}" ] && [ ! -L "${v2_env_file}" ] && [ -r "${v2_env_file}" ]; then
        env_run_dir="$(_read_env_file_key "${v2_env_file}" "CPAMP_RUN_DIR")" || exit 1
        if [ -n "${env_run_dir}" ]; then
          case "${env_run_dir}" in
            /*) v2_run_dir="${env_run_dir%/}" ;;
            *) v2_run_dir="${_mig_target_home}/${env_run_dir%/}" ;;
          esac
          [ -n "${v2_run_dir}" ] || v2_run_dir="/"
        fi
      fi
    fi
    if [ -x "${v2_ctl}" ] && [ ! -L "${v2_ctl}" ] && [ -d "${v2_run_dir}" ] && [ ! -L "${v2_run_dir}" ]; then
      if ! CPAMP_HOME="${_mig_target_home}" USAGE_DATA_DIR="${_mig_target_data_dir}" CPAMP_RUN_DIR="${v2_run_dir}" "${v2_ctl}" stop >/dev/null; then
        echo "Rollback failed: could not stop direct v2 launcher (run dir ${v2_run_dir}); manifest preserved at ${manifest_path}" >&2
        exit 1
      fi
    fi
    local cpa_restore_err=0
    local from_restore_err=0
    if [ -n "${systemctl_bin}" ]; then
      if [ -n "${_mig_from_cpa_service}" ]; then
        if [ "${_mig_from_cpa_enabled}" = "true" ]; then
          if ! "${systemctl_bin}" enable "${_mig_from_cpa_service}"; then
            echo "Rollback warning: failed to enable ${_mig_from_cpa_service}" >&2
            cpa_restore_err=1
          fi
        fi
        if [ "${_mig_from_cpa_active}" = "true" ]; then
          if ! "${systemctl_bin}" start "${_mig_from_cpa_service}"; then
            echo "Rollback warning: failed to start ${_mig_from_cpa_service}" >&2
            cpa_restore_err=1
          elif ! systemctl_unit_is_active_healthy "${systemctl_bin}" "${_mig_from_cpa_service}"; then
            echo "Rollback warning: ${_mig_from_cpa_service} was started but did not report healthy active state" >&2
            cpa_restore_err=1
          fi
        fi
      fi
      if [ "${_mig_from_enabled}" = "true" ]; then
        if ! "${systemctl_bin}" enable "${_mig_from_service}"; then
          echo "Rollback warning: failed to enable ${_mig_from_service}" >&2
          from_restore_err=1
        fi
      fi
      if [ "${_mig_from_active}" = "true" ]; then
        if ! "${systemctl_bin}" start "${_mig_from_service}"; then
          echo "Rollback warning: failed to start ${_mig_from_service}" >&2
          from_restore_err=1
        elif ! systemctl_unit_is_active_healthy "${systemctl_bin}" "${_mig_from_service}"; then
          echo "Rollback warning: ${_mig_from_service} was started but did not report healthy active state" >&2
          from_restore_err=1
        fi
      fi
    fi
    if [ "${cpa_restore_err}" -ne 0 ] || [ "${from_restore_err}" -ne 0 ]; then
      echo "Rollback incomplete: failed to restore original 1.x service state (cpa_error=${cpa_restore_err}, manager_error=${from_restore_err}); manifest preserved at ${manifest_path}" >&2
      exit 1
    fi

    _mig_phase="rolled-back"
    _write_migrate_manifest "${manifest_path}"

    if [ -n "${systemctl_bin}" ]; then
      echo "Rollback complete:"
      echo "  v2 service (${_mig_v2_service}): stopped and disabled"
      if [ "${_mig_from_active}" = "true" ]; then
        echo "  1.x service (${_mig_from_service}): restored and started (1.x data untouched at ${_mig_from_data_dir})"
      elif [ "${_mig_from_active}" = "unknown" ]; then
        echo "  1.x service (${_mig_from_service}): left stopped (prior state was not observed during migration; 1.x data untouched at ${_mig_from_data_dir})"
      else
        echo "  1.x service (${_mig_from_service}): left stopped as originally recorded (1.x data untouched at ${_mig_from_data_dir})"
      fi
      if [ -n "${_mig_from_cpa_service}" ]; then
        if [ "${_mig_from_cpa_active}" = "true" ]; then
          echo "  1.x CPA service (${_mig_from_cpa_service}): restored and started"
        elif [ "${_mig_from_cpa_active}" = "unknown" ]; then
          echo "  1.x CPA service (${_mig_from_cpa_service}): left stopped (prior state was not observed during migration)"
        else
          echo "  1.x CPA service (${_mig_from_cpa_service}): left stopped as originally recorded"
        fi
      fi
      echo "  Backup bundle preserved at: ${_mig_bundle_dir}"
      echo "  v2 home preserved at: ${_mig_target_home}"
      echo "  Migration state: ${canon_state_dir} (phase=rolled-back)"
    else
      local rollback_skip_reason="systemctl unavailable"
      if [ "${skip_systemctl}" = "1" ]; then
        rollback_skip_reason="--no-systemctl"
      fi
      echo "Rollback state recorded (${rollback_skip_reason}; systemd lifecycle calls skipped):"
      echo "  v2 service (${_mig_v2_service}): NOT stopped or disabled via systemctl (direct non-systemd launcher stopped if present; manage manually with: sudo systemctl stop ${_mig_v2_service} && sudo systemctl disable ${_mig_v2_service})"
      if [ "${_mig_from_active}" = "true" ]; then
        echo "  1.x service (${_mig_from_service}): NOT restored or started via systemctl (${rollback_skip_reason}; 1.x data untouched at ${_mig_from_data_dir}); start manually if desired (e.g., sudo systemctl enable --now ${_mig_from_service})"
      elif [ "${_mig_from_active}" = "unknown" ]; then
        echo "  1.x service (${_mig_from_service}): NOT modified via systemctl (${rollback_skip_reason}; prior state not observed during migration; 1.x data untouched at ${_mig_from_data_dir})"
      else
        echo "  1.x service (${_mig_from_service}): NOT modified via systemctl (${rollback_skip_reason}; originally recorded inactive; 1.x data untouched at ${_mig_from_data_dir})"
      fi
      if [ -n "${_mig_from_cpa_service}" ]; then
        if [ "${_mig_from_cpa_active}" = "true" ]; then
          echo "  1.x CPA service (${_mig_from_cpa_service}): NOT restored or started via systemctl (${rollback_skip_reason}); start manually if desired (e.g., sudo systemctl enable --now ${_mig_from_cpa_service})"
        elif [ "${_mig_from_cpa_active}" = "unknown" ]; then
          echo "  1.x CPA service (${_mig_from_cpa_service}): NOT modified via systemctl (${rollback_skip_reason}; prior state not observed during migration)"
        else
          echo "  1.x CPA service (${_mig_from_cpa_service}): NOT modified via systemctl (${rollback_skip_reason}; originally recorded inactive)"
        fi
      fi
      echo "  Backup bundle preserved at: ${_mig_bundle_dir}"
      echo "  v2 home preserved at: ${_mig_target_home}"
      echo "  Migration state: ${canon_state_dir} (phase=rolled-back)"
    fi
    _cpamp_cleanup_migrate_state
    trap - EXIT
    return 0
  fi

  case "${from_service}" in
    *.service) ;;
    *) from_service="${from_service}.service" ;;
  esac
  case "${v2_service_name}" in
    *.service) ;;
    *) v2_service_name="${v2_service_name}.service" ;;
  esac
  require_install_service_name "${from_service}"
  require_install_service_name "${v2_service_name}"
  require_absolute_install_path "unit directory" "${unit_dir}"
  while [ "${unit_dir}" != "/" ] && [ "${unit_dir%/}" != "${unit_dir}" ]; do
    unit_dir="${unit_dir%/}"
  done
  if [ -L "${unit_dir}" ]; then
    echo "Refusing symlinked unit directory: ${unit_dir}" >&2
    exit 1
  fi
  require_install_home "${raw_target_home}"
  if [ "${from_service}" = "${v2_service_name}" ]; then
    echo "Refusing migrate-from-v1: --from-service and --service-name must be distinct (${from_service})" >&2
    exit 1
  fi
  if [ "${from_cpa_service_set}" -eq 1 ]; then
    case "${from_cpa_service}" in
      '')
        echo "Refusing empty --from-cpa-service" >&2
        exit 1
        ;;
      *.service) ;;
      *) from_cpa_service="${from_cpa_service}.service" ;;
    esac
    require_install_service_name "${from_cpa_service}"
    if [ "${from_cpa_service}" = "${from_service}" ] || [ "${from_cpa_service}" = "${v2_service_name}" ]; then
      echo "Refusing migrate-from-v1: --from-cpa-service (${from_cpa_service}) must be distinct from --from-service (${from_service}) and --service-name (${v2_service_name})" >&2
      exit 1
    fi
  fi
  if [ "${from_cpa_version_set}" -eq 1 ]; then
    _validate_v1_cpa_version "${raw_from_cpa_version}"
  fi
  if [ "${opt_http_addr_set}" -eq 1 ]; then
    require_unit_address "public ingress" "${opt_http_addr}" "false"
  fi
  local effective_http_addr="${opt_http_addr:-"${HTTP_ADDR:-"${CPAMP_INGRESS_ADDR:-0.0.0.0:18317}"}"}"
  require_unit_address "public ingress" "${effective_http_addr}" "false"
  local parsed_http_addr effective_http_host effective_http_port
  parsed_http_addr="$(split_host_port "${effective_http_addr}")"
  effective_http_host="$(printf '%s\n' "${parsed_http_addr}" | sed -n '1p')"
  effective_http_port="$(printf '%s\n' "${parsed_http_addr}" | sed -n '2p')"
  if [ "${source_version_set}" -eq 1 ]; then
    if [ -n "${source_version}" ]; then
      require_safe_unit_value "source version" "${source_version}"
    else
      echo "Refusing empty --source-version" >&2
      exit 1
    fi
  fi

  local norm_public_origin=""
  if [ -n "${raw_public_origin}" ]; then
    norm_public_origin="$(_normalize_public_origin "${raw_public_origin}")"
  fi

  local canon_from_home canon_target_home canon_state_dir
  canon_from_home="$(_canonicalize_migrate_path "1.x home (--from-home)" "${raw_from_home}")"
  if [ ! -d "${canon_from_home}" ]; then
    echo "1.x home directory does not exist: ${canon_from_home}" >&2
    exit 1
  fi
  canon_target_home="$(_canonicalize_migrate_path "target v2 home (--home)" "${raw_target_home}")"
  require_install_home "${canon_target_home}"
  local target_env_file="${canon_target_home}/cpamp.env"
  if [ -e "${target_env_file}" ] || [ -L "${target_env_file}" ]; then
    if [ -L "${target_env_file}" ]; then
      echo "Refusing symlinked cpamp.env file: ${target_env_file}" >&2
      exit 1
    fi
    if [ ! -f "${target_env_file}" ]; then
      echo "Refusing non-regular cpamp.env path: ${target_env_file}" >&2
      exit 1
    fi
    if [ ! -r "${target_env_file}" ]; then
      echo "Permission denied reading ${target_env_file}; re-run with sudo or adjust permissions." >&2
      exit 1
    fi
    if [ "${opt_http_addr_set}" -eq 0 ]; then
      local existing_env_http_addr=""
      existing_env_http_addr="$(_read_env_file_key "${target_env_file}" "HTTP_ADDR")" || exit 1
      if [ -n "${existing_env_http_addr}" ]; then
        require_unit_address "public ingress" "${existing_env_http_addr}" "false"
        effective_http_addr="${existing_env_http_addr}"
        parsed_http_addr="$(split_host_port "${effective_http_addr}")"
        effective_http_host="$(printf '%s\n' "${parsed_http_addr}" | sed -n '1p')"
        effective_http_port="$(printf '%s\n' "${parsed_http_addr}" | sed -n '2p')"
      fi
    fi
  fi
  canon_state_dir="$(_canonicalize_migrate_path "state directory (--state-dir)" "${raw_state_dir}")"

  if [ -z "${raw_from_data_dir}" ]; then
    raw_from_data_dir="$(_detect_v1_data_dir "${canon_from_home}" "${from_service}" "${unit_dir}")"
  fi
  local canon_from_data_dir
  canon_from_data_dir="$(_canonicalize_migrate_path "1.x data directory" "${raw_from_data_dir}")"
  if [ ! -d "${canon_from_data_dir}" ]; then
    echo "1.x data directory does not exist: ${canon_from_data_dir}" >&2
    exit 1
  fi
  if [ -L "${canon_from_data_dir}/usage.sqlite" ] || [ ! -f "${canon_from_data_dir}/usage.sqlite" ]; then
    echo "1.x usage.sqlite is missing or a symlink: ${canon_from_data_dir}/usage.sqlite" >&2
    exit 1
  fi
  if [ -e "${canon_from_data_dir}/data.key" ] && { [ -L "${canon_from_data_dir}/data.key" ] || [ ! -f "${canon_from_data_dir}/data.key" ]; }; then
    echo "1.x data.key is a symlink or non-regular file: ${canon_from_data_dir}/data.key" >&2
    exit 1
  fi
  if [ -e "${canon_from_data_dir}/usage-archives" ] && { [ -L "${canon_from_data_dir}/usage-archives" ] || [ ! -d "${canon_from_data_dir}/usage-archives" ]; }; then
    echo "1.x usage-archives is a symlink or non-directory: ${canon_from_data_dir}/usage-archives" >&2
    exit 1
  fi

  local canon_from_cpa_dir=""
  if [ -n "${raw_from_cpa_dir}" ]; then
    canon_from_cpa_dir="$(_canonicalize_migrate_path "1.x CPA directory (--from-cpa-dir)" "${raw_from_cpa_dir}")"
    if [ ! -d "${canon_from_cpa_dir}" ]; then
      echo "1.x CPA directory does not exist: ${canon_from_cpa_dir}" >&2
      exit 1
    fi
    if [ -L "${canon_from_cpa_dir}/config.yaml" ] || [ ! -f "${canon_from_cpa_dir}/config.yaml" ]; then
      echo "1.x CPA config.yaml is missing or a symlink: ${canon_from_cpa_dir}/config.yaml" >&2
      exit 1
    fi
  else
    if [ -L "${canon_from_home}/cpa" ]; then
      echo "Refusing symlinked 1.x CPA directory: ${canon_from_home}/cpa" >&2
      exit 1
    fi
    if [ -d "${canon_from_home}/cpa" ]; then
      if [ -L "${canon_from_home}/cpa/config.yaml" ]; then
        echo "Refusing symlinked 1.x CPA config.yaml: ${canon_from_home}/cpa/config.yaml" >&2
        exit 1
      fi
      if [ -f "${canon_from_home}/cpa/config.yaml" ]; then
        canon_from_cpa_dir="$(_canonicalize_migrate_path "1.x CPA directory" "${canon_from_home}/cpa")"
      fi
    fi
  fi
  if [ "${from_cpa_version_set}" -eq 1 ] && [ -z "${canon_from_cpa_dir}" ]; then
    echo "Refusing migrate-from-v1: --from-cpa-version requires a 1.x CPA directory (--from-cpa-dir <dir> or auto-detected <from-home>/cpa/config.yaml)" >&2
    exit 1
  fi
  if [ -n "${from_cpa_service}" ] && [ -z "${canon_from_cpa_dir}" ]; then
    echo "Refusing migrate-from-v1: --from-cpa-service requires a 1.x CPA directory (--from-cpa-dir <dir> or auto-detected <from-home>/cpa/config.yaml)" >&2
    exit 1
  fi

  local raw_target_data_dir="${USAGE_DATA_DIR:-"${CPAMP_DATA_DIR:-"${canon_target_home}/data"}"}"
  local canon_target_data_dir
  canon_target_data_dir="$(_canonicalize_migrate_path "target v2 data directory" "${raw_target_data_dir}")"
  local canon_bundle_dir="${canon_target_data_dir}/upgrade-backup"

  local raw_target_run_dir="${CPAMP_RUN_DIR:-"${canon_target_home}/run"}"
  local canon_target_run_dir
  canon_target_run_dir="$(_canonicalize_migrate_path "target v2 run directory" "${raw_target_run_dir}")"
  local canon_scratch_dir=""
  local scratch_args=()
  if [ -n "${raw_scratch_dir}" ]; then
    canon_scratch_dir="$(_canonicalize_migrate_path "scratch directory (--scratch-dir)" "${raw_scratch_dir}")"
    if [ -L "${raw_scratch_dir}" ] || [ -L "${canon_scratch_dir}" ]; then
      echo "Refusing migrate-from-v1: --scratch-dir must not be a symlink: ${canon_scratch_dir}" >&2
      exit 1
    fi
    if [ -e "${canon_scratch_dir}" ] && [ ! -d "${canon_scratch_dir}" ]; then
      echo "Refusing migrate-from-v1: --scratch-dir must be a directory: ${canon_scratch_dir}" >&2
      exit 1
    fi
    if _paths_overlap "${canon_scratch_dir}" "${canon_from_home}" ||
      _paths_overlap "${canon_scratch_dir}" "${canon_from_data_dir}" ||
      _paths_overlap "${canon_scratch_dir}" "${canon_target_home}" ||
      _paths_overlap "${canon_scratch_dir}" "${canon_target_data_dir}" ||
      _paths_overlap "${canon_scratch_dir}" "${canon_bundle_dir}" ||
      _paths_overlap "${canon_scratch_dir}" "${canon_target_run_dir}" ||
      _paths_overlap "${canon_scratch_dir}" "${canon_state_dir}" ||
      { [ -n "${canon_from_cpa_dir}" ] && _paths_overlap "${canon_scratch_dir}" "${canon_from_cpa_dir}"; }; then
      echo "Refusing overlapping --scratch-dir (${canon_scratch_dir})" >&2
      exit 1
    fi
    scratch_args=(--scratch-dir "${canon_scratch_dir}")
  fi

  if _paths_overlap "${canon_from_home}" "${canon_target_home}" ||
    _paths_overlap "${canon_from_home}" "${canon_target_data_dir}" ||
    _paths_overlap "${canon_from_home}" "${canon_target_run_dir}" ||
    _paths_overlap "${canon_from_home}" "${canon_state_dir}"; then
    echo "Refusing overlapping 1.x home and target/state paths (${canon_from_home} vs ${canon_target_home}, ${canon_target_data_dir}, ${canon_target_run_dir}, ${canon_state_dir})" >&2
    exit 1
  fi
  if _paths_overlap "${canon_from_data_dir}" "${canon_target_home}" ||
    _paths_overlap "${canon_from_data_dir}" "${canon_target_data_dir}" ||
    _paths_overlap "${canon_from_data_dir}" "${canon_target_run_dir}" ||
    _paths_overlap "${canon_from_data_dir}" "${canon_state_dir}"; then
    echo "Refusing overlapping 1.x data and target/state paths (${canon_from_data_dir})" >&2
    exit 1
  fi
  if [ -n "${canon_from_cpa_dir}" ]; then
    if _paths_overlap "${canon_from_cpa_dir}" "${canon_target_home}" ||
      _paths_overlap "${canon_from_cpa_dir}" "${canon_target_data_dir}" ||
      _paths_overlap "${canon_from_cpa_dir}" "${canon_target_run_dir}" ||
      _paths_overlap "${canon_from_cpa_dir}" "${canon_state_dir}" ||
      _paths_overlap "${canon_from_cpa_dir}" "${canon_from_data_dir}"; then
      echo "Refusing overlapping 1.x CPA directory (${canon_from_cpa_dir})" >&2
      exit 1
    fi
  fi
  if _paths_overlap "${canon_state_dir}" "${canon_target_home}" ||
    _paths_overlap "${canon_state_dir}" "${canon_target_data_dir}" ||
    _paths_overlap "${canon_state_dir}" "${canon_target_run_dir}"; then
    echo "Refusing overlapping state and target v2 paths (${canon_state_dir} vs ${canon_target_home}, ${canon_target_data_dir}, ${canon_target_run_dir})" >&2
    exit 1
  fi
  if _paths_overlap "${canon_target_data_dir}" "${canon_target_run_dir}"; then
    echo "Refusing overlapping target v2 data and run directories (${canon_target_data_dir} vs ${canon_target_run_dir})" >&2
    exit 1
  fi

  if [ "${skip_systemctl}" != "1" ]; then
    _reject_protect_home_path "1.x data directory" "${canon_from_data_dir}"
    if [ -n "${canon_from_cpa_dir}" ]; then
      _reject_protect_home_path "1.x CPA directory" "${canon_from_cpa_dir}"
    fi
    _reject_protect_home_path "target v2 data directory" "${canon_target_data_dir}"
    _reject_protect_home_path "target v2 run directory" "${canon_target_run_dir}"
  fi
  if [ -n "${canon_from_cpa_dir}" ]; then
    _inspect_v1_cpa_config_version "${canon_from_cpa_dir}/config.yaml"
    if [ "${_v1_cpa_cfg_version_state}" = "unsupported" ]; then
      echo "Refusing migrate-from-v1: 1.x CPA config.yaml declares unsupported config-version (${_v1_cpa_cfg_version_observed}); requires unquoted integer 8 or an unversioned v7 layout with CPA v8.x." >&2
      exit 1
    fi
    if [ "${_v1_cpa_cfg_version_state}" = "v7_unversioned" ] && [ -z "${raw_from_cpa_version}" ]; then
      echo "Refusing migrate-from-v1: 1.x CPA config.yaml lacks 'config-version: 8'; confirm the 1.x CPA release is v8.x (v8.0.0+) and pass --from-cpa-version <version> (e.g., --from-cpa-version 8.0.63)." >&2
      exit 1
    fi
  fi

  local source_bundle_dir=""
  source_bundle_dir="$(resolve_path "${script_dir}")"
  local has_source_bundle=0
  if [ "${source_bundle_dir}" != "${canon_target_home}" ] &&
    [ -f "${source_bundle_dir}/bin/cpamp" ] &&
    [ ! -L "${source_bundle_dir}/bin/cpamp" ]; then
    has_source_bundle=1
  fi

  local v2_cpamp_bin=""
  if [ -n "${CPAMP_MANAGER_BIN:-${CPAMP_BIN:-}}" ]; then
    v2_cpamp_bin="${CPAMP_MANAGER_BIN:-${CPAMP_BIN}}"
  elif [ -x "${canon_target_home}/bin/cpamp" ] && [ ! -L "${canon_target_home}/bin/cpamp" ]; then
    v2_cpamp_bin="${canon_target_home}/bin/cpamp"
  elif [ "${has_source_bundle}" -eq 1 ] && [ -x "${source_bundle_dir}/bin/cpamp" ]; then
    v2_cpamp_bin="${source_bundle_dir}/bin/cpamp"
  fi
  if [ -z "${v2_cpamp_bin}" ] || [ -L "${v2_cpamp_bin}" ] || [ ! -f "${v2_cpamp_bin}" ] || [ ! -x "${v2_cpamp_bin}" ]; then
    echo "Missing executable v2 cpamp binary (checked CPAMP_MANAGER_BIN, ${canon_target_home}/bin/cpamp, ${source_bundle_dir}/bin/cpamp)" >&2
    exit 1
  fi

  local from_service_was_active="unknown"
  local from_service_was_enabled="unknown"
  if [ -n "${systemctl_bin}" ]; then
    from_service_was_active="false"
    from_service_was_enabled="false"
    inspect_systemd_unit_state "${systemctl_bin}" "${from_service}"
    if [ "${_systemd_unit_state}" = "busy" ]; then
      from_service_was_active="true"
    fi
    if "${systemctl_bin}" is-enabled "${from_service}" >/dev/null 2>&1; then
      from_service_was_enabled="true"
    fi
  fi
  local from_cpa_service_was_active="false"
  local from_cpa_service_was_enabled="false"
  if [ -n "${from_cpa_service}" ]; then
    if [ -n "${systemctl_bin}" ]; then
      inspect_systemd_unit_state "${systemctl_bin}" "${from_cpa_service}"
      if [ "${_systemd_load_state}" = "not-found" ]; then
        echo "Refusing migrate-from-v1: 1.x CPA service ${from_cpa_service} was not found (LoadState=not-found)" >&2
        exit 1
      fi
      if [ "${_systemd_load_state}" = "masked" ]; then
        echo "Refusing migrate-from-v1: 1.x CPA service ${from_cpa_service} is masked (LoadState=masked)" >&2
        exit 1
      fi
      if [ "${_systemd_unit_state}" = "busy" ]; then
        from_cpa_service_was_active="true"
      fi
      _query_systemd_enablement_state "${systemctl_bin}" "${from_cpa_service}"
      if [ "${_systemd_enablement_query_failed}" -eq 0 ] && [ "${_systemd_enablement_state}" = "enabled" ]; then
        from_cpa_service_was_enabled="true"
      fi
    else
      from_cpa_service_was_active="unknown"
      from_cpa_service_was_enabled="unknown"
    fi
  fi

  local cpa_args=()
  if [ -n "${canon_from_cpa_dir}" ]; then
    cpa_args=(--cpa-dir "${canon_from_cpa_dir}")
  fi
  local version_args=()
  if [ -n "${source_version}" ]; then
    version_args=(--source-version "${source_version}")
  fi

  local resolved_runtime_root="${canon_target_data_dir}/runtime"
  local existing_env_runtime_root=""
  local existing_env_journal_path=""
  if [ -f "${target_env_file}" ] && [ ! -L "${target_env_file}" ] && [ -r "${target_env_file}" ]; then
    existing_env_runtime_root="$(_read_env_file_key "${target_env_file}" "CPAMP_RUNTIME_DATA_DIR")" || exit 1
    existing_env_journal_path="$(_read_env_file_key "${target_env_file}" "CPAMP_RUNTIME_JOURNAL_PATH")" || exit 1
  fi
  if [ -n "${existing_env_journal_path}" ]; then
    local _journal_rt_parent=""
    _journal_rt_parent="$(_go_dirname "$(_go_dirname "$(_go_clean_path "${existing_env_journal_path}")")")"
    resolved_runtime_root="$(_lexical_clean_abs_path "${canon_target_home}" "${_journal_rt_parent}")"
  elif [ -n "${existing_env_runtime_root}" ]; then
    resolved_runtime_root="$(_lexical_clean_abs_path "${canon_target_home}" "${existing_env_runtime_root}")"
  fi
  [ -n "${resolved_runtime_root}" ] || resolved_runtime_root="/"
  local v2_unit_path="${unit_dir}/${v2_service_name}"
  local systemd_managed=0
  local lifecycle_skip_reason="systemctl unavailable"
  if [ "${skip_systemctl}" = "1" ]; then
    lifecycle_skip_reason="--no-systemctl"
  elif [ -n "${systemctl_bin}" ]; then
    systemd_managed=1
  fi

  if [ "${do_confirm}" -ne 1 ]; then
    local dry_opt_flags=""
    if [ "${#scratch_args[@]}" -gt 0 ]; then
      dry_opt_flags="${dry_opt_flags} ${scratch_args[*]}"
    fi
    if [ "${#version_args[@]}" -gt 0 ]; then
      dry_opt_flags="${dry_opt_flags} ${version_args[*]}"
    fi
    if [ "${#cpa_args[@]}" -gt 0 ]; then
      dry_opt_flags="${dry_opt_flags} ${cpa_args[*]}"
    fi
    echo "Dry-run migration plan (no changes applied; pass --confirm to execute):"
    if [ "${skip_systemctl}" = "1" ]; then
      echo "  Lifecycle mode:   --no-systemctl (files and unit staged only; systemd stop/enable/start and Upgrade UI reachability checks skipped)"
    else
      echo "  Lifecycle mode:   systemd-managed (${v2_service_name})"
    fi
    echo "  1.x home:         ${canon_from_home}"
    if [ "${skip_systemctl}" = "1" ]; then
      echo "  1.x service:      ${from_service} (not queried: --no-systemctl; ensure stopped manually before --confirm)"
    elif [ -n "${systemctl_bin}" ]; then
      echo "  1.x service:      ${from_service} (active=${from_service_was_active}, enabled=${from_service_was_enabled})"
    else
      echo "  1.x service:      ${from_service} (not queried without root/systemctl; active/enabled checked when run via sudo --confirm)"
    fi
    echo "  1.x data dir:     ${canon_from_data_dir}"
    echo "  1.x CPA dir:      ${canon_from_cpa_dir:-none (external CPA or manual configuration in UI)}"
    if [ -n "${canon_from_cpa_dir}" ]; then
      echo "  1.x CPA version:  ${raw_from_cpa_version:-v8 (config-version: 8)}"
    fi
    if [ -n "${from_cpa_service}" ]; then
      if [ "${skip_systemctl}" = "1" ]; then
        echo "  1.x CPA service:  ${from_cpa_service} (not queried: --no-systemctl; ensure stopped manually before --confirm)"
      elif [ -n "${systemctl_bin}" ]; then
        echo "  1.x CPA service:  ${from_cpa_service} (active=${from_cpa_service_was_active}, enabled=${from_cpa_service_was_enabled})"
      else
        echo "  1.x CPA service:  ${from_cpa_service} (not queried without root/systemctl; active/enabled checked when run via sudo --confirm)"
      fi
    fi
    echo "  Source version:   ${source_version:-not supplied (source schema will be qualified)}"
    echo "  Target v2 home:   ${canon_target_home}"
    echo "  Target v2 data:   ${canon_target_data_dir}"
    echo "  Target v2 run:    ${canon_target_run_dir}"
    echo "  Environment file: ${target_env_file}"
    echo "  Runtime root:     ${resolved_runtime_root}"
    echo "  Backup bundle:    ${canon_bundle_dir}"
    echo "  State dir:        ${canon_state_dir}"
    [ -n "${canon_scratch_dir}" ] && echo "  Scratch dir:      ${canon_scratch_dir}"
    echo "  v2 service:       ${v2_service_name} (unit dir: ${unit_dir})"
    echo "  Public origin:    ${norm_public_origin:-<not set>}"
    echo "  Listen addr:      ${effective_http_addr}"
    if [ -n "${norm_public_origin}" ] && [ "${opt_http_addr_set}" -eq 0 ] && _is_wildcard_listen_host "${effective_http_host}"; then
      echo "  Note:             behind a local reverse proxy, pass --http-addr 127.0.0.1:${effective_http_port} to bind loopback only."
    fi
    if [ -n "${canon_from_cpa_dir}" ]; then
      local dry_live_cpa_pids=""
      dry_live_cpa_pids="$(_find_live_cpa_pids "${canon_from_cpa_dir}")"
      if [ -n "${dry_live_cpa_pids}" ]; then
        echo "  WARNING:          live CPA process(es) still using ${canon_from_cpa_dir}: ${dry_live_cpa_pids}; pass --from-cpa-service <unit> or stop them before --confirm."
      fi
    fi
    echo "  v2 cpamp binary:  ${v2_cpamp_bin}"
    echo "Planned stages:"
    if [ "${skip_systemctl}" = "1" ]; then
      if [ -n "${from_cpa_service}" ]; then
        echo "  1. Skip stopping ${from_service} and ${from_cpa_service} (--no-systemctl); ensure both are stopped manually while preserving 1.x files read-only"
      else
        echo "  1. Skip stopping ${from_service} (--no-systemctl); ensure it is stopped manually while preserving 1.x files read-only"
      fi
    else
      if [ -n "${from_cpa_service}" ]; then
        echo "  1. Stop ${from_service} then ${from_cpa_service} (if active) while preserving 1.x files read-only"
      else
        echo "  1. Stop ${from_service} (if active) while preserving 1.x files read-only"
      fi
    fi
    echo "  2. ${v2_cpamp_bin} upgrade preflight --legacy ${canon_from_data_dir} --target-dir ${canon_target_data_dir} --bundle ${canon_bundle_dir}${dry_opt_flags} --json"
    echo "  3. ${v2_cpamp_bin} upgrade run --legacy ${canon_from_data_dir} --target ${canon_target_data_dir} --bundle ${canon_bundle_dir}${dry_opt_flags}"
    echo "  4. ${v2_cpamp_bin} upgrade reconcile --legacy ${canon_from_data_dir} --target ${canon_target_data_dir} --bundle ${canon_bundle_dir}${dry_opt_flags} --json"
    if [ "${skip_systemctl}" = "1" ]; then
      echo "  5. Stage v2 Native home/env/systemd unit (${v2_unit_path}) without systemctl daemon-reload/enable/start; start service manually before opening Upgrade UI"
    else
      echo "  5. Install v2 Native home/env/systemd unit (${v2_service_name}) and start v2"
    fi
    return 0
  fi

  if [ "$(id -u)" -ne 0 ] && [ "${CPAMP_TEST_ALLOW_NON_ROOT_UPGRADE:-0}" != "1" ]; then
    echo "Refusing to run migrate-from-v1 --confirm without root privileges; re-run via sudo." >&2
    exit 1
  fi

  if [ -d "${canon_target_home}" ]; then
    ensure_no_active_upgrade_lock "${canon_target_home}" "migrate-from-v1"
  fi
  if [ -e "${canon_target_data_dir}" ]; then
    if [ -L "${canon_target_data_dir}" ] || [ ! -d "${canon_target_data_dir}" ]; then
      echo "Refusing migrate-from-v1: target data path is not a regular directory: ${canon_target_data_dir}" >&2
      exit 1
    fi
    if ! _is_dir_empty_posix "${canon_target_data_dir}"; then
      echo "Refusing migrate-from-v1: target v2 data directory is not empty: ${canon_target_data_dir}" >&2
      exit 1
    fi
  fi
  _resolve_effective_systemd_unit "${unit_dir}" "${v2_service_name}"
  if [ "${_eff_unit_shadowed_by_higher}" -eq 1 ]; then
    echo "Refusing migrate-from-v1: target v2 unit ${v2_unit_path} is shadowed by ${_eff_unit_shadowed_by_path}" >&2
    exit 1
  fi
  case "${_eff_unit_kind}" in
    masked_symlink)
      echo "Refusing migrate-from-v1: target v2 unit ${v2_service_name} is masked (${_eff_unit_path} -> /dev/null); unmask it first." >&2
      exit 1
      ;;
    masked_empty)
      echo "Refusing migrate-from-v1: target v2 unit ${v2_service_name} is masked (0-byte ${_eff_unit_path}); unmask it first." >&2
      exit 1
      ;;
    symlink)
      echo "Refusing migrate-from-v1: target v2 unit path is a symlink: ${_eff_unit_path}" >&2
      exit 1
      ;;
    other)
      echo "Refusing migrate-from-v1: target v2 unit path is not a regular file: ${_eff_unit_path}" >&2
      exit 1
      ;;
    regular)
      if [ "${_eff_unit_origin}" != "persistent" ]; then
        echo "Refusing migrate-from-v1: effective target v2 unit ${_eff_unit_path} has ${_eff_unit_origin} origin; resolve it before migrating." >&2
        exit 1
      fi
      ;;
  esac
  if [ "${skip_systemctl}" != "1" ] && [ -n "${systemctl_bin}" ]; then
    if ! _verify_systemctl_unit_dir_scope "${systemctl_bin}" "${v2_service_name}" "${unit_dir}" "${v2_unit_path}"; then
      exit 1
    fi
    inspect_systemd_unit_state "${systemctl_bin}" "${v2_service_name}"
    if [ "${_systemd_unit_state}" = "busy" ]; then
      echo "Refusing migrate-from-v1: target v2 unit ${v2_service_name} is already active" >&2
      exit 1
    fi
    if [ "${_eff_unit_kind}" != "absent" ] || [ "${_systemd_load_state}" != "not-found" ]; then
      _query_systemd_enablement_state_in_scope "${systemctl_bin}" "${v2_service_name}"
      if [ "${_systemd_enablement_query_failed}" -eq 1 ]; then
        echo "Refusing migrate-from-v1: failed to query systemd enablement state for target v2 unit ${v2_service_name}" >&2
        exit 1
      fi
      if _is_protected_nonboolean_enablement_state "${_systemd_enablement_state}" || [ "${_systemd_enablement_state}" = "bad" ]; then
        echo "Refusing migrate-from-v1: target v2 unit ${v2_service_name} has protected enablement state (${_systemd_enablement_state}); resolve it before migrating." >&2
        exit 1
      fi
    fi
  fi

  if [ ! -e "${canon_state_dir}" ]; then
    (umask 077 && mkdir -p "${canon_state_dir}")
  elif [ -L "${canon_state_dir}" ] || [ ! -d "${canon_state_dir}" ]; then
    echo "Refusing unsafe state directory: ${canon_state_dir}" >&2
    exit 1
  fi
  chmod 0700 "${canon_state_dir}"
  if [ "$(id -u)" -eq 0 ]; then
    chown -h 0:0 "${canon_state_dir}" 2>/dev/null || true
  fi
  _acquire_migrate_state_lock "${canon_state_dir}/.lock"

  local manifest_path="${canon_state_dir}/manifest"
  if [ -L "${manifest_path}" ]; then
    echo "Refusing symlinked migration manifest: ${manifest_path}" >&2
    exit 1
  fi
  if [ -e "${manifest_path}" ]; then
    echo "Refusing migrate-from-v1: state manifest already exists at ${manifest_path} (inspect state or run --rollback first)" >&2
    exit 1
  fi

  if [ -n "${systemctl_bin}" ] && [ "${from_service_was_active}" = "true" ]; then
    "${systemctl_bin}" stop "${from_service}"
    local stop_wait=0
    while [ "${stop_wait}" -lt 50 ]; do
      inspect_systemd_unit_state "${systemctl_bin}" "${from_service}"
      [ "${_systemd_unit_state}" = "stopped" ] && break
      sleep 0.1
      stop_wait=$((stop_wait + 1))
    done
    if [ "${_systemd_unit_state}" = "busy" ]; then
      echo "Refusing migrate-from-v1: 1.x service ${from_service} remained active after stop" >&2
      exit 1
    fi
  fi
  if [ -n "${systemctl_bin}" ] && [ -n "${from_cpa_service}" ] && [ "${from_cpa_service_was_active}" = "true" ]; then
    if ! "${systemctl_bin}" stop "${from_cpa_service}"; then
      if [ "${from_service_was_active}" = "true" ]; then
        echo "Restarting previously active 1.x service (${from_service})..." >&2
        "${systemctl_bin}" start "${from_service}" || echo "Warning: failed to restart ${from_service}" >&2
      fi
      echo "Refusing migrate-from-v1: failed to stop 1.x CPA service ${from_cpa_service}" >&2
      exit 1
    fi
    local cpa_stop_wait=0
    while [ "${cpa_stop_wait}" -lt 50 ]; do
      inspect_systemd_unit_state "${systemctl_bin}" "${from_cpa_service}"
      [ "${_systemd_unit_state}" = "stopped" ] && break
      sleep 0.1
      cpa_stop_wait=$((cpa_stop_wait + 1))
    done
    if [ "${_systemd_unit_state}" = "busy" ]; then
      if [ "${from_service_was_active}" = "true" ]; then
        echo "Restarting previously active 1.x service (${from_service})..." >&2
        "${systemctl_bin}" start "${from_service}" || echo "Warning: failed to restart ${from_service}" >&2
      fi
      echo "Refusing migrate-from-v1: 1.x CPA service ${from_cpa_service} remained active after stop" >&2
      exit 1
    fi
  fi

  _mig_from_home="${canon_from_home}"
  _mig_from_service="${from_service}"
  _mig_from_data_dir="${canon_from_data_dir}"
  _mig_from_cpa_dir="${canon_from_cpa_dir}"
  _mig_from_cpa_version="${raw_from_cpa_version}"
  _mig_from_cpa_service="${from_cpa_service}"
  _mig_from_cpa_active="${from_cpa_service_was_active}"
  _mig_from_cpa_enabled="${from_cpa_service_was_enabled}"
  _mig_source_version="${source_version}"
  _mig_from_active="${from_service_was_active}"
  _mig_from_enabled="${from_service_was_enabled}"
  _mig_target_home="${canon_target_home}"
  _mig_target_data_dir="${canon_target_data_dir}"
  _mig_target_run_dir="${canon_target_run_dir}"
  _mig_bundle_dir="${canon_bundle_dir}"
  _mig_v2_service="${v2_service_name}"
  _mig_unit_dir="${unit_dir}"
  _mig_public_origin="${norm_public_origin}"
  _mig_http_addr="${opt_http_addr}"
  _mig_phase="stopped"
  _write_migrate_manifest "${manifest_path}"

  if [ -n "${canon_from_cpa_dir}" ]; then
    local live_cpa_pids=""
    live_cpa_pids="$(_find_live_cpa_pids "${canon_from_cpa_dir}")"
    if [ -n "${live_cpa_pids}" ]; then
      echo "Refusing migrate-from-v1: live CPA process(es) are still using ${canon_from_cpa_dir}: ${live_cpa_pids}. Pass --from-cpa-service <unit> or stop the 1.x CPA process before retrying." >&2
      rm -f "${manifest_path}" 2>/dev/null || true
      if [ -n "${systemctl_bin}" ]; then
        if [ -n "${from_cpa_service}" ] && [ "${from_cpa_service_was_active}" = "true" ]; then
          echo "Restarting previously active 1.x CPA service (${from_cpa_service})..." >&2
          "${systemctl_bin}" start "${from_cpa_service}" || echo "Warning: failed to restart ${from_cpa_service}" >&2
        fi
        if [ "${from_service_was_active}" = "true" ]; then
          echo "Restarting previously active 1.x service (${from_service})..." >&2
          "${systemctl_bin}" start "${from_service}" || echo "Warning: failed to restart ${from_service}" >&2
        fi
      fi
      exit 1
    fi
  fi

  local created_target_home=0 created_target_data_dir=0
  if [ ! -e "${canon_target_home}" ]; then
    (umask 022 && mkdir -p "${canon_target_home}")
    chmod 0755 "${canon_target_home}"
    if [ "$(id -u)" -eq 0 ]; then
      chown -h 0:0 "${canon_target_home}"
    fi
    created_target_home=1
  fi
  if [ ! -e "${canon_target_data_dir}" ]; then
    (umask 077 && mkdir -p "${canon_target_data_dir}")
    chmod 0700 "${canon_target_data_dir}"
    if [ "$(id -u)" -eq 0 ]; then
      chown -h 0:0 "${canon_target_data_dir}"
    fi
    created_target_data_dir=1
  fi

  if [ -n "${canon_scratch_dir}" ] && [ ! -e "${canon_scratch_dir}" ]; then
    (umask 077 && mkdir -p "${canon_scratch_dir}")
    chmod 0700 "${canon_scratch_dir}"
  fi

  local pre_stage_ctl_display pre_stage_rollback_cmd
  pre_stage_ctl_display="$(_resolve_migrate_ctl_display "${canon_target_home}")"
  pre_stage_rollback_cmd="$(_format_migrate_rollback_cmd "${pre_stage_ctl_display}" "${canon_state_dir}" "${canon_target_home}" "${skip_systemctl}")"

  local preflight_args=(
    upgrade preflight
    --legacy "${canon_from_data_dir}"
    --target-dir "${canon_target_data_dir}"
    --bundle "${canon_bundle_dir}"
  )
  if [ "${#version_args[@]}" -gt 0 ]; then
    preflight_args+=("${version_args[@]}")
  fi
  if [ "${#scratch_args[@]}" -gt 0 ]; then
    preflight_args+=("${scratch_args[@]}")
  fi
  if [ "${#cpa_args[@]}" -gt 0 ]; then
    preflight_args+=("${cpa_args[@]}")
  fi
  preflight_args+=(--json)

  local preflight_rc=0 preflight_out=""
  set +e
  preflight_out="$("${v2_cpamp_bin}" "${preflight_args[@]}")"
  preflight_rc=$?
  set -e
  local preflight_ready_false_re='"ready"[[:space:]]*:[[:space:]]*false'
  if [ "${preflight_rc}" -ne 0 ] || [[ "${preflight_out}" =~ ${preflight_ready_false_re} ]]; then
    echo "Upgrade preflight failed or blocked migration:" >&2
    _print_preflight_blocked_summary "${preflight_out}"
    [ -n "${preflight_out}" ] && printf '%s\n' "${preflight_out}" >&2
    if [ "${created_target_data_dir}" -eq 1 ] && _is_dir_empty_posix "${canon_target_data_dir}"; then
      rmdir "${canon_target_data_dir}" 2>/dev/null || true
    fi
    if [ "${created_target_home}" -eq 1 ] && _is_dir_empty_posix "${canon_target_home}"; then
      rmdir "${canon_target_home}" 2>/dev/null || true
    fi
    rm -f "${manifest_path}" 2>/dev/null || true
    if [ -n "${systemctl_bin}" ]; then
      if [ -n "${from_cpa_service}" ] && [ "${from_cpa_service_was_active}" = "true" ]; then
        echo "Restarting previously active 1.x CPA service (${from_cpa_service})..." >&2
        "${systemctl_bin}" start "${from_cpa_service}" || echo "Warning: failed to restart ${from_cpa_service}" >&2
      fi
      if [ "${from_service_was_active}" = "true" ]; then
        echo "Restarting previously active 1.x service (${from_service})..." >&2
        "${systemctl_bin}" start "${from_service}" || echo "Warning: failed to restart ${from_service}" >&2
      fi
    fi
    exit 1
  fi

  _mig_phase="preflighted"
  _write_migrate_manifest "${manifest_path}"

  local run_args=(
    upgrade run
    --legacy "${canon_from_data_dir}"
    --target "${canon_target_data_dir}"
    --bundle "${canon_bundle_dir}"
  )
  if [ "${#version_args[@]}" -gt 0 ]; then
    run_args+=("${version_args[@]}")
  fi
  if [ "${#scratch_args[@]}" -gt 0 ]; then
    run_args+=("${scratch_args[@]}")
  fi
  if [ "${#cpa_args[@]}" -gt 0 ]; then
    run_args+=("${cpa_args[@]}")
  fi
  if ! "${v2_cpamp_bin}" "${run_args[@]}"; then
    if [ "${systemd_managed}" -eq 1 ]; then
      echo "Upgrade run failed; original 1.x files remain untouched and 1.x service(s) remain stopped. Restore via: ${pre_stage_rollback_cmd}" >&2
    else
      echo "Upgrade run failed; original 1.x files remain untouched (service lifecycle skipped: ${lifecycle_skip_reason}). Record rollback state via: ${pre_stage_rollback_cmd}" >&2
    fi
    exit 1
  fi

  _mig_phase="copied-in"
  _write_migrate_manifest "${manifest_path}"

  local reconcile_args=(
    upgrade reconcile
    --legacy "${canon_from_data_dir}"
    --target "${canon_target_data_dir}"
    --bundle "${canon_bundle_dir}"
  )
  if [ "${#version_args[@]}" -gt 0 ]; then
    reconcile_args+=("${version_args[@]}")
  fi
  if [ "${#scratch_args[@]}" -gt 0 ]; then
    reconcile_args+=("${scratch_args[@]}")
  fi
  if [ "${#cpa_args[@]}" -gt 0 ]; then
    reconcile_args+=("${cpa_args[@]}")
  fi
  reconcile_args+=(--json)
  local reconcile_code=0 reconcile_json="" reconcile_error_code=""
  local reconcile_code_re='"errorCode"[[:space:]]*:[[:space:]]*"([^"]+)"'
  local reconcile_ready_re='"ready"[[:space:]]*:[[:space:]]*true'
  local reconcile_recorded_true_re='"recorded"[[:space:]]*:[[:space:]]*true'
  local reconcile_recorded_false_re='"recorded"[[:space:]]*:[[:space:]]*false'
  set +e
  reconcile_json="$("${v2_cpamp_bin}" "${reconcile_args[@]}")"
  reconcile_code=$?
  set -e
  if [[ "${reconcile_json}" =~ ${reconcile_code_re} ]]; then
    reconcile_error_code="${BASH_REMATCH[1]}"
  fi
  if [ "${reconcile_code}" -eq 0 ]; then
    if ! [[ "${reconcile_json}" =~ ${reconcile_ready_re} ]] ||
      ! [[ "${reconcile_json}" =~ ${reconcile_recorded_true_re} ]] ||
      [ -n "${reconcile_error_code}" ]; then
      if [ "${systemd_managed}" -eq 1 ]; then
        echo "Reconcile returned exit 0 without a recorded ready report; originals remain stopped. Restore via: ${pre_stage_rollback_cmd}" >&2
      else
        echo "Reconcile returned exit 0 without a recorded ready report (service lifecycle skipped: ${lifecycle_skip_reason}). Record rollback state via: ${pre_stage_rollback_cmd}" >&2
      fi
      exit 1
    fi
    _mig_phase="reconciled"
  elif [ "${reconcile_code}" -eq 1 ] &&
    [ "${reconcile_error_code}" = "upgrade_reconcile_mismatch" ] &&
    [[ "${reconcile_json}" =~ ${reconcile_ready_re} ]] &&
    [[ "${reconcile_json}" =~ ${reconcile_recorded_false_re} ]]; then
    if [ "${systemd_managed}" -eq 1 ]; then
      echo "Reconciliation requires a recorded decision (upgrade_reconcile_mismatch). Opening Upgrade-only UI; no gaps have been silently accepted."
    else
      echo "Reconciliation requires a recorded decision (upgrade_reconcile_mismatch); no gaps have been silently accepted. Service start was skipped (${lifecycle_skip_reason}); start ${v2_service_name} before opening the Upgrade UI."
    fi
    _mig_phase="reconcile-pending"
  else
    if [ "${systemd_managed}" -eq 1 ]; then
      echo "Reconcile refused (${reconcile_error_code:-exit ${reconcile_code}}); originals remain stopped. Restore via: ${pre_stage_rollback_cmd}" >&2
    else
      echo "Reconcile refused (${reconcile_error_code:-exit ${reconcile_code}}) (service lifecycle skipped: ${lifecycle_skip_reason}). Record rollback state via: ${pre_stage_rollback_cmd}" >&2
    fi
    exit 1
  fi
  _write_migrate_manifest "${manifest_path}"

  if [ "${has_source_bundle}" -eq 1 ]; then
    _stage_bundle_to_target_home "${source_bundle_dir}" "${canon_target_home}"
  fi

  local worker_socket="${canon_target_run_dir}/cpamp-upgrade/worker.sock"
  local env_path="${canon_target_home}/cpamp.env"
  _mig_effective_public_origin=""
  _upsert_cpamp_env \
    "${env_path}" \
    "${worker_socket}" \
    "${canon_from_data_dir}" \
    "${canon_bundle_dir}" \
    "${canon_from_cpa_dir}" \
    "${norm_public_origin}" \
    "${raw_from_cpa_version}" \
    "${opt_http_addr}"

  local install_args=(
    --home "${canon_target_home}"
    --service-name "${v2_service_name}"
    --unit-dir "${unit_dir}"
  )
  if [ "${skip_systemctl}" = "1" ]; then
    install_args+=(--no-systemctl)
  fi
  if [ "${opt_http_addr_set}" -eq 1 ]; then
    install_args+=(--http-addr "${opt_http_addr}")
  fi

  local install_ctl_bin="${canon_target_home}/cpampctl"
  if [ -x "${install_ctl_bin}" ] && [ ! -L "${install_ctl_bin}" ]; then
    (
      export USAGE_DATA_DIR="${canon_target_data_dir}"
      export USAGE_DB_PATH="${canon_target_data_dir}/usage.sqlite"
      export CPAMP_RUN_DIR="${canon_target_run_dir}"
      export CPAMP_HOME="${canon_target_home}"
      if [ "${opt_http_addr_set}" -eq 1 ]; then
        export HTTP_ADDR="${opt_http_addr}"
      fi
      exec "${install_ctl_bin}" install "${install_args[@]}"
    )
  else
    if [ "${opt_http_addr_set}" -eq 1 ]; then
      USAGE_DATA_DIR="${canon_target_data_dir}" \
      USAGE_DB_PATH="${canon_target_data_dir}/usage.sqlite" \
      CPAMP_RUN_DIR="${canon_target_run_dir}" \
      CPAMP_HOME="${canon_target_home}" \
      HTTP_ADDR="${opt_http_addr}" \
        install_service "${install_args[@]}"
    else
      USAGE_DATA_DIR="${canon_target_data_dir}" \
      USAGE_DB_PATH="${canon_target_data_dir}/usage.sqlite" \
      CPAMP_RUN_DIR="${canon_target_run_dir}" \
      CPAMP_HOME="${canon_target_home}" \
        install_service "${install_args[@]}"
    fi
  fi

  local ctl_display
  ctl_display="$(_resolve_migrate_ctl_display "${canon_target_home}")"
  local q_ctl
  q_ctl="$(_shell_quote_posix "${ctl_display}")"
  local post_stage_rollback_cmd
  post_stage_rollback_cmd="$(_format_migrate_rollback_cmd "${ctl_display}" "${canon_state_dir}" "${canon_target_home}" "${skip_systemctl}")"

  if [ -n "${systemctl_bin}" ]; then
    if [ "${from_service_was_enabled}" = "true" ]; then
      "${systemctl_bin}" disable "${from_service}" >/dev/null 2>&1 || true
    fi
    if [ -n "${from_cpa_service}" ] && [ "${from_cpa_service_was_enabled}" = "true" ]; then
      "${systemctl_bin}" disable "${from_cpa_service}" >/dev/null 2>&1 || true
    fi
    if ! "${systemctl_bin}" start "${v2_service_name}" || ! systemctl_unit_is_active_healthy "${systemctl_bin}" "${v2_service_name}"; then
      echo "Failed to start or confirm active healthy state for ${v2_service_name}; inspect logs with 'sudo journalctl -u ${v2_service_name} -n 100 --no-pager' or restore ${from_service} via: ${post_stage_rollback_cmd}" >&2
      exit 1
    fi
  fi

  _mig_phase="deployed"
  _write_migrate_manifest "${manifest_path}"

  local http_addr="${effective_http_addr}"
  local http_host="${effective_http_host}"
  local http_port="${effective_http_port}"
  local ui_origin="${_mig_effective_public_origin}"
  if [ -z "${ui_origin}" ]; then
    ui_origin="http://127.0.0.1:${http_port}"
  fi
  local access_cmd="sudo ${q_ctl} access show"
  if [ "${canon_target_home}" != "/opt/cpamp" ] || [ "${ctl_display}" != "${canon_target_home}/cpampctl" ]; then
    access_cmd="${access_cmd} --home $(_shell_quote_posix "${canon_target_home}")"
  fi
  if [ "${v2_service_name}" != "cpamp.service" ]; then
    access_cmd="${access_cmd} --service-name $(_shell_quote_posix "${v2_service_name}")"
  fi
  if [ "${unit_dir}" != "/etc/systemd/system" ]; then
    access_cmd="${access_cmd} --unit-dir $(_shell_quote_posix "${unit_dir}")"
  fi

  if [ "${systemd_managed}" -eq 1 ]; then
    echo "Migration staged and v2 service started (${v2_service_name})."
    echo "Target install home: ${canon_target_home}"
    echo "Target data directory: ${canon_target_data_dir}"
    echo "Target run directory: ${canon_target_run_dir}"
    echo "Environment file: ${env_path}"
    echo "Unit file: ${v2_unit_path}"
    echo "Managed CPA config/auth (after Managed activation): ${resolved_runtime_root}/supervisor/destination/{config.yaml,auth/}"
    echo "Managed CPA plugins/data: ${resolved_runtime_root}/gateway/{plugins/,data/}"
    echo "Backup bundle: ${canon_bundle_dir}"
    echo "Migration state: ${canon_state_dir}"
    echo "Listen address: ${http_addr}"
    if [ -n "${_mig_effective_public_origin}" ] && _is_wildcard_listen_host "${http_host}"; then
      echo "Note: local reverse-proxy setups can bind loopback via --http-addr 127.0.0.1:${http_port}."
    fi
    echo "Upgrade UI: ${ui_origin}/.well-known/cpamp-bootstrap/ui"
    echo "Authenticate with your existing 1.x Manager admin key to complete reconciliation (if pending), choose Managed/External CPA & routing prefixes, verify, and activate v2."
    echo "Note: 'cpamp initialize' applies only to fresh empty installs, not 1.x migrations."
    echo "Service lifecycle (authoritative): sudo systemctl status/restart/stop/start ${v2_service_name} (do not start another launcher via ${q_ctl} start alongside systemd)."
    echo "Managed CPA logs: written to service logs (journalctl -u ${v2_service_name}) by default (logging-to-file: false); inspect with: sudo journalctl -u ${v2_service_name} -n 100 --no-pager"
    echo "Note: root/service-owned runtime directories (${resolved_runtime_root}) require sudo to inspect."
    echo "Check access routes after activation: ${access_cmd}"
    echo "Console verification note: requests to <control-prefix> require 'Accept: text/html' (e.g., curl -sI -H 'Accept: text/html' ${ui_origin}<control-prefix>)."
    echo "Explicit rollback: ${post_stage_rollback_cmd}"
  else
    echo "Migration files and systemd unit staged (${v2_service_name} at ${v2_unit_path}; ${lifecycle_skip_reason})."
    echo "Lifecycle notice: service lifecycle (stopping 1.x services, starting ${v2_service_name}, and verifying Upgrade UI reachability) was NOT executed."
    echo "Target install home: ${canon_target_home}"
    echo "Target data directory: ${canon_target_data_dir}"
    echo "Target run directory: ${canon_target_run_dir}"
    echo "Environment file: ${env_path}"
    echo "Unit file: ${v2_unit_path}"
    echo "Managed CPA config/auth (after Managed activation): ${resolved_runtime_root}/supervisor/destination/{config.yaml,auth/}"
    echo "Managed CPA plugins/data: ${resolved_runtime_root}/gateway/{plugins/,data/}"
    echo "Backup bundle: ${canon_bundle_dir}"
    echo "Migration state: ${canon_state_dir}"
    echo "Listen address (configured): ${http_addr}"
    if [ -n "${_mig_effective_public_origin}" ] && _is_wildcard_listen_host "${http_host}"; then
      echo "Note: local reverse-proxy setups can bind loopback via --http-addr 127.0.0.1:${http_port}."
    fi
    echo "Next steps (required before opening the Upgrade UI):"
    echo "  1. Ensure 1.x service(s) (${from_service}${from_cpa_service:+, ${from_cpa_service}}) are stopped and disabled if still running."
    if _is_standard_systemd_unit_dir "${unit_dir}"; then
      echo "  2. Load and start the staged systemd unit: sudo systemctl daemon-reload && sudo systemctl enable --now ${v2_service_name}"
    else
      echo "  2. Install ${v2_unit_path} into your systemd unit directory (e.g., /etc/systemd/system/${v2_service_name}) and run: sudo systemctl daemon-reload && sudo systemctl enable --now ${v2_service_name}"
    fi
    echo "     (The staged unit loads ${env_path} with resolved USAGE_DATA_DIR and CPAMP_RUN_DIR; do not launch bare ${q_ctl} start without those settings.)"
    echo "  3. Once ${v2_service_name} is running and reachable, open the Upgrade UI at: ${ui_origin}/.well-known/cpamp-bootstrap/ui"
    echo "     Authenticate with your existing 1.x Manager admin key to complete reconciliation (if pending), choose Managed/External CPA & routing prefixes, verify, and activate v2."
    echo "Note: 'cpamp initialize' applies only to fresh empty installs, not 1.x migrations."
    echo "If managed via systemd, use authoritative lifecycle controls: sudo systemctl status/restart/stop/start ${v2_service_name} (do not start another launcher via ${q_ctl} start alongside systemd)."
    echo "Managed CPA logs: written to service logs (journalctl -u ${v2_service_name}) by default (logging-to-file: false); inspect with: sudo journalctl -u ${v2_service_name} -n 100 --no-pager"
    echo "Note: root/service-owned runtime directories (${resolved_runtime_root}) require sudo to inspect."
    echo "Check access routes after activation: ${access_cmd}"
    echo "Console verification note: requests to <control-prefix> require 'Accept: text/html' (e.g., curl -sI -H 'Accept: text/html' ${ui_origin}<control-prefix>)."
    echo "Explicit rollback: ${post_stage_rollback_cmd}"
  fi
  if [ -n "${_mig_effective_public_origin}" ]; then
    local nginx_server_name nginx_server_name_note="" nginx_upstream
    nginx_server_name="$(_public_origin_host "${_mig_effective_public_origin}")"
    case "${nginx_server_name}" in
      \[*\])
        nginx_server_name="_"
        nginx_server_name_note="      # IPv6 literal origin: add listen [::]:80; / listen [::]:443 ssl;
"
        ;;
    esac
    if _is_wildcard_listen_host "${http_host}"; then
      nginx_upstream="127.0.0.1:${http_port}"
    else
      nginx_upstream="${http_addr}"
    fi
    cat <<EOF
Nginx reference snippet (define the map block inside http {}):
  # map \$http_upgrade \$connection_upgrade {
  #     default upgrade;
  #     ''      close;
  # }
  server {
      listen 80;
${nginx_server_name_note}      server_name ${nginx_server_name};

      client_max_body_size 64m;
      merge_slashes off;

      location / {
          proxy_http_version 1.1;
          proxy_buffering off;
          proxy_request_buffering off;
          proxy_cache off;
          proxy_read_timeout 3600s;
          proxy_send_timeout 3600s;
          proxy_set_header Host              \$http_host;
          proxy_set_header X-Real-IP         \$remote_addr;
          proxy_set_header X-Forwarded-For   \$proxy_add_x_forwarded_for;
          proxy_set_header X-Forwarded-Proto \$scheme;
          proxy_set_header Upgrade           \$http_upgrade;
          proxy_set_header Connection        \$connection_upgrade;
          proxy_pass http://${nginx_upstream};
      }
  }
EOF
  fi
  _cpamp_cleanup_migrate_state
  trap - EXIT
}

recover_slot() {
  local target_home="${home_dir}" launcher="" service_name="cpamp.service" confirmed=0
  while [ "$#" -gt 0 ]; do
    case "$1" in
      --confirm-stopped) confirmed=1; shift ;;
      --home=*|--launcher=*|--service-name=*)
        if [ -z "${1#*=}" ]; then
          echo "Refusing slot recovery: ${1%%=*} requires a value" >&2
          return 1
        fi
        case "${1%%=*}" in
          --home) target_home="${1#*=}" ;;
          --launcher) launcher="${1#*=}" ;;
          --service-name) service_name="${1#*=}" ;;
        esac
        shift
        ;;
      --home|--launcher|--service-name)
        if [ "$#" -lt 2 ] || [ -z "$2" ]; then
          echo "Refusing slot recovery: $1 requires a value" >&2
          return 1
        fi
        case "$1" in
          --home) target_home="$2" ;;
          --launcher) launcher="$2" ;;
          --service-name) service_name="$2" ;;
        esac
        shift 2
        ;;
      *) echo "Refusing slot recovery: unknown option $1" >&2; return 1 ;;
    esac
  done
  if [ "${confirmed}" -ne 1 ]; then
    echo "Refusing slot recovery: stop the service and pass --confirm-stopped; recovery never stops or starts it." >&2
    return 1
  fi
  if [ ! -d "${target_home}" ] || [ -L "${target_home}" ]; then
    echo "Refusing slot recovery: invalid installation home ${target_home}" >&2
    return 1
  fi
  target_home="$(cd "${target_home}" && pwd -P)"
  [ -n "${launcher}" ] || launcher="${target_home}/bin/cpamp-launcher"
  case "${launcher}" in
    /*) ;;
    *) echo "Refusing slot recovery: launcher must be an absolute path" >&2; return 1 ;;
  esac
  case "${launcher}/" in
    *//*|*/./*|*/../*) echo "Refusing slot recovery: unsafe launcher path ${launcher}" >&2; return 1 ;;
  esac
  # A privileged recovery must not execute a replaceable file or follow symlinks.
  local component="" part info owner mode rest="${launcher#/}/"
  while [ -n "${rest}" ]; do
    part="${rest%%/*}"
    rest="${rest#*/}"
    [ -n "${part}" ] || continue
    component="${component}/${part}"
    if [ -L "${component}" ] || [ ! -e "${component}" ]; then
      echo "Refusing slot recovery: unsafe launcher path component ${component}" >&2
      return 1
    fi
    if [ "${component}" != "${launcher}" ] && [ ! -d "${component}" ]; then
      echo "Refusing slot recovery: launcher path component is not a directory: ${component}" >&2
      return 1
    fi
    if ! info="$(path_owner_and_mode "${component}")"; then
      echo "Refusing slot recovery: cannot inspect ${component}" >&2
      return 1
    fi
    owner="${info%%:*}"; info="${info#*:}"; mode="${info#*:}"
    if [ "${owner}" != 0 ] || is_group_or_world_writable_mode "${mode}"; then
      echo "Refusing slot recovery: launcher path must be root-owned and not group/world writable: ${component}" >&2
      return 1
    fi
  done
  if [ ! -f "${launcher}" ] || [ ! -x "${launcher}" ]; then
    echo "Refusing slot recovery: launcher is not a regular executable: ${launcher}" >&2
    return 1
  fi
  acquire_upgrade_lock "${target_home}/.upgrade.lock"
  if [ "$(uname -s)" = Linux ] && [ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1; then
    inspect_systemd_unit_state "$(command -v systemctl)" "${service_name}"
    if [ "${_systemd_unit_state}" != stopped ]; then
      echo "Refusing slot recovery: ${service_name} is active or transitioning; stop it first." >&2
      return 1
    fi
  fi
  local launcher_help
  if ! launcher_help="$("${launcher}" --help 2>&1)" || [[ "${launcher_help}" != *slot-recover* ]]; then
    echo "Refusing slot recovery: launcher does not advertise slot-recover; use --launcher with a compatible offline binary." >&2
    return 1
  fi
  echo "Slot recovery uses cpamp.env and caller environment; export any custom systemd unit or drop-in path settings before continuing." >&2
  (
    # Match the native wrapper's environment without sourcing shell code.
    # Caller overrides remain authoritative, as in the upgrade path.
    local key value
    # Include Manager config and the original CPA name in the stop checks.
    for key in CPAMP_CONFIG CPA_MANAGER_CONFIG CPAMP_CPA_EXECUTABLE USAGE_DB_PATH USAGE_DATA_DIR CPAMP_DATA_DIR \
      CPAMP_RUN_DIR CPAMP_LOG_DIR CPAMP_PID_FILE CPAMP_LOG_FILE CPAMP_BIN_DIR \
      CPAMP_NATIVE_BIN_DIR CPAMP_NATIVE_DATA_DIR CPAMP_NATIVE_RUN_DIR CPAMP_NATIVE_LOG_DIR CPAMP_NATIVE_PID_FILE CPAMP_NATIVE_LOG_FILE \
      CPAMP_RUNTIME_DATA_DIR CPAMP_RUNTIME_JOURNAL_PATH CPAMP_RUNTIME_TOKEN_FILE \
      HTTP_ADDR PORT CPAMP_PUBLIC_PORT CPAMP_INGRESS_ADDR CPAMP_RUNTIME_ADDR CPAMP_RUNTIME_PORT CPAMP_RUNTIME_URL \
      CPAMP_MANAGER_ADDR CPAMP_MANAGER_PORT CPAMP_MANAGER_URL CPAMP_INGRESS_CONTROL_ADDR CPAMP_INGRESS_CONTROL_PORT \
      CPAMP_INGRESS_CONTROL_URL CPAMP_RUNTIME_CPA_ADDR CPAMP_CPA_PORT CPAMP_GATEWAY_URL CPA_UPSTREAM_URL CPAMP_LAUNCHER_CONTROL_ADDR; do
      if [ -z "${!key:-}" ]; then
        value="$(_read_env_file_key "${target_home}/cpamp.env" "${key}")" || exit 1
        if [ -n "${value}" ]; then export "${key}=${value}"; fi
      fi
    done
    if [ -z "${CPAMP_GATEWAY_URL:-}" ] && [ -n "${CPA_UPSTREAM_URL:-}" ]; then
      export CPAMP_GATEWAY_URL="${CPA_UPSTREAM_URL}"
    fi
    export CPAMP_NATIVE_BIN_DIR="${CPAMP_NATIVE_BIN_DIR:-${CPAMP_BIN_DIR:-${target_home}/bin}}"
    export CPAMP_NATIVE_DATA_DIR="${CPAMP_NATIVE_DATA_DIR:-${USAGE_DATA_DIR:-${CPAMP_DATA_DIR:-${target_home}/data}}}"
    if [ -z "${USAGE_DB_PATH:-}${USAGE_DATA_DIR:-}${CPAMP_DATA_DIR:-}${CPAMP_CONFIG:-}${CPA_MANAGER_CONFIG:-}" ]; then
      export USAGE_DATA_DIR="${CPAMP_NATIVE_DATA_DIR}"
    fi
    export CPAMP_NATIVE_RUN_DIR="${CPAMP_NATIVE_RUN_DIR:-${CPAMP_RUN_DIR:-${target_home}/run}}"
    export CPAMP_NATIVE_LOG_DIR="${CPAMP_NATIVE_LOG_DIR:-${CPAMP_LOG_DIR:-${target_home}/logs}}"
    export CPAMP_NATIVE_PID_FILE="${CPAMP_NATIVE_PID_FILE:-${CPAMP_PID_FILE:-${CPAMP_NATIVE_RUN_DIR}/${app_name}.pid}}"
    export CPAMP_NATIVE_LOG_FILE="${CPAMP_NATIVE_LOG_FILE:-${CPAMP_LOG_FILE:-${CPAMP_NATIVE_LOG_DIR}/${app_name}.log}}"
    cd "${target_home}"
    "${launcher}" slot-recover --mode=native "--home=${target_home}" --confirm-stopped
  )
}

command="${1:-status}"
if [ "$#" -gt 0 ]; then
  shift
fi

_cpamp_should_dispatch_user_mode() {
  local cmd="$1"
  shift
  local explicit_user_mode=0
  local target_home="${home_dir}"
  local arg prev_is_home=0
  for arg in "$@"; do
    if [ "${prev_is_home}" -eq 1 ]; then
      target_home="${arg}"
      prev_is_home=0
      continue
    fi
    case "${arg}" in
      --user-mode) explicit_user_mode=1 ;;
      --home) prev_is_home=1 ;;
      --home=*) target_home="${arg#--home=}" ;;
    esac
  done
  if [ "${explicit_user_mode}" -eq 1 ]; then
    return 0
  fi
  if [ "${cmd}" != "help" ] && [ "${cmd}" != "-h" ] && [ "${cmd}" != "--help" ] && [ "${cmd}" != "_check-bash-slot-state" ]; then
    if [ -e "${target_home}/.cpamp-user-mode.json" ] || [ -L "${target_home}/.cpamp-user-mode.json" ] || \
       [ -e "${target_home}/.cpamp-user-mode-instance" ] || [ -L "${target_home}/.cpamp-user-mode-instance" ]; then
      return 0
    fi
  fi
  return 1
}

if _cpamp_should_dispatch_user_mode "${command}" "$@"; then
  if [ "$(id -u)" -eq 0 ]; then
    echo "[cpamp-user-mode] ERROR: Refusing to run user-mode operation as root (uid 0 / sudo). Run as the owning non-root user account." >&2
    exit 1
  fi
  _user_mode_lib=""
  for _candidate in \
    "${script_dir}/bin/cpamp-user-mode.sh" \
    "${script_dir}/cpamp-user-mode.sh"; do
    if [ -f "${_candidate}" ] && [ ! -L "${_candidate}" ]; then
      _user_mode_lib="${_candidate}"
      break
    fi
  done
  if [ -z "${_user_mode_lib}" ]; then
    echo "Refusing user-mode operation: missing cpamp-user-mode.sh helper module." >&2
    exit 1
  fi
  # shellcheck source=/dev/null
  . "${_user_mode_lib}"
  cpamp_user_mode_main "${command}" "$@"
  exit $?
fi

case "${command}" in
  _check-bash-slot-state)
    _check_bash_slot_state "$@"
    ;;
  install)
    install_service "$@"
    ;;
  upgrade)
    upgrade_app "$@"
    ;;
  recover-slot)
    recover_slot "$@"
    ;;
  migrate-from-v1)
    migrate_from_v1 "$@"
    ;;
  start)
    start_app "$@"
    ;;
  stop)
    stop_app
    ;;
  restart)
    restart_app "$@"
    ;;
  status)
    status_app
    ;;
  access)
    access_app "$@"
    ;;
  logs)
    show_logs "$@"
    ;;
  help | -h | --help)
    usage
    ;;
  *)
    usage >&2
    exit 1
    ;;
esac

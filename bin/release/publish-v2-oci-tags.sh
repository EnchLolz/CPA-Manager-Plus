#!/usr/bin/env bash
set -euo pipefail

# Manage immutable exact-version tags, rerun reuse, digest-preserving recovery,
# absent-tag probing, and post-publication floating aliases (beta/beta-full for
# v2 Beta; latest/slim/2/2.x/full on cpamp repos only for v2 Stable) for v2
# Embedded OCI images across ghcr.io/cpamp-hq/cpamp, docker.io/seakee/cpamp,
# and transitional docker.io/seakee/cpa-manager-plus (never touching 1.x
# cpa-manager-plus :latest/:1/:1.x).

while [ "$#" -gt 0 ]; do
  case "$1" in
    --reconcile-beta-aliases)
      REGISTRY_OPERATION=aliases
      shift
      ;;
    --reconcile-stable-aliases)
      REGISTRY_OPERATION=stable-aliases
      shift
      ;;
    *)
      echo "STOP: unknown argument: $1" >&2
      exit 1
      ;;
  esac
done

: "${RELEASE_TAG:?RELEASE_TAG is required}"
: "${VERSION_TAG:?VERSION_TAG is required}"
: "${GITHUB_SHA:?GITHUB_SHA is required}"
: "${GITHUB_API_URL:?GITHUB_API_URL is required}"
: "${GITHUB_REPOSITORY:?GITHUB_REPOSITORY is required}"
: "${RUNNER_TEMP:?RUNNER_TEMP is required}"
: "${REGISTRY_OPERATION:?REGISTRY_OPERATION is required}"
: "${GHCR_TOKEN:?GHCR_TOKEN is required}"

if ! [[ "${VERSION_TAG}" =~ ^2\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-(beta|rc)\.(0|[1-9][0-9]*))?$ ]] ||
   [ "v${VERSION_TAG}" != "${RELEASE_TAG}" ]; then
  echo "STOP: invalid v2 version: ${VERSION_TAG}" >&2
  exit 1
fi

is_stable_version=false
if [[ "${VERSION_TAG}" =~ ^2\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]]; then
  is_stable_version=true
fi

api_get() {
  curl --fail --silent --show-error --location \
    --header "Accept: $1" \
    --header "Authorization: Bearer ${GHCR_TOKEN}" \
    --header "X-GitHub-Api-Version: 2022-11-28" \
    "${GITHUB_API_URL}/repos/${GITHUB_REPOSITORY}/$2"
}

if [ "${REGISTRY_OPERATION}" = aliases ]; then
  # Fail closed before any API read: Beta-only alias reconciliation refuses
  # RC/Stable version targets regardless of what the live index says.
  if ! [[ "${VERSION_TAG}" =~ ^2\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)-beta\.(0|[1-9][0-9]*)$ ]]; then
    echo "STOP: Beta-only OCI alias reconciliation refuses non-Beta version: ${VERSION_TAG}" >&2
    exit 1
  fi
  # Read the same protected ref the publisher and v2 updater use.
  active_beta="$(api_get application/vnd.github.raw+json 'contents/update-index-v2.json?ref=update-channel' |
    jq -er '.channels.beta.version | strings')"
  if ! [[ "${active_beta}" =~ ^v2\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)-beta\.(0|[1-9][0-9]*)$ ]]; then
    echo "STOP: update-index-v2.json channels.beta.version (${active_beta}) is not a canonical v2 Beta tag; Beta-only OCI alias reconciliation refuses non-Beta (RC/Stable) stage targets." >&2
    exit 1
  fi
  if [ "${active_beta}" != "${RELEASE_TAG}" ]; then
    echo "Active beta is ${active_beta}, not ${RELEASE_TAG}; leaving beta/beta-full aliases unchanged."
    exit 0
  fi
fi

if [ "${REGISTRY_OPERATION}" = stable-aliases ]; then
  # Fail closed before any API read: Stable-only alias reconciliation refuses
  # Beta/RC/non-canonical version targets regardless of what the live index says.
  if [ "${is_stable_version}" != true ]; then
    echo "STOP: Stable-only OCI alias reconciliation refuses non-Stable version: ${VERSION_TAG}" >&2
    exit 1
  fi
  # Read the same protected ref the publisher and v2 updater use.
  active_stable="$(api_get application/vnd.github.raw+json 'contents/update-index-v2.json?ref=update-channel' |
    jq -er '.channels.stable.version | strings')"
  if ! [[ "${active_stable}" =~ ^v2\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]]; then
    echo "STOP: update-index-v2.json channels.stable.version (${active_stable}) is not a canonical v2 Stable tag; Stable-only OCI alias reconciliation refuses non-Stable targets." >&2
    exit 1
  fi
  if [ "${active_stable}" != "${RELEASE_TAG}" ]; then
    echo "Active stable is ${active_stable}, not ${RELEASE_TAG}; leaving v2 stable aliases unchanged."
    exit 0
  fi
fi

candidate_dir="${RUNNER_TEMP}/v2-embedded-candidate"
pairing_file="${candidate_dir}/embedded-release-pairing.json"
case "${REGISTRY_OPERATION}" in
  publish|recover)
    if [ ! -s "${pairing_file}" ]; then
      echo "STOP: missing verified pairing file for ${REGISTRY_OPERATION}: ${pairing_file}" >&2
      exit 1
    fi
    ;;
  probe-absent) ;;
  reuse|aliases|stable-aliases)
    mkdir -p "${candidate_dir}"
    release_json="${RUNNER_TEMP}/v2-published-release.json"
    api_get application/vnd.github+json "releases/tags/${RELEASE_TAG}" > "${release_json}"
    expected_prerelease=true
    if [ "${is_stable_version}" = true ]; then
      expected_prerelease=false
    fi
    jq -e --arg tag "${RELEASE_TAG}" --argjson expected_prerelease "${expected_prerelease}" '
      .tag_name == $tag and .draft == false and .prerelease == $expected_prerelease and
      (.published_at | type == "string" and length > 0)
    ' "${release_json}" > /dev/null
    download_asset() {
      local name="$1" record asset_id digest actual
      record="$(jq -ce --arg name "${name}" '
        [.assets[] | select(.name == $name)] | select(length == 1) | .[0] |
        select(.state == "uploaded" and (.id | type == "number" and . > 0) and
               (.digest | strings | test("^sha256:[0-9a-f]{64}$")))
      ' "${release_json}")"
      asset_id="$(jq -r '.id' <<< "${record}")"
      digest="$(jq -r '.digest' <<< "${record}")"
      api_get application/octet-stream "releases/assets/${asset_id}" > "${candidate_dir}/${name}"
      actual="$(sha256sum "${candidate_dir}/${name}")"
      if [ "sha256:${actual%% *}" != "${digest}" ]; then
        echo "STOP: published asset digest mismatch for ${name}" >&2
        return 1
      fi
    }
    download_asset embedded-release-pairing.json
    if [ "${REGISTRY_OPERATION}" = reuse ]; then
      download_asset docker-compose.v2-embedded.yml
    fi
    ;;
  *)
    echo "STOP: unknown registry operation: ${REGISTRY_OPERATION}" >&2
    exit 1
    ;;
esac

slim_digest=""
full_digest=""
if [ "${REGISTRY_OPERATION}" != probe-absent ]; then
  jq -e --arg version "${VERSION_TAG}" --arg sha "${GITHUB_SHA}" '
    .schema_version == 2 and
    (.version == $version or .version == ("v" + $version)) and
    .source_commit == $sha and
    .platforms == ["linux/amd64", "linux/arm64"] and
    (.images | type == "object" and (keys | sort == ["full", "slim"])) and
    (.images as $imgs |
      ["slim", "full"] | all(
        . as $role |
        ($imgs[$role].manifest_digest | strings | test("^sha256:[0-9a-f]{64}$")) and
        ($imgs[$role].platforms | type == "object" and (keys | sort == ["linux/amd64", "linux/arm64"])) and
        ($imgs[$role].platforms["linux/amd64"].manifest_digest | strings | test("^sha256:[0-9a-f]{64}$")) and
        ($imgs[$role].platforms["linux/arm64"].manifest_digest | strings | test("^sha256:[0-9a-f]{64}$")) and
        ($imgs[$role].platforms["linux/amd64"].manifest_digest != $imgs[$role].platforms["linux/arm64"].manifest_digest)
      )
    ) and
    .images.slim.manifest_digest != .images.full.manifest_digest and
    .images.slim.platforms["linux/amd64"].manifest_digest != .images.full.platforms["linux/amd64"].manifest_digest and
    .images.slim.platforms["linux/arm64"].manifest_digest != .images.full.platforms["linux/arm64"].manifest_digest
  ' "${pairing_file}" > /dev/null
  slim_digest="$(jq -er '.images.slim.manifest_digest' "${pairing_file}")"
  full_digest="$(jq -er '.images.full.manifest_digest' "${pairing_file}")"
  if ! [[ "${slim_digest}" =~ ^sha256:[0-9a-f]{64}$ && "${full_digest}" =~ ^sha256:[0-9a-f]{64}$ ]] ||
     [ "${slim_digest}" = "${full_digest}" ]; then
    echo "STOP: invalid or non-distinct manifest digests in ${pairing_file}" >&2
    exit 1
  fi
fi

if ! command -v skopeo >/dev/null 2>&1; then
  sudo apt-get update
  sudo apt-get install -y --no-install-recommends skopeo
fi
skopeo --version

authfile="$(mktemp "${RUNNER_TEMP}/v2-skopeo-auth.XXXXXX")"
manifest="$(mktemp "${RUNNER_TEMP}/v2-manifest.XXXXXX")"
trap 'rm -f "${authfile}" "${manifest}"' EXIT
chmod 0600 "${authfile}"

python3 - "${authfile}" <<'PY'
import base64, json, os, sys


def auth(username, token):
    user, secret = os.environ.get(username), os.environ.get(token)
    if not user or not secret:
        raise SystemExit(f"STOP: {username} and {token} are both required for v2 Beta")
    return {"auth": base64.b64encode(f"{user}:{secret}".encode("utf-8")).decode("ascii")}


ghcr = auth("GHCR_USERNAME", "GHCR_TOKEN")
dockerhub = auth("DOCKERHUB_USERNAME", "DOCKERHUB_TOKEN")
with open(sys.argv[1], "w", encoding="utf-8") as handle:
    json.dump(
        {
            "auths": {
                "ghcr.io": ghcr,
                "docker.io": dockerhub,
                "index.docker.io": dockerhub,
                "registry-1.docker.io": dockerhub,
            }
        },
        handle,
    )
PY

# Return 3 only for an explicit registry MANIFEST_UNKNOWN response. Auth,
# network and other lookup errors must never be treated as a missing tag.
remote_digest() {
  local ref="$1" error lower_error sha
  if error="$(skopeo inspect \
    --retry-times 3 --authfile "${authfile}" --raw "docker://${ref}" 2>&1 > "${manifest}")"; then
    test -s "${manifest}" || return 1
    sha="$(sha256sum "${manifest}")" || return 1
    printf 'sha256:%s\n' "${sha%% *}"
  else
    lower_error="$(printf '%s' "${error}" | tr '[:upper:]' '[:lower:]')"
    if [[ "${lower_error}" == *'manifest unknown'* || "${lower_error}" == *'manifest_unknown'* ]] &&
       [[ "${lower_error}" != *'unauthorized'* && "${lower_error}" != *'denied'* ]]; then
      echo "Registry manifest not found: ${ref}" >&2
      return 3
    fi
    printf '%s\n' "${error}" >&2
    return 1
  fi
}

# Verify a local OCI layout directory (oci:<dir>) or OCI archive tarball
# (oci-archive:<file>) against the expected multi-arch manifest index digest
# before any remote push.
verify_local_oci_source() {
  local role="$1" path="$2" expected_digest="$3" ref error sha actual
  if [ -d "${path}" ]; then
    if [ ! -s "${path}/oci-layout" ] || [ ! -s "${path}/index.json" ]; then
      echo "STOP: local ${role} OCI layout directory is incomplete: ${path}" >&2
      return 1
    fi
    ref="oci:${path}"
  elif [ -f "${path}" ] && [ -s "${path}" ]; then
    ref="oci-archive:${path}"
  else
    echo "STOP: local ${role} OCI source is missing or empty: ${path}" >&2
    return 1
  fi
  if ! error="$(skopeo inspect --raw "${ref}" 2>&1 > "${manifest}")"; then
    echo "STOP: failed to inspect local ${role} OCI source ${ref}: ${error}" >&2
    return 1
  fi
  test -s "${manifest}" || {
    echo "STOP: empty manifest from local ${role} OCI source: ${ref}" >&2
    return 1
  }
  sha="$(sha256sum "${manifest}")" || return 1
  actual="sha256:${sha%% *}"
  if [ "${actual}" != "${expected_digest}" ]; then
    echo "STOP: local ${role} OCI source ${ref} has digest ${actual}, expected ${expected_digest}" >&2
    return 1
  fi
  printf '%s\n' "${ref}"
}

repos=(ghcr.io/cpamp-hq/cpamp docker.io/seakee/cpamp docker.io/seakee/cpa-manager-plus)
if [ "${REGISTRY_OPERATION}" = probe-absent ]; then
  for repo in "${repos[@]}"; do
    for exact_tag in "${VERSION_TAG}" "${VERSION_TAG}-full"; do
      dest="${repo}:${exact_tag}"
      rc=0
      actual="$(remote_digest "${dest}")" || rc=$?
      if [ "${rc}" -eq 3 ]; then
        echo "Confirmed absent: ${dest}"
      elif [ "${rc}" -eq 0 ]; then
        echo "STOP: immutable exact tag ${dest} already exists (${actual}) without verified failed-run pairing evidence; refusing non-reproducible rebuild" >&2
        exit 1
      else
        echo "STOP: unable to prove immutable tag state for ${dest} (exit ${rc})" >&2
        exit 1
      fi
    done
  done
  echo "Confirmed all six exact-version v2 Beta tags are absent."
  exit 0
fi

if [ "${REGISTRY_OPERATION}" = aliases ]; then
  # Verify every exact target tag exists with the exact published digest before
  # mutating any floating :beta / :beta-full alias.
  for repo in "${repos[@]}"; do
    for exact_spec in "slim:${VERSION_TAG}:${slim_digest}" "full:${VERSION_TAG}-full:${full_digest}"; do
      role="${exact_spec%%:*}"
      rest="${exact_spec#*:}"
      exact_tag="${rest%%:*}"
      expected_digest="${rest#*:}"
      exact_ref="${repo}:${exact_tag}"
      rc=0
      actual="$(remote_digest "${exact_ref}")" || rc=$?
      if [ "${rc}" -ne 0 ] || [ "${actual}" != "${expected_digest}" ]; then
        echo "STOP: exact ${role} tag ${exact_ref} failed preflight before alias reconciliation (exit ${rc}, actual=${actual:-missing}, expected=${expected_digest})" >&2
        exit 1
      fi
    done
  done
elif [ "${REGISTRY_OPERATION}" = stable-aliases ]; then
  # Stable aliases target only the canonical v2 repositories (never 1.x cpa-manager-plus).
  # Verify exact published slim/full tags on both canonical registries before writing any alias.
  stable_alias_repos=(ghcr.io/cpamp-hq/cpamp docker.io/seakee/cpamp)
  for repo in "${stable_alias_repos[@]}"; do
    for exact_spec in "slim:${VERSION_TAG}:${slim_digest}" "full:${VERSION_TAG}-full:${full_digest}"; do
      role="${exact_spec%%:*}"
      rest="${exact_spec#*:}"
      exact_tag="${rest%%:*}"
      expected_digest="${rest#*:}"
      exact_ref="${repo}:${exact_tag}"
      rc=0
      actual="$(remote_digest "${exact_ref}")" || rc=$?
      if [ "${rc}" -ne 0 ] || [ "${actual}" != "${expected_digest}" ]; then
        echo "STOP: exact ${role} tag ${exact_ref} failed preflight before stable alias reconciliation (exit ${rc}, actual=${actual:-missing}, expected=${expected_digest})" >&2
        exit 1
      fi
    done
  done
fi

slim_tag="${VERSION_TAG}"
full_tag="${VERSION_TAG}-full"
slim_source="oci-archive:${candidate_dir}/slim.oci.tar"
full_source="oci-archive:${candidate_dir}/full.oci.tar"
if [ "${REGISTRY_OPERATION}" = aliases ]; then
  slim_tag=beta
  full_tag=beta-full
  slim_source="docker://ghcr.io/cpamp-hq/cpamp@${slim_digest}"
  full_source="docker://ghcr.io/cpamp-hq/cpamp@${full_digest}"
elif [ "${REGISTRY_OPERATION}" = stable-aliases ]; then
  slim_source="docker://ghcr.io/cpamp-hq/cpamp@${slim_digest}"
  full_source="docker://ghcr.io/cpamp-hq/cpamp@${full_digest}"
elif [ "${REGISTRY_OPERATION}" = publish ]; then
  test -s "${slim_source#oci-archive:}"
  test -s "${full_source#oci-archive:}"
fi

targets=() digests=() sources=() roles=() target_repos=() writes=()
if [ "${REGISTRY_OPERATION}" = stable-aliases ]; then
  major_minor="${VERSION_TAG%.*}"
  for repo in "${stable_alias_repos[@]}"; do
    for alias_tag in latest slim 2 "${major_minor}"; do
      targets+=("${repo}:${alias_tag}")
      digests+=("${slim_digest}")
      sources+=("${slim_source}")
      roles+=(slim)
      target_repos+=("${repo}")
    done
    targets+=("${repo}:full")
    digests+=("${full_digest}")
    sources+=("${full_source}")
    roles+=(full)
    target_repos+=("${repo}")
  done
else
  for repo in "${repos[@]}"; do
    targets+=("${repo}:${slim_tag}" "${repo}:${full_tag}")
    digests+=("${slim_digest}" "${full_digest}")
    sources+=("${slim_source}" "${full_source}")
    roles+=(slim full)
    target_repos+=("${repo}" "${repo}")
  done
fi

found_count=0
slim_verified_source=""
full_verified_source=""
slim_local_source=""
full_local_source=""
used_local_oci="false"

if [ "${REGISTRY_OPERATION}" = recover ]; then
  if [ -n "${SLIM_OCI_LAYOUT:-}" ]; then
    slim_local_source="$(verify_local_oci_source slim "${SLIM_OCI_LAYOUT}" "${slim_digest}")"
  fi
  if [ -n "${FULL_OCI_LAYOUT:-}" ]; then
    full_local_source="$(verify_local_oci_source full "${FULL_OCI_LAYOUT}" "${full_digest}")"
  fi
fi
# Preflight every immutable destination before issuing even one copy.
for i in "${!targets[@]}"; do
  dest="${targets[i]}"
  dest_repo="${dest%:*}"
  dest_tag="${dest##*:}"
  if [ "${REGISTRY_OPERATION}" = stable-aliases ]; then
    if [ "${dest_repo}" = "docker.io/seakee/cpa-manager-plus" ]; then
      echo "STOP: forbidden v2 Stable alias repository: ${dest}" >&2
      exit 1
    fi
    case "${dest_tag}" in
      1|1.*|preview|beta|beta-full)
        echo "STOP: forbidden v2 Stable alias destination: ${dest}" >&2
        exit 1
        ;;
    esac
    writes+=("${i}")
    continue
  fi
  case "${dest_tag}" in
    latest|1|1.*|preview)
      echo "STOP: forbidden v2 Beta destination: ${dest}" >&2
      exit 1
      ;;
  esac
  if [ "${REGISTRY_OPERATION}" = aliases ]; then
    writes+=("${i}")
    continue
  fi
  rc=0
  actual="$(remote_digest "${dest}")" || rc=$?
  if [ "${rc}" -eq 0 ]; then
    if [ "${actual}" != "${digests[i]}" ]; then
      echo "STOP: immutable tag ${dest} has ${actual}, expected ${digests[i]}" >&2
      exit 1
    fi
    found_count=$((found_count + 1))
    if [ "${roles[i]}" = slim ] && [ -z "${slim_verified_source}" ]; then
      slim_verified_source="docker://${target_repos[i]}@${slim_digest}"
    elif [ "${roles[i]}" = full ] && [ -z "${full_verified_source}" ]; then
      full_verified_source="docker://${target_repos[i]}@${full_digest}"
    fi
    echo "Immutable tag ${dest} already matches ${actual}; not writing it."
  elif [ "${rc}" -eq 3 ] && { [ "${REGISTRY_OPERATION}" = publish ] || [ "${REGISTRY_OPERATION}" = recover ]; }; then
    writes+=("${i}")
  else
    echo "STOP: unable to prove immutable tag state for ${dest} (exit ${rc})" >&2
    exit 1
  fi
done

if [ "${REGISTRY_OPERATION}" = reuse ]; then
  echo "Verified all six published exact-version tags; reusing release assets without writes."
  exit 0
fi

if [ "${REGISTRY_OPERATION}" = recover ]; then
  if [ "${#writes[@]}" -eq 0 ]; then
    if [ -n "${OCI_RECOVERY_STATUS_FILE:-}" ]; then
      printf 'reused\n' > "${OCI_RECOVERY_STATUS_FILE}"
    fi
    echo "Verified all six published exact-version tags against failed-run pairing; reusing without rebuild or writes."
    exit 0
  fi
  if [ "${found_count}" -eq 0 ]; then
    if [ -n "${slim_local_source}" ] && [ -n "${full_local_source}" ]; then
      used_local_oci="true"
      for i in ${writes[@]+"${writes[@]}"}; do
        if [ "${roles[i]}" = slim ]; then
          sources[i]="${slim_local_source}"
        else
          sources[i]="${full_local_source}"
        fi
      done
    elif [ -n "${slim_local_source}" ] || [ -n "${full_local_source}" ]; then
      echo "STOP: all six exact-version tags are absent and only one local OCI layout/archive was provided; both verified slim and full OCI archives are required to publish without rebuild" >&2
      exit 1
    elif [ "${ALLOW_REBUILD_WHEN_ALL_ABSENT:-false}" = "true" ]; then
      if [ -n "${OCI_RECOVERY_STATUS_FILE:-}" ]; then
        printf 'all_absent\n' > "${OCI_RECOVERY_STATUS_FILE}"
      fi
      echo "All six exact-version tags are absent; caller may run a single fresh OCI build from immutable commit."
      exit 0
    else
      echo "STOP: all six exact-version tags are absent for failed-run pairing and neither verified OCI archives nor fresh rebuild permission is available" >&2
      exit 1
    fi
  else
    for i in ${writes[@]+"${writes[@]}"}; do
      if [ "${roles[i]}" = slim ]; then
        if [ -n "${slim_verified_source}" ]; then
          sources[i]="${slim_verified_source}"
        elif [ -n "${slim_local_source}" ]; then
          sources[i]="${slim_local_source}"
          used_local_oci="true"
        else
          echo "STOP: partial OCI publication lacks a verified registry source and verified SLIM_OCI_LAYOUT archive for missing slim tag ${targets[i]}; minimum v2 Beta recovery contract requires embedded-oci-slim-${RELEASE_TAG}-attempt-<N> (or checkpoint OCI archive) matching ${slim_digest} for single-role partial recovery; refusing rebuild over already-published exact tags" >&2
          exit 1
        fi
      else
        if [ -n "${full_verified_source}" ]; then
          sources[i]="${full_verified_source}"
        elif [ -n "${full_local_source}" ]; then
          sources[i]="${full_local_source}"
          used_local_oci="true"
        else
          echo "STOP: partial OCI publication lacks a verified registry source and verified FULL_OCI_LAYOUT archive for missing full tag ${targets[i]}; minimum v2 Beta recovery contract requires embedded-oci-full-${RELEASE_TAG}-attempt-<N> (or checkpoint OCI archive) matching ${full_digest} for single-role partial recovery; refusing rebuild over already-published exact tags" >&2
          exit 1
        fi
      fi
    done
  fi
fi

legacy_latest_ref=docker.io/seakee/cpa-manager-plus:latest
pre_latest_digest="$(remote_digest "${legacy_latest_ref}")"
for i in ${writes[@]+"${writes[@]}"}; do
  echo "Copying verified digest ${digests[i]} to ${targets[i]}"
  skopeo copy --all --retry-times 3 --authfile "${authfile}" \
    --preserve-digests "${sources[i]}" "docker://${targets[i]}"
done
for i in "${!targets[@]}"; do
  actual="$(remote_digest "${targets[i]}")"
  if [ "${actual}" != "${digests[i]}" ]; then
    echo "STOP: ${targets[i]} has ${actual}, expected ${digests[i]}" >&2
    exit 1
  fi
done

post_latest_digest="$(remote_digest "${legacy_latest_ref}")"
if [ "${post_latest_digest}" != "${pre_latest_digest}" ]; then
  echo "STOP: ${legacy_latest_ref} changed (${pre_latest_digest} -> ${post_latest_digest})" >&2
  exit 1
fi
if [ "${REGISTRY_OPERATION}" = recover ] && [ -n "${OCI_RECOVERY_STATUS_FILE:-}" ]; then
  if [ "${used_local_oci}" = "true" ]; then
    printf 'recovered_from_oci_archive\n' > "${OCI_RECOVERY_STATUS_FILE}"
  else
    printf 'recovered_by_digest\n' > "${OCI_RECOVERY_STATUS_FILE}"
  fi
fi
echo "Verified all ${#targets[@]} v2 targets (${REGISTRY_OPERATION}); ${legacy_latest_ref} stayed at ${post_latest_digest}."

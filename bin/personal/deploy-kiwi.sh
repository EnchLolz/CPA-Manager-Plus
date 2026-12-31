#!/usr/bin/env bash
# Build the pushed personal branch on Kiwi and deploy it now, for changes that
# should not wait for the next upstream release:
#   bin/personal/deploy-kiwi.sh
#
# The switch itself is the installed updater's own deploy(): it copies the live
# data volume, keeps the environment and bindings, checks health, and restores
# the previous container if the new one fails.
set -euo pipefail

host="${KIWI_HOST:-kiwi}"
cd "$(dirname "${BASH_SOURCE[0]}")/../.."

git fetch --quiet origin personal
sha="$(git rev-parse HEAD)"
if [[ "$sha" != "$(git rev-parse origin/personal)" ]]; then
  echo "HEAD is not origin/personal. Push first, so Kiwi runs what the branch says." >&2
  exit 1
fi
version="ench-$(git describe --tags --abbrev=0 --match 'v*' "$sha")"
image="cpa-manager-plus:auto-${sha:0:12}"

echo ">> building ${image} (${version}) on ${host}"
git archive "$sha" | ssh "$host" docker build --quiet -f Dockerfile.manager-server \
  --build-arg "VERSION=${version}" --build-arg "SOURCE_COMMIT=${sha}" \
  --label "org.opencontainers.image.revision=${sha}" \
  --label "org.opencontainers.image.version=${version}" \
  -t "$image" -

echo ">> deploying"
ssh "$host" python3 -I - "$image" "$sha" <<'PYTHON'
import fcntl
import importlib.util
import os
from pathlib import Path
import sys

image, sha = sys.argv[1:]
state = Path.home() / '.local/state/cpamp-auto-update'
os.environ.setdefault('CPAMP_REPO', str(state / 'repo'))
spec = importlib.util.spec_from_file_location('cpamp_updater', state / 'auto-update.py')
updater = importlib.util.module_from_spec(spec)
spec.loader.exec_module(updater)

with (state / 'lock').open('w') as lock:
    try:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
    except BlockingIOError:
        sys.exit('The updater is running. Try again when it has finished.')
    updater.recover()
    # The updater and Evolve read the deployed source from this clone.
    updater.run('git', '-C', str(state / 'repo'), 'fetch', '--quiet', 'origin', 'personal')
    smoke = updater.NAME + '-smoke'
    updater.docker('rm', '-f', smoke, check=False)
    try:
        updater.docker('run', '-d', '--name', smoke, '--network', 'none', image)
        updater.healthy(smoke, stable=2)
    finally:
        updater.docker('rm', '-f', smoke, check=False)
    updater.deploy(image, sha)
PYTHON

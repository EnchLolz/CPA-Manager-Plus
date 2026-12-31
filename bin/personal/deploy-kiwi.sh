#!/usr/bin/env bash
# Build the pushed personal branch on Kiwi and deploy it now, for changes that
# should not wait for the next upstream release:
#   bin/personal/deploy-kiwi.sh
#
# The switch itself is the updater's own deploy(), as of this commit: it copies the
# live data volume, keeps the environment and bindings, checks health, and restores
# the previous container if the new one fails. The updater is installed afterwards.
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
git archive "$sha" | ssh "$host" docker build --quiet -f bin/personal/Dockerfile \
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
import subprocess
import sys
import tempfile

image, sha = sys.argv[1:]
state = Path(os.environ.setdefault('CPAMP_UPDATE_STATE', str(Path.home() / '.local/state/cpamp-auto-update')))
repo = os.environ.setdefault('CPAMP_REPO', str(state / 'repo'))
tools = ('agent_resolver.py', 'agent-instructions.md', 'Dockerfile.agent', 'auto-update.py')

with (state / 'lock').open('w') as lock, tempfile.TemporaryDirectory() as directory:
    try:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
    except BlockingIOError:
        sys.exit('The updater is running. Try again when it has finished.')
    # The updater and Evolve read the deployed source from this clone.
    subprocess.run(['git', '-C', repo, 'fetch', '--quiet', 'origin', 'personal'], check=True)
    for name in tools:
        content = subprocess.check_output(['git', '-C', repo, 'show', f'{sha}:bin/personal/{name}'])
        (Path(directory) / name).write_bytes(content)
    spec = importlib.util.spec_from_file_location('cpamp_updater', Path(directory) / 'auto-update.py')
    updater = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(updater)
    updater.recover()
    updater.smoke_test(image)
    updater.deploy(image, sha)
    for name in tools:
        temp = state / (name + '.new')
        temp.write_bytes((Path(directory) / name).read_bytes())
        temp.chmod(0o600)
        temp.replace(state / name)
PYTHON

#!/usr/bin/env python3
"""Collect original dependency notices and exact installed-package records, offline.

Run after go mod download / npm ci, inside the corresponding build stage.
No network requests, timestamps, host paths, or inferred license texts are emitted.
"""
import argparse
import hashlib
import json
import os
import re
import subprocess
from pathlib import Path
from urllib.parse import urlsplit

SCHEMA = 1
NOTICE_NAME = re.compile(r"^(licen[cs]e|copying|notice|copyright|patents)([._-].*)?$", re.I)
# Alpine's installed APK database promises an SPDX license expression per
# package, not an upstream license text. The recorded evidence distinguishes
# metadata-only packages from packages that also ship packaged originals.
ALPINE_METADATA_ONLY = "installed-apk-database-metadata-only"
ALPINE_PACKAGED = "installed-apk-database-and-packaged-notices"
ALPINE_COVERAGE_POLICY = "apk-license-metadata-and-available-packaged-notices"
# A bundled notice file is either a verbatim upstream license (immutable URL
# and 40-hex revision pin) or a repository-authored trademark notice that is
# explicitly marked as such and never attributed to an upstream URL.
TRADEMARK_ORIGIN = "repository-trademark-notice"
TRADEMARK_SOURCE = "repository"
SOURCE_COMMIT = re.compile(r"^[0-9a-f]{40}$")


def require(condition, message):
    if not condition:
        raise ValueError(message)


def sha256(data):
    return "sha256:" + hashlib.sha256(data).hexdigest()


def write_json(path, value):
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(json.dumps(value, indent=2, sort_keys=True, ensure_ascii=False) + "\n", encoding="utf-8")


def read_json(path):
    return json.loads(path.read_text(encoding="utf-8"))


def command(*args, cwd=None):
    return subprocess.run(args, cwd=cwd, check=True, capture_output=True, text=True).stdout


def json_stream(text):
    decoder = json.JSONDecoder()
    while text.strip():
        value, end = decoder.raw_decode(text.lstrip())
        yield value
        text = text.lstrip()[end:]


def notice_files(directory, bound):
    # Include nested originals (e.g. modernc SQLite and bundled npm sublibraries).
    # Directory links are rejected rather than pruned: inside a dependency or
    # notice tree a link is either redundant or an attempt to widen the scanned
    # boundary, and silently skipping it would drop originals from the inventory.
    directory = Path(directory).resolve()
    bound = Path(bound).resolve()
    require(directory.is_relative_to(bound), "notice directory escapes its root: " + directory.as_posix())
    for current, dirs, files in os.walk(directory):
        for name in sorted(dirs):
            candidate = Path(current) / name
            require(not candidate.is_symlink(),
                    "symlinked notice directory rejected: " + candidate.relative_to(directory).as_posix())
        dirs[:] = sorted(d for d in dirs if d not in (".git", "node_modules"))
        for name in sorted(files):
            file = Path(current) / name
            if file.is_symlink():
                # os.walk classifies a dangling link as a file, so a missing
                # target must be rejected here rather than silently skipped
                # like an ordinary non-notice file.
                require(file.exists(),
                        "broken symlink rejected in notice tree: " + file.relative_to(directory).as_posix())
            if NOTICE_NAME.fullmatch(name):
                require(file.resolve().is_relative_to(directory), "notice symlink escapes source: " + name)
                if file.is_file() and file.stat().st_size:
                    yield file


def copy_notices(source, output, prefix, root=None):
    records = []
    # notice_files() yields canonical paths, so the prefix must be canonical too
    # (macOS /var -> /private/var, Homebrew- or symlink-relocated module caches).
    source = source.resolve()
    bound = source if root is None else Path(root).resolve()
    # A symlinked top-level directory must not adopt its external target as the
    # allowed boundary; callers that know the owning tree pass it as `root`.
    if root is not None:
        require(source.is_relative_to(bound), "notice directory escapes its root: " + prefix)
    for file in notice_files(source, bound):
        relative = Path(prefix) / file.relative_to(source)
        data = file.read_bytes()
        target = output / relative
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_bytes(data)
        records.append({"path": relative.as_posix(), "sha256": sha256(data)})
    return sorted(records, key=lambda item: item["path"])


def dependency_id(name, version):
    # A digest suffix avoids collisions between scoped/path-like package names.
    key = name + "@" + version
    return re.sub(r"[^A-Za-z0-9._-]", "_", key) + "-" + hashlib.sha256(key.encode()).hexdigest()[:12]


def finish(output, component, ecosystem, dependencies, inputs, extra=None):
    require(not output.joinpath("inventory.json").exists(), "output inventory already exists")
    identities = [(item["name"], item["version"]) for item in dependencies]
    require(len(set(identities)) == len(identities), "duplicate dependency identity")
    value = {"schemaVersion": SCHEMA, "component": component, "ecosystem": ecosystem,
             "inputs": inputs, "dependencies": sorted(dependencies, key=lambda item: (item["name"], item["version"]))}
    value.update(extra or {})
    write_json(output / "inventory.json", value)
    return value


def collect_go(module, output, component):
    module = module.resolve()
    require((module / "go.mod").is_file(), "missing go.mod")
    dependencies = []
    metadata = json.loads(command("go", "mod", "edit", "-json", cwd=module))
    required = [item["Path"] for item in metadata.get("Require") or []]
    modules = json_stream(command("go", "list", "-m", "-json", *required, cwd=module)) if required else []
    for item in modules:
        require(not item.get("Replace"), "Go module replacements require explicit provenance support")
        require(item.get("Dir") and item.get("Sum"), "module not downloaded/verified: " + item["Path"])
        source = Path(item["Dir"])
        files = copy_notices(source, output, dependency_id(item["Path"], item["Version"]))
        require(files, "missing original Go license/NOTICE: " + item["Path"])
        dependencies.append({"name": item["Path"], "version": item["Version"],
                             "integrity": item["Sum"], "notices": files})
    goroot = Path(command("go", "env", "GOROOT", cwd=module).strip()).resolve()
    toolchain = command("go", "env", "GOVERSION", cwd=module).strip()
    files = []
    for name in ("LICENSE", "PATENTS"):
        source = goroot / name
        # Homebrew relocates the original LICENSE to the toolchain package root.
        if not source.is_file():
            source = goroot.parent / name
        if not source.is_file():
            continue
        require(source.resolve().is_relative_to(goroot.parent),
                "Go toolchain original escapes GOROOT: " + name)
        data = source.read_bytes()
        target = output / "go-toolchain" / name
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_bytes(data)
        files.append({"path": "go-toolchain/" + name, "sha256": sha256(data)})
    require(any(item["path"].endswith("/LICENSE") for item in files), "missing Go standard-library license")
    for subtree in ("src/vendor", "src/crypto/internal/boring"):
        source = goroot / subtree
        # Inspect the entry kind before is_dir(): a dangling or external link
        # here would otherwise be skipped and the toolchain originals would
        # disappear from the inventory without any diagnostic.
        if source.is_symlink():
            target = source.resolve()
            require(target.is_relative_to(goroot),
                    "notice directory escapes its root: go-toolchain/" + subtree)
            require(target.is_dir(), "broken Go toolchain subtree symlink: " + subtree)
        elif not source.is_dir():
            continue
        files.extend(copy_notices(source, output, "go-toolchain/" + subtree, root=goroot))
    dependencies.append({"name": "Go standard library and bundled sources", "version": toolchain,
                         "notices": sorted(files, key=lambda item: item["path"])})
    inputs = {name: sha256((module / name).read_bytes()) for name in ("go.mod", "go.sum")
              if (module / name).is_file()}
    return finish(output, component, "go", dependencies, inputs)


def resolve_npm(root, parent, name):
    require(re.fullmatch(r"(?:@[a-zA-Z0-9._-]+/)?[a-zA-Z0-9._-]+", name), "unsafe npm package name")
    current = parent
    while current.is_relative_to(root):
        candidate = current / "node_modules" / name
        if (candidate / "package.json").is_file():
            require(candidate.resolve().is_relative_to(root), "npm package escapes build root")
            return candidate
        if current == root:
            break
        current = current.parent
    return None


def supplemental_notice(name, version, integrity, output):
    directory = Path(__file__).with_name("third-party-license-sources")
    manifest = read_json(directory / "manifest.json")
    matches = [item for item in manifest["packages"] if (item["name"], item["version"], item["integrity"])
               == (name, version, integrity)]
    require(len(matches) == 1, "missing pinned original npm license/NOTICE: " + name)
    item = matches[0]
    validate_upstream_source_binding(item.get("source"), item.get("sourceCommit"), name)
    source = directory / item["path"]
    require(source.resolve().is_relative_to(directory.resolve()), "supplemental license escapes source root")
    data = source.read_bytes()
    require(data and sha256(data) == item["sha256"], "supplemental original license hash mismatch: " + name)
    relative = dependency_id(name, version) + "/LICENSE"
    target = output / relative
    target.parent.mkdir(parents=True, exist_ok=True)
    target.write_bytes(data)
    result = {key: item[key] for key in ("sha256", "source", "sourceCommit", "registry",
              "packageSourceCommit", "reason") if key in item}
    result["path"] = relative
    return [result]


GITHUB_REPO_URL = re.compile(r"^https://github\.com/([A-Za-z0-9._-]+)/([A-Za-z0-9._-]+)$")
GITHUB_RAW_PATH = re.compile(r"^/([A-Za-z0-9._-]+)/([A-Za-z0-9._-]+)/([0-9a-f]{40})/(.+)$")
GITHUB_BLOB_PATH = re.compile(
    r"^/([A-Za-z0-9._-]+)/([A-Za-z0-9._-]+)/(?:blob|raw)/([0-9a-f]{40})/(.+)$"
)


def validate_upstream_source_binding(source, source_commit, name, repository=None, parent_commit=None):
    """Require an immutable commit-pinned upstream URL bound to sourceCommit and repository."""
    require(isinstance(source, str) and source and source.startswith("https://"),
            "bundled license notice requires an upstream https:// source: " + name)
    require(
        not any(ord(ch) <= 0x20 or ord(ch) == 0x7f or ch.isspace() for ch in source)
        and not any(ch in source for ch in "%?#\\"),
        "bundled license source URL path is unsafe: " + name,
    )
    require(isinstance(source_commit, str) and SOURCE_COMMIT.fullmatch(source_commit),
            "bundled license notice requires a 40-hex sourceCommit: " + name)
    if parent_commit is not None:
        require(isinstance(parent_commit, str) and SOURCE_COMMIT.fullmatch(parent_commit),
                "bundled license source requires a 40-hex parent sourceCommit: " + name)
        require(source_commit == parent_commit,
                "bundled license notice sourceCommit differs from parent sourceCommit: " + name)
    try:
        parsed = urlsplit(source)
        port = parsed.port
    except ValueError as exc:
        raise ValueError("bundled license source URL is unsafe: " + name) from exc
    require(
        parsed.scheme == "https"
        and parsed.username is None
        and parsed.password is None
        and port is None
        and parsed.query == ""
        and parsed.fragment == ""
        and parsed.hostname is not None
        and parsed.netloc == parsed.hostname,
        "bundled license source URL must be a canonical https:// raw.githubusercontent.com commit URL: "
        + name,
    )
    if parsed.hostname == "raw.githubusercontent.com":
        match = GITHUB_RAW_PATH.fullmatch(parsed.path)
    elif parsed.hostname == "github.com":
        match = GITHUB_BLOB_PATH.fullmatch(parsed.path)
    else:
        raise ValueError(
            "bundled license source URL must be a canonical GitHub commit-pinned source URL: " + name
        )
    require(match is not None,
            "bundled license source URL must pin an immutable 40-hex commit: " + name)
    owner, repo, url_commit, rel_path = match.groups()
    require(owner not in (".", "..") and repo not in (".", ".."),
            "bundled license source URL repository is unsafe: " + name)
    rel_parts = rel_path.split("/")
    require(rel_parts and all(part not in ("", ".", "..") for part in rel_parts),
            "bundled license source URL path is unsafe: " + name)
    require(url_commit == source_commit,
            "bundled license source URL commit differs from sourceCommit: " + name)
    if repository is not None:
        repo_match = GITHUB_REPO_URL.fullmatch(repository) if isinstance(repository, str) else None
        require(repo_match is not None,
                "bundled license source requires a valid https://github.com/<owner>/<repo> repository: " + name)
        repo_owner, repo_name = repo_match.groups()
        require(repo_owner not in (".", "..") and repo_name not in (".", ".."),
                "bundled license source requires a valid https://github.com/<owner>/<repo> repository: " + name)
        require(f"{owner}/{repo}".lower() == f"{repo_owner}/{repo_name}".lower(),
                "bundled license source URL repository differs from parent repository: " + name)


def bundled_notice_provenance(file_entry, name, repository=None, parent_commit=None):
    """Validate one bundled notice's provenance and return the emitted fields.

    Upstream license texts must point at an immutable commit-pinned https://
    source URL matching its 40-hex commit and parent repository/commit.
    Repository-authored trademark notices must say so explicitly and may not
    borrow an upstream URL or commit.
    """
    kind = file_entry.get("kind")
    require(kind in ("license", "trademark"),
            "bundled notice missing valid kind: " + name)
    source = file_entry.get("source")
    source_commit = file_entry.get("sourceCommit")
    origin = file_entry.get("origin")
    if kind == "license":
        validate_upstream_source_binding(
            source, source_commit, name, repository=repository, parent_commit=parent_commit
        )
        require(origin is None,
                "bundled license notice must not claim a repository origin: " + name)
        return {"kind": kind, "source": source, "sourceCommit": source_commit}
    require(source == TRADEMARK_SOURCE and origin == TRADEMARK_ORIGIN,
            "bundled trademark notice requires source=repository and origin=repository-trademark-notice: "
            + name)
    require(source_commit is None,
            "bundled trademark notice must not claim an upstream sourceCommit: " + name)
    return {"kind": kind, "source": source, "origin": origin}


def bundled_source_notices(component, output):
    directory = Path(__file__).with_name("third-party-license-sources")
    manifest = read_json(directory / "manifest.json")
    items = [item for item in manifest.get("bundledSources") or [] if item.get("component") == component]
    entries = []
    for item in items:
        for key in ("name", "version", "licenseExpression", "repository", "sourceCommit"):
            require(isinstance(item.get(key), str) and item[key].strip(),
                    "bundled license source missing " + key)
        files = item.get("files")
        require(isinstance(files, list) and files, "bundled license source has no files: " + item["name"])
        prefix = dependency_id(item["name"], item["version"])
        notices = []
        seen_filenames = set()
        for file_entry in files:
            filename = file_entry.get("filename")
            require(isinstance(filename, str) and filename and filename not in (".", "..")
                    and "/" not in filename and "\\" not in filename,
                    "unsafe bundled notice filename: " + str(filename))
            require(filename not in seen_filenames,
                    "duplicate bundled notice filename: " + item["name"] + "/" + filename)
            seen_filenames.add(filename)
            for key in ("path", "sha256"):
                require(isinstance(file_entry.get(key), str) and file_entry[key],
                        "bundled notice missing " + key + ": " + item["name"])
            provenance = bundled_notice_provenance(
                file_entry,
                item["name"],
                repository=item.get("repository"),
                parent_commit=item.get("sourceCommit"),
            )
            source = directory / file_entry["path"]
            require(source.resolve().is_relative_to(directory.resolve()),
                    "bundled notice escapes source root")
            data = source.read_bytes()
            require(data and sha256(data) == file_entry["sha256"],
                    "bundled original notice hash mismatch: " + item["name"])
            relative = prefix + "/" + filename
            if output is not None:
                target = output / relative
                target.parent.mkdir(parents=True, exist_ok=True)
                target.write_bytes(data)
            notice = {"path": relative, "sha256": file_entry["sha256"], **provenance}
            notices.append(notice)
        entries.append({
            "name": item["name"], "version": item["version"],
            "licenseExpression": item["licenseExpression"],
            "sourceKind": "bundled-source",
            "repository": item.get("repository", ""),
            "sourceCommit": item.get("sourceCommit", ""),
            "repoPaths": list(item.get("repoPaths") or []),
            "reason": item.get("reason", ""),
            "notices": sorted(notices, key=lambda notice: notice["path"]),
        })
    return entries

def collect_web(root, output):
    root = root.resolve()
    manifest = root / "apps/web/package.json"
    lock = read_json(root / "package-lock.json")
    require(lock.get("lockfileVersion") in (2, 3), "unsupported npm lockfile schema")
    require(lock["packages"]["apps/web"]["dependencies"] == read_json(manifest)["dependencies"],
            "Web dependencies differ from lockfile")
    queue = [(root / "apps/web", name, False) for name in read_json(manifest)["dependencies"]]
    seen, dependencies = set(), {}
    while queue:
        parent, name, optional = queue.pop(0)
        source = resolve_npm(root, parent, name)
        if source is None and optional:
            continue
        require(source is not None, "missing installed Web dependency: " + name)
        if source in seen:
            continue
        seen.add(source)
        metadata = read_json(source / "package.json")
        pinned = lock["packages"].get(source.relative_to(root).as_posix())
        require(pinned and metadata.get("version") == pinned.get("version"),
                "installed npm package differs from locked version: " + name)
        require(metadata.get("name") == name, "npm package identity mismatch: " + name)
        identity = (name, metadata["version"])
        files = copy_notices(source, output, dependency_id(*identity), root=root)
        if not files:
            files = supplemental_notice(name, metadata["version"], pinned.get("integrity", ""), output)
        entry = {"name": name, "version": metadata["version"], "integrity": pinned.get("integrity", ""),
                 "integrityStatus": "present in lockfile" if pinned.get("integrity") else "integrity absent in lockfile",
                 "licenseExpression": metadata.get("license", pinned.get("license", "")), "notices": files}
        require(identity not in dependencies or dependencies[identity] == entry,
                "different installed bytes for one npm identity: " + name)
        dependencies[identity] = entry
        optionals = metadata.get("optionalDependencies", {})
        peers = metadata.get("peerDependenciesMeta", {})
        children = dict(metadata.get("dependencies", {}), **metadata.get("peerDependencies", {}))
        children.update(optionals)
        for child in sorted(children):
            queue.append((source, child, child in optionals or peers.get(child, {}).get("optional", False)))
    sources_directory = Path(__file__).with_name("third-party-license-sources")
    for entry in bundled_source_notices("web", output):
        identity = (entry["name"], entry["version"])
        require(identity not in dependencies,
                "duplicate bundled Web source identity: " + entry["name"])
        dependencies[identity] = entry
    return finish(output, "web", "npm", list(dependencies.values()), {
        "apps/web/package.json": sha256(manifest.read_bytes()),
        "package-lock.json": sha256((root / "package-lock.json").read_bytes()),
        "bin/release/third-party-license-sources/manifest.json":
            sha256((sources_directory / "manifest.json").read_bytes())})


def alpine_packages(database):
    result = []
    for block in database.read_text(encoding="utf-8").split("\n\n"):
        fields = dict(line.split(":", 1) for line in block.splitlines() if len(line) > 1 and line[1] == ":")
        if not fields:
            continue
        require(all(fields.get(key) for key in ("P", "V", "L")), "Alpine package lacks identity/license metadata")
        result.append({"name": fields["P"], "version": fields["V"], "licenseExpression": fields["L"],
                       "source": fields.get("U", ""), "origin": fields.get("o", fields["P"]),
                       "notices": [], "evidence": ALPINE_METADATA_ONLY})
    require(result, "empty installed Alpine package database")
    return result


def collect_base(root, kind, output, component="base-image"):
    root = root.resolve()
    extra = None
    if kind == "alpine":
        database = root / "lib/apk/db/installed"
        dependencies = alpine_packages(database)
        # Alpine records SPDX expressions in APK; unlike Debian it does not
        # promise original license texts for every installed binary package.
        # Each package states which kind of evidence it actually has.
        notices = root / "usr/share/licenses"
        # A dangling link here must fail closed instead of being read as "the
        # base ships no packaged notices"; an existing directory link is still
        # resolved and bounded by copy_notices(root=root).
        require(not notices.is_symlink() or notices.is_dir(),
                "broken Alpine packaged notice root symlink")
        files = copy_notices(notices, output, "packaged-notices", root=root) if notices.is_dir() else []
        for item in dependencies:
            item["notices"] = [f for f in files if f["path"].startswith("packaged-notices/" + item["name"] + "/")]
            item["evidence"] = ALPINE_PACKAGED if item["notices"] else ALPINE_METADATA_ONLY
        extra = {"coveragePolicy": ALPINE_COVERAGE_POLICY,
                 "coverage": {"packages": len(dependencies),
                              "metadataOnlyPackages": sum(1 for item in dependencies if not item["notices"]),
                              "packagedNoticePackages": sum(1 for item in dependencies if item["notices"])}}
        inputs = {"lib/apk/db/installed": sha256(database.read_bytes())}
    else:
        database = root / "base-packages.tsv"
        dependencies = []
        for line in database.read_text(encoding="utf-8").splitlines():
            name, version, source = line.split("\t")
            doc = root / "usr/share/doc" / name.split(":")[0] / "copyright"
            require(doc.is_file() and doc.stat().st_size, "missing Debian copyright: " + name)
            require(doc.resolve().is_relative_to(root), "Debian copyright escapes package root")
            relative = dependency_id(name, version) + "/copyright"
            destination = output / relative
            destination.parent.mkdir(parents=True, exist_ok=True)
            destination.write_bytes(doc.read_bytes())
            dependencies.append({"name": name, "version": version, "source": source,
                                 "notices": [{"path": relative, "sha256": sha256(doc.read_bytes())}],
                                 "evidence": "installed-dpkg-database-and-copyright"})
        require(dependencies, "empty installed Debian package database")
        inputs = {"base-packages.tsv": sha256(database.read_bytes())}
    return finish(output, component, kind, dependencies, inputs, extra)


def source_inventory(root):
    paths = ["apps/manager-server/go.mod", "apps/manager-server/go.sum", "apps/ingress/go.mod",
             "apps/runtime-supervisor/go.mod", "apps/runtime-supervisor/go.sum",
             "apps/web/package.json", "package-lock.json",
             "bin/release/third-party-license-sources/manifest.json"]
    modules = {}
    for component, directory in (("manager", "apps/manager-server"), ("ingress", "apps/ingress"),
                                 ("runtime-supervisor", "apps/runtime-supervisor")):
        metadata = json.loads(command("go", "mod", "edit", "-json", cwd=root / directory))
        modules[component] = sorted([{"name": item["Path"], "version": item["Version"]}
                                     for item in metadata.get("Require") or []], key=lambda item: item["name"])
    sources_directory = root / "bin/release/third-party-license-sources"
    bundled_manifest = read_json(sources_directory / "manifest.json")
    bundled = []
    for item in bundled_manifest.get("bundledSources") or []:
        if item.get("component") != "web":
            continue
        for key in ("name", "version", "licenseExpression", "repository", "sourceCommit"):
            require(isinstance(item.get(key), str) and item[key].strip(),
                    "bundled license source missing " + key)
        files = item.get("files")
        require(isinstance(files, list) and files,
                "bundled license source has no files: " + str(item.get("name")))
        seen_filenames = set()
        for file_entry in files:
            filename = file_entry.get("filename")
            require(isinstance(filename, str) and filename and filename not in (".", "..")
                    and "/" not in filename and "\\" not in filename,
                    "unsafe bundled notice filename: " + str(filename))
            require(filename not in seen_filenames,
                    "duplicate bundled notice filename: " + str(item.get("name")) + "/" + filename)
            seen_filenames.add(filename)
            require(isinstance(file_entry.get("path"), str) and file_entry["path"],
                    "bundled notice missing path: " + str(item.get("name")))
            bundled_notice_provenance(
                file_entry,
                str(item.get("name")),
                repository=item.get("repository"),
                parent_commit=item.get("sourceCommit"),
            )
            source = sources_directory / file_entry["path"]
            require(source.resolve().is_relative_to(sources_directory.resolve()),
                    "bundled notice escapes source root")
            data = source.read_bytes()
            require(data and sha256(data) == file_entry.get("sha256"),
                    "bundled original notice hash mismatch: " + str(item.get("name")))
        bundled.append({"name": item["name"], "version": item["version"]})
    return {"schemaVersion": SCHEMA, "status": "SOURCE_MANIFESTS_VERIFIED",
            "collectionPolicy": "collect-third-party-licenses.py; originals and SHA256 inventories required at image build",
            "basePackageEvidence": {"alpine": "exact installed APK package versions and SPDX license expressions; available original notices",
                                    "debian": "exact installed dpkg package versions and original copyright files"},
            "goModules": modules,
            "webDependencies": read_json(root / "apps/web/package.json")["dependencies"],
            "webBundledSources": sorted(bundled, key=lambda item: (item["name"], item["version"])),
            "inputs": {name: sha256((root / name).read_bytes()) for name in paths}}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="mode", required=True)
    go = sub.add_parser("go")
    go.add_argument("--module", type=Path, required=True)
    go.add_argument("--component", choices=("manager", "ingress", "runtime-supervisor"), required=True)
    web = sub.add_parser("web")
    web.add_argument("--root", type=Path, required=True)
    base = sub.add_parser("base")
    base.add_argument("--kind", choices=("alpine", "debian"), required=True)
    base.add_argument("--component", choices=("base-image", "glibc-runtime"), default="base-image")
    base.add_argument("--root", type=Path, required=True)
    source = sub.add_parser("source-inventory")
    source.add_argument("--root", type=Path, required=True)
    for child in (go, web, base, source):
        child.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    if args.mode == "go":
        collect_go(args.module, args.output, args.component)
    elif args.mode == "web":
        collect_web(args.root, args.output)
    elif args.mode == "base":
        collect_base(args.root, args.kind, args.output, args.component)
    else:
        write_json(args.output, source_inventory(args.root))


if __name__ == "__main__":
    try:
        main()
    except (ValueError, OSError, KeyError, subprocess.CalledProcessError) as exc:
        raise SystemExit("STOP: license inventory incomplete: " + str(exc)) from exc

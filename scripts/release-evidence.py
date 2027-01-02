#!/usr/bin/env python3
"""Dependency/license gate, per-binary SPDX 2.3 SBOM and release verification.
Uses Python and Go tooling only; no package installs or external scanner calls.
"""
import argparse
import datetime as dt
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tarfile
import zipfile

ROOT = Path(__file__).resolve().parents[1]
TARGETS = ("linux_amd64", "linux_arm64", "darwin_amd64", "darwin_arm64", "windows_amd64", "windows_arm64")
POLICY = json.loads((ROOT / "licenses/approved.json").read_text())
ENV = dict(os.environ, GOWORK="off", GOTOOLCHAIN="local", GOPROXY="off", GOSUMDB="off", GOFLAGS="", GOEXPERIMENT="", CGO_ENABLED="0")


def run(*args, env=ENV):
    return subprocess.check_output(args, cwd=ROOT, env=env, text=True).strip()


def sha(data):
    return hashlib.sha256(data).hexdigest()


def digest(path):
    return sha(path.read_bytes())


def require(condition, message):
    if not condition:
        raise ValueError(message)


def json_stream(text):
    decoder = json.JSONDecoder()
    while text.strip():
        obj, n = decoder.raw_decode(text.lstrip())
        yield obj
        text = text.lstrip()[n:]


def read_inventory(target):
    osname, arch = target.split("_")
    env = dict(ENV, GOOS=osname, GOARCH=arch)
    modules = list(json_stream(run("go", "list", "-m", "-json", "all", env=env)))
    require(len(modules) == 1 and modules[0].get("Main") and not modules[0].get("Replace"),
            "unapproved external Go module or replacement; update reviewed license policy before changing dependencies")
    main = modules[0]["Path"]
    rows = run("go", "list", "-deps", "-f", "{{.ImportPath}}|{{.Standard}}|{{if .Module}}{{.Module.Path}}{{end}}", "./cmd/archway", env=env).splitlines()
    imports = []
    for row in rows:
        path, std, module = row.split("|")
        require(std == "true" or module == main, f"unapproved package: {path}")
        imports.append(path)
    goroot = Path(run("go", "env", "GOROOT", env=env))
    version = run("go", "env", "GOVERSION", env=env)
    require(version == POLICY["reviewed_toolchain"], f"unreviewed Go toolchain: {version}")
    versions = {}
    for line in (goroot / "src/vendor/modules.txt").read_text().splitlines():
        if line.startswith("# "):
            parts = line.split()
            if len(parts) >= 3:
                versions[parts[1]] = parts[2]
    used = {}
    for pkg in imports:
        if pkg.startswith("vendor/"):
            pkg = pkg.removeprefix("vendor/")
            mod = next((m for m in sorted(versions, key=len, reverse=True) if pkg == m or pkg.startswith(m + "/")), None)
            require(mod in POLICY["approved_vendored_modules"], f"unapproved Go toolchain vendored package: {pkg}")
            used[mod] = versions[mod]
    require(digest(ROOT / "LICENSE") == POLICY["project_license_sha256"], "project license changed; review policy")
    notices = ["LICENSE", "PATENTS"]
    for mod in sorted(used):
        notices.extend([f"src/vendor/{mod}/LICENSE", f"src/vendor/{mod}/PATENTS"])
    if any(p.startswith("crypto/internal/boring") for p in imports):
        notices.append("src/crypto/internal/boring/LICENSE")
    for path in notices:
        require(digest(goroot / path) == POLICY["approved_go_notice_sha256"].get(path),
                f"unreviewed Go notice: {path}")
    return main, goroot, version, used, notices, sorted(imports)


def lint():
    for target in TARGETS:
        _, _, version, used, _, imports = read_inventory(target)
        print(f"{target}: {version}, {len(imports)} packages, 0 external modules, {len(used)} bundled modules")
    # All direct workflow actions are immutable commit references.
    for path in (ROOT / ".github/workflows").glob("*.yml"):
        for line in path.read_text().splitlines():
            if "uses:" in line and not line.lstrip().startswith("#"):
                ref = line.split("uses:", 1)[1].strip().split()[0]
                require(re.fullmatch(r"[^@]+@[0-9a-f]{40}", ref), f"unpinned action in {path.name}: {ref}")


def pkg(spdxid, name, version, declared, download="NOASSERTION", **extra):
    return dict(SPDXID=spdxid, name=name, versionInfo=version, downloadLocation=download,
                filesAnalyzed=False, licenseConcluded="NOASSERTION",
                licenseDeclared=declared, copyrightText="NOASSERTION", **extra)


def emit(target, version, binary, out):
    main, goroot, goversion, used, notices, imports = read_inventory(target)
    metadata = run("go", "version", "-m", str(binary.resolve()))
    lines = metadata.splitlines()
    require(not any(line.strip().startswith(("dep\t", "=>\t")) for line in lines), "binary has external module dependencies")
    require(any(line.strip() == f"mod\t{main}\t(devel)" or line.strip().startswith(f"mod\t{main}\t") for line in lines), "binary module mismatch")
    require(goversion in lines[0], "binary Go toolchain mismatch")
    revision = run("git", "rev-parse", "HEAD")
    require(re.fullmatch(r"[0-9a-f]{40}", revision), "source revision not identified")
    require(any(line.strip()==f"build\tvcs.revision={revision}" for line in lines),"binary source revision mismatch")
    dirty=any(line.strip()=="build\tvcs.modified=true" for line in lines)
    require(version=="dev" or not dirty,"release binary built from dirty checkout")
    osname, arch = target.split("_")
    for k, v in [("GOOS", osname), ("GOARCH", arch), ("CGO_ENABLED", "0"), ("-trimpath", "true")]:
        require(any(line.strip() == f"build\t{k}={v}" for line in lines), f"binary build setting mismatch: {k}")
    binary_sha = digest(binary)
    packages = [pkg("SPDXRef-Archway", "Archway-Router", version, "MIT",
                    "https://github.com/hacrex/Archway-Router",
                    checksums=[{"algorithm":"SHA256","checksumValue":binary_sha}],
                    sourceInfo=f"Git commit {revision}; executable {binary.name}; target {target}; dirty tree {dirty}"),
                pkg("SPDXRef-Go", "Go runtime and standard library", goversion, "BSD-3-Clause", "https://go.dev/dl/")]
    relationships = [{"spdxElementId":"SPDXRef-DOCUMENT","relationshipType":"DESCRIBES","relatedSpdxElement":"SPDXRef-Archway"},
                     {"spdxElementId":"SPDXRef-Archway","relationshipType":"DEPENDS_ON","relatedSpdxElement":"SPDXRef-Go"}]
    for i, (module, ver) in enumerate(sorted(used.items())):
        ident = f"SPDXRef-GoVendor-{i}"
        packages.append(pkg(ident,module,ver,POLICY["approved_vendored_modules"][module],
                            sourceInfo=f"Bundled with {goversion}; not a separately downloaded project dependency"))
        relationships.append({"spdxElementId":"SPDXRef-Go","relationshipType":"DEPENDS_ON","relatedSpdxElement":ident})
    document = dict(spdxVersion="SPDX-2.3",dataLicense="CC0-1.0",SPDXID="SPDXRef-DOCUMENT",
                    name=f"archway-{version}-{target}",documentNamespace=f"https://github.com/hacrex/Archway-Router/spdx/{revision}/{target}/{binary_sha}",
                    creationInfo={"created":dt.datetime.now(dt.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),"creators":["Tool: Archway release-evidence.py"]},
                    packages=packages,relationships=relationships,
                    documentComment="Package-level binary inventory; excludes build-only tools, OS/container layers and remote model weights.")
    out.mkdir(parents=True,exist_ok=True)
    shutil.copyfile(ROOT/"LICENSE",out/"LICENSE")
    (out/"THIRD_PARTY_NOTICES.txt").write_text(
        "Archway-Router: MIT (see LICENSE)\n"
        f"Go runtime and standard library: {goversion}, BSD-3-Clause (see licenses/go/LICENSE and PATENTS).\n"
        "Go toolchain-vendored modules (see individual notices):\n"+
        "\n".join(f"{m} {v}: {POLICY['approved_vendored_modules'][m]}" for m,v in sorted(used.items()))+
        "\nBoringSSL notice is retained conservatively; release CGO_ENABLED=0, GOEXPERIMENT unset.\n", encoding="utf-8")
    for relative in notices:
        dst=out/"licenses/go"/relative
        dst.parent.mkdir(parents=True,exist_ok=True)
        shutil.copyfile(goroot/relative,dst)
    (out/"sbom.spdx.json").write_text(json.dumps(document,indent=2)+"\n",encoding="utf-8")
    (out/"build-info.json").write_text(json.dumps(dict(revision=revision,target=target,version=version,go=goversion,
        sha256=binary_sha,dirty=dirty,packages=imports,toolchain_vendored_modules=used,
        notices={p:POLICY["approved_go_notice_sha256"][p] for p in notices}),indent=2)+"\n",encoding="utf-8")


def verify(dist):
    lines=(dist/"checksums.txt").read_text().splitlines()
    listed={}
    for line in lines:
        match=re.fullmatch(r"([0-9a-f]{64})  ([A-Za-z0-9_.-]+)",line)
        require(match is not None,"malformed checksum entry")
        h,name=match.groups()
        require(name not in listed,"duplicate checksum entry")
        require(digest(dist/name)==h,f"checksum mismatch: {name}")
        listed[name]=h
    expected={"install.sh","install.ps1"}
    for target in TARGETS:
        name=f"archway_{target}"
        archive=name+(".zip" if target.startswith("windows") else ".tar.gz")
        sidecar=name+".spdx.json"
        expected.update([archive,sidecar])
        if archive.endswith(".zip"):
            f=zipfile.ZipFile(dist/archive)
            entries=f.namelist()
            read=f.read
        else:
            f=tarfile.open(dist/archive,"r:gz")
            entries=[n.removeprefix("./") for n in f.getnames()]
            def read(n):
                m=f.extractfile("./"+n) if "./"+n in f.getnames() else f.extractfile(n)
                require(m is not None,f"not a file: {n}")
                return m.read()
        with f:
            binname="archway.exe" if target.startswith("windows") else "archway"
            for n in [binname,"LICENSE","THIRD_PARTY_NOTICES.txt","build-info.json","sbom.spdx.json","licenses/go/LICENSE"]:
                require(n in entries,f"{archive}: missing {n}")
            sbom=read("sbom.spdx.json")
            require(sbom==(dist/sidecar).read_bytes(),f"{archive}: mismatched SBOM")
            info=json.loads(read("build-info.json"))
            doc=json.loads(sbom)
            require(doc["spdxVersion"]=="SPDX-2.3" and info["target"]==target,"SBOM metadata mismatch")
            require(info["revision"]==run("git","rev-parse","HEAD"),"archive source revision mismatch")
            checksum=sha(read(binname))
            require(info["sha256"]==checksum and doc["packages"][0]["checksums"][0]["checksumValue"]==checksum,"binary SBOM checksum mismatch")
            require(sha(read("LICENSE"))==POLICY["project_license_sha256"],"project license mismatch")
            for n,h in info["notices"].items():
                require(POLICY["approved_go_notice_sha256"].get(n)==h and sha(read("licenses/go/"+n))==h,"notice hash mismatch")
    require(set(listed)==expected,"release checksum manifest is missing or has extra entries")
    require({p.name for p in dist.iterdir()}==expected|{"checksums.txt"},"unexpected release directory contents")
    print("Verified six archives, six SPDX SBOMs, license notices, binary and release checksums.")


def main():
    parser=argparse.ArgumentParser()
    sub=parser.add_subparsers(dest="cmd",required=True)
    sub.add_parser("lint")
    p=sub.add_parser("emit")
    p.add_argument("target",choices=TARGETS)
    p.add_argument("version")
    p.add_argument("binary",type=Path)
    p.add_argument("out",type=Path)
    v=sub.add_parser("verify")
    v.add_argument("dist",type=Path)
    args=parser.parse_args()
    if args.cmd=="lint": lint()
    elif args.cmd=="emit": emit(args.target,args.version,args.binary,args.out)
    else: verify(args.dist)


if __name__=="__main__":
    try:
        main()
    except (ValueError, OSError, subprocess.CalledProcessError, KeyError, tarfile.TarError, zipfile.BadZipFile) as e:
        sys.exit(f"release gate failed: {e}")

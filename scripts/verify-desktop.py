#!/usr/bin/env python3
"""Verify desktop preview archives, pinned runtime identity and binary hashes."""
import argparse
import hashlib
import json
from pathlib import Path, PurePosixPath
import re
import subprocess
import tarfile
import zipfile

ROOT=Path(__file__).resolve().parents[1]
LOCK=json.loads((ROOT/"desktop/runtime-lock.json").read_text())

def digest(path):
    with path.open("rb") as f:
        return hashlib.file_digest(f,"sha256").hexdigest()

def verify_archive(path,target):
    iszip=path.suffix==".zip"
    with (zipfile.ZipFile(path) if iszip else tarfile.open(path,"r:gz")) as arc:
        names=arc.namelist() if iszip else arc.getnames()
        def read(name):
            if iszip: return arc.read(name)
            with arc.extractfile(name) as f: return f.read()
        for name in names:
            p=PurePosixPath(name)
            if p.is_absolute() or ".." in p.parts:raise ValueError("unsafe archive path")
        manifests=[n for n in names if n.endswith("/archway-notices/desktop-build.json")]
        assert len(manifests)==1,"missing or ambiguous build manifest"
        manifest=json.loads(read(manifests[0]))
        assert manifest["target"]==target and manifest["electron"]["version"]==LOCK["version"]
        assert manifest["electron"]["sha256"]==LOCK["sha256"][target]
        resources=manifests[0].rsplit("/archway-notices/",1)[0]
        for name,expected in manifest["archway"]["binaries"].items():
            assert PurePosixPath(name).name==name
            assert hashlib.sha256(read(resources+"/bin/"+name)).hexdigest()==expected,"bundled binary hash mismatch"
        suffix=".exe" if target.startswith("win32") else ""
        assert set(manifest["archway"]["binaries"])=={"archway"+suffix,"archway-desktop"+suffix}
        for name in ["main.cjs","preload.cjs","security.cjs","lifecycle.cjs","vault.cjs","package.json"]:
            assert resources+"/app/"+name in names,"missing application source"
        for name in ["ARCHWAY-LICENSE","go/LICENSE","go/PATENTS","runtime-lock.json"]:
            assert resources+"/archway-notices/"+name in names,"missing disclosure"
        runtime_notices=manifest["electron"]["notices"]
        assert set(runtime_notices)=={"LICENSE","LICENSES.chromium.html"}
        for name,expected in runtime_notices.items():
            assert hashlib.sha256(read(resources+"/archway-notices/"+name)).hexdigest()==expected,"runtime notice hash mismatch"
        if target.startswith("win32"):
            assert any(n.endswith("/Archway AI.exe") for n in names)
            assert any(n.endswith("/Install.ps1") for n in names)
        elif target.startswith("linux"):
            assert any(n.endswith("/archway-ai") for n in names)
        else:
            assert any(n.endswith(".app/Contents/Info.plist") for n in names)

def verify(directory):
    checksums=list(directory.glob("archway-ai-preview-*.checksums.txt"))
    if not checksums:raise ValueError("no desktop checksums")
    for check in checksums:
        target=check.name.removeprefix("archway-ai-preview-").removesuffix(".checksums.txt")
        assert target in LOCK["sha256"]
        entries=[]
        for line in check.read_text(encoding="utf-8").splitlines():
            expected,name=line.split("  ",1)
            assert re.fullmatch("[a-f0-9]{64}",expected) and PurePosixPath(name).name==name
            path=directory/name
            assert digest(path)==expected,"artifact checksum mismatch"
            entries.append(path)
            if name.endswith((".zip",".tar.gz")):verify_archive(path,target)
            elif name.endswith(".deb"):
                listing=subprocess.check_output(["dpkg-deb","--contents",str(path)],text=True)
                assert "./opt/archway-ai/archway-ai" in listing and "./usr/share/applications/archway-ai.desktop" in listing
            elif name.endswith(".dmg"):subprocess.run(["hdiutil","verify",str(path)],check=True)
            else:raise ValueError("unknown artifact")
        expected_suffixes={".zip"} if target.startswith("win32") else {".zip",".dmg"} if target.startswith("darwin") else {".gz",".deb"}
        assert {p.suffix for p in entries}==expected_suffixes
        print("Verified unsigned desktop preview",target)
if __name__=="__main__":
    p=argparse.ArgumentParser(description=__doc__);p.add_argument("directory",type=Path);verify(p.parse_args().directory)

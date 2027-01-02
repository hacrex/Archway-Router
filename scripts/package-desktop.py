#!/usr/bin/env python3
"""Build unsigned desktop preview packages from a checksum-pinned Electron runtime.

Keeps the gateway's existing release pipeline and archive names unchanged.
Run on the matching target OS. No credentials, publishing, signing service,
or unpinned package-manager dependencies are used.
"""
import argparse
import hashlib
import json
import os
from pathlib import Path
import platform
import plistlib
import shutil
import subprocess
import sys
import tarfile
import tempfile
import urllib.request
import zipfile

ROOT=Path(__file__).resolve().parents[1]
LOCK=json.loads((ROOT/"desktop/runtime-lock.json").read_text())
PLATFORM={"Linux":"linux","Darwin":"darwin","Windows":"win32"}
ARCH={"x86_64":"x64","amd64":"x64","aarch64":"arm64","arm64":"arm64"}

def run(*args,**kw):
    subprocess.run([str(a) for a in args],check=True,**kw)

def digest(file):
    with open(file,"rb") as f:
        return hashlib.file_digest(f,"sha256").hexdigest()

def unpack(archive,root,osname):
    # Only after exact pinned hash verification.
    if osname=="darwin":
        run("ditto","-x","-k",archive,root)
    elif osname=="linux":
        run("unzip","-q",archive,"-d",root)
    else:
        with zipfile.ZipFile(archive) as z:
            z.extractall(root)

def notice_files(resources):
    notices=resources/"archway-notices"
    notices.mkdir()
    shutil.copy2(ROOT/"LICENSE",notices/"ARCHWAY-LICENSE")
    goroot=Path(subprocess.check_output(["go","env","GOROOT"],text=True).strip())
    policy=json.loads((ROOT/"licenses/approved.json").read_text())
    if subprocess.check_output(["go","version"],text=True).split()[2]!=policy["reviewed_toolchain"]:
        raise RuntimeError("Desktop packaging requires the reviewed Go toolchain")
    for name,expected in policy["approved_go_notice_sha256"].items():
        src=goroot/name
        if digest(src)!=expected:
            raise RuntimeError("Go notice differs from reviewed hash: "+name)
        dest=notices/"go"/name
        dest.parent.mkdir(parents=True,exist_ok=True)
        shutil.copy2(src,dest)
    return notices

def copy_runtime_notices(distro, notices):
    # macOS distributes notices alongside Electron.app, but packages only the
    # app bundle. Embed the exact upstream files before signing on every OS.
    for name in ("LICENSE", "LICENSES.chromium.html"):
        source=distro/name
        if not source.is_file():
            raise RuntimeError("Electron distribution notice missing: "+name)
        shutil.copy2(source,notices/name)
    return {name:digest(notices/name) for name in ("LICENSE","LICENSES.chromium.html")}

def package(target,archive,out):
    osname,arch=target.split("-")
    if PLATFORM.get(platform.system())!=osname:
        raise RuntimeError("Package on the matching target OS")
    version=LOCK["version"]
    filename=f"electron-v{version}-{target}.zip"
    if archive is None:
        archive=out/".cache"/filename
        archive.parent.mkdir(exist_ok=True)
        if not archive.exists():
            with urllib.request.urlopen(f"https://github.com/electron/electron/releases/download/v{version}/{filename}",timeout=180) as src,open(archive.with_suffix(".part"),"wb") as dst:
                shutil.copyfileobj(src,dst)
            archive.with_suffix(".part").replace(archive)
    if digest(archive)!=LOCK["sha256"][target]:
        raise RuntimeError("Electron archive SHA-256 mismatch")
    stem=f"archway-ai-preview-{target}"
    artifacts=[]
    with tempfile.TemporaryDirectory(prefix="archway-package-",dir=out) as tmp:
        work=Path(tmp); distro=work/"Archway AI"
        distro.mkdir()
        unpack(archive,distro,osname)
        if osname=="darwin":
            original=distro/"Electron.app"; bundle=distro/"Archway AI.app"
            original.rename(bundle)
            info=bundle/"Contents/Info.plist"
            with info.open("rb") as f: plist=plistlib.load(f)
            plist.update(CFBundleName="Archway AI",CFBundleDisplayName="Archway AI",CFBundleIdentifier="cloud.opswork.archway-ai")
            with info.open("wb") as f: plistlib.dump(plist,f)
            resources=bundle/"Contents/Resources"
        else:
            resources=distro/"resources"
            if osname=="win32":
                (distro/"electron.exe").rename(distro/"Archway AI.exe")
            else:
                (distro/"electron").rename(distro/"archway-ai")
                shutil.copy2(ROOT/"internal/workspace/web/icon.svg",distro/"archway-ai.svg")
        # Remove Electron's default demo application; keep its notices.
        default=resources/"default_app.asar"
        if default.exists(): default.unlink()
        app=resources/"app";app.mkdir()
        for name in ["package.json","main.cjs","preload.cjs","security.cjs","lifecycle.cjs","vault.cjs"]:
            shutil.copy2(ROOT/"desktop"/name,app/name)
        notices=notice_files(resources)
        runtime_notices=copy_runtime_notices(distro,notices)
        bins=resources/"bin";bins.mkdir()
        env=dict(os.environ,CGO_ENABLED="0",GOTOOLCHAIN="local",GOPROXY="off",GOOS={"win32":"windows","darwin":"darwin","linux":"linux"}[osname],GOARCH={"x64":"amd64","arm64":"arm64"}[arch])
        suffix=".exe" if osname=="win32" else ""
        for name in ["archway","archway-desktop"]:
            run("go","build","-trimpath","-buildvcs=false","-o",bins/(name+suffix),"./cmd/"+name,cwd=ROOT,env=env)
        manifest={"schema":1,"target":target,"electron":{"version":version,"archive":filename,"sha256":LOCK["sha256"][target],"source":LOCK["source"],"notices":runtime_notices},"archway":{"source_revision":subprocess.check_output(["git","rev-parse","HEAD"],cwd=ROOT,text=True).strip(),"dirty":bool(subprocess.check_output(["git","status","--porcelain"],cwd=ROOT,text=True).strip()),"license":"MIT","binaries":{f.name:digest(f) for f in bins.iterdir()}},"signing":"unsigned preview; macOS ad-hoc only","scope":"component inventory, not complete Chromium SBOM"}
        (notices/"desktop-build.json").write_text(json.dumps(manifest,indent=2)+"\n",encoding="utf-8")
        shutil.copy2(ROOT/"desktop/runtime-lock.json",notices/"runtime-lock.json")
        if osname=="win32":
            for script in ["Install.ps1","Uninstall.ps1"]:
                shutil.copy2(ROOT/"desktop/packaging"/script,distro/script)
            final=out/(stem+".zip")
            shutil.make_archive(str(final.with_suffix("")),"zip",root_dir=work,base_dir=distro.name)
            artifacts.append(final)
        elif osname=="darwin":
            # Local ad-hoc signature only; does not imply Developer ID or notarization.
            run("codesign","--force","--deep","--sign","-",bundle)
            # Deep signing may change embedded Mach-O bytes. Recompute the final
            # helper digests, then reseal only the outer app bundle.
            manifest["archway"]["binaries"]={f.name:digest(f) for f in bins.iterdir()}
            (notices/"desktop-build.json").write_text(json.dumps(manifest,indent=2)+"\n",encoding="utf-8")
            run("codesign","--force","--sign","-",bundle)
            run("codesign","--verify","--deep","--strict",bundle)
            final=out/(stem+".zip")
            run("ditto","-c","-k","--sequesterRsrc","--keepParent",bundle,final)
            artifacts.append(final)
            dmg=out/(stem+".dmg")
            dmgroot=work/"dmg-root";dmgroot.mkdir()
            run("ditto",bundle,dmgroot/bundle.name)
            (dmgroot/"Applications").symlink_to("/Applications")
            run("hdiutil","create","-volname","Archway AI","-srcfolder",dmgroot,"-format","UDZO","-ov",dmg)
            run("hdiutil","verify",dmg)
            artifacts.append(dmg)
        else:
            final=out/(stem+".tar.gz")
            with tarfile.open(final,"w:gz") as tar:
                tar.add(distro,arcname=distro.name)
            artifacts.append(final)
            debroot=work/"deb";opt=debroot/"opt";opt.mkdir(parents=True)
            shutil.copytree(distro,opt/"archway-ai",copy_function=os.link,symlinks=True)
            control=debroot/"DEBIAN";control.mkdir()
            (control/"control").write_text(f"Package: archway-ai-preview\nVersion: 0.1.0\nArchitecture: {'amd64' if arch=='x64' else 'arm64'}\nMaintainer: Archway AI project\nDepends: libgtk-3-0 | libgtk-3-0t64, libnss3, libasound2 | libasound2t64, libgbm1, libx11-6, libxss1\nDescription: Archway AI unsigned desktop preview\n",encoding="utf-8")
            applications=debroot/"usr/share/applications";applications.mkdir(parents=True)
            shutil.copy2(ROOT/"desktop/packaging/archway-ai.desktop",applications/"archway-ai.desktop")
            deb=out/(stem+".deb")
            run("dpkg-deb","--build","--root-owner-group",debroot,deb)
            run("dpkg-deb","--info",deb)
            artifacts.append(deb)
    (out/(stem+".checksums.txt")).write_text("".join(f"{digest(f)}  {f.name}\n" for f in artifacts),encoding="utf-8")
    print("Packaged:",", ".join(str(f) for f in artifacts))

if __name__=="__main__":
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--target",choices=LOCK["sha256"],default=PLATFORM.get(platform.system(),"")+"-"+ARCH.get(platform.machine().lower(),""))
    parser.add_argument("--runtime-zip",type=Path)
    parser.add_argument("--out",type=Path,default=ROOT/"dist/desktop")
    args=parser.parse_args()
    args.out.mkdir(parents=True,exist_ok=True)
    package(args.target,args.runtime_zip,args.out.resolve())

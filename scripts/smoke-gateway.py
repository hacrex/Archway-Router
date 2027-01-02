#!/usr/bin/env python3
"""Offline golden API/CLI smoke, or explicitly selected local runtime smoke.

No internet, API keys, model downloads, installs, or release publishing.
Docker mode uses an already built local image and Linux host networking.
"""
import argparse
import http.server
import json
import os
from pathlib import Path
import re
import secrets
import socket
import subprocess
import tempfile
import threading
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid

CHAT = b'{"id":"fixture","object":"chat.completion","choices":[{"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}],"usage":{"prompt_tokens":2,"completion_tokens":1}}'
STREAM = b'data: {"choices":[{"delta":{"content":"OK"},"finish_reason":null}]}\r\n\r\ndata: {"choices":[{"delta":{},"finish_reason":"stop"}]}\r\n\r\ndata: {"choices":[],"usage":{"prompt_tokens":2,"completion_tokens":1}}\r\n\r\ndata: [DONE]\r\n\r\n'
RESPONSES = b'{"id":"fixture-response","object":"response","output":[],"usage":{"input_tokens":2,"output_tokens":1}}'
EMBED = b'{"object":"list","data":[{"object":"embedding","embedding":[0.1,0.2],"index":0}],"usage":{"prompt_tokens":2,"total_tokens":2}}'


class Fixture(http.server.BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_GET(self):
        if self.path != "/v1/models":
            self.send_error(404)
            return
        self.send_body(b'{"object":"list","data":[{"id":"fixture-model","object":"model"}]}')

    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        if body.get("model") != "fixture-model" or self.headers.get("Authorization"):
            self.send_error(400)
            return
        if self.path == "/v1/chat/completions":
            self.send_body(STREAM if body.get("stream") else CHAT, "text/event-stream" if body.get("stream") else "application/json")
        elif self.path == "/v1/responses":
            self.send_body(RESPONSES)
        elif self.path == "/v1/embeddings":
            self.send_body(EMBED)
        else:
            self.send_error(404)

    def send_body(self, data, kind="application/json"):
        self.send_response(200)
        self.send_header("Content-Type", kind)
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)


def free_port():
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


def require(check, label):
    if not check:
        raise RuntimeError("smoke assertion failed: " + label)


def smoke(args):
    fixture = None
    if args.runtime_base:
        base = args.runtime_base.rstrip("/")
        u = urllib.parse.urlsplit(base)
        require(u.scheme == "http" and u.hostname in ("127.0.0.1", "::1") and not u.username and not u.password and not u.query and not u.fragment and base.endswith("/v1"), "numeric loopback /v1 runtime URL")
        require(bool(args.runtime_model), "runtime model required")
        model = args.runtime_model
    else:
        fixture = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Fixture)
        threading.Thread(target=fixture.serve_forever, daemon=True).start()
        base = "http://127.0.0.1:%d/v1" % fixture.server_port
        model = "fixture-model"
    admin = secrets.token_hex(24)
    env = {**os.environ, "ARCHWAY_ADMIN_TOKEN": admin, "ARCHWAY_MASTER_KEY": ""}
    # Disable ambient proxies; the gateway additionally enforces local-only egress.
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    port = free_port()
    origin = "http://127.0.0.1:%d" % port
    name = "archway-smoke-" + uuid.uuid4().hex[:12]
    proc = None
    with tempfile.TemporaryDirectory(prefix="archway-smoke-") as temp:
        root = Path(temp).resolve()
        config = root / "config.json"
        data = "/fixture/state" if args.docker_image else str(root / "state")
        config.write_text(json.dumps({
            "listen": "127.0.0.1:%d" % port, "data_dir": data,
            "network_policy": "local_only", "request_timeout_sec": 60,
            "providers": [
                {"name":"local","type":"openai","execution":"local","base_url":base},
                {"name":"blocked","type":"openai","execution":"cloud","base_url":"https://example.invalid/v1"}
            ],
            "combos":[{"name":"chat","strategy":"priority","targets":[{"provider":"local","model":model}]}],
        }))
        cfg = "/fixture/config.json" if args.docker_image else str(config)
        if args.docker_image:
            prefix = ["docker","run","--rm","--network","host","--user",f"{os.getuid()}:{os.getgid()}",
                      "--volume",f"{root}:/fixture","--env","ARCHWAY_ADMIN_TOKEN","--entrypoint","/archway"]
            def command(*parts, server=False):
                return prefix + (["--name",name] if server else []) + [args.docker_image,*parts]
        else:
            def command(*parts, server=False):
                return [str(Path(args.binary).resolve()),*parts]

        def cli(*parts):
            return subprocess.run(command(*parts), env=env, check=True, capture_output=True, text=True, timeout=90).stdout

        def request(path, body=None, token=None, want=200, method=None):
            headers = {"Content-Type":"application/json"}
            if token:
                headers["Authorization"] = "Bearer " + token
            req = urllib.request.Request(origin + path, None if body is None else json.dumps(body).encode(), headers, method=method)
            try:
                with opener.open(req, timeout=75) as response:
                    status, payload, fields = response.status, response.read(), response.headers
            except urllib.error.HTTPError as e:
                with e:
                    status, payload, fields = e.code, e.read(), e.headers
            require(status == want, f"{path} status {status}, expected {want}")
            return payload, fields

        try:
            require(cli("version").startswith("archway "), "CLI version")
            require("config ok." in cli("check","-config",cfg), "CLI config")
            key_out = cli("keys","create","-config",cfg,"-name","smoke","-network-policy","local_only")
            key_id = re.search(r"^id:\s+(\S+)",key_out,re.M).group(1)
            token = re.search(r"^key:\s+(\S+)",key_out,re.M).group(1)
            require("smoke" in cli("keys","list","-config",cfg), "CLI key listing")
            with (root/"server.log").open("wb") as log:
                proc = subprocess.Popen(command("serve","-config",cfg,server=True),env=env,stdout=log,stderr=log)
                for _ in range(150):
                    if proc.poll() is not None:
                        raise RuntimeError("gateway exited during startup")
                    try:
                        request("/healthz")
                        break
                    except (OSError, urllib.error.URLError):
                        time.sleep(.1)
                else:
                    raise RuntimeError("gateway startup timeout")
                require(request("/healthz")[0] == b"ok\n", "healthz golden")
                request("/v1/models",want=401)
                models=json.loads(request("/v1/models",token=token)[0])
                require(models["object"]=="list" and any(m["id"]=="chat" for m in models["data"]), "models contract")
                request("/v1/archway/capabilities?model=chat",token=token)
                request("/admin/api/providers",want=401)
                request("/admin/api/providers",token=admin)
                msg={"model":"chat","messages":[{"role":"user","content":"Reply with OK."}],"max_tokens":16}
                result,headers=request("/v1/chat/completions",msg,token)
                require(headers.get("X-Archway-Target")=="local/"+model,"routing target")
                require("choices" in json.loads(result),"chat schema")
                stream,_=request("/v1/chat/completions",{**msg,"stream":True},token)
                require(b"data:" in stream and b"[DONE]" in stream,"chat terminal")
                request("/v1/chat/completions",{**msg,"model":"blocked/model"},token,want=403)
                if not args.runtime_base:
                    require(result==CHAT and stream==STREAM,"chat exact passthrough golden")
                    require(request("/v1/responses",{"model":"chat","input":"hello"},token)[0]==RESPONSES,"Responses golden")
                    require(request("/v1/embeddings",{"model":"chat","input":"hello"},token)[0]==EMBED,"Embeddings golden")
                    translated=json.loads(request("/v1/messages",msg,token)[0])
                    require(translated["type"]=="message" and translated["content"][0]["text"]=="OK","Messages golden")
                    ts,_=request("/v1/messages",{**msg,"stream":True},token)
                    require(b"event: message_stop" in ts and b"event: error" not in ts,"Messages stream golden")
                    require(json.loads(request("/v1/messages/count_tokens",msg,token)[0])["input_tokens"]>0,"count tokens golden")
                require("TOTAL" in cli("stats","-config",cfg), "CLI stats")
                require("ok" in cli("ping","-config",cfg,"-combo","chat"), "CLI ping")
                cli("keys","revoke","-config",cfg,key_id)
                request("/v1/models",token=token,want=401)
        finally:
            if proc:
                if args.docker_image:
                    subprocess.run(["docker","rm","-f",name],capture_output=True,timeout=30)
                proc.terminate()
                try:
                    proc.wait(timeout=20)
                except subprocess.TimeoutExpired:
                    proc.kill()
                    proc.wait(timeout=5)
            if fixture:
                fixture.shutdown()
                fixture.server_close()
    print("PASS: " + ("live local-runtime chat, streaming and network policy" if args.runtime_base else "offline API and CLI golden contracts; local-only routing and cloud denial"))


if __name__ == "__main__":
    parser=argparse.ArgumentParser(description=__doc__)
    group=parser.add_mutually_exclusive_group(required=True)
    group.add_argument("--binary")
    group.add_argument("--docker-image")
    parser.add_argument("--runtime-base")
    parser.add_argument("--runtime-model")
    smoke(parser.parse_args())

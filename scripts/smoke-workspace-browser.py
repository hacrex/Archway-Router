#!/usr/bin/env python3
"""Browser smoke for a compiled gateway and workspace using synthetic local data."""
import argparse, base64, json, os, re, socket, subprocess, tempfile, threading, time, urllib.request, struct, zlib
from pathlib import Path
from http.server import BaseHTTPRequestHandler,ThreadingHTTPServer
from playwright.sync_api import sync_playwright,expect
class UP(BaseHTTPRequestHandler):
 productivity_calls=0
 vision_calls=0

 def do_GET(self):
  if self.path.endswith('/models'):
   b=json.dumps({"object":"list","data":[{"id":"mock-model","object":"model"}]}).encode()
   self.send_response(200);self.send_header("Content-Type","application/json");self.send_header("Content-Length",str(len(b)));self.end_headers();self.wfile.write(b)
  else:self.send_error(404)
 def do_POST(self):
  n=int(self.headers.get("Content-Length",0));data=json.loads(self.rfile.read(n))
  if not data.get("stream"):
   UP.productivity_calls+=1
   content=data["messages"][1]["content"]
   if isinstance(content,list):
    assert content[1]["image_url"]["url"].startswith("data:image/png;base64,");UP.vision_calls+=1
   b=json.dumps({"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"Productivity <safe>"}}]}).encode()
   self.send_response(200);self.send_header("Content-Type","application/json");self.send_header("Content-Length",str(len(b)));self.end_headers();self.wfile.write(b);return
  assert data.get("stream")
  self.send_response(200);self.send_header("Content-Type","text/event-stream");self.end_headers()
  for content in ["Hello ","<safe>"]:
   self.wfile.write(("data: "+json.dumps({"choices":[{"delta":{"content":content}}]})+"\n\n").encode());self.wfile.flush()
  self.wfile.write(b"data: [DONE]\n\n");self.wfile.flush()
 def log_message(self,*a):pass
def port():
 with socket.socket() as s:s.bind(('127.0.0.1',0));return s.getsockname()[1]
def wait(url):
 for _ in range(100):
  try:
   with urllib.request.urlopen(url,timeout=.3):return
  except Exception:time.sleep(.1)
 raise RuntimeError("gateway did not start")
parser=argparse.ArgumentParser(description=__doc__)
parser.add_argument("--gateway",required=True,help="Path to compiled archway gateway")
parser.add_argument("--workspace",required=True,help="Path to compiled archway-desktop")
parser.add_argument("--browser",help="Optional Chromium executable path; otherwise use Playwright-managed Chromium")
parser.add_argument("--screenshots",type=Path,help="Optional output folder for synthetic validation screenshots")
args=parser.parse_args()
gateway=str(Path(args.gateway).resolve());workspace=str(Path(args.workspace).resolve());browser_path=str(Path(args.browser).resolve()) if args.browser else None
if args.screenshots:args.screenshots.mkdir(parents=True,exist_ok=True)
def screenshot(page,name):
 if args.screenshots:page.screenshot(path=str(args.screenshots/name))
up=ThreadingHTTPServer(("127.0.0.1",0),UP);threading.Thread(target=up.serve_forever,daemon=True).start()
procs=[]
with tempfile.TemporaryDirectory() as d:
 d=Path(d);gport=port();gurl=f"http://127.0.0.1:{gport}";p=d/"config.json";history=d/"history.json"
 p.write_text(json.dumps({"listen":f"127.0.0.1:{gport}","data_dir":str(d/"data"),"network_policy":"local_only","providers":[{"name":"fixture","execution":"local","base_url":f"http://127.0.0.1:{up.server_port}/v1"}],"combos":[{"name":"fixture-chat","strategy":"priority","targets":[{"provider":"fixture","model":"mock-model"}]}],"model_capabilities":{"fixture/mock-model":{"features":{"chat":"supported","streaming":"supported","vision":"supported"},"max_output_tokens":4096}}}))
 env=dict(os.environ,ARCHWAY_ADMIN_TOKEN="test-admin-token-long",ARCHWAY_MASTER_KEY=base64.b64encode(os.urandom(32)).decode())
 key=re.search(r"key: (\S+)",subprocess.check_output([gateway,"keys","create","-config",str(p),"-name","test"],env=env,text=True)).group(1)
 def desktop():
  pr=subprocess.Popen([workspace,"-gateway",gurl,"-history-file",str(history)],stdout=subprocess.PIPE,stderr=subprocess.PIPE,text=True);procs.append(pr)
  url=pr.stdout.readline().strip().split("workspace: ")[-1];assert url.startswith("http://");return pr,url
 try:
  procs.append(subprocess.Popen([gateway,"serve","-config",str(p)],env=env,stdout=subprocess.DEVNULL,stderr=subprocess.PIPE));wait(gurl+"/healthz")
  desk,url=desktop()
  with sync_playwright() as pw:
   browser=pw.chromium.launch(executable_path=browser_path,args=[])
   page=browser.new_page(accept_downloads=True,viewport={"width":1440,"height":950})
   errors=[];page.on("pageerror",lambda e: errors.append(str(e)));page.on("dialog",lambda dialog:dialog.accept())
   page.goto(url);expect(page.locator("#history-status")).to_have_text("Session only")
   page.click("#history-settings");page.fill("#history-pass","strong dedicated passphrase");page.fill("#history-repeat","strong dedicated passphrase");page.click("#history-unlock");expect(page.locator("#history-status")).to_have_text("Encrypted history saved",timeout=20000)
   page.click("#settings-nav");page.fill("#client-key",key);page.click("#connect-submit");expect(page.locator("#connection-state")).to_have_text("Gateway connected")
   page.click("#models-nav");expect(page.locator("#model-details")).to_contain_text("Local (declared)");expect(page.locator("#model-details")).to_contain_text("streaming: supported");page.fill("#max-tokens","128");page.click("#close-models")
   page.click("#productivity-nav");expect(page.locator("#productivity-template option")).to_have_count(5)
   page.select_option("#productivity-template","action-items");page.fill("#productivity-prompt","Private meeting notes");page.click("#productivity-run");expect(page.locator("#productivity-review")).to_have_value(re.compile("Private meeting notes"));page.click("#productivity-deny");expect(page.locator("#productivity-status")).to_have_text("Not sent.");assert UP.productivity_calls==0
   page.click("#productivity-run");expect(page.locator("#productivity-review")).to_have_value(re.compile("Private meeting notes"));assert UP.productivity_calls==0;page.click("#productivity-approve");expect(page.locator("#productivity-result")).to_have_value("Productivity <safe>");assert UP.productivity_calls==1;screenshot(page,"productivity-text.png")
   def chunk(name,data):return struct.pack(">I",len(data))+name+data+struct.pack(">I",zlib.crc32(name+data)&0xffffffff)
   img=b"\x89PNG\r\n\x1a\n"+chunk(b"IHDR",struct.pack(">IIBBBBB",1,1,8,2,0,0,0))+chunk(b"IDAT",zlib.compress(b"\0\xff\0\0"))+chunk(b"IEND",b"")
   page.select_option("#productivity-template","image-analysis");page.fill("#productivity-prompt","Inspect image");page.set_input_files("#productivity-image",{"name":"test.png","mimeType":"image/png","buffer":img});page.click("#productivity-run");expect(page.locator("#productivity-review")).to_have_value(re.compile("SHA-256:"));assert UP.productivity_calls==1;screenshot(page,"productivity-image-review.png");page.click("#productivity-approve");expect(page.locator("#productivity-result")).to_have_value("Productivity <safe>");assert UP.productivity_calls==2 and UP.vision_calls==1;screenshot(page,"productivity-image-result.png")
   page.click("#productivity-close");expect(page.locator("#productivity-result")).to_have_value("");assert "Private meeting notes" not in history.read_text()
   page.fill("#prompt","Private browser QA prompt");page.click("#send");expect(page.locator(".message-body").last).to_have_text("Hello <safe>");expect(page.locator("#history-status")).to_have_text("Encrypted history saved",timeout=20000);screenshot(page,"chat-workspace.png")
   page.click("#chat-actions");page.fill("#rename-chat","Renamed browser QA");page.locator("#rename-form button[type=submit]").click();expect(page.locator("#chat-title")).to_have_text("Renamed browser QA");expect(page.locator("#history-status")).to_have_text("Encrypted history saved",timeout=20000)
   assert "Private browser QA prompt" not in history.read_text();assert key not in history.read_text()
   page.fill("#history-search","nonexistent");expect(page.locator("#history")).to_have_text("No matching conversations.");page.fill("#history-search","Private browser");expect(page.locator("#history")).to_contain_text("Renamed browser QA");page.fill("#history-search","")
   page.click("#chat-actions")
   with page.expect_download() as dl:page.click("#export-chat")
   exported=json.loads(dl.value.path().read_text());assert exported["conversations"][0]["title"]=="Renamed browser QA";assert "Private meeting notes" not in json.dumps(exported) and "Productivity <safe>" not in json.dumps(exported)
   page.click('[data-close="chat-dialog"]')
   page.reload();expect(page.locator("#connection-state")).to_have_text("Disconnected");expect(page.locator("#chat-title")).to_have_text("New conversation")
   page.click("#history-settings");page.fill("#history-pass","wrong passphrase xyz");page.click("#history-unlock");expect(page.locator("#history-error")).to_contain_text("Incorrect passphrase");page.fill("#history-pass","strong dedicated passphrase");page.click("#history-unlock");expect(page.locator("#chat-title")).to_have_text("Renamed browser QA");expect(page.locator(".message-body").last).to_have_text("Hello <safe>")
   page.click("#settings-nav");page.fill("#client-key",key);page.click("#connect-submit");expect(page.locator("#connection-state")).to_have_text("Gateway connected")
   page.click("#models-nav");page.click("#providers-nav");page.fill("#admin-token","test-admin-token-long");page.locator("#admin-form button").click();expect(page.locator("#admin-status")).to_contain_text("encrypted key storage enabled")
   page.fill("#provider-name","new-local");page.fill("#provider-url",f"http://127.0.0.1:{up.server_port}/v1");page.select_option("#provider-execution","local");page.fill("#provider-key","test-provider-key-secret");page.click("#provider-save");expect(page.locator("#admin-status")).to_contain_text("Provider saved")
   assert "test-provider-key-secret" not in (d/"data"/"managed.json").read_text()
   page.select_option("#route-provider","new-local");page.click("#catalog-load");expect(page.locator("#admin-status")).to_contain_text("models discovered");page.fill("#route-model","mock-model");page.fill("#route-name","new-local-chat");page.locator("#route-form button[type=submit]").click();expect(page.locator("#admin-status")).to_contain_text("Route created")
   page.click('[data-close="providers-dialog"]')
   page.click("#models-nav");page.click("#refresh-models");expect(page.locator("#model-list")).to_contain_text("new-local-chat");page.click("#close-models")
   page.click("#history-settings");page.click("#history-lock");expect(page.locator("#history-status")).to_have_text("History locked");expect(page.locator("#chat-title")).to_have_text("New conversation")
   desk.terminate();desk.wait(timeout=5);desk,url=desktop();page.goto(url);page.click("#history-settings");page.fill("#history-pass","strong dedicated passphrase");page.click("#history-unlock");expect(page.locator("#chat-title")).to_have_text("Renamed browser QA")
   page.click("#chat-actions");page.click("#delete-chat");expect(page.locator("#history-status")).to_have_text("Encrypted history saved",timeout=20000);page.reload();page.click("#history-settings");page.fill("#history-pass","strong dedicated passphrase");page.click("#history-unlock");expect(page.locator("#history-count")).to_have_text("0");assert not errors,errors
   browser.close()
  print("PASS: real gateway + browser: encrypted save/reload/restart, wrong passphrase, search, rename, export, lock, delete, model capability/output limit, BYOK encrypted vault, catalog and create-only route, refreshed picker, reviewed text/image productivity, no JS errors")
 finally:
  for pr in procs:
   if pr.poll() is None:pr.terminate()
  for pr in procs:
   try:pr.wait(timeout=5)
   except:pr.kill()
  up.shutdown()

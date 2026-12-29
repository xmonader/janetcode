#!/usr/bin/env python3
"""A tiny language server for tests: every line containing ERR is an error,
every line containing WARN a warning. It also asks the client for
workspace/configuration after initialized, like gopls does."""
import json, os, re, sys, time, urllib.parse

def read():
    length = None
    while True:
        line = sys.stdin.buffer.readline()
        if not line:
            return None
        line = line.strip()
        if not line:
            break
        k, _, v = line.partition(b":")
        if k.strip().lower() == b"content-length":
            length = int(v)
    return json.loads(sys.stdin.buffer.read(length))

def send(msg):
    body = json.dumps(msg).encode()
    sys.stdout.buffer.write(b"Content-Length: %d\r\n\r\n" % len(body))
    sys.stdout.buffer.write(body)
    sys.stdout.buffer.flush()

def diagnose(uri, version, text):
    diags = []
    for i, line in enumerate(text.split("\n")):
        for word, sev in (("ERR", 1), ("WARN", 2)):
            if word in line:
                diags.append({"range": {"start": {"line": i, "character": line.index(word)}, "end": {"line": i, "character": line.index(word) + len(word)}},
                              "severity": sev, "source": "fake", "message": "found " + word})
    params = {"uri": uri, "diagnostics": diags}
    if version is not None:
        params["version"] = version
    send({"jsonrpc": "2.0", "method": "textDocument/publishDiagnostics", "params": params})

no_version = "--no-version" in sys.argv

# --garbage-after-open corrupts the stream after the first didOpen and then
# keeps running, standing in for a server that writes something that is not
# LSP onto stdout (a panic, a stray print) without exiting.
garbage_after_open = "--garbage-after-open" in sys.argv

# --slow-init=SECONDS holds the initialize answer back, standing in for a
# cold rust-analyzer indexing a large tree.
slow_init = 0.0
for arg in sys.argv[1:]:
    if arg.startswith("--slow-init="):
        slow_init = float(arg[len("--slow-init="):])

# --child=PATH forks a long-lived grandchild and records its pid, standing
# in for the workers a real server starts. It only dies with the group.
for arg in sys.argv[1:]:
    if arg.startswith("--child="):
        import subprocess
        kid = subprocess.Popen(["sleep", "100"])
        with open(arg[len("--child="):], "w") as f:
            f.write(str(kid.pid))
# --pull advertises diagnosticProvider and answers textDocument/diagnostic
# without ever pushing; --watch registers a **/*.foo file watcher; --hang
# stops answering after initialize; --log=PATH appends every method the
# client sends (and the uris of didOpen / watched changes) to PATH.
pull = "--pull" in sys.argv
watch = "--watch" in sys.argv
hang = "--hang" in sys.argv
logpath = None
for arg in sys.argv[1:]:
    if arg.startswith("--log="):
        logpath = arg[len("--log="):]
# --rename advertises renameProvider and renames whole words in every
# *.foo file under the root, answering with documentChanges; --changes
# answers with the changes map instead; --rename-reply=PATH returns the
# JSON in PATH as the rename result, with ROOT replaced by the root's URI.
rename = "--rename" in sys.argv
use_changes = "--changes" in sys.argv
reply_path = None
for arg in sys.argv[1:]:
    if arg.startswith("--rename-reply="):
        reply_path = arg[len("--rename-reply="):]
root_uri = ""
docs = {}
versions = {}

def word_at(uri, pos):
    line = docs.get(uri, "").split("\n")[pos["line"]]
    for m in re.finditer(r"\w+", line):
        a, b = units(line[:m.start()]), units(line[:m.end()])
        if a <= pos["character"] < b:
            return m.group(0), {"start": {"line": pos["line"], "character": a}, "end": {"line": pos["line"], "character": b}}
    return None, None

def units(s):
    return len(s.encode("utf-16-le")) // 2

def rename_edits(word, new):
    root = urllib.parse.unquote(root_uri[len("file://"):])
    windows = os.name == "nt"
    if windows:
        root = root[1:]  # /C:/x
    out = {}
    for dirpath, _, names in os.walk(root):
        for name in sorted(names):
            if not name.endswith(".foo"):
                continue
            path = os.path.join(dirpath, name)
            uri = "file://" + ("/" + urllib.parse.quote(path.replace("\\", "/"), safe="/:") if windows else urllib.parse.quote(path))
            text = docs.get(uri)
            if text is None:
                with open(os.path.join(dirpath, name), encoding="utf-8", newline="") as f:
                    text = f.read()
            edits = []
            for i, line in enumerate(text.split("\n")):
                for m in re.finditer(r"\b%s\b" % re.escape(word), line):
                    edits.append({"range": {"start": {"line": i, "character": units(line[:m.start()])}, "end": {"line": i, "character": units(line[:m.end()])}}, "newText": new})
            if edits:
                out[uri] = edits
    return out

def log(line):
    if logpath:
        with open(logpath, "a") as f:
            f.write(line + "\n")

while True:
    msg = read()
    if msg is None:
        break
    method = msg.get("method")
    if method:
        log(method)
    if hang and method not in ("initialize", "initialized", "shutdown", "exit"):
        continue
    if method == "initialize":
        if slow_init:
            time.sleep(slow_init)
        caps = {"textDocumentSync": 1}
        if pull:
            caps["diagnosticProvider"] = {"interFileDependencies": False, "workspaceDiagnostics": False}
        if rename or reply_path:
            caps["renameProvider"] = {"prepareProvider": True}
        root_uri = msg["params"]["rootUri"]
        send({"jsonrpc": "2.0", "id": msg["id"], "result": {"capabilities": caps}})
    elif method == "textDocument/prepareRename":
        p = msg["params"]
        _, rng = word_at(p["textDocument"]["uri"], p["position"])
        send({"jsonrpc": "2.0", "id": msg["id"], "result": rng})
    elif method == "textDocument/rename":
        p = msg["params"]
        if reply_path:
            with open(reply_path) as f:
                result = json.loads(f.read().replace("ROOT", root_uri))
        else:
            word, _ = word_at(p["textDocument"]["uri"], p["position"])
            if p["newName"] == "conflict":
                send({"jsonrpc": "2.0", "id": msg["id"], "error": {"code": -32602, "message": "renaming would conflict"}})
                continue
            changes = rename_edits(word, p["newName"])
            if use_changes:
                result = {"changes": changes}
            else:
                result = {"documentChanges": [{"textDocument": {"uri": u, "version": versions.get(u)}, "edits": e} for u, e in changes.items()]}
        send({"jsonrpc": "2.0", "id": msg["id"], "result": result})
    elif method == "textDocument/didClose":
        docs.pop(msg["params"]["textDocument"]["uri"], None)
        versions.pop(msg["params"]["textDocument"]["uri"], None)
    elif method == "workspace/didChangeWatchedFiles":
        for ch in msg["params"]["changes"]:
            log("watched %d %s" % (ch["type"], ch["uri"]))
    elif method == "textDocument/diagnostic":
        uri = msg["params"]["textDocument"]["uri"]
        text = docs.get(uri, "")
        items = []
        for i, line in enumerate(text.split("\n")):
            if "ERR" in line:
                items.append({"range": {"start": {"line": i, "character": line.index("ERR")}, "end": {"line": i, "character": line.index("ERR") + 3}},
                              "severity": 1, "source": "fake", "message": "found ERR"})
        send({"jsonrpc": "2.0", "id": msg["id"], "result": {"kind": "full", "items": items}})
    elif method == "initialized":
        if watch:
            send({"jsonrpc": "2.0", "id": 98, "method": "client/registerCapability", "params": {"registrations": [
                {"id": "w1", "method": "workspace/didChangeWatchedFiles", "registerOptions": {"watchers": [{"globPattern": "**/*.foo"}]}}]}})
        send({"jsonrpc": "2.0", "id": 99, "method": "workspace/configuration", "params": {"items": [{"section": "fake"}]}})
        send({"jsonrpc": "2.0", "method": "window/logMessage", "params": {"type": 1, "message": "fake server error log"}})
    elif method == "textDocument/didOpen":
        td = msg["params"]["textDocument"]
        docs[td["uri"]] = td["text"]
        versions[td["uri"]] = td["version"]
        log("open " + td["uri"])
        if pull:
            continue
        diagnose(td["uri"], None if no_version else td["version"], td["text"])
        if garbage_after_open:
            sys.stdout.buffer.write(b"Not-An-LSP-Header: 1\r\n\r\n")
            sys.stdout.buffer.flush()
            while True:
                time.sleep(3600)
    elif method == "textDocument/didChange":
        td = msg["params"]["textDocument"]
        docs[td["uri"]] = msg["params"]["contentChanges"][-1]["text"]
        versions[td["uri"]] = td["version"]
        if pull:
            continue
        diagnose(td["uri"], None if no_version else td["version"], msg["params"]["contentChanges"][-1]["text"])
    elif method == "shutdown":
        send({"jsonrpc": "2.0", "id": msg["id"], "result": None})
    elif method == "exit":
        break
    elif "id" in msg and method is None:
        pass  # response to our configuration request

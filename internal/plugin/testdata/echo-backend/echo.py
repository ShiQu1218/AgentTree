import json
import sys

for line in sys.stdin:
    msg = json.loads(line)
    params = msg.get("params", {})
    if msg.get("method") == "node.resolve":
        result = {"outputs": {"echo": "python"}, "status": {"state": "ok"}}
    elif msg.get("method") == "node.call":
        node_id = params["node"]["id"]
        print(json.dumps({"jsonrpc": "2.0", "method": "host.log", "params": {"id": node_id, "line": "python log"}}), flush=True)
        print(json.dumps({"jsonrpc": "2.0", "method": "host.emit", "params": {"id": node_id, "outputs": {"echo": "python emitted"}, "status": {"state": "ok"}}}), flush=True)
        result = params.get("args")
    else:
        continue
    print(json.dumps({"jsonrpc": "2.0", "id": msg["id"], "result": result}), flush=True)

#!/usr/bin/env python3
"""Minimal QMP client: qmp.py <socket> <command> [json-arguments] | qmp.py <socket> hmp '<monitor command>'
Prints every message exchanged (-> sent, <- received) so a transcript can be kept."""
import json, socket, sys, time

def main():
    path, cmd = sys.argv[1], sys.argv[2]
    s = socket.socket(socket.AF_UNIX)
    s.connect(path)
    f = s.makefile("rw")
    def recv():
        line = f.readline()
        if not line:
            raise SystemExit("connection closed")
        msg = json.loads(line)
        print("<-", json.dumps(msg), flush=True)
        return msg
    def send(obj):
        print("->", json.dumps(obj), flush=True)
        f.write(json.dumps(obj) + "\n"); f.flush()
        while True:
            m = recv()
            if "return" in m or "error" in m:
                return m
    recv()  # greeting
    send({"execute": "qmp_capabilities"})
    if cmd == "hmp":
        r = send({"execute": "human-monitor-command", "arguments": {"command-line": sys.argv[3]}})
        if "return" in r:
            print(r["return"], end="")
    else:
        args = json.loads(sys.argv[3]) if len(sys.argv) > 3 else {}
        r = send({"execute": cmd, "arguments": args} if args else {"execute": cmd})
        # collect events for a moment (DEVICE_DELETED arrives asynchronously)
        wait = float(sys.argv[4]) if len(sys.argv) > 4 else 0
        s.settimeout(wait if wait > 0 else 0.01)
        end = time.time() + wait
        while time.time() < end:
            try:
                recv()
            except OSError:
                break
    sys.exit(0 if "return" in r else 1)

main()

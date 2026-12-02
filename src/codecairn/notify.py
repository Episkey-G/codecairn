"""桌面通知。目前只有 macOS（osascript）；其他平台打印到 stderr，不报错。"""
import json
import subprocess
import sys


def notify(title, message):
    if sys.platform == "darwin":
        script = "display notification %s with title %s" % (json.dumps(message), json.dumps(title))
        try:
            subprocess.run(["osascript", "-e", script], capture_output=True, timeout=10)
            return
        except (OSError, subprocess.TimeoutExpired):
            pass
    print("[%s] %s" % (title, message), file=sys.stderr)

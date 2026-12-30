"""Run InfraWatch against a controlled loopback HTTP fixture."""

import argparse
from contextlib import ExitStack
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
from pathlib import Path
import socket
import subprocess
from threading import Event, Thread
import time
from urllib.error import URLError
from urllib.request import ProxyHandler, build_opener


def verify(binary):
    fail = Event()

    class Fixture(BaseHTTPRequestHandler):
        def do_GET(self):
            self.send_response(503 if fail.is_set() else 200)
            self.send_header("Content-Length", "0")
            self.end_headers()

        def log_message(self, *_):
            pass

    with ExitStack() as stack:
        target = stack.enter_context(ThreadingHTTPServer(("127.0.0.1", 0), Fixture))
        Thread(target=target.serve_forever, daemon=True).start()
        stack.callback(target.shutdown)

        with socket.socket() as available:
            available.bind(("127.0.0.1", 0))
            port = available.getsockname()[1]
        api_address = f"127.0.0.1:{port}"
        process = subprocess.Popen(
            [binary, "-listen", api_address, "-target", f"http://127.0.0.1:{target.server_port}/",
             "-interval", "150ms", "-failures", "2"],
        )

        def stop():
            if process.poll() is None:
                process.terminate()
                try:
                    process.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    process.kill()
                    process.wait(timeout=5)

        stack.callback(stop)
        opener = build_opener(ProxyHandler({}))

        def get(path):
            with opener.open(f"http://{api_address}{path}", timeout=2) as response:
                return response.read()

        def wait_for(check, description):
            deadline = time.monotonic() + 8
            while time.monotonic() < deadline:
                if process.poll() is not None:
                    raise RuntimeError(f"InfraWatch stopped with code {process.returncode}")
                try:
                    status = json.loads(get("/api/v1/status"))
                    if check(status):
                        return status
                except URLError:
                    pass
                time.sleep(0.1)
            raise AssertionError(f"Timed out waiting for {description}")

        wait_for(
            lambda state: state["latest"]["probe"] == "up"
            and state["latest"]["cpuUsageRatio"] is not None
            and state["latest"]["memoryUsageRatio"] is not None,
            "a healthy HTTP probe and Linux metrics",
        )
        fail.set()
        failure = wait_for(
            lambda state: state["latest"].get("httpStatus") == 503
            and len(state["incidents"]) == 1
            and "resolvedAt" not in state["incidents"][0],
            "one incident after HTTP 503",
        )
        incident = failure["incidents"][0]
        fail.clear()
        recovered = wait_for(
            lambda state: state["latest"]["probe"] == "up"
            and len(state["incidents"]) == 1
            and "resolvedAt" in state["incidents"][0],
            "incident resolution on recovery",
        )["incidents"][0]
        if recovered["id"] != incident["id"]:
            raise AssertionError("Recovery must resolve the existing incident")
        metrics = get("/metrics").decode("ascii").splitlines()
        for value in ("infrawatch_target_up 1", "infrawatch_incident_open 0"):
            if value not in metrics:
                raise AssertionError(f"Missing metric after recovery: {value}")
        print("Verified live Linux metrics, HTTP 503 detection, one incident, and recovery.")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=lambda raw: Path(raw).resolve(strict=True))
    verify(parser.parse_args().binary)

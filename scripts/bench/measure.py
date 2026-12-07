#!/usr/bin/env python3
"""Measure local stdio transport, wire sizes and optional OCI archive sizes."""

import argparse
import gzip
import json
import math
import os
from pathlib import Path
import select
import statistics
import subprocess
import tarfile
import tempfile
import time


PROTOCOL_VERSION = "2025-11-25"


def compact(value):
    return json.dumps(value, separators=(",", ":"), ensure_ascii=False).encode()


class Session:
    def __init__(self, binary, config, env=None):
        self.proc = subprocess.Popen(
            [str(binary), "stdio", "-config", str(config)],
            stdin=subprocess.PIPE,
            stdout=subprocess.PIPE,
            stderr=subprocess.DEVNULL,
            env=env,
        )
        self.buffer = b""
        self.sequence = 0

    def __enter__(self):
        return self

    def __exit__(self, *_):
        self.proc.stdin.close()
        try:
            self.proc.wait(timeout=2)
        except subprocess.TimeoutExpired:
            self.proc.kill()
            self.proc.wait()
        self.proc.stdout.close()

    def send(self, method, params=None, *, notification=False):
        message = {"jsonrpc": "2.0", "method": method}
        if params is not None:
            message["params"] = params
        if not notification:
            self.sequence += 1
            message["id"] = self.sequence
        self.proc.stdin.write(compact(message) + b"\n")
        self.proc.stdin.flush()
        return message.get("id")

    def response(self):
        deadline = time.monotonic() + 10
        while b"\n" not in self.buffer:
            ready, _, _ = select.select([self.proc.stdout], [], [], max(0, deadline - time.monotonic()))
            if not ready:
                raise TimeoutError("stdio response took longer than 10 seconds")
            data = os.read(self.proc.stdout.fileno(), 65536)
            if not data:
                raise RuntimeError("MCP process closed stdout")
            self.buffer += data
        line, self.buffer = self.buffer.split(b"\n", 1)
        packet = json.loads(line)
        if "id" not in packet or "result" not in packet or packet["result"].get("isError"):
            raise RuntimeError("MCP request failed or emitted an unexpected packet")
        return packet, line

    def call(self, method, params=None):
        request_id = self.send(method, params)
        packet, line = self.response()
        if packet["id"] != request_id:
            raise RuntimeError("MCP response ID did not match the request")
        return packet["result"], line

    def initialize(self):
        result, _ = self.call("initialize", {
            "protocolVersion": PROTOCOL_VERSION,
            "capabilities": {},
            "clientInfo": {"name": "email-mcp-core-bench", "version": "1"},
        })
        if result["protocolVersion"] != PROTOCOL_VERSION:
            raise RuntimeError("Unexpected protocol revision")
        self.send("notifications/initialized", notification=True)

    def rss_bytes(self):
        status = Path(f"/proc/{self.proc.pid}/status").read_text()
        line = next(line for line in status.splitlines() if line.startswith("VmRSS:"))
        return int(line.split()[1]) * 1024


def wire_size(payload, encoder):
    result = {"bytes": len(payload)}
    if encoder:
        result["o200k_base"] = len(encoder.encode_ordinary(payload.decode()))
    return result


def distribution(values):
    values = sorted(values)
    return {
        "p50": round(statistics.median(values), 3),
        "p95": round(values[math.ceil(0.95 * len(values)) - 1], 3),
        "n": len(values),
    }


def round_trip(session, requests, concurrency, params):
    started = time.perf_counter_ns()
    latency_ms = []
    for batch_start in range(0, requests, concurrency):
        active = {}
        for _ in range(min(concurrency, requests - batch_start)):
            sent_at = time.perf_counter_ns()
            active[session.send("tools/call", params)] = sent_at
        while active:
            packet, _ = session.response()
            latency_ms.append((time.perf_counter_ns() - active.pop(packet["id"])) / 1e6)
    duration = (time.perf_counter_ns() - started) / 1e9
    return {"latency_ms": distribution(latency_ms), "requests_per_second": round(requests / duration)}


def write_fixture(path, allow_writes=False):
    account = {
        "id": "bench",
        "address": "bench@example.invalid",
        "imap": {
            "host": "imap.example.invalid",
            "port": 993,
            "tls": "tls",
            "username": "bench@example.invalid",
            "password_env": "EMAIL_MCP_BENCH_PASSWORD",
        },
    }
    if allow_writes:
        account["smtp"] = {**account["imap"], "host": "smtp.example.invalid", "port": 465}
        account["permissions"] = {"draft": True, "send": True, "update": True}
    fd = os.open(path, os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600)
    with os.fdopen(fd, "wb") as file:
        file.write(compact({"accounts": [account]}))
    os.environ["EMAIL_MCP_BENCH_PASSWORD"] = "synthetic-benchmark-value"


def run_benchmark(binary, config, repeats, requests, encoder):
    startup_ms = []
    memory_bytes = []
    for _ in range(repeats):
        started = time.perf_counter_ns()
        with Session(binary, config) as session:
            session.initialize()
            startup_ms.append((time.perf_counter_ns() - started) / 1e6)
            time.sleep(0.05)
            memory_bytes.append(session.rss_bytes())

    with Session(binary, config) as session:
        session.initialize()
        catalog, catalog_wire = session.call("tools/list")
        list_accounts = {"name": "list_accounts", "arguments": {}}
        _, list_accounts_wire = session.call("tools/call", list_accounts)
        return {
            "startup_ms": distribution(startup_ms),
            "idle_rss_bytes": distribution(memory_bytes),
            "binary_bytes": binary.stat().st_size,
            "tools": len(catalog["tools"]),
            "catalog_array": wire_size(compact(catalog["tools"]), encoder),
            "catalog_wire": wire_size(catalog_wire, encoder),
            "list_accounts_wire": wire_size(list_accounts_wire, encoder),
            "list_accounts_one_in_flight": round_trip(session, requests, 1, list_accounts),
            "list_accounts_eight_in_flight": round_trip(session, requests, 8, list_accounts),
        }


def measure_inbox(binary, fixture, directory, requests, encoder):
    with subprocess.Popen([str(fixture), str(directory)], stdout=subprocess.PIPE) as upstream:
        try:
            ready, _, _ = select.select([upstream.stdout], [], [], 5)
            if not ready or upstream.stdout.readline() != b"ready\n":
                raise RuntimeError("The synthetic IMAP server did not start")
            env = {**os.environ, "SSL_CERT_FILE": str(directory / "ca.pem")}
            with Session(binary, directory / "config.json", env) as session:
                session.initialize()
                search = {"name": "search_emails", "arguments": {"subject": "Quarterly", "limit": 5}}
                search_result, _ = session.call("tools/call", search)
                messages = json.loads(search_result["content"][0]["text"])["messages"]
                if len(messages) != 5:
                    raise RuntimeError("The search fixture should yield five results")
                read = {"name": "read_email", "arguments": {"id": messages[0]["id"]}}
                measurements = {}
                for params in (search, read):
                    latency_ms = []
                    for _ in range(requests):
                        started = time.perf_counter_ns()
                        _, wire = session.call("tools/call", params)
                        latency_ms.append((time.perf_counter_ns() - started) / 1e6)
                    measurements[params["name"]] = {
                        "latency_ms": distribution(latency_ms),
                        "wire": wire_size(wire, encoder),
                    }
                measurements["search_four_in_flight"] = round_trip(session, requests, 4, search)
                return measurements
        finally:
            upstream.terminate()
            try:
                upstream.wait(timeout=2)
            except subprocess.TimeoutExpired:
                upstream.kill()
                upstream.wait()


def image_sizes(path, arch):
    with tarfile.open(path) as archive:
        def load_json(name):
            with archive.extractfile(name) as file:
                return json.load(file)

        def blob_path(digest):
            algorithm, value = digest.split(":")
            return f"blobs/{algorithm}/{value}"

        descriptors = load_json("index.json")["manifests"]
        while True:
            descriptor = next((
                d for d in descriptors if d.get("platform", {}).get("architecture") == arch
            ), None)
            if descriptor is None and len(descriptors) == 1:
                descriptor = descriptors[0]
            if descriptor is None:
                raise RuntimeError(f"No {arch} image manifest in the OCI archive")
            manifest = load_json(blob_path(descriptor["digest"]))
            if "manifests" not in manifest:
                break
            descriptors = manifest["manifests"]
        layers = manifest["layers"]
        unpacked = 0
        for layer in layers:
            with archive.extractfile(blob_path(layer["digest"])) as blob:
                if layer["mediaType"].endswith(("+gzip", ".gzip")):
                    with gzip.GzipFile(fileobj=blob) as source:
                        unpacked += sum(len(chunk) for chunk in iter(lambda: source.read(1 << 20), b""))
                elif layer["mediaType"].endswith(".tar"):
                    unpacked += layer["size"]
                else:
                    raise RuntimeError(f"Unrecognized layer type: {layer['mediaType']}")
        return {"arch": arch, "compressed_layer_bytes": sum(layer["size"] for layer in layers),
                "uncompressed_layer_bytes": unpacked}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    parser.add_argument("--repeats", type=int, default=30)
    parser.add_argument("--requests", type=int, default=500)
    parser.add_argument("--tokens", action="store_true", help="Estimate tokens with the optional tiktoken package")
    parser.add_argument("--fixture", type=Path, help="Local IMAP fixture executable from scripts/bench/fixture")
    parser.add_argument("--mail-requests", type=int, default=100)
    parser.add_argument("--oci-archive", type=Path)
    parser.add_argument("--arch", default="amd64", help="OCI architecture to inspect")
    args = parser.parse_args()
    if min(args.repeats, args.requests, args.mail_requests) < 1:
        parser.error("--repeats, --requests and --mail-requests must be positive")
    encoder = None
    if args.tokens:
        import tiktoken

        encoder = tiktoken.get_encoding("o200k_base")
    binary = args.binary.resolve()
    with tempfile.TemporaryDirectory() as temporary:
        config = Path(temporary) / "config.json"
        write_fixture(config, allow_writes=True)
        result = run_benchmark(binary, config, args.repeats, args.requests, encoder)
        read_only_config = Path(temporary) / "read-only.json"
        write_fixture(read_only_config)
        with Session(binary, read_only_config) as session:
            session.initialize()
            catalog, catalog_wire = session.call("tools/list")
            result["read_only_catalog"] = {
                "tools": len(catalog["tools"]),
                "array": wire_size(compact(catalog["tools"]), encoder),
                "wire": wire_size(catalog_wire, encoder),
            }
    if args.fixture:
        with tempfile.TemporaryDirectory() as temporary:
            result["mcp_local_imap"] = measure_inbox(
                binary, args.fixture.resolve(), Path(temporary), args.mail_requests, encoder
            )
    if args.oci_archive:
        result["oci"] = image_sizes(args.oci_archive, args.arch)
    print(json.dumps(result, indent=2))


if __name__ == "__main__":
    main()

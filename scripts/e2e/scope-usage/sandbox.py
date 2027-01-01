"""Run the scope suite on a NEW schema-only clone. Never reseed the source."""
import argparse
import contextlib
import os
import secrets
import socket
import subprocess
import sys
import time
import urllib.error
import urllib.request
from pathlib import Path

from local_db import simulation_source
import startup_migrations

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[2]
TIERS = HERE.parent / "three-tier-simulation"
ADMIN = HERE.parent / "org-user-quota-simulation"
sys.path.insert(0, str(TIERS))
# Keep the mock secrets independent of any developer shell configuration.
os.environ["SIM_SECRET_KEY"] = secrets.token_hex(16)
import seed_fixtures as fixtures  # noqa: E402


allocated = set()


def source_ledger(src, env=None):
    """Read the source database's migration ledger as (version, description) pairs.

    The source is the database the sandbox clones. Its ledger says which
    migrations it has already applied; the replay list is derived from it.
    A source with no ledger table at all yields an empty list, which the
    caller treats as "nothing proven applied" (and refuses to run on).
    """
    result = subprocess.run(
        ["psql", "-X", "-At", "-F", "\t",
         "-c", "SELECT version, description FROM public.schema_migrations",
         src.geturl()],
        check=True, capture_output=True, text=True, env=env)
    rows = []
    for line in result.stdout.splitlines():
        if "\t" not in line:
            continue
        version, description = line.split("\t", 1)
        rows.append((version.strip(), description.strip()))
    return rows


def port():
    for _ in range(100):
        with socket.socket() as sock:
            sock.bind(("127.0.0.1", 0))
            candidate = sock.getsockname()[1]
        if candidate not in allocated:
            allocated.add(candidate)
            return candidate
    raise RuntimeError("Could not allocate distinct fixture ports")


def ready(proc, host):
    last = None
    for _ in range(240):
        if proc.poll() is not None:
            raise RuntimeError("A fixture process terminated. Inspect its log.")
        try:
            if isinstance(host, int):
                with socket.create_connection(("127.0.0.1", host), 1):
                    return
            with urllib.request.urlopen(host, timeout=2) as response:
                if response.status == 200 and proc.poll() is None:
                    return
        except OSError as exc:
            last = exc
        time.sleep(.5)
    raise RuntimeError(f"Not ready: {host}, {last}")


@contextlib.contextmanager
def server(log, command, env, cwd=ROOT):
    with log.open("w") as stream:
        proc = subprocess.Popen(command, cwd=cwd, env=env, stdout=stream, stderr=subprocess.STDOUT)
        try:
            yield proc
        finally:
            if proc.poll() is None:
                proc.terminate()
                try:
                    proc.wait(timeout=25)
                except subprocess.TimeoutExpired:
                    proc.kill()
                    proc.wait()


@contextlib.contextmanager
def database(env, out):
    src = simulation_source(os.environ["SIM_DB_URL"])
    name = "llmgw_scope_qa_" + secrets.token_hex(6) + "_test"
    url = src._replace(path="/" + name).geturl()
    maintenance = src._replace(path="/postgres").geturl()
    schema = out / "schema.sql"
    subprocess.run(["pg_dump", "--schema-only", "--no-owner", "--no-privileges",
                    "-f", schema, src.geturl()], check=True, env=env)
    subprocess.run(["createdb", "--maintenance-db", maintenance, name], check=True, env=env)
    try:
        def load(*args):
            with (out / "init.log").open("a") as log:
                subprocess.run(["psql", "-X", "-v", "ON_ERROR_STOP=1", url, *args],
                               check=True, env=env, stdout=log, stderr=subprocess.STDOUT)
        # The dump has thousands of DDL statements. Commit the empty schema
        # once, then let each numbered migration use its own transaction.
        load("--single-transaction", "-f", schema)
        # Replay the startup migrations the source database has not applied yet.
        # The list is DERIVED from the installer's manifest
        # (sql/schema/installed_startup_migrations.tsv) against the source's own
        # ledger, so a newly registered startup migration reaches the sandbox
        # without anyone editing this file. It used to be a hand-written
        # enumeration, which failed silently once (1019 was missing and the
        # protocols suite died with "column mc.residency does not exist").
        # See startup_migrations.py for the derivation rule and its evidence.
        replay = startup_migrations.replay_list(source_ledger(src))
        if not replay:
            raise RuntimeError(
                "The source ledger proves no startup migration applied, so the "
                "replay list is empty. Refusing to run: the sandbox would "
                "exercise a schema the gateway was never tested against."
            )
        destructive = startup_migrations.destructive_entries(replay)
        if destructive:
            raise RuntimeError(
                "The derived replay list contains migrations that drop or "
                "rename a relation, which would damage the cloned schema: "
                + ", ".join(name for _, name in destructive)
            )
        load(*[arg for _, name in replay
                for arg in ("-f", str(ROOT / "sql/migrations/startup" / name))])
        # --schema-only omits singleton rows from 973 and 983j. Without the
        # lock row the live projection worker cannot claim a single batch.
        load("-c", """INSERT INTO request_metrics_projection_state(singleton) VALUES(true);
           INSERT INTO request_metrics_repair_state(singleton) VALUES(true);
           INSERT INTO tenants(code,name,status) VALUES('default','Local','active');
           INSERT INTO applications(id,code,display_name) VALUES(9,'default','Local');
           SELECT setval(pg_get_serial_sequence('applications','id'),9);""")
        yield url
    finally:
        subprocess.run(["dropdb", "--maintenance-db", maintenance, name], check=True, env=env)


def main():
    os.umask(0o077)
    parser = argparse.ArgumentParser()
    parser.add_argument("suite", choices=["tier", "admin", "funds", "scope", "members", "pressure",
                                          "wallet-pressure", "protocols", "access", "metering", "peers", "quota-alerts"])
    args = parser.parse_args()
    if not __debug__:
        raise RuntimeError("Assertions must be enabled")
    out = Path(os.environ["SCOPE_EVIDENCE"]).resolve()
    out.mkdir(mode=0o700, parents=True, exist_ok=False)
    gateway = Path(os.environ["SIM_GATEWAY_BIN"]).resolve(strict=True)
    env = {k: os.environ[k] for k in ("PATH", "HOME", "USER", "JAVA_HOME", "TMPDIR") if k in os.environ}
    env.update(NO_PROXY="localhost,127.0.0.1", HTTPS_PROXY="http://127.0.0.1:1",
               HTTP_PROXY="http://127.0.0.1:1", PYTHONDONTWRITEBYTECODE="1")
    with contextlib.ExitStack() as stack:
        db = stack.enter_context(database(env, out))

        def launch(name, cmd, settings=None, cwd=ROOT):
            return stack.enter_context(server(out / (name + ".log"), cmd, {**env, **(settings or {})}, cwd))

        redis = port()
        ready(launch("redis", ["redis-server", "--bind", "127.0.0.1", "--port", str(redis),
                                "--save", "", "--dir", out, "--appendonly", "no"]), redis)
        model = port()
        ready(launch("model", [sys.executable, TIERS / "mock_upstream.py", "--port", str(model)]), model)
        tools = port()
        ready(launch("mcp", [sys.executable, HERE / "mock_tools.py", "--port", str(tools)]), tools)
        # Only the newly-created, empty database is writable by this suite.
        seed = fixtures.build_seed_sql(model)
        if args.suite == "quota-alerts":
            seed += """INSERT INTO maas_settings(id,cents_per_credit) VALUES(1,1)
                       ON CONFLICT(id) DO UPDATE SET cents_per_credit=1;"""
        if args.suite == "protocols":
            # This suite sends 24 probes through one key, above the default 20 RPM.
            seed += "UPDATE api_keys SET rate_limit_rpm=120 WHERE owner_user='sim3t-a1';"
        if args.suite in ("protocols", "access", "metering"):
            seed += """
                UPDATE models_canonical SET modality='audio' WHERE canonical_name='sim3t-delta';
                UPDATE provider_models SET modality='audio' WHERE raw_model_name='sim3t-delta';"""
        with (out / "init.log").open("a") as log:
            subprocess.run(["psql", "-X", "-v", "ON_ERROR_STOP=1", db], input=seed,
                           text=True, check=True, env=env, stdout=log, stderr=subprocess.STDOUT)
        addr = f"127.0.0.1:{port()}"
        url = "http://" + addr
        ui = port()
        gateway_env = {
            # The dual-node suites run against a shared local database server.
            "GOMAXPROCS": "4", "LLM_GATEWAY_DB_MAX_CONNS": "10", "LLM_GATEWAY_DB_BOOT_RETRY_SECONDS": "100s",
            "LLM_GATEWAY_DATABASE_URL": db, "LLM_GATEWAY_REDIS_ADDR": f"127.0.0.1:{redis}",
            "LLM_GATEWAY_CORS_ORIGINS": f"http://127.0.0.1:{ui}",
            "LLM_GATEWAY_LISTEN": addr, "LLM_GATEWAY_SECRET_KEY": fixtures.SECRET_KEY,
            "LLM_GATEWAY_JWT_SECRET": secrets.token_hex(32), "LLM_GATEWAY_ADMIN_API_KEY": "sim3t-admin-token",
            "LLM_GATEWAY_SEED_ADMIN_PASSWORD": "sim3t-admin-pass", "LLM_GATEWAY_ENV": "development",
            "LLM_GATEWAY_SYSTEM_MONITOR_ENABLED": "false", "LLM_GATEWAY_ANOMALY_DETECTOR_ENABLED": "false",
            "LLM_GATEWAY_SESSIONS_V2_ENABLED": "true", "LLM_GATEWAY_SESSIONS_V2_SHADOW_WRITE": "true",
            "LLM_GATEWAY_METRICS_INTERVAL": "1s", "LLM_GATEWAY_BG_MODE": "data-plane", "LLM_GATEWAY_SITE_DOMAIN": "localhost",
            "URSM_V2_MODE": "off", "MCP_GATEWAY_STORE_FILE": str(out / "mcp.json"),
            "MCP_GATEWAY_ADMIN_TOKEN": secrets.token_hex(20), "LLM_GATEWAY_STATIC_DIR": str(ROOT / "web/dist"),
        }
        if args.suite == "quota-alerts":
            env["SIM_ALERT_PORT"] = str(port())
            gateway_env.update(LLM_GATEWAY_ALERT_ROUTER_ENABLED="true",
                               LLM_GATEWAY_ALERT_DEDUPE_WINDOW="5m",
                               LLM_GATEWAY_ALERT_WEBHOOK_URL="http://127.0.0.1:" + env["SIM_ALERT_PORT"] + "/alerts")
        go = launch("gateway", [gateway], gateway_env, out)
        ready(go, url + "/healthz")
        env.update(SIM_GATEWAY_URL=url, SIM_SECRET_KEY=fixtures.SECRET_KEY, SIM_DB_URL=db, SIM_RESULT_JSON=str(out / "simulation.json"),
                   LEDGER_RESULT_JSON=str(out / "ledger.json"), SCOPE_EVIDENCE=str(out),
                   SIM_MOCK_PORT=str(model), SIM_TOOLS_PORT=str(tools), PYTHONPATH=f"{ADMIN}:{TIERS}")

        def test(path):
            subprocess.run([sys.executable, "-u", path], env=env, cwd=ROOT, check=True)

        if args.suite == "tier":
            test(TIERS / "run_simulation.py")
            test(TIERS / "run_ledger_verification.py")
        elif args.suite in ("pressure", "wallet-pressure", "peers"):
            peer_port = port()
            peer_dir = out / "peer"
            peer_dir.mkdir()
            peer_addr = f"127.0.0.1:{peer_port}"
            peer = launch("peer-gateway", [gateway], {
                **gateway_env, "LLM_GATEWAY_LISTEN": peer_addr,
                # The first node has run startup DDL. As in multi-replica
                # deployments, the peer verifies the catalog without rerunning it.
                "LLM_GATEWAY_DB_MIGRATIONS_MODE": "off",
                "MCP_GATEWAY_STORE_FILE": str(peer_dir / "mcp.json"),
            }, peer_dir)
            ready(peer, f"http://{peer_addr}/healthz")
            env["SIM_PEER_PORT"] = str(peer_port)
            env["SIM_PRESSURE_MODE"] = args.suite
            test(HERE / ("peers.py" if args.suite == "peers" else "pressure.py"))
        elif args.suite == "quota-alerts":
            test(HERE / "quota_alerts.py")
        elif args.suite == "funds":
            test(HERE / "funds.py")
        elif args.suite in ("protocols", "access", "metering"):
            test(HERE / (args.suite + ".py"))
        elif args.suite == "admin":
            test(ADMIN / "run_simulation.py")
        else:
            vite = launch("vite", ["node", "node_modules/vite/bin/vite.js", "--host", "127.0.0.1",
                                   "--port", str(ui), "--strictPort"],
                          {"GATEWAY_API_TARGET": url, "GATEWAY_ASSUME_ACTIVATED": "1"}, ROOT / "web")
            env["SCOPE_UI"] = f"http://127.0.0.1:{ui}"
            ready(vite, env["SCOPE_UI"])
            if args.suite == "members":
                test(HERE / "members.py")
                return
            test(HERE / "exercise.py")
            test(HERE / "verify_reports.py")


if __name__ == "__main__":
    main()

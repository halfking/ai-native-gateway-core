#!/usr/bin/env python3
"""Run the full ursmcheck suite against disposable PostgreSQL 17 instances.

Run from a full clone with origin/main. Tests cover HEAD plus staged changes.
Requires Python 3.9+, Go, local Docker with postgres:17, PostgreSQL 17 server
tools (PG17_BIN if outside PATH) and pg_stat_statements. No external DSN used.
"""
import json
import os
import shutil
import signal
import subprocess
import sys
import tempfile
import time
from collections import deque
from contextlib import ExitStack
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
REQUIRED = set("""
TestCensusSendsExecutableSQL
TestW4OpRegistry_Regenerate
TestLiveDbHasReconciliationWriteShape
TestLivePgSlowQueryObservabilityIsActuallyUsable
TestSection14360ToastChunkIsFull
TestSection14397TodayLegPredicateIsEquivalentOnRealDB
TestSection14397PatrolVerdictUnchangedAfterPushdown
TestSection14397TodayLegScansOnlyTodaysPartition
TestSection14398LastActiveAtIsNotAProxyForLastRequestAt
TestSection14398SessionTaskIDSourceIsNotInterchangeable
""".split())


def verdict(lines, expected=REQUIRED):
    passed, bad, complete = set(), set(), False
    recent = deque(maxlen=12)
    for line in lines:
        event = json.loads(line)
        action, test = event["Action"], event.get("Test", "")
        if action == "output":
            recent.append(event["Output"])
        if action in ("skip", "fail"):
            print("".join(recent), file=sys.stderr)
            bad.add(test or "package")
        if action == "pass":
            if not test:
                complete = True
            elif "/" not in test:
                passed.add(test)
                if test in REQUIRED or len(passed) % 100 == 0:
                    print(f"PASS {len(passed)} {test}", flush=True)
    missing = expected - passed
    if bad or passed != expected or not complete:
        raise RuntimeError(f"skip/fail={sorted(bad)} missing={sorted(missing)[:15]} extra={sorted(passed - expected)[:15]} package_pass={complete}")
    return len(passed)


def pg_bin():
    explicit = os.getenv("PG17_BIN")
    paths = [explicit] if explicit else ("/opt/homebrew/opt/postgresql@17/bin",
                 "/usr/local/opt/postgresql@17/bin", "/usr/lib/postgresql/17/bin",
                 os.path.dirname(shutil.which("initdb") or ""))
    for path in paths:
        if path and all(os.access(Path(path) / tool, os.X_OK)
                        for tool in ("postgres", "initdb", "pg_ctl", "psql")):
            return str(Path(path).resolve())
    raise RuntimeError("Set PG17_BIN to the PostgreSQL 17 bin directory")


def local_docker(host):
    if not host.startswith("unix:///"):
        raise RuntimeError("Local Docker Unix socket required; check docker context inspect")
    return host


def run(tmp, cleanup):
    if sys.version_info < (3, 9):
        raise RuntimeError("Python 3.9+ required")
    for tool in ("git", "go", "gofmt", "docker", "bash", "make"):
        if not shutil.which(tool):
            raise RuntimeError(f"Missing {tool} on PATH; see README.md (ursmcheck)")
    stage = "checking prerequisites"
    work, data = tmp / "repo", tmp / "pg"
    env = {k: os.environ[k] for k in ("HOME", "PATH", "USER", "LANG", "TMPDIR") if k in os.environ}
    pg = Path(pg_bin())
    env.update(PATH=str(pg) + ":" + env["PATH"], GOENV="off", GOWORK="off", GOTOOLCHAIN="local",
               GOCACHE=str(tmp / ".build-local/.gocache-ursmcheck"))

    def cmd(*args, cwd=ROOT, **kwargs):
        # Let startup finish writing ownership files before handling cancellation.
        try:
            result = subprocess.run(args, cwd=cwd, env=env, check=True, timeout=300,
                                    start_new_session=True, stdout=subprocess.PIPE, **kwargs)
        except (subprocess.CalledProcessError, subprocess.TimeoutExpired) as exc:
            if "stderr" in kwargs:  # container readiness retries
                raise
            context = "cleanup" if cleaning else stage
            rc = getattr(exc, "returncode", "timeout")
            raise RuntimeError(f"{context} ({args[0]}, exit={rc})") from None
        if cancelled and not cleaning:
            raise SystemExit(128 + cancelled)
        return result.stdout.strip()

    stage = "Go toolchain must satisfy go.mod; check go version and PATH"
    cmd("go", "list", "-m")
    stage = "checking PostgreSQL 17 and Docker context"
    if not cmd("postgres", "--version").startswith(b"postgres (PostgreSQL) 17."):
        raise RuntimeError("PostgreSQL 17 required")
    host = cmd("docker", "context", "inspect", "--format", "{{.Endpoints.docker.Host}}").decode()
    env["DOCKER_HOST"] = local_docker(host)
    stage = "Docker not reachable; check docker info and socket permissions"
    cmd("docker", "info")
    stage = "missing local image; run docker pull postgres:17"
    cmd("docker", "image", "inspect", "postgres:17")
    stage = "fetch full history and origin/main before running the gate"
    if cmd("git", "rev-parse", "--is-shallow-repository") != b"false":
        raise RuntimeError(stage)
    upstream = cmd("git", "rev-parse", "--verify", "refs/remotes/origin/main")
    stage = "unstaged tracked changes; review git diff and stage intended edits"
    cmd("git", "diff", "--exit-code", "--quiet")
    tree = cmd("git", "write-tree")
    head = cmd("git", "rev-parse", "HEAD")
    stage = "creating isolated Git snapshot"
    print(f"Testing index tree {tree.decode()} in {tmp}", flush=True)
    cmd("git", "clone", "--shared", "--no-checkout", "--quiet", str(ROOT), str(work))
    # CI carrier assertions inspect the real origin host, not a local clone path.
    origin = cmd("git", "remote", "get-url", "origin")
    if b"://" in origin:
        from urllib.parse import urlsplit
        remote = urlsplit(origin.decode())
        origin = f"{remote.scheme}://{remote.hostname}{remote.path}".encode()
    cmd("git", "remote", "set-url", "origin", origin, cwd=work)
    cmd("git", "update-ref", "refs/remotes/origin/main", upstream, cwd=work)
    cmd("git", "checkout", "--quiet", "--detach", head, cwd=work)
    # The shared clone can read the staged tree without copying caller files.
    cmd("git", "read-tree", "--reset", "-u", tree, cwd=work)
    if cmd("git", "write-tree", cwd=work) != tree:
        raise RuntimeError("snapshot differs from index")

    # Some Linux CI images run as root. Only the PG server needs a different uid.
    server = []
    socket_dir = tmp
    if os.geteuid() == 0:
        import pwd
        try:
            account = pwd.getpwnam("postgres")
        except KeyError:
            raise RuntimeError("Root worker needs the postgres system user") from None
        if not shutil.which("runuser"):
            raise RuntimeError("Root worker needs runuser (util-linux)")
        socket_dir = Path(cleanup.enter_context(tempfile.TemporaryDirectory(dir="/tmp", prefix="ursmpg-")))
        os.chown(socket_dir, account.pw_uid, account.pw_gid)
        data = socket_dir / "pg"
        server = ["runuser", "-u", "postgres", "--"]

    stage = "initializing private PostgreSQL 17"
    env.update(PGHOST=str(socket_dir), PGPORT="55934", PGUSER="postgres", PGDATABASE="postgres",
               TEST_DATABASE_URL=f"postgresql://postgres@/postgres?host={socket_dir}&port=55934&sslmode=disable")
    cmd(*server, pg / "initdb", "-D", data, "-U", "postgres", "-A", "trust",
        "-E", "UTF8", "--locale=C", cwd=socket_dir)

    def stop_pg():
        if (data / "postmaster.pid").exists():
            cmd(*server, pg / "pg_ctl", "-D", data, "-m", "fast", "-w", "stop", cwd=socket_dir)

    cleanup.callback(stop_pg)
    options = (f"-k {socket_dir} -p 55934 -c listen_addresses='' -c log_min_duration_statement=500 "
               "-c shared_preload_libraries=pg_stat_statements")
    stage = "starting PostgreSQL 17; check pg_stat_statements and PG17_BIN"
    log = socket_dir / "postgres.log"
    try:
        cmd(*server, pg / "pg_ctl", "-D", data, "-l", log, "-o", options, "-w", "start",
            cwd=socket_dir)
    except RuntimeError:
        if log.is_file():
            print(log.read_text(errors="replace")[-2048:], file=sys.stderr)
        raise
    psql = ["psql", "-X", "-v", "ON_ERROR_STOP=1"]
    stage = "creating pg_stat_statements; install PostgreSQL 17 contrib modules"
    cmd(*psql, "-c", "CREATE EXTENSION pg_stat_statements; CREATE TABLE schema_migrations "
        "(version text PRIMARY KEY, description text, applied_at timestamptz DEFAULT now())")
    for number in (536, 539, 545, 546, 548):
        candidates = [p for p in (work / "sql/migrations/startup").glob(f"{number}_*.sql")
                      if not p.name.endswith(".down.sql")]
        if len(candidates) != 1:
            raise RuntimeError(f"Migration {number}: expected one forward file, found {len(candidates)}")
        migration = candidates[0]
        stage = f"applying {migration.name}"
        cmd(*psql, "-f", migration)

    stage = "starting isolated postgres:17 container"
    cidfile = tmp / "cid"

    def remove_container():
        if cidfile.exists() and cidfile.read_text().strip():
            cmd("docker", "rm", "-fv", cidfile.read_text().strip())

    cleanup.callback(remove_container)
    cid = cmd("docker", "run", "-d", "--pull=never", "--network=none", "--cidfile", cidfile,
              "-e", "POSTGRES_HOST_AUTH_METHOD=trust", "postgres:17", "-c", "listen_addresses=").decode()
    if len(cid) != 64 or cid != cidfile.read_text().strip() or not all(c in "0123456789abcdef" for c in cid):
        raise RuntimeError("invalid Docker container ID")
    env["CENSUS_PG_CONTAINER"] = cid
    for _ in range(60):
        if cmd("docker", "inspect", "-f", "{{.State.Running}}", cid) != b"true":
            raise RuntimeError("PostgreSQL container exited")
        try:
            cmd("docker", "exec", cid, "grep", "-qx", "postgres", "/proc/1/comm",
                stderr=subprocess.DEVNULL)
            cmd("docker", "exec", cid, "psql", "-U", "postgres", "-c", "SELECT 1", stderr=subprocess.DEVNULL)
            break
        except subprocess.CalledProcessError:
            time.sleep(1)
    else:
        raise RuntimeError("PostgreSQL container not ready")

    print("Private PostgreSQL and container ready; starting ursmcheck", flush=True)
    # The compile gate starts its own 25-minute clock at process startup.
    # Give it a separate process and verify the exact union against go test -list.
    package = "./scripts/ursmcheck"
    names = execute(["go", "test", "-list", "^(Test|Example|Fuzz)", package], work, env)
    all_tests = {n for n in names.splitlines() if n.startswith(("Test", "Example", "Fuzz"))}
    compile_tests = {n for n in all_tests if n.startswith("TestCompileGate")}
    if not compile_tests or not REQUIRED <= all_tests:
        raise RuntimeError(f"incomplete test inventory: {sorted(REQUIRED - all_tests)}")
    count = 0
    for group in (compile_tests, all_tests - compile_tests):
        pattern = "^(" + "|".join(sorted(group)) + ")$"
        print(f"Running {len(group)} of {len(all_tests)} tests", flush=True)
        count += execute(["go", "test", "-json", "-count=1", "-timeout=90m", "-run", pattern,
                          package, "-args", "-update"], work, env, group)
    changes = cmd("git", "diff", "--name-only", tree, cwd=work)
    if changes:
        raise RuntimeError("Tracked files changed in isolation (check registries): " +
                           changes.decode(errors="replace"))
    return count


def execute(args, work, env, expected=None):
    with subprocess.Popen(args, cwd=work, env=env,
                          start_new_session=True, stdout=subprocess.PIPE, text=True) as process:
        try:
            global testing
            testing = True
            if cancelled:
                raise SystemExit(128 + cancelled)
            result = process.stdout.read() if expected is None else verdict(process.stdout, expected)
            if process.wait():
                # args 可能带 -json 等前置 flag：取第一个非 '-' 参数（包名）做报错标识，
                # 避免 args[2] 恒为 flag 时把包名/测试名全丢掉。
                pkgs = [a for a in args[1:] if not a.startswith("-")]
                label = " ".join(pkgs[:2]) if pkgs else " ".join(args)
                raise RuntimeError(f"go test {label} failed (exit={process.returncode})")
            return result
        finally:
            testing = False
            if process.poll() is None:
                os.killpg(process.pid, signal.SIGTERM)
                try:
                    process.wait(timeout=10)
                except subprocess.TimeoutExpired:
                    os.killpg(process.pid, signal.SIGKILL)

cancelled = 0
testing = cleaning = False


def interrupt(signum, frame):
    global cancelled
    cancelled = signum
    if testing:
        raise SystemExit(128 + signum)


if __name__ == "__main__":
    for sig in (signal.SIGTERM, signal.SIGHUP, signal.SIGINT):
        signal.signal(sig, interrupt)
    with tempfile.TemporaryDirectory(prefix="ursm-", dir="/tmp") as directory, ExitStack() as stack:
        try:
            total = run(Path(directory), stack)
        except (OSError, RuntimeError) as exc:
            sys.exit(f"ursmcheck: {exc}")
        finally:
            cleaning = True
    if cancelled:
        raise SystemExit(128 + cancelled)
    print(f"ursmcheck: {total} passed, 0 skipped, 0 failed; cleanup complete")

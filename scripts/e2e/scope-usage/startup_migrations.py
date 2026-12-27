"""Derive the e2e sandbox's startup-migration replay list from the installer's manifest.

WHY THIS FILE EXISTS (2026-12-26, R-L485-2)
------------------------------------------------
The sandbox used to carry a HAND-WRITTEN list of startup migrations to replay:

    load("-f", ROOT / "sql/migrations/startup/1018_period_quota_policies.sql",
         "-f", ROOT / "sql/migrations/startup/1019_model_residency.sql",
         "-f", ROOT / "sql/migrations/startup/1021_scoped_mcp.sql",
         "-f", ROOT / "sql/migrations/startup/1022_period_quota_reservations.sql")

A hand-written list is a ratchet with the wrong direction: it can only ever be
right by accident, and it fails SILENTLY. The fifth audit round measured the
failure — the list had never contained 1019_model_residency.sql, so the e2e
protocols suite failed on its first run with

    HTTP 500 {"error":{"code":"routing_database_error",…}}
    ERROR: column mc.residency does not exist (SQLSTATE 42703)

while the production install path (scripts/apply-db-revision-sequence.sh) DID
contain 1019 ⇒ "e2e green does not prove installable, and installable does not
prove e2e green".

THE MANIFEST IS THE SOURCE OF TRUTH
-----------------------------------
sql/schema/installed_startup_migrations.tsv is generated from
installer/internal/dbinit/runner.go : Runner.StartupFiles and is already
compared entry by entry against that list by
installer/internal/dbinit/startup_manifest_test.go. It exists because
sql/migrations/startup/ holds far more migration numbers than are registered
and the registered ORDER is not numeric order (713 is registered before 704) —
so "apply everything numbered below N" is not a correct reconstruction. The
manifest gives us the registered order for free, and it is the same order the
installer applies.

WHY THE DERIVATION CANNOT USE THE VERSION NUMBER ALONE
-------------------------------------------------------
The source database's own ledger (public.schema_migrations) is keyed by
version, and TWO versions are occupied by a DIFFERENT migration in the source
than in the repository:

    repo  1021_scoped_mcp.sql                    → registers itself as '1021'
    source '1019' → "Scoped MCP service blocks, explicit shared key access…"

    repo  1022_period_quota_reservations.sql     → registers itself as '1022'
    source '1020' → "In-flight estimates for bounded wallets and period quotas"

    repo  1019_model_residency.sql               → registers itself as '1019'
    source '1019' → "Scoped MCP service blocks…"   ← COLLISION

So "is version N already applied?" cannot be answered by looking at version N
in the source ledger. The ledger row for 1019 describes Scoped MCP, while the
repository's 1019 is the model-residency column — a completely different
migration. The column it adds (models_canonical.residency) is genuinely ABSENT
from the source (measured: information_schema count = 0), and that absence is
exactly what broke the e2e run.

THE RULE THIS MODULE IMPLEMENTS
--------------------------------
A registry entry is considered ALREADY APPLIED in the source when its
(version, description) pair matches a source ledger row EXACTLY, where the
version and description are the migration's OWN self-registration strings
(the migration writes them at the end of its own file):

    INSERT INTO public.schema_migrations (version, description)
    VALUES ('1019', 'model catalog residency tag (…) for the P5 egress gate')

Matching the PAIR (not the version alone) is what makes the rule immune to the
collision above: the source's '1019' row carries Scoped MCP's description, so
it does not match the repository's 1019 (model residency), and 1019 is
therefore correctly replayed.

Entries with no self-registration cannot be proven applied from the ledger at
all — the source ledger simply has no row that identifies them. They are
replayed too, and the drift gate (see the Go test) is what keeps that set
honest.

THE REPLAYED SET IS THE MANIFEST'S TAIL
----------------------------------------
The replay list is the manifest suffix starting at the LAST entry that the
source ledger proves applied. Taking the tail (rather than the set of
unproven entries) is deliberate:

  * The suffix is ORDERED by the installer ⇒ migrations that depend on each
    other are applied in dependency order.
  * The source is a structural clone (`pg_dump --schema-only`) ⇒ it carries the
    source's structure but not its ledger rows ⇒ the ledger under-reports.
  * A suffix replay is IDEMPOTENT for the migrations that matter (they use
    IF NOT EXISTS) and self-registering.

Measured on the local source (llmgw_scope_1224_test, 201 ledger rows): the
last proven-applied entry is manifest index 443 (1018_period_quota_policies)
⇒ the replayed suffix is exactly

    1018_period_quota_policies.sql
    1019_model_residency.sql
    1021_scoped_mcp.sql
    1022_period_quota_reservations.sql

which is the hand-written list the sandbox used to carry — but now DERIVED.
The next startup migration appended to the manifest moves the watermark
forward and the sandbox picks it up without anyone editing sandbox.py.
"""

import pathlib
import re

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[2]

# The installer's ordered startup-migration manifest.
MANIFEST_PATH = ROOT / "sql/schema/installed_startup_migrations.tsv"

# Where the migrations themselves live. The manifest is checked against the
# installer's embeddata copy (installer/cmd/llm-gw-installer/embeddata/startup)
# by installer/internal/dbinit/startup_manifest_test.go; the copies under
# sql/migrations/startup are byte-identical for every manifest entry (measured
# 2026-12-26: 447/447 identical).
STARTUP_DIR = ROOT / "sql/migrations/startup"

# A migration registers itself with the canonical form
#   INSERT INTO public.schema_migrations (version, description) VALUES ('1019', '…')
# The (version, description) PAIR is the collision-safe identity signal (see
# the module docstring). ``(?:[^']|'')*`` matches a description that contains
# SQL-escaped single quotes ('' inside a literal).
_SELF_REGISTRATION = re.compile(
    r"INSERT\s+INTO\s+public\.schema_migrations\s*"
    r"\(\s*version\s*,\s*description\s*\)\s*"
    r"VALUES\s*\(\s*'([^']*)'\s*,\s*'((?:[^']|'')*)'",
    re.IGNORECASE | re.DOTALL,
)

# A migration that renames or drops a relation is DESTRUCTIVE to replay: on a
# cloned source the rename either aborts (the relation is already in its new
# name) or renames the live table a second time. The repo keeps a ratchet for
# exactly this class — sql/schema/startup_rerun_known_gaps.tsv lists the
# registered migrations that cannot be applied a second time, and 860
# (the request_logs family rename) is one of them, by design: "守卫按设计
# RAISE both request_logs_bodies_hot and _request_logs_bodies_hot exist".
#
# The sandbox replays migrations onto a CLONE of a source that already has
# them applied, so a destructive file in the replay set is a defect in the
# derivation, not a legitimate replay. The guard below makes that a loud,
# early failure instead of a mid-replay abort.
#
# A routine's body written as a string (including an E'…' escape string) or a
# dollar-quoted literal is opaque to the outer token scan
# (`CREATE FUNCTION … AS $$…$$`), so it is re-parsed recursively under the same
# branch rules. `BEGIN ATOMIC` bodies and `CREATE TRIGGER … EXECUTE` tokens are
# already on the outer stream.
# Tokenize first so comments cannot start inside literals or identifiers.
_TOKEN = re.compile(
    r"""\s+|--[^\r\n]*|/\*|\$(?:[^\W\d]\w*)?\$|"""
    r"""[eE]'(?:\\.|''|[^'\\])*'|'(?:''|[^'])*'|"(?:""|[^"])*"|[\w$]+|.""",
    re.DOTALL,
)


def _decode_escape_string(value):
    """Decode the body of an E'…' literal (value includes its quotes)."""
    body = value[2:-1]
    out = []
    simple = {"b": "\b", "f": "\f", "n": "\n", "r": "\r", "t": "\t"}
    hexdigits = "0123456789abcdefABCDEF"
    i = 0
    while i < len(body):
        char = body[i]
        if char == "'" and body[i + 1:i + 2] == "'":
            out.append("'")
            i += 2
            continue
        if char != "\\":
            out.append(char)
            i += 1
            continue
        i += 1
        if i >= len(body):
            raise ValueError("unterminated escape string")
        esc = body[i]
        if esc in simple:
            out.append(simple[esc])
            i += 1
        elif esc in "01234567":
            end = i
            while end < len(body) and end < i + 3 and body[end] in "01234567":
                end += 1
            out.append(chr(int(body[i:end], 8)))
            i = end
        elif esc == "x":
            end = i + 1
            while end < len(body) and end < i + 3 and body[end] in hexdigits:
                end += 1
            if end == i + 1:
                raise ValueError("invalid hex escape in E'' string")
            out.append(chr(int(body[i + 1:end], 16)))
            i = end
        elif esc in ("u", "U"):
            width = 4 if esc == "u" else 8
            digits = body[i + 1:i + 1 + width]
            if len(digits) != width or any(d not in hexdigits for d in digits):
                raise ValueError("invalid unicode escape in E'' string")
            out.append(chr(int(digits, 16)))
            i += 1 + width
        else:
            out.append(esc)
            i += 1
    return "".join(out)


def _tokens(sql):
    pos = 0
    while pos < len(sql):
        match = _TOKEN.match(sql, pos)
        value, pos = match.group(), match.end()
        if value.isspace() or value.startswith("--"):
            continue
        if value == "/*":
            depth = 1
            for marker in re.finditer(r"/\*|\*/", sql[pos:]):
                depth += 1 if marker.group() == "/*" else -1
                if not depth:
                    pos += marker.end()
                    break
            else:
                raise ValueError("unterminated comment")
            continue
        if value.startswith("$") and value.endswith("$") and len(value) >= 2:
            end = sql.index(value, pos)
            yield (sql[pos:end],)
            pos = end + len(value)
        elif value[:1] in ("e", "E") and value[1:2] == "'":
            yield (_decode_escape_string(value),)
        elif value.startswith("'") and len(value) > 1:
            yield (value[1:-1].replace("''", "'"),)
        elif value in ("'", '"'):
            raise ValueError("unterminated quote")
        else:
            yield value.upper()


def _unsafe_sql(sql, procedural=False):
    """Only eliminate branches proven dead by literal boolean conditions."""
    words = list(_tokens(sql))
    active = True
    branches = []
    in_routine = False
    i = 0
    while i < len(words):
        word = words[i]
        prev = words[i - 1] if i else ";"
        following = words[i + 1] if i + 1 < len(words) else None
        i += 1
        if word == ";":
            in_routine = False
        if word == "CREATE" and active:
            j = i
            if words[j:j + 2] == ["OR", "REPLACE"]:
                j += 2
            if j < len(words) and words[j] in ("FUNCTION", "PROCEDURE"):
                in_routine = True
        if (in_routine and word == "AS" and active
                and isinstance(following, tuple)):
            if _unsafe_sql(following[0], procedural=True):
                return True
            i += 1
            continue
        if word == "DO" and following not in ("UPDATE", "NOTHING") and active:
            if following == "LANGUAGE":
                i += 2
            if i >= len(words) or not isinstance(words[i], tuple):
                return True  # Unknown body encoding, refuse replay.
            if _unsafe_sql(words[i][0], procedural=True):
                return True
            continue
        if procedural:
            if word == "CASE":
                # CASE owns its ELSE, including inside an IF condition.
                branches.append(("CASE", active, active))
            elif word == "END" and branches and branches[-1][0] == "CASE":
                _, active, _ = branches.pop()
                i += following == "CASE"
            elif word == "END" and following == "IF":
                if not branches:
                    return True
                _, active, _ = branches.pop()
                i += 1
            elif (word == "IF" and prev in (";", "BEGIN", "THEN", "ELSE", "LOOP")) or (
                word in ("ELSIF", "ELSEIF") and branches
            ):
                parent, possible = active, active
                if word in ("ELSIF", "ELSEIF"):
                    _, parent, possible = branches.pop()
                # Do not fold a prefix such as FALSE OR current_setting(...).
                condition = following if words[i + 1:i + 2] == ["THEN"] else None
                branches.append(("IF", parent, possible and condition != "TRUE"))
                active = possible and condition != "FALSE"
            elif word == "ELSE" and branches:
                active = branches[-1][2]
        if not active:
            continue
        if word == "EXECUTE":  # Dynamic SQL may be assembled at runtime.
            return True
        if word == "DROP" and following in ("TABLE", "SCHEMA", "COLUMN"):
            return True
        if word == "RENAME" and following == "TO":
            return True
    return bool(branches)  # Fail closed on an unbalanced block.


def strip_sql_comments(text):
    """Remove block and line comments so a commented-out INSERT is not read."""
    text = re.sub(r"/\*.*?\*/", " ", text, flags=re.DOTALL)
    return re.sub(r"--[^\n]*", " ", text)


def read_manifest(path=MANIFEST_PATH):
    """Return the manifest as [(registry_index, filename), …] in registered order.

    The registry index is the manifest's own first column and is what defines
    "order" — not the migration number, which is neither numeric nor unique.
    """
    entries = []
    for line in pathlib.Path(path).read_text(encoding="utf-8").splitlines():
        if line.startswith("#") or not line.strip():
            continue
        index, name = line.split("\t")
        entries.append((int(index), name))
    return entries


def self_registration(startup_dir=STARTUP_DIR):
    """Map filename → (version, description) for every migration that registers itself.

    Migrations that do not register a description are absent from the result;
    the caller must treat "absent" as "no ledger signal" rather than
    "not applied" — the source ledger has no row that identifies them.
    """
    registrations = {}
    for path in pathlib.Path(startup_dir).glob("*.sql"):
        if path.name.endswith(".down.sql"):
            continue
        match = _SELF_REGISTRATION.search(
            strip_sql_comments(path.read_text(encoding="utf-8", errors="replace"))
        )
        if not match:
            continue
        registrations[path.name] = (match.group(1), match.group(2).replace("''", "'"))
    return registrations


def ledger_pairs(source_rows):
    """Return the source ledger's (version, description) pairs, normalised.

    source_rows — iterable of (version, description) pairs from the source ledger
    """
    pairs = set()
    for version, description in source_rows:
        version = (version or "").strip()
        description = (description or "").strip()
        if version:
            pairs.add((version, description))
    return pairs


def applied_entries(source_rows, startup_dir=STARTUP_DIR):
    """Return the manifest entries the source ledger proves applied.

    A manifest entry is proven applied when its OWN (version, description)
    self-registration appears in the source ledger. The version alone is not a
    valid signal: the source occupied 1019 and 1020 with migrations that merely
    carry the repository's 1021/1022 descriptions (see the module docstring).
    """
    pairs = ledger_pairs(source_rows)
    proven = set()
    for name, (version, description) in self_registration(startup_dir).items():
        if (version.strip(), description.strip()) in pairs:
            proven.add(name)
    return proven


def watermark(source_rows, manifest_path=MANIFEST_PATH, startup_dir=STARTUP_DIR):
    """Return the index of the last manifest entry the source ledger proves applied.

    Returns -1 when the source ledger proves nothing (⇒ the whole manifest is
    pending).
    """
    proven = applied_entries(source_rows, startup_dir)
    last = -1
    for index, name in read_manifest(manifest_path):
        if name in proven:
            last = index
    return last


def replay_list(source_rows, manifest_path=MANIFEST_PATH, startup_dir=STARTUP_DIR):
    """Return the ordered list of manifest entries the sandbox must replay.

    The result is the manifest suffix from the watermark onwards, in the
    installer's registered order, because that is the order in which the
    migrations depend on each other. Entries whose file is missing from the
    migrations directory are skipped (the installer's embeddata copy still has
    them; the sandbox reads sql/migrations/startup).

    source_rows — iterable of (version, description) pairs from the source ledger
    """
    mark = watermark(source_rows, manifest_path, startup_dir)
    return [
        (index, name)
        for index, name in read_manifest(manifest_path)
        if index >= mark and (pathlib.Path(startup_dir) / name).exists()
    ]


def destructive_entries(replay, startup_dir=STARTUP_DIR):
    """Return the replay entries that drop or rename a relation.

    Routine bodies written as string or dollar-quoted literals are parsed
    recursively under the same reachability rules; unknown dynamic SQL and
    unparseable blocks also prevent replay.
    """
    flagged = []
    for index, name in replay:
        path = pathlib.Path(startup_dir) / name
        if not path.exists():
            continue
        body = path.read_text(encoding="utf-8", errors="replace")
        try:
            unsafe = _unsafe_sql(body)
        except (ValueError, RecursionError):
            unsafe = True
        if unsafe:
            flagged.append((index, name))
    return flagged


def manifest_tail(manifest_path=MANIFEST_PATH):
    """Return the manifest entries at and after the last registry position whose
    filename carries the highest plain-numeric prefix.

    This is a coarse fallback for callers that have no source database to
    interrogate. It is NOT the derivation rule (see the module docstring for
    why the version number cannot be trusted) — it exists so that a caller can
    still ask "which migrations are newest in the registry?".
    """
    entries = read_manifest(manifest_path)
    numeric = [
        (index, name) for index, name in entries
        if name.split("_", 1)[0].isdigit()
    ]
    if not numeric:
        return []
    last = max(numeric, key=lambda pair: int(pair[1].split("_", 1)[0]))
    return [(index, name) for index, name in entries if index >= last[0]]

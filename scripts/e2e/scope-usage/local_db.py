"""Accept only local, password-free test DSNs for subprocess-based fixtures."""
import re
from urllib.parse import urlsplit


def simulation_source(value):
    src = urlsplit(value)
    if (src.scheme not in ("postgres", "postgresql") or src.hostname != "127.0.0.1"
            or src.password is not None or src.fragment
            or not re.fullmatch(r"(?:[A-Za-z0-9_-]+@)?127\.0\.0\.1(?::[0-9]+)?", src.netloc)
            or not re.fullmatch("/[A-Za-z0-9_]+_test", src.path)
            or src.query not in ("", "sslmode=disable")):
        raise ValueError("Set SIM_DB_URL to a local *_test database on 127.0.0.1 without a password")
    return src

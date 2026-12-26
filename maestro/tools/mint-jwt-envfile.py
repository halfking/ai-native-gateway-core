#!/usr/bin/env python3
"""mint-jwt-envfile.py —— 从环境文件（如 /opt/llm-gateway-go/.env）读密钥，签一枚短期 super_admin JWT。

与 mint-jwt-token.py 的分工：
  · mint-jwt-token.py 面向 211（docker exec 容器 printenv）；
  · 本脚本面向 245 等宿主机部署（systemd EnvironmentFile 的 .env 文件）。
两者签出的 claims 完全同形（admin/jwt.go 的 JWTClaims）。

安全约束：
  · 密钥永不打印；
  · 默认把 token 写到 stdout（单行），由调用方重定向到 0600 临时文件；
  · 指定 --output 时把 token 写入 0600 文件（stdout 只打印去向提示）。

用法（在目标机本机执行）：
  python3 mint-jwt-envfile.py --env-file /opt/llm-gateway-go/.env --ttl 1800 --output /path/tok
  python3 mint-jwt-envfile.py --env-file /opt/llm-gateway-go/.env --ttl 1800 --stdout
  （必须显式指定 --output 或 --stdout；默认拒绝输出，避免误打 token 到终端/日志）
"""
import base64
import hashlib
import hmac
import json
import os
import sys
import time

USER_ID = 41
USERNAME = "admin"
TENANT = "default"
ROLE = "super_admin"


def _read_env(path, keys):
    out = {}
    try:
        with open(path, "r", encoding="utf-8") as f:
            for line in f:
                line = line.strip()
                if not line or line.startswith("#") or "=" not in line:
                    continue
                k, v = line.split("=", 1)
                k = k.strip()
                if k in keys:
                    out[k] = v.strip().strip("\"'").strip()
    except OSError as exc:
        raise SystemExit(f"cannot read env file {path}: {exc}")
    return out


def _b64(raw: bytes) -> str:
    return base64.urlsafe_b64encode(raw).rstrip(b"=").decode()


def mint(secret: str, ttl: int) -> str:
    if not secret:
        raise SystemExit("LLM_GATEWAY_JWT_SECRET / LLM_GATEWAY_SECRET_KEY 为空")
    header = _b64(json.dumps({"alg": "HS256", "typ": "JWT"}, separators=(",", ":")).encode())
    now = int(time.time())
    payload = _b64(
        json.dumps(
            {
                "user_id": USER_ID,
                "tenant_id": TENANT,
                "username": USERNAME,
                "role": ROLE,
                "roles": [ROLE],
                "exp": now + ttl,
                "iat": now,
                "iss": "llm-gateway",
                "aud": ["llm-gateway-api"],
            },
            separators=(",", ":"),
        ).encode()
    )
    sig = _b64(hmac.new(secret.encode(), f"{header}.{payload}".encode(), hashlib.sha256).digest())
    return f"{header}.{payload}.{sig}"


def main() -> None:
    env_file = "/opt/llm-gateway-go/.env"
    ttl = 1800
    output_file = None
    to_stdout = False
    i = 1
    while i < len(sys.argv):
        a = sys.argv[i]
        if a == "--env-file":
            env_file = sys.argv[i + 1]
            i += 2
        elif a == "--ttl":
            ttl = int(sys.argv[i + 1])
            i += 2
        elif a == "--output":
            output_file = sys.argv[i + 1]
            i += 2
        elif a == "--stdout":
            to_stdout = True
            i += 1
        else:
            print(
                "usage: mint-jwt-envfile.py [--env-file PATH] [--ttl SECS] (--output FILE | --stdout)",
                file=sys.stderr,
            )
            sys.exit(2)
    if not output_file and not to_stdout:
        print("refusing to print token without explicit --output FILE or --stdout", file=sys.stderr)
        sys.exit(2)
    env = _read_env(env_file, {"LLM_GATEWAY_JWT_SECRET", "LLM_GATEWAY_SECRET_KEY"})
    secret = env.get("LLM_GATEWAY_JWT_SECRET") or env.get("LLM_GATEWAY_SECRET_KEY") or ""
    token = mint(secret, ttl)
    if output_file:
        try:
            fd = os.open(output_file, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
        except FileExistsError:
            print(f"refusing to overwrite existing token file {output_file}", file=sys.stderr)
            sys.exit(2)
        with os.fdopen(fd, "w", encoding="utf-8") as f:
            f.write(token)
        print(f"JWT written to {output_file}", file=sys.stderr)
    else:
        print(token)


if __name__ == "__main__":
    main()

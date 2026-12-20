"""Atomically synchronize the supplier's public, unmarked token rates."""
import json
import math
import os
import re
import sys
import tempfile
from pathlib import Path
from urllib.request import Request, urlopen

GROUPS = {27: [41, 42], 28: [42], 29: [60], 30: [93]}
ACCOUNTS = {712: 41, 713: 42, 714: 60, 715: 93}
ALIASES = {gid: {"deepseek-flash": "deepseek-v4.1-flash"} for gid in (27, 29)}
CATALOG = "https://kimera.cc/api/v1/model-plaza"
FIELDS = ("input_price", "output_price", "cache_read_price", "cache_write_price", "cache_write_1h_price")


def valid_number(x):
    return type(x) in (int, float) and math.isfinite(x) and x >= 0


def token_rates(card, name):
    rates = {k: card[k] for k in FIELDS if card.get(k) is not None}
    if (not all(valid_number(x) for x in rates.values()) or not rates.get("input_price")
            or not rates.get("output_price") or "cache_read_price" not in rates):
        raise ValueError(f"incomplete token price for {name}")
    for k, value in card.items():
        if k in ("image_input_price", "image_output_price", "cache_write_12h_price", "per_request_price") and value == 0:
            continue
        if k not in FIELDS and k.endswith(("_price", "_multiplier", "_multipliers")) and value is not None:
            raise ValueError(f"unsupported {k} for {name}")
    return rates


def model_rate(model):
    name, card = model["name"], model["pricing"]
    row = dict(billing_mode="token", **token_rates(card, name))
    schedule = model.get("time_pricing") or card.get("time_pricing")
    if schedule:
        row["time_pricing"] = schedule
    tiers = card.get("intervals") or []
    if tiers:
        if model.get("long_context_basis") != "whole_request":
            raise ValueError(f"unsupported tier basis for {name}")
        row["intervals"] = []
        lower = 0
        for i, tier in enumerate(tiers):
            top = tier.get("max_tokens")
            if (tier["min_tokens"] != lower or (top is None) != (i == len(tiers) - 1)
                    or (top is not None and (type(top) is not int or top <= lower))):
                raise ValueError(f"incomplete tier coverage for {name}")
            row["intervals"].append(dict(min_tokens=lower, max_tokens=top, **token_rates(tier, name)))
            lower = top
    return row


def generate(groups):
    source = {p["id"]: p for p in groups}
    plans = {}
    for pid in sorted(set(ACCOUNTS.values())):
        plan = source[pid]
        if (plan["platform"] != "deepseek" or plan.get("peak_rate_enabled")
                or not valid_number(plan["rate_multiplier"])):
            raise ValueError(f"unsupported supplier plan {pid}")
        models, mixed = {}, {}
        for model in plan["models"]:
            p = model.get("pricing") or {}
            if p.get("billing_mode") != "token":
                continue
            name = model["name"].lower()
            if not re.fullmatch(r"[a-z0-9][a-z0-9._-]*", name) or model["platform"] != "deepseek":
                raise ValueError(f"unexpected model in plan {pid}")
            target = models if name.startswith("deepseek-") else mixed
            if name in target:
                raise ValueError(f"duplicate model {pid}/{name}")
            target[name] = model_rate(model)
        if not {"deepseek-v4.1-flash", "deepseek-v4-pro"} <= models.keys():
            raise ValueError(f"incomplete plan {pid}")
        plans[pid] = {"models": models, "mixed_models": mixed, "discount": plan["rate_multiplier"]}
    for gid, sources in GROUPS.items():
        merged = {}
        for pid in sources:
            for field in ("models", "mixed_models"):
                for name, row in plans[pid][field].items():
                    if merged.setdefault(name, row) != row:
                        raise ValueError(f"conflicting prices for {gid}/{name}")
    return {"version": 2, "groups": GROUPS, "accounts": ACCOUNTS, "aliases": ALIASES, "plans": plans}


def install(path):
    request = Request(CATALOG, headers={"User-Agent": "Sub2API-Pricing/1.0", "Accept": "application/json"})
    with urlopen(request, timeout=25) as response:
        feed = generate(json.load(response)["data"]["groups"])
    payload = json.dumps(feed, sort_keys=True, indent=2, allow_nan=False).encode() + b"\n"
    if path.is_file() and path.read_bytes() == payload:
        return
    with tempfile.NamedTemporaryFile(dir=path.parent, delete=False) as f:
        temp = Path(f.name)
        f.write(payload)
        f.flush()
        os.fsync(f.fileno())
    try:
        temp.chmod(0o644)
        os.replace(temp, path)
    finally:
        temp.unlink(missing_ok=True)


if __name__ == "__main__":
    install(Path(sys.argv[1]))

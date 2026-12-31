#!/usr/bin/env python3
"""SEED-108: seed Berserk cards, then upsert card-artist authors.

This is a long job (often 2–3 hours against a live gateway). Do not run it
on a modest VM unless you intend to wait.

  python3 scripts/seed_all_cards.py --dry-run --smoke
  python3 scripts/seed_all_cards.py --limit 5
  python3 scripts/seed_all_cards.py
"""
from __future__ import annotations

import argparse
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
CARDS = ROOT / "scripts" / "seed-berserk-cards.py"
AUTHORS = ROOT / "scripts" / "seed_card_artists_authors.py"


def main() -> int:
    parser = argparse.ArgumentParser(description="Seed 108+ cards and card-artist authors")
    parser.add_argument("--dry-run", action="store_true")
    parser.add_argument("--smoke", action="store_true")
    parser.add_argument("--limit", type=int, default=0)
    parser.add_argument("--skip-authors", action="store_true")
    args = parser.parse_args()

    cmd = [sys.executable, str(CARDS)]
    if args.dry_run:
        cmd.append("--dry-run")
    if args.smoke:
        cmd.append("--smoke")
    if args.limit > 0:
        cmd.extend(["--limit", str(args.limit)])

    print("→", " ".join(cmd), flush=True)
    cards = subprocess.run(cmd, cwd=ROOT)
    if cards.returncode != 0:
        return cards.returncode

    if args.skip_authors or args.dry_run:
        print("skip authors upsert", flush=True)
        return 0

    print("→", sys.executable, AUTHORS, flush=True)
    authors = subprocess.run([sys.executable, str(AUTHORS)], cwd=ROOT)
    return authors.returncode


if __name__ == "__main__":
    raise SystemExit(main())

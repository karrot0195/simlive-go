#!/usr/bin/env python3
# Created by: Miguel Santacruz
"""Thin entry point — all logic lives in the `deployment` package.

    python3 deployment/rollout.py            # interactive
    python3 deployment/rollout.py --dry-run  # plan only
    python3 -m deployment                    # same thing
"""

import sys
from pathlib import Path

# Allow running as a script from any cwd: put the repo root on sys.path.
sys.path.insert(0, str(Path(__file__).resolve().parent.parent))

from deployment.utils.cli import main  # noqa: E402

if __name__ == "__main__":
    sys.exit(main())

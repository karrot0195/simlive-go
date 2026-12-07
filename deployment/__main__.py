"""Allow `python3 -m deployment`."""

import sys

from .utils.cli import main

if __name__ == "__main__":
    sys.exit(main())

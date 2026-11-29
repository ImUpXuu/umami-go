#!/bin/sh
# Container healthcheck: ready means the API answers and PostgreSQL is reachable.
# Uses busybox wget (the node:22-alpine base has no curl).
wget -q -O /dev/null --timeout=3 "http://127.0.0.1:${PORT:-3000}/api/ready" || exit 1

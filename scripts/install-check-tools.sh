#!/usr/bin/env bash
# Install the tools that scripts/check.sh runs.
set -euo pipefail

go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0
go install golang.org/x/vuln/cmd/govulncheck@v1.11.0

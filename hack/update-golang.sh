#!/usr/bin/env bash

# Exit on error, undefined variable, and pipe failure
set -o errexit
set -o nounset
set -o pipefail

# Determine the script directory
SCRIPTS_DIR="$(dirname "$0")"
# Source common installation variables and functions
source "$SCRIPTS_DIR/os-env.sh"

# Define tool paths
JQ="$ROOT/bin/$PLATFORM/jq"
YQ="$ROOT/bin/$PLATFORM/yq"

# Set SED command based on OS
if [[ "$OS" == "darwin" ]]; then
    SED="gsed"
else
    SED="sed"
fi

# Ensure jq and yq are available
if [[ ! -x "$JQ" ]]; then
    echo "Error: jq is not executable or found at $JQ"
    exit 1
fi

if [[ ! -x "$YQ" ]]; then
    echo "Error: yq is not executable or found at $YQ"
    exit 1
fi

# If a version argument is provided, update go.work first
# This will trigger the command to actually update the Go version.
if [[ -n "${1:-}" ]]; then
    echo "Updating go.work to Go $1..."
    go work edit -go "$1" -toolchain "go$1"
fi

# Get Go version from go.work and parse it
GOVERSION=$(go work edit --json | $JQ -r .Go)
IFS='.' read -r major minor revision <<< "$GOVERSION"

echo "----------------------------------------"
echo "Golang version from go.work: $GOVERSION"
echo "- major: $major"
echo "- minor: $minor"
echo "- revision: $revision"
echo "----------------------------------------"

# Define new minor version
new_minor_version=$major.$minor

# Update go.work
go_work_file="$ROOT/go.work"
if [[ -f $go_work_file ]]; then
    echo "Processing $go_work_file..."
    $SED -i -E "s/^go [^ ].*/go $GOVERSION/gm" "$go_work_file"
else
    echo "Warning: $go_work_file not found, skipping."
fi

# Update devcontainer.json
dev_container_file="$ROOT/.devcontainer/devcontainer.json"
if [[ -f $dev_container_file ]]; then
    echo "Processing $dev_container_file..."
    $SED -i -E "s|(mcr\.microsoft\.com/devcontainers/go:)[^\"]+|\1dev-$new_minor_version|" "$dev_container_file"
else
    echo "Warning: $dev_container_file not found, skipping."
fi

# Update Dockerfiles
dockerfile_files="$ROOT/Dockerfile $ROOT/check-operator.Dockerfile"
for file in $dockerfile_files; do
    if [[ -f $file ]]; then
        echo "Processing $file..."
        $SED -i -E "s|^(ARG GO_BUILDER_IMAGE=golang:)[^ ]+|\1$GOVERSION|" "$file"
    else
        echo "Warning: $file not found, skipping."
    fi
done

# Update .gitlab-ci.yml
gitlab_file="$ROOT/.gitlab-ci.yml"
if [[ -f $gitlab_file ]]; then
    echo "Processing $gitlab_file..."
    $SED -i -E "s|^(  GO_BUILDER_IMAGE: registry\.ddbuild\.io/images/mirror/library/golang:)[^ ]+|\1$GOVERSION|" "$gitlab_file"
else
    echo "Warning: $gitlab_file not found, skipping."
fi

# Update GitHub Actions workflows
actions_directory="$ROOT/.github/workflows"
if [[ -d $actions_directory ]]; then
    for file in "$actions_directory"/*; do
        if [[ -f $file ]]; then
            go_version=$($YQ .env.GO_VERSION "$file")
            if [[ $go_version != "null" ]]; then
                echo "Processing $file"
                $YQ -i ".env.GO_VERSION = \"$GOVERSION\"" $file
            fi
        fi
    done
else
    echo "Warning: $actions_directory not found, skipping."
fi

# Update non-api go.mod files with the full Go patch version so static SCA
# scanners don't flag patch-level stdlib CVEs that are already cleared by the
# toolchain directive.
go_mod_files="$ROOT/go.mod $ROOT/test/e2e/go.mod"
for file in $go_mod_files; do
    if [[ -f $file ]]; then
        echo "Processing $file..."
        go mod edit -go $GOVERSION $file
    else
        echo "Warning: $file not found, skipping."
    fi
done

# api/go.mod stays at initial patch release for the minor Go version: it is a types-only CRD module imported by
# external projects (Agent, dd-source autoscaling, ...). A stricter `go`
# directive would force consumers off Go n-1 for no real benefit since the
# module ships no runtime code that could trigger stdlib CVEs.
api_go_mod="$ROOT/api/go.mod"
if [[ -f $api_go_mod ]]; then
    echo "Processing $api_go_mod..."
    go mod edit -go ${new_minor_version}.0 $api_go_mod
    go mod edit -toolchain go$GOVERSION $api_go_mod
else
    echo "Warning: $api_go_mod not found, skipping."
fi

# Run go work sync
echo "Running go work sync..."
"$SCRIPTS_DIR/sync-go-work.sh"

# Keep every module's go.sum valid when tested outside the workspace.
echo "Running go mod tidy for root module..."
(cd "$ROOT" && GOWORK=off go mod tidy)

echo "Running go mod tidy for api module..."
(cd "$ROOT/api" && GOWORK=off go mod tidy)

# test/e2e is not in go.work, so we need to run go mod tidy separately
echo "Running go mod tidy for test/e2e module..."
(cd "$ROOT/test/e2e" && GOWORK=off go mod tidy)

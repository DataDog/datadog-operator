# Datadog Operator

Kubernetes Operator managing Datadog resources (Agent, Monitors, SLOs, Dashboards, etc.) via multiple controllers.

## Commands (`Makefile`)

Always check `Makefile` (or run `make help`) for important commands—building binaries and images, linting, testing, deploying, and workspace sync (`make sync`). Do not run raw `docker build` or reinvent CI commands; targets like `make docker-build-ci` pass required build args (`SGC_VERSION`, `LDFLAGS`, etc.).

- `make test` is slow (builds, formats, verifies licenses, and runs all tests); prefer `go test ./...` or `make ci-test` for fast iteration, and run `make lint` before committing.

## Go Toolchain

Always use the exact Go toolchain specified in `go.work` (matching CI) to avoid build, lint, `go.mod`/`go.sum`, or codegen mismatches:

```bash
export GOTOOLCHAIN=$(awk '/^toolchain /{print $2}' go.work)
```

Do not use `GOTOOLCHAIN=local` or a different locally installed Go version.

## Local Dev & QA (`kind`)

Before **every** cluster command (`kubectl`, `helm`, `make deploy`, `make install`, etc.)—not just the first time, since the active kubeconfig context can change mid-session—verify that `kubectl config current-context` points to a local `kind` cluster (or pass `--context kind-<name>` explicitly) so you never target a remote cluster.

Test changes locally on a `kind` cluster using a custom build:

```bash
IMG=test/operator:dev make docker-build-ci
kind load docker-image test/operator:dev   # add --name <cluster> if needed
```

Then deploy the image to the cluster (e.g. `IMG=test/operator:dev make deploy` without committing the resulting edit to `config/manager/kustomization.yaml` or via Helm with `imagePullPolicy: IfNotPresent` after pushing it to a repository).

## CRD Changes

Renaming or removing a CRD field once released is difficult and can break customers. For experimental features—or anything still under active development or whose naming/shape may change—use annotations under the `experimental.agent.datadoghq.com/` prefix (`experimental.ExperimentalAnnotationPrefix`) on the CR first instead of adding CRD fields, and promote to `spec` once the API is stable (read via `featureutils.HasFeatureEnableAnnotation` / `GetFeatureConfigAnnotation`):

```yaml
metadata:
  annotations:
    experimental.agent.datadoghq.com/my-feature-enabled: "true"
    experimental.agent.datadoghq.com/my-feature-config: '{"option": "value"}'
```

## Pull Requests

- Do **not** set a milestone or `qa/skip-qa` label on draft PRs; the milestone check is skipped for drafts. Add one of them when marking the PR ready for review, as described below.
- Do **not** simply add `qa/skip-qa` to satisfy the PR linter. Assign the upcoming release milestone instead; only use `qa/skip-qa` when the change truly needs no QA (e.g. docs, tooling, or test-only changes with no impact on shipped behavior).
- Include clear QA instructions and how QA was performed locally so the change can be re-tested against the public image once the release candidate is released.

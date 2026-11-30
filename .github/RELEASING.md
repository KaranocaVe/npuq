# Releasing npuq

Use Conventional Commits for non-merge commits and pull request titles. The CI check accepts `type(scope): description` and `type!: description`. A stable tag on `main` publishes Linux ARM64 and AMD64 binaries, `SHA256SUMS`, and an image index at `ghcr.io/karanocave/npuq`.

## Validate before tagging

Run the following checks on a Linux host with the same Go release as CI, Docker, and `actionlint` installed.

```sh
actionlint
go test -race -count=1 ./...
CGO_ENABLED=0 go test -count=1 ./...
arch=$(go env GOARCH)
mkdir -p dist
CGO_ENABLED=0 go build -trimpath -ldflags='-s -w -X main.version=dev' \
  -o "dist/npuq-linux-$arch" ./cmd/npuq
"dist/npuq-linux-$arch" --version
bash scripts/smoke.sh "dist/npuq-linux-$arch"
docker build --platform "linux/$arch" -t npuq:smoke .
docker run --rm npuq:smoke --version
```

GitHub Actions runs the tests and smoke checks on native AMD64 and ARM64 runners. The release image uses the exact binaries uploaded to GitHub Releases. The image opens CLI help by default. Running the scheduler requires access to the host's Ascend runtime and job environment.

## Publish a version

After CI passes on the commit to release, push an annotated tag from `main`.

```sh
git switch main
git pull --ff-only
git tag -a v0.1.0 -m 'npuq v0.1.0'
git push origin refs/tags/v0.1.0
```

For the first release only, after the workflow pushes the image, open the `npuq` package on GitHub. Under **Package settings → Danger Zone → Change visibility**, select **Public** and confirm the package name. A fresh Docker configuration verifies anonymous access. [GitHub package visibility documentation](https://docs.github.com/en/packages/learn-github-packages/configuring-a-packages-access-control-and-visibility#configuring-visibility-of-packages-for-your-personal-account)

```sh
(
  docker_config=$(mktemp -d)
  trap 'rm -rf "$docker_config"' EXIT
  docker --config "$docker_config" manifest inspect ghcr.io/karanocave/npuq:v0.1.0
)
```

Verify both binary checksums after downloading the release assets.

```sh
gh release download v0.1.0 -R KaranocaVe/npuq
sha256sum --check SHA256SUMS
```

## Retry or roll back

Retry a failed run from the Actions run page, or dispatch a fresh run for the same tag from a checkout.

```sh
gh workflow run release.yml --ref v0.1.0
```

The workflow can resume a draft release and checks the binary checksums against any existing public release before republishing the image. To roll back an installation, use a previous release binary or image tag. Publish any code or packaging fix under a new patch version.

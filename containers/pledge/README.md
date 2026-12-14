# Pledge containers

The public package is [ghcr.io/pfc-validator/pledge](https://github.com/orgs/PFC-Validator/packages/container/package/pledge). Each versioned tag contains Linux amd64 and arm64 images. The baseline uses `v2.22.1` and `v2.22.1-pledgeway-genesis1`. The development tags are `v2.23.0-dev` and `v3.0.0-dev`. Record the manifest digest to pin a deployment.

```sh
docker run --rm ghcr.io/pfc-validator/pledge:v2.22.1 version
docker run --rm --entrypoint /bin/pledged ghcr.io/pfc-validator/pledge:v2.23.0-dev version
docker run --rm --entrypoint /opt/pledge/bin/pledge-hybrid ghcr.io/pfc-validator/pledge:v3.0.0-dev enroll -h
```

The runtime runs as UID/GID 65532. Mount a writable home for node data and pass its path using `--home`. Both `/bin/terrad` and `/bin/pledged` are available. The v3 image includes the offline enrollment tool.

The image includes Debian's system CA bundle at `/etc/ssl/certs/ca-certificates.crt` so CometBFT state sync and other HTTPS clients can verify ordinary public certificate chains. The publication workflow fails closed if that bundle is missing or empty.

Maintainers publish a selected branch through the **Publish Pledge container** workflow. Each native runner compiles the checked-out commit and executes the two daemon entry points inside the image before publication. The image index joins both platforms; the source revision is recorded in OCI labels and in the `sha-<commit>` tag.

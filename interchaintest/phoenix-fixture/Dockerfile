FROM ghcr.io/pfc-developer/heighliner/terra:v2.22.2
# Use the same volume owner on either side of the test upgrade.
USER 1000:1000
COPY --chmod=755 terrad /usr/local/bin/terrad

# Help and version probes precede the explicit home flag.
ENV HOME=/dev/shm TMPDIR=/dev/shm

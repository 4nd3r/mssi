# Releases

Pushing a signed annotated `v*` tag runs the release workflow: it verifies the
tag signature, tests the tree, builds `mssi-linux-amd64` with its SHA-256
checksum, and publishes a GitHub Release. The tag subject becomes the release
title and the tag body becomes the release notes:

```sh
git tag -s vX -m "mssi vX"
git push origin vX
```

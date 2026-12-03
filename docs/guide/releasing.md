# Releasing Shiori

Releases are built by `.github/workflows/release.yml`. Pushing a version tag starts it:

```bash
git tag -a v1.1.0 -m "Shiori 1.1.0"
git push origin v1.1.0
```

Use `v<major>.<minor>.<patch>`, with a suffix such as `-rc.1` for a pre-release. Pre-releases don't move the `latest` image tag and are marked as pre-releases on GitHub.

The workflow:

1. Builds the image for Linux AMD64 and ARM64 and pushes it to `ghcr.io/xiaotwu/shiori` as `<version>` (and `latest` for a final release).
2. Packages the small-team bundle (`compose.yaml` pinned to the image digest, with `INSTALL.md`), the full Compose bundle and the image lock with per-platform digests.
3. Starts the small-team bundle on a clean runner as a new user would and runs `shiori doctor`.
4. Builds the desktop installers on macOS (universal `.dmg`), Windows (`-setup.exe`) and Linux (`.deb`, `.AppImage`).
5. Writes `SHA256SUMS` and creates a **draft** release with every file attached.

Review the draft on the releases page, edit the notes, then publish it. Nothing is announced until you do.

Pull requests that change the workflow, the release packager (`scripts/shiori_release.py`), `docker-compose.small.yml` or `desktop/` run the same build as a dry run. The image is built but not pushed and no release is created.

The desktop installers are unsigned. Signing needs a paid Apple Developer account and a Windows code-signing certificate; [Apps for your team](./apps.md) explains how people open unsigned builds.
